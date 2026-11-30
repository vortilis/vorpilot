// Package subscription - SubscriptionManager streaming operations
//
// Contains:
// - BroadcastEvent() - routes events to all subscriptions
// - sendEventToStream() - sends an event to the gRPC stream
// - sendWithTimeout() - timeout-protected wrapper for stream sends
// - processSubscriptionEvent() - handles an event for a subscription
// - applySubscriptionFilters() - applies the filters
// - isSubscriptionRelevant() - checks whether an event is relevant to a subscription
//
// Enrichment and statistics moved to manager_enrichment.go
//
// Refactoring 2025-10-11: extracted from manager.go
// 2026-01-28: added sendWithTimeout for stream send timeout protection
package subscription

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ErrSendTimeout is returned when stream.SendMsg() doesn't complete within timeout.
// Use errors.Is(err, ErrSendTimeout) to check for timeout errors.
var ErrSendTimeout = errors.New("send timeout")

// dropWarnRateLimitMs — max 1 warn log per this interval per subscription.
// Used in BroadcastEvent and sendEventToSubscription for rate-limited drop logging.
// Not parameterized via ENV: this is a logging rate limit, not behavioral timeout.
const dropWarnRateLimitMs = 10_000

// sendWithTimeout wraps SafeSendMsg() with timeout and context awareness.
// If the send doesn't complete within timeout, returns ErrSendTimeout and the caller
// should force-close the subscription.
//
// IMPORTANT: This spawns a goroutine per send. If timeout fires but SendMsg
// eventually completes, the goroutine will exit normally (no leak) because:
// 1. done channel is buffered (size=1)
// 2. Caller calls subscription.cancel() → stream closes → SendMsg returns error
//
// Thread-safe: Uses subscription.SafeSendMsg() for mutex protection.
//
// Parameters:
//   - ctx: subscription context (for cancellation)
//   - subscription: target subscription
//   - msg: message to send (any type accepted by gRPC SendMsg)
//   - timeout: max wait time (0 = no timeout, send directly)
//
// Returns error if: send failed, context cancelled, or timeout exceeded.
func (sm *SubscriptionManager) sendWithTimeout(
	ctx context.Context,
	subscription *Subscription,
	msg any,
	timeout time.Duration,
) error {
	// Fast path: if timeout disabled, send directly
	if timeout <= 0 {
		if err := subscription.SafeSendMsg(msg); err != nil {
			return err
		}
		// Rate limiting even without timeout
		if interval := sm.lifecycleConfig.Subscription.StreamSendInterval; interval > 0 {
			time.Sleep(interval)
		}
		return nil
	}

	done := make(chan error, 1)
	go func() {
		done <- subscription.SafeSendMsg(msg)
	}()

	// Use NewTimer instead of time.After to avoid timer leak on early return
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case err := <-done:
		if err != nil {
			return err
		}
		// Rate limiting after successful send
		if interval := sm.lifecycleConfig.Subscription.StreamSendInterval; interval > 0 {
			time.Sleep(interval)
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("send cancelled: %w", ctx.Err())
	case <-timer.C:
		return fmt.Errorf("%w: after %v (client likely stopped reading)", ErrSendTimeout, timeout)
	}
}

// ============================================================================
// BROADCAST & EVENT ROUTING
// ============================================================================

// BroadcastEvent routes an event to all matching subscriptions.
func (sm *SubscriptionManager) BroadcastEvent(clusterName, resourceType, namespace string, event ResourceEvent) error {
	if sm.ctx.Err() != nil {
		return fmt.Errorf("subscription manager is stopped")
	}

	// Get all subscriptions and keep the relevant ones
	sm.mutex.RLock()
	relevantSubscriptions := make([]*Subscription, 0)

	for _, subscription := range sm.subscriptions {
		if sm.isSubscriptionRelevant(subscription, clusterName, resourceType, namespace) {
			relevantSubscriptions = append(relevantSubscriptions, subscription)
		}
	}
	sm.mutex.RUnlock()

	// Send the event to each relevant subscription
	for _, subscription := range relevantSubscriptions {
		if sm.ctx.Err() != nil {
			return fmt.Errorf("subscription manager stopped during broadcast")
		}
		if !subscription.TrySendEvent(event) {
			subscription.GetStats().IncrementEventsDropped()
			// Rate-limited warn: max 1 log per 10s per subscription
			now := time.Now().UnixMilli()
			if last := subscription.lastDropWarnTime.Load(); now-last > dropWarnRateLimitMs {
				if subscription.lastDropWarnTime.CompareAndSwap(last, now) {
					sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
						"subscription_id": subscription.GetSubscriptionID(),
						"event_type":      event.Type,
						"events_dropped":  subscription.GetStats().GetEventsDropped(),
					}).Warn("Event dropped: buffer full (rate-limited log)")
				}
			}
		}
	}

	return nil
}

