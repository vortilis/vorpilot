// scope.go — Scope: one cluster's access picture for one identity (see
// identity.go). What a registry for callers adds — candidates from the
// extension's grants, stale marks — lives in scope_callers.go.
//
// Candidates of Scout's own credential are every namespace when the user may list namespaces,
// else the kubeconfig context namespace plus the client's hints. Each
// candidate gets a SelfSubjectRulesReview (bounded concurrency, per-namespace
// timeout) and a GET of its object, with the scope's own identity. The
// evaluation is lazy, refreshed on a TTL while someone listens, on demand from
// the client, and dropped when idle; hints survive. A subscriber never stays on
// a scope with no evaluation installed or on its way, nor without a deadline:
// Subscribe starts an evaluation the scope lacks, and every run's end arms the
// timer for the earliest deadline (scope_retry.go). A review that fails is not
// an answer: the namespace's last known state is carried over for a bounded
// time, and the evaluation is retried soon.
//
// A refusal observed on a real watch pins (namespace, resource) as refused until
// the next TTL or manual refresh, so a review that over-promises (list without
// watch, an incomplete webhook answer) cannot loop "map allows → watch refuses
// → refresh".
package access

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"

	"vortilis.com/vorpilot/internal/observability/perf"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// NamespaceState is what the caller may do in a candidate namespace.
type NamespaceState int

const (
	// StateUnknown — the review failed; nothing is assumed.
	StateUnknown NamespaceState = iota
	// StateAccessible — the caller may list something there.
	StateAccessible
	// StateNoAccess — nothing to list; also a namespace that does not exist,
	// since the authorizer answers before existence is checked.
	StateNoAccess
	// StateNotFound — the namespace does not exist (only a caller allowed to
	// get namespaces can learn that).
	StateNotFound
)

// NamespaceAccess describes one candidate namespace.
type NamespaceAccess struct {
	Name        string
	State       NamespaceState
	FromContext bool
	Hinted      bool
	// Shared (registry for callers): a candidate only because a RoleBinding there names
	// every authenticated user — its name says nothing the caller's groups
	// were given.
	Shared bool
	// Object is the Namespace as the caller may read it; nil when GET is refused.
	Object *unstructured.Unstructured
}

// View is a Scope's evaluation as the RPC and the namespace list source see it.
type View struct {
	// Limited: the caller may not list namespaces across the cluster.
	Limited          bool
	ContextNamespace string
	Namespaces       []NamespaceAccess
	// Truncated: more candidates than the evaluation limit.
	Truncated bool
	// UnlistedNoAccess (registry for callers): a namespace missing from Namespaces gives the
	// identity nothing to read — its cluster-wide rules read no workload kind
	// Always false for Scout's own credential.
	UnlistedNoAccess bool
	// Problem: why the scope could not be built — a configuration Scout cannot
	// work around; Namespaces is then empty.
	Problem    string
	Generation int64
}

type gvrKey struct {
	namespace string
	gvr       schema.GroupVersionResource
}

type clusterDecision struct {
	allowed bool
	at      time.Time
}

// callerKey keys a per-caller decision: the caller's user (from each call's
// context, never from the scope; "" for Scout's own credential) and the
// resource.
type callerKey struct {
	user string
	gvr  schema.GroupVersionResource
}

type evaluation struct {
	view       View
	rules      map[string]ruleSet
	incomplete map[string]bool
	// probed caches SelfSubjectAccessReview answers for incomplete namespaces.
	probed map[gvrKey]bool
	// runSeq / seenAt: the stale count its run started at and when it was
	// installed; known: when each answered namespace's state was seen; health:
	// what failed; keptWhole: a derivation kept as a whole, with nothing to
	// judge entry by entry (scope_retry.go). Set before install, read-only after.
	runSeq    int64
	seenAt    time.Time
	known     map[string]knownState
	health    evalHealth
	keptWhole bool
}

// evalRun is one evaluation in flight. err is written before done closes; it
// stays nil for a run overtaken by a change of inputs (its waiters go on to
// the next one).
type evalRun struct {
	done   chan struct{}
	err    error
	epoch  int64
	cancel context.CancelFunc
	// staleSeq: the scope's staleSeq when the run started — it covers every
	// stale mark up to it.
	staleSeq int64
	// result: the evaluation this run computed for its waiters, set before done
	// closes unless the run failed, was overtaken or the scope stopped.
	result *evaluation
}

