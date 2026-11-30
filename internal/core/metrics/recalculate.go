// Package metrics - recalculate.go
//
// Implements the recalculation of aggregated metrics for nodes.
//
// Key functions:
// - recalculateNode: recalculates requests/limits for a node
// - recalculateNodeUsage: recalculates usage for a node
//
// Aggregation works by:
//  1. Getting the node's pod records from the informer cache — a pod's summary
//     (requests/limits) is computed once per pod version
//  2. Summing resources (requests/limits/usage)
//  3. Updating the cache
//  4. Broadcasting the update to all subscribers
//
// Thread-safety: uses a mutex to guard the cache
package metrics

import (
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/observability/perf"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// recalculateNode recalculates requests/limits for a node
//
// Parameters:
// - nodeName: name of the node to recalculate
//
// It does the following:
// 1. Gets all pods on the node from the Pod informer
// 2. Sums requests/limits from Pod.Spec.Containers
// 3. Updates the spec cache
// 4. Broadcasts the update
//
// Thread-safe: uses specMutex
func (a *MetricsAggregator) recalculateNode(nodeName string) {
	defer perf.ObserveSince(perf.AggregatorPassDuration, perf.Start(), "node")
	if !a.IsStarted() {
		return
	}
	// No informer (an invalidation in progress): an empty spec would be wrong.
	source, ok := a.pods.get()
	if !ok {
		return
	}

	// The records of this node's pods only, picked by their cached placement
	// (a pod's requests and limits come from its summary, decoded
	// once per version, not on every debounce flush). Terminated ones
	// are this aggregator's to drop.
	spec := newNodeSpecSum(nodeName)
	records := informer.PodSummariesOnNode(source, nodeName)
	for i := range records {
		spec.add(&records[i])
	}
	specMetrics := spec.metrics()

	// Update the spec cache
	a.specMutex.Lock()
	existingSpec, exists := a.nodeSpecCache[nodeName]
	if exists {
		// Keep capacity/allocatable from the Node (if already present)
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
		"cluster":     a.config.ClusterName,
		"node":        nodeName,
		"podCount":    specMetrics.PodCountCurrent,
		"cpuRequests": specMetrics.Requests.Cpu().String(),
		"memRequests": specMetrics.Requests.Memory().String(),
	}).Debug("Node SPEC metrics recalculated")
}

// recalculateNodeUsage recalculates usage for a node
//
// Parameters:
// - nodeName: name of the node to recalculate
//
// It does the following:
// 1. Gets all PodMetrics on the node
// 2. Sums usage from PodMetrics.Containers
// 3. Updates the usage cache
// 4. Broadcasts the update
//
// Thread-safe: uses usageMutex
func (a *MetricsAggregator) recalculateNodeUsage(nodeName string, placements map[string]informer.PodPlacement) {
	if !a.IsStarted() {
		return
	}

	// Check that metrics-server is available
	a.metricsServerMutex.RLock()
	metricsAvailable := a.metricsServerAvailable
	a.metricsServerMutex.RUnlock()

	if !metricsAvailable {
		// metrics-server is unavailable
		return
	}

	// Get all PodMetrics + node-level usage from our cache (filled by the poller)
	a.indexMutex.RLock()
	allPodMetrics := make([]*metricsv1beta1.PodMetrics, 0, len(a.podMetricsCache))
	for _, pm := range a.podMetricsCache {
		allPodMetrics = append(allPodMetrics, pm)
	}
	nodeLevelUsage, hasNodeLevel := a.nodeMetricsUsageCache[nodeName]
	a.indexMutex.RUnlock()

	// Filter PodMetrics for the pods on this node, by the poll's pod placements
	// (nil — no pod source, nothing matches).
	var podMetricsOnNode []*metricsv1beta1.PodMetrics

	for _, podMetrics := range allPodMetrics {
		if placements[podMetrics.Namespace+"/"+podMetrics.Name].NodeName == nodeName {
			podMetricsOnNode = append(podMetricsOnNode, podMetrics)
		}
	}

	// Aggregate usage
	var cpuUsageTotal, memoryUsageTotal resource.Quantity

	for _, podMetrics := range podMetricsOnNode {
		for _, container := range podMetrics.Containers {
			cpuUsageTotal.Add(*container.Usage.Cpu())
			memoryUsageTotal.Add(*container.Usage.Memory())
		}
	}

	// Build the usage metrics
	usageMetrics := &NodeUsageMetrics{
		NodeName:         nodeName,
		LastUpdated:      time.Now(),
		CPUUsageTotal:    cpuUsageTotal,
		MemoryUsageTotal: memoryUsageTotal,
	}

	// node-level usage (metrics-server NodeMetrics.Usage = `kubectl top nodes`).
	// Written HERE, not in onMetricsUpdate: recalc overwrites nodeUsageCache[node]
	// with a fresh NodeUsageMetrics every tick — otherwise the node-level fields get clobbered.
	// DeepCopy breaks aliasing with the ResourceList in nodeMetricsUsageCache.
	if hasNodeLevel {
		usageMetrics.CPUUsageNode = nodeLevelUsage.Cpu().DeepCopy()
		usageMetrics.MemoryUsageNode = nodeLevelUsage.Memory().DeepCopy()
		usageMetrics.HasNodeUsage = true
	}

	// Update the usage cache
	a.usageMutex.Lock()
	a.nodeUsageCache[nodeName] = usageMetrics
	a.usageMutex.Unlock()

	// Broadcast the update (merges spec + usage)
	a.broadcastUpdate(nodeName)

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":         a.config.ClusterName,
		"node":            nodeName,
		"podMetricsCount": len(podMetricsOnNode),
	}).Debug("Node usage recalculated")
}

// nodeSpecSum accumulates a node's spec from its pods' records: requests and
// limits as PodRequests/PodLimits fold them (init, native sidecar, overhead,
// pod-level resources; zero options — Pod.Spec, classic kubectl) and the
// pod count. A terminated pod, or one without summary (its bytes do not
// decode), does not count.
type nodeSpecSum struct {
	nodeName         string
	requests, limits corev1.ResourceList
	pods             int64
}

func newNodeSpecSum(nodeName string) *nodeSpecSum {
	return &nodeSpecSum{nodeName: nodeName, requests: corev1.ResourceList{}, limits: corev1.ResourceList{}}
}

// add counts record and reports whether it did.
func (s *nodeSpecSum) add(record *informer.PodRecord) bool {
	if record.Terminated() {
		return false
	}
	summary, ok := record.Summary()
	if !ok {
		return false
	}
	summary.AddRequestsInto(s.requests)
	summary.AddLimitsInto(s.limits)
	s.pods++
	return true
}

// metrics is the node's spec; capacity and allocatable come from the Node
// event and are preserved by the caller.
func (s *nodeSpecSum) metrics() *NodeSpecMetrics {
	return &NodeSpecMetrics{
		NodeName:        s.nodeName,
		LastUpdated:     time.Now(),
		Requests:        s.requests,
		Limits:          s.limits,
		PodCountCurrent: s.pods,
	}
}
