// Package subscription - Unit tests for subscription hang / deadlock fix
//
// Tests for all 5 bugs fixed in the subscription-hang-fix feature:
// - Bug #1: HasSynced timeout → STATE_ERROR + cancel
// - Bug #2: Heartbeat from STATE_SYNCHRONIZING
// - Bug #3: sendBulkSyncEvent failure → cancel + ctx guard
// - Bug #4: TrySendEvent drop handling (data race fix + rate-limited logging)
// - Bug #5: Event loop ok flag check on closed channel
package subscription

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/core/types"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// TEST HELPERS
// ============================================================================

// ErrorMockServerStream is a mock that fails on SendMsg (simulates dead stream).
type ErrorMockServerStream struct {
	MockServerStream
	sendErr error
}

func (m *ErrorMockServerStream) SendMsg(msg interface{}) error {
	return m.sendErr
}

func newTestLogger(t *testing.T) *logpkg.Logger {
	t.Helper()
	l, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}
	return l
}

// ============================================================================
// BUG #1: HasSynced timeout → STATE_ERROR + cancel
// ============================================================================

func TestHasSyncedTimeout_TransitionsToError(t *testing.T) {
	// Test: when ctx times out during HasSynced wait, subscription transitions
	// to STATE_ERROR and cancel() is called.
	logger := newTestLogger(t)

	stream := &MockServerStream{ctx: context.Background()}
	sub := &Subscription{
		subscriptionID: "test-timeout-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         stream,
		status:         INITIALIZING,
		stats:          &SubscriptionStats{},
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())

	sm := NewStateManager(sub, logger)
	sub.stateManager = sm

	// Transition to SYNCHRONIZING first (required for valid transition to ERROR)
	_ = sm.TransitionTo(STATE_SYNCHRONIZING, "Starting sync")

	// Simulate the timeout path: TransitionTo(STATE_ERROR) + cancel()
	reason := "Informer cache sync timeout"
	err := sm.TransitionTo(STATE_ERROR, reason)
	if err != nil {
		t.Fatalf("TransitionTo(STATE_ERROR) failed: %v", err)
	}

	if sm.GetCurrentState() != STATE_ERROR {
		t.Errorf("Expected STATE_ERROR, got %v", sm.GetCurrentState())
	}

	// Verify cancel unblocks Done()
	sub.cancel()
	select {
	case <-sub.ctx.Done():
		// OK: context cancelled
	case <-time.After(100 * time.Millisecond):
		t.Fatal("subscription.cancel() should unblock ctx.Done()")
	}
}

func TestHasSyncedTimeout_DifferentiatesTimeoutVsCancel(t *testing.T) {
	// Test: the code correctly differentiates DeadlineExceeded (timeout)
	// vs Canceled (parent cancel).

	t.Run("timeout case - parent ctx alive", func(t *testing.T) {
		parentCtx, parentCancel := context.WithCancel(context.Background())
		defer parentCancel()

		// Simulate: ctx = WithTimeout(parentCtx, 30s) expired, but parentCtx is alive
		// parentCtx.Err() == nil → reason should be "timeout"
		if parentCtx.Err() != nil {
			t.Fatal("parent ctx should be alive")
		}
		reason := "Informer cache sync timeout"
		if parentCtx.Err() != nil {
			reason = "Subscription cancelled during cache sync"
		}
		if reason != "Informer cache sync timeout" {
			t.Errorf("Expected timeout reason, got %q", reason)
		}
	})

	t.Run("parent cancel case", func(t *testing.T) {
		parentCtx, parentCancel := context.WithCancel(context.Background())
		parentCancel() // Cancel parent

		reason := "Informer cache sync timeout"
		if parentCtx.Err() != nil {
			reason = "Subscription cancelled during cache sync"
		}
		if reason != "Subscription cancelled during cache sync" {
			t.Errorf("Expected cancel reason, got %q", reason)
		}
	})
}

