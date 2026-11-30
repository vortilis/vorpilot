// scope_retry_test.go pins partial evaluations: a failed review
// carries the last known state — bounded by CarryTTL and by newer stale marks
// — a failed baseline, list or run keeps the previous evaluation entry by
// entry, and the deadlines: fast retries bounded per RefreshTTL window, none
// for a scope nobody follows, each used up when its action starts.
package access

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"vortilis.com/vorpilot/internal/observability/perf"
)

func TestRetrySchedule_BackoffIsBoundedPerWindow(t *testing.T) {
	cfg := Config{RefreshTTL: time.Minute, RetryBackoff: []time.Duration{time.Second, 2 * time.Second}}
	start := time.Unix(1000, 0)
	var r retrySchedule
	step := func(at time.Duration, partial, slow bool, want time.Duration) {
		t.Helper()
		now := start.Add(at)
		r.noteOutcome(cfg, partial, slow, now)
		switch {
		case want == 0 && !r.retryAt.IsZero():
			t.Fatalf("at %v: retry at %v, want none", at, r.retryAt)
		case want != 0 && !r.retryAt.Equal(now.Add(want)):
			t.Fatalf("at %v: retry at %v, want +%v", at, r.retryAt, want)
		}
	}
	step(0, true, false, time.Second)
	step(time.Second, true, false, 2*time.Second)
	step(3*time.Second, false, false, 0)           // clean: no retry, the window stays
	step(10*time.Second, true, false, 0)           // a flickering namespace finds the steps used up
	step(61*time.Second, true, true, 0)            // a timeout or a refused sign-in: never fast
	step(62*time.Second, true, false, time.Second) // a new window
}

func TestRetrySchedule_DeadlinesThatApplyDependOnFollowing(t *testing.T) {
	now := time.Now()
	r := retrySchedule{
		refreshAt: now.Add(3 * time.Second), retryAt: now.Add(time.Second),
		carriedExpiry: now.Add(5 * time.Second), idleAt: now.Add(2 * time.Second),
	}
	if got := r.next(true); !got.Equal(r.retryAt) {
		t.Fatalf("followed: next = %v, want the retry", got)
	}
	if got := r.next(false); !got.Equal(r.idleAt) {
		t.Fatalf("not followed: next = %v, want the idle drop", got)
	}
	// Passed refresh and retry of a scope nobody follows: no timer at all.
	past := retrySchedule{refreshAt: now.Add(-time.Second), retryAt: now.Add(-time.Second)}
	if timer := past.arm(nil, false, func() { t.Error("fired for nobody") }); timer != nil {
		timer.Stop()
		t.Fatal("a timer was armed for deadlines that do not apply")
	}
	if !past.retryAt.IsZero() {
		t.Fatal("a retry that came due while nobody followed was kept")
	}
}

// followedScope: an evaluated scope of a Desktop fake with one subscriber.
func followedScope(t *testing.T, cluster *fakeCluster, cfg Config) (*Scope, *fakeBackend) {
	t.Helper()
	registry, backend := newTestRegistry(t, cluster, cfg)
	scope := acquire(t, registry, "c1")
	t.Cleanup(scope.Subscribe(func() {}))
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	return scope, backend
}

func knownOf(scope *Scope, namespace string) (knownState, bool) {
	scope.mu.Lock()
	defer scope.mu.Unlock()
	known, ok := scope.eval.known[namespace]
	return known, ok
}

