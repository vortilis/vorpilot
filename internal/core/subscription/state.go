// Package subscription provides subscription state tracking with a heartbeat mechanism.
package subscription

import (
	"context"
	"fmt"
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// SubscriptionState is the state of a subscription.
type SubscriptionState int32

const (
	// STATE_INITIALIZING - the subscription is being created and set up
	STATE_INITIALIZING SubscriptionState = iota
	// STATE_SYNCHRONIZING - a bulk sync is running
	STATE_SYNCHRONIZING
	// STATE_LIVE - the subscription is active and delivers live events
	STATE_LIVE
	// STATE_ERROR - the subscription is in an error state
	STATE_ERROR
	// STATE_DISCONNECTED - the client disconnected
	STATE_DISCONNECTED
)

// String returns the string form of the state.
func (s SubscriptionState) String() string {
	switch s {
	case STATE_INITIALIZING:
		return "INITIALIZING"
	case STATE_SYNCHRONIZING:
		return "SYNCHRONIZING"
	case STATE_LIVE:
		return "LIVE"
	case STATE_ERROR:
		return "ERROR"
	case STATE_DISCONNECTED:
		return "DISCONNECTED"
	default:
		return "UNKNOWN"
	}
}

// StateUpdate is an update of the subscription state.
type StateUpdate struct {
	State       SubscriptionState `json:"state"`
	Message     string            `json:"message,omitempty"`
	Timestamp   time.Time         `json:"timestamp"`
	ClusterName string            `json:"cluster_name"`

	// Extra fields for diagnostics
	SubscriptionID string                 `json:"subscription_id,omitempty"`
	ErrorCode      string                 `json:"error_code,omitempty"`
	Metadata       map[string]interface{} `json:"metadata,omitempty"`
}

// HeartbeatManager manages the heartbeat mechanism for subscriptions.
type HeartbeatManager struct {
	subscription *Subscription
	ticker       *time.Ticker
	logger       *logpkg.Logger

	// Heartbeat configuration
	interval time.Duration
	enabled  bool

	// Lifecycle management
	ctx    context.Context
	cancel context.CancelFunc

	// Synchronization
	mutex   sync.RWMutex
	running bool
	// wg tracks the single heartbeatLoop goroutine started in Start().
	// Add(1) is called UNDER the mutex in Start() (otherwise a race: Stop() may see
	// running==true and call Wait() before Add(1) increments the counter).
	// Done() is the first defer in heartbeatLoop; Wait() is in Stop() AFTER the
	// mutex is released (otherwise a deadlock with the cleanup defer of
	// heartbeatLoop, which takes the mutex).
	wg sync.WaitGroup
}

// NewHeartbeatManager creates a new HeartbeatManager.
func NewHeartbeatManager(subscription *Subscription, logger *logpkg.Logger) *HeartbeatManager {
	return &HeartbeatManager{
		subscription: subscription,
		logger:       logger,
		interval:     30 * time.Second, // 30 seconds by default
		enabled:      true,
		running:      false,
	}
}

// SetInterval sets the heartbeat interval.
func (hm *HeartbeatManager) SetInterval(interval time.Duration) {
	hm.mutex.Lock()
	defer hm.mutex.Unlock()
	hm.interval = interval
}

// SetEnabled turns the heartbeat on or off.
func (hm *HeartbeatManager) SetEnabled(enabled bool) {
	hm.mutex.Lock()
	defer hm.mutex.Unlock()
	hm.enabled = enabled
}

// IsRunning returns the current heartbeat state.
func (hm *HeartbeatManager) IsRunning() bool {
	hm.mutex.RLock()
	defer hm.mutex.RUnlock()
	return hm.running
}

// Start starts the heartbeat mechanism.
func (hm *HeartbeatManager) Start(parentCtx context.Context) {
	hm.mutex.Lock()
	if hm.running || !hm.enabled {
		hm.mutex.Unlock()
		return
	}

	hm.running = true
	hm.ticker = time.NewTicker(hm.interval)

	// Create the context that manages the heartbeat lifecycle
	hm.ctx, hm.cancel = context.WithCancel(parentCtx)

	// wg.Add(1) MUST be called under the mutex — otherwise a concurrent Stop()
	// that observes running==true (set above) races with Add(1) below and may
	// call Wait() while the counter is still 0, returning immediately and
	// breaking the happens-before guarantee. Holding the mutex here ensures:
	// any Stop() that sees running==true also sees counter>=1, so Wait() blocks
	// until heartbeatLoop's deferred Done() fires.
	hm.wg.Add(1)

	hm.mutex.Unlock()

	hm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": hm.subscription.GetSubscriptionID(),
		"interval_sec":    hm.interval.Seconds(),
	}).Info("Starting heartbeat mechanism")

	go hm.heartbeatLoop(hm.ctx)
}

