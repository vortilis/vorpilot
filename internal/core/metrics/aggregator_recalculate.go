// Package metrics - aggregator_recalculate.go
//
// Recalculation and update logic of MetricsAggregator metrics:
// - recalculateNodesBatch: batch recalculation
// - getAllNodeNames: list of nodes from the informer cache
// - recalculateAllNodesOptimized: optimized single-pass recalculation
// - mergeNodeMetrics: merge of spec and usage metrics
// - invalidateUsageCache: clears the usage cache when metrics-server is unavailable
// - onMetricsUpdate/onPollerError/onPollerRecovery: callbacks from MetricsPoller
//
// Thread-safety: all methods are thread-safe
package metrics

import (
	corev1 "k8s.io/api/core/v1"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/observability/perf"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// recalculateNodesBatch recalculates usage for a batch of nodes
// Called at the end of a poll cycle for debouncing
// placements are the poll's pod placements (informer.PodPlacements): read from
// the compact pods without decoding, once per poll for every node.
func (a *MetricsAggregator) recalculateNodesBatch(nodeNames []string, placements map[string]informer.PodPlacement) {
	for _, nodeName := range nodeNames {
		a.recalculateNodeUsage(nodeName, placements)
	}
}

// getAllNodeNames returns the names of all nodes in the node informer cache.
//
// Uses ManagedInformer.ListCachedKeys() — zero-alloc, safe-by-default.
// Node is cluster-scoped → cache.MetaNamespaceKeyFunc yields bare name keys
// (verified via `go doc cache.MetaNamespaceKeyFunc` and TestListCachedKeys_ClusterScoped).
// Production always produces *unstructured.Unstructured (see informer pool
// DynamicClient path, InformerPool.informerResourceInterface), so no type-switch needed.
//
// Replaces GetIndexer().List() + per-object type-switch with a single
// ListCachedKeys() call. Preserves correctness for all production ingress
// paths; a static check guards against regressions.
func (a *MetricsAggregator) getAllNodeNames() []string {
	nodes, ok := a.nodes.get()
	if !ok {
		return nil
	}

	keys := nodes.ListCachedKeys()
	if len(keys) == 0 {
		return nil
	}

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":    a.config.ClusterName,
		"totalNodes": len(keys),
	}).Debug("Node names extracted from cache (ListCachedKeys)")

	return keys
}

// dropNodesNotIn removes the spec and usage of every node missing from names
// and tells subscribers it is gone.
func (a *MetricsAggregator) dropNodesNotIn(names []string) {
	keep := make(map[string]struct{}, len(names))
	for _, name := range names {
		keep[name] = struct{}{}
	}
	gone := make(map[string]struct{})
	a.specMutex.Lock()
	for name := range a.nodeSpecCache {
		if _, ok := keep[name]; !ok {
			gone[name] = struct{}{}
			delete(a.nodeSpecCache, name)
		}
	}
	a.specMutex.Unlock()
	a.usageMutex.Lock()
	for name := range a.nodeUsageCache {
		if _, ok := keep[name]; !ok {
			gone[name] = struct{}{}
			delete(a.nodeUsageCache, name)
		}
	}
	a.usageMutex.Unlock()
	for name := range gone {
		a.broadcastNodeDeletion(name)
	}
}