// isSubscriptionRelevant reports whether an event is relevant to the subscription.
func (sm *SubscriptionManager) isSubscriptionRelevant(subscription *Subscription, clusterName, resourceType, namespace string) bool {
	// Check the cluster
	if subscription.clusterName != clusterName {
		return false
	}

	// Check the resource type
	if subscription.resourceType != resourceType {
		return false
	}

	// Check the namespace (an empty namespace means cluster-scoped)
	if subscription.namespace != "" && subscription.namespace != namespace {
		return false
	}

	// Check the subscription status (only live subscriptions get events)
	status := subscription.GetStatus()
	return status != DISCONNECTED
}

// ============================================================================
// EVENT PROCESSING
// ============================================================================

// processSubscriptionEvent handles an event for one subscription.
func (sm *SubscriptionManager) processSubscriptionEvent(subscription *Subscription, event ResourceEvent) {
	// Control events: METRICS_DEGRADED/RESTORED have PrebuiltUpdate
	// They bypass normal filtering and are sent directly via sendWithTimeout
	if event.Type == "METRICS_DEGRADED" || event.Type == "METRICS_RESTORED" {
		sm.sendMetricsControlEvent(subscription, event)
		return
	}
	// A repair or bulk sync already sent a newer version, or the
	// event is from a source the subscription has left.
	// The source check first: an ADDED from a source the subscription left
	// must not take the pendingAdded mark of the current one.
	if staleSourceEvent(subscription, event) || sm.supersededQueuedEvent(subscription, event) {
		return
	}

	// Filter-exit synthesis — may transform event.Type
	// (MODIFIED→DELETED on filter exit, MODIFIED→ADDED on filter entry).
	// Same helper as live OnUpdate (manager_event_handler.go) and bulk
	// processChunk (manager_bulk.go) — single dispatch path.
	//
	// CRITICAL: skip when TransitionApplied is already set
	// by an upstream enqueue site (live OnUpdate, bulk processChunk,
	// HybridBuffer push). A second call would (a) DROP synthetic
	// DELETED events because sentObjects was mutated post-TrySendEvent at the
	// enqueue site (wasSent flips to false → matchedBefore=false →
	// !matchedBefore && !matchesNow drop branch), and (b) cost a redundant
	// filter eval per live event. Events from BroadcastEvent / enricher updates
	// (manager_endpoint_updates.go, manager_*_metrics_updates.go) leave
	// TransitionApplied=false and still go through the helper here as a safety
	// net for filter correctness.
	if !event.TransitionApplied {
		uidForTransition, _ := sm.extractUIDAndRV(event.Object)
		transformed, send := sm.applyMatchTransition(subscription, uidForTransition, event)
		if !send {
			return
		}
		event = transformed
	}

	// Send the event to the gRPC stream
	if err := sm.sendEventToStream(subscription, event); err != nil {
		// Increment the error counter
		subscription.GetStats().IncrementErrorsCount()
		// sentObjects is written when the event is queued: the repair sends
		// ADDED/MODIFIED again. For DELETED the row is already removed, and the
		// repair cannot restore such a loss — but a send error usually is the end of the stream.
		uid, _ := sm.extractUIDAndRV(event.Object)
		recordDrop(subscription, dropPathSendError, uid)

		// Check for timeout - force close subscription
		if errors.Is(err, ErrSendTimeout) {
			sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"subscription_id": subscription.GetSubscriptionID(),
				"error":           err.Error(),
			}).Warn("Stream send timed out, force-closing subscription")
			subscription.cancel()
		}
		return
	}

	// Increment the sent events counter
	subscription.GetStats().IncrementEventsSent()

	// Update the last activity time
	subscription.SetStatus(subscription.GetStatus()) // This updates lastActivity
}

