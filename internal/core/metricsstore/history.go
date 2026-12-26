// history.go — the usage history of one object on a detail page:
// CPU and memory of a pod, a workload's pods (past ReplicaSets and CronJob
// runs included), a namespace's pods, a node, the whole cluster (Cluster
// Dashboard); a claim's fill and its forecast; requests and limits and restart
// marks when kube-state-metrics is in the store.
//
// Source. A history uses the store the cluster's entry already knows and
// never collects Cluster Dashboard for it: while an endpoint is known it is used
// as is, a fill running or not. Only a cluster with no
// known store goes through Get — detection, backoff, "detecting" — like
// Cluster Dashboard.
//
// Failures. The store answering with a refusal of
// its own (the query was too heavy, its answer too large) means the store is
// alive: the history says "too large" and nothing else changes — unless the
// query has a lighter one to fall back on (historyQuery.lighter). The store not
// answering (no endpoints, the proxy cannot reach it, a transport failure)
// marks the entry's result stale — at most once per RetryBackoffMin since it
// was collected — so the next request starts an ordinary fill: a collection
// from the known store, and a detection only if that fails. Cluster Dashboard
// keeps the previous result meanwhile; a store really gone ends in "none" and
// the history's section disappears.
//
// Work. One flight per history key (the object, its window, the step-aligned
// end, its pod pattern); at most MaxConcurrent flights per cluster, a request
// past them waits up to BusyWait (at most MaxWaiting of them) and is refused
// as busy. One pod-set build per object at a time; the current pods are read
// only for a history without kube-state-metrics. Flights and builds run on
// the store's context with the cluster's base identity, never the caller's.
package metricsstore

import (
	"context"
	"errors"
	"hash/fnv"
	"time"
)

// ErrHistoryBusy: too many histories are being computed for the cluster.
var ErrHistoryBusy = errors.New("too many usage histories are being computed for this cluster")

// HistoryUnavailableError: the store or the cluster did not answer; the
// store is being checked again and the client should retry shortly.
type HistoryUnavailableError struct{ Err error }

func (e *HistoryUnavailableError) Error() string {
	return "usage history unavailable: " + e.Err.Error()
}
func (e *HistoryUnavailableError) Unwrap() error { return e.Err }

// HistoryRequest asks for one object's history.
type HistoryRequest struct {
	Target Target
	Window time.Duration
	// Fallback reads the object's pods with the caller's own credentials
	// when the cluster's base identity is refused; nil for none.
	Fallback WorkloadReader
}

// RequestsSource says where a history's requests and limits come from.
type RequestsSource int

const (
	RequestsNone RequestsSource = iota
	// RequestsHistory: series over time from kube-state-metrics.
	RequestsHistory
	// RequestsCurrent: the sums of the current pods only (History.Current).
	RequestsCurrent
)

// Series is one metric's values on the history's points; NaN is no value.
type Series struct {
	Metric Metric
	Values []float64
}

// History is one object's usage history. Never mutated once returned: it may
// be served to every viewer of the object from the cache.
type History struct {
	Status Status
	Reason string // StatusNone only

	Start  time.Time
	Step   time.Duration
	Points int
	Series []Series

	Restarts          []RestartEvent
	RestartsAvailable bool

	RequestsSource RequestsSource
	Current        *Resources // the current pods' sums; nil when unknown

	// PodsKnownSince: before it the object's older pods are not named (a
	// Deployment's ReplicaSets beyond the ones kept); zero when complete.
	PodsKnownSince time.Time
	// PodsUnknown: the object's pods cannot be named — nobody may list the
	// Deployment's ReplicaSets; no series for that reason, not for lack of data.
	PodsUnknown bool

	FullIn      time.Duration // a claim's forecast
	HasForecast bool

	// Partial: a secondary query failed (kube-state-metrics, the forecast,
	// the node's disk); the main series are there, the cluster's perhaps
	// without the nodes that are gone.
	Partial bool
	// TooLarge: the store refused the window for this object (too heavy, an
	// answer too large); no series.
	TooLarge bool

	// Node groups (node_groups.go): their series instead of Series.
	Groups []NodeGroup
	// GroupsTotal counts the groups found, Groups holds at most maxNodeGroups.
	GroupsTotal int
	// LabelsSince: before it the store does not have the labels grouped by, so
	// there is no data; zero when it has them over the whole window.
	LabelsSince time.Time
	// LabelsPending: the store has just got the labels, after the window's last
	// point; no groups yet.
	LabelsPending bool
}

