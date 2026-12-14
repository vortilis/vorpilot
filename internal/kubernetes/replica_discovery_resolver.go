// replica_discovery_resolver.go is the data-path discovery a replica keeps for
// itself — the GVR source of every replica that serves a cluster's requests
// without a discovery cache someone keeps fresh for it.
//
// TWO INSTANCES, ONE PER OWNER (gvr_resolve.go picks by the routed owner):
//   - remote clusters (those an extension serves through the remote provider):
//     the installed remote discovery cache (an extension's,
//     InstallRemoteDiscovery) is filled on one replica only, while
//     ListResources, watches, informers and operations of a cluster go to
//     whichever replica the routing in front of the replicas picks;
//   - direct clusters (kubeconfig contexts): the health validator fills their
//     caches only where it runs (the leader of a multi-replica deployment) and
//     only for the clusters it fully checks, while every replica serves them.
//
// Without it, every other replica had no discovery for the cluster, and every
// type outside the static fallback went to a live discovery walk on every
// request. The caches keep their own lifecycle (streams, generations,
// revocation, validation); this resolver never reads them, and never writes
// them itself (the direct instance's installed hook hands a full answer to a
// direct cache that already exists, offerDirectDiscovery in
// replica_discovery.go). ParseGVR asks the owner's cache first, so a
// replica whose cache is current holds a snapshot here only for a type that
// cache misses (a CRD newer than its fill, an unknown type); idle eviction
// drops it.
//
// WHAT IT HOLDS. One immutable DiscoverySnapshot per cluster this replica
// served recently. Snapshots are replaced, never mutated, so a lookup reads
// them outside the lock.
//
// FILLS. Single-flight per cluster. A fill runs under the resolver's ctx, not
// the first waiter's: a waiter that gives up (its request ended) leaves the
// fill running for the others. A fill's result is installed only if its entry
// is still current — an entry invalidated or evicted meanwhile is gone, and the
// result is handed to its waiters only. An empty answer is a failed fill. A
// fill is one full discovery pass of several HTTP requests, each bounded by
// SCOUT_DISCOVERY_TIMEOUT; the requests do not observe ctx (client-go's
// discovery is context-less), so cancellation takes effect between them.
//
// FRESHNESS AND FAILURES (replicaDiscoveryTiming):
//   - a type missing from a snapshot at least missRefresh old refetches it — a
//     new CRD appears within the interval, and an unknown type costs at most
//     one fetch per interval;
//   - a hit on a snapshot older than maxAge refreshes it in the background;
//     the hit is answered from the current snapshot;
//   - after a failed fill, lookups that need a fetch get the same failure for
//     one retryHold (SCOUT_DISCOVERY_TIMEOUT) without a new one (a dead tunnel
//     is not hit by every request of a UI fan-out), and a background refresh
//     waits missRefresh. clearFailure ends both early (a successful sign-in).
//
// FETCHNOW. Where the health validator runs, the type resolution asks for a
// fetch per missing type instead (fetchNow, gvr_resolve.go): no shortcut, no
// hold-back, and its fill keeps nothing — neither snapshot nor failure, no
// offer to a cache. Its answer goes to its waiters only; the validator's caches
// keep what a lookup found, as they always did there. An entry that holds
// nothing else leaves with that fill.
//
// CLEANUP. An entry nobody used for idleTTL is dropped by its own timer (no
// janitor goroutine); an entry that never got a snapshot lives only through
// its failure hold-back, so lookups for unknown or revoked clusters leave
// nothing behind for long. An entry is never dropped while its fill runs. The
// owner drops an entry on a non-routine invalidation (a remote credential
// revoked, a kubeconfig context removed or changed). Stop drops everything for
// good, cancels the fills and waits for them. A zero maxAge or idleTTL (a
// ClusterManagerConfig built without Validate, as some tests do) disables
// that rule.
package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// replicaDiscoveryFetch fetches one cluster's discovery. The production fetches
// build a private discovery client, fetch and close it (fetchDiscoveryOnce,
// fetchDirectDiscovery).
type replicaDiscoveryFetch func(ctx context.Context, clusterID string) (*DiscoverySnapshot, error)

