// scope_personal_test.go — a caller's personal layer of a Server
// scope. Its own namespaces and its ClusterRoleBinding's rights show for it
// alone; a user that names no person has none; the shared evaluation stays
// the set's; a cluster-wide kind or a
// missing namespace lifts nothing; a refused caller client fails that caller
// only; cluster-wide grants not read yet delay nobody; another caller's
// refresh does not cancel the layer; binding changes reach the caller's
// subscribers; pins are the layer's; events never impersonate; Forget leaves
// no attachment behind.
package access

import (
	"context"
	"errors"
	"testing"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	aliceUser = "alice@example.com"
	bobUser   = "bob@example.com"
)

// aliceCluster: alice's own rights — her group's (pods in team-a, configmaps
// in team-b) plus secrets in team-x through her own RoleBinding; she may GET
// team-x.
func aliceCluster() *fakeCluster {
	cluster := newFakeCluster()
	cluster.existing["team-x"] = true
	cluster.existing["public"] = true
	cluster.rules = map[string][]authorizationv1.ResourceRule{
		"team-a": {readRule("pods")},
		"team-b": {readRule("configmaps")},
		"team-x": {readRule("secrets")},
	}
	cluster.nsAccess["team-x"] = true
	return cluster
}

// personalRegistry: the dev group's bindings, alice's own RoleBinding in
// team-x, and alice's rights as her caller client answers them.
func personalRegistry(t *testing.T) (*Registry, *fakeServerBackend, *staticSource, *fakeCluster) {
	t.Helper()
	return personalRegistryWith(t, Config{})
}

func personalRegistryWith(t *testing.T, cfg Config) (*Registry, *fakeServerBackend, *staticSource, *fakeCluster) {
	t.Helper()
	bindings := serverBindings()
	bindings["team-x"] = map[string][]string{"alice": {user(aliceUser)}}
	registry, backend, source := newServerTestRegistryWithBindings(t, serverGroupCluster(), bindings, cfg)
	alice := aliceCluster()
	backend.callers[aliceUser] = alice
	return registry, backend, source, alice
}

func acquireAs(t *testing.T, registry *Registry, ctx context.Context) *Scope {
	t.Helper()
	scope, release := registry.Acquire(ctx, "c1")
	if scope == nil {
		t.Fatal("no scope")
	}
	t.Cleanup(release)
	return scope
}

func viewNames(view View) []string {
	names := make([]string, 0, len(view.Namespaces))
	for _, access := range view.Namespaces {
		names = append(names, access.Name)
	}
	return names
}

func mustView(t *testing.T, scope *Scope, ctx context.Context) View {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	view, err := scope.View(ctx)
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	return view
}

func mustNamespaces(t *testing.T, scope *Scope, ctx context.Context, gvr schema.GroupVersionResource) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	names, _, err := scope.NamespacesFor(ctx, gvr)
	if err != nil {
		t.Fatalf("NamespacesFor(%s): %v", gvr.Resource, err)
	}
	return names
}