// Scope is one cluster's access picture for one identity (identity.go).
type Scope struct {
	registry  *Registry
	key       scopeKey
	clusterID string
	identity  Identity
	logger    *logpkg.Logger

	// refs and removeTimer belong to the Registry: guarded by registry.mu.
	refs        int
	removeTimer *time.Timer
	// sourceMu guards sourceDetach and sourceGone (grants.go): a callers' scope
	// attaches to its cluster's grants on its first evaluation, the set's or a
	// layer's, and detaches for good when it is removed.
	sourceMu     sync.Mutex
	sourceDetach func()
	sourceGone   bool
	// subjects: the group names candidates are looked up by (callers;
	// registry.subjectsOf). Immutable.
	subjects []string
	// slots bounds the reviews of the scope's evaluations together, the set's
	// and its layers' (ConcurrencyLimit). Immutable.
	slots chan struct{}

	mu       sync.Mutex
	eval     *evaluation
	inFlight *evalRun
	// epoch moves on every change of the inputs (hints, credentials, a manual
	// refresh): an evaluation started under an older epoch is cancelled and
	// not installed.
	epoch int64
	// clearPinsPending: a manual or TTL refresh asked to drop the pins; the
	// next installed (not derived) evaluation does, even if the refresh's own
	// run failed, was overtaken or kept the previous evaluation.
	clearPinsPending bool
	// staleSeq counts stale marks (grant changes, callers); unpin holds,
	// per namespace, the mark that asks to drop its pins — done when an
	// evaluation started at or after that mark is installed.
	staleSeq int64
	unpin    map[string]int64
	// lastManualRefresh: when a manual Refresh last ran (the callers' bound).
	lastManualRefresh time.Time

	pinned map[gvrKey]struct{}
	// caller: may this caller list and watch the resource across the cluster.
	caller map[callerKey]clusterDecision
	// group: may the scope's groups set (callers; group rights only).
	group map[schema.GroupVersionResource]clusterDecision
	// decisionGen moves whenever cached decisions are dropped: an answer
	// reviewed before that is not cached after it.
	decisionGen int64
	// layers: the personal layers of callers whose own bindings add to the
	// set's, by user (scope_personal.go).
	layers      map[string]*personalLayer
	subscribers map[int]*subscriber
	nextSubID   int
	generation  int64
	// timer fires at the earliest deadline of retry that applies
	// (scheduleLocked, scope_retry.go).
	timer *time.Timer
	retry retrySchedule
	// globalMarkSeq: the stale mark of the last change about every namespace —
	// no state seen before it is carried over.
	globalMarkSeq int64
	// partialLoggedAt: when a partial evaluation was last logged.
	partialLoggedAt time.Time
	stopped         bool
}

func newScope(registry *Registry, key scopeKey, identity Identity) *Scope {
	return &Scope{
		registry: registry, key: key, clusterID: key.cluster, identity: identity, logger: registry.logger,
		subjects:    registry.subjectsOf(identity),
		unpin:       make(map[string]int64),
		pinned:      make(map[gvrKey]struct{}),
		caller:      make(map[callerKey]clusterDecision),
		group:       make(map[schema.GroupVersionResource]clusterDecision),
		layers:      make(map[string]*personalLayer),
		subscribers: make(map[int]*subscriber),
		slots:       make(chan struct{}, registry.cfg.ConcurrencyLimit),
	}
}

// ClusterWideList reports whether the caller in ctx may list and watch gvr
// across the cluster, by its own rights (personal bindings included); cached
// per (caller, gvr) for RefreshTTL. known=false when the review failed — what
// that means is the caller's choice (Scout's own credential keeps the
// cluster-wide path, whose reads the API server still authorizes; a registry
// for callers never opens it on that).
//
// In a registry for callers the review runs through the review backend's
// CallerClient, refused unless it impersonates exactly the caller: the answer
// gates data Scout itself read (usage, the namespace limit), so a review sent
// with Scout's own rights — the extension stopped acting as the caller since
// the scope was acquired — must never answer, let alone be cached for the
// caller. Without an identity to review as, the answer is not known.
func (s *Scope) ClusterWideList(ctx context.Context, gvr schema.GroupVersionResource) (allowed, known bool) {
	identity, user, ok := s.registry.identityOf(ctx)
	if !ok {
		return false, false
	}
	key := callerKey{user: user, gvr: gvr}
	s.mu.Lock()
	if decision, ok := s.caller[key]; ok && time.Since(decision.at) < s.registry.cfg.RefreshTTL {
		s.mu.Unlock()
		return decision.allowed, true
	}
	decisionGen := s.decisionGen
	s.mu.Unlock()

	client, err := s.callerReviewClient(ctx, user, identity.Groups)
	if err != nil {
		return false, false
	}
	allowed, err = s.reviewClusterWide(ctx, client, gvr, "caller")
	if err != nil {
		return false, false
	}
	s.mu.Lock()
	sweepDecisions(s.caller, s.registry.cfg.RefreshTTL)
	if s.decisionGen == decisionGen {
		// Not cached across a drop: the binding change may postdate the review.
		s.caller[key] = clusterDecision{allowed: allowed, at: time.Now()}
	}
	s.mu.Unlock()
	return allowed, true
}