// replicaDiscoveryTiming is one resolver's freshness and cleanup rules (see the
// file comment).
type replicaDiscoveryTiming struct {
	missRefresh time.Duration
	maxAge      time.Duration
	idleTTL     time.Duration
	retryHold   time.Duration
}

// replicaDiscoveryKind names a resolver in its errors and logs: two instances
// run side by side and a log line must say whose fill it was.
type replicaDiscoveryKind struct {
	what string // in error text: "remote cluster discovery"
	log  string // log message subject: "Remote cluster discovery"
}

var (
	remoteDiscoveryKind = replicaDiscoveryKind{what: "remote cluster discovery", log: "Remote cluster discovery"}
	directDiscoveryKind = replicaDiscoveryKind{what: "direct cluster discovery", log: "Direct cluster discovery"}
)

// errDiscoveryFillSkipped marks a fill the fetch declined or discarded because
// the key no longer names a context of this owner: routine, so it is logged at
// Debug, and still a failed fill.
var errDiscoveryFillSkipped = errors.New("discovery fill skipped")

type replicaDiscoveryResolver struct {
	kind   replicaDiscoveryKind
	fetch  replicaDiscoveryFetch
	logger *logpkg.Logger
	now    func() time.Time
	// installed, when set before first use, is told of every snapshot a fill
	// installed, with the time its fetch began, after the lock is released —
	// so only while the entry was current (not invalidated meanwhile).
	installed func(clusterID string, snapshot *DiscoverySnapshot, fetchStarted time.Time)

	missRefresh time.Duration
	maxAge      time.Duration
	idleTTL     time.Duration
	retryHold   time.Duration // failure hold-back: SCOUT_DISCOVERY_TIMEOUT

	ctx    context.Context // cancelled by stop: in-flight fills give up
	cancel context.CancelFunc
	wg     sync.WaitGroup // fills; Add only under mu while !stopped

	mu      sync.Mutex
	entries map[string]*replicaDiscoveryEntry
	stopped bool
}

// replicaDiscoveryEntry is one cluster's state. Guarded by the resolver's mu.
type replicaDiscoveryEntry struct {
	key       string
	snapshot  *DiscoverySnapshot // nil until the first successful fill
	fetchedAt time.Time
	failedAt  time.Time // last failed fill; zero after a success
	lastErr   error     // cause of the last failed fill
	lastUsed  time.Time
	fill      *replicaDiscoveryFill // in flight; nil otherwise
	idle      *time.Timer           // nil when idleTTL is disabled
}

// replicaDiscoveryFill is one in-flight fetch. snapshot and err are written once,
// before done closes, and read only after it. waiters is guarded by the
// resolver's mu; keep is set at start and never changes.
type replicaDiscoveryFill struct {
	done     chan struct{}
	snapshot *DiscoverySnapshot
	err      error
	waiters  int
	keep     bool // the result goes into the entry (and to installed); false for fetchNow's
}

func newReplicaDiscoveryResolver(kind replicaDiscoveryKind, fetch replicaDiscoveryFetch, timing replicaDiscoveryTiming,
	logger *logpkg.Logger) *replicaDiscoveryResolver {
	ctx, cancel := context.WithCancel(context.Background())
	return &replicaDiscoveryResolver{
		kind: kind, fetch: fetch, logger: logger, now: time.Now,
		missRefresh: timing.missRefresh,
		maxAge:      timing.maxAge,
		idleTTL:     timing.idleTTL,
		retryHold:   timing.retryHold,
		ctx:         ctx, cancel: cancel,
		entries: make(map[string]*replicaDiscoveryEntry),
	}
}