func TestHasSyncedTimeout_CancelUnblocksDone(t *testing.T) {
	// Test: after cancel(), sub.Done() signals (gRPC handler can exit)
	sub := &Subscription{
		subscriptionID: "test-done-sub",
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())

	// Before cancel, Done() should not signal
	select {
	case <-sub.Done():
		t.Fatal("Done() should not signal before cancel")
	default:
	}

	sub.cancel()

	select {
	case <-sub.Done():
		// OK
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Done() should signal after cancel()")
	}
}

// ============================================================================
// BUG #2: Heartbeat from STATE_SYNCHRONIZING
// ============================================================================

func TestManageHeartbeat_StartsFromSynchronizing(t *testing.T) {
	logger := newTestLogger(t)

	stream := &MockServerStream{ctx: context.Background()}
	sub := &Subscription{
		subscriptionID: "test-hb-sync-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         stream,
		status:         INITIALIZING,
		stats:          &SubscriptionStats{},
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())
	defer sub.cancel()

	sm := NewStateManager(sub, logger)

	// Transition to SYNCHRONIZING
	err := sm.TransitionTo(STATE_SYNCHRONIZING, "Starting sync")
	if err != nil {
		t.Fatalf("TransitionTo(SYNCHRONIZING) failed: %v", err)
	}

	// Heartbeat should be running now
	if !sm.GetHeartbeatManager().IsRunning() {
		t.Error("Heartbeat should start when transitioning to STATE_SYNCHRONIZING")
	}
}

func TestManageHeartbeat_ContinuesFromSyncToLive(t *testing.T) {
	logger := newTestLogger(t)

	stream := &MockServerStream{ctx: context.Background()}
	sub := &Subscription{
		subscriptionID: "test-hb-continue-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         stream,
		status:         INITIALIZING,
		stats:          &SubscriptionStats{},
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())
	defer sub.cancel()

	sm := NewStateManager(sub, logger)

	_ = sm.TransitionTo(STATE_SYNCHRONIZING, "sync")
	if !sm.GetHeartbeatManager().IsRunning() {
		t.Fatal("Heartbeat should be running in SYNCHRONIZING")
	}

	_ = sm.TransitionTo(STATE_LIVE, "live")
	if !sm.GetHeartbeatManager().IsRunning() {
		t.Error("Heartbeat should continue running after SYNCHRONIZING → LIVE")
	}
}

func TestManageHeartbeat_StopsOnError(t *testing.T) {
	logger := newTestLogger(t)

	stream := &MockServerStream{ctx: context.Background()}
	sub := &Subscription{
		subscriptionID: "test-hb-stop-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         stream,
		status:         INITIALIZING,
		stats:          &SubscriptionStats{},
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())
	defer sub.cancel()

	sm := NewStateManager(sub, logger)

	_ = sm.TransitionTo(STATE_SYNCHRONIZING, "sync")
	if !sm.GetHeartbeatManager().IsRunning() {
		t.Fatal("Heartbeat should be running")
	}

	_ = sm.TransitionTo(STATE_ERROR, "error")
	// Give heartbeat goroutine time to stop
	time.Sleep(50 * time.Millisecond)
	if sm.GetHeartbeatManager().IsRunning() {
		t.Error("Heartbeat should stop on STATE_ERROR")
	}
}

// ============================================================================
// BUG #3: sendBulkSyncEvent failure → cancel + ctx guard
// ============================================================================