func (sm *SubscriptionManager) sendMetricsControlEvent(
	subscription *Subscription,
	event ResourceEvent,
) {
	if event.PrebuiltUpdate == nil {
		return
	}
	err := sm.sendWithTimeout(
		subscription.ctx, subscription, event.PrebuiltUpdate,
		sm.lifecycleConfig.Subscription.StreamSendTimeout,
	)
	if err == nil {
		subscription.GetStats().IncrementEventsSent()
		return
	}
	subscription.GetStats().IncrementErrorsCount()
	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.GetSubscriptionID(),
		"event_type":      event.Type, "error": err.Error(),
	}).Warn("Failed to send control event")
	if errors.Is(err, ErrSendTimeout) {
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.GetSubscriptionID(),
		}).Warn("Stream send timed out, force-closing subscription")
		subscription.cancel()
	}
}

// ============================================================================
// STREAM OPERATIONS
// ============================================================================

// sendEventToStream sends an event to the gRPC stream.
func (sm *SubscriptionManager) sendEventToStream(subscription *Subscription, event ResourceEvent) error {
	if subscription.ctx.Err() != nil {
		return fmt.Errorf("subscription context cancelled")
	}
	// A stored compact object must have been decoded before the stream
	// (decodedForSend): failing the send marks it for repair, where
	// it would otherwise go out as a row without identity or cells.
	if informer.IsStored(event.Object) {
		return fmt.Errorf("stored object %T reached the stream undecoded", event.Object)
	}
	includeTableCells := subscription.GetIncludeTableCells()
	includeObject := subscription.GetIncludeObject()
	shouldIncludeObject := !includeTableCells || includeObject
	objectStruct, err := sm.streamObject(event, shouldIncludeObject)
	if err != nil {
		return err
	}
	eventType, err := streamEventType(event.Type)
	if err != nil {
		return err
	}
	objectMap := sm.objectToMap(event.Object)
	resourceName, resourceNamespace, resourceUID := sm.extractResourceIdentity(objectMap)
	update := sm.newResourceUpdate(
		subscription, event, eventType, objectStruct,
		resourceName, resourceNamespace, resourceUID,
	)
	if subscription.enricher != nil {
		subscription.enricher.Enrich(update)
	}
	if includeTableCells {
		sm.populateTableCells(subscription, update, objectMap, includeObject)
	}
	if err := sm.sendWithTimeout(
		subscription.ctx, subscription, update, sm.lifecycleConfig.Subscription.StreamSendTimeout,
	); err != nil {
		return fmt.Errorf("failed to send message to stream: %w", err)
	}
	return nil
}

func (sm *SubscriptionManager) streamObject(
	event ResourceEvent,
	include bool,
) (*structpb.Struct, error) {
	if event.Type == "BULK_SYNC_START" || event.Type == "BULK_SYNC_END" || !include {
		return nil, nil
	}
	object, err := sm.convertObjectToStruct(event.Object)
	if err != nil {
		return nil, fmt.Errorf("failed to convert object to struct: %w", err)
	}
	return object, nil
}

func streamEventType(eventType string) (pbv1.ResourceUpdate_EventType, error) {
	switch eventType {
	case "ADDED":
		return pbv1.ResourceUpdate_ADDED, nil
	case "MODIFIED":
		return pbv1.ResourceUpdate_MODIFIED, nil
	case "DELETED":
		return pbv1.ResourceUpdate_DELETED, nil
	case "BULK_SYNC_START":
		return pbv1.ResourceUpdate_BULK_SYNC_START, nil
	case "BULK_SYNC_END":
		return pbv1.ResourceUpdate_BULK_SYNC_END, nil
	case "METRICS_UPDATE":
		return pbv1.ResourceUpdate_METRICS_UPDATE, nil
	default:
		return 0, fmt.Errorf("unknown event type: %s", eventType)
	}
}

func (sm *SubscriptionManager) newResourceUpdate(
	subscription *Subscription,
	event ResourceEvent,
	eventType pbv1.ResourceUpdate_EventType,
	object *structpb.Struct,
	resourceName, resourceNamespace, resourceUID string,
) *pbv1.ResourceUpdate {
	var bulkSyncInfo *pbv1.BulkSyncInfo
	if event.IsBulk {
		bulkSyncInfo = &pbv1.BulkSyncInfo{}
	}
	return &pbv1.ResourceUpdate{
		EventType: eventType, Object: object, Timestamp: timestamppb.Now(),
		ResourceName: resourceName, ResourceNamespace: resourceNamespace, ResourceUid: resourceUID,
		Metadata: &pbv1.SubscriptionMetadata{
			SubscriptionId: subscription.subscriptionID, ClusterId: subscription.clusterName,
			ResourceType: subscription.resourceType, Namespace: subscription.namespace,
			Status: sm.convertStatusToProto(subscription.GetStatus()),
		},
		BulkSyncInfo: bulkSyncInfo,
	}
}

