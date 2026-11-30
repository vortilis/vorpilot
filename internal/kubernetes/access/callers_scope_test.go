// callers_scope_test.go — a callers' scope's evaluation and stale marks:
// candidates from the source's grants, the verdict without
// incomplete, UnlistedNoAccess, Problem, a failing source and all-Unknown as
// errors, a new binding shown and a re-granted one unpinned, a stream of
// changes still installing, runs nobody follows (served, not installed, TTL
// and pin drop kept), a Problem after the first read, and the source attached
// only by evaluated scopes.
package access

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// serverGroupCluster: the dev group reads pods in team-a and configmaps in
// team-b, nothing in public; it may GET team-a.
func serverGroupCluster() *fakeCluster {
	cluster := newFakeCluster()
	cluster.existing["public"] = true
	cluster.existing["team-x"] = true
	cluster.rules = map[string][]authorizationv1.ResourceRule{
		"team-a": {readRule("pods")},
		"team-b": {readRule("configmaps")},
	}
	return cluster
}

func serverBindings() testBindings {
	return testBindings{
		"team-a": {"dev": {"vorpilot:dev"}},
		"team-b": {"dev": {"vorpilot:dev"}},
		"team-c": {"other": {"vorpilot:other"}},
		"public": {"all": {authenticatedGroup}},
	}
}

// problemTest: a Problem the source reports (grants it cannot read at all).
const problemTest = "the grants cannot be read"

func devScope(t *testing.T, registry *Registry) *Scope {
	t.Helper()
	scope, release := registry.Acquire(as("dev@example.com", "dev"), "c1")
	if scope == nil {
		t.Fatal("no scope for dev")
	}
	t.Cleanup(release)
	return scope
}

func TestServerScope_CandidatesFromBindingsAndVerdict(t *testing.T) {
	group := serverGroupCluster()
	group.incomplete["public"] = true // a webhook in the chain: not access on Server
	registry, _, _ := newServerTestRegistryWithBindings(t, group, serverBindings(), Config{})
	view, err := devScope(t, registry).View(context.Background())
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	if !view.Limited || view.Problem != "" || !view.UnlistedNoAccess {
		t.Fatalf("view limited=%v problem=%q unlistedNoAccess=%v", view.Limited, view.Problem, view.UnlistedNoAccess)
	}
	for _, want := range []struct {
		name   string
		state  NamespaceState
		shared bool
	}{
		{"public", StateNoAccess, true},
		{"team-a", StateAccessible, false},
		{"team-b", StateAccessible, false},
	} {
		got, ok := stateOf(view, want.name)
		if !ok || got.State != want.state || got.Shared != want.shared {
			t.Fatalf("%s = %+v (found %v), want state %v shared %v", want.name, got, ok, want.state, want.shared)
		}
	}
	if _, ok := stateOf(view, "team-c"); ok {
		t.Fatal("a namespace bound to another group must not be a candidate")
	}
	pods, _, err := devScope(t, registry).NamespacesFor(context.Background(), podsGVR)
	if err != nil || !equal(pods, []string{"team-a"}) {
		t.Fatalf("pods namespaces = %v err=%v", pods, err)
	}
}

// A groups set with a cluster-wide right on a workload kind lists namespaces
// it is not bound in as readable: no "no access" for what is missing.
func TestServerScope_ClusterWideViewerHasNoUnlistedNoAccess(t *testing.T) {
	group := serverGroupCluster()
	group.clusterRules = []authorizationv1.ResourceRule{readRule("pods")}
	registry, _, _ := newServerTestRegistryWithBindings(t, group, serverBindings(), Config{})
	view, err := devScope(t, registry).View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if view.UnlistedNoAccess {
		t.Fatal("cluster-wide workload rules: unlisted namespaces are not 'no access'")
	}
}

func TestServerScope_ImpersonationRefusedIsAProblem(t *testing.T) {
	group := serverGroupCluster()
	group.rulesErr = apierrors.NewForbidden(schema.GroupResource{Resource: "users"}, testSyntheticUser,
		fmt.Errorf(`User "system:serviceaccount:vorp:scout" cannot impersonate resource "users" in API group "" at the cluster scope`))
	registry, _, source := newServerTestRegistryWithBindings(t, group, serverBindings(), Config{})
	view, err := devScope(t, registry).View(context.Background())
	if err != nil {
		t.Fatalf("a refused review user is an answer, not an error: %v", err)
	}
	if view.Problem != testReviewProblem || len(view.Namespaces) != 0 {
		t.Fatalf("view problem=%q namespaces=%v", view.Problem, view.Namespaces)
	}
	if source.attachCount() != 0 {
		t.Fatal("no grants are needed when the review user is refused")
	}
}

