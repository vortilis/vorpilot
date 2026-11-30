// Package subscription - PodEnricher enriches ResourceUpdate with usage metrics
//
// PodEnricher:
// - Enriches ResourceUpdate for pods with metrics from metrics-server
// - Uses the shared MetricsPollerEntry to look metrics up
// - Implements staleness detection (4 minutes threshold)
// - Converts k8s PodMetrics to protobuf PodUsageMetrics
// - Degrades gracefully when metrics are missing
//
// Baseline Tracking (fix for "bulk without metrics"):
// - On successful enrichment detector.RecordSent() is called
// - This establishes the baseline for the MetricsChangeDetector
// - If the bulk sync has NO metrics → no baseline → the poll sends METRICS_UPDATE
//
// Main methods:
// - Enrich(update) - adds usage_metrics to ResourceUpdate + establishes the baseline
// - convertPodMetricsToProto() - converts k8s → protobuf
//   - Aggregated metrics: cpu_total, memory_total
//   - Per-container breakdown: containers[] array
//
// - podMetricsToBatchEntry() - converts k8s PodMetrics → a BatchPodMetrics proto
//
// Thread-safety:
// - Safe for concurrent calls (read-only access to the shared cache)
// - Each enricher instance is independent
package subscription

import (
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// PollerEntryInterface defines the interface for access to metrics.
// Used for testing (mock) and production (metrics.PollerEntry).
type PollerEntryInterface interface {
	GetPodMetrics(namespace, name string) (*metricsv1beta1.PodMetrics, bool)
	GetLastUpdateTime() time.Time
	IsStale() bool
}

// PodEnricher enriches ResourceUpdate with usage metrics for pods.
type PodEnricher struct {
	// pollerEntry - the shared poller used to look metrics up
	pollerEntry PollerEntryInterface

	// detector - establishes the baseline during enrichment.
	// On successful enrichment (metrics found and not stale)
	// detector.RecordSent() is called to establish the baseline.
	// This is critical for METRICS_UPDATE events to work correctly:
	// - Bulk sync WITH metrics → the baseline is established here → the poll does not duplicate
	// - Bulk sync WITHOUT metrics → no baseline → the poll sends METRICS_UPDATE
	// May be nil (graceful degradation without METRICS_UPDATE tracking).
	detector *MetricsChangeDetector

	// logger
	logger *logpkg.Logger

	// stalenessThreshold - the threshold for stale metrics (default: 4 minutes)
	stalenessThreshold time.Duration
}

// NewPodEnricher creates a new PodEnricher.
//
// Parameters:
// - pollerEntry: the shared poller used to look metrics up
// - detector: the MetricsChangeDetector for baseline tracking (may be nil)
// - logger: the logger
//
// Note: the detector is passed in to establish the baseline on successful enrichment.
// If detector == nil, baseline tracking does not work (graceful degradation).
func NewPodEnricher(
	pollerEntry PollerEntryInterface,
	detector *MetricsChangeDetector,
	logger *logpkg.Logger,
) *PodEnricher {
	return &PodEnricher{
		pollerEntry:        pollerEntry,
		detector:           detector,
		logger:             logger,
		stalenessThreshold: 4 * time.Minute, // default staleness threshold
	}
}

// Enrich adds usage_metrics to the ResourceUpdate if available.
//
// Logic:
// 1. Check that resource_type == "pods"
// 2. Look the metrics up in the shared cache
// 3. Check staleness
// 4. Convert to protobuf
// 5. Fill update.UsageMetrics
// 6. Establish the baseline in the detector (if detector != nil)
//
// Baseline Tracking (CRITICAL for "bulk without metrics"):
//   - On successful enrichment detector.RecordSent(podUID, podMetrics) is called
//   - This establishes the baseline for the MetricsChangeDetector
//   - If enrichment did not happen (metrics not found or stale):
//     → no baseline → the poll callback sees !exists → METRICS_UPDATE
//
// Why here and not in CheckAndEstablishBaseline:
// - CheckAndEstablishBaseline is called AFTER the bulk sync, from the poll callback
// - If the bulk sync had metrics, they were ALREADY sent to the client
// - The detector must know what was sent, to avoid duplicates
//
// Non-blocking, fast (only a read lock on the cache)
func (e *PodEnricher) Enrich(update *pbv1.ResourceUpdate) {
	// 1. Check that this is a pod (early return for other types)
	if update.Metadata == nil || update.Metadata.ResourceType != "pods" {
		return
	}

	// 2. Skip enrichment for control events (BULK_SYNC_START/END)
	// They have update.Object == nil and need no enrichment
	if update.EventType == pbv1.ResourceUpdate_BULK_SYNC_START ||
		update.EventType == pbv1.ResourceUpdate_BULK_SYNC_END {
		return
	}

	// 3. Extract namespace/name
	// Priority: update.Object.metadata → update.ResourceName/ResourceNamespace
	// (in table-only mode Object == nil, but ResourceName/Namespace are filled)
	namespace, name := podIdentityFromUpdateObject(update)

	// Fall back to ResourceName/ResourceNamespace (table-only mode)
	if name == "" {
		name = update.ResourceName
		namespace = update.ResourceNamespace
	}

	// If name is still empty - cannot enrich
	if name == "" {
		e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"namespace": namespace,
		}).Debug("Pod name not found in ResourceUpdate, skipping enrichment")
		return
	}

	// 3. Look the metrics up in the shared cache
	podMetrics, found := e.pollerEntry.GetPodMetrics(namespace, name)
	if !found {
		// Not found - this is normal (graceful degradation)
		return
	}

	// 4. Check staleness
	if e.pollerEntry.IsStale() {
		lastUpdate := e.pollerEntry.GetLastUpdateTime()
		e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"namespace":  namespace,
			"pod":        name,
			"lastUpdate": lastUpdate,
			"age":        time.Since(lastUpdate),
			"threshold":  e.stalenessThreshold,
		}).Debug("Pod metrics are stale, skipping enrichment")
		return
	}

	// 5. Convert to protobuf
	protoMetrics := convertPodMetricsToProto(podMetrics)

	// 6. Fill the update
	update.UsageMetrics = protoMetrics

	// 7. Establish the baseline in the detector
	// CRITICAL for METRICS_UPDATE to work correctly:
	// - Bulk sync WITH metrics: the baseline is established here
	// - Bulk sync WITHOUT metrics: no baseline
	// - The poll callback sees !exists → sends METRICS_UPDATE → establishes the baseline
	//
	// IMPORTANT: use namespace/name as the key, NOT the UID!
	// The Metrics-server API does NOT fill UID in PodMetrics, only Name and Namespace.
	// podKey must be consistent with handleMetricsPolled()
	if e.detector != nil {
		podKey := namespace + "/" + name
		e.detector.RecordSent(podKey, podMetrics)
	}

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"namespace":      namespace,
		"pod":            name,
		"cpuTotal":       protoMetrics.CpuTotal,
		"memoryTotal":    protoMetrics.MemoryTotal,
		"containerCount": len(protoMetrics.Containers),
		"measuredAt":     protoMetrics.MeasuredAt.AsTime(),
	}).Debug("Pod enriched with usage metrics")
}