// historySource is the store a history reads and the entry it belongs to.
type historySource struct {
	result   *Result
	endpoint Endpoint
	gen      uint64     // 0: not tied to an entry (no markStale, no caching)
	nodes    *nodeIndex // the entry's node index (the cluster's history); nil when unknown
	// scrapeInterval of the store's container series; 0 when unknown.
	scrapeInterval time.Duration
}

// historyPlan is what a flight computes: its queries and how to assemble them.
type historyPlan struct {
	kind     TargetKind
	w        historyWindow
	queries  []historyQuery
	set      *podSet        // pod kinds and a namespace
	fallback WorkloadReader // the caller's reads for the current pods
	nodes    *nodeIndex     // the cluster's history
	family   Family         // the cluster's history: the node family queried
}

// History returns the usage history of req's object. Errors: ErrHistoryBusy,
// a *HistoryUnavailableError, or ctx's. ctx bounds only the wait.
func (s *Store) History(ctx context.Context, clusterID string, req HistoryRequest) (*History, error) {
	src := s.source(ctx, clusterID)
	if src.result.Status != StatusStore {
		return &History{Status: src.result.Status, Reason: src.result.Reason}, nil
	}
	now := s.opts.Now()
	w := newHistoryWindow(req.Window, now, s.opts.Config).forStore(src)
	empty := &History{Status: StatusStore, Start: w.r.Start, Step: w.r.Step, Points: w.points}

	queries, set, err := s.planHistory(ctx, clusterID, src, req, w, now)
	if err != nil {
		return nil, &HistoryUnavailableError{Err: err}
	}
	if len(queries) == 0 {
		// Nothing of the object in the store: a node it does not cover, no
		// volume stats, pods nobody may name.
		empty.PodsUnknown = set != nil && set.unknown
		return empty, nil
	}

	target := req.Target
	key := historyKey{
		cluster: clusterID, gen: src.gen, kind: target.Kind, namespace: target.Namespace, name: target.Name,
		uid: target.UID, window: int64(req.Window / time.Second), end: w.r.End.Unix(),
	}
	if set != nil {
		key.pattern = hashPattern(set.pattern)
	}
	plan := historyPlan{
		kind: target.Kind, w: w, queries: queries, set: set, fallback: req.Fallback,
		nodes: src.nodes, family: src.result.CPUMemoryFamily,
	}
	history, err := s.historyFlight(ctx, key, func(ctx context.Context) (*History, error) {
		return s.computeHistory(ctx, clusterID, src.endpoint, plan)
	})
	if err != nil {
		return s.historyFailure(ctx, clusterID, src, empty, err)
	}
	return history, nil
}

// errPodSetBusy: the pod set of the object is being built; the wait ended.
var errPodSetBusy = errors.New("the object's pods are still being read")

// planHistory returns the queries of req's object (none when the store has
// nothing of it) and, for pods, their pod set.
func (s *Store) planHistory(ctx context.Context, clusterID string, src historySource, req HistoryRequest, w historyWindow, now time.Time) ([]historyQuery, *podSet, error) {
	target := req.Target
	switch target.Kind {
	case TargetNode:
		matcher, covered := src.result.nodeMatchers[target.Name]
		if !covered {
			return nil, nil, nil
		}
		return nodeQueries(src.result.CPUMemoryFamily, matcher, w), nil, nil
	case TargetPVC:
		if !src.result.PVCFamily {
			return nil, nil, nil
		}
		return pvcQueries(target.Namespace, target.Name, w, s.opts.Config.History.ForecastWindow), nil, nil
	case TargetCluster:
		return clusterQueries(src.result.CPUMemoryFamily, w), nil, nil
	}
	set, err := s.podSetFor(ctx, clusterID, src.gen, req, now)
	switch {
	case err != nil:
		return nil, nil, err
	case target.Kind == TargetNamespace:
		return podQueries(target.Namespace, "", w), set, nil // every pod of it: no pattern
	case set.pattern == "":
		return nil, set, nil
	}
	return podQueries(target.Namespace, set.pattern, w), set, nil
}