// callerReviewClient is the client a caller's own right is reviewed with: the
// review backend's checked CallerClient in a registry for callers, the
// backend's client (Scout's own credential, the kubeconfig user) otherwise.
func (s *Scope) callerReviewClient(ctx context.Context, user string, groups []string) (kubernetes.Interface, error) {
	if s.registry.ForCallers() {
		return s.registry.callers.CallerClient(ctx, s.clusterID, user, groups)
	}
	return s.registry.backend.ClientFor(ctx, s.clusterID)
}

// GroupWideList reports whether the scope's groups set may list and watch gvr
// across the cluster — group rights only, through the review client, so the
// answer holds for everyone in the set (a registry for callers); cached per
// gvr for RefreshTTL. known=false when the review failed; a failure the review
// backend calls a configuration problem (ReviewProblem) is a known no, so the
// caller's own right decides.
func (s *Scope) GroupWideList(ctx context.Context, gvr schema.GroupVersionResource) (allowed, known bool) {
	s.mu.Lock()
	if decision, ok := s.group[gvr]; ok && time.Since(decision.at) < s.registry.cfg.RefreshTTL {
		s.mu.Unlock()
		return decision.allowed, true
	}
	decisionGen := s.decisionGen
	s.mu.Unlock()

	client, err := s.registry.reviewClient(ctx, s.clusterID, s.identity)
	if err != nil {
		return false, false
	}
	allowed, err = s.reviewClusterWide(ctx, client, gvr, "groups")
	switch {
	case err == nil:
	case s.registry.reviewProblem(err) != "":
		// The cluster refuses the review client its review identity — a
		// configuration, not a failure for now: the set's right is simply
		// not confirmed, and the caller's own right decides. The
		// scope's evaluation then reports the problem.
		allowed = false
	default:
		return false, false
	}
	s.mu.Lock()
	if s.decisionGen == decisionGen {
		s.group[gvr] = clusterDecision{allowed: allowed, at: time.Now()}
	}
	s.mu.Unlock()
	return allowed, true
}

// reviewClusterWide asks the authorizer, as client, about list and watch of gvr
// across the cluster; err when it could not answer (never cached).
func (s *Scope) reviewClusterWide(ctx context.Context, client kubernetes.Interface, gvr schema.GroupVersionResource, whose string) (bool, error) {
	reviewCtx, cancel := context.WithTimeout(ctx, s.registry.cfg.SingleTimeout)
	defer cancel()
	allowed, err := canReadAll(reviewCtx, client, "", gvr)
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": s.clusterID, "resource": gvr.String(), "rights": whose, "error": err.Error(),
		}).Debug("Access scope: cluster-wide review could not answer")
		return false, err
	}
	return allowed, nil
}

// sweepDecisions drops expired per-caller decisions: the scope of a busy
// groups set may live for long, and its callers come and go.
func sweepDecisions(decisions map[callerKey]clusterDecision, ttl time.Duration) {
	for key, decision := range decisions {
		if time.Since(decision.at) >= ttl {
			delete(decisions, key)
		}
	}
}

// NamespacesFor returns the namespaces where the caller may list and watch
// gvr, after pinned refusals, in candidate order (the context namespace, the
// hints, then the cluster's by name) and at most MaxNamespaces of them
// (truncated reports the cut). It evaluates the scope if needed.
//
// Decided by gvr's own rules, not by the namespace's State: a namespace where
// the caller may read only this kind (a CRD, roles) still serves this kind's
// table. Only a namespace known not to exist is skipped.
//
// A caller with a personal layer (scope_personal.go) gets its personal
// namespaces first, by its own rules and pins; in the set's namespaces it
// reads with the set's rules plus its baseline. The cut keeps the personal
// ones.
func (s *Scope) NamespacesFor(ctx context.Context, gvr schema.GroupVersionResource) ([]string, bool, error) {
	readable, err := s.ReadableNamespaces(ctx, gvr)
	if err != nil {
		return nil, false, err
	}
	limit := s.registry.cfg.MaxNamespaces
	if limit > 0 && len(readable) > limit {
		return readable[:limit], true, nil
	}
	return readable, false, nil
}

