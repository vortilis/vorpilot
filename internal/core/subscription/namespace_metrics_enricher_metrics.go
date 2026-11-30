// Package subscription - namespace_metrics_enricher_metrics.go
//
// Pull-mode enrichment (GetMetrics), global batch debounce for push model,
// and error/recovery handlers for graceful degradation.
//
// Extracted from namespace_metrics_enricher.go to keep file sizes under 600 lines.
package subscription

import (
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// GLOBAL BATCH DEBOUNCE
// ============================================================================

// onNamespaceMetricsChangedCallback is the internal callback registered on NamespaceMetricsAggregator.
// Also called from quotaEventHandler for ResourceQuota changes.
// Adds namespace to pending set with debounce.
// Lock ordering: e.mu → pendingMu → release e.mu → release pendingMu (escalation).
func (e *NamespaceMetricsEnricher) onNamespaceMetricsChangedCallback(clusterName, namespace string) {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	if !exists || !entry.enrichmentReady.Load() {
		e.mu.Unlock()
		return // not ready or released
	}
	entry.pendingMu.Lock()
	e.mu.Unlock() // release AFTER pendingMu acquired — entry pinned
	entry.pendingNamespaces[namespace] = struct{}{}
	e.resetDebounceTimer(entry, clusterName)
	entry.pendingMu.Unlock()
}

// resetDebounceTimer resets or creates debounce timer. MUST be called under entry.pendingMu.Lock.
func (e *NamespaceMetricsEnricher) resetDebounceTimer(entry *namespaceMetricsClusterEntry, clusterName string) {
	if entry.debounceTimer != nil {
		entry.debounceTimer.Reset(e.debounceDelay)
		return
	}
	entry.debounceTimer = time.AfterFunc(e.debounceDelay, func() {
		e.drainPendingNamespaces(clusterName)
	})
}

// drainPendingNamespaces fires when debounce timer expires. Drains pending and calls onChange.
// Lock ordering: e.mu → pendingMu → release e.mu → release pendingMu (escalation).
func (e *NamespaceMetricsEnricher) drainPendingNamespaces(clusterName string) {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	if !exists {
		e.mu.Unlock()
		return
	}
	entry.pendingMu.Lock()
	e.mu.Unlock() // release AFTER pendingMu acquired — entry pinned

	// Atomic drain: swap pendingNamespaces with empty set
	pending := entry.pendingNamespaces
	entry.pendingNamespaces = make(map[string]struct{}, len(pending))
	entry.debounceTimer = nil
	entry.pendingMu.Unlock()

	if len(pending) == 0 {
		return
	}

	// Convert to slice
	namespaces := make([]string, 0, len(pending))
	for ns := range pending {
		namespaces = append(namespaces, ns)
	}

	// Notify SM
	if e.onChange != nil {
		e.onChange(clusterName, namespaces)
	}
}

// ============================================================================
// PULL-MODE: GetMetrics + IsReady
// ============================================================================

// GetMetrics returns enriched namespace metrics for pull-mode enrichment.
// Returns nil if enricher not ready, metrics degraded, or namespace unknown.
//
// Includes:
// - Spec metrics from NamespaceMetricsAggregator (pod counts, requests)
// - Usage metrics from NamespaceMetricsAggregator (CPU/memory usage)
// - ResourceQuota data from quota informer cache
func (e *NamespaceMetricsEnricher) GetMetrics(clusterName, namespace string) map[string]any {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	if !exists || !entry.enrichmentReady.Load() || entry.metricsDegraded.Load() {
		e.mu.Unlock()
		return nil
	}
	agg := entry.aggregator.GetAggregator() // grab ref under lock
	quotaInf := entry.quotaInformer         // grab ref under lock
	e.mu.Unlock()

	// Get aggregated namespace metrics
	m := agg.GetMetricsForNamespace(namespace)
	if m == nil {
		return nil // no spec data — pod count unknown
	}

	// Build result map with scalar fields
	result := make(map[string]any, 16)

	// Pod counts
	if m.Spec != nil {
		result["pod_count_total"] = m.Spec.PodCountTotal
		result["pod_count_scheduled"] = m.Spec.PodCountScheduled
		result["pod_count_pending"] = m.Spec.PodCountPending

		// Scheduled requests
		result["scheduled_cpu_requests"] = m.Spec.ScheduledCPURequests.String()
		result["scheduled_memory_requests"] = m.Spec.ScheduledMemoryRequests.String()

		// Pending requests
		result["pending_cpu_requests"] = m.Spec.PendingCPURequests.String()
		result["pending_memory_requests"] = m.Spec.PendingMemoryRequests.String()

		// Init container requests
		result["scheduled_init_cpu_requests"] = m.Spec.ScheduledInitCPURequests.String()
		result["scheduled_init_memory_requests"] = m.Spec.ScheduledInitMemoryRequests.String()
		result["pending_init_cpu_requests"] = m.Spec.PendingInitCPURequests.String()
		result["pending_init_memory_requests"] = m.Spec.PendingInitMemoryRequests.String()
	}

	// Usage
	if m.Usage != nil {
		result["cpu_usage"] = m.Usage.CPUUsageTotal.String()
		result["memory_usage"] = m.Usage.MemoryUsageTotal.String()
	}

	// ResourceQuota data
	if quotaInf != nil {
		if quotas := e.extractQuotas(quotaInf, namespace); quotas != nil {
			result["quotas"] = quotas
		}
	}

	return result
}

// extractQuotas extracts ResourceQuota data from informer cache for a specific namespace.
// Returns nil if no quotas exist for the namespace.
//
// Only the namespace's quotas are decoded (ListCachedObjectsIn
// filters on the cached metadata; a NamespaceSet asks that member only).
func (e *NamespaceMetricsEnricher) extractQuotas(
	quotaInformer informer.Source,
	namespace string,
) []any {
	var quotas []any

	for _, obj := range informer.ListCachedObjectsIn(quotaInformer, namespace) {
		u, ok := obj.(*unstructured.Unstructured)
		if !ok || u.GetNamespace() != namespace {
			continue
		}

		quota := resourceQuotaSummary(u)
		quotas = append(quotas, quota)
	}

	return quotas
}

func resourceQuotaSummary(quota *unstructured.Unstructured) map[string]any {
	result := map[string]any{"name": quota.GetName()}
	status, _ := quota.Object["status"].(map[string]any)
	for _, field := range []string{"hard", "used"} {
		values := stringValueMap(status[field])
		if len(values) > 0 {
			result[field] = values
		}
	}
	return result
}

func stringValueMap(value any) map[string]any {
	items, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	result := make(map[string]any, len(items))
	for key, value := range items {
		if text, ok := value.(string); ok {
			result[key] = text
		}
	}
	return result
}

// IsReady returns whether enrichment is available for the cluster.
func (e *NamespaceMetricsEnricher) IsReady(clusterName string) bool {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	e.mu.Unlock()

	if !exists {
		return false
	}
	return entry.enrichmentReady.Load()
}

// ============================================================================
// ERROR / RECOVERY CALLBACKS
// ============================================================================

// onMetricsErrorCallback handles NamespaceMetricsAggregator error notification.
// Sets metricsDegraded under e.mu, calls onDegradation callback outside lock.
func (e *NamespaceMetricsEnricher) onMetricsErrorCallback(clusterName string, err error) {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	if !exists || !entry.enrichmentReady.Load() {
		e.mu.Unlock()
		return
	}
	entry.metricsDegraded.Store(true)
	e.mu.Unlock()

	// Callback outside lock (may call back into SM)
	if e.onDegradation != nil {
		e.onDegradation(clusterName, true)
	}

	e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"cluster": clusterName,
		"error":   err.Error(),
	}).Warn("NamespaceMetricsEnricher: metrics degraded")
}

