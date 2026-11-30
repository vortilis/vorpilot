// Package informer - tests for race condition fixes in error monitoring.
//
// Tests cover two race condition fixes:
// - Primary race: atomic flag (watchTerminated) ensures WatchFunc sees previous watch errors
// - Secondary race: watch generation counter prevents stale monitorErrors from calling handleError
//
// These tests are in a separate file because error_monitoring_test.go is already 835 lines.
package informer

import (
	"fmt"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// HELPER: create ManagedInformer for race condition tests
// ============================================================================

func newTestManagedInformer(t *testing.T) *ManagedInformer {
	t.Helper()
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	return &ManagedInformer{
		logger:     logger,
		errorState: &errorState{},
	}
}

// ============================================================================
// TESTS: Atomic flag (consumeWatchTerminated)
// ============================================================================

func TestConsumeWatchTerminated_NotSet(t *testing.T) {
	mi := newTestManagedInformer(t)

	terminated, err := mi.consumeWatchTerminated()
	if terminated {
		t.Error("Expected terminated=false when flag not set")
	}
	if err != nil {
		t.Errorf("Expected err=nil when flag not set, got: %v", err)
	}
}

func TestConsumeWatchTerminated_SetThenConsume(t *testing.T) {
	mi := newTestManagedInformer(t)

	testErr := fmt.Errorf("test watch error")
	mi.setWatchTerminated(testErr)

	terminated, err := mi.consumeWatchTerminated()
	if !terminated {
		t.Error("Expected terminated=true after setWatchTerminated")
	}
	if err == nil {
		t.Fatal("Expected non-nil error after setWatchTerminated")
	}
	if err.Error() != testErr.Error() {
		t.Errorf("Expected error %q, got %q", testErr.Error(), err.Error())
	}
}

func TestConsumeWatchTerminated_OnlyOnce(t *testing.T) {
	mi := newTestManagedInformer(t)

	mi.setWatchTerminated(fmt.Errorf("test error"))

	// First consume should succeed
	terminated1, _ := mi.consumeWatchTerminated()
	if !terminated1 {
		t.Error("First consume should return true")
	}

	// Second consume should return false (CAS semantics)
	terminated2, err2 := mi.consumeWatchTerminated()
	if terminated2 {
		t.Error("Second consume should return false (CAS already consumed)")
	}
	if err2 != nil {
		t.Errorf("Second consume should return nil error, got: %v", err2)
	}
}

func TestConsumeWatchTerminated_OverwritesPrevious(t *testing.T) {
	mi := newTestManagedInformer(t)

	mi.setWatchTerminated(fmt.Errorf("first error"))
	mi.setWatchTerminated(fmt.Errorf("second error"))

	terminated, err := mi.consumeWatchTerminated()
	if !terminated {
		t.Error("Expected terminated=true")
	}
	if err == nil || err.Error() != "second error" {
		t.Errorf("Expected last-writer-wins error 'second error', got: %v", err)
	}
}

func TestConsumeWatchTerminated_NilGuard(t *testing.T) {
	mi := newTestManagedInformer(t)

	// Manually set flag=true without setting error pointer (abnormal state)
	mi.watchTerminated.Store(true)
	// watchTerminatedErr remains zero value (nil pointer)

	terminated, err := mi.consumeWatchTerminated()
	if !terminated {
		t.Error("Expected terminated=true")
	}
	if err == nil {
		t.Fatal("Expected fallback error, got nil (would panic on *nil dereference)")
	}
	// Should get defensive fallback error, not panic
	if err.Error() != "watch terminated (unknown error)" {
		t.Errorf("Unexpected fallback error: %v", err)
	}
}

// ============================================================================
// TESTS: Primary race condition fix
// ============================================================================

func TestRaceConditionFix_FastPath(t *testing.T) {
	// Scenario: monitorErrors() hasn't read errorCh yet when WatchFunc runs.
	// Atomic flag provides synchronous path for error detection.
	//
	// Timeline:
	// 1. monitor() sets atomic flag (setWatchTerminated)
	// 2. WatchFunc: consumeWatchTerminated() → true → handleError()
	// 3. WatchFunc: handleRecovery() → broadcasts OnRecovery
	// Result: handler gets OnError + OnRecovery (correct recovery)
	mi := newTestManagedInformer(t)

	handler := newMockErrorAwareHandler()
	mi.withRegistrationHandlers = registeredForTest(handler)

	// Simulate: monitor() detected error and set atomic flag
	testErr := fmt.Errorf("watch channel closed")
	mi.setWatchTerminated(testErr)

	// Simulate: WatchFunc sequence (consume → handleError → handleRecovery)
	if terminated, termErr := mi.consumeWatchTerminated(); terminated {
		mi.handleError(termErr)
	}
	mi.handleRecovery()

	// Verify: handler received exactly 1 OnError and 1 OnRecovery
	if handler.getErrorCount() != 1 {
		t.Errorf("Expected 1 OnError call, got %d", handler.getErrorCount())
	}
	if handler.getRecoveryCount() != 1 {
		t.Errorf("Expected 1 OnRecovery call, got %d", handler.getRecoveryCount())
	}

	// Verify: error state is clean after recovery
	mi.errorStateMu.RLock()
	if mi.errorState.isInError {
		t.Error("Expected isInError=false after recovery")
	}
	mi.errorStateMu.RUnlock()
}

func TestRaceConditionFix_SlowPath(t *testing.T) {
	// Scenario: monitorErrors() processed the error before WatchFunc runs.
	// Both errorCh path and atomic flag path fire — handleError must be idempotent.
	//
	// Timeline:
	// 1. monitorErrors() reads errorCh → handleError() (1st call, sets isInError=true, broadcasts OnError)
	// 2. WatchFunc: consumeWatchTerminated() → true → handleError() (2nd call, idempotent — just increments count)
	// 3. WatchFunc: handleRecovery() → broadcasts OnRecovery
	// Result: OnError called once (idempotent), OnRecovery called once
	mi := newTestManagedInformer(t)

	handler := newMockErrorAwareHandler()
	mi.withRegistrationHandlers = registeredForTest(handler)

	testErr := fmt.Errorf("watch channel closed")

	// Step 1: monitorErrors() path already processed the error
	mi.handleError(testErr)
	if handler.getErrorCount() != 1 {
		t.Fatalf("Expected 1 OnError after first handleError, got %d", handler.getErrorCount())
	}

	// Atomic flag was also set by monitor()
	mi.setWatchTerminated(testErr)

	// Step 2: WatchFunc consumes flag and calls handleError (idempotent)
	if terminated, termErr := mi.consumeWatchTerminated(); terminated {
		mi.handleError(termErr) // 2nd call — already in error state, just increments count
	}

	// Step 3: handleRecovery
	mi.handleRecovery()

	// Verify: OnError was broadcast only once (handleError is idempotent)
	if handler.getErrorCount() != 1 {
		t.Errorf("Expected 1 OnError (idempotent), got %d", handler.getErrorCount())
	}
	if handler.getRecoveryCount() != 1 {
		t.Errorf("Expected 1 OnRecovery, got %d", handler.getRecoveryCount())
	}
}

// ============================================================================
// TESTS: Secondary race condition fix (watch generation)
// ============================================================================

func TestWatchGeneration_StaleMonitorExits(t *testing.T) {
	// Scenario: old monitorErrors goroutine (gen=1) reads error from errorCh
	// AFTER new WatchFunc has incremented generation to 2.
	// Stale goroutine should exit without calling handleError.
	mi := newTestManagedInformer(t)
	mi.stopCh = make(chan struct{})

	handler := newMockErrorAwareHandler()
	mi.withRegistrationHandlers = registeredForTest(handler)

	// Create wrapper with mock watch
	mockW := newMockWatch()
	wrapper := newErrorMonitoringWatchWrapper(mockW, mi)
	defer wrapper.Stop()

	// Simulate: new WatchFunc already ran and incremented generation
	mi.watchGeneration.Store(2)

	// Start old monitorErrors with stale generation (1)
	go mi.monitorErrors(wrapper, 1)

	// Send error event through mock watch → monitor() → errorCh → monitorErrors
	errorStatus := &metav1.Status{
		Status:  "Failure",
		Message: "test error",
		Reason:  "InternalError",
		Code:    500,
	}
	mockW.sendEvent(watch.Event{Type: watch.Error, Object: errorStatus})

	// Wait for propagation
	time.Sleep(300 * time.Millisecond)

	// Verify: handleError was NOT called by stale monitorErrors (generation mismatch → exit)
	if handler.getErrorCount() != 0 {
		t.Errorf("Expected 0 OnError from stale monitorErrors, got %d", handler.getErrorCount())
	}
}

func TestWatchGeneration_CurrentMonitorWorks(t *testing.T) {
	// Scenario: current monitorErrors goroutine (gen=2) with matching generation
	// should process errors normally.
	mi := newTestManagedInformer(t)
	mi.stopCh = make(chan struct{})

	handler := newMockErrorAwareHandler()
	mi.withRegistrationHandlers = registeredForTest(handler)

	// Create wrapper with mock watch
	mockW := newMockWatch()
	wrapper := newErrorMonitoringWatchWrapper(mockW, mi)
	defer wrapper.Stop()

	// Set generation to 2 and start monitorErrors with matching generation
	mi.watchGeneration.Store(2)
	go mi.monitorErrors(wrapper, 2)

	// Send error event
	errorStatus := &metav1.Status{
		Status:  "Failure",
		Message: "test error",
		Reason:  "InternalError",
		Code:    500,
	}
	mockW.sendEvent(watch.Event{Type: watch.Error, Object: errorStatus})

	// Wait for propagation
	time.Sleep(300 * time.Millisecond)

	// Verify: handleError WAS called (generation matches)
	if handler.getErrorCount() == 0 {
		t.Error("Expected OnError from current monitorErrors (generation matches)")
	}
}

func TestWatchGeneration_FullRecoveryFlow(t *testing.T) {
	// End-to-end scenario:
	// 1. Watch error → monitor() sets atomic flag + sends to errorCh
	// 2. New WatchFunc: generation++ → startErrorMonitoring(gen=2) → consume flag → handleError → handleRecovery
	// 3. Old monitorErrors (gen=1) reads error → generation mismatch → exit
	// Result: exactly 1 OnError, exactly 1 OnRecovery, NO spurious re-error
	mi := newTestManagedInformer(t)
	mi.stopCh = make(chan struct{})

	handler := newMockErrorAwareHandler()
	mi.withRegistrationHandlers = registeredForTest(handler)

	// --- Step 1: Simulate old watch error ---

	// Set atomic flag (as monitor() would do)
	watchErr := fmt.Errorf("watch channel closed")
	mi.setWatchTerminated(watchErr)

	// Create old wrapper for stale monitorErrors
	oldMockW := newMockWatch()
	oldWrapper := newErrorMonitoringWatchWrapper(oldMockW, mi)

	// Start old monitorErrors with generation 1
	mi.watchGeneration.Store(1)
	go mi.monitorErrors(oldWrapper, 1)

	// --- Step 2: Simulate new WatchFunc ---

	// Increment generation (new WatchFunc)
	currentGen := mi.watchGeneration.Add(1) // Now 2

	// Consume atomic flag → handleError
	if terminated, termErr := mi.consumeWatchTerminated(); terminated {
		mi.handleError(termErr)
	}

	// handleRecovery
	mi.handleRecovery()

	// --- Step 3: Old monitorErrors reads error ---

	// Send error to old wrapper's errorCh (simulating buffered error being read)
	// The old monitorErrors goroutine should detect generation mismatch (1 != 2) and exit
	oldMockW.sendEvent(watch.Event{
		Type: watch.Error,
		Object: &metav1.Status{
			Status:  "Failure",
			Message: "old buffered error",
			Reason:  "Gone",
			Code:    410,
		},
	})

	// Wait for old monitorErrors to process and exit
	time.Sleep(300 * time.Millisecond)

	// Stop old wrapper
	oldWrapper.Stop()

	// --- Verify ---

	if handler.getErrorCount() != 1 {
		t.Errorf("Expected exactly 1 OnError, got %d", handler.getErrorCount())
	}
	if handler.getRecoveryCount() != 1 {
		t.Errorf("Expected exactly 1 OnRecovery, got %d", handler.getRecoveryCount())
	}

	// Verify generation is correct
	if mi.watchGeneration.Load() != currentGen {
		t.Errorf("Expected generation=%d, got %d", currentGen, mi.watchGeneration.Load())
	}
}

// ============================================================================
// TESTS: Concurrency (race detector validation)
// ============================================================================

func TestAtomicFlag_ConcurrentAccess(t *testing.T) {
	// Stress test: concurrent set/consume calls should not trigger race detector.
	mi := newTestManagedInformer(t)

	var wg sync.WaitGroup
	const goroutines = 100

	// Half goroutines set, half consume
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			if id%2 == 0 {
				mi.setWatchTerminated(fmt.Errorf("error from goroutine %d", id))
			} else {
				_, _ = mi.consumeWatchTerminated()
			}
		}(i)
	}

	wg.Wait()
	// No assertion needed — test passes if no race detected by -race flag
}