// ReadableNamespaces is NamespacesFor without the MaxNamespaces cut. The cut
// bounds the watches of one NamespaceSetInformer; a reader that only filters
// data it already holds by namespace (Cluster Dashboard PVCs) must see
// every readable namespace, or it would drop rows the caller may read.
func (s *Scope) ReadableNamespaces(ctx context.Context, gvr schema.GroupVersionResource) ([]string, error) {
	s.startIfIdle()
	layerResult, layer, err := s.callerLayer(ctx)
	if err != nil {
		return nil, err
	}
	eval, err := s.ensure(ctx)
	if err != nil {
		return nil, err
	}
	readable, own := s.personalReadable(layerResult, layer, gvr)
	for _, ns := range eval.view.Namespaces {
		if ns.State == StateNotFound || own[ns.Name] || s.isPinned(ns.Name, gvr) {
			continue
		}
		if !layerResult.baselineReads(ns, gvr) && !s.readableIn(ctx, eval, ns.Name, gvr) {
			continue
		}
		readable = append(readable, ns.Name)
	}
	return readable, nil
}

// startIfIdle starts the set's evaluation when none is installed or on its
// way, so a caller's layer and the set's evaluation run side by side, within
// one EvaluationTimeout.
func (s *Scope) startIfIdle() {
	if s.registry.callers == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.stopped && s.eval == nil && (s.inFlight == nil || s.inFlight.epoch != s.epoch) {
		s.startLocked(context.Background(), false)
	}
}

func (s *Scope) isPinned(namespace string, gvr schema.GroupVersionResource) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, pinned := s.pinned[gvrKey{namespace: namespace, gvr: gvr}]
	return pinned
}

// readableIn reads the rules; an incomplete answer that grants nothing falls
// back to an access review, cached for the evaluation's life.
func (s *Scope) readableIn(ctx context.Context, eval *evaluation, namespace string, gvr schema.GroupVersionResource) bool {
	if eval.rules[namespace].readable(gvr) {
		return true
	}
	// Callers: rules only — the same reason as in inspect.
	if !eval.incomplete[namespace] || s.registry.ForCallers() {
		return false
	}
	key := gvrKey{namespace: namespace, gvr: gvr}
	s.mu.Lock()
	answer, cached := eval.probed[key]
	s.mu.Unlock()
	if cached {
		return answer
	}
	client, err := s.registry.backend.ClientFor(ctx, s.clusterID)
	if err != nil {
		return false
	}
	reviewCtx, cancel := context.WithTimeout(ctx, s.registry.cfg.SingleTimeout)
	defer cancel()
	allowed, err := canReadAll(reviewCtx, client, namespace, gvr)
	if err != nil {
		return false
	}
	s.mu.Lock()
	eval.probed[key] = allowed
	s.mu.Unlock()
	return allowed
}

// View returns the evaluation as the caller in ctx sees it — with its
// personal layer merged in, when it has one — evaluating if needed.
func (s *Scope) View(ctx context.Context) (View, error) {
	s.startIfIdle()
	layerResult, _, err := s.callerLayer(ctx)
	if err != nil {
		return View{}, err
	}
	eval, err := s.ensure(ctx)
	if err != nil {
		return View{}, err
	}
	if layerResult == nil {
		return eval.view, nil
	}
	return mergeView(eval, layerResult), nil
}

// ReportForbidden pins (namespace, gvr) as refused until the next TTL or manual
// refresh and notifies subscribers. Never triggers a refresh by itself.
func (s *Scope) ReportForbidden(namespace string, gvr schema.GroupVersionResource) {
	s.mu.Lock()
	key := gvrKey{namespace: namespace, gvr: gvr}
	if _, already := s.pinned[key]; already {
		s.mu.Unlock()
		return
	}
	s.pinned[key] = struct{}{}
	s.generation++
	subscribers := s.subscriberList()
	s.mu.Unlock()
	notify(subscribers)
}

// manualRefreshInterval bounds manual refreshes of a callers' scope: shared by
// every caller of its groups set, it must not let them re-evaluate at will.
const manualRefreshInterval = 30 * time.Second

