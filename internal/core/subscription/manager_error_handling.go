// Package subscription - error handling for the resilience mechanism
//
// Contains:
// - OnError/OnRecovery handlers for subscriptionEventHandler
// - sendErrorEvent/sendReconnectedEvent helpers
// - classifyError - combined error classification
//
// Recovery uses resyncSignal → event loop.
package subscription

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// ERROR-AWARE EVENT HANDLER IMPLEMENTATION
// ============================================================================

// OnError is called when the informer hits an error (through ErrorAwareEventHandler).
//
// Logic:
//   - First error: send an ERROR event to the client, set errorStartTime
//   - Later errors: only update errorCount (no ERROR event spam to the client)
//   - Check the timeout (ErrorTimeout from config, default 90s)
//   - If the error lasts >= timeout: force close the stream
//
// Thread-safe: uses errorMutex for synchronization.
func (h *subscriptionEventHandler) OnError(err error) {
	h.errorMutex.Lock()
	if h.retired.Load() { // the subscription left this source
		h.errorMutex.Unlock()
		return
	}

	// First error?
	isFirstError := h.errorStartTime.IsZero()
	if isFirstError {
		h.errorStartTime = time.Now()
		h.lastRetryTime = time.Now() // Initialize for sliding window
	}

	// Keep the last error code as context for the RECONNECTED event
	errorCode, _ := h.manager.classifyError(err)
	h.lastErrorCode = errorCode
	h.lastErrorCause = err

	errorDuration := time.Since(h.errorStartTime)
	h.errorMutex.Unlock()

	h.manager.logger.TypedWarn(logpkg.LogTypeSubscription,
		fmt.Sprintf("Subscription %s: informer error (duration: %v): %v",
			h.subscription.GetSubscriptionID(), errorDuration, err))

	// Send the ERROR event to the client (on the first error only)
	if isFirstError {
		h.handleFirstInformerError(err)
	}
	// A source that will not recover by itself: end the
	// stream now — the client reconnects on its backoff — rather than wait out
	// the error timeout. Asynchronously: OnError may run inside the source's
	// registration, on the subscription's own setup path.
	var ending *informer.StreamEndingError
	if isFirstError && errors.As(err, &ending) {
		go h.closeEndedSubscription(err)
	}
}

// closeEndedSubscription closes a subscription whose source ended it.
func (h *subscriptionEventHandler) closeEndedSubscription(cause error) {
	h.actMu.Lock()
	defer h.actMu.Unlock()
	if h.retired.Load() {
		return
	}
	h.manager.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": h.subscription.GetSubscriptionID(), "error": cause.Error(),
	}).Info("Subscription source failed; closing the stream for the client to reconnect")
	h.subscription.cancel()
	h.subscription.CloseEventChannel()
}

func (h *subscriptionEventHandler) handleFirstInformerError(informerErr error) {
	h.actMu.Lock()
	defer h.actMu.Unlock()
	if h.retired.Load() {
		return
	}
	if err := h.manager.sendErrorEvent(h.subscription, informerErr); err != nil {
		h.manager.logger.TypedError(logpkg.LogTypeSubscription,
			fmt.Sprintf("Failed to send ERROR event: %v", err))
	}
	stateManager := h.subscription.GetStateManager()
	if stateManager == nil {
		h.subscription.SetStatus(SYNCHRONIZING)
	} else if err := stateManager.TransitionTo(
		STATE_ERROR, fmt.Sprintf("Informer error: %v", informerErr),
	); err != nil {
		h.manager.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": h.subscription.GetSubscriptionID(), "error": err.Error(),
		}).Warn("Failed to transition to ERROR state")
	}
	go h.monitorErrorTimeout()
}