func TestScope_FailedReviewCarriesTheLastKnownState(t *testing.T) {
	cluster := newFakeCluster()
	scope, _ := followedScope(t, cluster, Config{RefreshTTL: time.Hour})
	seen, ok := knownOf(scope, "team-a")
	if !ok || seen.carried {
		t.Fatalf("team-a after a clean evaluation: %+v %v", seen, ok)
	}
	carriedBefore := perf.Value(perf.AccessScopeCarriedNamespaces.WithLabelValues("group"))
	cluster.mu.Lock()
	cluster.failRules = map[string]bool{"team-a": true}
	cluster.mu.Unlock()
	for range 2 { // carried again: the original time stays
		if err := scope.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	view, err := scope.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if a, _ := stateOf(view, "team-a"); a.State != StateAccessible || a.Object == nil || !a.FromContext {
		t.Fatalf("team-a = %+v, want its last known state, object and the new decorations", a)
	}
	if pods, _, _ := scope.NamespacesFor(context.Background(), podsGVR); !equal(pods, []string{"team-a"}) {
		t.Fatalf("pods namespaces = %v: a failed review dropped team-a", pods)
	}
	known, _ := knownOf(scope, "team-a")
	if !known.carried || !known.at.Equal(seen.at) || known.seq != seen.seq {
		t.Fatalf("carried %+v, want the first sighting %+v", known, seen)
	}
	scope.mu.Lock()
	expiry, retryAt, failed := scope.retry.carriedExpiry, scope.retry.retryAt, scope.eval.health.failed["team-a"]
	scope.mu.Unlock()
	if !failed || retryAt.IsZero() || !expiry.Equal(seen.at.Add(2*time.Hour)) {
		t.Fatalf("failed=%v retryAt=%v carriedExpiry=%v, want a retry and the expiry at 2 × TTL", failed, retryAt, expiry)
	}
	if got := perf.Value(perf.AccessScopeCarriedNamespaces.WithLabelValues("group")) - carriedBefore; got != 2 {
		t.Fatalf("carried counter moved by %v, want 2", got)
	}
}

func TestScope_CarryStopsAtItsBounds(t *testing.T) {
	for _, tc := range []struct {
		name string
		age  func(scope *Scope) // under scope.mu
	}{
		{"older than CarryTTL", func(scope *Scope) {
			known := scope.eval.known["team-a"]
			known.at = known.at.Add(-2 * time.Hour)
			scope.eval.known["team-a"] = known
		}},
		{"a newer mark of the namespace", func(scope *Scope) {
			scope.staleSeq++
			scope.unpin["team-a"] = scope.staleSeq
		}},
		{"a newer mark of every namespace", func(scope *Scope) {
			scope.staleSeq++
			scope.globalMarkSeq = scope.staleSeq
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cluster := newFakeCluster()
			scope, _ := followedScope(t, cluster, Config{RefreshTTL: time.Hour})
			scope.mu.Lock()
			tc.age(scope)
			scope.mu.Unlock()
			cluster.mu.Lock()
			cluster.failRules = map[string]bool{"team-a": true}
			cluster.mu.Unlock()
			if err := scope.Refresh(context.Background()); err != nil {
				t.Fatal(err)
			}
			view, _ := scope.View(context.Background())
			if a, _ := stateOf(view, "team-a"); a.State != StateUnknown {
				t.Fatalf("team-a = %v, want Unknown", a.State)
			}
		})
	}
}

// A mark set while a run went is newer than what that run saw: its result is
// not carried across it.
func TestScope_MarkDuringTheRunThatSawTheStateEndsTheCarry(t *testing.T) {
	cluster := newFakeCluster()
	scope, _ := followedScope(t, cluster, Config{RefreshTTL: time.Hour})
	release := make(chan struct{})
	cluster.blockReviews(release)
	refreshed := make(chan error, 1)
	go func() { refreshed <- scope.Refresh(context.Background()) }()
	cluster.waitBlocked(t)
	scope.mu.Lock()
	run := scope.inFlight // the refresh's run; the mark makes finish chain another
	scope.staleSeq++
	scope.unpin["team-a"] = scope.staleSeq
	mark := scope.staleSeq
	scope.mu.Unlock()
	cluster.mu.Lock()
	cluster.block = nil
	cluster.mu.Unlock()
	close(release)
	if err := <-refreshed; err != nil {
		t.Fatal(err)
	}
	// Stamped with the stale count the run started at, so the mark (newer)
	// ends its carry (TestScope_CarryStopsAtItsBounds); the chained run, which
	// saw the change, covers the mark when it installs.
	if known := run.result.known["team-a"]; known.seq >= mark {
		t.Fatalf("team-a seen at %d, mark %d: what the run saw predates the mark", known.seq, mark)
	}
}

func TestScope_FailedBaselineKeepsThePreviousEvaluation(t *testing.T) {
	cluster := newFakeCluster()
	scope, _ := followedScope(t, cluster, Config{RefreshTTL: time.Hour})
	scope.ReportForbidden("team-b", podsGVR)
	before, _ := scope.View(context.Background())
	scope.mu.Lock()
	prev, refreshAt := scope.eval, scope.retry.refreshAt
	scope.mu.Unlock()

	cluster.mu.Lock()
	cluster.failBaseline = true
	cluster.nsAccess = map[string]bool{} // what the failed run saw: no objects
	cluster.mu.Unlock()
	scope.mu.Lock()
	scope.startLocked(context.Background(), true)
	run := scope.inFlight
	scope.mu.Unlock()
	<-run.done

	after, _ := scope.View(context.Background())
	if !sameView(before, after) || run.result == nil {
		t.Fatalf("view = %+v, want the previous %+v kept and handed to the waiters", after, before)
	}
	scope.mu.Lock()
	kept, pinned, pending, refreshNow := scope.eval, len(scope.pinned), scope.clearPinsPending, scope.retry.refreshAt
	known := kept.known["team-a"]
	scope.mu.Unlock()
	if kept == prev || !kept.health.whole || !known.carried {
		t.Fatal("the kept evaluation must be a new, carried derivation; the previous one is read without the lock")
	}
	if pinned != 1 || !pending || !refreshNow.Equal(refreshAt) {
		t.Fatalf("pins=%d clearPinsPending=%v refreshAt moved=%v: no fresh review happened", pinned, pending, !refreshNow.Equal(refreshAt))
	}

	// Past CarryTTL the kept entries go: a degraded evaluation is installed.
	scope.mu.Lock()
	for name, state := range scope.eval.known {
		state.at = state.at.Add(-3 * time.Hour)
		scope.eval.known[name] = state
	}
	scope.startLocked(context.Background(), false)
	run = scope.inFlight
	scope.mu.Unlock()
	<-run.done
	view, _ := scope.View(context.Background())
	if a, _ := stateOf(view, "team-a"); a.Object != nil {
		t.Fatalf("team-a = %+v: an expired entry was kept", a)
	}
}

func TestScope_DesktopListFailureKeepsTheNamespaces(t *testing.T) {
	cluster := newFakeCluster()
	cluster.canListNS = true
	scope, _ := followedScope(t, cluster, Config{RefreshTTL: time.Hour})
	cluster.mu.Lock()
	cluster.listErr = errors.New("connection refused")
	cluster.mu.Unlock()
	if err := scope.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	view, _ := scope.View(context.Background())
	if view.Limited || len(view.Namespaces) != 3 {
		t.Fatalf("view = %+v: a failed list emptied the namespaces", view)
	}
}

func TestScope_FailedRunKeepsTheEvaluationUnderTheCarryRules(t *testing.T) {
	cluster := newFakeCluster()
	scope, backend := followedScope(t, cluster, Config{RefreshTTL: time.Hour})
	backend.mu.Lock()
	backend.clientErr = errors.New("credential unavailable")
	backend.mu.Unlock()
	scope.mu.Lock()
	scope.staleSeq++
	scope.unpin["team-b"] = scope.staleSeq
	scope.mu.Unlock()
	if err := scope.Refresh(context.Background()); err == nil {
		t.Fatal("the refresh was set up to fail")
	}
	view, err := scope.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a, _ := stateOf(view, "team-a")
	b, _ := stateOf(view, "team-b")
	if a.State != StateAccessible || b.State != StateUnknown {
		t.Fatalf("team-a=%v team-b=%v: want team-a kept and team-b, marked since, Unknown", a.State, b.State)
	}
	scope.mu.Lock()
	pending, retryAt := scope.clearPinsPending, scope.retry.retryAt
	scope.mu.Unlock()
	if !pending || retryAt.IsZero() {
		t.Fatalf("clearPinsPending=%v retryAt=%v after a failed refresh", pending, retryAt)
	}
}

// A followed scope whose runs fail one after another — with its refresh and
// carried deadlines long passed — runs at most the backoff steps plus one per
// RefreshTTL.
func TestScope_RepeatedFailuresRunBounded(t *testing.T) {
	ttl := 400 * time.Millisecond
	cluster := newFakeCluster()
	scope, backend := followedScope(t, cluster, Config{
		RefreshTTL: ttl, CarryTTL: ttl / 2, RetryBackoff: []time.Duration{10 * time.Millisecond, 10 * time.Millisecond},
	})
	backend.mu.Lock()
	backend.clientErr = errors.New("remote cluster unreachable")
	backend.mu.Unlock()
	start := backend.clientCalls.Load()
	scope.mu.Lock()
	scope.retry.refreshAt = time.Now().Add(-time.Hour)
	scope.scheduleLocked()
	scope.mu.Unlock()
	time.Sleep(ttl * 5 / 2)
	runs := backend.clientCalls.Load() - start
	// Three windows at most (0, ttl, 2·ttl), each one refresh plus two fast
	// retries, and one run when the kept states expire.
	if runs < 3 || runs > 10 {
		t.Fatalf("%d runs in 2.5 TTL, want at least the retries and at most 3 per window plus the expiry", runs)
	}
	scope.mu.Lock()
	kept := scope.eval
	scope.mu.Unlock()
	if kept != nil {
		t.Fatal("the kept evaluation outlived CarryTTL")
	}
}

func TestScope_RefreshDueDuringARunIsOneRun(t *testing.T) {
	cluster := newFakeCluster()
	scope, backend := followedScope(t, cluster, Config{RefreshTTL: time.Hour})
	release := make(chan struct{})
	cluster.blockReviews(release)
	scope.mu.Lock()
	scope.startLocked(context.Background(), false)
	run := scope.inFlight
	scope.retry.refreshAt = time.Now()
	scope.mu.Unlock()
	cluster.waitBlocked(t)
	start := backend.clientCalls.Load()
	scope.onTimer()
	scope.mu.Lock()
	same, pending, next := scope.inFlight == run, scope.clearPinsPending, scope.retry.refreshAt
	scope.mu.Unlock()
	if !same || !pending || !next.After(time.Now().Add(30*time.Minute)) {
		t.Fatalf("same run=%v clearPinsPending=%v refreshAt=%v: the run in flight counts as the refresh", same, pending, next)
	}
	cluster.mu.Lock()
	cluster.block = nil
	cluster.mu.Unlock()
	close(release)
	<-run.done
	time.Sleep(50 * time.Millisecond)
	if got := backend.clientCalls.Load() - start; got != 0 {
		t.Fatalf("%d more runs: a refresh due during a run is that run", got)
	}
}

func TestScope_ResetClearsTheDeadlines(t *testing.T) {
	cluster := newFakeCluster()
	scope, _ := followedScope(t, cluster, Config{RefreshTTL: time.Hour})
	scope.mu.Lock()
	scope.retry.retryAt, scope.retry.carriedExpiry = time.Now().Add(time.Minute), time.Now().Add(time.Minute)
	scope.retry.windowStart, scope.retry.fastUsed = time.Now(), 3
	scope.mu.Unlock()
	scope.reset()
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if scope.retry != (retrySchedule{}) {
		t.Fatalf("after a reset: %+v", scope.retry)
	}
}

func TestScope_ScheduleIsInertAfterStop(t *testing.T) {
	cluster := newFakeCluster()
	scope, _ := followedScope(t, cluster, Config{RefreshTTL: time.Hour})
	scope.stop()
	scope.mu.Lock()
	defer scope.mu.Unlock()
	scope.retry.retryAt = time.Now()
	scope.scheduleLocked()
	if scope.timer != nil {
		t.Fatal("a stopped scope armed its timer")
	}
}

// A partial evaluation installed before anyone subscribed is retried once a
// subscriber comes.
func TestScope_SubscriberAfterAPartialInstallGetsTheRetry(t *testing.T) {
	cluster := newFakeCluster()
	cluster.failRules = map[string]bool{"team-b": true}
	registry, _ := newTestRegistry(t, cluster, Config{RefreshTTL: time.Hour, RetryBackoff: []time.Duration{50 * time.Millisecond}})
	registry.SetHints("c1", []string{"team-b"})
	scope := acquire(t, registry, "c1")
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	cluster.mu.Lock()
	cluster.failRules = nil
	cluster.mu.Unlock()
	notified := make(chan struct{}, 4)
	defer scope.Subscribe(func() { notified <- struct{}{} })()
	waitNotified(t, notified)
	view, _ := scope.View(context.Background())
	if b, _ := stateOf(view, "team-b"); b.State != StateAccessible {
		t.Fatalf("team-b = %v after the retry", b.State)
	}
}

// followedLayer: alice's evaluated layer with one subscriber whose callback
// counts its calls (and reads nothing).
func followedLayer(t *testing.T, cfg Config) (*Scope, *fakeServerBackend, *fakeCluster, chan struct{}) {
	t.Helper()
	registry, backend, _, alice := personalRegistryWith(t, cfg)
	aliceCtx := as(aliceUser, "dev")
	scope := acquireAs(t, registry, aliceCtx)
	notified := make(chan struct{}, 16)
	t.Cleanup(scope.SubscribeAs(aliceCtx, func() {
		select {
		case notified <- struct{}{}:
		default:
		}
	}))
	mustView(t, scope, aliceCtx)
	drain(notified)
	return scope, backend, alice, notified
}

func aliceLayer(scope *Scope) *personalLayer {
	scope.mu.Lock()
	defer scope.mu.Unlock()
	return scope.layers[aliceUser]
}

func TestPersonalLayer_FailedReviewCarriesTheLastKnownState(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(scope *Scope)
	}{
		{"a ClusterRoleBinding naming the user ends it", func(scope *Scope) {
			scope.clusterBindingsChanged(map[string]struct{}{aliceUser: {}}, false)
		}},
		{"a mark of every layer ends it", func(scope *Scope) {
			scope.personalBindingsChanged(nil, nil, false, true, false)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope, _, alice, _ := followedLayer(t, Config{RefreshTTL: time.Hour})
			aliceCtx := as(aliceUser, "dev")
			alice.mu.Lock()
			alice.failRules = map[string]bool{"team-x": true}
			alice.mu.Unlock()
			// A RoleBinding naming alice elsewhere: her layer evaluates again.
			scope.personalBindingsChanged(map[string]struct{}{aliceUser: {}}, map[string]struct{}{"elsewhere": {}}, false, false, false)
			if got := mustNamespaces(t, scope, aliceCtx, secretsGVR); !equal(got, []string{"team-x"}) {
				t.Fatalf("alice reads secrets in %v: a failed review dropped her own namespace", got)
			}
			layer := aliceLayer(scope)
			scope.mu.Lock()
			// Her only own namespace failed: the run failed as a whole and kept
			// the result under the carry rules.
			known, partial, retryAt := layer.result.known["team-x"], layer.result.health.partial(), layer.retry.retryAt
			scope.mu.Unlock()
			if !known.carried || !partial || retryAt.IsZero() {
				t.Fatalf("carried=%v partial=%v retryAt=%v", known.carried, partial, retryAt)
			}

			tc.end(scope)
			if got := mustNamespaces(t, scope, aliceCtx, secretsGVR); len(got) != 0 {
				t.Fatalf("alice reads secrets in %v: the carry outlived the change", got)
			}
		})
	}
}