// Stop stops the heartbeat mechanism.
func (hm *HeartbeatManager) Stop() {
	hm.mutex.Lock()

	if !hm.running {
		hm.mutex.Unlock()
		return
	}

	hm.running = false

	// First cancel the context, to interrupt the goroutine
	if hm.cancel != nil {
		hm.cancel()
	}

	// Then stop the ticker (if there is one)
	if hm.ticker != nil {
		hm.ticker.Stop()
		hm.ticker = nil
	}

	// Release the mutex BEFORE Wait() — otherwise a deadlock:
	// the heartbeatLoop cleanup defer calls hm.mutex.Lock(), which Stop() holds.
	hm.mutex.Unlock()

	hm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": hm.subscription.GetSubscriptionID(),
	}).Info("Stopped heartbeat mechanism")

	// Wait for the heartbeatLoop goroutine to finish. Called after Unlock() —
	// see the comment above. After Wait() returns, no write to subscription.stats
	// from the heartbeat goroutine can happen — a happens-before guarantee.
	hm.wg.Wait()
}

// heartbeatLoop is the main loop that sends heartbeat events.
func (hm *HeartbeatManager) heartbeatLoop(ctx context.Context) {
	defer hm.wg.Done() // LIFO: fires AFTER the cleanup defer below — goroutine fully quiesced before Wait() returns.
	defer func() {
		hm.mutex.Lock()
		hm.running = false
		hm.mutex.Unlock()

		hm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": hm.subscription.GetSubscriptionID(),
		}).Debug("Heartbeat loop stopped")
	}()

	for {
		// Safely get the ticker channel
		hm.mutex.RLock()
		if !hm.running || hm.ticker == nil {
			hm.mutex.RUnlock()
			return
		}
		tickerCh := hm.ticker.C
		hm.mutex.RUnlock()

		select {
		case <-ctx.Done():
			hm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"subscription_id": hm.subscription.GetSubscriptionID(),
			}).Debug("Heartbeat loop cancelled by context")
			return

		case <-tickerCh:
			// Check that the ticker is still active
			hm.mutex.RLock()
			if !hm.running || hm.ticker == nil {
				hm.mutex.RUnlock()
				return
			}
			hm.mutex.RUnlock()

			if err := hm.sendHeartbeat(); err != nil {
				hm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
					"subscription_id": hm.subscription.GetSubscriptionID(),
					"error":           err.Error(),
				}).Warn("Failed to send heartbeat")
			}
		}
	}
}