func TestPersonalLayer_OwnNamespaceForItsUserOnly(t *testing.T) {
	registry, backend, _, _ := personalRegistry(t)
	aliceCtx, bobCtx := as(aliceUser, "dev"), as(bobUser, "dev")
	scope := acquireAs(t, registry, aliceCtx)

	alice := mustView(t, scope, aliceCtx)
	if names := viewNames(alice); len(names) == 0 || names[0] != "team-x" {
		t.Fatalf("alice's namespaces = %v, want team-x first", names)
	}
	own, _ := stateOf(alice, "team-x")
	if own.State != StateAccessible || own.Shared || own.Object == nil {
		t.Fatalf("team-x for alice = %+v, want accessible, not shared, with its object", own)
	}
	bob := mustView(t, scope, bobCtx)
	if _, ok := stateOf(bob, "team-x"); ok {
		t.Fatalf("bob (same groups, no own binding) sees team-x: %v", viewNames(bob))
	}
	if got := mustNamespaces(t, scope, aliceCtx, secretsGVR); !equal(got, []string{"team-x"}) {
		t.Fatalf("alice's secrets namespaces = %v, want [team-x]", got)
	}
	if got := mustNamespaces(t, scope, bobCtx, secretsGVR); len(got) != 0 {
		t.Fatalf("bob's secrets namespaces = %v, want none", got)
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	for _, asked := range backend.callerClientUsers {
		if asked != aliceUser+"|dev" {
			t.Fatalf("a caller client was built for %q; only alice, with the groups she presented", asked)
		}
	}
}

// A user that names no person (the review backend's Synthetic) gets no
// personal layer even when a binding names it: its view is the set's, and no
// caller client is built for it.
func TestPersonalLayer_NoneForASyntheticUser(t *testing.T) {
	bindings := serverBindings()
	bindings["team-x"] = map[string][]string{"synthetic": {user(testSyntheticUser)}}
	registry, backend, _ := newServerTestRegistryWithBindings(t, serverGroupCluster(), bindings, Config{})
	backend.callers[testSyntheticUser] = aliceCluster()
	ctx := as(testSyntheticUser, "dev")
	scope := acquireAs(t, registry, ctx)

	if view := mustView(t, scope, ctx); len(viewNames(view)) == 0 {
		t.Fatal("the set's namespaces are missing")
	} else if _, ok := stateOf(view, "team-x"); ok {
		t.Fatalf("a synthetic user got the namespace its binding names: %v", viewNames(view))
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.callerClientUsers) != 0 {
		t.Fatalf("caller clients built for %v; a synthetic user has no layer", backend.callerClientUsers)
	}
}

// A caller's cluster-wide right is reviewed only through the checked
// CallerClient: when it refuses (the extension stopped acting as the caller)
// the answer is not known and nothing is cached; without an identity it is not
// known either — never a review with Scout's own rights.
func TestClusterWideList_ForCallersReviewsOnlyAsTheCaller(t *testing.T) {
	registry, backend, _, _ := personalRegistry(t)
	aliceCtx := as(aliceUser, "dev")
	scope := acquireAs(t, registry, aliceCtx)
	ownClients := backend.callerCalls.Load()

	backend.mu.Lock()
	backend.callerErr = errors.New("the client would not impersonate the caller")
	backend.mu.Unlock()
	if allowed, known := scope.ClusterWideList(aliceCtx, secretsGVR); allowed || known {
		t.Fatalf("refused caller client: allowed=%v known=%v, want not known", allowed, known)
	}

	backend.mu.Lock()
	backend.callerErr = nil
	backend.mu.Unlock()
	reviews := backend.callerClientCalls.Load()
	if _, known := scope.ClusterWideList(aliceCtx, secretsGVR); !known {
		t.Fatal("the caller's own review must answer once the client acts as it")
	}
	if backend.callerClientCalls.Load() != reviews+1 {
		t.Fatal("the refused review was cached: the next call sent none")
	}
	if _, known := scope.ClusterWideList(context.Background(), secretsGVR); known {
		t.Fatal("no identity: the answer must not be known")
	}
	if backend.callerCalls.Load() != ownClients {
		t.Fatal("a caller's review used the backend's own client (Scout's rights)")
	}
}

// The shared evaluation is the set's: a layer's answer is a copy.
func TestPersonalLayer_SharedEvaluationStaysTheSets(t *testing.T) {
	registry, _, _, _ := personalRegistry(t)
	aliceCtx := as(aliceUser, "dev")
	scope := acquireAs(t, registry, aliceCtx)
	before := mustView(t, scope, as(bobUser, "dev"))
	mustView(t, scope, aliceCtx)
	scope.mu.Lock()
	shared := scope.eval.view
	scope.mu.Unlock()
	if !sameView(before, shared) {
		t.Fatalf("the set's view changed after alice's read: %v → %v", viewNames(before), viewNames(shared))
	}
}

// A personal ClusterRoleBinding on a workload kind: alice reads it in the set's
// namespaces, a shared one included, and nothing is "unlisted no access".
func TestPersonalLayer_ClusterRoleBindingWorkloadLiftsNoAccess(t *testing.T) {
	registry, _, bindings, alice := personalRegistry(t)
	bindings.put("", "alice-secrets", user(aliceUser))
	alice.clusterRules = []authorizationv1.ResourceRule{readRule("secrets")}
	aliceCtx, bobCtx := as(aliceUser, "dev"), as(bobUser, "dev")
	scope := acquireAs(t, registry, aliceCtx)
	mustView(t, scope, bobCtx)

	view := mustView(t, scope, aliceCtx)
	if public, _ := stateOf(view, "public"); public.State != StateAccessible {
		t.Fatalf("public for alice = %v, want accessible through her cluster-wide secrets", public.State)
	}
	if view.UnlistedNoAccess {
		t.Fatal("alice reads secrets everywhere: nothing unlisted is 'no access'")
	}
	bob := mustView(t, scope, bobCtx)
	if public, _ := stateOf(bob, "public"); public.State != StateNoAccess || !bob.UnlistedNoAccess {
		t.Fatalf("bob: public = %v, unlistedNoAccess = %v; want the set's answer", public.State, bob.UnlistedNoAccess)
	}
}

// A cluster-wide kind (nodes) in alice's ClusterRoleBinding lifts no namespace;
// a namespace that does not exist stays NotFound.
func TestPersonalLayer_ClusterKindAndMissingNamespaceLiftNothing(t *testing.T) {
	registry, _, bindings, alice := personalRegistry(t)
	bindings.put("", "alice-nodes", user(aliceUser))
	alice.clusterRules = []authorizationv1.ResourceRule{readRule("nodes")}
	scope := acquireAs(t, registry, as(aliceUser, "dev"))
	mustView(t, scope, as(bobUser, "dev"))

	view := mustView(t, scope, as(aliceUser, "dev"))
	if public, _ := stateOf(view, "public"); public.State != StateNoAccess {
		t.Fatalf("public for alice = %v; listing nodes says nothing about a namespace", public.State)
	}

	bindings.put("gone", "dev", "vorpilot:dev")
	group := registry.backend.(*fakeServerBackend).cluster
	group.mu.Lock()
	group.nsAccess["gone"] = true // GET answers NotFound: the namespace is gone
	group.mu.Unlock()
	alice.clusterRules = []authorizationv1.ResourceRule{readRule("pods")}
	scope.Refresh(as(aliceUser, "dev"))
	waitFor(t, "gone in the set's view", func() bool {
		_, ok := stateOf(mustView(t, scope, as(bobUser, "dev")), "gone")
		return ok
	})
	if gone, _ := stateOf(mustView(t, scope, as(aliceUser, "dev")), "gone"); gone.State != StateNotFound {
		t.Fatalf("gone for alice = %v, want NotFound — her rights cannot bring it back", gone.State)
	}
}

// A refused caller client is alice's retryable failure; bob of the same set
// is served as before.
func TestPersonalLayer_RefusedCallerClientFailsItsUserOnly(t *testing.T) {
	registry, backend, _, _ := personalRegistry(t)
	backend.callerErr = errors.New("not impersonating")
	scope := acquireAs(t, registry, as(aliceUser, "dev"))
	ctx, cancel := context.WithTimeout(as(aliceUser, "dev"), 5*time.Second)
	defer cancel()
	if _, err := scope.View(ctx); err == nil || !IsTemporary(err) {
		t.Fatalf("alice's view err = %v, want a temporary error", err)
	}
	if _, _, err := scope.NamespacesFor(ctx, podsGVR); err == nil || !IsTemporary(err) {
		t.Fatalf("alice's namespaces err = %v, want a temporary error", err)
	}
	if names := mustNamespaces(t, scope, as(bobUser, "dev"), podsGVR); !equal(names, []string{"team-a"}) {
		t.Fatalf("bob's pods namespaces = %v, want [team-a]", names)
	}
}

// Cluster-wide grants whose first read never comes in delay nobody: bob is
// served, alice gets her RoleBinding's namespace; until they are read, a
// cluster-wide grant alone builds no layer.
func TestPersonalLayer_ColdClusterBindingsDelayNobody(t *testing.T) {
	registry, _, bindings, alice := personalRegistry(t)
	bindings.clusterWidePending = true
	scope := acquireAs(t, registry, as(aliceUser, "dev"))
	if names := mustNamespaces(t, scope, as(bobUser, "dev"), podsGVR); !equal(names, []string{"team-a"}) {
		t.Fatalf("bob's pods namespaces = %v", names)
	}
	if names := mustNamespaces(t, scope, as(aliceUser, "dev"), secretsGVR); !equal(names, []string{"team-x"}) {
		t.Fatalf("alice's secrets namespaces = %v, want [team-x] without the cluster-wide grants", names)
	}

	bindings.remove("team-x", "alice")
	bindings.put("", "alice-secrets", user(aliceUser))
	alice.clusterRules = []authorizationv1.ResourceRule{readRule("secrets")}
	waitFor(t, "alice's layer to go with her RoleBinding", func() bool {
		view := mustView(t, scope, as(aliceUser, "dev"))
		_, own := stateOf(view, "team-x")
		return !own && personalLayerCount(scope) == 0
	})
	if public, _ := stateOf(mustView(t, scope, as(aliceUser, "dev")), "public"); public.State != StateNoAccess {
		t.Fatalf("public for alice = %v; a cluster-wide grant not read yet lifts nothing", public.State)
	}
}

// Bob's manual refresh does not cancel alice's layer run.
func TestPersonalLayer_AnotherCallersRefreshLeavesTheLayer(t *testing.T) {
	registry, _, _, alice := personalRegistry(t)
	scope := acquireAs(t, registry, as(aliceUser, "dev"))
	mustView(t, scope, as(bobUser, "dev")) // the set's evaluation is in
	release := make(chan struct{})
	alice.blockReviews(release)
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(as(aliceUser, "dev"), 10*time.Second)
		defer cancel()
		_, err := scope.View(ctx)
		done <- err
	}()
	alice.waitBlocked(t)
	refreshCtx, cancel := context.WithTimeout(as(bobUser, "dev"), 5*time.Second)
	defer cancel()
	_ = scope.Refresh(refreshCtx)
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("alice's view after bob's refresh: %v", err)
	}
}