// A due retry of a layer with a result runs in the background; one of a
// layer without a result only wakes its user's subscribers, whose reads run it.
func TestPersonalLayer_TimerRunsWithAResultAndWakesWithout(t *testing.T) {
	scope, backend, _, notified := followedLayer(t, Config{RefreshTTL: time.Hour})
	layer := aliceLayer(scope)
	before := callerCalls(backend)
	scope.mu.Lock()
	layer.retry.retryAt = time.Now()
	scope.mu.Unlock()
	scope.onLayerTimer(layer)
	waitFor(t, "a background run of the layer", func() bool { return callerCalls(backend) > before })

	waitFor(t, "the run to end", func() bool {
		scope.mu.Lock()
		defer scope.mu.Unlock()
		return layer.inFlight == nil
	})
	drain(notified)
	scope.mu.Lock()
	layer.result = nil
	layer.retry.retryAt = time.Now()
	scope.mu.Unlock()
	before = callerCalls(backend)
	scope.onLayerTimer(layer)
	waitNotified(t, notified)
	time.Sleep(50 * time.Millisecond)
	if callerCalls(backend) != before {
		t.Fatal("the timer evaluated a layer without a result instead of waking its reader")
	}
}

// A layer nobody follows any more fires nothing for its passed refresh or
// retry, and goes at its idle deadline.
func TestPersonalLayer_UnfollowedLayerFiresNothingButGoes(t *testing.T) {
	registry, backend, _, _ := personalRegistryWith(t, Config{RefreshTTL: time.Hour})
	aliceCtx := as(aliceUser, "dev")
	scope := acquireAs(t, registry, aliceCtx)
	mustView(t, scope, aliceCtx)
	layer := aliceLayer(scope)
	before := callerCalls(backend)
	scope.mu.Lock()
	layer.retry.refreshAt, layer.retry.retryAt = time.Now(), time.Now()
	scope.scheduleLayerLocked(layer)
	armed := layer.timer != nil
	scope.mu.Unlock()
	if !armed {
		t.Fatal("no idle deadline armed")
	}
	time.Sleep(50 * time.Millisecond)
	if callerCalls(backend) != before {
		t.Fatal("an unfollowed layer was evaluated by its timer")
	}
	scope.mu.Lock()
	layer.retry.idleAt = time.Now()
	scope.mu.Unlock()
	scope.onLayerTimer(layer)
	if personalLayerCount(scope) != 0 {
		t.Fatal("the idle layer stayed")
	}
}