func (sm *SubscriptionManager) populateTableCells(
	subscription *Subscription,
	update *pbv1.ResourceUpdate,
	object map[string]any,
	includeObject bool,
) {
	extractor := subscription.GetCellExtractor()
	if extractor == nil || object == nil {
		return
	}
	if update.UsageMetrics != nil {
		object["_scout_metrics"] = map[string]any{
			"cpu": update.UsageMetrics.CpuTotal, "memory": update.UsageMetrics.MemoryTotal,
		}
	}
	result := extractor.Extract(object)
	update.Cells = result.Cells
	update.CustomResources = result.CustomResources
	if !includeObject && len(result.StructuredData) > 0 {
		data := sm.enrichTableStructuredData(subscription, result.StructuredData, update)
		sm.serializeStructuredData(subscription, update, data)
	}
	if !includeObject && !result.CreationTimestamp.IsZero() {
		update.CreationTimestamp = timestamppb.New(result.CreationTimestamp)
	}
}

func (sm *SubscriptionManager) enrichTableStructuredData(
	subscription *Subscription,
	data map[string]any,
	update *pbv1.ResourceUpdate,
) map[string]any {
	switch {
	case subscription.hasEndpointEnricher && subscription.resourceType == "services" && sm.endpointEnricher != nil:
		data = sm.enrichServiceStructuredData(
			subscription, data, update.ResourceName, update.ResourceNamespace,
		)
	case subscription.hasNodeMetricsEnricher && subscription.resourceType == "nodes" && sm.nodeMetricsEnricher != nil:
		data = sm.enrichNodeStructuredData(subscription, data, update.ResourceName)
	case subscription.hasNamespaceMetricsEnricher && subscription.resourceType == "namespaces" && sm.namespaceMetricsEnricher != nil:
		data = sm.enrichNamespaceStructuredData(subscription, data, update.ResourceName)
	}
	if subscription.hasWorkloadMetricsEnricher && sm.workloadMetricsEnricher != nil &&
		workloadResourceTypes[subscription.resourceType] {
		data = sm.enrichWorkloadStructuredData(
			subscription, data, update.ResourceName, update.ResourceNamespace,
		)
	}
	return data
}

func (sm *SubscriptionManager) serializeStructuredData(
	subscription *Subscription,
	update *pbv1.ResourceUpdate,
	data map[string]any,
) {
	if subscription.GetPreferJsonEncoding() {
		jsonBytes, err := json.Marshal(data)
		if err == nil {
			update.StructuredDataJson = jsonBytes
		} else {
			sm.logStructuredDataError(subscription, update.ResourceName, err, "JSON")
		}
		return
	}
	protoStruct, err := structpb.NewStruct(data)
	if err == nil {
		update.StructuredData = protoStruct
	} else {
		sm.logStructuredDataError(subscription, update.ResourceName, err, "protobuf")
	}
}

func (sm *SubscriptionManager) logStructuredDataError(
	subscription *Subscription,
	resourceName string,
	err error,
	encoding string,
) {
	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.subscriptionID,
		"resource_type":   subscription.resourceType, "resource_name": resourceName, "error": err.Error(),
	}).Warn("Failed to serialize structured_data to " + encoding)
}