// ============================================================================
// MOCK: RetryAwareEventHandler
// ============================================================================

// mockRetryAwareHandler implements RetryAwareEventHandler for tests.
type mockRetryAwareHandler struct {
	mockErrorAwareHandler
	retryingErrors []error
}

func newMockRetryAwareHandler() *mockRetryAwareHandler {
	return &mockRetryAwareHandler{
		mockErrorAwareHandler: *newMockErrorAwareHandler(),
		retryingErrors:        make([]error, 0),
	}
}

func (m *mockRetryAwareHandler) OnRetrying(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.retryingErrors = append(m.retryingErrors, err)
}

func (m *mockRetryAwareHandler) getRetryingCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.retryingErrors)
}

// ============================================================================
// TESTS: broadcastRetrying
// ============================================================================

// TestBroadcastRetrying_CalledOnSubsequentErrors verifies that handleError
// calls broadcastRetrying (→ OnRetrying) on 2nd+ error, not broadcastError.
func TestBroadcastRetrying_CalledOnSubsequentErrors(t *testing.T) {
	mi := newTestManagedInformer(t)
	handler := newMockRetryAwareHandler()
	mi.withRegistrationHandlers = append(mi.withRegistrationHandlers, registeredForTest(handler)...)

	// 1st error → broadcastError → OnError (1 time)
	mi.handleError(fmt.Errorf("error 1"))
	if handler.getErrorCount() != 1 {
		t.Fatalf("Expected 1 OnError after 1st handleError, got %d", handler.getErrorCount())
	}
	if handler.getRetryingCount() != 0 {
		t.Fatalf("Expected 0 OnRetrying after 1st handleError, got %d", handler.getRetryingCount())
	}

	// 2nd error → broadcastRetrying → OnRetrying
	mi.handleError(fmt.Errorf("error 2"))
	if handler.getErrorCount() != 1 {
		t.Fatalf("Expected still 1 OnError after 2nd handleError, got %d", handler.getErrorCount())
	}
	if handler.getRetryingCount() != 1 {
		t.Fatalf("Expected 1 OnRetrying after 2nd handleError, got %d", handler.getRetryingCount())
	}

	// 3rd error → broadcastRetrying again
	mi.handleError(fmt.Errorf("error 3"))
	if handler.getRetryingCount() != 2 {
		t.Fatalf("Expected 2 OnRetrying after 3rd handleError, got %d", handler.getRetryingCount())
	}
}

