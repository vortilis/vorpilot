// Package subscription - SubscriptionManager degradation/restoration handling
//
// Contains:
// - registerLifecycleCallbacks() - registers degradation/restoration callbacks
// - unregisterLifecycleCallbacks() - removes the callbacks on Unsubscribe
// - onMetricsRestoredForSubscription() - handles restoration for one subscription
// - sendMetricsDegradedEvent() - sends a METRICS_DEGRADED event
// - sendMetricsRestoredEvent() - sends a METRICS_RESTORED event
// - clearMetricsState() - clears lastSentMetrics for a subscription
// - filterMetricsForSubscription() - filters pod metrics by subscription
//
// Degradation/Restoration flow
package subscription

import (
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// LIFECYCLE CALLBACKS REGISTRATION
// ============================================================================

// registerLifecycleCallbacks registers degradation/restoration callbacks in the PollerEntry.
//
// Called when a pods subscription is created (if pollerEntry != nil).
// The callbacks are called on:
// - Degradation: the metrics-server API is lost → broadcast METRICS_DEGRADED
// - Restoration: the metrics-server API is back → broadcast METRICS_RESTORED + bulk METRICS_UPDATE
//
// Thread-safe: may be called from the Subscribe() goroutine
func (sm *SubscriptionManager) registerLifecycleCallbacks(subscription *Subscription) {
	if subscription.pollerEntry == nil {
		sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"subscription_id": subscription.GetSubscriptionID(),
		}).Debug("Skipping lifecycle callbacks registration - pollerEntry is nil")
		return
	}

	// Register the degradation callback
	degradationCB := func(clusterID string) {
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.GetSubscriptionID(),
			"cluster":         clusterID,
		}).Info("Metrics degradation detected - broadcasting METRICS_DEGRADED")

		// Send METRICS_DEGRADED for this subscription only
		if err := sm.sendMetricsDegradedEvent(subscription); err != nil {
			sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"subscription_id": subscription.GetSubscriptionID(),
				"error":           err.Error(),
			}).Warn("Failed to send METRICS_DEGRADED event")
			return
		}

		// Clear the detector state
		sm.clearMetricsState(subscription)
	}

	// Register the restoration callback
	restorationCB := func(clusterID string, podMetrics []*metricsv1beta1.PodMetrics) {
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.GetSubscriptionID(),
			"cluster":         clusterID,
			"podMetricsCount": len(podMetrics),
		}).Info("Metrics restoration detected - sending METRICS_RESTORED + bulk METRICS_UPDATE")

		// Handle the restoration for this subscription
		// Send METRICS_RESTORED + bulk METRICS_UPDATE
		if len(podMetrics) > 0 {
			sm.onMetricsRestoredForSubscription(subscription, podMetrics)
		}
	}

	// Register the callbacks in the PollerEntry
	subscription.degradationCallbackID = subscription.pollerEntry.RegisterDegradationCallback(degradationCB)
	subscription.restorationCallbackID = subscription.pollerEntry.RegisterRestorationCallback(restorationCB)

	sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"subscription_id":       subscription.GetSubscriptionID(),
		"degradationCallbackID": subscription.degradationCallbackID,
		"restorationCallbackID": subscription.restorationCallbackID,
		"cluster":               subscription.GetClusterName(),
	}).Debug("Registered lifecycle callbacks for subscription")
}

// unregisterLifecycleCallbacks removes the degradation/restoration callbacks from the PollerEntry.
//
// Called on Unsubscribe.
// It clears the registered callbacks to avoid memory leaks.
//
// Thread-safe: may be called from the Unsubscribe() goroutine
func (sm *SubscriptionManager) unregisterLifecycleCallbacks(subscription *Subscription) {
	if subscription.pollerEntry == nil {
		return
	}

	// Unregister degradation callback
	if subscription.degradationCallbackID != "" {
		subscription.pollerEntry.UnregisterDegradationCallback(subscription.degradationCallbackID)
	}

	// Unregister restoration callback
	if subscription.restorationCallbackID != "" {
		subscription.pollerEntry.UnregisterRestorationCallback(subscription.restorationCallbackID)
	}

	sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"subscription_id":       subscription.GetSubscriptionID(),
		"degradationCallbackID": subscription.degradationCallbackID,
		"restorationCallbackID": subscription.restorationCallbackID,
		"cluster":               subscription.GetClusterName(),
	}).Debug("Unregistered lifecycle callbacks for subscription")
}