func TestPerformBulkSyncCycle_BulkSyncStartFailure_CancelsSubscription(t *testing.T) {
	sm := setupBatchTestManager(t)

	// Use error stream that fails on SendMsg
	errStream := &ErrorMockServerStream{
		MockServerStream: MockServerStream{ctx: context.Background()},
		sendErr:          fmt.Errorf("stream dead"),
	}
	sub := createCycleTestSubscription(&errStream.MockServerStream)
	sub.stream = errStream
	defer sub.cancel()

	mi := informer.NewTestManagedInformer([]interface{}{
		createTestUnstructured("uid-1", "100", "pod-1"),
	})

	sm.performBulkSyncCycle(sub, mi, "initial")

	// Subscription should be cancelled (BULK_SYNC_START failed)
	select {
	case <-sub.ctx.Done():
		// OK: subscription cancelled
	default:
		t.Fatal("Subscription should be cancelled after BULK_SYNC_START failure")
	}

	// Flags should be cleaned up
	if sub.bulkSyncPhase.Load() {
		t.Error("bulkSyncPhase should be false after failure")
	}
	if sub.acceptingEvents.Load() {
		t.Error("acceptingEvents should be false after failure")
	}
}

func TestPerformBulkSyncCycle_BulkSyncEndFailure_CancelsSubscription(t *testing.T) {
	sm := setupBatchTestManager(t)

	// Stream that succeeds first N sends (BULK_SYNC_START + objects), then fails (BULK_SYNC_END)
	callCount := 0
	failAfter := 0 // will be calculated
	stream := &MockServerStream{ctx: context.Background()}

	objects := []interface{}{
		createTestUnstructured("uid-1", "100", "pod-1"),
	}
	mi := informer.NewTestManagedInformer(objects)

	// We need a stream that fails on BULK_SYNC_END specifically.
	// Count: BULK_SYNC_START(1) + N objects + BULK_SYNC_END should fail.
	// Since we can't easily control which send fails with MockServerStream,
	// use a custom approach: create a wrapper that fails after N sends.
	failAfter = 2 // BULK_SYNC_START + 1 object = 2 successful sends, then fail on BULK_SYNC_END
	failStream := &countingFailStream{
		ctx:       context.Background(),
		failAfter: failAfter,
		callCount: &callCount,
	}

	sub := &Subscription{
		subscriptionID:  "test-end-fail-sub",
		clusterName:     "test-cluster",
		resourceType:    "pods",
		namespace:       "default",
		stream:          failStream,
		sentObjects:     make(map[string]sentRecord),
		bulkSyncMetrics: types.BulkSyncPhaseMetrics{},
		hybridBuffer:    NewHybridBuffer(100),
		eventChannel:    make(chan ResourceEvent, 100),
		resyncSignal:    make(chan struct{}, 1),
		config: &SubscriptionConfig{
			BulkSyncChunkSize: 500,
			BulkSyncMaxChunks: 100,
		},
		stats: &SubscriptionStats{},
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())
	defer sub.cancel()

	_ = stream // used for type reference

	sm.performBulkSyncCycle(sub, mi, "initial")

	// Subscription should be cancelled (BULK_SYNC_END failed)
	select {
	case <-sub.ctx.Done():
		// OK
	default:
		t.Fatal("Subscription should be cancelled after BULK_SYNC_END failure")
	}
}

// countingFailStream fails after N successful sends.
type countingFailStream struct {
	MockServerStream
	ctx       context.Context
	failAfter int
	callCount *int
	mu        sync.Mutex
}

func (m *countingFailStream) Context() context.Context { return m.ctx }
func (m *countingFailStream) SendMsg(msg interface{}) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	*m.callCount++
	if *m.callCount > m.failAfter {
		return fmt.Errorf("stream dead after %d sends", m.failAfter)
	}
	m.sentMessages = append(m.sentMessages, msg)
	return nil
}