// OnRecovery is called when the informer has recovered from an error (through ErrorAwareEventHandler).
//
// Logic:
//   - Check that it was in the error state (otherwise ignore)
//   - Send a RECONNECTED event with context (downtime, lastErrorCode)
//   - Start a full resync (non-blocking, in a goroutine)
//   - Restore the LIVE status
//
// Thread-safe: uses errorMutex for synchronization.
func (h *subscriptionEventHandler) OnRecovery() {
	h.actMu.Lock()
	defer h.actMu.Unlock()
	h.errorMutex.Lock()
	if h.retired.Load() {
		h.errorMutex.Unlock()
		return
	}
	wasInError := !h.errorStartTime.IsZero()
	var downtime time.Duration
	lastErrorCode := h.lastErrorCode
	if wasInError {
		downtime = time.Since(h.errorStartTime)
	}
	// Reset error state
	h.errorStartTime = time.Time{}
	h.lastErrorCode = scoutv1.ErrorInfo_UNKNOWN
	h.lastErrorCause = nil
	h.lastRetryTime = time.Time{} // Reset sliding window
	h.errorMutex.Unlock()

	if !wasInError {
		return // There was no error - ignore
	}

	h.manager.logger.TypedInfo(logpkg.LogTypeSubscription,
		fmt.Sprintf("Subscription %s: informer recovered (downtime: %v)",
			h.subscription.GetSubscriptionID(), downtime.Round(100*time.Millisecond)))

	// Send the RECONNECTED event (with context: downtime and error code)
	if err := h.manager.sendReconnectedEvent(h.subscription, downtime, lastErrorCode); err != nil {
		h.manager.logger.TypedError(logpkg.LogTypeSubscription,
			fmt.Sprintf("Failed to send RECONNECTED event: %v", err))
		return
	}

	// Signal main event loop for full bulk sync cycle
	// Event loop picks up signal → performBulkSyncCycle("recovery") → LIVE
	// The LIVE status is set AFTER the bulk sync completes in the event loop
	select {
	case h.subscription.resyncSignal <- struct{}{}:
	default: // already signalled — no extra signal needed
	}
}

// OnRetrying is called on each later informer error (a retry attempt).
// It updates lastRetryTime for the sliding window timeout in monitorErrorTimeout.
func (h *subscriptionEventHandler) OnRetrying(err error) {
	now := time.Now()
	h.errorMutex.Lock()
	defer h.errorMutex.Unlock()
	if h.retired.Load() {
		return
	}
	h.lastRetryTime = now
	h.lastErrorCause = err
}

// ============================================================================
// HELPER METHODS
// ============================================================================

// sendErrorEvent sends an ERROR event to the client.
//
// It classifies the error through classifyError() and creates the ErrorInfo.
// It increments the subscription error counter.
//
// It checks the stream health before sending.
// It cleans up automatically when SendMsg fails (zombie prevention).
// It cleans up the zombie subscription when the context is cancelled.
func (sm *SubscriptionManager) sendErrorEvent(
	sub *Subscription,
	err error,
) error {
	// Early exit if subscription context is cancelled (stream dead)
	if sub.ctx.Err() != nil {
		// Also cleanup zombie subscription when context is cancelled
		subscriptionID := sub.GetSubscriptionID()
		go func() {
			_ = sm.Unsubscribe(subscriptionID) // Best effort: concurrent cleanup may already have removed it.
			sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"subscription_id": subscriptionID,
			}).Debug("Zombie subscription cleaned up - context cancelled in sendErrorEvent")
			subscriptionZombieCleanedTotal.Inc()
		}()
		return fmt.Errorf("subscription context cancelled, skipping send")
	}

	// Classify the error
	errorCode, isRetryable := sm.classifyError(err)

	event := &scoutv1.ResourceUpdate{
		EventType: scoutv1.ResourceUpdate_ERROR,
		Timestamp: timestamppb.Now(),
		Metadata: &scoutv1.SubscriptionMetadata{
			SubscriptionId: sub.GetSubscriptionID(),
			ClusterId:      sub.clusterName,
			ResourceType:   sub.resourceType,
			Namespace:      sub.namespace,
			Status:         sm.convertStatusToProto(sub.GetStatus()),
		},
		ErrorInfo: &scoutv1.ErrorInfo{
			Code:        errorCode,
			Message:     sm.accessRegistry.CallerFacingMessage(err.Error()),
			Details:     fmt.Sprintf("subscription: %s", sub.GetSubscriptionID()),
			IsRetryable: isRetryable,
			Timestamp:   timestamppb.Now(),
		},
	}

	if streamErr := sm.sendWithTimeout(sub.ctx, sub, event, sm.lifecycleConfig.Subscription.StreamSendTimeout); streamErr != nil {
		// Check for timeout - force close subscription
		if errors.Is(streamErr, ErrSendTimeout) {
			sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"subscription_id": sub.GetSubscriptionID(),
			}).Warn("Stream send timed out in sendErrorEvent, force-closing subscription")
			sub.cancel()
		}
		// Stream dead - cleanup zombie subscription asynchronously
		subscriptionID := sub.GetSubscriptionID()
		go func() {
			_ = sm.Unsubscribe(subscriptionID) // Best effort: concurrent cleanup may already have removed it.
			sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"subscription_id": subscriptionID,
			}).Debug("Zombie subscription cleaned up after SendMsg failure in sendErrorEvent")
			subscriptionZombieCleanedTotal.Inc()
		}()
		return fmt.Errorf("stream dead, initiated cleanup for subscription %s: %w",
			subscriptionID, streamErr)
	}

	// TODO: increment the error counter in stats
	// atomic.AddInt64(&sub.stats.ErrorsCount, 1)

	return nil
}

