// store.go — the per-cluster cache of results and the fills behind it.
//
// One entry per cluster someone asked about. A request is served from the
// entry's result while it is younger than CacheTTL; otherwise it starts a fill
// (or joins the one running — one fill per cluster at a time) and waits for it
// at most DetectWait, then answers with the previous result if it is still
// fresh, else "detecting". The fill runs on its own context derived from
// context.Background() with FillTimeout: neither the identity nor the
// cancellation of the request that started it reaches the cluster or the
// other waiters. A fill detects the store when none is known or
// the last detection is older than RedetectInterval, else collects from the
// known one and detects again only if that fails.
//
// A fill that found nothing usable backs off: the entry keeps serving its
// "none" result until retryAt (RetryBackoffMin, doubling up to
// RetryBackoffMax), so a broken or absent store is not probed per request.
//
// Each fill works over the cluster's node index (names and addresses, from
// the API) so that only this cluster's nodes and claims are kept. The index is
// built when missing or older than RedetectInterval, and rebuilt when a series
// names an unknown node, at most once per RetryBackoffMin.
//
// Lifecycle: no background goroutine besides a fill, bounded by FillTimeout,
// and a usage-history flight with its queries (history.go), bounded by the
// history timeouts; Close cancels both. Entries idle for IdleTTL are swept
// lazily on requests; Invalidate drops a cluster's entry (credential change,
// kubeconfig change, cluster removed), Close drops them all. Neither a fill
// that outlived its entry nor one cut by Close calls back into the cluster
// layer.
//
// The usage history (history.go) reads the store an entry knows and
// keeps the entry alive like Get does. Each entry has a generation, so a
// history computed for an entry since replaced is not cached; a history that
// finds the store unreachable marks the entry's result stale, which makes the
// next request check the store while the result keeps serving as the
// previous one. Locks: s.mu before the history cache's lock, and no call out
// of the package under either.
package metricsstore

