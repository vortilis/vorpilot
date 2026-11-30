// Package metrics - workload_aggregator_recalculate.go
//
// Recalculation paths for WorkloadMetricsAggregator:
// - Fast path: recalculateAllWorkloadsOptimized (first poller callback, O(TOTAL_PODS))
// - Slow path: recalculateWorkloadsFromPendingSet (debounce flush, single-pass O(TOTAL_PODS))
// - Usage: recalculateWorkloadUsageBatch (per poll cycle, uses podWorkloadIndex)
//
// Departure from namespace pattern: slow path uses single-pass over all pods
// instead of per-workload recalculation, because ownership resolution is non-trivial
// (unlike namespace's pod.Namespace which is O(1)).
package metrics

import (
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/observability/perf"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// recalculateAllWorkloadsOptimized rebuilds all workload spec caches in a single pass.
// Called on first poller callback. O(TOTAL_PODS).
func (a *WorkloadMetricsAggregator) recalculateAllWorkloadsOptimized() {
	defer perf.ObserveSince(perf.AggregatorPassDuration, perf.Start(), "workload_all")
	source, ok := a.sources.pods.get()
	if !ok {
		return
	}

	// Single pass over the pods' records: ownership and requests from each pod's
	// summary, decoded once per version; group by workload.
	newSpecCache := make(map[string]*WorkloadSpecMetrics)
	newIndex := make(map[string]string)
	records := informer.PodSummaries(source, "")
	for i := range records {
		addToWorkloadSpecs(newSpecCache, newIndex, &records[i], nil)
	}

	// Broadcast for new + changed + removed workloads; the keys are taken under
	// specMutex — once installed, the maps are the cache, which a pending
	// workload's recalculation writes under it.
	allKeys := make(map[string]struct{})
	for k := range newSpecCache {
		allKeys[k] = struct{}{}
	}
	workloads, pods := len(newSpecCache), len(newIndex)

	// Full replacement of caches
	a.specMutex.Lock()
	for k := range a.workloadSpecCache {
		allKeys[k] = struct{}{}
	}
	a.workloadSpecCache = newSpecCache
	a.specMutex.Unlock()

	a.indexMutex.Lock()
	a.podWorkloadIndex = newIndex
	a.indexMutex.Unlock()

	for k := range allKeys {
		a.broadcastWorkloadUpdate(k)
	}

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":   a.config.ClusterName,
		"workloads": workloads,
		"pods":      pods,
	}).Debug("WorkloadAggregator: recalculated all workloads (fast path)")
}

// recalculateWorkloadsFromPendingSet recalculates only pending workloads in single pass.
// Called from flushPendingWorkloadRecalculates. O(TOTAL_PODS) regardless of N pending.
//
// Critical: single-pass for batch efficiency.
// Per-workload: 50 x 10,000 x 0.01ms = 5s (unacceptable)
// Single-pass: 10,000 x 0.01ms + ~500 x 0.5ms = 350ms (acceptable)
func (a *WorkloadMetricsAggregator) recalculateWorkloadsFromPendingSet(pendingKeys map[string]struct{}) {
	defer perf.ObserveSince(perf.AggregatorPassDuration, perf.Start(), "workload_pending")
	// No source (an invalidation in progress): an empty list would delete every
	// pending workload.
	source, ok := a.sources.pods.get()
	if !ok {
		return
	}

	specs, newIndexEntries := a.collectPendingWorkloadSpecs(source, pendingKeys)

	// Update spec cache for each pending workload
	a.specMutex.Lock()
	for workloadKey := range pendingKeys {
		if spec, hasPods := specs[workloadKey]; hasPods {
			a.workloadSpecCache[workloadKey] = spec
		} else {
			// Empty workload cleanup — prevents memory leak
			delete(a.workloadSpecCache, workloadKey)
		}
	}
	a.specMutex.Unlock()

	// Update podWorkloadIndex entries for affected pods
	a.indexMutex.Lock()
	// Remove old entries for pending workloads
	for podKey, wk := range a.podWorkloadIndex {
		if _, isPending := pendingKeys[wk]; isPending {
			delete(a.podWorkloadIndex, podKey)
		}
	}
	// Add new entries
	for podKey, wk := range newIndexEntries {
		a.podWorkloadIndex[podKey] = wk
	}
	a.indexMutex.Unlock()

	// Broadcast for each pending workload
	for workloadKey := range pendingKeys {
		a.broadcastWorkloadUpdate(workloadKey)
	}
}