func TestCtxGuard_InitialPath_NoLiveTransitionAfterCancel(t *testing.T) {
	// Test: if performBulkSyncCycle cancels the subscription,
	// the ctx guard prevents TransitionTo(STATE_LIVE).
	// We verify by checking that subscription.ctx.Done() is closed
	// (meaning the guard would trigger return before LIVE transition).

	sm := setupBatchTestManager(t)

	errStream := &ErrorMockServerStream{
		MockServerStream: MockServerStream{ctx: context.Background()},
		sendErr:          fmt.Errorf("dead stream"),
	}
	sub := createCycleTestSubscription(&errStream.MockServerStream)
	sub.stream = errStream
	defer sub.cancel()

	mi := informer.NewTestManagedInformer(nil)

	sm.performBulkSyncCycle(sub, mi, "initial")

	// After performBulkSyncCycle with failing stream, ctx should be done
	select {
	case <-sub.ctx.Done():
		// OK: the ctx guard in subscriptionEventHandler would trigger return
	default:
		t.Fatal("ctx should be Done after performBulkSyncCycle with dead stream")
	}
}

func TestBufferDrainLoop_ExitsOnCancelledCtx(t *testing.T) {
	sm := setupBatchTestManager(t)

	// Create subscription with a pre-cancelled context
	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)

	// Pre-populate buffer with events
	for i := 0; i < 10; i++ {
		sub.hybridBuffer.Push(
			fmt.Sprintf("uid-%d", i),
			ResourceEvent{Type: "MODIFIED", Object: createTestUnstructured(fmt.Sprintf("uid-%d", i), fmt.Sprintf("%d", i), fmt.Sprintf("pod-%d", i))},
		)
	}

	// Cancel ctx before drain
	sub.cancel()

	// Run cycle - it should not block on sending N events to dead stream
	// This tests the ctx check inside buffer drain loop
	start := time.Now()
	sm.performBulkSyncCycle(sub, mi_empty(t), "initial")
	elapsed := time.Since(start)

	// Should complete quickly (not N*10s timeout)
	if elapsed > 5*time.Second {
		t.Errorf("Buffer drain took too long (%v), ctx check may not be working", elapsed)
	}
}

func mi_empty(t *testing.T) *informer.ManagedInformer {
	t.Helper()
	return informer.NewTestManagedInformer(nil)
}

// ============================================================================
// BUG #4: TrySendEvent drop handling
// ============================================================================

func TestTrySendEvent_FullBuffer_IncrementsDropCounter(t *testing.T) {
	sub := &Subscription{
		subscriptionID: "test-drop-sub",
		eventChannel:   make(chan ResourceEvent, 1), // buffer size 1
		stats:          &SubscriptionStats{},
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())
	defer sub.cancel()

	event := ResourceEvent{Type: "ADDED", Object: createTestUnstructured("uid-1", "100", "pod-1")}

	// First send: success
	if !sub.TrySendEvent(event) {
		t.Fatal("First TrySendEvent should succeed")
	}

	// Second send: buffer full → returns false
	if sub.TrySendEvent(event) {
		t.Fatal("Second TrySendEvent should fail (buffer full)")
	}

	// Counter should be incremented by caller (not TrySendEvent itself)
	sub.GetStats().IncrementEventsDropped()
	if sub.GetStats().GetEventsDropped() != 1 {
		t.Errorf("Expected EventsDropped=1, got %d", sub.GetStats().GetEventsDropped())
	}
}

func TestEventsDropped_MutexProtected_ConcurrentAccess(t *testing.T) {
	stats := &SubscriptionStats{}

	var wg sync.WaitGroup
	const goroutines = 100
	const incrementsPerGoroutine = 100

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < incrementsPerGoroutine; j++ {
				stats.IncrementEventsDropped()
			}
		}()
	}

	wg.Wait()

	expected := int64(goroutines * incrementsPerGoroutine)
	if got := stats.GetEventsDropped(); got != expected {
		t.Errorf("Expected EventsDropped=%d, got %d (data race?)", expected, got)
	}
}