// A followed layer whose runs keep failing runs at most the backoff steps plus
// one per RefreshTTL, and one more when its kept states expire.
func TestPersonalLayer_RepeatedFailuresRunBounded(t *testing.T) {
	ttl := 400 * time.Millisecond
	scope, backend, _, _ := followedLayer(t, Config{
		RefreshTTL: ttl, CarryTTL: ttl / 2, RetryBackoff: []time.Duration{10 * time.Millisecond, 10 * time.Millisecond},
	})
	layer := aliceLayer(scope)
	backend.mu.Lock()
	backend.callerErr = errors.New("not impersonating")
	backend.mu.Unlock()
	start := callerCalls(backend)
	scope.mu.Lock()
	layer.retry.refreshAt = time.Now().Add(-time.Hour)
	scope.scheduleLayerLocked(layer)
	scope.mu.Unlock()
	time.Sleep(ttl * 5 / 2)
	if runs := callerCalls(backend) - start; runs < 3 || runs > 10 {
		t.Fatalf("%d layer runs in 2.5 TTL, want at least the retries and at most 3 per window plus the expiry", runs)
	}
}

func TestPersonalLayer_ResetClearsTheDeadlinesButTheIdleOne(t *testing.T) {
	scope, _, _, _ := followedLayer(t, Config{RefreshTTL: time.Hour})
	layer := aliceLayer(scope)
	scope.mu.Lock()
	layer.retry.retryAt, layer.retry.fastUsed = time.Now().Add(time.Minute), 2
	scope.mu.Unlock()
	scope.reset()
	scope.mu.Lock()
	defer scope.mu.Unlock()
	r := layer.retry
	if !r.retryAt.IsZero() || !r.refreshAt.IsZero() || !r.carriedExpiry.IsZero() || r.fastUsed != 0 || r.idleAt.IsZero() {
		t.Fatalf("layer deadlines after a reset: %+v", r)
	}
}

