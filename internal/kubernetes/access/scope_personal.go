// scope_personal.go — a caller's personal layer of a callers' Scope.
//
// A scope is its groups set's: evaluated as the review user and shared by
// everyone in the set (identity.go). A caller whose own bindings name it — a
// RoleBinding of kind User (a personal namespace) or a ClusterRoleBinding —
// gets a layer on top, keyed by its user and evaluated with its own client
// (ReviewBackend.CallerClient): each personal namespace reviewed as the
// caller, and one review of the caller's cluster-wide rules (its baseline).
// The set's namespaces are read for the caller with the set's rules plus that
// baseline: RBAC rights only add up, so this is what a review as the caller
// would find there (by design: one baseline review, not one per
// namespace). A caller without own bindings never gets a layer and reads the
// shared evaluation as before.
//
// Invariants:
//   - a layer, and every CallerClient call, exists only for a (user, groups)
//     pair a verified caller of this scope presented — a read or a
//     subscription with its context; binding events only mark existing
//     layers stale and wake subscribers; the layer's timer evaluates it again
//     (refresh, retry — scope_personal_retry.go) only while its user follows
//     it and it has a result, with the user, groups and composition it keeps;
//   - a layer never writes the shared evaluation; a merged answer is a copy;
//   - a caller without own bindings waits for nothing a layer needs and gets
//     no new error — the cluster-wide grants are never waited for;
//   - a layer that is needed but cannot be evaluated fails that caller's
//     call only, retryably (errPersonalUnavailable).
//
// Layer state is guarded by Scope.mu. Under it the grants are never asked, no
// registry lock is taken and no review runs. A timer's run asks no grants:
// its composition is the result's.
package access

import (
	"context"
	"errors"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"vortilis.com/vorpilot/internal/observability/perf"
)

// errPersonalUnavailable: the caller's own bindings add to its scope, but they
// could not be evaluated now — retryable (IsTemporary), and only this caller's.
var errPersonalUnavailable = errors.New("your own RBAC bindings could not be evaluated now; try again")

// personalResult is one evaluation of a layer, for the composition it was
// computed for.
type personalResult struct {
	// personal: the caller's own namespaces, sorted, reviewed as the caller.
	personal []NamespaceAccess
	rules    map[string]ruleSet
	// baseline: the caller's cluster-wide rules; baselineKnown=false when that
	// review failed for a layer without a ClusterRoleBinding (the set's
	// baseline then stands).
	baseline      ruleSet
	baselineKnown bool
	names         []string
	crb           bool
	truncated     bool
	// seq: the layer's stale count it was started at; markSeq: its binding
	// mark count then.
	seq     int64
	markSeq int64
	// known, baselineSeen: when each answered personal namespace and the
	// baseline were seen; health: what failed (scope_personal_retry.go). Set
	// before install, read-only after.
	known        map[string]knownState
	baselineSeen knownState
	health       evalHealth
}

// layerRun is one evaluation of a layer in flight. err is set before done
// closes, result when it succeeded; neither for a run overtaken by a change of
// inputs or by the layer's removal — its waiters start over.
type layerRun struct {
	done      chan struct{}
	err       error
	result    *personalResult
	epoch     int64
	seq       int64
	markSeq   int64
	cancel    context.CancelFunc
	names     []string
	crb       bool
	truncated bool
}

// personalLayer is one caller's layer of a scope. Guarded by Scope.mu.
type personalLayer struct {
	user   string
	groups []string
	// epoch moves on a change of inputs — a reset of the scope, this caller's
	// own Refresh — never on another caller's.
	epoch int64
	// seq counts what makes a result not fresh (binding marks, a manual
	// refresh); a result started before the last one is not served as fresh.
	// markSeq counts binding marks only — the unpin marks and what may be
	// carried are told by it; globalMarkSeq: the last mark that
	// ends every carry of the layer (every layer's, or the user's own
	// ClusterRoleBinding).
	seq           int64
	markSeq       int64
	globalMarkSeq int64
	result        *personalResult
	inFlight      *layerRun
	// timer fires at the earliest deadline of retry that applies
	// (scheduleLayerLocked).
	timer *time.Timer
	retry retrySchedule
	// pinned, unpin, clearPinsPending: the layer's own refusals, for its
	// personal namespaces, under the rules of the scope's.
	pinned            map[gvrKey]struct{}
	unpin             map[string]int64
	clearPinsPending  bool
	lastManualRefresh time.Time
	removed           bool
}