// sendHeartbeat sends a heartbeat event.
func (hm *HeartbeatManager) sendHeartbeat() error {
	// Create the StateUpdate for the heartbeat
	stateUpdate := &StateUpdate{
		State:          SubscriptionState(hm.subscription.GetStatus()),
		Message:        "Heartbeat",
		Timestamp:      time.Now(),
		ClusterName:    hm.subscription.GetClusterName(),
		SubscriptionID: hm.subscription.GetSubscriptionID(),
		Metadata: map[string]interface{}{
			"heartbeat":     true,
			"resource_type": hm.subscription.GetResourceType(),
			"namespace":     hm.subscription.GetNamespace(),
		},
	}

	// Convert to protobuf and send
	pbUpdate, err := hm.convertStateUpdateToProtobuf(stateUpdate)
	if err != nil {
		return err
	}

	// Send through the gRPC stream (SendWithTimeout for thread-safety + timeout protection)
	if err := hm.subscription.SendWithTimeout(pbUpdate); err != nil {
		return err
	}

	// Update the statistics (thread-safe)
	hm.subscription.GetStats().RecordHeartbeatSent()

	hm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": hm.subscription.GetSubscriptionID(),
		"state":           stateUpdate.State.String(),
	}).Debug("Heartbeat sent successfully")

	return nil
}

// convertStateUpdateToProtobuf converts a StateUpdate to the protobuf format.
func (hm *HeartbeatManager) convertStateUpdateToProtobuf(update *StateUpdate) (*pbv1.ResourceUpdate, error) {
	// Convert the state to a protobuf status
	var pbStatus pbv1.SubscriptionStatus
	switch update.State {
	case STATE_INITIALIZING:
		pbStatus = pbv1.SubscriptionStatus_SUBSCRIPTION_INITIALIZING
	case STATE_SYNCHRONIZING:
		pbStatus = pbv1.SubscriptionStatus_SUBSCRIPTION_SYNCHRONIZING
	case STATE_LIVE:
		pbStatus = pbv1.SubscriptionStatus_SUBSCRIPTION_LIVE
	case STATE_ERROR, STATE_DISCONNECTED:
		pbStatus = pbv1.SubscriptionStatus_SUBSCRIPTION_DISCONNECTED
	default:
		pbStatus = pbv1.SubscriptionStatus_SUBSCRIPTION_INITIALIZING
	}

	// Determine the event type
	var eventType pbv1.ResourceUpdate_EventType
	if update.Metadata != nil {
		if heartbeat, ok := update.Metadata["heartbeat"].(bool); ok && heartbeat {
			eventType = pbv1.ResourceUpdate_HEARTBEAT
		} else {
			eventType = pbv1.ResourceUpdate_STATE_UPDATE
		}
	} else {
		eventType = pbv1.ResourceUpdate_STATE_UPDATE
	}

	// Create the subscription metadata
	metadata := &pbv1.SubscriptionMetadata{
		SubscriptionId: update.SubscriptionID,
		ClusterId:      update.ClusterName,
		ResourceType:   hm.subscription.GetResourceType(),
		Namespace:      hm.subscription.GetNamespace(),
		Status:         pbStatus,
	}
	hm.subscription.FillScope(metadata)

	return &pbv1.ResourceUpdate{
		EventType: eventType,
		Object:    nil, // A heartbeat and a state update need no object
		Timestamp: timestamppb.New(update.Timestamp),
		Metadata:  metadata,
	}, nil
}

// StateManager manages the subscription state and its automatic transitions.
type StateManager struct {
	subscription *Subscription
	heartbeatMgr *HeartbeatManager
	logger       *logpkg.Logger

	// Current state
	currentState SubscriptionState
	stateHistory []StateTransition

	// Synchronization
	mutex sync.RWMutex

	// State callbacks
	stateCallbacks map[SubscriptionState][]StateCallback
}

// StateTransition is a transition between states.
type StateTransition struct {
	From      SubscriptionState `json:"from"`
	To        SubscriptionState `json:"to"`
	Timestamp time.Time         `json:"timestamp"`
	Reason    string            `json:"reason,omitempty"`
}

// StateCallback is a callback for state changes.
type StateCallback func(transition StateTransition) error

