// Package subscription - SubscriptionManager metrics operations
//
// Contains:
// - registerMetricsCallback() - registers a callback for metrics updates
// - unregisterMetricsCallback() - removes the callback
// - handleMetricsPolled() - handles updated metrics (batch collection)
// - sendBatchMetricsUpdateEvent() - sends a batched METRICS_UPDATE event
//
// Refactoring 2025-10-11: extracted from manager.go
// 2026-01-28: added sendWithTimeout support
// 2026-04-10: batch METRICS_UPDATE into a single gRPC message (~150x reduction)
package subscription

import (
	"errors"
	"fmt"

	"google.golang.org/protobuf/types/known/timestamppb"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// METRICS CHANGE DETECTION & METRICS_UPDATE EVENTS
// ============================================================================

// registerMetricsCallback registers a callback in the PollerEntry to receive metrics updates.
// Called when a subscription is created (if enricher != nil).
//
// The callback is called after every successful poll with the full list of PodMetrics.
// In the callback we check each pod through the MetricsChangeDetector and generate METRICS_UPDATE events.
//
// Thread-safe: may be called from the Subscribe() goroutine
func (sm *SubscriptionManager) registerMetricsCallback(subscription *Subscription) error {
	if subscription.pollerEntry == nil || subscription.metricsChangeDetector == nil {
		return fmt.Errorf("pollerEntry or metricsChangeDetector is nil")
	}

	// Create the callback that is called after every poll
	callback := func(podMetrics []*metricsv1beta1.PodMetrics, nodeMetrics []*metricsv1beta1.NodeMetrics) {
		// Handle the metrics update for the subscription
		sm.handleMetricsPolled(subscription, podMetrics)
	}

	// Register the callback in the PollerEntry
	callbackID := subscription.pollerEntry.RegisterCallback(callback)
	subscription.metricsCallbackID = callbackID

	sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"subscription_id": subscription.GetSubscriptionID(),
		"callback_id":     callbackID,
		"cluster":         subscription.GetClusterName(),
	}).Debug("Registered metrics update callback for subscription")

	return nil
}

// unregisterMetricsCallback removes the callback from the PollerEntry.
// Called on Unsubscribe.
//
// Thread-safe: may be called from the Unsubscribe() goroutine
func (sm *SubscriptionManager) unregisterMetricsCallback(subscription *Subscription) {
	if subscription.pollerEntry == nil || subscription.metricsCallbackID == "" {
		return
	}

	subscription.pollerEntry.UnregisterCallback(subscription.metricsCallbackID)

	sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"subscription_id": subscription.GetSubscriptionID(),
		"callback_id":     subscription.metricsCallbackID,
		"cluster":         subscription.GetClusterName(),
	}).Debug("Unregistered metrics update callback for subscription")
}