// callerLayer is the caller's layer for one public call: nil, nil when the
// caller has none (Scout's own credential, no caller of this scope, no own
// bindings). An
// error only when the caller needs a layer that has no result and could not
// be evaluated now.
func (s *Scope) callerLayer(ctx context.Context) (*personalResult, *personalLayer, error) {
	if s.registry.callers == nil {
		return nil, nil, nil
	}
	key, groups, user, ok := s.registry.callers.CallerIdentity(ctx)
	// A user naming no person (none, or the review backend's own identities,
	// which an extension's guard refuses as callers anyway) gets no layer.
	if !ok || key != s.key.identity || s.registry.syntheticUser(user) {
		return nil, nil, nil
	}
	for {
		if err := ctx.Err(); err != nil {
			// Each overtaken round waited for a run; ctx bounds them all.
			return nil, nil, fmt.Errorf("%w: %v", errPersonalUnavailable, err)
		}
		names, crb, truncated, ok := s.personalNeeds(ctx, user)
		if !ok {
			return nil, nil, nil
		}
		if len(names) == 0 && !crb {
			s.dropLayer(user)
			return nil, nil, nil
		}
		result, layer, again, err := s.awaitLayer(ctx, user, groups, names, crb, truncated)
		if !again {
			return result, layer, err
		}
	}
}

// personalNeeds reads what the cluster's grants name for user: its personal
// namespaces and whether a cluster-wide grant names it (GrantSource.
// CallerGrants: the namespace grants' first read is waited for within ctx, as
// the set's evaluation waits for it; cluster-wide grants never are — until
// they are in, a personal one simply does not count). ok=false
// when the grants cannot serve: the set's evaluation reports why.
func (s *Scope) personalNeeds(ctx context.Context, user string) (names []string, crb, truncated, ok bool) {
	if !s.registry.attachSource(s) {
		return nil, false, false, false
	}
	grants, ok := s.registry.source.CallerGrants(ctx, s.clusterID, user, s.registry.cfg.MaxCandidates)
	if !ok {
		return nil, false, false, false
	}
	return grants.Names, grants.ClusterWide, grants.Truncated, true
}

// awaitLayer serves the layer of user for this composition: its fresh result,
// or the run computing one. again=true: the run was overtaken (a reset, the
// layer's removal) — the caller reads the composition again.
func (s *Scope) awaitLayer(ctx context.Context, user string, groups, names []string, crb, truncated bool) (*personalResult, *personalLayer, bool, error) {
	layer, fresh, run, lastGood, err := s.layerRunFor(user, groups, names, crb, truncated)
	if err != nil || fresh != nil {
		return fresh, layer, false, err
	}
	select {
	case <-run.done:
	case <-ctx.Done():
		if lastGood != nil {
			return lastGood, layer, false, nil
		}
		return nil, nil, false, fmt.Errorf("%w: %v", errPersonalUnavailable, ctx.Err())
	}
	switch {
	case run.result != nil:
		return run.result, layer, false, nil
	case run.err != nil:
		// A failed refresh keeps the last good answer, as the
		// run left it under the carry rules.
		if kept := s.layerResult(layer); kept != nil {
			return kept, layer, false, nil
		}
		return nil, nil, false, run.err
	}
	return nil, nil, true, nil
}

func (s *Scope) layerResult(layer *personalLayer) *personalResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return layer.result
}

// layerRunFor finds or creates user's layer and returns its fresh result for
// this composition, or the run to wait for — started when none runs for it —
// and the last good result to fall back on.
func (s *Scope) layerRunFor(user string, groups, names []string, crb, truncated bool) (
	layer *personalLayer, fresh *personalResult, run *layerRun, lastGood *personalResult, err error,
) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return nil, nil, nil, nil, errScopeStopped
	}
	layer = s.layers[user]
	if layer == nil {
		layer = s.newLayerLocked(user, groups)
	}
	if result := layer.result; result != nil && result.seq == layer.seq && result.matches(names, crb, truncated) {
		return layer, result, nil, nil, nil
	}
	run = layer.inFlight
	if run == nil || run.epoch != layer.epoch || !run.matches(names, crb, truncated) {
		if run != nil {
			// The composition changed: the run in flight answers an old one.
			layer.epoch++
			run.cancel()
		}
		run = s.startLayerLocked(layer, names, crb, truncated)
	}
	return layer, nil, run, layer.result, nil
}

