// Package metrics - namespace_aggregator_recalculate.go
//
// Recalculation paths for NamespaceMetricsAggregator:
// - Slow path: recalculateNamespace() — debounced, per-namespace
// - Fast path: recalculateAllNamespacesOptimized() — first poller callback
// - Usage: recalculateNamespaceUsageBatch() — per poll cycle
// - onMetricsUpdate callback from PollerEntry
// - invalidateUsageCache for metrics-server unavailability
//
// Thread-safety: spec/usage caches protected by separate RWMutex.
// Pod metrics cache protected by podMetricsMutex.
package metrics

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/observability/perf"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// SLOW PATH: per-namespace recalculation (debounced)
// ============================================================================

// recalculateNamespace recalculates spec metrics for a single namespace.
// Called from flushPendingNamespaceRecalculates (debounce timer fire).
//
// Steps:
// 1. List all pods from informer cache
// 2. Filter: pods in this namespace, non-terminated
// 3. Split: scheduled (nodeName != "") vs pending (nodeName == "")
// 4. Aggregate per bucket (regular + init container requests, pod counts)
// 5. Update namespaceSpecCache
// 6. Broadcast namespace update
// 7. If podCountTotal == 0: delete entry (empty namespace cleanup)
func (a *NamespaceMetricsAggregator) recalculateNamespace(namespace string) {
	defer perf.ObserveSince(perf.AggregatorPassDuration, perf.Start(), "namespace")
	if !a.IsStarted() {
		return
	}
	// No source (an invalidation in progress): writing an empty namespace would
	// delete it.
	source, ok := a.sources.pods.get()
	if !ok {
		return
	}

	// Only this namespace's pods are read, their request sums from
	// each pod's summary — decoded once per version, not per pass.
	specMetrics := &NamespaceSpecMetrics{}
	records := informer.PodSummaries(source, namespace)
	for i := range records {
		addToNamespaceSpec(specMetrics, &records[i])
	}

	// Update cache
	a.specMutex.Lock()
	if specMetrics.PodCountTotal == 0 {
		// Empty namespace cleanup — prevents memory leak from deleted namespaces
		delete(a.namespaceSpecCache, namespace)
	} else {
		a.namespaceSpecCache[namespace] = specMetrics
	}
	a.specMutex.Unlock()

	// Broadcast
	a.broadcastNamespaceUpdate(namespace)

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":       a.config.ClusterName,
		"namespace":     namespace,
		"podCountTotal": specMetrics.PodCountTotal,
		"scheduled":     specMetrics.PodCountScheduled,
		"pending":       specMetrics.PodCountPending,
	}).Debug("Namespace SPEC metrics recalculated (slow path)")
}

// ============================================================================
// FAST PATH: all-namespaces recalculation (first poller callback)
// ============================================================================

// recalculateAllNamespacesOptimized recalculates spec metrics for ALL namespaces
// in a single pass over the informer cache. Called on first poller callback.
//
// Steps:
// 1. List all pods (single call)
// 2. Group by namespace
// 3. Aggregate per namespace
// 4. Update namespaceSpecCache (full replacement)
// 5. Broadcast for each namespace
func (a *NamespaceMetricsAggregator) recalculateAllNamespacesOptimized() {
	defer perf.ObserveSince(perf.AggregatorPassDuration, perf.Start(), "namespace_all")
	source, ok := a.sources.pods.get()
	if !ok {
		return
	}
	// Aggregate by namespace from the pods' records and summaries.
	specByNamespace := make(map[string]*NamespaceSpecMetrics)
	records := informer.PodSummaries(source, "")
	for i := range records {
		record := &records[i]
		spec, exists := specByNamespace[record.Namespace]
		if !exists {
			spec = &NamespaceSpecMetrics{}
		}
		if addToNamespaceSpec(spec, record) && !exists {
			specByNamespace[record.Namespace] = spec
		}
	}
	// The broadcast reads its own set: once installed, the map is the cache,
	// which a namespace's recalculation writes under specMutex.
	namespaces := make(map[string]struct{}, len(specByNamespace))
	for ns := range specByNamespace {
		namespaces[ns] = struct{}{}
	}

	// Update cache
	a.specMutex.Lock()
	// Full replacement: clear old cache, populate with new data
	oldNamespaces := make(map[string]struct{}, len(a.namespaceSpecCache))
	for ns := range a.namespaceSpecCache {
		oldNamespaces[ns] = struct{}{}
	}
	a.namespaceSpecCache = specByNamespace
	a.specMutex.Unlock()

	// Broadcast for each namespace (new + removed)
	for ns := range namespaces {
		a.broadcastNamespaceUpdate(ns)
	}
	// Broadcast for removed namespaces (had data before, now gone)
	for ns := range oldNamespaces {
		if _, exists := namespaces[ns]; !exists {
			a.broadcastNamespaceUpdate(ns)
		}
	}

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":        a.config.ClusterName,
		"namespaceCount": len(namespaces),
	}).Info("All namespace SPEC metrics recalculated (fast path)")
}