// NewStateManager creates a new StateManager.
func NewStateManager(subscription *Subscription, logger *logpkg.Logger) *StateManager {
	heartbeatMgr := NewHeartbeatManager(subscription, logger)

	return &StateManager{
		subscription:   subscription,
		heartbeatMgr:   heartbeatMgr,
		logger:         logger,
		currentState:   STATE_INITIALIZING,
		stateHistory:   make([]StateTransition, 0),
		stateCallbacks: make(map[SubscriptionState][]StateCallback),
	}
}

// GetCurrentState returns the current state.
func (sm *StateManager) GetCurrentState() SubscriptionState {
	sm.mutex.RLock()
	defer sm.mutex.RUnlock()
	return sm.currentState
}

// GetStateHistory returns the history of state transitions.
func (sm *StateManager) GetStateHistory() []StateTransition {
	sm.mutex.RLock()
	defer sm.mutex.RUnlock()

	// Make a copy, for safety
	history := make([]StateTransition, len(sm.stateHistory))
	copy(history, sm.stateHistory)
	return history
}

// TransitionTo moves to a new state.
func (sm *StateManager) TransitionTo(newState SubscriptionState, reason string) error {
	sm.mutex.Lock()
	defer sm.mutex.Unlock()

	oldState := sm.currentState
	if oldState == newState {
		// The state did not change
		return nil
	}

	// Check that the transition is valid
	if !sm.isValidTransition(oldState, newState) {
		return ErrInvalidStateTransition{From: oldState, To: newState}
	}

	// Create the transition
	transition := StateTransition{
		From:      oldState,
		To:        newState,
		Timestamp: time.Now(),
		Reason:    reason,
	}

	// Update the state
	sm.currentState = newState
	sm.stateHistory = append(sm.stateHistory, transition)

	// Update the subscription state
	sm.subscription.SetStatus(SubscriptionStatus(newState))

	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": sm.subscription.GetSubscriptionID(),
		"from_state":      oldState.String(),
		"to_state":        newState.String(),
		"reason":          reason,
	}).Info("State transition completed")

	// Call the callbacks
	if err := sm.executeStateCallbacks(transition); err != nil {
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": sm.subscription.GetSubscriptionID(),
			"transition":      transition,
			"error":           err.Error(),
		}).Warn("State callback failed")
	}

	// Manage the heartbeat depending on the state
	sm.manageHeartbeat(newState)

	// Send the StateUpdate event
	if err := sm.sendStateUpdate(transition); err != nil {
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": sm.subscription.GetSubscriptionID(),
			"error":           err.Error(),
		}).Warn("Failed to send state update")
	}

	return nil
}

// isValidTransition checks that a transition between states is valid.
func (sm *StateManager) isValidTransition(from, to SubscriptionState) bool {
	validTransitions := map[SubscriptionState][]SubscriptionState{
		STATE_INITIALIZING:  {STATE_SYNCHRONIZING, STATE_ERROR, STATE_DISCONNECTED},
		STATE_SYNCHRONIZING: {STATE_LIVE, STATE_ERROR, STATE_DISCONNECTED},
		STATE_LIVE:          {STATE_ERROR, STATE_DISCONNECTED},
		STATE_ERROR:         {STATE_INITIALIZING, STATE_SYNCHRONIZING, STATE_LIVE, STATE_DISCONNECTED},
		STATE_DISCONNECTED:  {}, // Terminal state
	}

	allowedStates, exists := validTransitions[from]
	if !exists {
		return false
	}

	for _, allowedState := range allowedStates {
		if allowedState == to {
			return true
		}
	}

	return false
}

// manageHeartbeat manages the heartbeat depending on the state.
func (sm *StateManager) manageHeartbeat(state SubscriptionState) {
	ctx := sm.subscription.ctx

	switch state {
	case STATE_SYNCHRONIZING, STATE_LIVE:
		// Heartbeat starts from SYNCHRONIZING — client always has "alive" signal
		if !sm.heartbeatMgr.IsRunning() {
			sm.heartbeatMgr.Start(ctx)
		}
	case STATE_ERROR, STATE_DISCONNECTED:
		// Stop the heartbeat for terminal states
		if sm.heartbeatMgr.IsRunning() {
			sm.heartbeatMgr.Stop()
		}
	}
}