// historyFailure answers a failed flight (see the file comment).
func (s *Store) historyFailure(ctx context.Context, clusterID string, src historySource, empty *History, err error) (*History, error) {
	var queryErr *QueryError
	switch {
	case errors.Is(err, ErrHistoryBusy), ctx.Err() != nil:
		return nil, err
	case errors.As(err, &queryErr) && tooLarge(queryErr):
		empty.TooLarge = true
		return empty, nil
	case errors.As(err, &queryErr) && queryErr.FromStore:
		// The store answered with another failure: it is alive, nothing to
		// re-check; the client retries.
		return nil, &HistoryUnavailableError{Err: err}
	}
	s.markStale(clusterID, src.gen, src.endpoint)
	return nil, &HistoryUnavailableError{Err: err}
}

// tooLarge: the store refused the query as too heavy for it (422 too many
// samples; a 503 / 504 when its own timeout ran out) or its answer was past
// MaxResponseBytes. A 503 sooner is a busy or starting store.
func tooLarge(err *QueryError) bool {
	return err.Oversized || err.TimedOut || (err.FromStore && err.Code == 422)
}

// source returns the store a history reads (see the file comment).
func (s *Store) source(ctx context.Context, clusterID string) historySource {
	now := s.opts.Now()
	if !s.opts.Config.Enabled {
		return historySource{result: noneResult(ReasonDisabled, "", now)}
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return historySource{result: noneResult(ReasonUnavailable, "shutting down", now)}
	}
	e, unwatch, needWatch := s.touchLocked(clusterID, now)
	if e.endpoint != nil && e.result != nil && !e.staleMarked {
		if e.inflight == nil && now.Sub(e.result.CollectedAt) >= s.opts.Config.RedetectInterval {
			// Not waited for: a page that only shows histories still gets the
			// cluster's new nodes and a re-detection now and then.
			s.startFillLocked(clusterID, e)
		}
		src := historySource{result: e.result, endpoint: *e.endpoint, gen: e.gen, nodes: e.nodes, scrapeInterval: e.scrapeInterval}
		s.mu.Unlock()
		s.afterUnlock(unwatch, needWatch, clusterID)
		return src
	}
	s.mu.Unlock()
	s.afterUnlock(unwatch, needWatch, clusterID)

	result := s.Get(ctx, clusterID)
	src := historySource{result: result}
	if result.Status == StatusStore {
		src.endpoint = result.Endpoint
		s.mu.Lock()
		if e := s.entries[clusterID]; e != nil && e.endpoint != nil && *e.endpoint == result.Endpoint {
			src.gen, src.nodes, src.scrapeInterval = e.gen, e.nodes, e.scrapeInterval
		}
		s.mu.Unlock()
	}
	return src
}

// markStale marks the entry gen of clusterID stale when it still uses
// endpoint and its result was collected RetryBackoffMin ago or more: a
// history that fails on every retry does not start a fill each time.
func (s *Store) markStale(clusterID string, gen uint64, endpoint Endpoint) {
	if gen == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[clusterID]
	if e == nil || e.gen != gen || e.endpoint == nil || *e.endpoint != endpoint ||
		e.result == nil || e.result.Status != StatusStore {
		return
	}
	if s.opts.Now().Sub(e.result.CollectedAt) < s.opts.Config.RetryBackoffMin {
		return
	}
	e.staleMarked = true
}