// collectPendingWorkloadSpecs sums the pending workloads' specs and their pods'
// index entries; a pending workload without counted pods is absent.
func (a *WorkloadMetricsAggregator) collectPendingWorkloadSpecs(
	source informer.Source,
	pendingKeys map[string]struct{},
) (map[string]*WorkloadSpecMetrics, map[string]string) {
	specs := make(map[string]*WorkloadSpecMetrics)
	indexEntries := make(map[string]string)
	// A workload key is "namespace/Kind/name": only the pending workloads'
	// namespaces are read, not every pod of the cluster on each
	// debounce flush.
	namespaces := make(map[string]struct{})
	for key := range pendingKeys {
		if namespace, _, found := strings.Cut(key, "/"); found {
			namespaces[namespace] = struct{}{}
		}
	}
	for namespace := range namespaces {
		records := informer.PodSummaries(source, namespace)
		for i := range records {
			addToWorkloadSpecs(specs, indexEntries, &records[i], pendingKeys)
		}
	}
	return specs, indexEntries
}

// addToWorkloadSpecs adds a pod's record to its workload's spec and index
// entry: only a scheduled, non-terminated pod with a summary that a supported
// workload owns — and, with pendingKeys, only one of those workloads.
func addToWorkloadSpecs(specs map[string]*WorkloadSpecMetrics, index map[string]string,
	record *informer.PodRecord, pendingKeys map[string]struct{}) {
	if record.Terminated() || record.NodeName == "" {
		return // terminated, or pending (only scheduled pods for workload metrics)
	}
	summary, ok := record.Summary()
	if !ok {
		return
	}
	workloadKey := summary.WorkloadOwner()
	if workloadKey == "" {
		return
	}
	if pendingKeys != nil {
		if _, isPending := pendingKeys[workloadKey]; !isPending {
			return
		}
	}
	index[record.Namespace+"/"+record.Name] = workloadKey
	spec, exists := specs[workloadKey]
	if !exists {
		spec = &WorkloadSpecMetrics{
			CPURequests:    *resource.NewQuantity(0, resource.DecimalSI),
			MemoryRequests: *resource.NewQuantity(0, resource.BinarySI),
		}
		specs[workloadKey] = spec
	}
	summary.AddRequestSumsInto(&spec.CPURequests, &spec.MemoryRequests, nil, nil)
}

// recalculateWorkloadUsageBatch recalculates usage from podMetricsCache.
// Uses podWorkloadIndex for O(1) pod → workload mapping (no re-resolution needed).
func (a *WorkloadMetricsAggregator) recalculateWorkloadUsageBatch() {
	// Copy podMetricsCache under RLock
	a.podMetricsMutex.RLock()
	metricsSnapshot := make(map[string]*metricsv1beta1.PodMetrics, len(a.podMetricsCache))
	for k, v := range a.podMetricsCache {
		metricsSnapshot[k] = v
	}
	a.podMetricsMutex.RUnlock()

	// Copy podWorkloadIndex under RLock
	a.indexMutex.RLock()
	indexSnapshot := make(map[string]string, len(a.podWorkloadIndex))
	for k, v := range a.podWorkloadIndex {
		indexSnapshot[k] = v
	}
	a.indexMutex.RUnlock()

	// Aggregate usage per workload
	newUsageCache := make(map[string]*WorkloadUsageMetrics)

	for podKey, pm := range metricsSnapshot {
		workloadKey, exists := indexSnapshot[podKey]
		if !exists {
			continue // pod not in any tracked workload
		}

		usage, exists := newUsageCache[workloadKey]
		if !exists {
			usage = &WorkloadUsageMetrics{
				CPUUsage:    *resource.NewQuantity(0, resource.DecimalSI),
				MemoryUsage: *resource.NewQuantity(0, resource.BinarySI),
			}
			newUsageCache[workloadKey] = usage
		}

		for _, container := range pm.Containers {
			if cpu, ok := container.Usage["cpu"]; ok {
				usage.CPUUsage.Add(cpu)
			}
			if mem, ok := container.Usage["memory"]; ok {
				usage.MemoryUsage.Add(mem)
			}
		}
	}

	// Full replacement of usage cache
	a.usageMutex.Lock()
	oldUsageCache := a.workloadUsageCache
	a.workloadUsageCache = newUsageCache
	a.usageMutex.Unlock()

	// Broadcast for affected + removed workloads
	allKeys := make(map[string]struct{})
	for k := range newUsageCache {
		allKeys[k] = struct{}{}
	}
	for k := range oldUsageCache {
		allKeys[k] = struct{}{}
	}

	for k := range allKeys {
		a.broadcastWorkloadUpdate(k)
	}
}