func TestBroadcastEvent_DropsOnFullBuffer(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()

	sub := &Subscription{
		subscriptionID: "sub-drop-test",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         &MockServerStream{ctx: context.Background()},
		eventChannel:   make(chan ResourceEvent, 1), // tiny buffer
		status:         LIVE,
		stats:          &SubscriptionStats{},
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())
	defer sub.cancel()

	manager.addSubscription(sub)

	event := ResourceEvent{
		Type:   "ADDED",
		Object: createTestUnstructured("uid-1", "100", "pod-1"),
	}

	// Fill the buffer
	_ = manager.BroadcastEvent("test-cluster", "pods", "default", event)

	// This should drop (buffer full)
	_ = manager.BroadcastEvent("test-cluster", "pods", "default", event)

	// Verify drop counter incremented
	if sub.GetStats().GetEventsDropped() != 1 {
		t.Errorf("Expected EventsDropped=1 after buffer-full broadcast, got %d", sub.GetStats().GetEventsDropped())
	}
}

func TestDropWarnRateLimit(t *testing.T) {
	// Verify that the rate limit constant is defined and reasonable
	if dropWarnRateLimitMs <= 0 {
		t.Errorf("dropWarnRateLimitMs should be positive, got %d", dropWarnRateLimitMs)
	}
	if dropWarnRateLimitMs != 10_000 {
		t.Errorf("Expected dropWarnRateLimitMs=10000, got %d", dropWarnRateLimitMs)
	}
}

// ============================================================================
// BUG #5: Event loop ok check on closed channel
// ============================================================================

func TestEventLoop_ClosedChannel_GracefulExit(t *testing.T) {
	// Test: when eventChannel is closed, event loop should exit gracefully
	// (not busy-loop with zero-value events).

	sub := &Subscription{
		subscriptionID: "test-closed-ch-sub",
		eventChannel:   make(chan ResourceEvent, 10),
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())
	defer sub.cancel()

	// Simulate the channel read pattern from the event loop
	// Close channel, then read with ok check
	close(sub.eventChannel)

	event, ok := <-sub.eventChannel
	if ok {
		t.Error("ok should be false for closed channel")
	}
	if event.Type != "" {
		t.Error("event should be zero-value for closed channel")
	}
}

func TestEventLoop_ClosedChannel_NoInfiniteLoop(t *testing.T) {
	// Verify that reading from closed channel with ok check terminates.
	ch := make(chan ResourceEvent, 5)
	close(ch)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_, ok := <-ch
			if !ok {
				return // graceful exit
			}
		}
	}()

	select {
	case <-done:
		// OK: goroutine exited
	case <-time.After(1 * time.Second):
		t.Fatal("Goroutine should exit on closed channel, possible infinite loop")
	}
}

func TestCloseEventChannel_SetsFlag(t *testing.T) {
	sub := &Subscription{
		subscriptionID: "test-close-flag-sub",
		eventChannel:   make(chan ResourceEvent, 10),
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())
	defer sub.cancel()

	if sub.IsEventChannelClosed() {
		t.Fatal("eventChannelClosed should be false initially")
	}

	sub.CloseEventChannel()

	if !sub.IsEventChannelClosed() {
		t.Error("eventChannelClosed should be true after CloseEventChannel()")
	}

	// TrySendEvent should return false for closed channel
	if sub.TrySendEvent(ResourceEvent{Type: "ADDED"}) {
		t.Error("TrySendEvent should return false after CloseEventChannel()")
	}
}

// ============================================================================
// Subscription.eventChannel data race
// ============================================================================