// ============================================================================
// AGGREGATION HELPER
// ============================================================================

// addToNamespaceSpec adds a pod's record to its namespace's spec and reports
// whether it counted: a terminated pod, or one without summary (its bytes do
// not decode), does not. Scheduled (a node) and pending pods go to separate
// buckets; regular (with native sidecars) and init container requests are
// summed apart.
func addToNamespaceSpec(spec *NamespaceSpecMetrics, record *informer.PodRecord) bool {
	if record.Terminated() {
		return false
	}
	summary, ok := record.Summary()
	if !ok {
		return false
	}
	if record.NodeName != "" {
		spec.PodCountScheduled++
		summary.AddRequestSumsInto(&spec.ScheduledCPURequests, &spec.ScheduledMemoryRequests,
			&spec.ScheduledInitCPURequests, &spec.ScheduledInitMemoryRequests)
	} else {
		spec.PodCountPending++
		summary.AddRequestSumsInto(&spec.PendingCPURequests, &spec.PendingMemoryRequests,
			&spec.PendingInitCPURequests, &spec.PendingInitMemoryRequests)
	}
	spec.PodCountTotal = spec.PodCountScheduled + spec.PodCountPending
	return true
}

// ============================================================================
// USAGE RECALCULATION (from poller callbacks)
// ============================================================================

// recalculateNamespaceUsageBatch recalculates usage for all namespaces
// in a single pass over podMetricsCache.
//
// Steps:
// 1. Copy podMetricsCache under RLock
// 2. Take the pod placements once (informer.PodPlacements, nothing decoded)
// 3. Single pass: a PodMetrics counts while its pod is cached and not terminated
// 4. Build usageByNamespace map
// 5. FULL REPLACEMENT of namespaceUsageCache
// 6. Broadcast for affected + removed namespaces
type namespaceUsageTotals struct {
	cpuTotal    resource.Quantity
	memoryTotal resource.Quantity
}