// An evaluation that answered for none of the namespaces because it ran out
// of time keeps that: it is not retried fast.
func TestIncompleteError_KeepsSlow(t *testing.T) {
	slow := incompleteError(evalHealth{slow: true})
	if !errors.Is(slow, errEvaluationIncomplete) || !IsTemporary(slow) || !slowFailure(slow) {
		t.Fatalf("%v: want incomplete, temporary and slow", slow)
	}
	if fast := incompleteError(evalHealth{}); slowFailure(fast) {
		t.Fatalf("%v: a plain incomplete evaluation is retried fast", fast)
	}
	if layer := fmt.Errorf("%w: %w", errPersonalUnavailable, slow); !slowFailure(layer) {
		t.Fatal("a layer's slow failure lost its slowness")
	}
}

// A failed run keeps an evaluation with nothing to judge entry by entry —
// here no candidates at all — as a whole, until CarryTTL.
func TestScope_FailedRunKeepsAnEmptyEvaluationWhole(t *testing.T) {
	cluster := newFakeCluster()
	cluster.rules = map[string][]authorizationv1.ResourceRule{}
	registry, backend := newTestRegistry(t, cluster, Config{RefreshTTL: time.Hour})
	backend.contextNS = ""
	scope := acquire(t, registry, "c1")
	t.Cleanup(scope.Subscribe(func() {}))
	if view, err := scope.View(context.Background()); err != nil || len(view.Namespaces) != 0 {
		t.Fatalf("view = %+v err=%v, want an empty answer", view, err)
	}
	backend.mu.Lock()
	backend.clientErr = errors.New("remote cluster unreachable")
	backend.mu.Unlock()
	_ = scope.Refresh(context.Background())
	scope.mu.Lock()
	kept, expiry := scope.eval, scope.retry.carriedExpiry
	scope.mu.Unlock()
	if kept == nil || !kept.keptWhole || !expiry.Equal(kept.seenAt.Add(2*time.Hour)) {
		t.Fatalf("kept=%v expiry=%v: the empty answer was not kept whole until CarryTTL", kept != nil, expiry)
	}
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatalf("View after a failed run: %v", err)
	}
	scope.mu.Lock()
	scope.eval.seenAt = scope.eval.seenAt.Add(-3 * time.Hour)
	scope.mu.Unlock()
	_ = scope.Refresh(context.Background())
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if scope.eval != nil {
		t.Fatal("an evaluation kept whole outlived CarryTTL")
	}
}