// recalculateAllNodesOptimized recalculates SPEC metrics for all nodes in ONE pass
// CRITICAL OPTIMIZATION for the immediate callback:
// Instead of N recalculateNode() calls (each walks all pods in the cache),
// do ONE pass over all pods and group them by node.
//
// The pass also rebuilds podToNodeIndex from the same pods and drops the
// nodes the node cache no longer has: after a source reconcile a
// pod or node deleted while the aggregator was invalidated sent no event.
// nodeNames must come from a synced node cache (onMetricsUpdate checks).
func (a *MetricsAggregator) recalculateAllNodesOptimized(nodeNames []string) {
	defer perf.ObserveSince(perf.AggregatorPassDuration, perf.Start(), "node_all")
	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":   a.config.ClusterName,
		"nodeCount": len(nodeNames),
		"isStarted": a.IsStarted(),
	}).Info("OPTIMIZED recalculate: START")

	if !a.IsStarted() {
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": a.config.ClusterName,
		}).Warn("OPTIMIZED recalculate: SKIPPED (aggregator not started)")
		return
	}

	// 1–2. Get the records of ALL pods ONCE: node, phase and UID without
	// decoding, a pod's requests and limits from its summary.
	source, ok := a.pods.get()
	if !ok {
		return
	}
	records := informer.PodSummaries(source, "")

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":   a.config.ClusterName,
		"totalPods": len(records),
	}).Info("OPTIMIZED recalculate: Got all pods from cache")

	// 3. Sum per node (skip unscheduled, terminated and undecodable — parity
	// with recalculateNode and with the index onPodAdd keeps).
	specByNode := make(map[string]*nodeSpecSum)
	index := make(map[string]string, len(records))
	for i := range records {
		record := &records[i]
		if record.NodeName == "" {
			continue
		}
		spec, exists := specByNode[record.NodeName]
		if !exists {
			spec = newNodeSpecSum(record.NodeName)
			specByNode[record.NodeName] = spec
		}
		if spec.add(record) {
			index[string(record.UID)] = record.NodeName
		}
	}
	// A pod event between the list and this replacement loses its entry; the
	// next resync of the pod restores it.
	a.indexMutex.Lock()
	a.podToNodeIndex = index
	a.indexMutex.Unlock()
	a.dropNodesNotIn(nodeNames)

	// 4. Recalculate SPEC per node via the SAME PodRequests path as the event handler.
	for _, nodeName := range nodeNames {
		spec, exists := specByNode[nodeName]
		if !exists { // a node without pods
			spec = newNodeSpecSum(nodeName)
		}
		specMetrics := spec.metrics()

		// Update the spec cache
		a.specMutex.Lock()
		existingSpec, exists := a.nodeSpecCache[nodeName]
		if exists {
			// Preserve capacity/allocatable captured from the Node event.
			specMetrics.CPUCapacity = existingSpec.CPUCapacity
			specMetrics.MemoryCapacity = existingSpec.MemoryCapacity
			specMetrics.PodsCapacity = existingSpec.PodsCapacity
			specMetrics.Allocatable = existingSpec.Allocatable
		}
		a.nodeSpecCache[nodeName] = specMetrics
		a.specMutex.Unlock()

		// Broadcast the update (merges spec + usage)
		a.broadcastUpdate(nodeName)

		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":  a.config.ClusterName,
			"node":     nodeName,
			"podCount": specMetrics.PodCountCurrent,
		}).Debug("Node SPEC metrics recalculated (optimized)")
	}
}

