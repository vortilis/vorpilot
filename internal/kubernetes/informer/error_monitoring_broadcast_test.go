// error_monitoring_broadcast_test.go — recovery-lifecycle tests for ManagedInformer:
// registration catch-up OnError, WaitForRecovery, and the broadcast
// fan-out (error/recovery/retrying).
//
// Split out of error_monitoring_test.go so both files stay under the
// 1000-line target. Same package (informer), so the mock
// helpers (newMockErrorAwareHandler/newMockRetryAwareHandler), the revive harness
// (newReviveTestPool/reviveTestCluster) and the *ManagedInformer internals remain in
// scope. Covers: catch-up OnError on a registration during error state (the error
// itself in managed_informer_test.go), WaitForRecovery (healthy/timeout/recovers/
// ctx-cancelled), registered handlers receiving the broadcast,
// identity-dedup of a handler registered twice, and the lock
// discipline (OnError iterated UNLOCKED, no deadlock vs a concurrent RemoveEventHandler).
package informer

import (
	"context"
	"fmt"
	"testing"
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// CATCH-UP OnError TESTS (registration during error state)
// ============================================================================

// TestAddEventHandlerWithRegistration_NoCatchUpWhenHealthy verifies that
// catch-up OnError is NOT called when informer is healthy (no error state).
func TestAddEventHandlerWithRegistration_NoCatchUpWhenHealthy(t *testing.T) {
	mi := newBroadcastTestInformer(t)
	handler := newMockErrorAwareHandler()
	if _, err := mi.AddEventHandlerWithRegistration(handler); err != nil {
		t.Fatalf("AddEventHandlerWithRegistration: %v", err)
	}
	if handler.getErrorCount() != 0 {
		t.Errorf("Expected 0 OnError calls on healthy informer, got %d", handler.getErrorCount())
	}
}

// TestAddEventHandlerWithRegistration_CatchUpThenRecovery verifies the full
// lifecycle: catch-up OnError followed by recovery → OnRecovery on the new handler.
func TestAddEventHandlerWithRegistration_CatchUpThenRecovery(t *testing.T) {
	mi := newBroadcastTestInformer(t)
	mi.handleError(fmt.Errorf("connection refused"))

	handler := newMockErrorAwareHandler()
	if _, err := mi.AddEventHandlerWithRegistration(handler); err != nil {
		t.Fatalf("AddEventHandlerWithRegistration: %v", err)
	}
	if handler.getErrorCount() != 1 {
		t.Fatalf("Expected 1 catch-up OnError call, got %d", handler.getErrorCount())
	}

	mi.handleRecovery()
	if handler.getRecoveryCount() != 1 {
		t.Errorf("Expected 1 OnRecovery call after catch-up, got %d", handler.getRecoveryCount())
	}
}

// ============================================================================
// BROADCAST TESTS (registered handlers)
// ============================================================================

// newBroadcastTestInformer builds a real *ManagedInformer (inner informer present)
// via the revive harness so AddEventHandlerWithRegistration succeeds. Reused by the
// catch-up tests in managed_informer_test.go.
func newBroadcastTestInformer(t *testing.T) *ManagedInformer {
	t.Helper()
	pool, _ := newReviveTestPool(t)
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	// Let the initial list finish first: a recovery it reports after the test
	// injected an error would clear that error (seen once under full -race).
	if !waitFor(t, 5*time.Second, mi.HasSynced) {
		t.Fatal("test informer never synced")
	}
	return mi
}

// TestBroadcastError_DeliversToWithRegistrationHandler verifies that
// a handler registered via AddEventHandlerWithRegistration (the set
// subscriptions use) receives OnError/OnRecovery/OnRetrying from the broadcast union.
func TestBroadcastError_DeliversToWithRegistrationHandler(t *testing.T) {
	mi := newBroadcastTestInformer(t)
	h := newMockErrorAwareHandler()
	if _, err := mi.AddEventHandlerWithRegistration(h); err != nil {
		t.Fatalf("AddEventHandlerWithRegistration: %v", err)
	}

	mi.broadcastError(fmt.Errorf("boom"))
	if got := h.getErrorCount(); got != 1 {
		t.Fatalf("WithRegistration handler OnError count = %d, want 1", got)
	}

	mi.broadcastRecovery()
	if got := h.getRecoveryCount(); got != 1 {
		t.Fatalf("WithRegistration handler OnRecovery count = %d, want 1", got)
	}

	// broadcastRetrying targets RetryAwareEventHandler — register a retry-aware mock too.
	rh := newMockRetryAwareHandler()
	if _, err := mi.AddEventHandlerWithRegistration(rh); err != nil {
		t.Fatalf("AddEventHandlerWithRegistration(retry): %v", err)
	}
	mi.broadcastRetrying(fmt.Errorf("retry"))
	if got := rh.getRetryingCount(); got != 1 {
		t.Fatalf("WithRegistration retry handler OnRetrying count = %d, want 1", got)
	}
}

// TestBroadcast_NoDoubleFireWhenHandlerRegisteredTwice verifies that the
// same handler value registered twice is broadcast to exactly once
// (identity-dedup guard).
func TestBroadcast_NoDoubleFireWhenHandlerRegisteredTwice(t *testing.T) {
	mi := newBroadcastTestInformer(t)
	h := newMockErrorAwareHandler()
	for i := 0; i < 2; i++ {
		if _, err := mi.AddEventHandlerWithRegistration(h); err != nil {
			t.Fatalf("AddEventHandlerWithRegistration: %v", err)
		}
	}

	mi.broadcastError(fmt.Errorf("boom"))
	if got := h.getErrorCount(); got != 1 {
		t.Fatalf("OnError count = %d, want exactly 1 (dedup)", got)
	}
}

// TestBroadcastError_OnErrorNotCalledUnderHandlersMutex verifies that the broadcast
// copies both sets under RLock then iterates UNLOCKED. A handler whose OnError blocks
// must not hold handlersMutex — a concurrent RemoveEventHandler (which takes
// handlersMutex.Lock) must proceed without deadlock. Run under -race.
func TestBroadcastError_OnErrorNotCalledUnderHandlersMutex(t *testing.T) {
	mi := newBroadcastTestInformer(t)
	h := newMockErrorAwareHandler()
	reg, err := mi.AddEventHandlerWithRegistration(h)
	if err != nil {
		t.Fatalf("AddEventHandlerWithRegistration: %v", err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	h.errorCallbackFunc = func(error) {
		close(entered)
		<-release
	}

	done := make(chan struct{})
	go func() {
		mi.broadcastError(fmt.Errorf("boom"))
		close(done)
	}()

	<-entered // OnError is now in flight (would hold handlersMutex if that were violated)
	// RemoveEventHandler takes handlersMutex.Lock — must NOT block on the in-flight OnError.
	removeDone := make(chan error, 1)
	go func() { removeDone <- mi.RemoveEventHandler(reg) }()
	select {
	case err := <-removeDone:
		if err != nil {
			t.Fatalf("RemoveEventHandler during in-flight OnError: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("RemoveEventHandler blocked → OnError held handlersMutex")
	}
	close(release)
	<-done
}

// ============================================================================
// WaitForRecovery LIFECYCLE TESTS
// ============================================================================

func TestManagedInformer_WaitForRecovery_AlreadyHealthy(t *testing.T) {
	// Test WaitForRecovery when already healthy
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	mi := &ManagedInformer{
		logger:     logger,
		errorState: &errorState{isInError: false},
	}

	ctx := context.Background()
	start := time.Now()
	result := mi.WaitForRecovery(ctx, 5*time.Second)
	elapsed := time.Since(start)

	if !result {
		t.Error("Expected WaitForRecovery to return true for healthy informer")
	}

	// Should return immediately
	if elapsed > 50*time.Millisecond {
		t.Errorf("Expected immediate return, took %v", elapsed)
	}
}

func TestManagedInformer_WaitForRecovery_Timeout(t *testing.T) {
	// Test WaitForRecovery timeout
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	mi := &ManagedInformer{
		logger:     logger,
		errorState: &errorState{isInError: true}, // In error state
	}

	ctx := context.Background()
	timeout := 300 * time.Millisecond
	start := time.Now()
	result := mi.WaitForRecovery(ctx, timeout)
	elapsed := time.Since(start)

	if result {
		t.Error("Expected WaitForRecovery to return false on timeout")
	}

	// Should timeout after ~300ms
	if elapsed < timeout {
		t.Errorf("Expected timeout after %v, returned after %v", timeout, elapsed)
	}
	if elapsed > timeout+100*time.Millisecond {
		t.Errorf("Took too long: %v (expected ~%v)", elapsed, timeout)
	}
}

func TestManagedInformer_WaitForRecovery_Recovers(t *testing.T) {
	// Test WaitForRecovery when informer recovers
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	mi := &ManagedInformer{
		logger:     logger,
		errorState: &errorState{isInError: true}, // In error state
	}

	ctx := context.Background()

	// Simulate recovery after 200ms
	go func() {
		time.Sleep(200 * time.Millisecond)
		mi.errorStateMu.Lock()
		mi.errorState.isInError = false
		mi.errorStateMu.Unlock()
	}()

	start := time.Now()
	result := mi.WaitForRecovery(ctx, 2*time.Second)
	elapsed := time.Since(start)

	if !result {
		t.Error("Expected WaitForRecovery to return true when recovered")
	}

	// Should return after ~200ms (polling interval is 200ms)
	if elapsed < 200*time.Millisecond {
		t.Errorf("Returned too fast: %v", elapsed)
	}
	if elapsed > 600*time.Millisecond {
		t.Errorf("Took too long: %v", elapsed)
	}
}

func TestManagedInformer_WaitForRecovery_ContextCancelled(t *testing.T) {
	// Test WaitForRecovery with cancelled context
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	mi := &ManagedInformer{
		logger:     logger,
		errorState: &errorState{isInError: true}, // In error state
	}

	ctx, cancel := context.WithCancel(context.Background())

	// Cancel context after 100ms
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	result := mi.WaitForRecovery(ctx, 5*time.Second)
	elapsed := time.Since(start)

	if result {
		t.Error("Expected WaitForRecovery to return false when context cancelled")
	}

	// Should return after ~100ms
	if elapsed > 300*time.Millisecond {
		t.Errorf("Took too long after context cancel: %v", elapsed)
	}
}
