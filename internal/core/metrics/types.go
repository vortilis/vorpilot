// Package metrics - types.go
//
// Defines the data types for collecting and aggregating performance metrics
// from Kubernetes clusters.
//
// Key types:
// - NodeSpecMetrics: spec metrics (requests/limits/capacity) - isolated cache
// - NodeUsageMetrics: usage metrics (actual consumption) - isolated cache
// - AggregatedNodeMetrics: merged metrics for broadcast
// - NamespaceSpecMetrics: namespace-level pod spec aggregation (scheduled/pending split)
// - NamespaceUsageMetrics: namespace-level pod usage aggregation (from metrics-server)
// - AggregatedNamespaceMetrics: combined spec + usage for namespace enrichment
// - MetricsAggregatorConfig: aggregator configuration
// - ErrorCode: error codes for metrics API resilience
//
// Isolation design:
// NodeSpecMetrics and NodeUsageMetrics are kept in different caches with different
// mutexes to avoid a race condition between frequent Pod events and rare metrics polling.
//
// Used by MetricsAggregator, NamespaceMetricsAggregator and WorkloadMetricsAggregator
// to manage metrics.
package metrics

import (
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// ErrorCode is the type of an error when working with the metrics API
//
// Used for error classification and client-side handling.
// Matches the ErrorCode enum in observability.proto.
type ErrorCode int

const (
	// ErrorCodeUnspecified - unclassified error
	ErrorCodeUnspecified ErrorCode = iota

	// ErrorCodeMetricsServerUnavailable - metrics-server is unavailable
	// Causes: connection refused, timeout, no such host
	ErrorCodeMetricsServerUnavailable

	// ErrorCodeMetricsAPIError - metrics API error
	// Causes: internal server error, service unavailable (503)
	ErrorCodeMetricsAPIError

	// ErrorCodeClusterUnavailable - the cluster is unavailable
	// Causes: network issues, cluster down
	ErrorCodeClusterUnavailable

	// ErrorCodeAuthenticationFailed - authentication error
	// Causes: unauthorized (401), invalid credentials
	ErrorCodeAuthenticationFailed

	// ErrorCodePermissionDenied - insufficient permissions
	// Causes: forbidden (403), permission denied
	ErrorCodePermissionDenied
)

// NodeSpecMetrics holds metrics from Pod.Spec (requests/limits)
//
// Updated on Pod events (Add/Update/Delete) from the informer.
// Kept in a separate cache (nodeSpecCache) with a separate mutex.
//
// Update frequency: high (on every Pod change)
// Thread-safe: guarded by specMutex in MetricsAggregator
type NodeSpecMetrics struct {
	// NodeName - node name
	NodeName string

	// LastUpdated - time of the last spec metrics update
	LastUpdated time.Time

	// Requests — per-resource sum of pod requests on the node, over EVERY resource
	// type (cpu, memory, ephemeral-storage, hugepages-*, GPU, custom). Populated via
	// resource.PodRequests folded with addInto (init/native-sidecar/overhead included).
	Requests corev1.ResourceList
	// Limits — per-resource sum of pod limits on the node (same coverage as Requests).
	Limits corev1.ResourceList
	// Allocatable — node.Status.Allocatable as a full ResourceList (the % base the
	// vorp Capacity/Allocatable card needs for non-cpu/mem resources).
	Allocatable corev1.ResourceList

	// PodCountCurrent - current number of pods on the node
	// Only Running pods are counted, Succeeded/Failed are excluded
	PodCountCurrent int64

	// Capacity stays flat cpu/mem (only Allocatable goes generic).
	CPUCapacity    resource.Quantity // Node.Status.Capacity["cpu"]
	MemoryCapacity resource.Quantity // Node.Status.Capacity["memory"]
	PodsCapacity   int64             // Node.Status.Capacity["pods"]
}

// NodeUsageMetrics holds metrics from PodMetrics (usage)
//
// Updated when polling the metrics.k8s.io API (every ~30s).
// Kept in a separate cache (nodeUsageCache) with a separate mutex.
//
// Update frequency: low (on the poller schedule)
// Thread-safe: guarded by usageMutex in MetricsAggregator
type NodeUsageMetrics struct {
	// NodeName - node name
	NodeName string

	// LastUpdated - time of the last usage metrics update
	LastUpdated time.Time

	// CPUUsageTotal - sum of actual CPU usage of all pods on the node
	// Computed from PodMetrics.Containers[*].Usage["cpu"]
	// May be zero if metrics-server is unavailable
	CPUUsageTotal resource.Quantity

	// MemoryUsageTotal - sum of actual Memory usage of all pods on the node
	// Computed from PodMetrics.Containers[*].Usage["memory"]
	// May be zero if metrics-server is unavailable
	MemoryUsageTotal resource.Quantity

	// CPUUsageNode / MemoryUsageNode - node-level usage from metrics-server
	// NodeMetrics.Usage (the same source as `kubectl top nodes`). Unlike
	// *UsageTotal (sum of pod container usage) it includes the node's system overhead
	// (kubelet, runtime, kernel, non-pod processes). A separate value, NOT a replacement.
	CPUUsageNode    resource.Quantity
	MemoryUsageNode resource.Quantity

	// HasNodeUsage - true if the node had a node-level sample in this recalculation.
	// Absence ≠ zero: without a sample the node-level keys are not emitted.
	HasNodeUsage bool
}

// AggregatedNodeMetrics holds aggregated metrics for a single node
//
// Includes:
// - Requests/Limits from Pod.Spec.Containers[].Resources
// - Usage from PodMetrics (metrics-server)
// - Capacity/Allocatable from Node.Status
// - Current number of pods
//
// Thread-safe: used only inside MetricsAggregator under a mutex
type AggregatedNodeMetrics struct {
	// NodeName - node name
	NodeName string

	// LastUpdated - time of the last metrics update
	LastUpdated time.Time

	// Spec (generic maps — mirror NodeSpecMetrics)
	// Requests/Limits sum pod requests/limits over EVERY resource type; Allocatable
	// carries node.Status.Allocatable as a full ResourceList.
	Requests    corev1.ResourceList
	Limits      corev1.ResourceList
	Allocatable corev1.ResourceList

	// CPUUsageTotal - sum of actual CPU usage of all pods on the node
	// Computed from PodMetrics.Containers[*].Usage["cpu"]
	// May be zero if metrics-server is unavailable
	CPUUsageTotal resource.Quantity

	// MemoryUsageTotal - sum of actual Memory usage of all pods on the node
	// Computed from PodMetrics.Containers[*].Usage["memory"]
	// May be zero if metrics-server is unavailable
	MemoryUsageTotal resource.Quantity

	// CPUUsageNode / MemoryUsageNode - node-level usage (metrics-server NodeMetrics.Usage,
	// = `kubectl top nodes`). Includes system overhead; a separate value from *UsageTotal.
	// Emitted only when HasNodeUsage=true.
	CPUUsageNode    resource.Quantity
	MemoryUsageNode resource.Quantity
	HasNodeUsage    bool

	// PodCountCurrent - current number of pods on the node
	// Only Running pods are counted, Succeeded/Failed are excluded
	PodCountCurrent int64

	// Capacity stays flat cpu/mem (only Allocatable goes generic).
	CPUCapacity    resource.Quantity // Node.Status.Capacity["cpu"]
	MemoryCapacity resource.Quantity // Node.Status.Capacity["memory"]
	PodsCapacity   int64             // Node.Status.Capacity["pods"]
}

// MetricsAggregatorConfig holds the configuration of MetricsAggregator
//
// Used when creating an aggregator via NewMetricsAggregator
type MetricsAggregatorConfig struct {
	// ClusterName - name of the cluster metrics are collected for
	ClusterName string

	// UpdateBufferSize - buffer size of the update channels
	// Protects against slow clients
	// Default: 100
	UpdateBufferSize int

	// EnableMetricsServer - whether to try to use metrics-server
	// If false, usage metrics are always zero
	// Default: true
	EnableMetricsServer bool

	// DebounceInterval - debounce interval for bursts of events
	// Events within this interval are grouped
	// Default: 100ms
	DebounceInterval time.Duration
}

// DefaultMetricsAggregatorConfig returns the default configuration
func DefaultMetricsAggregatorConfig(clusterName string) *MetricsAggregatorConfig {
	return &MetricsAggregatorConfig{
		ClusterName:         clusterName,
		UpdateBufferSize:    500, // Increased for the streaming snapshot (covers 95% of clusters)
		EnableMetricsServer: true,
		DebounceInterval:    100 * time.Millisecond,
	}
}

// ============================================================================
// NAMESPACE METRICS TYPES
// ============================================================================

// NamespaceSpecMetrics holds aggregated pod spec data per namespace.
// Split by scheduled (nodeName != "") vs pending (nodeName == "") pods.
//
// Updated on Pod events (Add/Update/Delete) from the shared Pod informer.
// Kept in namespaceSpecCache with a separate specMutex.
type NamespaceSpecMetrics struct {
	PodCountTotal     int64
	PodCountScheduled int64
	PodCountPending   int64

	// Regular container requests — scheduled pods
	ScheduledCPURequests    resource.Quantity
	ScheduledMemoryRequests resource.Quantity

	// Regular container requests — pending pods
	PendingCPURequests    resource.Quantity
	PendingMemoryRequests resource.Quantity

	// Init container requests — scheduled pods
	ScheduledInitCPURequests    resource.Quantity
	ScheduledInitMemoryRequests resource.Quantity

	// Init container requests — pending pods
	PendingInitCPURequests    resource.Quantity
	PendingInitMemoryRequests resource.Quantity
}

// NamespaceUsageMetrics holds aggregated CPU/memory usage per namespace
// from metrics-server PodMetrics.
//
// Updated when polling the metrics.k8s.io API (every ~30s).
// Kept in namespaceUsageCache with a separate usageMutex.
type NamespaceUsageMetrics struct {
	CPUUsageTotal    resource.Quantity
	MemoryUsageTotal resource.Quantity
}

// AggregatedNamespaceMetrics combines spec + usage for public API.
// Uses pointer composition (unlike flat AggregatedNodeMetrics) because:
//   - Spec nil = no pods in namespace (aggregator doesn't know about this namespace)
//   - Usage nil = metrics-server unavailable or no PodMetrics data
//   - Caller (enricher) checks nil to decide whether to enrich or skip
type AggregatedNamespaceMetrics struct {
	Spec  *NamespaceSpecMetrics
	Usage *NamespaceUsageMetrics
}

// ============================================================================
// WORKLOAD METRICS TYPES
// ============================================================================

// WorkloadSpecMetrics holds aggregated pod spec data for a workload
// (Deployment, DaemonSet, or StatefulSet).
// Only includes scheduled pods (nodeName != "") — pending pods excluded.
// KEP-753 sidecar containers (initContainers with restartPolicy=Always)
// are classified as regular containers by extractPodSpecMetrics and their
// requests are included in CPURequests/MemoryRequests.
type WorkloadSpecMetrics struct {
	CPURequests    resource.Quantity // sum of container CPU requests
	MemoryRequests resource.Quantity // sum of container memory requests
}

// WorkloadUsageMetrics holds aggregated CPU/memory usage per workload
// from metrics-server PodMetrics.
type WorkloadUsageMetrics struct {
	CPUUsage    resource.Quantity // sum of container CPU usage
	MemoryUsage resource.Quantity // sum of container memory usage
}

// AggregatedWorkloadMetrics combines spec + usage for public API.
// Pointer composition (same as AggregatedNamespaceMetrics):
//   - Spec nil → workload unknown (no scheduled pods, or aggregator not started)
//   - Usage nil → metrics-server unavailable
type AggregatedWorkloadMetrics struct {
	Spec  *WorkloadSpecMetrics
	Usage *WorkloadUsageMetrics
}
