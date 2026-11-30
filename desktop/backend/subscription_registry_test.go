// subscription_registry_test.go — registry coverage.
//
// Race-clean assertions (`go test -race`):
// - Register validates inputs and rejects duplicate subIDs.
// - CancelBySubID + RemoveOnExit are idempotent and lock-safe.
// - OnHeartbeat refreshes lastSeen and supersedes old-session subs after grace.
// - Reaper cancels stale subs synchronously when invoked with reapExpired.
// - Concurrent Register/Cancel/Heartbeat does not race or deadlock.
package backend

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeCancel returns a no-op cancel + a flag updater. Used everywhere a real
// context.CancelFunc would over-instrument the test.
func fakeCancel(flag *atomic.Bool) func() {
	return func() {
		if flag != nil {
			flag.Store(true)
		}
	}
}

func TestRegister_RejectsEmptySubID(t *testing.T) {
	r := newSubscriptionRegistry()
	err := r.Register("", "client-1", "podlogs", func() {}, make(chan struct{}))
	if err == nil {
		t.Fatal("expected error for empty subID")
	}
}

func TestRegister_RejectsEmptyClientSessID(t *testing.T) {
	r := newSubscriptionRegistry()
	err := r.Register("sub-1", "", "podlogs", func() {}, make(chan struct{}))
	if err == nil {
		t.Fatal("expected error for empty clientSessID")
	}
}

func TestRegister_RejectsDuplicateSubID(t *testing.T) {
	r := newSubscriptionRegistry()
	done := make(chan struct{})
	if err := r.Register("sub-1", "client-1", "podlogs", func() {}, done); err != nil {
		t.Fatalf("first register failed: %v", err)
	}
	err := r.Register("sub-1", "client-1", "podlogs", func() {}, done)
	if err == nil {
		t.Fatal("expected error for duplicate subID")
	}
}

func TestRegister_IncrementsCounter(t *testing.T) {
	r := newSubscriptionRegistry()
	for i := 0; i < 5; i++ {
		_ = r.Register(fmt.Sprintf("sub-%d", i), "client-1", "podlogs", func() {}, make(chan struct{}))
	}
	if got := r.cRegister.Load(); got != 5 {
		t.Fatalf("expected cRegister=5, got %d", got)
	}
}

func TestCancelBySubID_NoOpOnMissing(t *testing.T) {
	r := newSubscriptionRegistry()
	// Should not panic, should not increment counter.
	r.CancelBySubID("does-not-exist")
	if got := r.cCancel.Load(); got != 0 {
		t.Fatalf("expected cCancel=0 on no-op, got %d", got)
	}
}

func TestCancelBySubID_CancelsExactSub(t *testing.T) {
	r := newSubscriptionRegistry()
	var cancelledA, cancelledB atomic.Bool
	_ = r.Register("sub-A", "client-1", "podlogs", fakeCancel(&cancelledA), make(chan struct{}))
	_ = r.Register("sub-B", "client-1", "podlogs", fakeCancel(&cancelledB), make(chan struct{}))

	r.CancelBySubID("sub-A")
	if !cancelledA.Load() {
		t.Fatal("expected sub-A to be cancelled")
	}
	if cancelledB.Load() {
		t.Fatal("sub-B should not be touched")
	}
}

func TestRemoveOnExit_Idempotent(t *testing.T) {
	r := newSubscriptionRegistry()
	_ = r.Register("sub-1", "client-1", "podlogs", func() {}, make(chan struct{}))
	r.RemoveOnExit("sub-1")
	r.RemoveOnExit("sub-1") // Second call must be a no-op, not panic.

	r.mu.Lock()
	_, present := r.subs["sub-1"]
	r.mu.Unlock()
	if present {
		t.Fatal("sub-1 should be gone")
	}
}

func TestOnHeartbeat_EmptyClientSessID_NoOp(t *testing.T) {
	r := newSubscriptionRegistry()
	r.OnHeartbeat("", nil)
	if got := r.cHeartbeat.Load(); got != 0 {
		t.Fatalf("expected cHeartbeat=0 on empty session id, got %d", got)
	}
}

func TestOnHeartbeat_UpdatesLastSeen(t *testing.T) {
	r := newSubscriptionRegistry()
	_ = r.Register("sub-1", "client-A", "podlogs", func() {}, make(chan struct{}))

	r.mu.Lock()
	origLastSeen := r.subs["sub-1"].lastSeen
	r.mu.Unlock()

	// Sleep a bit so the heartbeat-induced lastSeen is strictly greater.
	time.Sleep(10 * time.Millisecond)
	r.OnHeartbeat("client-A", []string{"sub-1"})

	r.mu.Lock()
	newLastSeen := r.subs["sub-1"].lastSeen
	r.mu.Unlock()

	if !newLastSeen.After(origLastSeen) {
		t.Fatalf("expected lastSeen advance: orig=%v new=%v", origLastSeen, newLastSeen)
	}
}