// podSetFor returns the object's pod set, cached for PodSetTTL. One build per
// object at a time, on the store's context with the cluster's base
// identity (Open), the caller's fallback reads where that is refused; ctx
// bounds only the wait.
func (s *Store) podSetFor(ctx context.Context, clusterID string, gen uint64, req HistoryRequest, now time.Time) (*podSet, error) {
	cfg := s.opts.Config
	key := podSetKey{cluster: clusterID, gen: gen, kind: req.Target.Kind, namespace: req.Target.Namespace, name: req.Target.Name, uid: req.Target.UID}
	s.history.mu.Lock()
	cached, ok := s.history.podSets.Get(key)
	s.history.mu.Unlock()
	if ok && now.Sub(cached.builtAt) < cfg.History.PodSetTTL {
		return cached, nil
	}
	build := s.history.podSetBuilds.DoChan(key.String(), func() (any, error) {
		buildCtx, cancel := context.WithTimeout(s.ctx, cfg.History.ReadTimeout)
		defer cancel()
		_, cluster, release, err := s.opts.Open(buildCtx, clusterID)
		if err != nil {
			return nil, err
		}
		defer release()
		limits := podSetLimits{maxRevisions: cfg.History.MaxRevisions, maxPatternBytes: cfg.History.MaxPatternBytes}
		set, err := buildPodSet(buildCtx, cluster, req.Fallback, req.Target, limits, now)
		if err != nil {
			return nil, err
		}
		if gen != 0 {
			s.mu.Lock()
			if e := s.entries[clusterID]; e != nil && e.gen == gen && !s.closed {
				s.history.mu.Lock()
				s.history.podSets.Add(key, set)
				s.history.mu.Unlock()
			}
			s.mu.Unlock()
		}
		return set, nil
	})
	select {
	case result := <-build:
		if result.Err != nil {
			return nil, result.Err
		}
		return result.Val.(*podSet), nil
	case <-ctx.Done():
		return nil, errPodSetBusy
	}
}

// currentFor returns the sums of set's current pods, reusing them for
// PodSetTTL; nil when they cannot be read.
func (s *Store) currentFor(ctx context.Context, set *podSet, base, fallback WorkloadReader) *Resources {
	now := s.opts.Now()
	s.history.mu.Lock()
	current, at := set.current, set.currentAt
	s.history.mu.Unlock()
	if current != nil && now.Sub(at) < s.opts.Config.History.PodSetTTL {
		return current
	}
	current = readCurrent(ctx, readersOf(base, fallback), set)
	if current != nil {
		s.history.mu.Lock()
		set.current, set.currentAt = current, now
		s.history.mu.Unlock()
	}
	return current
}

