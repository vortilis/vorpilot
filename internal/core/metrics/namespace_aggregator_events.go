// Package metrics - namespace_aggregator_events.go
//
// Namespace-specific Pod event handlers for NamespaceMetricsAggregator.
// Registered on the shared Pod informer (same physical informer as MetricsAggregator).
//
// Key differences from MetricsAggregator's handlers:
// - Pending pods (nodeName=="") are INCLUDED (not skipped)
// - Pending→terminated transitions are handled explicitly
// - Delete recalculate is unconditional (not gated by nodeName)
// - Uses extractPodSpecMetrics (~0.5ms) instead of convertToPod (~11ms)
// - No podToNodeIndex — handlers use PodSpecMetrics directly
//
// Comparison helper namespaceResourcesChanged compares aggregate resource quantities
// rather than per-container comparison (more correct for namespace aggregation).
package metrics

import (
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// namespacePodEventHandler handles Pod informer events for namespace-level aggregation.
type namespacePodEventHandler struct {
	aggregator *NamespaceMetricsAggregator
}

// OnAdd is called when a pod is created.
// Unlike MetricsAggregator: does NOT skip pending pods (nodeName=="").
func (h *namespacePodEventHandler) OnAdd(obj interface{}) {
	pod, err := extractPodSpecMetrics(obj, h.aggregator.logger)
	if err != nil {
		h.aggregator.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": h.aggregator.config.ClusterName,
			"error":   err.Error(),
		}).Warn("Failed to extract pod spec metrics on add")
		return
	}

	// Skip terminated pods (same as MetricsAggregator)
	if isPodTerminatedPhase(pod.Phase) {
		return
	}

	// NO skip for nodeName=="" — pending pods are included for namespace aggregation
	h.aggregator.scheduleNamespaceRecalculate(pod.Namespace)

	h.aggregator.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":   h.aggregator.config.ClusterName,
		"pod":       pod.Namespace + "/" + pod.Name,
		"nodeName":  pod.NodeName,
		"scheduled": pod.NodeName != "",
	}).Debug("Namespace aggregator: pod added")
}

// OnUpdate is called when a pod is updated.
// Handles 3 cases:
//  1. Scheduling (pending→scheduled): shifts between pending/scheduled buckets
//  2. Resources or status changed (regardless of nodeName)
//  3. Pending→terminated: critical case that MetricsAggregator's node handler ignores
func (h *namespacePodEventHandler) OnUpdate(oldObj, newObj interface{}) {
	oldPod, err := extractPodSpecMetrics(oldObj, h.aggregator.logger)
	if err != nil {
		h.aggregator.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": h.aggregator.config.ClusterName,
			"error":   err.Error(),
		}).Warn("Failed to extract old pod spec metrics on update")
		return
	}

	newPod, err := extractPodSpecMetrics(newObj, h.aggregator.logger)
	if err != nil {
		h.aggregator.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": h.aggregator.config.ClusterName,
			"error":   err.Error(),
		}).Warn("Failed to extract new pod spec metrics on update")
		return
	}

	// Case 1: Scheduling — pod moved from pending to scheduled (or vice versa, though rare)
	needsRecalculate := oldPod.NodeName != newPod.NodeName

	// Case 2: Resources or phase changed
	if !needsRecalculate && namespaceResourcesChanged(oldPod, newPod) {
		needsRecalculate = true
	}
	if !needsRecalculate && oldPod.Phase != newPod.Phase {
		needsRecalculate = true
	}

	// Case 3: Pending→terminated (both nodeName=="")
	// This is CRITICAL: MetricsAggregator's node handler ignores this because
	// it gates on nodeName != "". Namespace handler must handle it.
	if !needsRecalculate && oldPod.NodeName == "" && newPod.NodeName == "" {
		if !isPodTerminatedPhase(oldPod.Phase) && isPodTerminatedPhase(newPod.Phase) {
			needsRecalculate = true
		}
	}

	if needsRecalculate {
		h.aggregator.scheduleNamespaceRecalculate(newPod.Namespace)
	}
}

// WantsTypedPods: compact cached pods arrive as *corev1.Pod, from
// a NamespaceSet too; the handler also takes Unstructured (kill
// switch, a set's metadata-only tombstone).
func (h *namespacePodEventHandler) WantsTypedPods() {}

// DeclinesResync: OnUpdate of a pod with itself schedules nothing (no node,
// resource or phase change), and the handler keeps no index a resync would
// repair — a recalculation reads the cache.
func (h *namespacePodEventHandler) DeclinesResync() bool { return true }

// OnDelete is called when a pod is deleted.
// UNCONDITIONAL recalculate — includes pending pods (unlike MetricsAggregator
// which only recalculates if pod was assigned to a node).
func (h *namespacePodEventHandler) OnDelete(obj interface{}) {
	obj = unwrapTombstone(obj)
	// A Delete that carries only metadata (a final-state-unknown tombstone, a
	// namespace set retracting a pod it delivered) still names the
	// namespace, which is all the recalculation needs.
	if u, ok := obj.(*unstructured.Unstructured); ok {
		if _, hasSpec := u.Object["spec"]; !hasSpec {
			if namespace := u.GetNamespace(); namespace != "" {
				h.aggregator.scheduleNamespaceRecalculate(namespace)
			}
			return
		}
	}

	pod, err := extractPodSpecMetrics(obj, h.aggregator.logger)
	if err != nil {
		h.aggregator.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": h.aggregator.config.ClusterName,
			"error":   err.Error(),
		}).Warn("Failed to extract pod spec metrics on delete")
		return
	}

	// Unconditional recalculate — both scheduled and pending pods affect namespace totals
	h.aggregator.scheduleNamespaceRecalculate(pod.Namespace)

	h.aggregator.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":  h.aggregator.config.ClusterName,
		"pod":      pod.Namespace + "/" + pod.Name,
		"nodeName": pod.NodeName,
	}).Debug("Namespace aggregator: pod deleted")
}

// ============================================================================
// COMPARISON HELPERS
// ============================================================================

// namespaceResourcesChanged compares aggregate resource quantities between old and new PodSpecMetrics.
// Returns false when container-level changes cancel out (e.g., 300m → 300m aggregate).
// More correct for namespace aggregation than per-container comparison used by MetricsAggregator.
//
// Compares: CPURequests, MemoryRequests, CPULimits, MemoryLimits,
// InitCPURequests, InitMemoryRequests.
func namespaceResourcesChanged(old, new *PodSpecMetrics) bool {
	return !quantitiesEqual(&old.CPURequests, &new.CPURequests) ||
		!quantitiesEqual(&old.MemoryRequests, &new.MemoryRequests) ||
		!quantitiesEqual(&old.CPULimits, &new.CPULimits) ||
		!quantitiesEqual(&old.MemoryLimits, &new.MemoryLimits) ||
		!quantitiesEqual(&old.InitCPURequests, &new.InitCPURequests) ||
		!quantitiesEqual(&old.InitMemoryRequests, &new.InitMemoryRequests)
}

// quantitiesEqual compares two resource.Quantity values for equality.
func quantitiesEqual(a, b *resource.Quantity) bool {
	return a.Cmp(*b) == 0
}