// A due TTL refresh asks the next installed run to drop the pins at once, so
// a refresh run that is overtaken or fails still passes it on.
func TestScope_DueRefreshAlwaysPassesThePinDropOn(t *testing.T) {
	cluster := newFakeCluster()
	scope, _ := followedScope(t, cluster, Config{RefreshTTL: time.Hour})
	scope.ReportForbidden("team-a", podsGVR)
	release := make(chan struct{})
	cluster.blockReviews(release)
	scope.mu.Lock()
	scope.retry.refreshAt = time.Now()
	scope.mu.Unlock()
	scope.onTimer()
	cluster.waitBlocked(t)
	scope.mu.Lock()
	pending, refresh := scope.clearPinsPending, scope.inFlight
	scope.advanceEpochLocked() // overtaken: new hints
	scope.mu.Unlock()
	cluster.mu.Lock()
	cluster.block = nil
	cluster.mu.Unlock()
	close(release)
	<-refresh.done
	if !pending || !scope.isPinned("team-a", podsGVR) {
		t.Fatalf("clearPinsPending=%v: a due refresh must ask for the pin drop, its overtaken run installs nothing", pending)
	}
	// The next installed run — not a refresh itself — drops them.
	scope.mu.Lock()
	next := scope.startLocked(context.Background(), false)
	scope.mu.Unlock()
	<-next.done
	if scope.isPinned("team-a", podsGVR) {
		t.Fatal("the pins outlived the next install after an overtaken refresh")
	}
}

