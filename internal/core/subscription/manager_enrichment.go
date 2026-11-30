// Package subscription - manager_enrichment.go
//
// Enrichment methods for structured_data in WatchResources events.
// Called from sendEventToStream when enrichment is active (table-only mode).
//
// Contains:
// - enrichServiceStructuredData: endpoint enrichment for services
// - enrichNodeStructuredData: node metrics enrichment
// - enrichNamespaceStructuredData: namespace metrics enrichment
//
// Also contains statistics and helper functions:
// - GetAggregatedStats: aggregated subscription statistics
// - GetAllSubscriberStats: per-subscription statistics for debug
//
// Extracted from manager_streaming.go to keep file sizes under 700-line limit.
package subscription

// enrichServiceStructuredData enriches service structured_data with endpoint information.
// Returns a new map with endpoints added (does not modify the original).
// serviceNamespace is the actual namespace of the service (not subscription.namespace which may be empty for cluster-wide).
func (sm *SubscriptionManager) enrichServiceStructuredData(subscription *Subscription, data map[string]any, serviceName, serviceNamespace string) map[string]any {
	if sm.endpointEnricher == nil || serviceName == "" {
		return data
	}

	// Get endpoints from cache using service's actual namespace
	endpoints := sm.endpointEnricher.GetEndpoints(
		subscription.clusterName,
		serviceNamespace,
		serviceName,
	)

	if len(endpoints) == 0 {
		return data
	}

	// Create a copy of the original data to avoid modifying it
	enriched := make(map[string]any, len(data)+1)
	for k, v := range data {
		enriched[k] = v
	}

	// Add endpoints
	enriched["endpoints"] = EndpointAddressesToMaps(endpoints)

	return enriched
}

// enrichNodeStructuredData adds aggregated metrics to node's structured_data.
// Called from sendEventToStream in table-only mode.
// Reads from MetricsAggregator via NodeMetricsEnricher.GetMetrics() (public API, RLock-protected).
func (sm *SubscriptionManager) enrichNodeStructuredData(
	subscription *Subscription,
	structuredData map[string]any,
	nodeName string,
) map[string]any {
	metricsMap := sm.nodeMetricsEnricher.GetMetrics(subscription.clusterName, nodeName)
	if metricsMap == nil {
		return structuredData // enricher not ready or node not in aggregator
	}

	// Create a copy to avoid modifying original (consistent with enrichServiceStructuredData pattern)
	enriched := make(map[string]any, len(structuredData)+1)
	for k, v := range structuredData {
		enriched[k] = v
	}
	enriched["metrics"] = metricsMap
	return enriched
}

// enrichNamespaceStructuredData adds aggregated pod metrics and ResourceQuota
// to namespace's structured_data. Called from sendEventToStream in table-only mode.
// Reads from NamespaceMetricsAggregator + ResourceQuota informer via NamespaceMetricsEnricher.GetMetrics().
func (sm *SubscriptionManager) enrichNamespaceStructuredData(
	subscription *Subscription,
	structuredData map[string]any,
	namespaceName string,
) map[string]any {
	metricsMap := sm.namespaceMetricsEnricher.GetMetrics(subscription.clusterName, namespaceName)
	if metricsMap == nil {
		return structuredData
	}

	// Create a copy to avoid modifying original (consistent with enrichServiceStructuredData pattern)
	enriched := make(map[string]any, len(structuredData)+1)
	for k, v := range structuredData {
		enriched[k] = v
	}
	enriched["metrics"] = metricsMap
	return enriched
}

// enrichWorkloadStructuredData adds workload metrics to structured_data.
// Takes resourceNamespace because workloads are namespaced (unlike nodes/namespaces).
func (sm *SubscriptionManager) enrichWorkloadStructuredData(
	subscription *Subscription,
	structuredData map[string]any,
	resourceName, resourceNamespace string,
) map[string]any {
	kind := resourceTypeToWorkloadKind(subscription.resourceType)
	metricsMap := sm.workloadMetricsEnricher.GetMetrics(
		subscription.clusterName, kind, resourceNamespace, resourceName)
	if metricsMap == nil {
		return structuredData
	}

	// Create a copy to avoid modifying original (consistent with enrichServiceStructuredData pattern)
	enriched := make(map[string]any, len(structuredData)+1)
	for k, v := range structuredData {
		enriched[k] = v
	}
	enriched["metrics"] = metricsMap
	return enriched
}