// A new own binding reaches alice's subscriber, and its removal drops the layer.
func TestPersonalLayer_BindingChangesReachTheCallersSubscriber(t *testing.T) {
	registry, _, bindings, _ := personalRegistry(t)
	bindings.remove("team-x", "alice")
	aliceCtx := as(aliceUser, "dev")
	scope := acquireAs(t, registry, aliceCtx)
	if got := mustNamespaces(t, scope, aliceCtx, secretsGVR); len(got) != 0 {
		t.Fatalf("before her binding alice reads secrets in %v", got)
	}
	kicks := make(chan struct{}, 16)
	cancel := scope.SubscribeAs(aliceCtx, func() { kicks <- struct{}{} })
	defer cancel()
	layersBefore := personalLayerCount(scope)

	bindings.put("team-x", "alice", user(aliceUser))
	waitFor(t, "alice's subscriber to see team-x", func() bool {
		select {
		case <-kicks:
		case <-time.After(100 * time.Millisecond):
		}
		return equal(mustNamespaces(t, scope, aliceCtx, secretsGVR), []string{"team-x"})
	})
	if personalLayerCount(scope) != layersBefore+1 {
		t.Fatal("alice's read built her layer")
	}
	bindings.remove("team-x", "alice")
	waitFor(t, "team-x to leave alice's answer", func() bool {
		return len(mustNamespaces(t, scope, aliceCtx, secretsGVR)) == 0
	})
	if personalLayerCount(scope) != layersBefore {
		t.Fatal("a layer without own bindings goes")
	}
}