// A refused review user leaves the groups set's cluster-wide right unconfirmed
// — a known "no", so the caller's own right decides — rather than an unknown
// that would fail every subscription.
func TestServerScope_RefusedReviewUserIsAGroupNo(t *testing.T) {
	group := serverGroupCluster()
	refusal := apierrors.NewForbidden(schema.GroupResource{Resource: "users"}, testSyntheticUser,
		fmt.Errorf(`User "system:serviceaccount:vorp:scout" cannot impersonate resource "users" in API group "" at the cluster scope`))
	group.accessErr = refusal
	group.rulesErr = refusal
	registry, _, _ := newServerTestRegistryWithBindings(t, group, serverBindings(), Config{})
	scope := devScope(t, registry)
	if allowed, known := scope.GroupWideList(context.Background(), podsGVR); allowed || !known {
		t.Fatalf("GroupWideList = %v %v, want a known no", allowed, known)
	}
	group.accessErr = errors.New("authorizer unavailable")
	scope.mu.Lock()
	scope.group = map[schema.GroupVersionResource]clusterDecision{}
	scope.mu.Unlock()
	if _, known := scope.GroupWideList(context.Background(), podsGVR); known {
		t.Fatal("another failure stays unknown")
	}
}

func TestServerScope_SourceProblemIsTheViewsProblem(t *testing.T) {
	registry, _, source := newServerTestRegistryWithBindings(t, serverGroupCluster(), serverBindings(), Config{})
	source.problem = problemTest
	view, err := devScope(t, registry).View(context.Background())
	if err != nil {
		t.Fatalf("grants that cannot be read are an answer, not an error: %v", err)
	}
	if view.Problem != problemTest || len(view.Namespaces) != 0 {
		t.Fatalf("view problem=%q namespaces=%v", view.Problem, view.Namespaces)
	}
}

// A source failing for now fails the evaluation with a temporary error — the
// RPC answers UNAVAILABLE — not with an empty answer.
func TestServerScope_FailingSourceIsTemporary(t *testing.T) {
	registry, _, source := newServerTestRegistryWithBindings(t, serverGroupCluster(), serverBindings(), Config{})
	source.failure = fmt.Errorf("list: %w", ErrSourceUnavailable)
	if _, err := devScope(t, registry).View(context.Background()); err == nil || !IsTemporary(err) {
		t.Fatalf("View = %v, want a temporary error", err)
	}
}

// A remote cluster registers no invalidation callback (the
// cluster layer never fires one for it, and nothing would unregister it once
// the cluster is gone); Reset re-evaluates its scope and tells the followers,
// which keep following — Forget would have stopped them silently.
func TestServerRegistry_RemoteClusterIsResetNotInvalidated(t *testing.T) {
	group := serverGroupCluster()
	registry, backend, _ := newServerTestRegistryWithBindings(t, group, serverBindings(), Config{})
	backend.remote = true
	scope := devScope(t, registry)
	backend.fakeBackend.mu.Lock()
	callbacks := len(backend.callbacks)
	backend.fakeBackend.mu.Unlock()
	if callbacks != 0 {
		t.Fatalf("%d invalidation callbacks for a remote cluster, want none", callbacks)
	}
	notified := make(chan struct{}, 8)
	cancel := scope.Subscribe(func() { notified <- struct{}{} })
	defer cancel()
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	drain(notified)
	reviews := group.rulesReviews.Load()

	registry.Reset("c1")
	waitNotified(t, notified)
	if again := devScope(t, registry); again != scope {
		t.Fatal("Reset must keep the scope, not replace it")
	}
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	if group.rulesReviews.Load() == reviews {
		t.Fatal("a reset scope must re-evaluate on next use")
	}
	registry.Reset("c1")
	waitNotified(t, notified) // still followed after the first reset
}