// Only the object failed: the fresh rules decide the state — a revoked
// namespace is not kept accessible — and the last object is kept beside it,
// by its own age.
func TestScope_FailedGetKeepsOnlyTheObject(t *testing.T) {
	cluster := newFakeCluster()
	scope, _ := followedScope(t, cluster, Config{RefreshTTL: time.Hour})
	seen, _ := knownOf(scope, "team-a")
	cluster.mu.Lock()
	cluster.rules = map[string][]authorizationv1.ResourceRule{} // access revoked
	cluster.getErr = apierrors.NewServiceUnavailable("etcd leader change")
	cluster.mu.Unlock()
	if err := scope.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	view, _ := scope.View(context.Background())
	a, _ := stateOf(view, "team-a")
	if a.State != StateNoAccess || a.Object == nil {
		t.Fatalf("team-a = %+v: want the fresh NoAccess with the last object", a)
	}
	known, _ := knownOf(scope, "team-a")
	scope.mu.Lock()
	objectFailed, retryAt := scope.eval.health.objectFailed["team-a"], scope.retry.retryAt
	scope.mu.Unlock()
	if known.carried || !known.objectAt.Equal(seen.objectAt) || known.at.Equal(seen.at) || !objectFailed || retryAt.IsZero() {
		t.Fatalf("known=%+v seen=%+v objectFailed=%v retryAt=%v", known, seen, objectFailed, retryAt)
	}
	// Past CarryTTL the object goes too; the state stays the fresh one.
	scope.mu.Lock()
	entry := scope.eval.known["team-a"]
	entry.objectAt = entry.objectAt.Add(-3 * time.Hour)
	scope.eval.known["team-a"] = entry
	scope.mu.Unlock()
	if err := scope.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	view, _ = scope.View(context.Background())
	if a, _ := stateOf(view, "team-a"); a.State != StateNoAccess || a.Object != nil {
		t.Fatalf("team-a = %+v: an object past CarryTTL was kept", a)
	}
}