// A refusal in alice's own namespace pins it in her layer; bob's refusal there
// does not hide it from her.
func TestPersonalLayer_PinsAreTheLayers(t *testing.T) {
	registry, _, _, _ := personalRegistry(t)
	aliceCtx, bobCtx := as(aliceUser, "dev"), as(bobUser, "dev")
	scope := acquireAs(t, registry, aliceCtx)
	mustView(t, scope, aliceCtx)

	scope.ReportForbiddenAs(bobCtx, "team-x", secretsGVR)
	if got := mustNamespaces(t, scope, aliceCtx, secretsGVR); !equal(got, []string{"team-x"}) {
		t.Fatalf("after bob's refusal alice reads secrets in %v, want [team-x]", got)
	}
	scope.ReportForbiddenAs(aliceCtx, "team-x", secretsGVR)
	if got := mustNamespaces(t, scope, aliceCtx, secretsGVR); len(got) != 0 {
		t.Fatalf("after her own refusal alice reads secrets in %v", got)
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if _, shared := scope.pinned[gvrKey{namespace: "team-x", gvr: secretsGVR}]; !shared {
		t.Fatal("bob's refusal is the set's pin")
	}
}

// Removing a layer while a read waits for it serves the reader, without an
// error.
func TestPersonalLayer_RemovalWhileWaitingIsNoError(t *testing.T) {
	registry, _, _, alice := personalRegistry(t)
	scope := acquireAs(t, registry, as(aliceUser, "dev"))
	mustView(t, scope, as(bobUser, "dev"))
	release := make(chan struct{})
	alice.blockReviews(release)
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(as(aliceUser, "dev"), 10*time.Second)
		defer cancel()
		_, err := scope.View(ctx)
		done <- err
	}()
	alice.waitBlocked(t)
	scope.dropLayer(aliceUser)
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("a read whose layer went: %v", err)
	}
}