// TestBroadcastRetrying_OnlyRetryAwareHandlers verifies that broadcastRetrying
// only calls OnRetrying on RetryAwareEventHandler, not on plain ErrorAwareEventHandler.
func TestBroadcastRetrying_OnlyRetryAwareHandlers(t *testing.T) {
	mi := newTestManagedInformer(t)

	regularHandler := newMockRegularHandler()
	errorAwareHandler := newMockErrorAwareHandler()
	retryAwareHandler := newMockRetryAwareHandler()

	mi.withRegistrationHandlers = append(mi.withRegistrationHandlers, registeredForTest(regularHandler, errorAwareHandler, retryAwareHandler)...)

	// 1st error → OnError to both error-aware handlers
	mi.handleError(fmt.Errorf("error 1"))
	if errorAwareHandler.getErrorCount() != 1 {
		t.Fatalf("Expected 1 OnError on errorAwareHandler, got %d", errorAwareHandler.getErrorCount())
	}
	if retryAwareHandler.getErrorCount() != 1 {
		t.Fatalf("Expected 1 OnError on retryAwareHandler, got %d", retryAwareHandler.getErrorCount())
	}

	// 2nd error → OnRetrying ONLY to retryAwareHandler
	mi.handleError(fmt.Errorf("error 2"))
	if errorAwareHandler.getErrorCount() != 1 {
		t.Fatalf("errorAwareHandler should still have 1 OnError, got %d", errorAwareHandler.getErrorCount())
	}
	if retryAwareHandler.getRetryingCount() != 1 {
		t.Fatalf("Expected 1 OnRetrying on retryAwareHandler, got %d", retryAwareHandler.getRetryingCount())
	}
}