func podIdentityFromUpdateObject(update *pbv1.ResourceUpdate) (string, string) {
	if update.Object == nil {
		return "", ""
	}
	metadata, ok := update.Object.Fields["metadata"]
	if !ok {
		return "", ""
	}
	metadataStruct := metadata.GetStructValue()
	if metadataStruct == nil {
		return "", ""
	}
	name := metadataStruct.Fields["name"].GetStringValue()
	namespace := metadataStruct.Fields["namespace"].GetStringValue()
	return namespace, name
}

// convertPodMetricsToProto converts k8s PodMetrics to protobuf.
// Supports a container-level breakdown.
//
// Aggregates:
// - cpu_total: the total CPU usage over all containers
// - memory_total: the total Memory usage over all containers
//
// Per-container:
// - containers[]: an array of ContainerUsage, one per container
//
// Invariant: sum(containers[].cpu) == cpu_total
//
//	sum(containers[].memory) == memory_total
func convertPodMetricsToProto(pm *metricsv1beta1.PodMetrics) *pbv1.PodUsageMetrics {
	// Initialize the aggregated values
	var totalCPU int64    // in milliCPU
	var totalMemory int64 // in bytes

	// Create the array for the per-container breakdown
	containers := make([]*pbv1.ContainerUsage, 0, len(pm.Containers))

	// Iterate over the containers - collect both aggregated AND per-container data
	for _, container := range pm.Containers {
		var containerCPU int64
		var containerMemory int64

		// CPU: taken in milliCPU
		if cpu := container.Usage.Cpu(); cpu != nil {
			containerCPU = cpu.MilliValue()
			totalCPU += containerCPU
		}

		// Memory: taken in bytes
		if memory := container.Usage.Memory(); memory != nil {
			containerMemory = memory.Value()
			totalMemory += containerMemory
		}

		// Add to the per-container breakdown
		containers = append(containers, &pbv1.ContainerUsage{
			Name:   container.Name,
			Cpu:    formatCPU(containerCPU),
			Memory: formatMemory(containerMemory),
		})
	}

	return &pbv1.PodUsageMetrics{
		// Timestamp when the metrics were measured
		MeasuredAt: timestamppb.New(pm.Timestamp.Time),

		// cpu_total
		CpuTotal: formatCPU(totalCPU),

		// memory_total
		MemoryTotal: formatMemory(totalMemory),

		// Per-container breakdown
		Containers: containers,
	}
}

// podMetricsToBatchEntry converts a single k8s PodMetrics into a BatchPodMetrics
// proto entry for batched METRICS_UPDATE messages.
//
// Used by:
// - handleMetricsPolled() in manager_metrics.go
// - onMetricsRestoredForSubscription() in manager_degradation.go
//
// Extracted to avoid duplication between the two call sites.
func podMetricsToBatchEntry(pm *metricsv1beta1.PodMetrics) *pbv1.BatchPodMetrics {
	return &pbv1.BatchPodMetrics{
		ResourceUid:       string(pm.UID),
		ResourceName:      pm.Name,
		ResourceNamespace: pm.Namespace,
		UsageMetrics:      convertPodMetricsToProto(pm),
	}
}

// formatCPU formats CPU as a string (milliCPU format)
// Examples: 500 -> "500m", 1500 -> "1500m", 2000 -> "2"
func formatCPU(milliCPU int64) string {
	if milliCPU == 0 {
		return "0"
	}

	// A whole number of cores (a multiple of 1000) - return without 'm'
	if milliCPU%1000 == 0 {
		return fmt.Sprintf("%d", milliCPU/1000)
	}

	// Otherwise return in the milliCPU format
	return fmt.Sprintf("%dm", milliCPU)
}

// formatMemory formats Memory in Mi (consistent with SumMemory)
// Rounds up to the nearest Mi
// Examples: 536870912 -> "512Mi", 2147483648 -> "2048Mi"
func formatMemory(bytes int64) string {
	if bytes == 0 {
		return "0"
	}

	const miBytes = 1024 * 1024 // 1 Mi = 1048576 bytes

	// Round up to the nearest Mi
	mi := (bytes + miBytes - 1) / miBytes

	return fmt.Sprintf("%dMi", mi)
}