// resourceTypeToWorkloadKind maps subscription resource type to workload kind.
func resourceTypeToWorkloadKind(resourceType string) string {
	switch resourceType {
	case "deployments":
		return "Deployment"
	case "daemonsets":
		return "DaemonSet"
	case "statefulsets":
		return "StatefulSet"
	default:
		return ""
	}
}

// ============================================================================
// STATISTICS & AGGREGATION
// ============================================================================

// GetAggregatedStats returns the aggregated statistics of all subscriptions.
func (sm *SubscriptionManager) GetAggregatedStats() StatsData {
	sm.mutex.RLock()
	defer sm.mutex.RUnlock()

	var aggregate StatsData
	var latencySum float64
	var latencyCount int64

	for _, subscription := range sm.subscriptions {
		stats := subscription.GetStats().GetStats()

		aggregate.EventsSent += stats.EventsSent
		aggregate.EventsDropped += stats.EventsDropped
		aggregate.ErrorsCount += stats.ErrorsCount

		// Aggregate the bulk sync metrics
		aggregate.BulkSyncChunksTotal += stats.BulkSyncChunksTotal
		aggregate.BulkSyncObjectsTotal += stats.BulkSyncObjectsTotal

		if stats.AverageLatencyMs > 0 {
			latencySum += stats.AverageLatencyMs
			latencyCount++
		}

		// Update the latest activity times
		if stats.LastEventTime.After(aggregate.LastEventTime) {
			aggregate.LastEventTime = stats.LastEventTime
		}
		if stats.LastHeartbeatTime.After(aggregate.LastHeartbeatTime) {
			aggregate.LastHeartbeatTime = stats.LastHeartbeatTime
		}

		// Update the time of the last bulk sync
		if stats.BulkSyncDurationMs > aggregate.BulkSyncDurationMs {
			aggregate.BulkSyncDurationMs = stats.BulkSyncDurationMs
			aggregate.BulkSyncLastChunkSize = stats.BulkSyncLastChunkSize
		}
	}

	// Compute the average latency
	if latencyCount > 0 {
		aggregate.AverageLatencyMs = latencySum / float64(latencyCount)
	}

	return StatsData{
		EventsSent:            aggregate.EventsSent,
		EventsDropped:         aggregate.EventsDropped,
		ErrorsCount:           aggregate.ErrorsCount,
		LastEventTime:         aggregate.LastEventTime,
		LastHeartbeatTime:     aggregate.LastHeartbeatTime,
		AverageLatencyMs:      aggregate.AverageLatencyMs,
		SequenceNumber:        aggregate.SequenceNumber,
		BulkSyncChunksTotal:   aggregate.BulkSyncChunksTotal,
		BulkSyncObjectsTotal:  aggregate.BulkSyncObjectsTotal,
		BulkSyncDurationMs:    aggregate.BulkSyncDurationMs,
		BulkSyncLastChunkSize: aggregate.BulkSyncLastChunkSize,
	}
}

