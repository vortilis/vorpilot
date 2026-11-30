// scope_personal_life_test.go — the life of a personal layer. Its
// TTL re-evaluates it while its user follows and drops it otherwise; a failed
// layer nobody follows goes; a reset starts it over; ClusterRoleBinding
// changes of the set, of its user and the index's first list reach it; a
// cluster-wide decision reviewed across a drop is not cached; the cuts keep
// the caller's own namespaces first; an Unknown review leaves the set's
// answer; a failed refresh keeps the last good one; index fills race reads
// and subscriptions cleanly.
package access

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func callerCalls(backend *fakeServerBackend) int32 { return backend.callerClientCalls.Load() }

// Followed, the layer is re-evaluated on its TTL; unfollowed, it goes.
func TestPersonalLayer_TTLRefreshesWhileFollowedAndDropsOtherwise(t *testing.T) {
	registry, backend, _, _ := personalRegistryWith(t, Config{RefreshTTL: 100 * time.Millisecond})
	aliceCtx := as(aliceUser, "dev")
	scope := acquireAs(t, registry, aliceCtx)
	mustView(t, scope, aliceCtx)
	before := callerCalls(backend)
	cancel := scope.SubscribeAs(aliceCtx, func() { _, _, _ = scope.NamespacesFor(aliceCtx, secretsGVR) })
	waitFor(t, "a TTL re-evaluation of the followed layer", func() bool { return callerCalls(backend) > before })
	cancel()
	waitFor(t, "the unfollowed layer to go", func() bool { return personalLayerCount(scope) == 0 })
}

// A failed layer that nobody follows goes at once.
func TestPersonalLayer_FailedUnfollowedLayerGoes(t *testing.T) {
	registry, backend, _, _ := personalRegistry(t)
	backend.callerErr = errors.New("not impersonating")
	scope := acquireAs(t, registry, as(aliceUser, "dev"))
	ctx, cancel := context.WithTimeout(as(aliceUser, "dev"), 5*time.Second)
	defer cancel()
	if _, err := scope.View(ctx); err == nil {
		t.Fatal("want the layer's failure")
	}
	if n := personalLayerCount(scope); n != 0 {
		t.Fatalf("%d layers left behind by a failure nobody follows", n)
	}
}

// A reset (new credentials) drops the layer's result; the next read
// evaluates it again.
func TestPersonalLayer_ResetStartsTheLayerOver(t *testing.T) {
	registry, backend, _, _ := personalRegistry(t)
	aliceCtx := as(aliceUser, "dev")
	scope := acquireAs(t, registry, aliceCtx)
	mustView(t, scope, aliceCtx)
	before := callerCalls(backend)
	registry.Reset("c1")
	scope.mu.Lock()
	if layer := scope.layers[aliceUser]; layer == nil || layer.result != nil {
		scope.mu.Unlock()
		t.Fatal("a reset keeps the layer but drops its result")
	}
	scope.mu.Unlock()
	if got := mustNamespaces(t, scope, aliceCtx, secretsGVR); !equal(got, []string{"team-x"}) || callerCalls(backend) == before {
		t.Fatalf("after a reset alice reads secrets in %v (re-evaluated: %v)", got, callerCalls(backend) > before)
	}
}

// ClusterRoleBinding changes reach the layer: one naming the set's groups or
// alice marks it stale (the next read re-evaluates), one naming alice drops
// her cached cluster-wide decisions.
func TestPersonalLayer_ClusterRoleBindingChangesReachTheLayer(t *testing.T) {
	registry, backend, bindings, alice := personalRegistry(t)
	aliceCtx := as(aliceUser, "dev")
	scope := acquireAs(t, registry, aliceCtx)
	mustView(t, scope, as(bobUser, "dev"))
	mustView(t, scope, aliceCtx)

	before := callerCalls(backend)
	bindings.put("", "devs", "vorpilot:dev")
	waitFor(t, "a groups ClusterRoleBinding re-evaluating alice's layer", func() bool {
		mustView(t, scope, aliceCtx)
		return callerCalls(backend) > before
	})

	if allowed, known := scope.ClusterWideList(aliceCtx, secretsGVR); allowed || !known {
		t.Fatalf("alice's secrets cluster-wide before her binding = %v %v", allowed, known)
	}
	alice.mu.Lock()
	alice.clusterWide["list/secrets"], alice.clusterWide["watch/secrets"] = true, true
	alice.mu.Unlock()
	bindings.put("", "alice-secrets", user(aliceUser))
	waitFor(t, "alice's cached decision to go", func() bool {
		allowed, _ := scope.ClusterWideList(aliceCtx, secretsGVR)
		return allowed
	})
}