// source is the one the poll callback checked as synced: read once, so a
// reconcile replacing it meanwhile cannot hand this pass an unlisted cache.
func (a *NamespaceMetricsAggregator) recalculateNamespaceUsageBatch(source informer.Source, affectedNamespaces map[string]struct{}) {
	// 1. Copy podMetricsCache
	a.podMetricsMutex.RLock()
	pmCopy := make([]*metricsv1beta1.PodMetrics, 0, len(a.podMetricsCache))
	for _, pm := range a.podMetricsCache {
		pmCopy = append(pmCopy, pm)
	}
	a.podMetricsMutex.RUnlock()

	usageByNamespace := a.aggregateNamespaceUsage(source, pmCopy)

	// 5. FULL REPLACEMENT of namespaceUsageCache
	a.usageMutex.Lock()
	oldUsageNamespaces := make(map[string]struct{}, len(a.namespaceUsageCache))
	for ns := range a.namespaceUsageCache {
		oldUsageNamespaces[ns] = struct{}{}
	}
	a.namespaceUsageCache = make(map[string]*NamespaceUsageMetrics, len(usageByNamespace))
	for ns, usage := range usageByNamespace {
		a.namespaceUsageCache[ns] = &NamespaceUsageMetrics{
			CPUUsageTotal:    usage.cpuTotal,
			MemoryUsageTotal: usage.memoryTotal,
		}
	}
	a.usageMutex.Unlock()

	// 6. Broadcast for affected + removed namespaces
	for ns := range affectedNamespaces {
		a.broadcastNamespaceUpdate(ns)
	}
	for ns := range oldUsageNamespaces {
		if _, exists := usageByNamespace[ns]; !exists {
			a.broadcastNamespaceUpdate(ns)
		}
	}

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":        a.config.ClusterName,
		"namespacesUsed": len(usageByNamespace),
		"podMetrics":     len(pmCopy),
	}).Debug("Namespace USAGE metrics recalculated")
}

func (a *NamespaceMetricsAggregator) aggregateNamespaceUsage(
	source informer.Source,
	podMetrics []*metricsv1beta1.PodMetrics,
) map[string]*namespaceUsageTotals {
	usageByNamespace := make(map[string]*namespaceUsageTotals)
	// One placements map per pass, read from the compact pods without decoding
	// instead of a cache field read per pod metric.
	placements := informer.PodPlacements(source)
	for _, pm := range podMetrics {
		if !includePodUsage(pm, placements) {
			continue
		}

		usage, exists := usageByNamespace[pm.Namespace]
		if !exists {
			usage = &namespaceUsageTotals{}
			usageByNamespace[pm.Namespace] = usage
		}

		for _, container := range pm.Containers {
			usage.cpuTotal.Add(*container.Usage.Cpu())
			usage.memoryTotal.Add(*container.Usage.Memory())
		}
	}
	return usageByNamespace
}

// includePodUsage: a pod metric counts while its pod is cached and not
// terminated. placements nil (no pod source) counts every metric.
func includePodUsage(pm *metricsv1beta1.PodMetrics, placements map[string]informer.PodPlacement) bool {
	if placements == nil {
		return true
	}
	placement, found := placements[pm.Namespace+"/"+pm.Name]
	return found && !isPodTerminatedPhase(placement.Phase)
}

// ============================================================================
// POLLER CALLBACK
// ============================================================================

// onMetricsUpdate is the PollerEntry callback for new PodMetrics data.
// nodeMetrics is ignored (namespace aggregator doesn't need node-level metrics).
//
// Steps:
// 1. FULL REPLACEMENT of podMetricsCache
// 2. Build affectedNamespaces set
// 3. First callback? → recalculateAllNamespacesOptimized() + usage
// 4. Subsequent? → usage only
func (a *NamespaceMetricsAggregator) onMetricsUpdate(
	podMetrics []*metricsv1beta1.PodMetrics,
	_ []*metricsv1beta1.NodeMetrics, // ignored — namespace aggregator doesn't need node metrics
) {
	// Until the source is published and listed (Start, a reconcile), a pass
	// over it would undercount: the last usage stays.
	source, ok := a.sources.pods.get()
	if !ok || !source.HasSynced() {
		return
	}
	isFirstCallback := !a.receivedFirstCallback.Load()

	// DEBUG: it follows every successful poll (see the poller's own line).
	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":         a.config.ClusterName,
		"podMetrics":      len(podMetrics),
		"isFirstCallback": isFirstCallback,
	}).Debug("NamespaceMetricsAggregator: received metrics update from poller")

	// 1. FULL REPLACEMENT of podMetricsCache
	a.podMetricsMutex.Lock()
	a.podMetricsCache = make(map[string]*metricsv1beta1.PodMetrics, len(podMetrics))
	for _, pm := range podMetrics {
		key := pm.Namespace + "/" + pm.Name
		a.podMetricsCache[key] = pm
	}
	a.podMetricsMutex.Unlock()

	// 2. Build affectedNamespaces set
	affectedNamespaces := make(map[string]struct{}, len(podMetrics)/10+1)
	for _, pm := range podMetrics {
		affectedNamespaces[pm.Namespace] = struct{}{}
	}

	// 3/4. First vs subsequent
	if a.receivedFirstCallback.CompareAndSwap(false, true) {
		// First callback: full SPEC recalculation + usage
		a.recalculateAllNamespacesOptimized()
		a.recalculateNamespaceUsageBatch(source, affectedNamespaces)

		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":    a.config.ClusterName,
			"namespaces": len(affectedNamespaces),
		}).Info("NamespaceMetricsAggregator: first callback — SPEC + USAGE recalculated")
	} else {
		// Subsequent: usage only (SPEC updated by event handlers + debounce)
		a.recalculateNamespaceUsageBatch(source, affectedNamespaces)
	}
}