func (r *personalResult) matches(names []string, crb, truncated bool) bool {
	return r.crb == crb && r.truncated == truncated && sameNames(r.names, names)
}

func (run *layerRun) matches(names []string, crb, truncated bool) bool {
	return run.crb == crb && run.truncated == truncated && sameNames(run.names, names)
}

// newLayerLocked creates user's layer, keeping the groups the caller
// presented. Requires s.mu.
func (s *Scope) newLayerLocked(user string, groups []string) *personalLayer {
	layer := &personalLayer{
		user: user, groups: append([]string(nil), groups...),
		pinned: make(map[gvrKey]struct{}), unpin: make(map[string]int64),
	}
	s.layers[user] = layer
	perf.AccessPersonalLayers.Inc()
	return layer
}

// removeLayerLocked drops a layer: its timer stops, its run is cancelled and,
// once it finishes, installs nothing; its waiters start over.
// Requires s.mu.
func (s *Scope) removeLayerLocked(layer *personalLayer) {
	if layer.removed {
		return
	}
	layer.removed = true
	if layer.timer != nil {
		layer.timer.Stop()
		layer.timer = nil
	}
	if layer.inFlight != nil {
		layer.inFlight.cancel()
	}
	if s.layers[layer.user] == layer {
		delete(s.layers, layer.user)
	}
	perf.AccessPersonalLayers.Dec()
}

// dropLayer removes user's layer once its own bindings are gone, and wakes
// its subscribers to read the set's answer.
func (s *Scope) dropLayer(user string) {
	s.mu.Lock()
	layer := s.layers[user]
	if layer == nil {
		s.mu.Unlock()
		return
	}
	s.removeLayerLocked(layer)
	s.generation++
	subscribers := s.subscribersOfLocked(user)
	s.mu.Unlock()
	notify(subscribers)
}

// startLayerLocked evaluates layer in the background, bounded by
// EvaluationTimeout, with the user and groups the layer keeps — never with
// the context of whoever started it. Requires s.mu.
func (s *Scope) startLayerLocked(layer *personalLayer, names []string, crb, truncated bool) *layerRun {
	evalCtx, cancel := context.WithTimeout(context.Background(), s.registry.cfg.EvaluationTimeout)
	run := &layerRun{
		done: make(chan struct{}), epoch: layer.epoch, seq: layer.seq, markSeq: layer.markSeq, cancel: cancel,
		names: names, crb: crb, truncated: truncated,
	}
	layer.inFlight = run
	user, groups := layer.user, layer.groups
	go func() {
		defer cancel()
		result, err := s.computeLayer(evalCtx, user, groups, names, crb, truncated)
		outcome := "ok"
		switch {
		case err != nil:
			outcome = "failed"
		case result.health.partial():
			outcome = "partial"
		}
		perf.AccessScopeEvaluations.WithLabelValues("personal", outcome).Inc()
		s.finishLayer(layer, run, result, err)
	}()
	return run
}

// computeLayer reviews as the caller: its baseline, then each personal
// namespace. No Scope lock is held.
func (s *Scope) computeLayer(ctx context.Context, user string, groups, names []string, crb, truncated bool) (*personalResult, error) {
	client, err := s.registry.callers.CallerClient(ctx, s.clusterID, user, groups)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errPersonalUnavailable, err)
	}
	result := &personalResult{names: names, crb: crb, truncated: truncated}
	baselineCtx, cancel := context.WithTimeout(ctx, s.registry.cfg.SingleTimeout)
	baseline, _, baselineErr := rulesReview(baselineCtx, client, baselineNamespace())
	cancel()
	switch {
	case baselineErr == nil:
		result.baseline, result.baselineKnown = baseline, true
	case crb:
		// What the ClusterRoleBinding grants is the layer's point.
		return nil, fmt.Errorf("%w: %w", errPersonalUnavailable, baselineErr)
	}
	var baselineKeys map[string]struct{}
	if result.baselineKnown {
		baselineKeys = baseline.keys()
	}
	eval := newEvaluation(View{}, len(names))
	result.personal = s.inspectAll(ctx, client, eval, names, baselineKeys, func(access *NamespaceAccess) {
		access.Shared = false // named for this caller, not for every authenticated user
	})
	result.rules = eval.rules
	result.health = eval.health
	if baselineErr != nil {
		// The set's baseline stands in, so the states are not the caller's.
		result.health.whole = true
		result.health.slow = result.health.slow || authFailure(baselineErr)
	}
	if len(names) > 0 && allUnknown(result.personal) {
		return nil, fmt.Errorf("%w: %w", errPersonalUnavailable, incompleteError(result.health))
	}
	return result, nil
}