// sendStateUpdate sends a StateUpdate event.
func (sm *StateManager) sendStateUpdate(transition StateTransition) error {
	stateUpdate := &StateUpdate{
		State:          transition.To,
		Message:        transition.Reason,
		Timestamp:      transition.Timestamp,
		ClusterName:    sm.subscription.GetClusterName(),
		SubscriptionID: sm.subscription.GetSubscriptionID(),
		Metadata: map[string]interface{}{
			"from_state":    transition.From.String(),
			"resource_type": sm.subscription.GetResourceType(),
			"namespace":     sm.subscription.GetNamespace(),
		},
	}

	pbUpdate, err := sm.heartbeatMgr.convertStateUpdateToProtobuf(stateUpdate)
	if err != nil {
		return err
	}

	// SendWithTimeout for thread-safety + timeout protection
	return sm.subscription.SendWithTimeout(pbUpdate)
}

// AddStateCallback adds a callback for state changes.
func (sm *StateManager) AddStateCallback(state SubscriptionState, callback StateCallback) {
	sm.mutex.Lock()
	defer sm.mutex.Unlock()

	if sm.stateCallbacks[state] == nil {
		sm.stateCallbacks[state] = make([]StateCallback, 0)
	}

	sm.stateCallbacks[state] = append(sm.stateCallbacks[state], callback)
}

// executeStateCallbacks runs the callbacks for state changes.
func (sm *StateManager) executeStateCallbacks(transition StateTransition) error {
	callbacks, exists := sm.stateCallbacks[transition.To]
	if !exists {
		return nil
	}

	for _, callback := range callbacks {
		if err := callback(transition); err != nil {
			return err
		}
	}

	return nil
}

// Stop stops the StateManager and the heartbeat.
func (sm *StateManager) Stop() {
	sm.heartbeatMgr.Stop()

	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": sm.subscription.GetSubscriptionID(),
		"final_state":     sm.currentState.String(),
	}).Info("StateManager stopped")
}

// GetHeartbeatManager returns the HeartbeatManager.
func (sm *StateManager) GetHeartbeatManager() *HeartbeatManager {
	return sm.heartbeatMgr
}

// ErrInvalidStateTransition is the error for an invalid state transition.
type ErrInvalidStateTransition struct {
	From SubscriptionState
	To   SubscriptionState
}

func (e ErrInvalidStateTransition) Error() string {
	return fmt.Sprintf("invalid state transition from %s to %s", e.From.String(), e.To.String())
}

// Utility functions to convert between the state types

// ConvertSubscriptionStatusToState converts a SubscriptionStatus to a SubscriptionState.
func ConvertSubscriptionStatusToState(status SubscriptionStatus) SubscriptionState {
	switch status {
	case INITIALIZING:
		return STATE_INITIALIZING
	case SYNCHRONIZING:
		return STATE_SYNCHRONIZING
	case LIVE:
		return STATE_LIVE
	case DISCONNECTED:
		return STATE_DISCONNECTED
	default:
		return STATE_INITIALIZING
	}
}

// ConvertStateToSubscriptionStatus converts a SubscriptionState to a SubscriptionStatus.
func ConvertStateToSubscriptionStatus(state SubscriptionState) SubscriptionStatus {
	switch state {
	case STATE_INITIALIZING:
		return INITIALIZING
	case STATE_SYNCHRONIZING:
		return SYNCHRONIZING
	case STATE_LIVE:
		return LIVE
	case STATE_ERROR:
		return DISCONNECTED // Map ERROR to DISCONNECTED, for compatibility
	case STATE_DISCONNECTED:
		return DISCONNECTED
	default:
		return INITIALIZING
	}
}
