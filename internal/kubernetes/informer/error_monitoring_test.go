// Package informer - tests for error monitoring functionality
package informer

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// MOCK WATCH.INTERFACE
// ============================================================================

// mockWatch implements watch.Interface for tests.
type mockWatch struct {
	resultCh chan watch.Event
	stopCh   chan struct{}
	mu       sync.Mutex
	stopped  bool
}

func newMockWatch() *mockWatch {
	return &mockWatch{
		resultCh: make(chan watch.Event, 10),
		stopCh:   make(chan struct{}),
	}
}

func (m *mockWatch) ResultChan() <-chan watch.Event {
	return m.resultCh
}

func (m *mockWatch) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.stopped {
		m.stopped = true
		close(m.stopCh)
		close(m.resultCh)
	}
}

// sendEvent is a helper that sends events into the mock watch.
func (m *mockWatch) sendEvent(event watch.Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.stopped {
		m.resultCh <- event
	}
}

// ============================================================================
// MOCK HANDLERS
// ============================================================================

// mockRegularHandler implements ONLY EventHandler (no error awareness).
type mockRegularHandler struct {
	mu            sync.Mutex
	addedEvents   []interface{}
	updatedEvents []interface{}
	deletedEvents []interface{}
}

func newMockRegularHandler() *mockRegularHandler {
	return &mockRegularHandler{
		addedEvents:   make([]interface{}, 0),
		updatedEvents: make([]interface{}, 0),
		deletedEvents: make([]interface{}, 0),
	}
}

func (m *mockRegularHandler) OnAdd(obj interface{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.addedEvents = append(m.addedEvents, obj)
}

func (m *mockRegularHandler) OnUpdate(oldObj, newObj interface{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.updatedEvents = append(m.updatedEvents, newObj)
}

func (m *mockRegularHandler) OnDelete(obj interface{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deletedEvents = append(m.deletedEvents, obj)
}

// getAddCount returns the number of OnAdd callbacks observed.
func (m *mockRegularHandler) getAddCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.addedEvents)
}

// mockErrorAwareHandler implements ErrorAwareEventHandler for tests.
type mockErrorAwareHandler struct {
	mu                sync.Mutex
	addedEvents       []interface{}
	updatedEvents     []interface{}
	deletedEvents     []interface{}
	errors            []error
	recoveries        int
	errorCallbackFunc func(err error) // for custom logic in tests
}

func newMockErrorAwareHandler() *mockErrorAwareHandler {
	return &mockErrorAwareHandler{
		addedEvents:   make([]interface{}, 0),
		updatedEvents: make([]interface{}, 0),
		deletedEvents: make([]interface{}, 0),
		errors:        make([]error, 0),
	}
}

func (m *mockErrorAwareHandler) OnAdd(obj interface{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.addedEvents = append(m.addedEvents, obj)
}

func (m *mockErrorAwareHandler) OnUpdate(oldObj, newObj interface{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.updatedEvents = append(m.updatedEvents, newObj)
}

func (m *mockErrorAwareHandler) OnDelete(obj interface{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deletedEvents = append(m.deletedEvents, obj)
}

func (m *mockErrorAwareHandler) OnError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.errors = append(m.errors, err)
	if m.errorCallbackFunc != nil {
		m.errorCallbackFunc(err)
	}
}

func (m *mockErrorAwareHandler) OnRecovery() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recoveries++
}

func (m *mockErrorAwareHandler) getErrorCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.errors)
}

func (m *mockErrorAwareHandler) getRecoveryCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.recoveries
}

// ============================================================================
// TESTS: errorMonitoringWatchWrapper
// ============================================================================

func TestErrorMonitoringWatchWrapper_ForwardingNormalEvents(t *testing.T) {
	// Setup
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	mockWatchIface := newMockWatch()

	managedInformer := &ManagedInformer{
		logger:     logger,
		errorState: &errorState{},
	}

	wrapper := newErrorMonitoringWatchWrapper(mockWatchIface, managedInformer)
	defer wrapper.Stop()

	// Test data
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "default",
		},
	}

	// Send events through the mock watch
	mockWatchIface.sendEvent(watch.Event{Type: watch.Added, Object: pod})
	mockWatchIface.sendEvent(watch.Event{Type: watch.Modified, Object: pod})
	mockWatchIface.sendEvent(watch.Event{Type: watch.Deleted, Object: pod})

	// Verify forwarding
	events := make([]watch.Event, 0)
	timeout := time.After(1 * time.Second)

	for i := 0; i < 3; i++ {
		select {
		case event := <-wrapper.ResultChan():
			events = append(events, event)
		case <-timeout:
			t.Fatalf("Timeout waiting for events, got %d/3", len(events))
		}
	}

	// Assertions
	if len(events) != 3 {
		t.Fatalf("Expected 3 events, got %d", len(events))
	}
	if events[0].Type != watch.Added {
		t.Errorf("Expected Added event, got %v", events[0].Type)
	}
	if events[1].Type != watch.Modified {
		t.Errorf("Expected Modified event, got %v", events[1].Type)
	}
	if events[2].Type != watch.Deleted {
		t.Errorf("Expected Deleted event, got %v", events[2].Type)
	}
}