// Refresh (the client asked) re-evaluates now: it overtakes an evaluation in
// flight, and drops pinned refusals and cluster-wide decisions with the result.
// For callers at most once per manualRefreshInterval: a refresh sooner than that
// does nothing, and View serves the current evaluation. The caller's own
// layer is refreshed too, on its own interval (scope_personal.go).
func (s *Scope) Refresh(ctx context.Context) error {
	s.refreshLayer(ctx)
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return errScopeStopped
	}
	if s.registry.ForCallers() {
		if !s.lastManualRefresh.IsZero() && time.Since(s.lastManualRefresh) < manualRefreshInterval {
			s.mu.Unlock()
			return nil
		}
		s.lastManualRefresh = time.Now()
	}
	s.dropDecisionsLocked()
	s.clearPinsPending = true
	s.advanceEpochLocked()
	run := s.startLocked(ctx, true)
	s.mu.Unlock()
	select {
	case <-run.done:
		return run.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// advanceEpochLocked marks a change of inputs: the evaluation in flight is
// cancelled — its result would not be installed anyway.
// Requires s.mu.
func (s *Scope) advanceEpochLocked() {
	s.epoch++
	if s.inFlight != nil {
		s.inFlight.cancel()
	}
}

// reset drops the evaluation (credentials changed); hints stay. Fast: it runs
// inside the ClusterManager's synchronous invalidation callback.
func (s *Scope) reset() {
	s.mu.Lock()
	s.eval = nil
	s.advanceEpochLocked()
	s.pinned = make(map[gvrKey]struct{})
	s.dropDecisionsLocked()
	s.resetLayersLocked()
	// The deadlines and the fast-retry window start afresh with the next
	// install: nothing seen before the change is carried over.
	s.retry = retrySchedule{}
	s.scheduleLocked()
	s.generation++
	subscribers := s.subscriberList()
	s.mu.Unlock()
	notify(subscribers)
}

// dropDecisionsLocked forgets the cached cluster-wide decisions, the caller's
// and the groups set's. Requires s.mu.
func (s *Scope) dropDecisionsLocked() {
	s.caller = make(map[callerKey]clusterDecision)
	s.group = make(map[schema.GroupVersionResource]clusterDecision)
	s.decisionGen++
}

// ensure returns the current evaluation, or waits for one (starting it when
// none runs) until it finishes or ctx ends, and returns that run's result —
// installed or, for a scope nobody follows that was marked stale meanwhile, not
// (finish). An evaluation overtaken by a change of inputs gives no result; the
// wait goes on with the next one.
func (s *Scope) ensure(ctx context.Context) (*evaluation, error) {
	for {
		s.mu.Lock()
		if s.stopped {
			s.mu.Unlock()
			return nil, errScopeStopped
		}
		if s.eval != nil {
			eval := s.eval
			s.mu.Unlock()
			return eval, nil
		}
		run := s.inFlight
		if run == nil || run.epoch != s.epoch {
			// None runs, or the one running was overtaken: start the current one
			// now rather than wait for a result that will not be used.
			run = s.startLocked(ctx, false)
		}
		s.mu.Unlock()
		select {
		case <-run.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if run.err != nil {
			return nil, run.err
		}
		if run.result != nil {
			// This run's own result, installed or not.
			return run.result, nil
		}
	}
}

// startLocked starts an evaluation in the scope's own context: the caller's
// values (its identity) without its cancellation, bounded by
// EvaluationTimeout. A caller that leaves — a closed stream, a short poll
// budget — therefore never installs a failed evaluation for everyone.
// clearPins (a TTL or manual refresh) drops pinned refusals together with
// installing the result. Requires s.mu.
func (s *Scope) startLocked(ctx context.Context, clearPins bool) *evalRun {
	evalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.registry.cfg.EvaluationTimeout)
	run := &evalRun{done: make(chan struct{}), epoch: s.epoch, cancel: cancel, staleSeq: s.staleSeq}
	s.inFlight = run
	go func() {
		defer cancel()
		eval, err := s.compute(evalCtx)
		outcome := "ok"
		switch {
		case err != nil:
			outcome = "failed"
		case eval.health.partial():
			outcome = "partial"
		}
		perf.AccessScopeEvaluations.WithLabelValues("group", outcome).Inc()
		s.finish(run, eval, err, clearPins)
	}()
	return run
}

// finish installs a computed evaluation unless the inputs changed while it ran
// (epoch moved: new hints, new credentials, a manual refresh), the
// scope stopped, or nobody follows a scope marked stale meanwhile (its waiters
// still get the result), then wakes the waiters. An overtaken run reports no
// error: its waiters go on to the current one. A failed run keeps the current
// evaluation under the carry rules (scope_retry.go) and passes a refresh's pin
// drop on. Either way the timer is armed for the next deadline: a subscriber
// that came after the idle drop must not wait for an outside event.
func (s *Scope) finish(run *evalRun, eval *evaluation, err error, clearPins bool) {
	s.mu.Lock()
	if s.inFlight == run {
		s.inFlight = nil
	}
	overtaken := run.epoch != s.epoch
	stale := run.staleSeq < s.staleSeq
	followed := len(s.subscribers) > 0
	now := time.Now()
	changed := false
	switch {
	case s.stopped || overtaken:
	case err == nil:
		run.result, changed = s.landLocked(run, eval, clearPins, followed || !stale, now)
	default:
		if clearPins {
			s.clearPinsPending = true
		}
		changed = s.keepPreviousLocked(now)
		s.noteResultLocked(nil, err, now)
	}
	var subscribers []*subscriber
	if changed {
		subscribers = s.subscriberList()
	}
	if !overtaken {
		run.err = err
	}
	close(run.done)
	if stale && followed {
		s.rerunLocked()
	}
	s.scheduleLocked()
	s.mu.Unlock()
	if changed {
		notify(subscribers)
	}
}

// rerunLocked: a followed scope was marked stale while a run went — one more,
// from now, unless one already runs. Never cancelled by the
// mark, so a stream of changes cannot keep results from being installed.
// Requires s.mu.
func (s *Scope) rerunLocked() {
	if !s.stopped && s.inFlight == nil {
		s.startLocked(context.Background(), false)
	}
}

// landLocked installs a run's result, or only hands it to the run's waiters:
// a scope nobody follows, marked stale while the run went, gets no install and
// no further run. The evaluation that result would have replaced
// predates the mark, so it goes too, as markStale drops it; idleAt is set — an
// install sets it otherwise — so the idle drop still comes and takes the pins;
// a refresh's request to drop the pins passes to the next
// install. An evaluation that could not read its baseline or the namespace
// list keeps the current one instead (scope_retry.go). Returns the result for
// the run's waiters and whether subscribers have something new to read.
// Requires s.mu.
func (s *Scope) landLocked(run *evalRun, eval *evaluation, clearPins, install bool, now time.Time) (*evaluation, bool) {
	if !install {
		s.eval = nil
		if clearPins {
			s.clearPinsPending = true
		}
		s.retry.idleAt = now.Add(s.registry.cfg.RefreshTTL)
		s.retry.carriedExpiry = time.Time{}
		return eval, false
	}
	prepared, derived := s.prepareLocked(run, eval, now)
	var changed bool
	if derived {
		if clearPins {
			s.clearPinsPending = true
		}
		changed = s.installDerivedLocked(prepared)
	} else {
		changed = s.installLocked(run, prepared, clearPins, now)
	}
	s.noteResultLocked(prepared, nil, now)
	return prepared, changed
}

// installLocked makes eval the current evaluation, drops the pins it covers
// (all of them for a refresh), and moves the deadlines: refreshAt when the
// pins were dropped (or on the first install), idleAt always. True when
// subscribers have something new to read. Requires s.mu.
func (s *Scope) installLocked(run *evalRun, eval *evaluation, clearPins bool, now time.Time) bool {
	changed := s.eval == nil || !sameView(s.eval.view, eval.view)
	cleared := clearPins || s.clearPinsPending
	if cleared && len(s.pinned) > 0 {
		s.pinned = make(map[gvrKey]struct{})
		changed = true
	}
	s.clearPinsPending = false
	if s.unpinCoveredLocked(run.staleSeq) {
		changed = true
	}
	s.generation++
	eval.view.Generation = s.generation
	s.eval = eval
	ttl := s.registry.cfg.RefreshTTL
	if cleared || s.retry.refreshAt.IsZero() {
		s.retry.refreshAt = now.Add(ttl)
	}
	s.retry.idleAt = now.Add(ttl)
	return changed
}

// unpinCoveredLocked drops the pins of namespaces whose stale mark the
// installed run covers (it started at or after the mark): a RoleBinding given
// back there shows at once, not after the TTL, and not before
// an evaluation that saw it. Requires s.mu.
func (s *Scope) unpinCoveredLocked(runSeq int64) bool {
	dropped := false
	for namespace, seq := range s.unpin {
		if seq > runSeq {
			continue
		}
		delete(s.unpin, namespace)
		for key := range s.pinned {
			if key.namespace == namespace {
				delete(s.pinned, key)
				dropped = true
			}
		}
	}
	return dropped
}

// compute performs the reviews with the scope's own identity — never the
// identity of whichever call started it (for callers a background context has
// none, and Scout would review as itself). No Scope lock is held.
func (s *Scope) compute(ctx context.Context) (*evaluation, error) {
	cfg := s.registry.cfg
	client, err := s.registry.reviewClient(ctx, s.clusterID, s.identity)
	if err != nil {
		return nil, err
	}
	if s.registry.ForCallers() {
		return s.computeForCallers(ctx, client)
	}
	contextNS := s.registry.backend.ContextNamespace(s.clusterID)
	hints := s.registry.Hints(s.clusterID)
	namespacesGVR := schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}
	listCtx, cancel := context.WithTimeout(ctx, cfg.SingleTimeout)
	canListNamespaces, listErr := canReadAll(listCtx, client, "", namespacesGVR)
	cancel()
	limited := listErr != nil || !canListNamespaces

	candidates, truncated, candidatesErr := s.candidates(ctx, client, limited, contextNS, hints)
	// The cluster-wide rules: what a namespace's own bindings add is told from
	// them. A failed baseline review leaves only the workload test.
	baselineCtx, baselineCancel := context.WithTimeout(ctx, cfg.SingleTimeout)
	baseline, _, baselineErr := rulesReview(baselineCtx, client, baselineNamespace())
	baselineCancel()
	baselineKeys := baseline.keys()
	if baselineErr != nil {
		baselineKeys = nil
	}
	eval := newEvaluation(View{Limited: limited, ContextNamespace: contextNS, Truncated: truncated}, len(candidates))
	// Without the list right's answer, the list or the baseline, the view is
	// built from less than the cluster said — not an answer.
	for _, failure := range []error{listErr, candidatesErr, baselineErr} {
		if failure != nil {
			eval.health.whole = true
			eval.health.slow = eval.health.slow || authFailure(failure)
		}
	}
	eval.view.Namespaces = s.inspectAll(ctx, client, eval, candidates, baselineKeys, func(access *NamespaceAccess) {
		access.FromContext = access.Name == contextNS
		access.Hinted = containsName(hints, access.Name)
	})
	return eval, nil
}