func TestScope_UninstalledResultSetsTheIdleDeadline(t *testing.T) {
	cluster := newFakeCluster()
	registry, _ := newTestRegistry(t, cluster, Config{RefreshTTL: time.Hour})
	scope := acquire(t, registry, "c1")
	scope.mu.Lock()
	defer scope.mu.Unlock()
	run := &evalRun{done: make(chan struct{})}
	now := time.Now()
	scope.retry.carriedExpiry = now.Add(time.Minute)
	if _, changed := scope.landLocked(run, newEvaluation(View{}, 0), true, false, now); changed {
		t.Fatal("an uninstalled result changed the view")
	}
	if !scope.retry.idleAt.Equal(now.Add(time.Hour)) || !scope.retry.carriedExpiry.IsZero() || !scope.clearPinsPending {
		t.Fatalf("idleAt=%v carriedExpiry=%v clearPinsPending=%v", scope.retry.idleAt, scope.retry.carriedExpiry, scope.clearPinsPending)
	}
}

func TestScope_DerivedInstallNotifiesOnlyOnChange(t *testing.T) {
	cluster := newFakeCluster()
	registry, _ := newTestRegistry(t, cluster, Config{RefreshTTL: time.Hour})
	registry.SetHints("c1", []string{"team-b"})
	scope := acquire(t, registry, "c1")
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	generation := scope.generation
	if scope.installDerivedLocked(scope.deriveLocked(scope.eval, time.Now())) || scope.generation != generation {
		t.Fatal("a derivation equal to the current evaluation counted as a change")
	}
	scope.staleSeq = scope.eval.runSeq + 1
	scope.unpin["team-b"] = scope.staleSeq // team-b may no longer be served
	if !scope.installDerivedLocked(scope.deriveLocked(scope.eval, time.Now())) || scope.generation == generation {
		t.Fatal("a derivation that turned team-b Unknown did not count as a change")
	}
}

// A refresh of a layer due while its run is in flight is that run: the result
// stays fresh for readers, no second run starts.
func TestPersonalLayer_RefreshDueDuringARunIsOneRun(t *testing.T) {
	scope, backend, alice, _ := followedLayer(t, Config{RefreshTTL: time.Hour})
	layer := aliceLayer(scope)
	release := make(chan struct{})
	alice.blockReviews(release)
	scope.mu.Lock()
	result := layer.result
	run := scope.startLayerLocked(layer, result.names, result.crb, result.truncated)
	layer.retry.refreshAt = time.Now()
	seq := layer.seq
	scope.mu.Unlock()
	alice.waitBlocked(t)
	before := callerCalls(backend)
	scope.onLayerTimer(layer)
	scope.mu.Lock()
	same, pending, fresh := layer.inFlight == run, layer.clearPinsPending, layer.seq == seq
	scope.mu.Unlock()
	alice.mu.Lock()
	alice.block = nil
	alice.mu.Unlock()
	close(release)
	<-run.done
	if !same || !pending || !fresh {
		t.Fatalf("same run=%v clearPinsPending=%v result fresh=%v", same, pending, fresh)
	}
	mustNamespaces(t, scope, as(aliceUser, "dev"), secretsGVR)
	if got := callerCalls(backend) - before; got != 0 {
		t.Fatalf("%d more layer runs: a refresh due during a run is that run", got)
	}
}