func TestOnHeartbeat_FirstHeartbeatDoesNotCancel(t *testing.T) {
	r := newSubscriptionRegistry()
	var cancelled atomic.Bool
	_ = r.Register("sub-1", "client-A", "podlogs", fakeCancel(&cancelled), make(chan struct{}))

	r.OnHeartbeat("client-A", []string{"sub-1"})
	time.Sleep(DefaultSupersessionGrace + 100*time.Millisecond)
	if cancelled.Load() {
		t.Fatal("first heartbeat must not trigger supersession")
	}
}

func TestSupersession_NewClientCancelsOldAfterGrace(t *testing.T) {
	r := newSubscriptionRegistry()
	var cancelled atomic.Bool
	_ = r.Register("sub-old", "client-A", "podlogs", fakeCancel(&cancelled), make(chan struct{}))
	// First HB establishes currentClientSessID=client-A.
	r.OnHeartbeat("client-A", []string{"sub-old"})
	// New session arrives — supersession timer scheduled.
	r.OnHeartbeat("client-B", []string{})

	time.Sleep(DefaultSupersessionGrace + 200*time.Millisecond)
	if !cancelled.Load() {
		t.Fatal("expected old-session sub to be cancelled after grace")
	}
	if got := r.cSupersede.Load(); got != 1 {
		t.Fatalf("expected cSupersede=1, got %d", got)
	}
}

func TestSupersession_OldSessionHeartbeatWithinGraceCancelsTimer(t *testing.T) {
	r := newSubscriptionRegistry()
	var cancelled atomic.Bool
	_ = r.Register("sub-old", "client-A", "podlogs", fakeCancel(&cancelled), make(chan struct{}))
	r.OnHeartbeat("client-A", []string{"sub-old"})
	r.OnHeartbeat("client-B", []string{}) // schedule supersession

	// Old session sends a final heartbeat WITHIN grace.
	time.Sleep(DefaultSupersessionGrace / 2)
	r.OnHeartbeat("client-A", []string{"sub-old"}) // resets timer via Layer-3 path

	time.Sleep(DefaultSupersessionGrace + 200*time.Millisecond)
	if cancelled.Load() {
		t.Fatal("old session reasserted ownership — sub should have survived")
	}
}

func TestReaper_CancelsAfterTTL(t *testing.T) {
	r := newSubscriptionRegistry()
	var cancelled atomic.Bool
	_ = r.Register("sub-1", "client-A", "podlogs", fakeCancel(&cancelled), make(chan struct{}))

	r.mu.Lock()
	r.subs["sub-1"].lastSeen = time.Now().Add(-15 * time.Minute)
	r.mu.Unlock()

	r.reapExpired(time.Now(), 12*time.Minute)
	if !cancelled.Load() {
		t.Fatal("expected reaper to cancel sub past TTL")
	}
	if got := r.cReap.Load(); got != 1 {
		t.Fatalf("expected cReap=1, got %d", got)
	}
}

func TestReaper_DoesNotCancelWithinTTL(t *testing.T) {
	r := newSubscriptionRegistry()
	var cancelled atomic.Bool
	_ = r.Register("sub-1", "client-A", "podlogs", fakeCancel(&cancelled), make(chan struct{}))

	r.mu.Lock()
	r.subs["sub-1"].lastSeen = time.Now().Add(-5 * time.Minute)
	r.mu.Unlock()

	r.reapExpired(time.Now(), 12*time.Minute)
	if cancelled.Load() {
		t.Fatal("sub within TTL should not be reaped")
	}
}

func TestHeartbeat_EmptyClientSessID_Error(t *testing.T) {
	// Direct binding test: ScoutBackend.Heartbeat surfaces missing ClientSessionID
	// as an error so the JS adapter can log/handle without silently dropping.
	b := &ScoutBackend{subs: newSubscriptionRegistry()}
	err := b.Heartbeat(HeartbeatRequest{ClientSessionID: "", SubscriptionIDs: []string{"sub-1"}})
	if err == nil {
		t.Fatal("expected Heartbeat to reject empty ClientSessionID")
	}
}

func TestHeartbeat_DelegatesToRegistry(t *testing.T) {
	// Sanity: Heartbeat with valid input increments cHeartbeat on the registry.
	b := &ScoutBackend{subs: newSubscriptionRegistry()}
	if err := b.Heartbeat(HeartbeatRequest{ClientSessionID: "client-1", SubscriptionIDs: nil}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := b.subs.cHeartbeat.Load(); got != 1 {
		t.Fatalf("expected cHeartbeat=1 after Heartbeat, got %d", got)
	}
}

func TestConcurrent_RegisterCancelHeartbeat(t *testing.T) {
	r := newSubscriptionRegistry()
	var wg sync.WaitGroup
	const N = 100
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			subID := fmt.Sprintf("sub-%d", i)
			_ = r.Register(subID, "client-1", "podlogs", func() {}, make(chan struct{}))
			r.OnHeartbeat("client-1", []string{subID})
			r.CancelBySubID(subID)
			r.RemoveOnExit(subID)
		}(i)
	}
	wg.Wait()

	r.mu.Lock()
	remaining := len(r.subs)
	r.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected empty map after concurrent ops, got %d entries", remaining)
	}
}