// Every candidate Unknown is a transient error, not an empty answer.
func TestServerScope_AllUnknownIsAnError(t *testing.T) {
	group := serverGroupCluster()
	group.failRules = map[string]bool{"team-a": true, "team-b": true, "public": true}
	registry, _, _ := newServerTestRegistryWithBindings(t, group, serverBindings(), Config{})
	if _, err := devScope(t, registry).View(context.Background()); !errors.Is(err, errEvaluationIncomplete) {
		t.Fatalf("View = %v, want errEvaluationIncomplete", err)
	}
}

// A new binding for the scope's groups shows in a followed scope without a
// refresh; a refusal pinned in a namespace goes when its binding comes back
func TestServerScope_BindingChangesReachAFollowedScope(t *testing.T) {
	group := serverGroupCluster()
	registry, _, bindings := newServerTestRegistryWithBindings(t, group, serverBindings(), Config{})
	scope := devScope(t, registry)
	notified := make(chan struct{}, 16)
	cancel := scope.Subscribe(func() { notified <- struct{}{} })
	defer cancel()
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}

	group.mu.Lock()
	group.rules["team-x"] = []authorizationv1.ResourceRule{readRule("pods")}
	group.mu.Unlock()
	bindings.put("team-x", "dev", "vorpilot:dev")
	waitPods(t, scope, []string{"team-a", "team-x"})

	scope.ReportForbidden("team-a", podsGVR)
	waitPods(t, scope, []string{"team-x"})
	bindings.put("team-a", "dev", "vorpilot:dev", "vorpilot:extra")
	waitPods(t, scope, []string{"team-a", "team-x"})
}