// sendReconnectedEvent sends a RECONNECTED event to the client with the recovery context.
//
// Parameters:
//   - downtime: how long the error lasted
//   - lastErrorCode: the last error code (for context)
//
// It checks the stream health before sending.
// It cleans up automatically when SendMsg fails (zombie prevention).
// It cleans up the zombie subscription when the context is cancelled.
func (sm *SubscriptionManager) sendReconnectedEvent(
	sub *Subscription,
	downtime time.Duration,
	lastErrorCode scoutv1.ErrorInfo_ErrorCode,
) error {
	// Early exit if subscription context is cancelled (stream dead)
	if sub.ctx.Err() != nil {
		// Also cleanup zombie subscription when context is cancelled
		subscriptionID := sub.GetSubscriptionID()
		go func() {
			_ = sm.Unsubscribe(subscriptionID) // Best effort: concurrent cleanup may already have removed it.
			sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"subscription_id": subscriptionID,
			}).Debug("Zombie subscription cleaned up - context cancelled in sendReconnectedEvent")
			subscriptionZombieCleanedTotal.Inc()
		}()
		return fmt.Errorf("subscription context cancelled, skipping send")
	}

	event := &scoutv1.ResourceUpdate{
		EventType: scoutv1.ResourceUpdate_RECONNECTED,
		Timestamp: timestamppb.Now(),
		Metadata: &scoutv1.SubscriptionMetadata{
			SubscriptionId: sub.GetSubscriptionID(),
			ClusterId:      sub.clusterName,
			ResourceType:   sub.resourceType,
			Namespace:      sub.namespace,
			Status:         sm.convertStatusToProto(sub.GetStatus()),
		},
		ErrorInfo: &scoutv1.ErrorInfo{
			Code:        lastErrorCode, // the error we recovered from
			Message:     fmt.Sprintf("Recovered after %v downtime", downtime.Round(100*time.Millisecond)),
			Details:     fmt.Sprintf("Full resync will be triggered. Subscription: %s", sub.GetSubscriptionID()),
			IsRetryable: false, // already recovered
			Timestamp:   timestamppb.Now(),
		},
	}

	if streamErr := sm.sendWithTimeout(sub.ctx, sub, event, sm.lifecycleConfig.Subscription.StreamSendTimeout); streamErr != nil {
		// Check for timeout - force close subscription
		if errors.Is(streamErr, ErrSendTimeout) {
			sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"subscription_id": sub.GetSubscriptionID(),
			}).Warn("Stream send timed out in sendReconnectedEvent, force-closing subscription")
			sub.cancel()
		}
		// Stream dead - cleanup zombie subscription asynchronously
		subscriptionID := sub.GetSubscriptionID()
		go func() {
			_ = sm.Unsubscribe(subscriptionID) // Best effort: concurrent cleanup may already have removed it.
			sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"subscription_id": subscriptionID,
			}).Debug("Zombie subscription cleaned up after SendMsg failure in sendReconnectedEvent")
			subscriptionZombieCleanedTotal.Inc()
		}()
		return fmt.Errorf("stream dead, initiated cleanup for subscription %s: %w",
			subscriptionID, streamErr)
	}

	return nil
}