// handleMetricsPolled handles a metrics update after a poll.
//
// For each pod in podMetrics:
// 1. Check through the MetricsChangeDetector whether a METRICS_UPDATE must be sent
// 2. If so, generate and send a METRICS_UPDATE event
// 3. Update the detector state through RecordSent
//
// Called from the registered callback in the poller goroutine.
// Thread-safe: uses a mutex to access the subscription state.
func (sm *SubscriptionManager) handleMetricsPolled(
	subscription *Subscription,
	podMetrics []*metricsv1beta1.PodMetrics,
) {
	// Skip METRICS_UPDATE during bulk sync phase.
	// During bulk sync, pods are sent with enriched metrics via PodEnricher.Enrich()
	// which also sets baseline in MetricsChangeDetector via RecordSent().
	// After bulk sync ends, the first poll will:
	// - See baseline exists (if enrichment succeeded) → no duplicate METRICS_UPDATE
	// - See no baseline (if metrics were unavailable) → send METRICS_UPDATE correctly
	if subscription.bulkSyncPhase.Load() {
		return
	}

	// Check that the subscription is still active
	if subscription.ctx.Err() != nil {
		return // The subscription is already cancelled
	}

	// Check that this is a pods subscription
	if subscription.GetResourceType() != "pods" {
		return
	}

	detector := subscription.metricsChangeDetector
	if detector == nil {
		return
	}

	// Filter pods by the subscription namespace (if set)
	namespace := subscription.GetNamespace()

	// Pre-allocate batch and parallel originals slices
	// Avoids repeated slice growth with 150+ pods per poll cycle
	batch := make([]*pbv1.BatchPodMetrics, 0, len(podMetrics))
	originals := make([]*metricsv1beta1.PodMetrics, 0, len(podMetrics))

	for _, podMetric := range podMetrics {
		// Skip if the namespace does not match (for namespace-scoped subscriptions)
		if namespace != "" && podMetric.Namespace != namespace {
			continue
		}

		// IMPORTANT: use namespace/name as the key, NOT the UID!
		// The metrics-server API does NOT fill UID in PodMetrics, only Name and Namespace.
		// With UID, all pods would get the same empty key "".
		podKey := podMetric.Namespace + "/" + podMetric.Name

		// metrics-server is read with Scout's credential and reports
		// every pod; the subscriber gets metrics only for pods its own informer
		// listed — no names or usage of pods it may not see.
		if !subscription.cacheHolds(podKey) {
			continue
		}

		// Check whether a METRICS_UPDATE must be sent. The check only reads the
		// baseline: a pod without one is sent, and RecordSent below sets it.
		shouldSend := detector.CheckAndEstablishBaseline(podKey, podMetric)
		if !shouldSend {
			continue
		}

		// Collect into batch instead of sending per-pod
		batch = append(batch, podMetricsToBatchEntry(podMetric))
		originals = append(originals, podMetric)
	}

	// Send single batched METRICS_UPDATE for all changed pods
	if len(batch) == 0 {
		return
	}

	if err := sm.sendBatchMetricsUpdateEvent(subscription, batch); err != nil {
		sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"subscription_id": subscription.GetSubscriptionID(),
			"batch_size":      len(batch),
			"error":           err.Error(),
		}).Warn("Failed to send batch METRICS_UPDATE event")

		// On timeout, subscription will be force-closed - stop processing
		if errors.Is(err, ErrSendTimeout) {
			sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"subscription_id": subscription.GetSubscriptionID(),
			}).Warn("Stream send timed out, stopping metrics processing")
			subscription.cancel()
		}
		return
	}

	// Record the send in the detector for each pod (establish/update the baseline)
	// This is one of 3 places where the baseline is set:
	// 1. PodEnricher.Enrich() — on bulk sync/ADDED/MODIFIED with metrics
	// 2. Here (handleMetricsPolled) — after a successful batch METRICS_UPDATE send
	// 3. onMetricsRestoredForSubscription() — on METRICS_RESTORED
	for i, original := range originals {
		podKey := original.Namespace + "/" + original.Name
		detector.RecordSent(podKey, original)

		sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"subscription_id": subscription.GetSubscriptionID(),
			"pod_key":         podKey,
			"batch_index":     i,
		}).Debug("Recorded baseline for pod in batch METRICS_UPDATE")
	}

	sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"subscription_id": subscription.GetSubscriptionID(),
		"batch_size":      len(batch),
	}).Debug("Sent batch METRICS_UPDATE event")
}

// sendBatchMetricsUpdateEvent sends a single METRICS_UPDATE message containing
// metrics for multiple pods. Replaces per-pod sendMetricsUpdateEvent calls
// to reduce gRPC message count (~150x reduction per poll cycle).
//
// Thread-safe: uses sendWithTimeout() for mutex-protected stream send.
func (sm *SubscriptionManager) sendBatchMetricsUpdateEvent(
	subscription *Subscription,
	batch []*pbv1.BatchPodMetrics,
) error {
	update := &pbv1.ResourceUpdate{
		EventType: pbv1.ResourceUpdate_METRICS_UPDATE,
		Timestamp: timestamppb.Now(),

		// object = NULL (no full pod spec for metrics-only updates)
		Object: nil,

		// Batched pod metrics
		BatchMetrics: batch,

		// Metadata
		Metadata: &pbv1.SubscriptionMetadata{
			SubscriptionId: subscription.GetSubscriptionID(),
			ClusterId:      subscription.GetClusterName(),
			ResourceType:   subscription.GetResourceType(),
			Namespace:      subscription.GetNamespace(),
			SequenceNumber: subscription.GetStats().GetSequenceNumber(),
		},
	}

	// Send via sendWithTimeout (reuse existing, DRY)
	if err := sm.sendWithTimeout(subscription.ctx, subscription, update, sm.lifecycleConfig.Subscription.StreamSendTimeout); err != nil {
		return fmt.Errorf("failed to send batch METRICS_UPDATE to stream: %w", err)
	}

	// Increment stats once for the entire batch (not per pod)
	subscription.GetStats().IncrementEventsSent()

	return nil
}
