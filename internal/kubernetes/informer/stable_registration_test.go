// stable_registration_test.go — the handle AddEventHandlerWithRegistration
// returns keeps no inner informer alive across a revive, answers for the current inner
// informer, and still removes the handler there; ReplayDelivered hands out the inner
// registration's own channel.
package informer

import (
	"context"
	"runtime"
	"testing"
	"time"
	"weak"

	"k8s.io/client-go/tools/cache"
)

func reviveOnce(t *testing.T, pool *InformerPool, probe *reviveWatchRegistrationProbe) {
	t.Helper()
	suspendAndResume(t, pool, reviveTestCluster)
	if _, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", ""); err != nil {
		t.Fatalf("revive GetOrCreate: %v", err)
	}
	probe.awaitNext(t)
}

// A holder that kept client-go's own registration, whose sync checker
// points at its sharedIndexInformer, would keep the first inner informer and its
// whole store alive across every revive. A weak pointer to an object of the first store tells: a
// finalizer would not, the informer sits in a reference cycle.
func TestStableRegistration_ReviveReleasesFirstStore(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	probe := installReviveWatchRegistrationProbe(t, dyn)
	createPod(t, dyn, "default", "first-store")
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	probe.awaitNext(t)
	holder, err := mi.AddEventHandlerWithRegistration(newMockRegularHandler())
	if err != nil {
		t.Fatalf("AddEventHandlerWithRegistration: %v", err)
	}
	if !waitFor(t, 5*time.Second, func() bool { return len(mi.ListCachedKeys()) == 1 }) {
		t.Fatal("pod never reached the cache")
	}
	stored := weak.Make(mi.storeList()[0].(*compactObject))

	reviveOnce(t, pool, probe)

	if !waitFor(t, 5*time.Second, func() bool {
		runtime.GC()
		return stored.Value() == nil
	}) {
		t.Fatal("the first informer's store is still reachable after a revive")
	}
	runtime.KeepAlive(holder)
}

// The removed entry's vacated slot must not keep its holder: reregisterHandlersUnderLock
// never visits it, so its inner registration would pin the informer it belonged to.
func TestStableRegistration_RemovedEntryPinsNoStoreAfterRevive(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	probe := installReviveWatchRegistrationProbe(t, dyn)
	createPod(t, dyn, "default", "first-store")
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	probe.awaitNext(t)
	keep, err := mi.AddEventHandlerWithRegistration(newMockRegularHandler())
	if err != nil {
		t.Fatalf("register keep: %v", err)
	}
	gone, err := mi.AddEventHandlerWithRegistration(newMockRegularHandler())
	if err != nil {
		t.Fatalf("register gone: %v", err)
	}
	if !waitFor(t, 5*time.Second, func() bool { return len(mi.ListCachedKeys()) == 1 }) {
		t.Fatal("pod never reached the cache")
	}
	stored := weak.Make(mi.storeList()[0].(*compactObject))
	if err := mi.RemoveEventHandler(gone); err != nil {
		t.Fatalf("RemoveEventHandler: %v", err)
	}
	gone = nil //nolint:ineffassign,wastedassign // drop the test's own reference

	reviveOnce(t, pool, probe)

	if !waitFor(t, 5*time.Second, func() bool {
		runtime.GC()
		return stored.Value() == nil
	}) {
		t.Fatal("the first informer's store is still reachable after a revive (vacated slot)")
	}
	runtime.KeepAlive(keep)
}

func TestStableRegistration_FollowsTheRevivedInnerAndRemovesThere(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	probe := installReviveWatchRegistrationProbe(t, dyn)
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	probe.awaitNext(t)
	h := newMockRegularHandler()
	holder, err := mi.AddEventHandlerWithRegistration(h)
	if err != nil {
		t.Fatalf("AddEventHandlerWithRegistration: %v", err)
	}
	checker := holder.HasSyncedChecker() // handed out before the revive

	reviveOnce(t, pool, probe)

	added := func() int {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.addedEvents)
	}
	// Positive control: the handler sits on the revived informer.
	createPod(t, dyn, "default", "before-remove")
	if !waitFor(t, 5*time.Second, func() bool { return added() == 1 }) {
		t.Fatalf("handler got %d adds on the revived informer, want 1", added())
	}
	if !holder.HasSynced() {
		t.Fatal("holder does not report the revived informer's sync")
	}
	select {
	case <-checker.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a checker handed out before the revive never completes")
	}

	// A control handler that stays proves the next add was dispatched.
	control := newMockRegularHandler()
	if _, err := mi.AddEventHandlerWithRegistration(control); err != nil {
		t.Fatalf("register control: %v", err)
	}
	if err := mi.RemoveEventHandler(holder); err != nil {
		t.Fatalf("RemoveEventHandler: %v", err)
	}
	createPod(t, dyn, "default", "after-remove")
	if !waitFor(t, 5*time.Second, func() bool {
		control.mu.Lock()
		defer control.mu.Unlock()
		return len(control.addedEvents) == 2
	}) {
		t.Fatal("control handler did not see both pods")
	}
	time.Sleep(100 * time.Millisecond) // the removed one would have been dispatched alongside
	if got := added(); got != 1 {
		t.Fatalf("removed handler got %d adds, want 1", got)
	}
}

// replayRegistration is an inner registration whose replay is delivered when
// done closes.
type replayRegistration struct{ done chan struct{} }

func (r replayRegistration) HasSynced() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

func (r replayRegistration) HasSyncedChecker() cache.DoneChecker { return replayChecker(r) }

type replayChecker replayRegistration

func (replayChecker) Name() string            { return "replay" }
func (c replayChecker) Done() <-chan struct{} { return c.done }

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// ReplayDelivered is the inner registration's own channel — it
// closes the moment the replay is delivered, not at the next 100 ms poll — and
// closed when there is nothing to wait for.
func TestReplayDelivered(t *testing.T) {
	inner := replayRegistration{done: make(chan struct{})}
	delivered := ReplayDelivered(newStableRegistration(inner))
	if closed(delivered) {
		t.Fatal("closed before the replay was delivered")
	}
	close(inner.done)
	if !closed(delivered) {
		t.Fatal("not closed right after the replay was delivered")
	}
	for name, registration := range map[string]cache.ResourceEventHandlerRegistration{
		"nil": nil, "no inner": newStableRegistration(nil), "namespace set": &setRegistration{},
	} {
		if !closed(ReplayDelivered(registration)) {
			t.Errorf("%s: nothing to wait for, yet not closed", name)
		}
	}
}

// A revive that could not attach the handler leaves the holder unsynced and removable.
func TestStableRegistration_NilInnerIsSafe(t *testing.T) {
	holder := newStableRegistration(nil)
	if holder.HasSynced() {
		t.Fatal("a holder without an inner registration must not report synced")
	}
	select {
	case <-holder.HasSyncedChecker().Done():
		t.Fatal("checker of an unattached holder must not complete")
	case <-time.After(3 * syncCheckPollInterval):
	}
	before := runtime.NumGoroutine()
	holder.markRemoved()
	holder.markRemoved() // idempotent
	// The poll Done started ends with the removal.
	if !waitFor(t, 2*time.Second, func() bool { return runtime.NumGoroutine() < before }) {
		t.Fatalf("the checker's poll outlived the removal: %d goroutines, %d before", runtime.NumGoroutine(), before)
	}
}