// historyFlight returns the cached history of key, or joins or starts its
// flight and waits for it at most until ctx ends. With the cluster's slots
// all taken and MaxWaiting flights already waiting for one, a new flight is
// refused at once.
func (s *Store) historyFlight(ctx context.Context, key historyKey, compute func(context.Context) (*History, error)) (*History, error) {
	cfg := s.opts.Config.History
	cache := s.history
	cache.mu.Lock()
	if cached, ok := cache.results.Get(key); ok {
		cache.mu.Unlock()
		return cached, nil
	}
	f := cache.flights[key]
	if f == nil {
		slots := cache.slotsLocked(key.cluster, cfg.MaxConcurrent)
		if len(slots.running) == cap(slots.running) && slots.waiting >= cfg.MaxWaiting {
			cache.mu.Unlock()
			return nil, ErrHistoryBusy
		}
		slots.waiting++
		f = &historyFlight{done: make(chan struct{})}
		cache.flights[key] = f
		cache.mu.Unlock()
		go s.runHistoryFlight(key, f, slots, compute)
	} else {
		cache.mu.Unlock()
	}
	select {
	case <-f.done:
		return f.history, f.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// runHistoryFlight computes one history in a slot of its cluster and
// publishes it — into the cache only while the cluster's entry is the one the
// key names (Store.mu, then the cache lock).
func (s *Store) runHistoryFlight(key historyKey, f *historyFlight, slots *clusterSlots, compute func(context.Context) (*History, error)) {
	var history *History
	var err error
	acquired := false
	timer := time.NewTimer(s.opts.Config.History.BusyWait)
	select {
	case slots.running <- struct{}{}:
		acquired = true
	case <-timer.C:
		err = ErrHistoryBusy
	case <-s.ctx.Done():
		err = s.ctx.Err()
	}
	timer.Stop()
	s.history.mu.Lock()
	slots.waiting--
	s.history.mu.Unlock()
	if acquired {
		ctx, cancel := context.WithTimeout(s.ctx, s.opts.Config.History.Timeout+s.opts.Config.History.ReadTimeout)
		history, err = compute(ctx)
		cancel()
		<-slots.running
	}

	s.mu.Lock()
	e := s.entries[key.cluster]
	current := !s.closed && e != nil && e.gen == key.gen
	s.history.mu.Lock()
	if err == nil && current {
		if key.kind == TargetNodeGroups {
			s.history.addNewestLocked(key, history)
		} else {
			s.history.results.Add(key, history)
		}
	}
	delete(s.history.flights, key)
	f.history, f.err = history, err
	close(f.done)
	s.history.mu.Unlock()
	s.mu.Unlock()
}

// computeHistory runs the plan's queries and assembles the history.
func (s *Store) computeHistory(ctx context.Context, clusterID string, endpoint Endpoint, plan historyPlan) (*History, error) {
	query, cluster, release, err := s.opts.Open(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	defer release()
	w, set := plan.w, plan.set
	answers := runQueries(ctx, query, endpoint, w, plan.queries)
	if answers.failedMain != nil {
		return nil, answers.failedMain
	}
	cfg := s.opts.Config.History
	history := &History{
		Status: StatusStore, Start: w.r.Start, Step: w.r.Step, Points: w.points,
		Partial: answers.failedAux != nil,
	}
	add := func(metric Metric, series []RangeSeries) {
		if len(series) > 0 {
			history.Series = append(history.Series, Series{Metric: metric, Values: values(series, w)})
		}
	}
	if plan.kind == TargetCluster {
		if plan.family == FamilyCAdvisor {
			add(MetricCPU, answers.cpu) // summed by the store (clusterQueries)
			add(MetricMemory, answers.memory)
		} else {
			nodeOf := clusterNodeOf(answers, plan.nodes, w)
			history.Series = append(history.Series,
				Series{Metric: MetricCPU, Values: sumNodes(answers.cpu, nodeOf, w)},
				Series{Metric: MetricMemory, Values: sumNodes(answers.memory, nodeOf, w)})
		}
		if len(answers.requests) > 0 {
			cpuRequests, memoryRequests := byResource(answers.requests)
			history.RequestsSource = RequestsHistory
			add(MetricCPURequests, cpuRequests)
			add(MetricMemoryRequests, memoryRequests)
		}
		return history, nil
	}
	add(MetricCPU, answers.cpu)
	add(MetricMemory, answers.memory)
	add(MetricFSUsed, answers.fsUsed)
	add(MetricFSCapacity, answers.fsCapacity)
	add(MetricPVCUsed, answers.pvcUsed)
	add(MetricPVCCapacity, answers.pvcCapacity)
	history.FullIn, history.HasForecast = forecast(answers.freeSlope, answers.freeBytes, cfg.ForecastHorizon)

	if set != nil {
		history.PodsKnownSince = set.knownSince
		cpuRequests, memoryRequests := byResource(answers.requests)
		cpuLimits, memoryLimits := byResource(answers.limits)
		// KSM is there for these pods when it has their requests or their
		// restart counters: BestEffort pods have no request series, yet their
		// requests (none) are known over time. Only without KSM are
		// the current pods read.
		ksm := len(answers.requests) > 0 || len(answers.restarts) > 0
		switch {
		case ksm:
			history.RequestsSource = RequestsHistory
			add(MetricCPURequests, cpuRequests)
			add(MetricMemoryRequests, memoryRequests)
			add(MetricCPULimits, cpuLimits)
			add(MetricMemoryLimits, memoryLimits)
		default:
			if history.Current = s.currentFor(ctx, set, cluster, plan.fallback); history.Current != nil {
				history.RequestsSource = RequestsCurrent
			}
		}
		history.RestartsAvailable = len(answers.restarts) > 0
		if len(answers.restarts) > cfg.MaxRestartSeries {
			history.Partial = true // too many containers to mark; the counters are not read
		} else {
			history.Restarts = restartEvents(answers.restarts, answers.oom, cfg.MaxEvents)
		}
	}
	return history, nil
}

// hashPattern keys a history by its pod pattern.
func hashPattern(pattern string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(pattern)) // never fails
	return h.Sum64()
}