// --- Poller callbacks ---

// onMetricsUpdate is called by PollerEntry on each poll cycle.
// Signature matches MetricsUpdateCallback type. nodeMetrics ignored (not needed for workloads).
// Builds own podMetricsCache map (separate from other aggregators' maps).
//
// On first callback (receivedFirstCallback == false), calls
// recalculateAllWorkloadsOptimized() for full initial cache build (fast path).
// Subsequent calls update podMetricsCache + recalculateWorkloadUsageBatch (usage only).
func (a *WorkloadMetricsAggregator) onMetricsUpdate(podMetrics []*metricsv1beta1.PodMetrics, _ []*metricsv1beta1.NodeMetrics) {
	// Until the source is published and listed (Start, a reconcile), the index
	// and a rebuild over it would be partial: the last usage stays.
	if !a.sources.pods.synced() {
		return
	}
	// Build own map from slice (shared PodMetrics pointers, own map structure)
	newCache := make(map[string]*metricsv1beta1.PodMetrics, len(podMetrics))
	for _, pm := range podMetrics {
		key := pm.Namespace + "/" + pm.Name
		newCache[key] = pm
	}

	a.podMetricsMutex.Lock()
	a.podMetricsCache = newCache
	a.podMetricsMutex.Unlock()

	if !a.receivedFirstCallback.Load() {
		a.receivedFirstCallback.Store(true)
		// First callback → full recalculation (fast path)
		a.recalculateAllWorkloadsOptimized()
	}

	// Always recalculate usage from fresh data
	a.recalculateWorkloadUsageBatch()
}

// onPollerError is called at FIRST poll error (MetricsErrorCallback type).
// Invalidates usage cache, notifies enricher via onMetricsError callback.
func (a *WorkloadMetricsAggregator) onPollerError(err error) {
	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
		"error":   err.Error(),
	}).Warn("WorkloadAggregator: poller error, invalidating usage cache")

	a.invalidateUsageCache()

	requestInfo, _ := a.clusterManager.InspectAuthRequestInfo(a.config.ClusterName)
	failure := a.clusterManager.ClassifyAuthFailure(err, a.config.ClusterName, requestInfo)
	a.clusterManager.ProjectDataPathAuthFailure(a.config.ClusterName, failure)

	a.subMutex.RLock()
	fn := a.onMetricsError
	a.subMutex.RUnlock()

	if fn != nil {
		fn(err)
	}
}

// onPollerRecovery is called at first successful poll after error (MetricsRecoveryCallback type).
// Restores metrics-server availability, triggers handleRecoveryStateTransition.
func (a *WorkloadMetricsAggregator) onPollerRecovery(_ []*metricsv1beta1.PodMetrics, _ []*metricsv1beta1.NodeMetrics) {
	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
	}).Info("WorkloadAggregator: poller recovered")

	a.handleRecoveryStateTransition()

	a.subMutex.RLock()
	fn := a.onMetricsRecovery
	a.subMutex.RUnlock()

	if fn != nil {
		fn()
	}
}

// --- Helpers ---

// invalidateUsageCache clears usage data when metrics-server unavailable.
// Preserves spec cache (pod events still tracked).
func (a *WorkloadMetricsAggregator) invalidateUsageCache() {
	a.metricsServerMutex.Lock()
	a.metricsServerAvailable = false
	a.metricsServerMutex.Unlock()

	a.usageMutex.Lock()
	a.workloadUsageCache = make(map[string]*WorkloadUsageMetrics)
	a.usageMutex.Unlock()

	a.podMetricsMutex.Lock()
	a.podMetricsCache = make(map[string]*metricsv1beta1.PodMetrics)
	a.podMetricsMutex.Unlock()
}

// handleRecoveryStateTransition restores metrics-server state after recovery
// and reconciles a source still missing after an invalidation (the informer
// pool's hook does it first). Does NOT recalculate immediately — next
// onMetricsUpdate poll delivers fresh data.
func (a *WorkloadMetricsAggregator) handleRecoveryStateTransition() {
	a.metricsServerMutex.Lock()
	a.metricsServerAvailable = true
	a.metricsServerMutex.Unlock()

	a.reconcileSource()
}
