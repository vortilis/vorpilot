// remote_discovery_resolver.go is the data-path discovery of remote clusters
// (those an extension serves through the remote provider) — the GVR source of
// every replica that serves a remote cluster's requests.
//
// WHY A THIRD OWNER. The installed remote discovery cache (an extension's,
// InstallRemoteDiscovery) is filled on one replica only, while ListResources,
// watches, informers and operations of a cluster go to whichever replica the
// routing in front of the replicas picks. Every other replica therefore had no
// discovery for the cluster, and every type outside the static fallback went
// to a live discovery walk on every request. The installed cache keeps its own
// lifecycle (streams, generations, revocation); this resolver neither reads nor
// writes it (one owner per cache). ParseGVR asks the installed cache
// first, so the replica that fills it holds a snapshot here only for a type that cache misses
// (a CRD newer than its fill, an unknown type); idle eviction drops it.
//
// WHAT IT HOLDS. One immutable DiscoverySnapshot per remote cluster this replica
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
// FRESHNESS AND FAILURES (config.ClusterManagerConfig):
//   - a type missing from a snapshot at least MissRefreshInterval old refetches
//     it — a new CRD appears within the interval, and an unknown type costs at
//     most one fetch per interval;
//   - a hit on a snapshot older than MaxAge refreshes it in the background;
//     the hit is answered from the current snapshot;
//   - after a failed fill, lookups that need a fetch get the same failure for
//     one SCOUT_DISCOVERY_TIMEOUT without a new one (a dead tunnel is not hit
//     by every request of a UI fan-out), and a background refresh waits
//     MissRefreshInterval.
//
// CLEANUP. An entry nobody used for IdleTTL is dropped by its own timer (no
// janitor goroutine); an entry that never got a snapshot lives only through
// its failure hold-back, so lookups for unknown or revoked clusters leave
// nothing behind for long. An entry is never dropped while its fill runs. The
// extension's credential lifecycle drops an entry on a non-routine
// invalidation (InvalidateRemoteDiscovery). Stop drops everything for good, cancels the fills
// and waits for them. A zero MaxAge or IdleTTL (a ClusterManagerConfig built
// without Validate, as some tests do) disables that rule.
package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// remoteDiscoveryFetch fetches one cluster's discovery without touching any
// cache. The production fetch builds a private discovery client, fetches and
// closes it (fetchRemoteDiscovery).
type remoteDiscoveryFetch func(ctx context.Context, clusterID string) (*DiscoverySnapshot, error)

type remoteDiscoveryResolver struct {
	fetch  remoteDiscoveryFetch
	logger *logpkg.Logger
	now    func() time.Time

	missRefresh time.Duration
	maxAge      time.Duration
	idleTTL     time.Duration
	retryHold   time.Duration // failure hold-back: SCOUT_DISCOVERY_TIMEOUT

	ctx    context.Context // cancelled by stop: in-flight fills give up
	cancel context.CancelFunc
	wg     sync.WaitGroup // fills; Add only under mu while !stopped

	mu      sync.Mutex
	entries map[string]*remoteDiscoveryEntry
	stopped bool
}

// remoteDiscoveryEntry is one cluster's state. Guarded by the resolver's mu.
type remoteDiscoveryEntry struct {
	key       string
	snapshot  *DiscoverySnapshot // nil until the first successful fill
	fetchedAt time.Time
	failedAt  time.Time // last failed fill; zero after a success
	lastErr   error     // cause of the last failed fill
	lastUsed  time.Time
	fill      *remoteDiscoveryFill // in flight; nil otherwise
	idle      *time.Timer          // nil when IdleTTL is disabled
}

// remoteDiscoveryFill is one in-flight fetch. snapshot and err are written once,
// before done closes, and read only after it. waiters is guarded by the
// resolver's mu.
type remoteDiscoveryFill struct {
	done     chan struct{}
	snapshot *DiscoverySnapshot
	err      error
	waiters  int
}

func newRemoteDiscoveryResolver(fetch remoteDiscoveryFetch, cfg *config.ClusterManagerConfig, logger *logpkg.Logger) *remoteDiscoveryResolver {
	ctx, cancel := context.WithCancel(context.Background())
	return &remoteDiscoveryResolver{
		fetch: fetch, logger: logger, now: time.Now,
		missRefresh: cfg.RemoteDiscoveryMissRefreshInterval,
		maxAge:      cfg.RemoteDiscoveryMaxAge,
		idleTTL:     cfg.RemoteDiscoveryIdleTTL,
		retryHold:   cfg.DiscoveryTimeout,
		ctx:         ctx, cancel: cancel,
		entries: make(map[string]*remoteDiscoveryEntry),
	}
}

// current returns clusterID's snapshot, or nil when this replica holds none.
// It never fetches and never waits; a snapshot older than MaxAge starts a
// background refresh. Nil-safe.
func (r *remoteDiscoveryResolver) current(clusterID string) *DiscoverySnapshot {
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
		r.startFillLocked(entry, "max-age")
	}
	return entry.snapshot
}