// mergeNodeMetrics merges spec and usage metrics into AggregatedNodeMetrics
//
// Parameters:
// - nodeName: node name
//
// Returns:
// - *AggregatedNodeMetrics: merged metrics
// - bool: true if at least one of the parts exists
//
// Thread-safe: reads both caches under their read locks
func (a *MetricsAggregator) mergeNodeMetrics(nodeName string) (*AggregatedNodeMetrics, bool) {
	// Build the merged metrics
	aggregated := &AggregatedNodeMetrics{
		NodeName: nodeName,
	}

	// Copy spec data UNDER the spec RLock. onNodeUpdate mutates the cached
	// *NodeSpecMetrics in place (Allocatable map header + capacity/LastUpdated), so the
	// snapshot copy — including the map DeepCopy — MUST happen while the lock is held;
	// reading these fields after RUnlock would race that in-place writer. The DeepCopy
	// also keeps the returned snapshot from aliasing the live cache entry.
	a.specMutex.RLock()
	spec := a.nodeSpecCache[nodeName]
	specExists := spec != nil
	if specExists {
		aggregated.Requests = spec.Requests.DeepCopy()
		aggregated.Limits = spec.Limits.DeepCopy()
		aggregated.Allocatable = spec.Allocatable.DeepCopy()
		aggregated.PodCountCurrent = spec.PodCountCurrent
		aggregated.CPUCapacity = spec.CPUCapacity
		aggregated.MemoryCapacity = spec.MemoryCapacity
		aggregated.PodsCapacity = spec.PodsCapacity
		aggregated.LastUpdated = spec.LastUpdated
	}
	a.specMutex.RUnlock()

	// Copy usage data UNDER the usage RLock (same reasoning — copy under the lock).
	a.usageMutex.RLock()
	usage := a.nodeUsageCache[nodeName]
	usageExists := usage != nil
	if usageExists {
		aggregated.CPUUsageTotal = usage.CPUUsageTotal
		aggregated.MemoryUsageTotal = usage.MemoryUsageTotal

		// node-level usage (a separate value from the pod sum above)
		aggregated.CPUUsageNode = usage.CPUUsageNode
		aggregated.MemoryUsageNode = usage.MemoryUsageNode
		aggregated.HasNodeUsage = usage.HasNodeUsage

		// LastUpdated = max(spec.LastUpdated, usage.LastUpdated)
		if usage.LastUpdated.After(aggregated.LastUpdated) {
			aggregated.LastUpdated = usage.LastUpdated
		}
	}
	a.usageMutex.RUnlock()

	// If both parts are empty, the node does not exist
	if !specExists && !usageExists {
		return nil, false
	}

	return aggregated, true
}

// invalidateUsageCache clears the usage cache and sends updates to subscribers
//
// Called when the metrics-server API becomes unavailable.
// It does the following:
// 1. Clears the whole nodeUsageCache (zeroes usage metrics)
// 2. Broadcasts updates for all affected nodes
// 3. Subscribers get updates with zero usage (CPUUsageTotal=0, MemoryUsageTotal=0)
//
// Parameters: none
//
// Thread-safe: uses usageMutex to guard the cache
//
// Called from:
// - checkMetricsServerHealth() when loss of the metrics API is detected
func (a *MetricsAggregator) invalidateUsageCache() {
	a.usageMutex.Lock()

	// Remember which nodes were in the usage cache
	nodesToBroadcast := make([]string, 0, len(a.nodeUsageCache))
	for nodeName := range a.nodeUsageCache {
		nodesToBroadcast = append(nodesToBroadcast, nodeName)
	}

	// Clear the whole usage cache
	// After this mergeNodeMetrics() returns zero usage for all nodes
	a.nodeUsageCache = make(map[string]*NodeUsageMetrics)

	a.usageMutex.Unlock()

	// Clear the raw poll data (under indexMutex, a separate lock, not nested, to
	// avoid lock-ordering issues): node-level usage does not stay stale, and the
	// last poll's PodMetrics do not keep its list in memory.
	a.indexMutex.Lock()
	a.podMetricsCache = make(map[string]*metricsv1beta1.PodMetrics)
	a.nodeMetricsUsageCache = make(map[string]corev1.ResourceList)
	a.indexMutex.Unlock()

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":   a.config.ClusterName,
		"nodeCount": len(nodesToBroadcast),
	}).Info("Usage cache invalidated due to metrics-server unavailability")

	// Broadcast updates for all affected nodes
	// Clients get updates with:
	// - Spec metrics (requests/limits) - unchanged
	// - Usage metrics = 0 (the usage cache is cleared)
	for _, nodeName := range nodesToBroadcast {
		a.broadcastUpdate(nodeName)
	}

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":   a.config.ClusterName,
		"nodeCount": len(nodesToBroadcast),
	}).Debug("Broadcast completed for usage cache invalidation")
}