// current returns clusterID's snapshot, or nil when this replica holds none.
// It never fetches and never waits; a snapshot older than maxAge starts a
// background refresh. Nil-safe.
func (r *replicaDiscoveryResolver) current(clusterID string) *DiscoverySnapshot {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.entries[clusterID]
	if r.stopped || entry == nil || entry.snapshot == nil {
		return nil
	}
	now := r.now()
	entry.lastUsed = now
	if r.maxAge > 0 && entry.fill == nil && now.Sub(entry.fetchedAt) >= r.maxAge &&
		(entry.failedAt.IsZero() || now.Sub(entry.failedAt) >= r.missRefresh) {
		r.startFillLocked(entry, "max-age", true)
	}
	return entry.snapshot
}

// refresh returns a snapshot to look a missing type up in: the current one
// when it is younger than missRefresh (the type is then simply not served),
// otherwise the result of a fill — joined if one is in flight. Within the
// failure hold-back it returns the last failure without fetching. It waits for
// the fill no longer than ctx. Errors wrap ErrDiscoveryUnavailable. Nil-safe.
func (r *replicaDiscoveryResolver) refresh(ctx context.Context, clusterID string) (*DiscoverySnapshot, error) {
	snapshot, _, err := r.fillFor(ctx, clusterID, true)
	return snapshot, err
}

// fetchNow is refresh without its two shortcuts — no young snapshot answers,
// no failure is held back: every call fetches, joining a fill in flight — and
// a fill it starts keeps nothing (FETCHNOW in the file comment). It is the
// walk per missing type a replica with the health validator has always made
// (its caches answer everything else, gvr_resolve.go). joined reports that the
// answer is a fill that was already running when the call came, so it may
// predate what the caller looks for. Nil-safe.
func (r *replicaDiscoveryResolver) fetchNow(ctx context.Context, clusterID string) (snapshot *DiscoverySnapshot, joined bool, err error) {
	return r.fillFor(ctx, clusterID, false)
}

// fillFor is refresh (shortcuts, a kept fill) or fetchNow (none).
func (r *replicaDiscoveryResolver) fillFor(ctx context.Context, clusterID string, shortcuts bool) (*DiscoverySnapshot, bool, error) {
	if r == nil {
		return nil, false, fmt.Errorf("%w: cluster discovery is not available on this replica", ErrDiscoveryUnavailable)
	}
	if err := ctx.Err(); err != nil {
		return nil, false, fmt.Errorf("%w: waiting for discovery of %s: %w", ErrDiscoveryUnavailable, clusterID, err)
	}
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return nil, false, fmt.Errorf("%w: %s is stopped", ErrDiscoveryUnavailable, r.kind.what)
	}
	now := r.now()
	entry := r.entryLocked(clusterID, now)
	entry.lastUsed = now
	fill := entry.fill
	joined := fill != nil
	if fill == nil {
		switch {
		case !shortcuts:
		case entry.snapshot != nil && now.Sub(entry.fetchedAt) < r.missRefresh:
			snapshot := entry.snapshot
			r.mu.Unlock()
			return snapshot, false, nil
		case entry.lastErr != nil && now.Sub(entry.failedAt) < r.retryHold:
			err := entry.lastErr
			r.mu.Unlock()
			return nil, false, fmt.Errorf("%w: discovery of %s failed moments ago: %w", ErrDiscoveryUnavailable, clusterID, err)
		}
		fill = r.startFillLocked(entry, "miss", shortcuts)
	}
	fill.waiters++
	r.mu.Unlock()

	select {
	case <-fill.done:
	case <-ctx.Done():
		return nil, joined, fmt.Errorf("%w: waiting for discovery of %s: %w", ErrDiscoveryUnavailable, clusterID, ctx.Err())
	}
	if fill.err != nil {
		return nil, joined, fmt.Errorf("%w: discovery of %s: %w", ErrDiscoveryUnavailable, clusterID, fill.err)
	}
	return fill.snapshot, joined, nil
}