// refresh returns a snapshot to look a missing type up in: the current one
// when it is younger than MissRefreshInterval (the type is then simply not
// served), otherwise the result of a fill — joined if one is in flight. Within
// the failure hold-back it returns the last failure without fetching. It waits
// for the fill no longer than ctx. Errors wrap ErrDiscoveryUnavailable.
// Nil-safe.
func (r *remoteDiscoveryResolver) refresh(ctx context.Context, clusterID string) (*DiscoverySnapshot, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: remote cluster discovery is not available on this replica", ErrDiscoveryUnavailable)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: waiting for discovery of %s: %w", ErrDiscoveryUnavailable, clusterID, err)
	}
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return nil, fmt.Errorf("%w: remote cluster discovery is stopped", ErrDiscoveryUnavailable)
	}
	now := r.now()
	entry := r.entryLocked(clusterID, now)
	entry.lastUsed = now
	fill := entry.fill
	if fill == nil {
		switch {
		case entry.snapshot != nil && now.Sub(entry.fetchedAt) < r.missRefresh:
			snapshot := entry.snapshot
			r.mu.Unlock()
			return snapshot, nil
		case entry.lastErr != nil && now.Sub(entry.failedAt) < r.retryHold:
			err := entry.lastErr
			r.mu.Unlock()
			return nil, fmt.Errorf("%w: discovery of %s failed moments ago: %w", ErrDiscoveryUnavailable, clusterID, err)
		}
		fill = r.startFillLocked(entry, "miss")
	}
	fill.waiters++
	r.mu.Unlock()

	select {
	case <-fill.done:
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: waiting for discovery of %s: %w", ErrDiscoveryUnavailable, clusterID, ctx.Err())
	}
	if fill.err != nil {
		return nil, fmt.Errorf("%w: discovery of %s: %w", ErrDiscoveryUnavailable, clusterID, fill.err)
	}
	return fill.snapshot, nil
}

// entryLocked returns clusterID's entry, creating it (with its idle timer)
// when absent. CALLER HOLDS mu and has checked !stopped.
func (r *remoteDiscoveryResolver) entryLocked(clusterID string, now time.Time) *remoteDiscoveryEntry {
	if entry := r.entries[clusterID]; entry != nil {
		return entry
	}
	entry := &remoteDiscoveryEntry{key: clusterID, lastUsed: now}
	if r.idleTTL > 0 {
		entry.idle = time.AfterFunc(r.idleTTL, func() { r.expireIdle(entry) })
	}
	r.entries[clusterID] = entry
	return entry
}

// startFillLocked starts the entry's single fill. CALLER HOLDS mu, has checked
// !stopped and that entry.fill is nil.
func (r *remoteDiscoveryResolver) startFillLocked(entry *remoteDiscoveryEntry, reason string) *remoteDiscoveryFill {
	fill := &remoteDiscoveryFill{done: make(chan struct{})}
	entry.fill = fill
	r.wg.Add(1)
	go r.runFill(entry, fill, reason)
	return fill
}

// errEmptyDiscovery: an answer without a single resource cannot be a real
// cluster's discovery (a tunnel that dropped mid-walk, a broken proxy).
var errEmptyDiscovery = errors.New("discovery returned no resources")

func (r *remoteDiscoveryResolver) runFill(entry *remoteDiscoveryEntry, fill *remoteDiscoveryFill, reason string) {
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
	if entry.fill == fill {
		entry.fill = nil
	}
	waiters := fill.waiters
	installed := !r.stopped && r.entries[entry.key] == entry
	if installed {
		now := r.now()
		if err == nil {
			entry.snapshot, entry.fetchedAt, entry.failedAt, entry.lastErr = snapshot, now, time.Time{}, nil
		} else {
			entry.failedAt, entry.lastErr = now, err
			if entry.snapshot == nil && entry.idle != nil {
				// Nothing to keep: the entry lives only through its hold-back.
				entry.idle.Reset(r.retryHold)
			}
		}
	}
	r.mu.Unlock()

	fill.snapshot, fill.err = snapshot, err
	close(fill.done)
	r.logFill(entry.key, reason, snapshot, err, installed, waiters, r.now().Sub(started))
}

func (r *remoteDiscoveryResolver) logFill(clusterID, reason string, snapshot *DiscoverySnapshot, err error,
	installed bool, waiters int, took time.Duration) {
	fields := map[string]any{
		"cluster_id": clusterID, "reason": reason, "took": took.String(),
		"installed": installed, "waiters": waiters,
	}
	if err != nil {
		fields["error"] = err.Error()
		r.logger.TypedWithFields(logpkg.LogTypeKubernetes, fields).Warn("Remote cluster discovery fetch failed on this replica")
		return
	}
	fields["resource_count"] = snapshot.ResourceCount()
	fields["partial"] = snapshot.Partial()
	r.logger.TypedWithFields(logpkg.LogTypeKubernetes, fields).Info("Remote cluster discovery fetched on this replica")
}

// expireIdle drops entry when it has served its time — IdleTTL without use, or
// the failure hold-back for an entry that never got a snapshot — and otherwise
// re-arms its timer for the remainder. An entry whose fill is running is kept.
// Runs on the timer's goroutine.
func (r *remoteDiscoveryResolver) expireIdle(entry *remoteDiscoveryEntry) {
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
		Debug("Idle remote cluster discovery dropped on this replica")
}

// invalidate drops clusterID's entry: the next lookup fetches again. A fill in
// flight finishes for its waiters, but its result is not installed. Nil-safe.
func (r *remoteDiscoveryResolver) invalidate(clusterID string) {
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
		Info("Remote cluster discovery invalidated on this replica")
}

// stop drops every entry, cancels the fills and waits for them. Terminal:
// there is no restart. Idempotent and nil-safe; afterwards current answers nil
// and refresh fails.
func (r *remoteDiscoveryResolver) stop() {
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