// classifyError classifies an error into an ErrorCode and decides is_retryable.
//
// The approach is combined:
//   - Priority 1: k8s.io/apimachinery/pkg/api/errors (the most reliable)
//   - Priority 2: fall back to string matching for generic errors
//
// A lost connection comes first: client-go reports a watch stream
// it could not read on as a Status of its own — code 500, reason
// InternalError — which the API-server check below would take for a server
// error.
//
// Returns: (ErrorCode, is_retryable)
func (sm *SubscriptionManager) classifyError(err error) (scoutv1.ErrorInfo_ErrorCode, bool) {
	if k8sstatus.ConnectionLost(err) {
		return scoutv1.ErrorInfo_CLUSTER_UNREACHABLE, true
	}
	// Priority 1: k8s.io/apimachinery/pkg/api/errors (the most reliable)
	if code, retryable, ok := classifyAPIStatus(err); ok {
		return code, retryable
	}

	// Priority 2: fall back to string matching
	errStr := strings.ToLower(err.Error())

	switch {
	case strings.Contains(errStr, "connection refused"),
		strings.Contains(errStr, "no route to host"),
		strings.Contains(errStr, "i/o timeout"),
		strings.Contains(errStr, "context deadline exceeded"):
		return scoutv1.ErrorInfo_CLUSTER_UNREACHABLE, true

	case strings.Contains(errStr, "unauthorized"),
		strings.Contains(errStr, "authentication failed"),
		strings.Contains(errStr, "invalid credentials"):
		return scoutv1.ErrorInfo_AUTHENTICATION_FAILED, false

	case strings.Contains(errStr, "forbidden"),
		strings.Contains(errStr, "permission denied"),
		strings.Contains(errStr, "access denied"):
		return scoutv1.ErrorInfo_PERMISSION_DENIED, false

	case strings.Contains(errStr, "expired"),
		strings.Contains(errStr, "too old resource version"):
		return scoutv1.ErrorInfo_WATCH_EXPIRED, true

	case strings.Contains(errStr, "internal server error"),
		strings.Contains(errStr, "service unavailable"),
		strings.Contains(errStr, "bad gateway"):
		return scoutv1.ErrorInfo_API_SERVER_ERROR, true

	default:
		return scoutv1.ErrorInfo_UNKNOWN, true // assume retryable for unknown errors
	}
}

// classifyAPIStatus classifies a Kubernetes API status error; ok is false for
// any other error.
func classifyAPIStatus(err error) (code scoutv1.ErrorInfo_ErrorCode, retryable, ok bool) {
	switch {
	case apierrors.IsUnauthorized(err):
		return scoutv1.ErrorInfo_AUTHENTICATION_FAILED, false, true // not retryable without new credentials
	case apierrors.IsForbidden(err):
		return scoutv1.ErrorInfo_PERMISSION_DENIED, false, true // not retryable without a permissions change
	case apierrors.IsTimeout(err), apierrors.IsServerTimeout(err):
		return scoutv1.ErrorInfo_CLUSTER_UNREACHABLE, true, true // temporary, retryable
	case apierrors.IsInternalError(err), apierrors.IsServiceUnavailable(err):
		return scoutv1.ErrorInfo_API_SERVER_ERROR, true, true // server issue, retryable
	case apierrors.IsGone(err): // 410 Gone
		return scoutv1.ErrorInfo_WATCH_EXPIRED, true, true // restart the watch with a new resourceVersion
	case apierrors.IsNotFound(err):
		return scoutv1.ErrorInfo_RESOURCE_NOT_FOUND, false, true // resource doesn't exist
	case apierrors.IsTooManyRequests(err):
		return scoutv1.ErrorInfo_RATE_LIMITED, true, true // temporary, retryable after backoff
	}
	return scoutv1.ErrorInfo_UNKNOWN, false, false
}