// onMetricsUpdate is called by MetricsPoller on every successful poll
//
// Callback for PollerEntry. Replaces direct calls from the old poller.
//
// Handles metrics updates for aggregation:
// 1. Replaces the internal podMetricsCache and node-level usage with the poll result
// 2. Determines which nodes are affected
// 3. Recalculates usage for all affected nodes
//
// Parameters:
// - podMetrics: full list of PodMetrics from the last poll
// - nodeMetrics: full list of NodeMetrics from the last poll
//
// Called from the poller goroutine (thread-safe via mutex).
func (a *MetricsAggregator) onMetricsUpdate(
	podMetrics []*metricsv1beta1.PodMetrics,
	nodeMetrics []*metricsv1beta1.NodeMetrics,
) {
	// Until both informers are published and listed (Start, a reconcile), a
	// pass over them would be partial — and the full pass would drop nodes not
	// listed yet: the last usage stays, the rebuild waits for the next poll.
	pods, ok := a.pods.get()
	if !ok || !pods.HasSynced() || !a.nodes.synced() {
		return
	}
	isFirstCallback := !a.receivedFirstCallback.Load()

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":         a.config.ClusterName,
		"podMetrics":      len(podMetrics),
		"nodeMetrics":     len(nodeMetrics),
		"isFirstCallback": isFirstCallback,
	}).Info("onMetricsUpdate: Received metrics update from poller")

	a.updateMetricsCaches(podMetrics, nodeMetrics)
	// One placements map per poll, shared by the affected-node scan and every
	// node's usage pass; read from the compact pods without decoding.
	placements := informer.PodPlacements(pods)
	affectedNodes := affectedMetricNodes(podMetrics, nodeMetrics, placements)
	if a.receivedFirstCallback.CompareAndSwap(false, true) {
		a.handleFirstMetricsCallback(affectedNodes, placements)
		return
	}
	a.handleRegularMetricsCallback(affectedNodes, placements)
}

// updateMetricsCaches replaces both caches with the poll's full lists, as the
// namespace and workload aggregators do. Merging into them kept the
// metrics of every pod that ever existed: a Deployment's new pods have new
// names, and each stale entry points into its poll's PodMetricsList, keeping
// that whole list alive.
func (a *MetricsAggregator) updateMetricsCaches(
	podMetrics []*metricsv1beta1.PodMetrics,
	nodeMetrics []*metricsv1beta1.NodeMetrics,
) {
	podCache := make(map[string]*metricsv1beta1.PodMetrics, len(podMetrics))
	for _, pm := range podMetrics {
		podCache[pm.Namespace+"/"+pm.Name] = pm
	}
	nodeCache := make(map[string]corev1.ResourceList, len(nodeMetrics))
	for _, nm := range nodeMetrics {
		nodeCache[nm.Name] = nm.Usage.DeepCopy()
	}
	a.indexMutex.Lock()
	a.podMetricsCache, a.nodeMetricsUsageCache = podCache, nodeCache
	a.indexMutex.Unlock()
}

func affectedMetricNodes(
	podMetrics []*metricsv1beta1.PodMetrics,
	nodeMetrics []*metricsv1beta1.NodeMetrics,
	placements map[string]informer.PodPlacement,
) map[string]struct{} {
	affectedNodes := make(map[string]struct{})
	for _, pm := range podMetrics {
		if nodeName := placements[pm.Namespace+"/"+pm.Name].NodeName; nodeName != "" {
			affectedNodes[nodeName] = struct{}{}
		}
	}

	// Also add the nodes from nodeMetrics
	for _, nm := range nodeMetrics {
		affectedNodes[nm.Name] = struct{}{}
	}
	return affectedNodes
}

func (a *MetricsAggregator) handleFirstMetricsCallback(affectedNodes map[string]struct{}, placements map[string]informer.PodPlacement) {
	allNodeNames := a.getAllNodeNames()
	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":       a.config.ClusterName,
		"totalNodes":    len(allNodeNames),
		"affectedNodes": len(affectedNodes),
	}).Info("IMMEDIATE callback: START recalculating SPEC for ALL nodes + USAGE for affected")
	a.recalculateAllNodesOptimized(allNodeNames)
	if len(affectedNodes) > 0 {
		a.recalculateNodesBatch(metricNodeNames(affectedNodes), placements)
	}
	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":            a.config.ClusterName,
		"totalNodesRecalc":   len(allNodeNames),
		"affectedNodesUsage": len(affectedNodes),
	}).Info("IMMEDIATE callback: COMPLETED full SPEC+USAGE recalculation")
}