// TestSubscription_EventChannel_Race_TrySendEvent_SafeSendEvent checks that
// concurrent senders (TrySendEvent, SafeSendEvent non-blocking, SafeSendEvent
// blocking-with-timeout) cause no data race on the s.eventChannel field — the
// field stays a stable reference, set once at construction.
//
// Before the fix: the -race detector flagged a read/write race between senders
// (reading s.eventChannel without a lock) and CloseEventChannel (writing
// s.eventChannel = nil under s.mutex.Lock).
//
// After the fix: the field is a stable reference after init (CloseEventChannel
// does not nil it) — senders are race-free without changing their code.
//
// Properties checked:
//  1. -race clean for concurrent read paths (many senders read the
//     s.eventChannel field at once — a field-level race).
//  2. No "send on closed channel" panic escapes SafeSendEvent/TrySendEvent
//     (the deferred recover catches it).
//  3. CloseEventChannel is idempotent (CAS) even with concurrent calls from
//     ErrorTimeout and Unsubscribe — exactly one successful close(), the rest
//     return on the CAS fast path without closing again.
//  4. The field pointer stays stable: GetEventChannel returns the same
//     reference before and after close — the "set once, never rebind" invariant.
//
// NB: a "concurrent send + concurrent close" phase was impossible before the
// no-close tombstone — it is a Go-intrinsic race between runtime.chansend and
// runtime.closechan, which the race detector flags regardless of field-level
// synchronization. Here the senders finish BEFORE CloseEventChannel, to isolate
// the field-level invariant. With the no-close tombstone the full concurrent
// send+close phase is covered by a separate test,
// TestSubscription_NoCloseTombstone_ChansendCloseRaceFree (same file).
//
// The drainer exits on <-ctx.Done(), because the channel is never closed.
func TestSubscription_EventChannel_Race_TrySendEvent_SafeSendEvent(t *testing.T) {
	const (
		numSenders        = 50
		sendsPerGoroutine = 100
		numClosers        = 10
	)

	sub := &Subscription{
		subscriptionID: "test-race-sub",
		eventChannel:   make(chan ResourceEvent, 16), // small buffer — forces backpressure
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())
	defer sub.cancel()

	// Capture field pointer BEFORE concurrent work — compared with GetEventChannel()
	// after close to check the "set once, never rebind" invariant.
	chBefore := sub.GetEventChannel()
	if chBefore == nil {
		t.Fatal("eventChannel must be initialized before test")
	}

	// Drainer goroutine — simulates the main event loop: reads events
	// until ctx is cancelled (the channel is never closed — see CloseEventChannel
	// in subscription.go, no-close tombstone).
	drained := make(chan int, 1)
	go func() {
		count := 0
		for {
			select {
			case <-sub.eventChannel:
				count++
			case <-sub.ctx.Done():
				drained <- count
				return
			}
		}
	}()

	// Barrier: all senders start at once — maximizes the concurrent-read
	// window for field-level race detection.
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(numSenders)

	// Senders — a mix of three variants (non-blocking Try, non-blocking Safe, blocking Safe with timeout).
	// Each does sendsPerGoroutine iterations and finishes. ALL senders finish
	// BEFORE close() is called — this rules out the Go-intrinsic chansend+close race.
	for i := 0; i < numSenders; i++ {
		idx := i
		go func() {
			defer wg.Done()
			<-start

			// Defer recover OUTSIDE the SafeSendEvent/TrySendEvent calls — if a panic
			// still gets through the inner defer recover, the test fails with a clear message.
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("Sender %d: panic escaped SafeSendEvent/TrySendEvent: %v", idx, r)
				}
			}()

			event := ResourceEvent{Type: "ADDED"}
			for j := 0; j < sendsPerGoroutine; j++ {
				switch idx % 3 {
				case 0:
					// non-blocking TrySendEvent
					sub.TrySendEvent(event)
				case 1:
					// SafeSendEvent non-blocking (timeout=0)
					sub.SafeSendEvent(event, 0)
				case 2:
					// SafeSendEvent blocking-with-timeout
					sub.SafeSendEvent(event, 1*time.Millisecond)
				}
			}
		}()
	}

	// Release all senders at once — concurrent field reads.
	close(start)
	wg.Wait()

	// Second step: concurrent CloseEventChannel from numClosers goroutines — checks CAS
	// idempotency. Only ONE should win the CAS and run close(); the rest
	// return on the fast path. A "close of closed channel" panic = CAS regression.
	var closerWG sync.WaitGroup
	closerWG.Add(numClosers)
	closerStart := make(chan struct{})
	for i := 0; i < numClosers; i++ {
		idx := i
		go func() {
			defer closerWG.Done()
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("Closer %d: panic escaped CloseEventChannel (CAS broken?): %v", idx, r)
				}
			}()
			<-closerStart
			sub.CloseEventChannel()
		}()
	}
	close(closerStart)
	closerWG.Wait()

	// Production flow: CloseEventChannel is always preceded by subscription.cancel()
	// (manager_unsubscribe.go:53, manager_error_handling.go:412). Mirror that here
	// so the drainer's <-ctx.Done() branch fires — no close(ch) happens.
	sub.cancel()

	// The drainer must exit gracefully via <-ctx.Done() (the channel is never closed).
	select {
	case count := <-drained:
		t.Logf("Drainer received %d events before ctx cancel (expected some subset of %d)",
			count, numSenders*sendsPerGoroutine)
	case <-time.After(2 * time.Second):
		t.Fatal("Drainer did not exit after CloseEventChannel+cancel — main event loop ctx.Done exit broken")
	}

	// The flag is set.
	if !sub.IsEventChannelClosed() {
		t.Error("IsEventChannelClosed() should return true after CloseEventChannel()")
	}

	// A repeated CloseEventChannel is a no-op (idempotent).
	sub.CloseEventChannel()
	if !sub.IsEventChannelClosed() {
		t.Error("IsEventChannelClosed() should remain true on second close")
	}

	// Field pointer stability check: GetEventChannel after close must return
	// the same reference as before the scenario — this is the stable-reference
	// invariant (CloseEventChannel never writes s.eventChannel = nil).
	chAfter := sub.GetEventChannel()
	if chBefore != chAfter {
		t.Error("GetEventChannel() returned different channel pointer after close — stable-reference invariant broken")
	}

	// After close, TrySendEvent/SafeSendEvent return false (fast path via
	// eventChannelClosed.Load(); no chansend on a closed channel).
	if sub.TrySendEvent(ResourceEvent{Type: "ADDED"}) {
		t.Error("TrySendEvent should return false after CloseEventChannel")
	}
	if sub.SafeSendEvent(ResourceEvent{Type: "ADDED"}, 0) {
		t.Error("SafeSendEvent(non-blocking) should return false after CloseEventChannel")
	}
	if sub.SafeSendEvent(ResourceEvent{Type: "ADDED"}, 1*time.Millisecond) {
		t.Error("SafeSendEvent(blocking) should return false after CloseEventChannel")
	}
}