// A binding naming a user who never read the scope builds nothing and
// impersonates nobody.
func TestPersonalLayer_EventsNeverImpersonate(t *testing.T) {
	registry, backend, bindings, _ := personalRegistry(t)
	scope := acquireAs(t, registry, as(bobUser, "dev"))
	mustView(t, scope, as(bobUser, "dev"))
	cancel := scope.SubscribeAs(as(bobUser, "dev"), func() {})
	defer cancel()
	bindings.put("team-y", "carol", user("carol@example.com"))
	time.Sleep(200 * time.Millisecond)
	if calls := backend.callerClientCalls.Load(); calls != 0 {
		t.Fatalf("%d caller clients built for an event", calls)
	}
	if personalLayerCount(scope) != 0 {
		t.Fatal("an event built a layer")
	}
}

// The namespace stream re-reads as its caller after a notification.
func TestPersonalLayer_NamespaceListServesItsCaller(t *testing.T) {
	registry, _, _, _ := personalRegistry(t)
	aliceCtx := as(aliceUser, "dev")
	scope := acquireAs(t, registry, aliceCtx)
	source, err := NewNamespaceListSource(aliceCtx, scope)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if names := source.Names(); !containsName(names, "team-x") {
		t.Fatalf("alice's namespaces stream = %v, want team-x", names)
	}
	source.refresh()
	if names := source.Names(); !containsName(names, "team-x") {
		t.Fatalf("after a re-read alice's namespaces stream = %v, want team-x", names)
	}
}

// Forget leaves no attachment behind on a cluster nobody subscribes to, the
// layer's read included.
func TestPersonalLayer_ForgetReleasesTheScopesAttachment(t *testing.T) {
	registry, _, source, _ := personalRegistry(t)
	scope, release := registry.Acquire(as(aliceUser, "dev"), "c1")
	mustView(t, scope, as(aliceUser, "dev"))
	release()
	registry.Forget("c1")
	if refs := source.refsOf("c1"); refs != 0 {
		t.Fatalf("a forgotten cluster keeps %d attachments", refs)
	}
}

func personalLayerCount(scope *Scope) int {
	scope.mu.Lock()
	defer scope.mu.Unlock()
	return len(scope.layers)
}

func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