func newEvaluation(view View, candidates int) *evaluation {
	return &evaluation{
		view:       view,
		rules:      make(map[string]ruleSet, candidates),
		incomplete: make(map[string]bool, candidates),
		probed:     make(map[gvrKey]bool),
	}
}

// inspectAll reviews the candidates in parallel — bounded by ConcurrencyLimit
// per run, and by the scope's slots across the set's run and its layers'
// — records their rules in eval, lets decorate add to each
// result, and returns the results in candidate order. A candidate whose slot
// does not come within ctx stays Unknown. Failed reviews go to eval.health.
func (s *Scope) inspectAll(
	ctx context.Context,
	client kubernetes.Interface,
	eval *evaluation,
	candidates []string,
	baselineKeys map[string]struct{},
	decorate func(*NamespaceAccess),
) []NamespaceAccess {
	results := make([]NamespaceAccess, len(candidates))
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(s.registry.cfg.ConcurrencyLimit)
	var resultsMu sync.Mutex
	for i, name := range candidates {
		group.Go(func() error {
			select {
			case s.slots <- struct{}{}:
			case <-groupCtx.Done():
				access := NamespaceAccess{Name: name, State: StateUnknown}
				decorate(&access) // Shared must hold for it too
				resultsMu.Lock()
				results[i] = access
				eval.health.recordFailure(name, groupCtx.Err())
				resultsMu.Unlock()
				return nil
			}
			access, rules, incomplete, err := s.inspect(groupCtx, client, name, baselineKeys)
			<-s.slots
			decorate(&access)
			resultsMu.Lock()
			results[i] = access
			eval.rules[name] = rules
			eval.incomplete[name] = incomplete
			if err != nil {
				eval.health.recordFailure(name, err)
			}
			resultsMu.Unlock()
			return nil
		})
	}
	_ = group.Wait()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		// The evaluation's own deadline (EvaluationTimeout) ran out: the
		// namespaces not reviewed in time keep their last known state for now,
		// and a retry soon would run out of time the same way.
		eval.health.slow = true
		s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": s.clusterID, "candidates": len(candidates),
		}).Warn("Access scope: evaluation ran out of time; unreviewed namespaces keep their last known state")
	}
	return results
}