// GetAllSubscriberStats returns the statistics of each subscription, for the debug endpoint.
func (sm *SubscriptionManager) GetAllSubscriberStats() map[string]map[string]interface{} {
	sm.mutex.RLock()
	defer sm.mutex.RUnlock()

	result := make(map[string]map[string]interface{})

	for subscriptionID, subscription := range sm.subscriptions {
		stats := subscription.GetStats().GetStats()
		config := subscription.GetConfig()

		subscriptionDetails := map[string]interface{}{
			"subscription_id": subscriptionID,
			"cluster_name":    subscription.clusterName,
			"resource_type":   subscription.resourceType,
			"namespace":       subscription.namespace,
			"status":          subscription.GetStatus().String(),
			"created_at":      subscription.GetCreatedAt(),
			"last_activity":   subscription.GetLastActivity(),
			// Statistics
			"events_sent":        stats.EventsSent,
			"events_dropped":     stats.EventsDropped,
			"errors_count":       stats.ErrorsCount,
			"last_event_time":    stats.LastEventTime,
			"last_heartbeat":     stats.LastHeartbeatTime,
			"average_latency_ms": stats.AverageLatencyMs,
			// Configuration
			"buffer_size":          config.BufferSize,
			"heartbeat_interval":   config.HeartbeatInterval,
			"bulk_sync_chunk_size": config.BulkSyncChunkSize,
			"bulk_sync_max_chunks": config.BulkSyncMaxChunks,
			// Bulk sync metrics
			"bulk_sync": map[string]interface{}{
				"chunks_sent":     stats.BulkSyncChunksTotal,
				"objects_sent":    stats.BulkSyncObjectsTotal,
				"duration_ms":     stats.BulkSyncDurationMs,
				"last_chunk_size": stats.BulkSyncLastChunkSize,
				"objects_per_sec": calculateObjectsPerSec(stats.BulkSyncObjectsTotal, stats.BulkSyncDurationMs),
				"avg_chunk_size":  calculateAvgChunkSize(stats.BulkSyncObjectsTotal, stats.BulkSyncChunksTotal),
				"avg_chunk_time":  calculateAvgChunkTime(stats.BulkSyncDurationMs, stats.BulkSyncChunksTotal),
			},
			// Enrichment status
			"enrichment": map[string]interface{}{
				"enabled":                           subscription.enricher != nil,
				"poller_entry":                      subscription.pollerEntry != nil,
				"has_endpoint_enricher":             subscription.hasEndpointEnricher,
				"uses_endpoint_enrichment":          subscription.usesEndpointEnrichment,
				"has_node_metrics_enricher":         subscription.hasNodeMetricsEnricher,
				"uses_node_metrics_enrichment":      subscription.usesNodeMetricsEnrichment,
				"has_namespace_metrics_enricher":    subscription.hasNamespaceMetricsEnricher,
				"uses_namespace_metrics_enrichment": subscription.usesNamespaceMetricsEnrichment,
				"has_workload_metrics_enricher":     subscription.hasWorkloadMetricsEnricher,
				"uses_workload_metrics_enrichment":  subscription.usesWorkloadMetricsEnrichment,
			},
		}

		// Add the metrics change detector information
		if subscription.metricsChangeDetector != nil {
			subscriptionDetails["metrics_change_detector_enabled"] = true
		} else {
			subscriptionDetails["metrics_change_detector_enabled"] = false
		}

		// Add the bulk sync metrics summary
		subscription.metricsMutex.RLock()
		bulkMetrics := subscription.bulkSyncMetrics
		subscriptionDetails["bulk_sync_detailed"] = map[string]interface{}{
			"buffered_events_count":      bulkMetrics.BufferedEventsCount,
			"buffered_added":             bulkMetrics.BufferedAdded,
			"buffered_modified":          bulkMetrics.BufferedModified,
			"buffered_deleted":           bulkMetrics.BufferedDeleted,
			"deduplicated_events":        bulkMetrics.DeduplicatedEvents,
			"deferred_events_sent":       bulkMetrics.DeferredEventsSent,
			"max_buffer_size":            bulkMetrics.MaxBufferSize,
			"buffer_capacity":            bulkMetrics.BufferCapacity,
			"max_buffer_usage_percent":   bulkMetrics.MaxBufferUsagePercent,
			"prepopulate_rv_mismatches":  bulkMetrics.PrepopulateRVMismatches,
			"bulk_sync_duration":         bulkMetrics.BulkSyncDuration.Milliseconds(),
			"buffer_processing_duration": bulkMetrics.BufferProcessingDuration.Milliseconds(),
		}
		subscription.metricsMutex.RUnlock()

		result[subscriptionID] = subscriptionDetails
	}

	return result
}

// ============================================================================
// HELPER FUNCTIONS
// ============================================================================

func calculateObjectsPerSec(objects, durationMs int64) float64 {
	if durationMs == 0 {
		return 0
	}
	return float64(objects) / (float64(durationMs) / 1000.0)
}

func calculateAvgChunkSize(objects, chunks int64) float64 {
	if chunks == 0 {
		return 0
	}
	return float64(objects) / float64(chunks)
}

func calculateAvgChunkTime(durationMs, chunks int64) float64 {
	if chunks == 0 {
		return 0
	}
	return float64(durationMs) / float64(chunks)
}