// onMetricsRestoredForSubscription handles metrics restoration for one subscription.
//
// Called from the restoration callback.
// Workflow:
// 1. Send the METRICS_RESTORED control event
// 2. Batch send METRICS_UPDATE for pods with metrics (filtered by subscription)
// 3. Update lastSentMetrics for each pod sent
//
// Thread-safe.
func (sm *SubscriptionManager) onMetricsRestoredForSubscription(
	subscription *Subscription,
	podMetrics []*metricsv1beta1.PodMetrics,
) {
	if len(podMetrics) == 0 {
		sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"subscription_id": subscription.GetSubscriptionID(),
		}).Debug("No pod metrics to restore for subscription")
		return
	}

	// 1. Send the METRICS_RESTORED control event
	if err := sm.sendMetricsRestoredEvent(subscription); err != nil {
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.GetSubscriptionID(),
			"error":           err.Error(),
		}).Warn("Failed to send METRICS_RESTORED event")
		return
	}

	// 2. Filter the metrics by the subscription (namespace, labels)
	filteredMetrics := sm.filterMetricsForSubscription(subscription, podMetrics)

	if len(filteredMetrics) == 0 {
		sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"subscription_id": subscription.GetSubscriptionID(),
		}).Debug("No matching pod metrics after filtering")
		return
	}

	// 3. Build batch of all filtered pods and send as a single gRPC message
	batch := make([]*pbv1.BatchPodMetrics, 0, len(filteredMetrics))
	for _, podMetric := range filteredMetrics {
		batch = append(batch, podMetricsToBatchEntry(podMetric))
	}

	// Send single batched METRICS_UPDATE (synchronous via sendWithTimeout, preserving
	// ordering after sendMetricsRestoredEvent which is also synchronous)
	if err := sm.sendBatchMetricsUpdateEvent(subscription, batch); err != nil {
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.GetSubscriptionID(),
			"batch_size":      len(batch),
			"error":           err.Error(),
		}).Warn("Failed to send batch METRICS_UPDATE during restoration")

		// On timeout, cancel subscription (consistent with handleMetricsPolled)
		if errors.Is(err, ErrSendTimeout) {
			sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"subscription_id": subscription.GetSubscriptionID(),
			}).Warn("Stream send timed out during restoration, cancelling subscription")
			subscription.cancel()
		}
		return
	}

	// Record the send in the detector for each pod (establish the baseline on restoration)
	// This is one of 3 places where the baseline is set:
	// 1. PodEnricher.Enrich() — on bulk sync/ADDED/MODIFIED with metrics
	// 2. handleMetricsPolled() — after a successful batch METRICS_UPDATE send
	// 3. Here (onMetricsRestoredForSubscription) — on METRICS_RESTORED
	//
	// IMPORTANT: use namespace/name as the key (consistent with handleMetricsPolled)
	if subscription.metricsChangeDetector != nil {
		for _, podMetric := range filteredMetrics {
			podKey := podMetric.Namespace + "/" + podMetric.Name
			subscription.metricsChangeDetector.RecordSent(podKey, podMetric)
		}
	}

	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.GetSubscriptionID(),
		"batch_size":      len(batch),
		"total_metrics":   len(filteredMetrics),
	}).Info("Completed batch METRICS_UPDATE for subscription restoration")
}

// ============================================================================
// METRICS DEGRADATION HANDLING
// ============================================================================

// sendMetricsDegradedEvent sends a METRICS_DEGRADED event through the eventChannel.
//
// The METRICS_DEGRADED event contains:
// - event_type = METRICS_DEGRADED
// - object = NULL
// - usage_metrics = NULL
// - timestamp = the current time
//
// Semantics: "all previously received usage metrics are NO LONGER valid".
// The client must invalidate all cached metrics.
//
// Routes through eventChannel → HybridBuffer for backpressure.
// Stats are updated in processSubscriptionEvent after successful send.
func (sm *SubscriptionManager) sendMetricsDegradedEvent(subscription *Subscription) error {
	// Create a ResourceUpdate with event_type = METRICS_DEGRADED
	update := &pbv1.ResourceUpdate{
		EventType: pbv1.ResourceUpdate_METRICS_DEGRADED,
		Timestamp: timestamppb.Now(),

		// object = NULL (no data is sent)
		Object: nil,

		// usage_metrics = NULL (metrics are unavailable)
		UsageMetrics: nil,

		// Metadata that identifies the subscription
		Metadata: &pbv1.SubscriptionMetadata{
			SubscriptionId: subscription.GetSubscriptionID(),
			ClusterId:      subscription.GetClusterName(),
			ResourceType:   subscription.GetResourceType(),
			Namespace:      subscription.GetNamespace(),
		},
	}

	// Route through eventChannel (for backpressure)
	event := ResourceEvent{
		Type:           "METRICS_DEGRADED",
		Timestamp:      time.Now(),
		PrebuiltUpdate: update,
	}
	subscription.TrySendEvent(event)

	// TrySendEvent is non-blocking and may drop events under backpressure.
	// This is acceptable for control events - the client will eventually
	// receive METRICS_UPDATE events which imply restoration anyway.
	return nil
}