// entryLocked returns clusterID's entry, creating it (with its idle timer)
// when absent. CALLER HOLDS mu and has checked !stopped.
func (r *replicaDiscoveryResolver) entryLocked(clusterID string, now time.Time) *replicaDiscoveryEntry {
	if entry := r.entries[clusterID]; entry != nil {
		return entry
	}
	entry := &replicaDiscoveryEntry{key: clusterID, lastUsed: now}
	if r.idleTTL > 0 {
		entry.idle = time.AfterFunc(r.idleTTL, func() { r.expireIdle(entry) })
	}
	r.entries[clusterID] = entry
	return entry
}

// startFillLocked starts the entry's single fill; keep: its result goes into
// the entry. CALLER HOLDS mu, has checked !stopped and that entry.fill is nil.
func (r *replicaDiscoveryResolver) startFillLocked(entry *replicaDiscoveryEntry, reason string, keep bool) *replicaDiscoveryFill {
	fill := &replicaDiscoveryFill{done: make(chan struct{}), keep: keep}
	entry.fill = fill
	r.wg.Add(1)
	go r.runFill(entry, fill, reason)
	return fill
}

// errEmptyDiscovery: an answer without a single resource cannot be a real
// cluster's discovery (a tunnel that dropped mid-walk, a broken proxy).
var errEmptyDiscovery = errors.New("discovery returned no resources")

func (r *replicaDiscoveryResolver) runFill(entry *replicaDiscoveryEntry, fill *replicaDiscoveryFill, reason string) {
	defer r.wg.Done()
	started := r.now()
	snapshot, err := r.fetch(r.ctx, entry.key)
	switch {
	case err != nil:
		snapshot = nil
	case snapshot == nil:
		err = errors.New("discovery fetch returned no snapshot")
	case snapshot.ResourceCount() == 0:
		snapshot, err = nil, errEmptyDiscovery
	}

	r.mu.Lock()
	waiters := fill.waiters
	installed := r.settleFillLocked(entry, fill, snapshot, err)
	r.mu.Unlock()

	fill.snapshot, fill.err = snapshot, err
	close(fill.done)
	if installed && err == nil && r.installed != nil {
		r.installed(entry.key, snapshot, started)
	}
	r.logFill(entry.key, reason, snapshot, err, installed, waiters, r.now().Sub(started))
}

// settleFillLocked ends fill on its entry and reports whether its result was
// installed: a kept fill of the current entry records its snapshot or failure;
// fetchNow's fill records nothing, and an entry it leaves empty goes. A fill
// whose entry was invalidated, evicted or stopped meanwhile touches nothing.
// CALLER HOLDS mu.
func (r *replicaDiscoveryResolver) settleFillLocked(entry *replicaDiscoveryEntry, fill *replicaDiscoveryFill,
	snapshot *DiscoverySnapshot, err error) bool {
	if entry.fill == fill {
		entry.fill = nil
	}
	current := !r.stopped && r.entries[entry.key] == entry
	switch {
	case !current:
		return false
	case !fill.keep:
		r.dropIfEmptyLocked(entry)
		return false
	case err == nil:
		entry.snapshot, entry.fetchedAt, entry.failedAt, entry.lastErr = snapshot, r.now(), time.Time{}, nil
	default:
		entry.failedAt, entry.lastErr = r.now(), err
		if entry.snapshot == nil && entry.idle != nil {
			// Nothing to keep: the entry lives only through its hold-back.
			entry.idle.Reset(r.retryHold)
		}
	}
	return true
}