// finishLayer installs a run's result unless it was overtaken — or keeps the
// previous one under the carry rules (scope_personal_retry.go) — then wakes its
// waiters and, when something changed, its user's subscribers, and arms the
// layer's timer for its next deadline.
func (s *Scope) finishLayer(layer *personalLayer, run *layerRun, result *personalResult, err error) {
	s.mu.Lock()
	if layer.inFlight == run {
		layer.inFlight = nil
	}
	overtaken := layer.removed || s.stopped || run.epoch != layer.epoch
	now := time.Now()
	changed := false
	switch {
	case overtaken:
	case err != nil:
		run.err = err
		changed = s.keepLayerLocked(layer, now)
		if !s.followedLocked(layer.user) && layer.result == nil {
			// Nobody follows a layer with nothing to serve: it goes (its
			// waiters have run.err); the next read builds a new one.
			s.removeLayerLocked(layer)
		} else {
			s.noteLayerResultLocked(layer, nil, err, now)
		}
	default:
		result.seq, result.markSeq = run.seq, run.markSeq
		prepared, derived := s.prepareLayerLocked(layer, result, now)
		run.result = prepared
		if derived {
			changed = s.installDerivedLayerLocked(layer, prepared)
		} else {
			changed = s.installLayerLocked(layer, run, prepared, now)
		}
		s.noteLayerResultLocked(layer, prepared, nil, now)
	}
	var subscribers []*subscriber
	if changed {
		subscribers = s.subscribersOfLocked(layer.user)
	}
	close(run.done)
	s.scheduleLayerLocked(layer)
	s.mu.Unlock()
	notify(subscribers)
}

// installLayerLocked makes result the layer's answer, drops the pins it covers
// (all of them for a refresh), and moves the deadlines: refreshAt when the
// pins were dropped (or on the first install), idleAt always. True when the
// user's subscribers have something new to read. Requires s.mu.
func (s *Scope) installLayerLocked(layer *personalLayer, run *layerRun, result *personalResult, now time.Time) bool {
	changed := layer.result == nil || !samePersonal(layer.result, result)
	cleared := layer.clearPinsPending
	if cleared && len(layer.pinned) > 0 {
		layer.pinned = make(map[gvrKey]struct{})
		changed = true
	}
	layer.clearPinsPending = false
	for namespace, seq := range layer.unpin {
		if seq > run.markSeq {
			continue
		}
		delete(layer.unpin, namespace)
		for key := range layer.pinned {
			if key.namespace == namespace {
				delete(layer.pinned, key)
				changed = true
			}
		}
	}
	s.generation++
	layer.result = result
	ttl := s.registry.cfg.RefreshTTL
	if cleared || layer.retry.refreshAt.IsZero() {
		layer.retry.refreshAt = now.Add(ttl)
	}
	layer.retry.idleAt = now.Add(ttl)
	return changed
}

// layerUnansweredLocked: a new subscriber of a layer with neither a fresh
// result nor a run must read again, which starts one — otherwise nothing
// would ever call it: a stale mark between its read and its subscription woke
// nobody. Requires s.mu.
func (s *Scope) layerUnansweredLocked(layer *personalLayer) bool {
	return (layer.result == nil || layer.result.seq != layer.seq) && layer.inFlight == nil
}