// ============================================================================
// ERROR/RECOVERY HANDLERS
// ============================================================================

// onPollerError handles metrics-server error from PollerEntry.
// Invalidates usage cache and forwards error to external callback.
func (a *NamespaceMetricsAggregator) onPollerError(err error) {
	a.metricsServerMutex.Lock()
	a.metricsServerAvailable = false
	a.metricsServerMutex.Unlock()

	a.invalidateUsageCache()

	requestInfo, _ := a.clusterManager.InspectAuthRequestInfo(a.config.ClusterName)
	failure := a.clusterManager.ClassifyAuthFailure(err, a.config.ClusterName, requestInfo)
	a.clusterManager.ProjectDataPathAuthFailure(a.config.ClusterName, failure)

	// Forward to external callback — UNCHANGED, still forwards.
	a.subMutex.RLock()
	onError := a.onMetricsError
	a.subMutex.RUnlock()

	if onError != nil {
		onError(err)
	}

	a.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{
		"cluster": a.config.ClusterName,
		"error":   err.Error(),
	}).Warn("NamespaceMetricsAggregator: poller error — usage cache invalidated")
}

// onPollerRecovery handles metrics-server recovery from PollerEntry.
// Restores metricsServerAvailable and forwards recovery to external callback.
func (a *NamespaceMetricsAggregator) onPollerRecovery(
	_ []*metricsv1beta1.PodMetrics,
	_ []*metricsv1beta1.NodeMetrics,
) {
	a.metricsServerMutex.Lock()
	a.metricsServerAvailable = true
	a.metricsServerMutex.Unlock()

	// A source still missing after an invalidation is reconciled here too (the
	// informer pool's hook does it first).
	a.reconcileSource()

	// Forward to external callback
	a.subMutex.RLock()
	onRecovery := a.onMetricsRecovery
	a.subMutex.RUnlock()

	if onRecovery != nil {
		onRecovery()
	}

	a.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{
		"cluster": a.config.ClusterName,
	}).Info("NamespaceMetricsAggregator: poller recovered")
}

// invalidateUsageCache clears all namespace usage when metrics-server goes down.
// Broadcasts for each namespace so clients see usage=0.
func (a *NamespaceMetricsAggregator) invalidateUsageCache() {
	a.usageMutex.Lock()
	namespacesToBroadcast := make([]string, 0, len(a.namespaceUsageCache))
	for ns := range a.namespaceUsageCache {
		namespacesToBroadcast = append(namespacesToBroadcast, ns)
	}
	a.namespaceUsageCache = make(map[string]*NamespaceUsageMetrics)
	a.usageMutex.Unlock()

	// Broadcast so clients see usage=0
	for _, ns := range namespacesToBroadcast {
		a.broadcastNamespaceUpdate(ns)
	}

	// Also clear podMetricsCache
	a.podMetricsMutex.Lock()
	a.podMetricsCache = make(map[string]*metricsv1beta1.PodMetrics)
	a.podMetricsMutex.Unlock()
}