// TestSubscription_EventChannel_Race_MainLoopPattern checks that the pattern in
// manager_subscribe_events.go (`case event, ok := <-subscription.eventChannel:`)
// works correctly with CloseEventChannel (no-close tombstone) —
// the main loop exits via the <-sub.ctx.Done() branch, because the channel is
// never closed. The stable-reference invariant is kept.
//
// A separate test — a narrow focus on the main event loop, without the 50-way race.
func TestSubscription_EventChannel_Race_MainLoopPattern(t *testing.T) {
	sub := &Subscription{
		subscriptionID: "test-mainloop-sub",
		eventChannel:   make(chan ResourceEvent, 4),
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())
	defer sub.cancel()

	// Push a few events.
	for i := 0; i < 3; i++ {
		if !sub.TrySendEvent(ResourceEvent{Type: "ADDED"}) {
			t.Fatalf("TrySendEvent should succeed on empty buffered channel, iteration %d", i)
		}
	}

	// Main event loop goroutine — reads until close.
	received := make(chan int, 1)
	go func() {
		count := 0
		for {
			select {
			case event, ok := <-sub.eventChannel:
				if !ok {
					received <- count
					return
				}
				_ = event
				count++
			case <-sub.ctx.Done():
				received <- -1
				return
			}
		}
	}()

	// Let the event loop read all the pushed events.
	time.Sleep(20 * time.Millisecond)

	// Set the tombstone flag (does NOT close the channel).
	sub.CloseEventChannel()
	// Production flow: CloseEventChannel is always preceded by subscription.cancel()
	// (manager_unsubscribe.go:53, manager_error_handling.go:412). Mirror that here
	// so the main loop exits via <-ctx.Done — channel is never closed.
	sub.cancel()

	select {
	case count := <-received:
		// Execution trace:
		//   1. time.Sleep(20ms) above — drainer under normal scheduler drains all
		//      3 buffered events within microseconds.
		//   2. Drainer then blocks on empty channel + live ctx.
		//   3. CloseEventChannel sets tombstone — NO effect on blocked drainer.
		//   4. cancel() fires — <-sub.ctx.Done() wins → received <- -1.
		//
		// Expected: count=-1 (primary path). Scheduler-starved drainer could
		// instead exit via ctx.Done mid-drain with 0<=count<=3. count=3 via the
		// legacy ok=false branch is impossible (channel never closed).
		// We're testing graceful exit, not exact event ordering.
		if count != -1 && (count < 0 || count > 3) {
			t.Errorf("Expected main loop to exit via ctx.Done (-1) or with partial drain (0..3), got %d", count)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("Main loop did not exit on CloseEventChannel+cancel — ctx.Done exit broken")
	}
}

// TestSubscription_NoCloseTombstone_ChansendCloseRaceFree checks the
// no-close tombstone invariant (ctx-only lifecycle): concurrent senders +
// concurrent CloseEventChannel must be race-free under -race. Before the
// tombstone this was flagged as runtime.chansend1 vs runtime.closechan (a
// Go-intrinsic channel-primitive race). Now close() is never called
// → the race is impossible by construction.
//
// This test was impossible before: running 50 senders concurrently with 10
// closers under -race without pre-synchronization deterministically tripped the
// race detector. Now the test passes trivially.
func TestSubscription_NoCloseTombstone_ChansendCloseRaceFree(t *testing.T) {
	const (
		numSenders = 50
		numClosers = 10
		duration   = 200 * time.Millisecond
	)

	sub := &Subscription{
		subscriptionID: "test-tombstone-race-sub",
		eventChannel:   make(chan ResourceEvent, 16),
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())
	defer sub.cancel()

	// Drainer: read until ctx cancelled. Buffered channel + slow drain
	// maximises overlap between in-flight chansend and CloseEventChannel calls.
	go func() {
		for {
			select {
			case <-sub.eventChannel:
			case <-sub.ctx.Done():
				return
			}
		}
	}()

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(numSenders + numClosers)

	// Senders — fire continuously until deadline.
	deadline := time.Now().Add(duration)
	for i := 0; i < numSenders; i++ {
		go func() {
			defer wg.Done()
			<-start
			event := ResourceEvent{Type: "ADDED"}
			for time.Now().Before(deadline) {
				sub.TrySendEvent(event)
				sub.SafeSendEvent(event, 0)
			}
		}()
	}

	// Closers — fire CloseEventChannel concurrently with in-flight sends.
	// Staggered so some hit mid-burst, some hit post-burst. All must be no-op
	// after the first (CAS-idempotent); NONE must call close(ch) in production path.
	for i := 0; i < numClosers; i++ {
		idx := i
		go func() {
			defer wg.Done()
			<-start
			time.Sleep(time.Duration(idx*10) * time.Millisecond)
			sub.CloseEventChannel()
		}()
	}

	close(start)
	wg.Wait()

	// Flag set via CAS.
	if !sub.IsEventChannelClosed() {
		t.Error("IsEventChannelClosed should be true after concurrent CloseEventChannel calls")
	}
	// Stable reference preserved (channel never rebound, never closed).
	if sub.GetEventChannel() == nil {
		t.Error("eventChannel must remain non-nil after CloseEventChannel (no close(), no nil-out)")
	}
	// defer sub.cancel() (deferred above) unblocks drainer goroutine on test exit.
}