// personalBindingsChanged marks stale the layers a binding change touches:
// every one (everyLayer — a ClusterRoleBinding of the set's groups, grants
// readable again), those of the users it names, and those covering a
// namespace whose set's bindings changed. Their subscribers, and those of a
// named user without a layer yet, are woken to read again — a read builds a
// layer; an event never does. usersClusterWide: the change
// naming users is a ClusterRoleBinding — their own cluster-wide rules, in
// every namespace, so nothing their layers saw before it is carried over;
// every layer's mark (everyLayer) ends it for all.
func (s *Scope) personalBindingsChanged(users, namespaces map[string]struct{}, groupsTouched, everyLayer, usersClusterWide bool) {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	var subscribers []*subscriber
	for user, layer := range s.layers {
		_, named := users[user]
		if touched := everyLayer || named || (groupsTouched && layer.coversAny(namespaces)); !touched {
			continue
		}
		layer.seq++
		layer.markSeq++
		for namespace := range namespaces {
			layer.unpin[namespace] = layer.markSeq
		}
		if everyLayer || (named && usersClusterWide) {
			layer.globalMarkSeq = layer.markSeq
		}
		subscribers = append(subscribers, s.subscribersOfLocked(user)...)
	}
	for user := range users {
		if s.layers[user] == nil {
			subscribers = append(subscribers, s.subscribersOfLocked(user)...)
		}
	}
	s.mu.Unlock()
	notify(subscribers)
}

// coversAny reports whether the layer's personal namespaces include one of
// namespaces; true for a layer without a result yet.
func (layer *personalLayer) coversAny(namespaces map[string]struct{}) bool {
	if layer.result == nil {
		return true
	}
	for _, name := range layer.result.names {
		if _, ok := namespaces[name]; ok {
			return true
		}
	}
	return false
}

// dropCallerDecisions forgets the cluster-wide decisions cached for users (a
// binding naming them changed).
func (s *Scope) dropCallerDecisions(users map[string]struct{}) {
	if len(users) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.caller {
		if _, named := users[key.user]; named {
			delete(s.caller, key)
		}
	}
	s.decisionGen++
}

// resetLayersLocked: the scope's inputs changed (credentials): every layer
// starts over — runs cancelled, results, pins, deadlines and the fast-retry
// window dropped. Only the idle deadline is set again: a layer nobody reads
// any more still goes. Requires s.mu.
func (s *Scope) resetLayersLocked() {
	idleAt := time.Now().Add(s.registry.cfg.RefreshTTL)
	for _, layer := range s.layers {
		layer.epoch++
		if layer.inFlight != nil {
			layer.inFlight.cancel()
		}
		layer.result = nil
		layer.pinned = make(map[gvrKey]struct{})
		layer.unpin = make(map[string]int64)
		layer.retry = retrySchedule{idleAt: idleAt}
		s.scheduleLayerLocked(layer)
	}
}

// stopLayersLocked removes every layer (the scope stops). Requires s.mu.
func (s *Scope) stopLayersLocked() {
	for _, layer := range s.layers {
		s.removeLayerLocked(layer)
	}
}

// refreshLayer is the caller's own manual refresh of its layer, at most once
// per manualRefreshInterval: its run in flight is overtaken and the next read
// evaluates afresh, dropping the layer's pins. Other callers' layers are not
// touched.
func (s *Scope) refreshLayer(ctx context.Context) {
	user := s.subscriberUser(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	layer := s.layers[user]
	if layer == nil || s.stopped {
		return
	}
	if !layer.lastManualRefresh.IsZero() && time.Since(layer.lastManualRefresh) < manualRefreshInterval {
		return
	}
	layer.lastManualRefresh = time.Now()
	layer.epoch++
	if layer.inFlight != nil {
		layer.inFlight.cancel()
	}
	layer.seq++
	layer.clearPinsPending = true
}

// ReportForbiddenAs is ReportForbidden for the caller in ctx: a refusal in
// one of its personal namespaces pins it in its layer only — another caller's
// rights there are not its; any other refusal pins for the
// set, where the caller's rights are at least the set's.
func (s *Scope) ReportForbiddenAs(ctx context.Context, namespace string, gvr schema.GroupVersionResource) {
	user := s.subscriberUser(ctx)
	s.mu.Lock()
	layer := s.layers[user]
	if layer == nil || layer.result == nil || !layer.result.hasPersonal(namespace) {
		s.mu.Unlock()
		s.ReportForbidden(namespace, gvr)
		return
	}
	key := gvrKey{namespace: namespace, gvr: gvr}
	if _, already := layer.pinned[key]; already {
		s.mu.Unlock()
		return
	}
	layer.pinned[key] = struct{}{}
	s.generation++
	subscribers := s.subscribersOfLocked(user)
	s.mu.Unlock()
	notify(subscribers)
}

func (r *personalResult) hasPersonal(namespace string) bool {
	return containsName(r.names, namespace)
}

func (s *Scope) layerPinned(layer *personalLayer, namespace string, gvr schema.GroupVersionResource) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, pinned := layer.pinned[gvrKey{namespace: namespace, gvr: gvr}]
	return pinned
}