// clearMetricsState clears the MetricsChangeDetector state of a subscription.
//
// Called on:
// - METRICS_DEGRADED broadcast
// - Unsubscribe
//
// It clears the lastSentMetrics map, so that when metrics are restored
// all of them are sent as "new"
func (sm *SubscriptionManager) clearMetricsState(subscription *Subscription) {
	detector := subscription.metricsChangeDetector
	if detector == nil {
		return
	}

	// Clear the state through the detector's Clear() method
	detector.Clear()

	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.GetSubscriptionID(),
	}).Debug("Cleared metrics detector state for subscription")
}

// ============================================================================
// METRICS RESTORATION HANDLING
// ============================================================================

// sendMetricsRestoredEvent sends a METRICS_RESTORED control event through the eventChannel.
//
// The METRICS_RESTORED event contains:
// - event_type = METRICS_RESTORED
// - object = NULL
// - usage_metrics = NULL
//
// Semantics: "metrics are available, METRICS_UPDATE for all pods follows"
//
// Sends directly via sendWithTimeout (synchronous) to ensure ordering with
// subsequent METRICS_UPDATE events which are also sent directly.
//
// Previously used TrySendEvent (async) but this caused race conditions where
// METRICS_UPDATE events arrived before METRICS_RESTORED.
func (sm *SubscriptionManager) sendMetricsRestoredEvent(subscription *Subscription) error {
	// Create a ResourceUpdate with event_type = METRICS_RESTORED
	update := &pbv1.ResourceUpdate{
		EventType: pbv1.ResourceUpdate_METRICS_RESTORED,
		Timestamp: timestamppb.Now(),

		// object = NULL
		Object: nil,

		// usage_metrics = NULL
		UsageMetrics: nil,

		// Metadata
		Metadata: &pbv1.SubscriptionMetadata{
			SubscriptionId: subscription.GetSubscriptionID(),
			ClusterId:      subscription.GetClusterName(),
			ResourceType:   subscription.GetResourceType(),
			Namespace:      subscription.GetNamespace(),
		},
	}

	// Send directly (synchronous) to preserve ordering with METRICS_UPDATE events
	if err := sm.sendWithTimeout(subscription.ctx, subscription, update, sm.lifecycleConfig.Subscription.StreamSendTimeout); err != nil {
		return fmt.Errorf("failed to send METRICS_RESTORED: %w", err)
	}

	// Update stats
	subscription.GetStats().IncrementEventsSent()

	return nil
}

// filterMetricsForSubscription filters pod metrics by the subscription's filters.
//
// Applies:
// - the namespace filter (if set)
// - the subscription's own cache: only pods its informer listed
// - the label selector (if set)
// - the field selector (if set)
//
// Returns: the filtered list of PodMetrics
func (sm *SubscriptionManager) filterMetricsForSubscription(
	subscription *Subscription,
	podMetrics []*metricsv1beta1.PodMetrics,
) []*metricsv1beta1.PodMetrics {
	filtered := make([]*metricsv1beta1.PodMetrics, 0, len(podMetrics))

	namespace := subscription.GetNamespace()

	for _, podMetric := range podMetrics {
		// Filter by namespace (if set for the subscription)
		if namespace != "" && podMetric.Namespace != namespace {
			continue
		}
		// metrics-server is read with Scout's credential and
		// reports every pod — only pods this subscription's own informer
		// listed, as in handleMetricsPolled.
		if !subscription.cacheHolds(podMetric.Namespace + "/" + podMetric.Name) {
			continue
		}

		// TODO: apply the label selector and field selector if needed
		// For now only the namespace is checked

		filtered = append(filtered, podMetric)
	}

	return filtered
}