// candidates: all namespaces when the caller may list them (first MaxCandidates
// by name, context and hints first), else context + hints. err: the list
// failed, so only context + hints are there.
func (s *Scope) candidates(ctx context.Context, client kubernetes.Interface, limited bool, contextNS string, hints []string) ([]string, bool, error) {
	seen := make(map[string]struct{})
	var ordered []string
	add := func(name string) {
		if name == "" {
			return
		}
		if _, dup := seen[name]; dup {
			return
		}
		seen[name] = struct{}{}
		ordered = append(ordered, name)
	}
	add(contextNS)
	for _, hint := range hints {
		add(hint)
	}
	var listErr error
	if !limited {
		listCtx, cancel := context.WithTimeout(ctx, s.registry.cfg.SingleTimeout)
		list, err := client.CoreV1().Namespaces().List(listCtx, metav1.ListOptions{})
		cancel()
		listErr = err
		if err == nil {
			names := make([]string, 0, len(list.Items))
			for _, item := range list.Items {
				names = append(names, item.Name)
			}
			sort.Strings(names)
			for _, name := range names {
				add(name)
			}
		}
	}
	limit := s.registry.cfg.MaxCandidates
	if limit > 0 && len(ordered) > limit {
		return ordered[:limit], true, listErr
	}
	return ordered, false, listErr
}