// personalReadable returns, in order, the caller's own namespaces where its
// layer reads gvr (its rules, its pins), and all the namespaces its layer
// answers for — there the set's answer does not count. Both empty without a
// layer.
func (s *Scope) personalReadable(result *personalResult, layer *personalLayer, gvr schema.GroupVersionResource) ([]string, map[string]bool) {
	own := make(map[string]bool)
	if result == nil {
		return nil, own
	}
	var readable []string
	for _, ns := range result.personal {
		if _, known := result.personalAccess(ns.Name); !known {
			continue // the set's answer stands
		}
		own[ns.Name] = true
		if ns.State == StateNotFound || s.layerPinned(layer, ns.Name, gvr) || !result.rules[ns.Name].readable(gvr) {
			continue
		}
		readable = append(readable, ns.Name)
	}
	return readable, own
}

// baselineReads reports whether the caller's own cluster-wide rules read gvr
// in a namespace of the set's — never in one the set's review could not
// answer for (Unknown); nil-safe (no layer).
func (r *personalResult) baselineReads(access NamespaceAccess, gvr schema.GroupVersionResource) bool {
	return r != nil && r.baselineKnown && access.State != StateUnknown && r.baseline.readable(gvr)
}

// personalAccess is the caller's answer for a namespace of its layer; ok=false
// when the layer says nothing there (not personal, or its review is unknown —
// the set's answer stands).
func (r *personalResult) personalAccess(namespace string) (NamespaceAccess, bool) {
	for _, access := range r.personal {
		if access.Name == namespace {
			return access, access.State != StateUnknown
		}
	}
	return NamespaceAccess{}, false
}

// groupStateFor is the caller's state in a namespace of the set's evaluation:
// a NoAccess the caller's baseline lifts by a workload kind becomes
// Accessible; NotFound, Unknown and Accessible stand. A
// cluster-wide kind (nodes) lifts nothing.
func (r *personalResult) groupStateFor(access NamespaceAccess, groupRules ruleSet) NamespaceState {
	if access.State != StateNoAccess || !r.baselineKnown {
		return access.State
	}
	combined := append(append(ruleSet{}, groupRules...), r.baseline...)
	if combined.readsWorkloads() {
		return StateAccessible
	}
	return StateNoAccess
}

// mergeView is the set's view as the caller sees it: its personal namespaces
// first (sorted), then the set's, with the caller's states; a copy — the
// shared evaluation is never written.
func mergeView(eval *evaluation, result *personalResult) View {
	group := eval.view
	out := group
	out.Namespaces = make([]NamespaceAccess, 0, len(result.personal)+len(group.Namespaces))
	own := make(map[string]bool, len(result.personal))
	for _, access := range result.personal {
		if _, known := result.personalAccess(access.Name); known || !containsAccess(group.Namespaces, access.Name) {
			out.Namespaces = append(out.Namespaces, access)
			own[access.Name] = true
		}
	}
	for _, access := range group.Namespaces {
		if own[access.Name] {
			continue
		}
		access.State = result.groupStateFor(access, eval.rules[access.Name])
		out.Namespaces = append(out.Namespaces, access)
	}
	out.Truncated = group.Truncated || result.truncated
	if result.baselineKnown {
		out.UnlistedNoAccess = !result.baseline.readsWorkloads()
	}
	return out
}

func containsAccess(namespaces []NamespaceAccess, name string) bool {
	for _, access := range namespaces {
		if access.Name == name {
			return true
		}
	}
	return false
}

// samePersonal reports two results a subscriber could not tell apart.
func samePersonal(a, b *personalResult) bool {
	if a.baselineKnown != b.baselineKnown || a.truncated != b.truncated ||
		!sameView(View{Namespaces: a.personal}, View{Namespaces: b.personal}) {
		return false
	}
	if !sameRules(a.baseline, b.baseline) {
		return false
	}
	for name, rules := range a.rules {
		if !sameRules(rules, b.rules[name]) {
			return false
		}
	}
	return true
}

// sameRules compares two rule sets by rule identity, in any order.
func sameRules(a, b ruleSet) bool {
	if len(a) != len(b) {
		return false
	}
	keys := a.keys()
	for _, rule := range b {
		if _, ok := keys[ruleKey(rule)]; !ok {
			return false
		}
	}
	return true
}