import (
	"context"
	"sync"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// queriesPerCollection bounds the API calls of one collection (the cluster
// check, both families tried, disk, kubelets, PVC, a page of nodes). The
// fill's client gets this rate and twice this burst, so a collection is not
// throttled by client-go's default 5 QPS while a detection of several
// candidates still is.
const queriesPerCollection = 16

// Opener opens the clients of one fill on the cluster's base identity and
// returns their release, never nil on success. ctx carries no caller identity.
type Opener func(ctx context.Context, clusterID string) (Querier, Cluster, func(), error)

// RestConfigSource gives a cluster's base-identity rest.Config and its
// release (kubernetes.ClusterManager.BackgroundRestConfig).
type RestConfigSource func(ctx context.Context, clusterID string) (*rest.Config, func(), error)

// NewKubeOpener opens fills through the API server of each cluster.
func NewKubeOpener(source RestConfigSource, cfg config.MetricsStoreConfig) Opener {
	return func(ctx context.Context, clusterID string) (Querier, Cluster, func(), error) {
		restConfig, release, err := source(ctx, clusterID)
		if err != nil {
			return nil, nil, nil, err
		}
		restConfig.QPS = queriesPerCollection
		restConfig.Burst = 2 * queriesPerCollection
		client, err := kubernetes.NewForConfig(restConfig)
		if err != nil {
			release()
			return nil, nil, nil, err
		}
		return newProxyQuerier(client, cfg), newKubeCluster(client), release, nil
	}
}

// Options configure a Store.
type Options struct {
	Config config.MetricsStoreConfig
	Open   Opener
	// OnUnauthorized, when set, is called outside locks after a current fill
	// saw the cluster's API server refuse the base credential (HTTP 401 on its
	// own list calls, never a store's answer) — on Desktop an expired sign-in,
	// which the cluster layer turns into its sign-in state.
	OnUnauthorized func(clusterID string, err error)
	// Watch, when set, subscribes to a cluster's invalidations (credential or
	// kubeconfig change) the first time the cluster is asked about, and
	// returns the unsubscribe. invalidate may be called synchronously from
	// the cluster layer's notification, under its lock: it only drops the
	// entry. Unsubscribing happens later, outside any notification — when the
	// cluster is swept idle or the store closes.
	Watch  func(clusterID string, invalidate func()) (unwatch func())
	Logger *logpkg.Logger
	// Now is for tests; time.Now when nil.
	Now func() time.Time
}

// Store is safe for concurrent use.
type Store struct {
	opts Options

	// ctx is the parent of every fill; Close cancels it.
	ctx    context.Context
	cancel context.CancelFunc

	mu        sync.Mutex
	entries   map[string]*entry
	watched   map[string]func() // cluster → unwatch; outlives an invalidated entry until the sweep
	lastSweep time.Time
	closed    bool
	lastGen   uint64 // the generation of the newest entry

	// history holds the usage histories (history.go); its lock is taken
	// after mu, never before.
	history *historyCache
}

type entry struct {
	// gen tells this entry from one that replaced it after an Invalidate.
	gen        uint64
	lastAccess time.Time
	result     *Result
	inflight   *fill
	// staleMarked: a history query found the store unreachable; the result
	// keeps serving as the previous one while a fill checks the store again.
	// Reset by the next publish.
	staleMarked bool

	// What the last fills learned, carried into the next one.
	endpoint   *Endpoint
	family     Family
	detectedAt time.Time
	nodes      *nodeIndex
	nodesAt    time.Time
	futileAt   time.Time // last index rebuild that left misses (rebuildDue)
	// scrapeInterval of the store's container series, asked at each detection;
	// 0 when unknown (measureScrapeInterval).
	scrapeInterval time.Duration

	retryAt time.Time
	backoff time.Duration
}

type fill struct {
	done   chan struct{}
	result *Result // set before done is closed
}

// fillState is the part of an entry a fill reads, copied under the lock.
type fillState struct {
	endpoint   *Endpoint
	family     Family
	detectedAt time.Time
	nodes      *nodeIndex
	nodesAt    time.Time
	futileAt   time.Time

	scrapeInterval time.Duration
	// matchers of the previous store result, carried for nodes the next
	// collection does not see (carryMatchers).
	matchers map[string]nodeMatcher
}

// fillOutcome is what a fill publishes.
type fillOutcome struct {
	result     *Result
	endpoint   *Endpoint
	family     Family
	detectedAt time.Time
	nodes      *nodeIndex
	nodesAt    time.Time
	futileAt   time.Time
	unauthErr  error

	scrapeInterval time.Duration
}

// NewStore returns an empty store.
func NewStore(opts Options) *Store {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	ctx, cancel := context.WithCancel(context.Background())
	history := opts.Config.History
	return &Store{
		opts: opts, ctx: ctx, cancel: cancel, entries: make(map[string]*entry), watched: make(map[string]func()),
		history: newHistoryCache(history.CacheEntries, history.PodSetEntries),
	}
}

// touchLocked returns the cluster's entry, created when missing, marked as
// accessed now; and what the caller must do after unlocking (afterUnlock).
func (s *Store) touchLocked(clusterID string, now time.Time) (e *entry, unwatch []func(), needWatch bool) {
	unwatch = s.sweepLocked(now)
	e = s.entries[clusterID]
	if e == nil {
		s.lastGen++
		e = &entry{gen: s.lastGen}
		s.entries[clusterID] = e
	}
	_, watched := s.watched[clusterID]
	needWatch = s.opts.Watch != nil && !watched
	if needWatch {
		s.watched[clusterID] = nil // reserved: one subscription per cluster
	}
	e.lastAccess = now
	return e, unwatch, needWatch
}

// Get returns the cluster's current result. ctx bounds only the wait.
func (s *Store) Get(ctx context.Context, clusterID string) *Result {
	now := s.opts.Now()
	if !s.opts.Config.Enabled {
		return noneResult(ReasonDisabled, "", now)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return noneResult(ReasonUnavailable, "shutting down", now)
	}
	e, unwatch, needWatch := s.touchLocked(clusterID, now)
	if result := e.result; result != nil && s.servesLocked(e, result, now) {
		s.mu.Unlock()
		s.afterUnlock(unwatch, needWatch, clusterID)
		return result
	}
	f := e.inflight
	if f == nil {
		f = s.startFillLocked(clusterID, e)
	}
	previous := e.result
	s.mu.Unlock()
	s.afterUnlock(unwatch, needWatch, clusterID)

	timer := time.NewTimer(s.opts.Config.DetectWait)
	defer timer.Stop()
	select {
	case <-f.done:
		return f.result
	case <-ctx.Done():
		return s.whileFilling(previous, now)
	case <-timer.C:
		return s.whileFilling(previous, now)
	}
}

// servesLocked: a result serves while younger than CacheTTL, and a "none"
// result also until its backoff ends; one a history found unreachable
// (staleMarked) does not, so the next request checks the store — and gets
// this result meanwhile, as the previous one (whileFilling).
func (s *Store) servesLocked(e *entry, result *Result, now time.Time) bool {
	if e.staleMarked {
		return false
	}
	if now.Sub(result.CollectedAt) < s.opts.Config.CacheTTL {
		return true
	}
	return result.Status == StatusNone && now.Before(e.retryAt)
}

// whileFilling answers a request that stopped waiting: the previous data if
// still fresh, else "detecting" (the client reads kubelet meanwhile).
func (s *Store) whileFilling(previous *Result, now time.Time) *Result {
	if previous != nil && previous.Status == StatusStore && now.Sub(previous.CollectedAt) <= s.opts.Config.StaleAfter {
		return previous
	}
	return &Result{Status: StatusDetecting, CollectedAt: now}
}

func (s *Store) startFillLocked(clusterID string, e *entry) *fill {
	f := &fill{done: make(chan struct{})}
	e.inflight = f
	state := fillState{
		endpoint: e.endpoint, family: e.family, detectedAt: e.detectedAt,
		nodes: e.nodes, nodesAt: e.nodesAt, futileAt: e.futileAt, scrapeInterval: e.scrapeInterval,
	}
	if e.result != nil && e.result.Status == StatusStore {
		state.matchers = e.result.nodeMatchers
	}
	go s.runFill(clusterID, e, f, state)
	return f
}

func (s *Store) runFill(clusterID string, e *entry, f *fill, state fillState) {
	// s.ctx carries no caller identity; Close cancels it.
	ctx, cancel := context.WithTimeout(s.ctx, s.opts.Config.FillTimeout)
	defer cancel()
	outcome := s.fill(ctx, clusterID, state)

	s.mu.Lock()
	current := s.entries[clusterID] == e && !s.closed
	var previous *Result
	if current {
		previous = e.result
		s.publishLocked(e, outcome)
		f.result = outcome.result
	} else {
		// Invalidated or closed meanwhile: the outcome may describe the
		// cluster as it was; the waiters get "detecting" and ask again.
		f.result = &Result{Status: StatusDetecting, CollectedAt: s.opts.Now()}
	}
	e.inflight = nil
	close(f.done)
	s.mu.Unlock()

	if current {
		s.logChange(clusterID, previous, outcome.result)
		// Only a current fill speaks for the cluster: an invalidated one may
		// have used credentials that were replaced meanwhile.
		if outcome.unauthErr != nil && s.opts.OnUnauthorized != nil {
			s.opts.OnUnauthorized(clusterID, outcome.unauthErr)
		}
	}
}

// fill collects from the known store, or detects one.
func (s *Store) fill(ctx context.Context, clusterID string, state fillState) fillOutcome {
	cfg := s.opts.Config
	now := s.opts.Now()
	query, cluster, release, err := s.opts.Open(ctx, clusterID)
	if err != nil {
		return fillOutcome{result: noneResult(ReasonUnavailable, err.Error(), now)}
	}
	defer release()

	nodes, nodesAt, err := s.nodeIndex(ctx, cluster, state, now)
	if err != nil {
		return fillOutcome{result: noneResult(ReasonUnavailable, "the cluster's nodes could not be listed: "+err.Error(), now)}
	}
	futileAt := state.futileAt
	newCollector := func(endpoint Endpoint, index *nodeIndex) *collector {
		c := &collector{
			query: query, endpoint: endpoint, rateWindow: promDuration(cfg.RateWindow),
			staleAfter: cfg.StaleAfter, now: s.opts.Now, nodes: index,
			onFutileRebuild: func() { futileAt = now },
		}
		if s.rebuildDue(nodesAt, futileAt, now) {
			c.reloadNodes = func(ctx context.Context) (*nodeIndex, error) {
				rebuilt, err := cluster.Nodes(ctx)
				if err == nil {
					nodesAt = now
				}
				return rebuilt, err
			}
		}
		return c
	}

	if state.endpoint != nil && now.Sub(state.detectedAt) < cfg.RedetectInterval {
		result, used, err := newCollector(*state.endpoint, nodes).collect(ctx, state.family)
		if err == nil && coverageOf(result).usable() && result.foreignKubelets == 0 {
			carryMatchers(result, state.matchers, state.family, used)
			return fillOutcome{
				result: result, endpoint: state.endpoint, family: result.CPUMemoryFamily,
				detectedAt: state.detectedAt, nodes: used, nodesAt: nodesAt, futileAt: futileAt,
				scrapeInterval: state.scrapeInterval,
			}
		}
		// The store went away, refused, lost its data or now shows another
		// cluster: look again now. An expired cluster credential shows in the
		// detection's own list calls.
	}

	found := detect(ctx, query, newCollector, cluster, cfg.MaxCandidates, nodes, now)
	out := fillOutcome{
		result: found.result, detectedAt: now, nodes: found.nodes, nodesAt: nodesAt, futileAt: futileAt,
		unauthErr: found.unauthErr,
	}
	if found.result.Status == StatusStore {
		endpoint := found.result.Endpoint
		out.endpoint, out.family = &endpoint, found.result.CPUMemoryFamily
		out.scrapeInterval = measureScrapeInterval(ctx, query, endpoint)
		if state.endpoint != nil && endpoint == *state.endpoint {
			// The same store found again (every RedetectInterval): its quiet
			// nodes keep their matchers too.
			carryMatchers(found.result, state.matchers, state.family, found.nodes)
			if out.scrapeInterval == 0 {
				out.scrapeInterval = state.scrapeInterval
			}
		}
	}
	return out
}

// carryMatchers keeps, from the previous collection of the same store, the
// node matchers this one did not find (the series are gone: a node, or its
// node_exporter, gone quiet) while the node is still in the cluster's index,
// so its history stays reachable. Each family
// is carried on its own; CPU and memory only while their family is the one
// the previous matchers were for. result is not published yet.
func carryMatchers(result *Result, previous map[string]nodeMatcher, previousFamily Family, index *nodeIndex) {
	for node, old := range previous {
		if index != nil && !index.names[node] {
			continue
		}
		matcher := result.nodeMatchers[node]
		changed := false
		if matcher.cpuMem == "" && old.cpuMem != "" && previousFamily == result.CPUMemoryFamily {
			matcher.cpuMem, changed = old.cpuMem, true
		}
		if matcher.fs == "" && old.fs != "" {
			matcher.fs, matcher.mount, changed = old.fs, old.mount, true
		}
		if changed {
			result.nodeMatchers[node] = matcher
		}
	}
}

// rebuildDue: a node index is rebuilt on a miss at most once per
// RetryBackoffMin, and after a rebuild that left misses (hosts outside the
// cluster in the store, unresolvable series) only once per RedetectInterval —
// otherwise every fill of an open cluster would list all its nodes.
func (s *Store) rebuildDue(nodesAt, futileAt, now time.Time) bool {
	cfg := s.opts.Config
	if !nodesAt.IsZero() && now.Sub(nodesAt) < cfg.RetryBackoffMin {
		return false
	}
	return futileAt.IsZero() || now.Sub(futileAt) >= cfg.RedetectInterval
}

// nodeIndex returns the cluster's node index for a fill: the cached one while
// younger than RedetectInterval, else a fresh list. When listing fails the
// previous index is kept, however old (dropping it would let
// every series through). Without one, a refusal (no permission to list nodes
// — Desktop) gives nil, and collections take node names as they come
// (nodes.go); any other failure is an error and the fill uses nothing.
func (s *Store) nodeIndex(ctx context.Context, cluster Cluster, state fillState, now time.Time) (*nodeIndex, time.Time, error) {
	if state.nodes != nil && now.Sub(state.nodesAt) < s.opts.Config.RedetectInterval {
		return state.nodes, state.nodesAt, nil
	}
	index, err := cluster.Nodes(ctx)
	switch {
	case err == nil:
		return index, now, nil
	case state.nodes != nil:
		return state.nodes, state.nodesAt, nil
	case isForbidden(err):
		return nil, time.Time{}, nil
	default:
		return nil, time.Time{}, err
	}
}

func (s *Store) publishLocked(e *entry, outcome fillOutcome) {
	cfg := s.opts.Config
	e.result, e.staleMarked = outcome.result, false
	e.endpoint, e.family, e.detectedAt = outcome.endpoint, outcome.family, outcome.detectedAt
	e.nodes, e.nodesAt, e.futileAt = outcome.nodes, outcome.nodesAt, outcome.futileAt
	e.scrapeInterval = outcome.scrapeInterval
	if outcome.result.Status != StatusNone {
		e.backoff, e.retryAt = 0, time.Time{}
		return
	}
	if e.backoff == 0 {
		e.backoff = cfg.RetryBackoffMin
	} else if e.backoff *= 2; e.backoff > cfg.RetryBackoffMax {
		e.backoff = cfg.RetryBackoffMax
	}
	e.retryAt = outcome.result.CollectedAt.Add(e.backoff)
}

// afterUnlock runs what Get must not do under s.mu: unsubscribing swept
// clusters, subscribing a new one (the cluster layer takes its own lock).
func (s *Store) afterUnlock(unwatch []func(), needWatch bool, clusterID string) {
	for _, fn := range unwatch {
		fn()
	}
	if !needWatch {
		return
	}
	fn := s.opts.Watch(clusterID, func() { s.Invalidate(clusterID) })
	s.mu.Lock()
	_, reserved := s.watched[clusterID]
	keep := reserved && !s.closed
	if keep {
		s.watched[clusterID] = fn
	}
	s.mu.Unlock()
	if !keep && fn != nil {
		fn() // swept or closed while subscribing
	}
}

// sweepLocked drops entries idle for IdleTTL, at most once per CacheTTL, and
// returns the unsubscribes of clusters with no entry left, for the caller to
// run after unlocking.
func (s *Store) sweepLocked(now time.Time) []func() {
	if now.Sub(s.lastSweep) < s.opts.Config.CacheTTL {
		return nil
	}
	s.lastSweep = now
	for clusterID, e := range s.entries {
		if e.inflight == nil && now.Sub(e.lastAccess) >= s.opts.Config.IdleTTL {
			delete(s.entries, clusterID)
			s.history.dropCluster(clusterID)
		}
	}
	var unwatch []func()
	for clusterID, fn := range s.watched {
		if _, live := s.entries[clusterID]; live || fn == nil {
			continue // in use, or still being subscribed
		}
		delete(s.watched, clusterID)
		unwatch = append(unwatch, fn)
	}
	return unwatch
}

// Invalidate forgets a cluster: its result, store, backoff and histories. A
// fill or history running for it publishes nothing. Safe to call from a
// cluster-layer notification: it only drops entries.
func (s *Store) Invalidate(clusterID string) {
	s.mu.Lock()
	delete(s.entries, clusterID)
	s.history.dropCluster(clusterID)
	s.mu.Unlock()
}

// Close drops every entry and subscription and cancels running fills; Get
// answers "unavailable" afterwards. A cancelled fill publishes nothing and
// calls nothing back.
func (s *Store) Close() {
	// closed first, under the lock: a fill finishing now sees it and neither
	// publishes nor calls back; then the running fills end.
	s.mu.Lock()
	s.closed = true
	s.entries = make(map[string]*entry)
	s.history.clear()
	watched := s.watched
	s.watched = make(map[string]func())
	s.mu.Unlock()
	s.cancel()
	for _, fn := range watched {
		if fn != nil {
			fn()
		}
	}
}

// DebugEntry is one cluster's state for /debug/metrics-store.
type DebugEntry struct {
	ClusterID   string     `json:"cluster_id"`
	Status      string     `json:"status"`
	Reason      string     `json:"reason,omitempty"`
	Detail      string     `json:"detail,omitempty"`
	Store       string     `json:"store,omitempty"`
	Family      string     `json:"family,omitempty"`
	Nodes       int        `json:"nodes"`
	PVCFamily   bool       `json:"pvc_family"`
	PVCs        int        `json:"pvcs"`
	Filling     bool       `json:"filling"`
	StaleMarked bool       `json:"stale_marked"`
	Histories   int        `json:"histories"` // cached usage histories
	CollectedAt *time.Time `json:"collected_at,omitempty"`
	DetectedAt  *time.Time `json:"detected_at,omitempty"`
	RetryAt     *time.Time `json:"retry_at,omitempty"`
}

// Debug returns every cluster's state, for diagnostics.
func (s *Store) Debug() []DebugEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]DebugEntry, 0, len(s.entries))
	for clusterID, e := range s.entries {
		item := DebugEntry{
			ClusterID: clusterID, Status: "pending", Filling: e.inflight != nil,
			StaleMarked: e.staleMarked, Histories: s.history.countCluster(clusterID),
		}
		if r := e.result; r != nil {
			item.Status, item.Reason, item.Detail = statusName(r.Status), r.Reason, r.Detail
			item.Nodes, item.PVCFamily, item.PVCs = len(r.Nodes), r.PVCFamily, len(r.PVCs)
			item.CollectedAt = timePtr(r.CollectedAt)
		}
		if e.endpoint != nil {
			item.Store, item.Family = describe(*e.endpoint), string(e.family)
			item.DetectedAt = timePtr(e.detectedAt)
		}
		item.RetryAt = timePtr(e.retryAt)
		out = append(out, item)
	}
	return out
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// logChange logs when a cluster's source changes (store found, lost, moved).
func (s *Store) logChange(clusterID string, previous, current *Result) {
	if s.opts.Logger == nil || current == nil {
		return
	}
	if previous != nil && previous.Status == current.Status && previous.Reason == current.Reason &&
		previous.Endpoint == current.Endpoint && previous.CPUMemoryFamily == current.CPUMemoryFamily {
		return
	}
	fields := map[string]any{"cluster_id": clusterID, "status": statusName(current.Status)}
	if current.Status == StatusStore {
		fields["store"] = describe(current.Endpoint)
		fields["family"] = string(current.CPUMemoryFamily)
		fields["nodes"] = len(current.Nodes)
		fields["pvc_family"] = current.PVCFamily
	} else {
		fields["reason"] = current.Reason
		fields["detail"] = current.Detail
	}
	s.opts.Logger.TypedWithFields(logpkg.LogTypeMetrics, fields).Info("Metrics store source changed")
}

func statusName(status Status) string {
	switch status {
	case StatusStore:
		return "store"
	case StatusDetecting:
		return "detecting"
	default:
		return "none"
	}
}