// onMetricsRecoveryCallback handles NamespaceMetricsAggregator recovery notification.
// Lock ordering: e.mu → release e.mu → [onDegradation callback] → pendingMu → release pendingMu.
func (e *NamespaceMetricsEnricher) onMetricsRecoveryCallback(clusterName string) {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	if !exists || !entry.enrichmentReady.Load() {
		e.mu.Unlock()
		return
	}
	entry.metricsDegraded.Store(false)
	agg := entry.aggregator.GetAggregator() // grab ref under lock
	e.mu.Unlock()

	// Callback outside lock (may call back into SM)
	if e.onDegradation != nil {
		e.onDegradation(clusterName, false)
	}

	// Add ALL namespaces to pending (burst of synthetic MODIFIED events with fresh metrics)
	allMetrics := agg.GetAllNamespaceMetrics()
	if len(allMetrics) > 0 {
		entry.pendingMu.Lock()
		for ns := range allMetrics {
			entry.pendingNamespaces[ns] = struct{}{}
		}
		e.resetDebounceTimer(entry, clusterName)
		entry.pendingMu.Unlock()
	}

	e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"cluster":        clusterName,
		"namespaceCount": len(allMetrics),
	}).Info("NamespaceMetricsEnricher: metrics recovered, burst queued")
}