// The first read of the cluster-wide grants wakes every subscriber and drops
// cached decisions.
func TestPersonalLayer_FirstClusterListWakesSubscribers(t *testing.T) {
	registry, _, _, _ := personalRegistry(t)
	scope := acquireAs(t, registry, as(bobUser, "dev"))
	mustView(t, scope, as(bobUser, "dev"))
	kicks := make(chan struct{}, 4)
	cancel := scope.SubscribeAs(as(bobUser, "dev"), func() { kicks <- struct{}{} })
	defer cancel()
	scope.mu.Lock()
	scope.group[secretsGVR] = clusterDecision{allowed: false, at: time.Now()}
	scope.mu.Unlock()
	registry.GrantsChanged("c1", GrantsChange{ClusterWide: true, FirstFill: true})
	select {
	case <-kicks:
	case <-time.After(5 * time.Second):
		t.Fatal("the first list woke no subscriber")
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if len(scope.group) != 0 {
		t.Fatal("decisions made before the first list must go")
	}
}

// A review that started before a drop of decisions is not cached after it
func TestScope_DecisionReviewedAcrossADropIsNotCached(t *testing.T) {
	registry, _, _, alice := personalRegistry(t)
	aliceCtx := as(aliceUser, "dev")
	scope := acquireAs(t, registry, aliceCtx)
	release := make(chan struct{})
	alice.mu.Lock()
	alice.accessBlock, alice.accessBlocked = release, make(chan struct{}, 1)
	blocked := alice.accessBlocked
	alice.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		scope.ClusterWideList(aliceCtx, secretsGVR)
	}()
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("no review started")
	}
	scope.dropCallerDecisions(map[string]struct{}{aliceUser: {}})
	close(release)
	<-done
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if _, cached := scope.caller[callerKey{user: aliceUser, gvr: secretsGVR}]; cached {
		t.Fatal("a decision reviewed before the drop was cached after it")
	}
}

// The cuts keep the caller's own namespaces first: MaxNamespaces in
// NamespacesFor, MaxCandidates in the layer (Truncated).
func TestPersonalLayer_CutsKeepOwnNamespacesFirst(t *testing.T) {
	registry, _, bindings, alice := personalRegistryWith(t, Config{MaxNamespaces: 1, MaxCandidates: 1})
	bindings.put("team-y", "alice", user(aliceUser))
	alice.existing["team-y"] = true
	alice.rules["team-x"] = append(alice.rules["team-x"], readRule("pods"))
	aliceCtx := as(aliceUser, "dev")
	scope := acquireAs(t, registry, aliceCtx)
	if got := mustNamespaces(t, scope, aliceCtx, podsGVR); !equal(got, []string{"team-x"}) {
		t.Fatalf("alice's pods namespaces = %v, want her own team-x before the group's team-a", got)
	}
	view := mustView(t, scope, aliceCtx)
	if !view.Truncated {
		t.Fatal("two own namespaces over MaxCandidates 1: truncated")
	}
	if _, ok := stateOf(view, "team-y"); ok {
		t.Fatal("the cut own namespace must not be reviewed")
	}
}

// An own namespace whose review is Unknown keeps the set's answer there.
func TestPersonalLayer_UnknownReviewKeepsTheSetsAnswer(t *testing.T) {
	registry, _, bindings, alice := personalRegistry(t)
	bindings.put("team-a", "alice", user(aliceUser))
	alice.failRules = map[string]bool{"team-a": true}
	aliceCtx := as(aliceUser, "dev")
	scope := acquireAs(t, registry, aliceCtx)
	view := mustView(t, scope, aliceCtx)
	if got, _ := stateOf(view, "team-a"); got.State != StateAccessible {
		t.Fatalf("team-a for alice = %v; her review failed there, the set's Accessible stands", got.State)
	}
	if got := mustNamespaces(t, scope, aliceCtx, podsGVR); !containsName(got, "team-a") {
		t.Fatalf("alice's pods namespaces = %v, want team-a from the set", got)
	}
}

// A failed re-evaluation keeps the last good answer.
func TestPersonalLayer_FailedRefreshKeepsTheLastGoodAnswer(t *testing.T) {
	registry, backend, _, _ := personalRegistry(t)
	aliceCtx := as(aliceUser, "dev")
	scope := acquireAs(t, registry, aliceCtx)
	cancel := scope.SubscribeAs(aliceCtx, func() {})
	defer cancel()
	mustView(t, scope, aliceCtx)
	backend.mu.Lock()
	backend.callerErr = errors.New("not impersonating")
	backend.mu.Unlock()
	scope.personalBindingsChanged(map[string]struct{}{aliceUser: {}}, nil, false, false, false)
	if got := mustNamespaces(t, scope, aliceCtx, secretsGVR); !equal(got, []string{"team-x"}) {
		t.Fatalf("after a failed re-evaluation alice reads secrets in %v, want her last good [team-x]", got)
	}
}

// Grant changes, a re-check of everything among them, race reads and
// subscriptions without a data race or a deadlock (lock order, plan rev 4);
// run with -race.
func TestPersonalLayer_IndexChangesRaceReadsAndSubscriptions(t *testing.T) {
	registry, _, bindings, _ := personalRegistry(t)
	scope := acquireAs(t, registry, as(aliceUser, "dev"))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, user := range []string{aliceUser, bobUser} {
		callerCtx := as(user, "dev")
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				readCtx, done := context.WithTimeout(callerCtx, time.Second)
				_, _ = scope.View(readCtx)
				_, _, _ = scope.NamespacesFor(readCtx, secretsGVR)
				done()
				stop := scope.SubscribeAs(callerCtx, func() {})
				stop()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ctx.Err() == nil; i++ {
			extra := fmt.Sprintf("vorpilot:g%d", i%2) // a change each round, alice named throughout
			bindings.put("team-x", "alice", user(aliceUser), extra)
			bindings.put("", "alice-nodes", user(aliceUser), extra)
			registry.GrantsChanged("c1", GrantsChange{All: true})
			registry.GrantsChanged("c1", GrantsChange{ClusterWide: true, All: true})
			time.Sleep(5 * time.Millisecond)
		}
	}()
	wg.Wait()
	if got := mustNamespaces(t, scope, as(aliceUser, "dev"), secretsGVR); !containsName(got, "team-x") {
		t.Fatalf("after the race alice reads secrets in %v", got)
	}
}