func waitPods(t *testing.T, scope *Scope, want []string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		pods, _, err := scope.NamespacesFor(context.Background(), podsGVR)
		if err == nil && equal(pods, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("pods namespaces = %v (err %v), want %v", pods, err, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The first read of the namespace grants alone marks nothing — evaluations
// wait for it; a re-check of everything marks every scope.
func TestServerScope_FirstReadAloneMarksNothing(t *testing.T) {
	registry, _, _ := newServerTestRegistryWithBindings(t, serverGroupCluster(), serverBindings(), Config{})
	scope := devScope(t, registry)
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	staleSeq := func() int64 {
		scope.mu.Lock()
		defer scope.mu.Unlock()
		return scope.staleSeq
	}
	before := staleSeq()
	registry.GrantsChanged("c1", GrantsChange{FirstFill: true, Groups: map[string]struct{}{"vorpilot:dev": {}}})
	if staleSeq() != before {
		t.Fatal("a first read alone marked the scope stale")
	}
	registry.GrantsChanged("c1", GrantsChange{FirstFill: true, All: true})
	if staleSeq() == before {
		t.Fatal("a re-check of everything left the scope unmarked")
	}
}

// Changes faster than an evaluation still let evaluations install.
func TestServerScope_AStreamOfChangesStillInstalls(t *testing.T) {
	registry, _, bindings := newServerTestRegistryWithBindings(t, serverGroupCluster(), serverBindings(), Config{})
	scope := devScope(t, registry)
	cancel := scope.Subscribe(func() {})
	defer cancel()
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	scope.mu.Lock()
	before := scope.generation
	scope.mu.Unlock()
	stop := time.Now().Add(300 * time.Millisecond)
	for i := 0; time.Now().Before(stop); i++ {
		bindings.put("stream", "dev", "vorpilot:dev", fmt.Sprintf("vorpilot:g%d", i))
		time.Sleep(3 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	scope.mu.Lock()
	after := scope.generation
	scope.mu.Unlock()
	if after-before < 2 {
		t.Fatalf("generation %d → %d: a stream of changes must not keep evaluations from installing", before, after)
	}
}

// A scope nobody follows, marked stale while an evaluation runs: the waiter
// gets that run's result, the mark does not cancel it, and no chain of further
// evaluations follows.
func TestServerScope_UnfollowedScopeServesItsWaiterWithoutAChain(t *testing.T) {
	group := serverGroupCluster()
	registry, _, _ := newServerTestRegistryWithBindings(t, group, serverBindings(), Config{})
	scope := devScope(t, registry)
	if _, err := scope.View(context.Background()); err != nil { // fills the index
		t.Fatal(err)
	}
	scope.dropEvaluation()

	release := make(chan struct{})
	group.blockReviews(release)
	viewed := make(chan error, 1)
	go func() {
		_, err := scope.View(context.Background())
		viewed <- err
	}()
	group.waitBlocked(t)
	for i := 0; i < 5; i++ {
		scope.markStale([]string{"team-a"}, false)
	}
	group.mu.Lock()
	group.block = nil
	group.mu.Unlock()
	close(release)
	select {
	case err := <-viewed:
		if err != nil {
			t.Fatalf("the waiter got %v, want the run's result", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waiter never got a result")
	}
	reviews := group.rulesReviews.Load()
	time.Sleep(200 * time.Millisecond)
	if group.rulesReviews.Load() != reviews {
		t.Fatal("evaluations went on for a scope nobody follows")
	}
	scope.mu.Lock()
	installed, running := scope.eval != nil, scope.inFlight != nil
	scope.mu.Unlock()
	if installed || running {
		t.Fatalf("installed=%v running=%v: a stale run of an unfollowed scope is neither installed nor chained", installed, running)
	}
}

// A scope whose first run was handed out but not installed (marked stale
// before anyone subscribed) is evaluated when the subscriber comes, not left
// without an evaluation and a TTL.
func TestServerScope_SubscriberOfAnUninstalledScopeGetsAnEvaluation(t *testing.T) {
	group := serverGroupCluster()
	registry, _, _ := newServerTestRegistryWithBindings(t, group, serverBindings(), Config{RefreshTTL: time.Hour})
	scope := devScope(t, registry)
	release := make(chan struct{})
	group.blockReviews(release)
	viewed := make(chan error, 1)
	go func() {
		_, err := scope.View(context.Background())
		viewed <- err
	}()
	group.waitBlocked(t)
	scope.markStale([]string{"team-a"}, false)
	group.mu.Lock()
	group.block = nil
	group.mu.Unlock()
	close(release)
	if err := <-viewed; err != nil {
		t.Fatalf("the waiter got %v, want the run's result", err)
	}

	notified := make(chan struct{}, 1)
	cancel := scope.Subscribe(func() {
		select {
		case notified <- struct{}{}:
		default:
		}
	})
	defer cancel()
	select {
	case <-notified:
	case <-time.After(3 * time.Second):
		t.Fatal("the subscriber of a scope with no evaluation was never served one")
	}
	scope.mu.Lock()
	installed, armed := scope.eval != nil, scope.timer != nil
	scope.mu.Unlock()
	if !installed || !armed {
		t.Fatalf("installed=%v ttl armed=%v after subscribing", installed, armed)
	}
}

// A TTL refresh marked stale while the last subscriber left is not installed;
// the evaluation it would have replaced is dropped rather than served on, and
// the TTL still drops the pins.
func TestServerScope_StaleRefreshLeftByTheLastSubscriberDropsTheOldEvaluation(t *testing.T) {
	group := serverGroupCluster()
	registry, _, bindings := newServerTestRegistryWithBindings(t, group, serverBindings(), Config{RefreshTTL: 150 * time.Millisecond})
	scope := devScope(t, registry)
	cancel := scope.Subscribe(func() {})
	if pods, _, err := scope.NamespacesFor(context.Background(), podsGVR); err != nil || !equal(pods, []string{"team-a"}) {
		t.Fatalf("pods namespaces = %v err=%v", pods, err)
	}
	scope.ReportForbidden("team-b", schema.GroupVersionResource{Version: "v1", Resource: "configmaps"})

	release := make(chan struct{})
	group.blockReviews(release)
	group.waitBlocked(t) // the TTL refresh
	scope.mu.Lock()
	marks := scope.staleSeq
	scope.mu.Unlock()
	group.mu.Lock()
	group.rules["team-x"] = []authorizationv1.ResourceRule{readRule("pods")}
	group.mu.Unlock()
	bindings.put("team-x", "dev", "vorpilot:dev")
	deadline := time.Now().Add(3 * time.Second)
	for {
		scope.mu.Lock()
		marked := scope.staleSeq > marks
		scope.mu.Unlock()
		if marked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the new binding never marked the scope")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	group.mu.Lock()
	group.block = nil
	group.mu.Unlock()
	close(release)

	deadline = time.Now().Add(3 * time.Second)
	for {
		scope.mu.Lock()
		done := scope.inFlight == nil && scope.eval == nil && len(scope.pinned) == 0
		scope.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the old evaluation or its pins outlived a stale refresh nobody followed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitPods(t, scope, []string{"team-a", "team-x"})
}

// A TTL refresh that was not installed (marked stale, the last subscriber
// left) still drops the pins with the next install, as it would have.
func TestServerScope_UninstalledRefreshPassesOnItsPinDrop(t *testing.T) {
	group := serverGroupCluster()
	registry, _, _ := newServerTestRegistryWithBindings(t, group, serverBindings(), Config{RefreshTTL: time.Hour})
	scope := devScope(t, registry)
	cancel := scope.Subscribe(func() {})
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	scope.ReportForbidden("team-b", schema.GroupVersionResource{Version: "v1", Resource: "configmaps"})

	release := make(chan struct{})
	group.blockReviews(release)
	scope.mu.Lock()
	scope.retry.refreshAt = time.Now() // the TTL refresh is due
	scope.mu.Unlock()
	scope.onTimer() // the TTL refresh, while subscribed
	group.waitBlocked(t)
	scope.markStale([]string{"team-x"}, false)
	cancel()
	group.mu.Lock()
	group.block = nil
	group.mu.Unlock()
	close(release)
	deadline := time.Now().Add(3 * time.Second)
	for {
		scope.mu.Lock()
		done := scope.inFlight == nil
		scope.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the TTL refresh never finished")
		}
		time.Sleep(5 * time.Millisecond)
	}

	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	scope.mu.Lock()
	pins := len(scope.pinned)
	scope.mu.Unlock()
	if pins != 0 {
		t.Fatalf("%d pins left after the install that followed an uninstalled refresh", pins)
	}
}

// A Problem the source reports after a first good read reaches the next
// evaluation, as a scope evaluated afresh would get it.
func TestServerScope_ProblemAfterAReadReachesTheNextEvaluation(t *testing.T) {
	registry, _, source := newServerTestRegistryWithBindings(t, serverGroupCluster(), serverBindings(), Config{})
	scope := devScope(t, registry)
	if view, err := scope.View(context.Background()); err != nil || view.Problem != "" {
		t.Fatalf("view problem=%q err=%v", view.Problem, err)
	}
	source.mu.Lock()
	source.problem = problemTest
	source.mu.Unlock()
	scope.dropEvaluation()
	view, err := scope.View(context.Background())
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	if view.Problem != problemTest || len(view.Namespaces) != 0 {
		t.Fatalf("view problem=%q namespaces=%v", view.Problem, view.Namespaces)
	}
}

// An administrator's scope, asked only about cluster-wide rights, never
// attaches to the source; an evaluated scope detaches when it is removed, and
// Forget reaches the source.
func TestServerScope_SourceAttachedOnlyByEvaluatedScopes(t *testing.T) {
	group := serverGroupCluster()
	group.clusterWide["list/pods"] = true
	group.clusterWide["watch/pods"] = true
	registry, _, source := newServerTestRegistryWithBindings(t, group, serverBindings(), Config{RefreshTTL: 30 * time.Millisecond})
	admin, releaseAdmin := registry.Acquire(as("root@example.com", "admins"), "c1")
	if allowed, known := admin.GroupWideList(context.Background(), podsGVR); !allowed || !known {
		t.Fatal("the admins set may list pods")
	}
	releaseAdmin()
	if source.attachCount() != 0 {
		t.Fatal("a scope that was never evaluated must not attach")
	}

	scope, release := registry.Acquire(as("dev@example.com", "dev"), "c1")
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	if source.attachCount() != 1 {
		t.Fatalf("%d attaches, want one per scope", source.attachCount())
	}
	release()
	waitFor(t, "the last scope to detach", func() bool { return source.refsOf("c1") == 0 })

	scope, release = registry.Acquire(as("dev@example.com", "dev"), "c1")
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	release()
	registry.Forget("c1")
	if refs := source.refsOf("c1"); refs != 0 {
		t.Fatalf("a forgotten cluster's scopes keep %d attachments", refs)
	}
	source.mu.Lock()
	defer source.mu.Unlock()
	if len(source.forgotten) != 1 || source.forgotten[0] != "c1" {
		t.Fatalf("forgotten = %v, want [c1]", source.forgotten)
	}
}