func (a *MetricsAggregator) handleRegularMetricsCallback(affectedNodes map[string]struct{}, placements map[string]informer.PodPlacement) {
	if len(affectedNodes) == 0 {
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": a.config.ClusterName,
		}).Info("REGULAR poll: NO affected nodes, skipping recalculation")
		return
	}
	nodeNames := metricNodeNames(affectedNodes)
	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":       a.config.ClusterName,
		"affectedNodes": len(nodeNames),
	}).Info("REGULAR poll: START recalculating USAGE for affected nodes")
	a.recalculateNodesBatch(nodeNames, placements)
	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":            a.config.ClusterName,
		"affectedNodesUsage": len(nodeNames),
	}).Info("REGULAR poll: COMPLETED USAGE recalculation")
}

func metricNodeNames(nodes map[string]struct{}) []string {
	names := make([]string, 0, len(nodes))
	for name := range nodes {
		names = append(names, name)
	}
	return names
}

// onPollerError is called on the FIRST metrics polling error
//
// Hybrid Resilience Pattern:
// 1. Send ERROR event to all subscriptions
// 2. Track subscription in subscriptionErrors map (for timeout checking)
//
// The callback is called from MetricsPoller in a separate goroutine (non-blocking).
//
// Parameters:
// - err: polling error
//
// Thread-safe.
//
// Resilience - WatchAggregatedNodeMetrics Error Handling
func (a *MetricsAggregator) onPollerError(err error) {
	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
		"error":   err.Error(),
	}).Warn("Metrics poller error detected")

	// Poller callbacks do not retain the per-poll rest.Config. Their base/background
	// adapter inspects the same stored profile GetMetricsClient resolves, without
	// acquiring credentials or reading certificate files.
	requestInfo, _ := a.clusterManager.InspectAuthRequestInfo(a.config.ClusterName)
	failure := a.clusterManager.ClassifyAuthFailure(err, a.config.ClusterName, requestInfo)
	a.clusterManager.ProjectDataPathAuthFailure(a.config.ClusterName, failure)

	// Notify external consumer (NodeMetricsEnricher) — UNCHANGED, still forwards.
	a.subMutex.RLock()
	onError := a.onMetricsError
	a.subMutex.RUnlock()

	if onError != nil {
		onError(err)
	}
}

// onPollerRecovery is called when metrics polling recovers after an error
//
// Hybrid Resilience Pattern:
// 1. Send RECONNECTED event to all subscriptions
// 2. Perform full resync of node metrics
// 3. Clear subscription from subscriptionErrors map
//
// The callback is called from MetricsPoller in a separate goroutine (non-blocking).
//
// Parameters:
// - podMetrics: first successful poll after recovery
// - nodeMetrics: first successful poll after recovery
//
// Thread-safe.
//
// Resilience - WatchAggregatedNodeMetrics Error Handling
func (a *MetricsAggregator) onPollerRecovery(podMetrics []*metricsv1beta1.PodMetrics, nodeMetrics []*metricsv1beta1.NodeMetrics) {
	currentState := a.GetState()

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":          a.config.ClusterName,
		"podMetricsCount":  len(podMetrics),
		"nodeMetricsCount": len(nodeMetrics),
		"state":            currentState.String(),
	}).Info("Metrics poller recovered")

	// Informers still missing after an invalidation are reconciled here too
	// (the informer pool's hook does it first).
	a.reconcileSource()

	// Notify external consumer (NodeMetricsEnricher)
	a.subMutex.RLock()
	onRecovery := a.onMetricsRecovery
	a.subMutex.RUnlock()

	if onRecovery != nil {
		onRecovery()
	}
}