// inspect reviews one candidate: its rules and its object. baseline holds the
// keys of the cluster-wide rules (nil when unknown). err: a review that did not
// answer — the rules, or (an objectFailure) only the GET, for a reason other
// than a refusal or absence: the state stands, the object would be missing for
// no answer.
func (s *Scope) inspect(ctx context.Context, client kubernetes.Interface, name string, baseline map[string]struct{}) (NamespaceAccess, ruleSet, bool, error) {
	access := NamespaceAccess{Name: name}
	reviewCtx, cancel := context.WithTimeout(ctx, s.registry.cfg.SingleTimeout)
	defer cancel()
	rules, incomplete, err := rulesReview(reviewCtx, client, name)
	if err != nil {
		access.State = StateUnknown
		return access, nil, false, err
	}
	object, getErr := client.CoreV1().Namespaces().Get(reviewCtx, name, metav1.GetOptions{})
	var failure error
	switch {
	case getErr == nil:
		if converted, convErr := runtime.DefaultUnstructuredConverter.ToUnstructured(object); convErr == nil {
			access.Object = &unstructured.Unstructured{Object: converted}
			access.Object.SetAPIVersion("v1")
			access.Object.SetKind("Namespace")
		}
	case apierrors.IsNotFound(getErr):
		access.State = StateNotFound
		return access, rules, incomplete, nil
	case !apierrors.IsForbidden(getErr):
		failure = objectFailure{err: getErr}
	}
	// For callers only RBAC grants anything to the mapped groups Scout
	// impersonates, so an incomplete answer (a webhook in the chain) proves
	// nothing either way and is not taken as access.
	if rules.worksIn(baseline) || (incomplete && !s.registry.ForCallers()) {
		access.State = StateAccessible
	} else {
		access.State = StateNoAccess
	}
	return access, rules, incomplete, failure
}

func (s *Scope) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = true
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if s.inFlight != nil {
		s.inFlight.cancel() // no compute outlives the scope
	}
	for _, sub := range s.subscribers {
		sub.stop()
	}
	s.subscribers = make(map[int]*subscriber)
	s.eval = nil
	s.stopLayersLocked()
}

func sameView(a, b View) bool {
	if a.Limited != b.Limited || a.ContextNamespace != b.ContextNamespace || a.Truncated != b.Truncated ||
		a.UnlistedNoAccess != b.UnlistedNoAccess || a.Problem != b.Problem || len(a.Namespaces) != len(b.Namespaces) {
		return false
	}
	for i := range a.Namespaces {
		x, y := a.Namespaces[i], b.Namespaces[i]
		if x.Name != y.Name || x.State != y.State || x.Hinted != y.Hinted || x.Shared != y.Shared ||
			(x.Object == nil) != (y.Object == nil) {
			return false
		}
		if x.Object != nil && x.Object.GetResourceVersion() != y.Object.GetResourceVersion() {
			return false
		}
	}
	return true
}

func containsName(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}