// logFill logs a fill. A routine background refresh and a fill the fetch
// skipped are Debug: one runs every maxAge per cluster in use, the other is a
// context removed while it was looked up.
func (r *replicaDiscoveryResolver) logFill(clusterID, reason string, snapshot *DiscoverySnapshot, err error,
	installed bool, waiters int, took time.Duration) {
	fields := map[string]any{
		"cluster_id": clusterID, "reason": reason, "took": took.String(),
		"installed": installed, "waiters": waiters,
	}
	if err != nil {
		fields["error"] = err.Error()
		entry := r.logger.TypedWithFields(logpkg.LogTypeKubernetes, fields)
		if errors.Is(err, errDiscoveryFillSkipped) {
			entry.Debug(r.kind.log + " fetch skipped on this replica")
			return
		}
		entry.Warn(r.kind.log + " fetch failed on this replica")
		return
	}
	fields["resource_count"] = snapshot.ResourceCount()
	fields["partial"] = snapshot.Partial()
	entry := r.logger.TypedWithFields(logpkg.LogTypeKubernetes, fields)
	if reason == "max-age" {
		entry.Debug(r.kind.log + " refreshed on this replica")
		return
	}
	entry.Info(r.kind.log + " fetched on this replica")
}

// expireIdle drops entry when it has served its time — idleTTL without use, or
// the failure hold-back for an entry that never got a snapshot — and otherwise
// re-arms its timer for the remainder. An entry whose fill is running is kept.
// Runs on the timer's goroutine.
func (r *replicaDiscoveryResolver) expireIdle(entry *replicaDiscoveryEntry) {
	r.mu.Lock()
	if r.stopped || r.entries[entry.key] != entry {
		r.mu.Unlock()
		return
	}
	now := r.now()
	var wait time.Duration
	switch {
	case entry.fill != nil:
		wait = r.idleTTL
	case entry.snapshot == nil:
		wait = r.retryHold - now.Sub(entry.failedAt)
	default:
		wait = r.idleTTL - now.Sub(entry.lastUsed)
	}
	if wait > 0 {
		entry.idle.Reset(wait)
		r.mu.Unlock()
		return
	}
	delete(r.entries, entry.key)
	r.mu.Unlock()
	r.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"cluster_id": entry.key}).
		Debug("Idle " + r.kind.what + " dropped on this replica")
}

// invalidate drops clusterID's entry: the next lookup fetches again. A fill in
// flight finishes for its waiters, but its result is not installed. Nil-safe.
func (r *replicaDiscoveryResolver) invalidate(clusterID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	entry := r.entries[clusterID]
	if entry == nil {
		r.mu.Unlock()
		return
	}
	if entry.idle != nil {
		entry.idle.Stop()
	}
	delete(r.entries, clusterID)
	r.mu.Unlock()
	r.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{"cluster_id": clusterID}).
		Info(r.kind.log + " invalidated on this replica")
}

// clearFailure forgets clusterID's last failed fill, so the next lookup that
// needs a fetch starts one at once instead of getting that failure back for
// the rest of the hold-back, and a stale snapshot refreshes on its next hit.
// A snapshot stays: it does not depend on the credential that failed. An
// entry kept only for its hold-back is dropped. Nil-safe.
func (r *replicaDiscoveryResolver) clearFailure(clusterID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.entries[clusterID]
	if entry == nil || entry.lastErr == nil {
		return
	}
	entry.failedAt, entry.lastErr = time.Time{}, nil
	r.dropIfEmptyLocked(entry)
}

// dropIfEmptyLocked drops entry when it holds nothing — no snapshot, no
// failure, no fill — so it does not wait for its idle timer. CALLER HOLDS mu
// and has checked that entry is the current one.
func (r *replicaDiscoveryResolver) dropIfEmptyLocked(entry *replicaDiscoveryEntry) {
	if entry.snapshot != nil || entry.lastErr != nil || entry.fill != nil {
		return
	}
	if entry.idle != nil {
		entry.idle.Stop()
	}
	delete(r.entries, entry.key)
}

// stop drops every entry, cancels the fills and waits for them. Terminal:
// there is no restart. Idempotent and nil-safe; afterwards current answers nil
// and refresh fails.
func (r *replicaDiscoveryResolver) stop() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.stopped = true
	for key, entry := range r.entries {
		if entry.idle != nil {
			entry.idle.Stop()
		}
		delete(r.entries, key)
	}
	r.mu.Unlock()
	r.cancel()
	r.wg.Wait()
}