func TestErrorMonitoringWatchWrapper_DetectErrorEvent(t *testing.T) {
	// Setup
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	mockWatchIface := newMockWatch()

	managedInformer := &ManagedInformer{
		logger:     logger,
		errorState: &errorState{},
	}

	wrapper := newErrorMonitoringWatchWrapper(mockWatchIface, managedInformer)
	defer wrapper.Stop()

	// Send ERROR event
	errorStatus := &metav1.Status{
		Status:  "Failure",
		Message: "connection refused",
		Reason:  "ConnectionRefused",
		Code:    500,
	}
	mockWatchIface.sendEvent(watch.Event{Type: watch.Error, Object: errorStatus})

	// Wait for error to be detected
	select {
	case err := <-wrapper.errorCh:
		if err == nil {
			t.Fatal("Expected error, got nil")
		}
		if err.Error() != "watch error: connection refused" {
			t.Errorf("Unexpected error message: %s", err.Error())
		}
		var statusErr *apierrors.StatusError
		if !errors.As(err, &statusErr) || statusErr.ErrStatus.Reason != "ConnectionRefused" || statusErr.ErrStatus.Code != 500 {
			t.Errorf("watch error lost typed Status cause: %v", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("Timeout waiting for error")
	}
}

// UPDATED CASE — TestErrorMonitoringWatchWrapper_DetectChannelClosed.
// The bare close no longer surfaces immediately via errorCh; it arms a grace timer
// that promotes errWatchClosed to a client ERROR if no re-watch lands. Observe the
// promotion via a tiny injected grace + an error-aware handler.
func TestErrorMonitoringWatchWrapper_DetectChannelClosed(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{Level: "DEBUG", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	handler := newMockErrorAwareHandler()
	mi := &ManagedInformer{
		logger:                   logger,
		errorState:               &errorState{},
		withRegistrationHandlers: registeredForTest(handler),
		watchCloseGrace:          20 * time.Millisecond, // tiny grace, no re-watch → hung promotion
	}

	mockWatchIface := newMockWatch()
	wrapper := newErrorMonitoringWatchWrapper(mockWatchIface, mi)
	defer wrapper.Stop()

	mockWatchIface.Stop() // bare close → arms grace; no re-watch (watchGeneration stays 0)

	// Wait past grace for the hung promotion.
	time.Sleep(60 * time.Millisecond)

	mi.errorStateMu.RLock()
	last := mi.errorState.lastError
	mi.errorStateMu.RUnlock()
	if last == nil {
		t.Fatal("Expected hung promotion to surface an error, got nil")
	}
	if !errors.Is(last, errWatchClosed) {
		t.Errorf("Expected errors.Is(err, errWatchClosed), got: %v", last)
	}
	if handler.getErrorCount() != 1 {
		t.Errorf("Expected 1 client ERROR via broadcastError, got %d", handler.getErrorCount())
	}
}

// NEW — Branch 1: benign bare close + re-watch within grace → SILENT.
func TestArmWatchCloseGrace_BenignReWatchWithinGrace_Silent(t *testing.T) {
	logger, _ := logpkg.New(&logpkg.Config{Level: "DEBUG", Format: "text", Output: "stdout"})
	handler := newMockErrorAwareHandler()
	mi := &ManagedInformer{
		logger:                   logger,
		errorState:               &errorState{},
		withRegistrationHandlers: registeredForTest(handler),
		watchCloseGrace:          50 * time.Millisecond,
	}
	gen := mi.watchGeneration.Load()
	mi.armWatchCloseGrace(gen)
	// Simulate a successful re-watch BEFORE grace elapses (WatchFunc would Add(1)).
	mi.watchGeneration.Add(1)
	time.Sleep(80 * time.Millisecond)

	if handler.getErrorCount() != 0 {
		t.Errorf("Expected 0 client ERROR (benign, re-watched), got %d", handler.getErrorCount())
	}
	if mi.watchTerminated.Load() {
		t.Error("Expected watchTerminated NOT set on a benign re-watched close")
	}
}

// NEW — Branch 3: hung past grace, no re-watch → surfaces errWatchClosed.
func TestArmWatchCloseGrace_HungPastGrace_SurfacesErrWatchClosed(t *testing.T) {
	logger, _ := logpkg.New(&logpkg.Config{Level: "DEBUG", Format: "text", Output: "stdout"})
	handler := newMockErrorAwareHandler()
	mi := &ManagedInformer{
		logger:                   logger,
		errorState:               &errorState{},
		withRegistrationHandlers: registeredForTest(handler),
		watchCloseGrace:          20 * time.Millisecond,
	}
	gen := mi.watchGeneration.Load()
	mi.armWatchCloseGrace(gen) // no Add(1) → generation unchanged → hung
	time.Sleep(60 * time.Millisecond)

	if handler.getErrorCount() != 1 {
		t.Errorf("Expected 1 client ERROR on hung promotion, got %d", handler.getErrorCount())
	}
	mi.errorStateMu.RLock()
	last := mi.errorState.lastError
	mi.errorStateMu.RUnlock()
	if !errors.Is(last, errWatchClosed) {
		t.Errorf("Expected errors.Is(err, errWatchClosed), got %v", last)
	}
}

// NEW — Branch 2: WatchFunc-create failure surfaces immediately, independent of grace.
//
//	handleError(realErr) fires immediately via the pool_informer.go path — assert it
//	does NOT depend on the grace timer (no sleep-past-grace needed).
func TestHandleError_WatchCreateFailure_ImmediateNotDebounced(t *testing.T) {
	logger, _ := logpkg.New(&logpkg.Config{Level: "DEBUG", Format: "text", Output: "stdout"})
	handler := newMockErrorAwareHandler()
	mi := &ManagedInformer{
		logger:                   logger,
		errorState:               &errorState{},
		withRegistrationHandlers: registeredForTest(handler),
	}
	createErr := fmt.Errorf("watch create failed: connection refused")
	mi.handleError(createErr) // the WatchFunc-create path calls handleError directly
	time.Sleep(20 * time.Millisecond)

	if handler.getErrorCount() != 1 {
		t.Errorf("Expected immediate ERROR on watch-create failure, got %d", handler.getErrorCount())
	}
}

// NEW — guard: watch.Error Status event still surfaces immediately.
func TestMonitor_WatchErrorStatus_ImmediateNotDebounced(t *testing.T) {
	logger, _ := logpkg.New(&logpkg.Config{Level: "DEBUG", Format: "text", Output: "stdout"})
	mi := &ManagedInformer{logger: logger, errorState: &errorState{}}
	mockWatchIface := newMockWatch()
	wrapper := newErrorMonitoringWatchWrapper(mockWatchIface, mi)
	defer wrapper.Stop()

	// A non-410 Status error event must set watchTerminated immediately (NOT via grace).
	mockWatchIface.sendEvent(watch.Event{
		Type:   watch.Error,
		Object: &metav1.Status{Code: 500, Reason: "InternalError", Message: "boom"},
	})
	select {
	case err := <-wrapper.errorCh:
		if err == nil {
			t.Fatal("Expected immediate Status error, got nil")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Status error was debounced")
	}
	if !mi.watchTerminated.Load() {
		t.Error("Expected watchTerminated set immediately for a Status error")
	}
}

// NEW — mandatory: an object created/deleted during the suppressed gap
//
//	is still DELIVERED, not silently dropped. Asserted at the wrapper's resultCh:
//	events that arrive across a benign flap (before the close, and after the re-watch)
//	are all forwarded to the store via resultCh.
//
// NOTE: this unit test asserts the wrapper does not DROP events around a flap
// (resultCh forwarding intact). The full "object mutated during a real gap is
// delivered after relist" guarantee (contiguous re-watch from last RV, or
// 410→relist, with the 10-min periodic resync backstop) is a flow-level /
// integration assertion.
func TestMonitor_MidGapMutation_StillDelivered(t *testing.T) {
	logger, _ := logpkg.New(&logpkg.Config{Level: "DEBUG", Format: "text", Output: "stdout"})
	mi := &ManagedInformer{logger: logger, errorState: &errorState{}, watchCloseGrace: 50 * time.Millisecond}
	mockWatchIface := newMockWatch()
	wrapper := newErrorMonitoringWatchWrapper(mockWatchIface, mi)
	defer wrapper.Stop()

	// Deliver an ADD that represents the mutation occurring around the flap.
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "mid-gap-pod"}}
	mockWatchIface.sendEvent(watch.Event{Type: watch.Added, Object: pod})

	// The wrapper must forward it to resultCh (the store-bound channel) — not drop it.
	select {
	case ev := <-wrapper.ResultChan():
		if ev.Type != watch.Added {
			t.Errorf("Expected forwarded Added event, got %v", ev.Type)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Mid-gap mutation was dropped")
	}
}

// NEW — mandatory: suspend/stop during grace → no stale ERROR, no goroutine leak.
func TestArmWatchCloseGrace_StopDuringGrace_NoStaleErrorNoLeak(t *testing.T) {
	logger, _ := logpkg.New(&logpkg.Config{Level: "DEBUG", Format: "text", Output: "stdout"})
	handler := newMockErrorAwareHandler()
	mi := &ManagedInformer{
		logger:                   logger,
		errorState:               &errorState{},
		withRegistrationHandlers: registeredForTest(handler),
		watchCloseGrace:          40 * time.Millisecond,
	}
	before := runtime.NumGoroutine()
	gen := mi.watchGeneration.Load()
	mi.armWatchCloseGrace(gen)
	// Simulate suspend→revive of a DIFFERENT generation before grace elapses:
	// the generation moves on, so the late fire finds watchGeneration != gen → silent.
	mi.watchGeneration.Add(1)
	time.Sleep(80 * time.Millisecond)

	if handler.getErrorCount() != 0 {
		t.Errorf("Expected NO stale ERROR after suspend-during-grace, got %d", handler.getErrorCount())
	}
	// AfterFunc goroutine has fired and returned; goroutine count must not grow.
	if after := runtime.NumGoroutine(); after > before+1 {
		t.Errorf("Goroutine leak suspected: before=%d after=%d", before, after)
	}
}

// AUGMENTED — armWatchCloseGrace defensive fallback: a hand-built ManagedInformer
// that omits watchCloseGrace (==0) must NOT fire instantly (which would surface a
// spurious ERROR on every benign flap). The grace<=0 branch substitutes the 5s
// default, so within a short window no promotion happens. Covers the defensive
// branch (error_monitoring.go:328-333) that production never hits.
func TestArmWatchCloseGrace_ZeroGraceFallsBackToDefault_NoInstantFire(t *testing.T) {
	logger, _ := logpkg.New(&logpkg.Config{Level: "DEBUG", Format: "text", Output: "stdout"})
	handler := newMockErrorAwareHandler()
	mi := &ManagedInformer{
		logger:                   logger,
		errorState:               &errorState{},
		withRegistrationHandlers: registeredForTest(handler),
		// watchCloseGrace deliberately left zero → must fall back to the 5s default.
	}
	gen := mi.watchGeneration.Load()
	mi.armWatchCloseGrace(gen)
	// With the 5s fallback the timer cannot have promoted within this window.
	time.Sleep(50 * time.Millisecond)

	if handler.getErrorCount() != 0 {
		t.Errorf("Expected NO promotion within 50ms (5s fallback grace), got %d errors — "+
			"grace<=0 fallback branch not taken", handler.getErrorCount())
	}
	if mi.watchTerminated.Load() {
		t.Error("Expected watchTerminated NOT set — zero-grace must fall back to 5s, not fire instantly")
	}
	// Move the generation on so the pending 5s fallback timer finds gen mismatch and
	// stays silent (no late promotion leaking past test end).
	mi.watchGeneration.Add(1)
}

func TestErrorMonitoringWatchWrapper_Stop(t *testing.T) {
	// Setup
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	mockWatchIface := newMockWatch()

	managedInformer := &ManagedInformer{
		logger:     logger,
		errorState: &errorState{},
	}

	wrapper := newErrorMonitoringWatchWrapper(mockWatchIface, managedInformer)

	// Stop wrapper
	wrapper.Stop()

	// Wait for monitor goroutine to finish
	time.Sleep(100 * time.Millisecond)

	// Verify channels are closed
	select {
	case _, ok := <-wrapper.ResultChan():
		if ok {
			t.Error("Expected ResultChan to be closed")
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("ResultChan not closed after Stop()")
	}

	select {
	case _, ok := <-wrapper.errorCh:
		if ok {
			t.Error("Expected errorCh to be closed")
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("errorCh not closed after Stop()")
	}
}

// ============================================================================
// TESTS: ManagedInformer error handling (broadcast)
// ============================================================================

func TestManagedInformer_HandleError_Broadcast(t *testing.T) {
	// Setup
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	managedInformer := &ManagedInformer{
		logger:     logger,
		errorState: &errorState{},
	}

	// Add multiple handlers (mix of regular and error-aware)
	regularHandler := newMockRegularHandler() // Regular handler without OnError/OnRecovery
	errorAwareHandler1 := newMockErrorAwareHandler()
	errorAwareHandler2 := newMockErrorAwareHandler()

	managedInformer.withRegistrationHandlers = registeredForTest(
		regularHandler, // Does not implement ErrorAwareEventHandler
		errorAwareHandler1,
		errorAwareHandler2,
	)

	// Simulate error
	testError := fmt.Errorf("test connection error")
	managedInformer.handleError(testError)

	// Wait for broadcast
	time.Sleep(100 * time.Millisecond)

	// Verify error state
	managedInformer.errorStateMu.RLock()
	if !managedInformer.errorState.isInError {
		t.Error("Expected isInError=true")
	}
	if managedInformer.errorState.errorCount != 1 {
		t.Errorf("Expected errorCount=1, got %d", managedInformer.errorState.errorCount)
	}
	if managedInformer.errorState.lastError.Error() != testError.Error() {
		t.Errorf("Expected lastError=%s, got %s", testError, managedInformer.errorState.lastError)
	}
	managedInformer.errorStateMu.RUnlock()

	// Verify broadcast to error-aware handlers
	if errorAwareHandler1.getErrorCount() != 1 {
		t.Errorf("Handler1 expected 1 error, got %d", errorAwareHandler1.getErrorCount())
	}
	if errorAwareHandler2.getErrorCount() != 1 {
		t.Errorf("Handler2 expected 1 error, got %d", errorAwareHandler2.getErrorCount())
	}

	// Regular handler should NOT receive OnError (it does not implement ErrorAwareEventHandler).
	// regularHandler has no OnError method, so the type assertion must fail.
}

func TestManagedInformer_HandleError_ConsecutiveErrors(t *testing.T) {
	// Setup
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	managedInformer := &ManagedInformer{
		logger:     logger,
		errorState: &errorState{},
	}

	errorAwareHandler := newMockErrorAwareHandler()
	managedInformer.withRegistrationHandlers = registeredForTest(errorAwareHandler)

	// First error
	managedInformer.handleError(fmt.Errorf("error 1"))
	time.Sleep(50 * time.Millisecond)

	// Verify first error broadcast
	if errorAwareHandler.getErrorCount() != 1 {
		t.Fatalf("Expected 1 error after first handleError, got %d", errorAwareHandler.getErrorCount())
	}

	// Second error (consecutive, NO broadcast expected)
	managedInformer.handleError(fmt.Errorf("error 2"))
	time.Sleep(50 * time.Millisecond)

	// Still only 1 broadcast (first error only)
	if errorAwareHandler.getErrorCount() != 1 {
		t.Errorf("Expected still 1 error after consecutive error, got %d", errorAwareHandler.getErrorCount())
	}

	// But error count should be incremented
	managedInformer.errorStateMu.RLock()
	if managedInformer.errorState.errorCount != 2 {
		t.Errorf("Expected errorCount=2, got %d", managedInformer.errorState.errorCount)
	}
	managedInformer.errorStateMu.RUnlock()
}

func TestManagedInformer_HandleRecovery_Broadcast(t *testing.T) {
	// Setup
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	managedInformer := &ManagedInformer{
		logger:     logger,
		errorState: &errorState{isInError: true, errorCount: 5}, // Simulate error state
	}

	errorAwareHandler := newMockErrorAwareHandler()
	managedInformer.withRegistrationHandlers = registeredForTest(errorAwareHandler)

	// Simulate recovery
	managedInformer.handleRecovery()
	time.Sleep(100 * time.Millisecond)

	// Verify recovery broadcast
	if errorAwareHandler.getRecoveryCount() != 1 {
		t.Errorf("Expected 1 recovery, got %d", errorAwareHandler.getRecoveryCount())
	}

	// Verify error state reset
	managedInformer.errorStateMu.RLock()
	if managedInformer.errorState.isInError {
		t.Error("Expected isInError=false after recovery")
	}
	if managedInformer.errorState.errorCount != 0 {
		t.Errorf("Expected errorCount=0 after recovery, got %d", managedInformer.errorState.errorCount)
	}
	managedInformer.errorStateMu.RUnlock()
}

func TestManagedInformer_HandleRecovery_NoErrorState(t *testing.T) {
	// Setup
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	managedInformer := &ManagedInformer{
		logger:     logger,
		errorState: &errorState{isInError: false}, // NO error state
	}

	errorAwareHandler := newMockErrorAwareHandler()
	managedInformer.withRegistrationHandlers = registeredForTest(errorAwareHandler)

	// Call recovery when NOT in error state
	managedInformer.handleRecovery()
	time.Sleep(100 * time.Millisecond)

	// No recovery broadcast expected (not in error state)
	if errorAwareHandler.getRecoveryCount() != 0 {
		t.Errorf("Expected 0 recovery when not in error state, got %d", errorAwareHandler.getRecoveryCount())
	}
}

// ============================================================================
// TESTS: ManagedInformer error monitoring integration
// ============================================================================

func TestManagedInformer_StartErrorMonitoring(t *testing.T) {
	// Setup
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	mockWatchIface := newMockWatch()

	managedInformer := &ManagedInformer{
		logger:     logger,
		errorState: &errorState{},
	}

	errorAwareHandler := newMockErrorAwareHandler()

	// Create wrapper and start monitoring
	wrapper := newErrorMonitoringWatchWrapper(mockWatchIface, managedInformer)
	defer wrapper.Stop()

	managedInformer.withRegistrationHandlers = registeredForTest(errorAwareHandler)
	managedInformer.startErrorMonitoring(wrapper, 0)

	// Send error event
	errorStatus := &metav1.Status{
		Status:  "Failure",
		Message: "API server unreachable",
		Reason:  "ServerTimeout",
		Code:    504,
	}
	mockWatchIface.sendEvent(watch.Event{Type: watch.Error, Object: errorStatus})

	// Wait for error to propagate
	time.Sleep(200 * time.Millisecond)

	// Verify error was broadcast to handler
	if errorAwareHandler.getErrorCount() == 0 {
		t.Error("Expected error to be broadcast to handler")
	}

	// Verify error state
	managedInformer.errorStateMu.RLock()
	if !managedInformer.errorState.isInError {
		t.Error("Expected isInError=true")
	}
	managedInformer.errorStateMu.RUnlock()
}

func TestManagedInformer_BroadcastError_PanicRecovery(t *testing.T) {
	// Setup
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	managedInformer := &ManagedInformer{
		logger:     logger,
		errorState: &errorState{},
	}

	// Handler that panics on OnError
	panicHandler := newMockErrorAwareHandler()
	panicHandler.errorCallbackFunc = func(err error) {
		panic("test panic in OnError")
	}

	// Normal handler
	normalHandler := newMockErrorAwareHandler()

	managedInformer.withRegistrationHandlers = registeredForTest(panicHandler, normalHandler)

	// Trigger error (should NOT crash despite panic)
	testError := fmt.Errorf("test error")
	managedInformer.handleError(testError)

	time.Sleep(100 * time.Millisecond)

	// Verify panic was recovered and normal handler still received error
	if normalHandler.getErrorCount() == 0 {
		t.Error("Normal handler should receive error even if other handler panics")
	}
}

// ============================================================================
// TESTS: IsInError / WaitForRecovery
// ============================================================================

func TestManagedInformer_IsInError(t *testing.T) {
	// Test IsInError method
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	t.Run("NotInError", func(t *testing.T) {
		mi := &ManagedInformer{
			logger:     logger,
			errorState: &errorState{isInError: false},
		}

		if mi.IsInError() {
			t.Error("Expected IsInError=false for clean informer")
		}
	})

	t.Run("InError", func(t *testing.T) {
		mi := &ManagedInformer{
			logger:     logger,
			errorState: &errorState{isInError: true},
		}

		if !mi.IsInError() {
			t.Error("Expected IsInError=true for errored informer")
		}
	})

	t.Run("NilErrorState", func(t *testing.T) {
		mi := &ManagedInformer{
			logger:     logger,
			errorState: nil, // nil error state
		}

		if mi.IsInError() {
			t.Error("Expected IsInError=false for nil errorState")
		}
	})
}

// NOTE: the WaitForRecovery lifecycle tests moved to the sibling
// error_monitoring_broadcast_test.go alongside the catch-up/recovery tests
// (file-size split).

// NOTE: the AddEventHandlerWithRegistration catch-up and recovery tests live in
// the sibling error_monitoring_broadcast_test.go (file-size split).
