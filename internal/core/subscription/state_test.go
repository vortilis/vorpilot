package subscription

import (
	"context"
	"testing"
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func TestSubscriptionState_String(t *testing.T) {
	tests := []struct {
		name     string
		state    SubscriptionState
		expected string
	}{
		{"INITIALIZING state", STATE_INITIALIZING, "INITIALIZING"},
		{"SYNCHRONIZING state", STATE_SYNCHRONIZING, "SYNCHRONIZING"},
		{"LIVE state", STATE_LIVE, "LIVE"},
		{"ERROR state", STATE_ERROR, "ERROR"},
		{"DISCONNECTED state", STATE_DISCONNECTED, "DISCONNECTED"},
		{"Unknown state", SubscriptionState(999), "UNKNOWN"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.state.String(); got != tt.expected {
				t.Errorf("SubscriptionState.String() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestStateTransition_ValidTransitions(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	// Create a mock subscription for testing
	subscription := &Subscription{
		subscriptionID: "test-state-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		status:         INITIALIZING,
		stream:         &MockServerStream{ctx: context.Background()},
	}
	subscription.ctx, subscription.cancel = context.WithCancel(context.Background())
	defer subscription.cancel()

	sm := NewStateManager(subscription, logger)

	validTransitions := []struct {
		name     string
		from     SubscriptionState
		to       SubscriptionState
		reason   string
		shouldOk bool
	}{
		{"Init to Sync", STATE_INITIALIZING, STATE_SYNCHRONIZING, "Starting sync", true},
		{"Init to Error", STATE_INITIALIZING, STATE_ERROR, "Init failed", true},
		{"Sync to Live", STATE_SYNCHRONIZING, STATE_LIVE, "Sync completed", true},
		{"Sync to Error", STATE_SYNCHRONIZING, STATE_ERROR, "Sync failed", true},
		{"Live to Error", STATE_LIVE, STATE_ERROR, "Runtime error", true},
		{"Error to Init", STATE_ERROR, STATE_INITIALIZING, "Retrying", true},
		{"Any to Disconnected", STATE_LIVE, STATE_DISCONNECTED, "Client disconnected", true},
		{"Invalid: Live to Init", STATE_LIVE, STATE_INITIALIZING, "Invalid", false},
		{"Invalid: Disconnected to Live", STATE_DISCONNECTED, STATE_LIVE, "Invalid", false},
	}

	for _, tt := range validTransitions {
		t.Run(tt.name, func(t *testing.T) {
			// Set the initial state
			sm.currentState = tt.from

			err := sm.TransitionTo(tt.to, tt.reason)

			if tt.shouldOk {
				if err != nil {
					t.Errorf("Expected valid transition, got error: %v", err)
				}
				if sm.GetCurrentState() != tt.to {
					t.Errorf("Expected state %v, got %v", tt.to, sm.GetCurrentState())
				}
			} else {
				if err == nil {
					t.Error("Expected invalid transition to fail")
				}
				if sm.GetCurrentState() == tt.to {
					t.Errorf("State should not have changed to %v", tt.to)
				}
			}
		})
	}
}

func TestStateManager_StateHistory(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	subscription := &Subscription{
		subscriptionID: "test-history-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		status:         INITIALIZING,
		stream:         &MockServerStream{ctx: context.Background()},
	}
	subscription.ctx, subscription.cancel = context.WithCancel(context.Background())
	defer subscription.cancel()

	sm := NewStateManager(subscription, logger)

	// Run the sequence of transitions
	transitions := []struct {
		to     SubscriptionState
		reason string
	}{
		{STATE_SYNCHRONIZING, "Starting sync"},
		{STATE_LIVE, "Sync completed"},
		{STATE_ERROR, "Runtime error"},
		{STATE_DISCONNECTED, "Client disconnected"},
	}

	for _, transition := range transitions {
		err := sm.TransitionTo(transition.to, transition.reason)
		if err != nil {
			t.Fatalf("Transition to %v failed: %v", transition.to, err)
		}
	}

	// Check the history
	history := sm.GetStateHistory()
	if len(history) != len(transitions) {
		t.Errorf("Expected %d transitions in history, got %d", len(transitions), len(history))
	}

	for i, expectedTransition := range transitions {
		if i >= len(history) {
			t.Fatalf("Missing transition %d in history", i)
		}

		actualTransition := history[i]
		if actualTransition.To != expectedTransition.to {
			t.Errorf("Transition %d: expected to=%v, got to=%v", i, expectedTransition.to, actualTransition.To)
		}
		if actualTransition.Reason != expectedTransition.reason {
			t.Errorf("Transition %d: expected reason=%s, got reason=%s", i, expectedTransition.reason, actualTransition.Reason)
		}
	}
}

func TestHeartbeatManager_StartStop(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	subscription := &Subscription{
		subscriptionID: "test-heartbeat-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		status:         LIVE,
		stream:         &MockServerStream{ctx: context.Background()},
		stats:          &SubscriptionStats{},
	}
	subscription.ctx, subscription.cancel = context.WithCancel(context.Background())
	defer subscription.cancel()

	hm := NewHeartbeatManager(subscription, logger)

	// Set a short interval for testing
	hm.SetInterval(100 * time.Millisecond)

	// Check the initial state
	if hm.IsRunning() {
		t.Error("HeartbeatManager should not be running initially")
	}

	// Start the heartbeat
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	hm.Start(ctx)

	// Give it time to start
	time.Sleep(50 * time.Millisecond)

	if !hm.IsRunning() {
		t.Error("HeartbeatManager should be running after Start()")
	}

	// Stop the heartbeat
	hm.Stop()

	// Stop() blocks until the heartbeat goroutine exits (sync.WaitGroup).
	// No sleep needed — IsRunning()==false is guaranteed synchronously.
	if hm.IsRunning() {
		t.Error("HeartbeatManager should not be running after Stop()")
	}
}

func TestHeartbeatManager_HeartbeatSending(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	mockStream := &MockServerStream{ctx: context.Background()}
	const minHeartbeats = 2
	heartbeatCh := make(chan struct{}, minHeartbeats)
	mockStream.OnSend = func(interface{}) {
		// Non-blocking send: excess heartbeats past minHeartbeats are dropped
		// intentionally. The test only asserts ≥N were observed — converting
		// this to a blocking send would deadlock the heartbeat goroutine.
		select {
		case heartbeatCh <- struct{}{}:
		default:
		}
	}

	subscription := &Subscription{
		subscriptionID: "test-heartbeat-sending-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		status:         LIVE,
		stream:         mockStream,
		stats:          &SubscriptionStats{},
	}
	subscription.ctx, subscription.cancel = context.WithCancel(context.Background())
	defer subscription.cancel()

	hm := NewHeartbeatManager(subscription, logger)

	// Set a very short interval for fast testing
	hm.SetInterval(50 * time.Millisecond)

	// Start the heartbeat
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	hm.Start(ctx)

	// Wait for at least N heartbeats through the channel (a happens-before barrier).
	// The 1500ms ceiling guards against scheduler starvation without a hard Sleep.
	received := 0
	ceiling := time.After(1500 * time.Millisecond)
waitLoop:
	for received < minHeartbeats {
		select {
		case <-heartbeatCh:
			received++
		case <-ceiling:
			break waitLoop
		}
	}

	// Stop the heartbeat
	hm.Stop()

	// Check that we got at least N heartbeat confirmations through the channel
	if received < minHeartbeats {
		t.Errorf("Expected at least %d heartbeats, got %d (sentMessages=%d)", minHeartbeats, received, len(mockStream.sentMessages))
	}

	// Stop() calls hm.wg.Wait(), which provides a happens-before
	// edge before the reads below — the heartbeat goroutine cannot write
	// subscription.stats after Stop() returns. No additional synchronization needed.
	if subscription.stats.EventsSent == 0 {
		t.Error("Expected EventsSent to be greater than 0")
	}

	if subscription.stats.LastHeartbeatTime.IsZero() {
		t.Error("Expected LastHeartbeatTime to be set")
	}
}

func TestHeartbeatManager_Disable(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	subscription := &Subscription{
		subscriptionID: "test-disabled-heartbeat-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		status:         LIVE,
		stream:         &MockServerStream{ctx: context.Background()},
		stats:          &SubscriptionStats{},
	}
	subscription.ctx, subscription.cancel = context.WithCancel(context.Background())
	defer subscription.cancel()

	hm := NewHeartbeatManager(subscription, logger)

	// Disable the heartbeat
	hm.SetEnabled(false)

	// Try to start it
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	hm.Start(ctx)

	// Give it time for a potential start
	time.Sleep(50 * time.Millisecond)

	// The heartbeat must not start
	if hm.IsRunning() {
		t.Error("HeartbeatManager should not start when disabled")
	}
}

func TestStateManager_Callbacks(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	subscription := &Subscription{
		subscriptionID: "test-callback-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		status:         INITIALIZING,
		stream:         &MockServerStream{ctx: context.Background()},
	}
	subscription.ctx, subscription.cancel = context.WithCancel(context.Background())
	defer subscription.cancel()

	sm := NewStateManager(subscription, logger)

	// Add a callback for the LIVE state
	var callbackExecuted bool
	var receivedTransition StateTransition

	callback := func(transition StateTransition) error {
		callbackExecuted = true
		receivedTransition = transition
		return nil
	}

	sm.AddStateCallback(STATE_LIVE, callback)

	// Move to the LIVE state
	err = sm.TransitionTo(STATE_SYNCHRONIZING, "Starting sync")
	if err != nil {
		t.Fatalf("Failed to transition to SYNCHRONIZING: %v", err)
	}

	err = sm.TransitionTo(STATE_LIVE, "Sync completed")
	if err != nil {
		t.Fatalf("Failed to transition to LIVE: %v", err)
	}

	// Check that the callback ran
	if !callbackExecuted {
		t.Error("Expected callback to be executed")
	}

	if receivedTransition.To != STATE_LIVE {
		t.Errorf("Expected transition to LIVE, got %v", receivedTransition.To)
	}

	if receivedTransition.From != STATE_SYNCHRONIZING {
		t.Errorf("Expected transition from SYNCHRONIZING, got %v", receivedTransition.From)
	}
}

func TestConvertStateTypes(t *testing.T) {
	tests := []struct {
		name            string
		subscriptStatus SubscriptionStatus
		expectedState   SubscriptionState
	}{
		{"INITIALIZING", INITIALIZING, STATE_INITIALIZING},
		{"SYNCHRONIZING", SYNCHRONIZING, STATE_SYNCHRONIZING},
		{"LIVE", LIVE, STATE_LIVE},
		{"DISCONNECTED", DISCONNECTED, STATE_DISCONNECTED},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Test SubscriptionStatus -> SubscriptionState
			state := ConvertSubscriptionStatusToState(tt.subscriptStatus)
			if state != tt.expectedState {
				t.Errorf("ConvertSubscriptionStatusToState(%v) = %v, want %v", tt.subscriptStatus, state, tt.expectedState)
			}

			// Test SubscriptionState -> SubscriptionStatus (the reverse conversion)
			status := ConvertStateToSubscriptionStatus(tt.expectedState)
			if status != tt.subscriptStatus {
				t.Errorf("ConvertStateToSubscriptionStatus(%v) = %v, want %v", tt.expectedState, status, tt.subscriptStatus)
			}
		})
	}
}

func TestErrInvalidStateTransition(t *testing.T) {
	err := ErrInvalidStateTransition{
		From: STATE_LIVE,
		To:   STATE_INITIALIZING,
	}

	expectedMessage := "invalid state transition from LIVE to INITIALIZING"
	if err.Error() != expectedMessage {
		t.Errorf("Error message = %v, want %v", err.Error(), expectedMessage)
	}
}