// TestBroadcastRetrying_PanicRecovery verifies that a panic in OnRetrying
// does not crash the informer and other handlers still receive calls.
func TestBroadcastRetrying_PanicRecovery(t *testing.T) {
	mi := newTestManagedInformer(t)

	// Handler that panics in OnRetrying
	panicHandler := newMockRetryAwareHandler()
	panicHandler.errorCallbackFunc = nil // OnError is fine
	normalHandler := newMockRetryAwareHandler()

	mi.withRegistrationHandlers = append(mi.withRegistrationHandlers, registeredForTest(panicHandler, normalHandler)...)

	// Override OnRetrying to panic (via a wrapper)
	// We can't override methods on struct, so we'll use a dedicated panicking handler
	panicingHandler := &panicOnRetryHandler{
		mockRetryAwareHandler: *newMockRetryAwareHandler(),
	}
	// Reset handlers with panicking handler first
	mi.withRegistrationHandlers = registeredForTest(panicingHandler, normalHandler)

	// 1st error → OnError
	mi.handleError(fmt.Errorf("error 1"))

	// 2nd error → broadcastRetrying → panicingHandler panics, normalHandler still gets call
	mi.handleError(fmt.Errorf("error 2"))

	if normalHandler.getRetryingCount() != 1 {
		t.Fatalf("Expected normalHandler to get OnRetrying despite panic in other handler, got %d",
			normalHandler.getRetryingCount())
	}
}

// panicOnRetryHandler panics in OnRetrying for testing panic recovery
type panicOnRetryHandler struct {
	mockRetryAwareHandler
}

func (h *panicOnRetryHandler) OnRetrying(_ error) {
	panic("test panic in OnRetrying")
}

func TestWatchGeneration_ConcurrentAccess(t *testing.T) {
	// Stress test: concurrent Add/Load calls should not trigger race detector.
	mi := newTestManagedInformer(t)

	var wg sync.WaitGroup
	const goroutines = 100

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			if id%2 == 0 {
				mi.watchGeneration.Add(1)
			} else {
				mi.watchGeneration.Load()
			}
		}(i)
	}

	wg.Wait()
	// No assertion needed — test passes if no race detected by -race flag
}