// objectToMap converts an object to map[string]any, to extract cells.
//
// SAFETY: Always returns a shallow copy of the top-level map. The caller owns
// the returned map completely — it may safely mutate top-level keys
// (for example objMap["_scout_metrics"] = ...). Nested maps stay shared
// with the input object; to mutate them, the caller must make a deep copy.
//
// Historically this returned unstruct.Object directly. That was a source race
// condition: subscription A wrote _scout_metrics into the shared cache map
// while subscription B read GetLabels() → fatal concurrent map read/write.
// The shallow copy removes the shared-top-level-ref footgun.
//
// This copy is load-bearing: a live event arrives here decoded once for all
// the informer's subscriptions (informer.DecodedShared), so nested maps are
// shared with neighbouring subscriptions and written by no one. Returning
// unstruct.Object here brings the crash back; the static unstructured-writes
// test (internal/boundary) does not see a write into this copy, and
// TestSharedDecode_TheSendPathOnlyReads holds it.
func (sm *SubscriptionManager) objectToMap(obj any) map[string]any {
	if obj == nil {
		return nil
	}

	// Handle *unstructured.Unstructured (from informers).
	// Shallow copy top-level map — prevents mutation from leaking into
	// underlying Unstructured.Object (and, transitively, into any shared
	// reference that may bypass the ListCachedObjects deep-copy boundary).
	if unstruct, ok := obj.(*unstructured.Unstructured); ok {
		if unstruct.Object == nil {
			return nil
		}
		out := make(map[string]any, len(unstruct.Object))
		for k, v := range unstruct.Object {
			out[k] = v
		}
		return out
	}

	// Handle regular maps. Also shallow-copy for symmetric contract.
	if objMap, ok := obj.(map[string]any); ok {
		if objMap == nil {
			return nil
		}
		out := make(map[string]any, len(objMap))
		for k, v := range objMap {
			out[k] = v
		}
		return out
	}

	return nil
}

// extractResourceIdentity extracts name, namespace and uid from the object's metadata.
// For cluster-scoped resources the namespace is an empty string.
func (sm *SubscriptionManager) extractResourceIdentity(objMap map[string]any) (name, namespace, uid string) {
	if objMap == nil {
		return "", "", ""
	}

	metadata, ok := objMap["metadata"].(map[string]any)
	if !ok {
		return "", "", ""
	}

	if n, ok := metadata["name"].(string); ok {
		name = n
	}
	if ns, ok := metadata["namespace"].(string); ok {
		namespace = ns
	}
	if u, ok := metadata["uid"].(string); ok {
		uid = u
	}

	return name, namespace, uid
}

// enrichServiceStructuredData, enrichNodeStructuredData moved to manager_enrichment.go

// convertObjectToStruct converts a Kubernetes object to a protobuf Struct.
func (sm *SubscriptionManager) convertObjectToStruct(obj any) (*structpb.Struct, error) {
	if obj == nil {
		return nil, nil
	}

	// If the object is already a map[string]any, use it directly
	if objMap, ok := obj.(map[string]any); ok {
		return structpb.NewStruct(objMap)
	}

	// Handle *unstructured.Unstructured objects.
	// SAFETY: obj is only read: on the live path it is the decode shared by all
	// the informer's subscriptions (decodedForSend), otherwise its own copy;
	// sanitizeMapForProtobuf builds a new map.
	if unstruct, ok := obj.(*unstructured.Unstructured); ok {
		// Get the inner map of the unstructured object
		objMap := unstruct.Object
		if objMap != nil {

			// Safe conversion through JSON, for protobuf compatibility
			cleanMap, err := sm.sanitizeMapForProtobuf(objMap)
			if err != nil {
				return nil, fmt.Errorf("failed to sanitize object for protobuf: %w", err)
			}

			return structpb.NewStruct(cleanMap)
		}
	}

	// For other object types return a struct describing the type
	return structpb.NewStruct(map[string]any{
		"kind":     fmt.Sprintf("%T", obj),
		"metadata": map[string]any{"name": "unknown"},
		"error":    "unsupported object type for conversion",
	})
}

// convertStatusToProto converts the internal status to the protobuf status.
func (sm *SubscriptionManager) convertStatusToProto(status SubscriptionStatus) pbv1.SubscriptionStatus {
	switch status {
	case INITIALIZING:
		return pbv1.SubscriptionStatus_SUBSCRIPTION_INITIALIZING
	case SYNCHRONIZING:
		return pbv1.SubscriptionStatus_SUBSCRIPTION_SYNCHRONIZING
	case LIVE:
		return pbv1.SubscriptionStatus_SUBSCRIPTION_LIVE
	case DISCONNECTED:
		return pbv1.SubscriptionStatus_SUBSCRIPTION_DISCONNECTED
	default:
		return pbv1.SubscriptionStatus_SUBSCRIPTION_INITIALIZING // INITIALIZING is the default
	}
}

// GetAggregatedStats, GetAllSubscriberStats, and helper functions moved to manager_enrichment.go