// monitorErrorTimeout periodically checks two conditions for force-closing a subscription:
// 1. Sliding window: the informer has not retried for longer than ErrorTimeout → kill
// 2. Absolute cap: the total time in the error state exceeded MaxErrorDuration → kill
//
// It runs in a goroutine started on the first error (OnError).
// lastRetryTime is updated through OnRetrying() on every reflector retry attempt.
func (h *subscriptionEventHandler) monitorErrorTimeout() {
	errorTimeout := h.manager.lifecycleConfig.Subscription.ErrorTimeout         // default: 90s
	maxErrorDuration := h.manager.lifecycleConfig.Subscription.MaxErrorDuration // default: 3m
	checkInterval := 5 * time.Second

	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			snapshot, active := h.errorTimeoutState()
			if !active {
				return
			}
			reason := timeoutReason(snapshot, errorTimeout, maxErrorDuration)
			if reason == "" {
				continue
			}
			h.closeTimedOutSubscription(snapshot, reason)
			return

		case <-h.subscription.ctx.Done():
			return
		}
	}
}

type errorTimeoutState struct {
	sinceLastRetry time.Duration
	totalDuration  time.Duration
	lastCause      error
}

func (h *subscriptionEventHandler) errorTimeoutState() (errorTimeoutState, bool) {
	h.errorMutex.RLock()
	defer h.errorMutex.RUnlock()
	if h.errorStartTime.IsZero() {
		return errorTimeoutState{}, false
	}
	return errorTimeoutState{
		sinceLastRetry: time.Since(h.lastRetryTime),
		totalDuration:  time.Since(h.errorStartTime),
		lastCause:      h.lastErrorCause,
	}, true
}

func timeoutReason(state errorTimeoutState, slidingTimeout, maxDuration time.Duration) string {
	if maxDuration > 0 && state.totalDuration >= maxDuration {
		return "max error duration exceeded"
	}
	if state.sinceLastRetry >= slidingTimeout {
		return "no retry activity"
	}
	return ""
}

func (h *subscriptionEventHandler) closeTimedOutSubscription(state errorTimeoutState, reason string) {
	h.actMu.Lock()
	defer h.actMu.Unlock()
	if h.retired.Load() { // the subscription moved to another source meanwhile
		return
	}
	h.manager.logger.TypedError(logpkg.LogTypeSubscription,
		fmt.Sprintf("Subscription %s: closing due to %s (total: %v, since last retry: %v)",
			h.subscription.GetSubscriptionID(), reason,
			state.totalDuration.Round(100*time.Millisecond),
			state.sinceLastRetry.Round(100*time.Millisecond)))
	finalErr := h.timeoutError(state, reason)
	if err := h.manager.sendErrorEvent(h.subscription, finalErr); err != nil {
		h.manager.logger.TypedError(logpkg.LogTypeSubscription,
			fmt.Sprintf("Failed to send final ERROR event: %v", err))
	}
	h.subscription.cancel()
	h.subscription.CloseEventChannel()
	h.manager.logger.TypedInfo(logpkg.LogTypeSubscription,
		fmt.Sprintf("Subscription %s: event channel closed, stream will terminate",
			h.subscription.GetSubscriptionID()))
}

func (h *subscriptionEventHandler) timeoutError(state errorTimeoutState, reason string) error {
	if state.lastCause != nil {
		code, _ := h.manager.classifyError(state.lastCause)
		if code == scoutv1.ErrorInfo_PERMISSION_DENIED {
			return fmt.Errorf("permission denied for %v, %s (timeout reached): %w",
				state.totalDuration.Round(100*time.Millisecond), reason, state.lastCause)
		}
	}
	return fmt.Errorf("cluster unavailable for %v, %s (timeout reached)",
		state.totalDuration.Round(100*time.Millisecond), reason)
}
