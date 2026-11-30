// Package metrics - event_handlers.go
//
// Implements event handlers that process events from Kubernetes informers
// and aggregate performance metrics.
//
// Event handlers:
// - podEventHandler: handles Pod events (Add/Update/Delete)
// - nodeEventHandler: handles Node events (Update)
//
// Aggregation:
//   - requests/limits from Pod.Spec.Containers[*].Resources
//   - capacity/allocatable from Node.Status
//   - usage comes from the MetricsPoller (recalculateNodesBatch); the PodMetrics /
//     NodeMetrics informer handlers were never wired (removed)
//
// Thread-safety: uses a mutex to guard the cache and index
package metrics

import (
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/cache"
	resourcehelper "k8s.io/component-helpers/resource"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// podEventHandler handles events of the Pod informer
type podEventHandler struct {
	aggregator *MetricsAggregator
}

// OnAdd is called when a pod is created
func (h *podEventHandler) OnAdd(obj interface{}) {
	pod, err := h.convertToPod(obj)
	if err != nil {
		h.aggregator.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Warn("Failed to convert pod on add")
		return
	}

	h.aggregator.onPodAdd(pod)
}

// OnUpdate is called when a pod is updated
func (h *podEventHandler) OnUpdate(oldObj, newObj interface{}) {
	oldPod, err := h.convertToPod(oldObj)
	if err != nil {
		h.aggregator.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Warn("Failed to convert old pod on update")
		return
	}

	newPod, err := h.convertToPod(newObj)
	if err != nil {
		h.aggregator.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Warn("Failed to convert new pod on update")
		return
	}

	h.aggregator.onPodUpdate(oldPod, newPod)
}

// OnDelete is called when a pod is deleted
func (h *podEventHandler) OnDelete(obj interface{}) {
	pod, err := h.convertToPod(obj)
	if err != nil {
		h.aggregator.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Warn("Failed to convert pod on delete")
		return
	}

	h.aggregator.onPodDelete(pod)
}

// WantsTypedPods: compact cached pods arrive as *corev1.Pod.
func (h *podEventHandler) WantsTypedPods() {}

// convertToPod converts unstructured to Pod
func (h *podEventHandler) convertToPod(obj interface{}) (*corev1.Pod, error) {
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = tombstone.Obj
	}
	// Typed delivery (informer.TypedPodHandler) or a typed test fixture.
	if pod, ok := obj.(*corev1.Pod); ok {
		return pod, nil
	}

	// Convert from unstructured
	unstructuredObj, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return nil, fmt.Errorf("expected *unstructured.Unstructured, got %T", obj)
	}

	pod := &corev1.Pod{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(unstructuredObj.Object, pod); err != nil {
		return nil, fmt.Errorf("failed to convert to Pod: %w", err)
	}

	return pod, nil
}

// nodeEventHandler handles events of the Node informer
type nodeEventHandler struct {
	aggregator *MetricsAggregator
}

// OnAdd is called when a node is created
func (h *nodeEventHandler) OnAdd(obj interface{}) {
	node, err := h.convertToNode(obj)
	if err != nil {
		h.aggregator.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Warn("Failed to convert node on add")
		return
	}

	h.aggregator.onNodeUpdate(node)
}

// OnUpdate is called when a node is updated
func (h *nodeEventHandler) OnUpdate(oldObj, newObj interface{}) {
	node, err := h.convertToNode(newObj)
	if err != nil {
		h.aggregator.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Warn("Failed to convert node on update")
		return
	}

	h.aggregator.onNodeUpdate(node)
}

// OnDelete is called when a node is deleted
func (h *nodeEventHandler) OnDelete(obj interface{}) {
	// On node deletion, clear its metrics
	node, err := h.convertToNode(obj)
	if err != nil {
		h.aggregator.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Warn("Failed to convert node on delete")
		return
	}

	h.aggregator.onNodeDelete(node)
}

// convertToNode converts unstructured to Node
func (h *nodeEventHandler) convertToNode(obj interface{}) (*corev1.Node, error) {
	if node, ok := obj.(*corev1.Node); ok {
		return node, nil
	}

	unstructuredObj, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return nil, fmt.Errorf("expected *unstructured.Unstructured, got %T", obj)
	}

	node := &corev1.Node{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(unstructuredObj.Object, node); err != nil {
		return nil, fmt.Errorf("failed to convert to Node: %w", err)
	}

	return node, nil
}

// onPodAdd handles a pod being added
func (a *MetricsAggregator) onPodAdd(pod *corev1.Pod) {
	// Skip pods without nodeName (pending)
	if pod.Spec.NodeName == "" {
		return
	}

	// Skip terminated pods
	if isPodTerminated(pod) {
		return
	}

	// Update the pod -> node index
	a.indexMutex.Lock()
	a.podToNodeIndex[string(pod.UID)] = pod.Spec.NodeName
	a.indexMutex.Unlock()

	// Schedule a debounced metrics recalculation for the node
	a.scheduleRecalculate(pod.Spec.NodeName)

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
		"pod":     pod.Namespace + "/" + pod.Name,
		"node":    pod.Spec.NodeName,
	}).Debug("Pod added")
}

// onPodUpdate handles a pod update
func (a *MetricsAggregator) onPodUpdate(oldPod, newPod *corev1.Pod) {
	oldNodeName := oldPod.Spec.NodeName
	newNodeName := newPod.Spec.NodeName

	// Update the index
	a.indexMutex.Lock()
	if newNodeName == "" {
		delete(a.podToNodeIndex, string(newPod.UID))
	} else {
		a.podToNodeIndex[string(newPod.UID)] = newNodeName
	}
	a.indexMutex.Unlock()

	// Determine which nodes are affected
	affectedNodes := make(map[string]bool)

	// If the pod moved to another node
	if oldNodeName != newNodeName {
		if oldNodeName != "" {
			affectedNodes[oldNodeName] = true
		}
		if newNodeName != "" && !isPodTerminated(newPod) {
			affectedNodes[newNodeName] = true
		}
	} else if newNodeName != "" {
		// The pod stayed on the same node, but resources or status may have changed
		if resourcesChanged(oldPod, newPod) || statusChanged(oldPod, newPod) {
			affectedNodes[newNodeName] = true
		}
	}

	// Schedule a debounced metrics recalculation for the affected nodes
	for nodeName := range affectedNodes {
		a.scheduleRecalculate(nodeName)
	}
}

// onPodDelete handles a pod being deleted
func (a *MetricsAggregator) onPodDelete(pod *corev1.Pod) {
	// Remove from the index
	a.indexMutex.Lock()
	nodeName := a.podToNodeIndex[string(pod.UID)]
	delete(a.podToNodeIndex, string(pod.UID))
	a.indexMutex.Unlock()

	// If the pod was on a node, schedule a debounced metrics recalculation
	if nodeName != "" {
		a.scheduleRecalculate(nodeName)
	}

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
		"pod":     pod.Namespace + "/" + pod.Name,
		"node":    nodeName,
	}).Debug("Pod deleted")
}

// onNodeUpdate handles a node update
func (a *MetricsAggregator) onNodeUpdate(node *corev1.Node) {
	// Update capacity/allocatable in the spec cache
	a.specMutex.Lock()
	specMetrics, exists := a.nodeSpecCache[node.Name]
	if !exists {
		// Create a new entry if there is none
		specMetrics = &NodeSpecMetrics{
			NodeName: node.Name,
		}
		a.nodeSpecCache[node.Name] = specMetrics
	}

	// Update capacity (flat cpu/mem) + allocatable (generic map)
	specMetrics.CPUCapacity = node.Status.Capacity[corev1.ResourceCPU]
	specMetrics.MemoryCapacity = node.Status.Capacity[corev1.ResourceMemory]
	if podsCapacity, ok := node.Status.Capacity[corev1.ResourcePods]; ok {
		specMetrics.PodsCapacity = podsCapacity.Value()
	}
	// Allocatable as a full ResourceList — the % base the vorp Capacity/Allocatable
	// card needs for non-cpu/mem resources. Deep-copy so we don't alias the Node.
	specMetrics.Allocatable = node.Status.Allocatable.DeepCopy()

	specMetrics.LastUpdated = time.Now()
	a.specMutex.Unlock()

	// Broadcast the update (merges spec + usage)
	a.broadcastUpdate(node.Name)

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
		"node":    node.Name,
	}).Debug("Node updated")
}

// onNodeDelete handles a node being deleted
func (a *MetricsAggregator) onNodeDelete(node *corev1.Node) {
	// 1. Remove from both caches
	a.specMutex.Lock()
	delete(a.nodeSpecCache, node.Name)
	a.specMutex.Unlock()

	a.usageMutex.Lock()
	delete(a.nodeUsageCache, node.Name)
	a.usageMutex.Unlock()

	// 2. Clear the indexes of this node's pods
	a.indexMutex.Lock()

	// Collect the UIDs of pods on the deleted node
	podsToDelete := make([]string, 0)
	for podUID, nodeName := range a.podToNodeIndex {
		if nodeName == node.Name {
			podsToDelete = append(podsToDelete, podUID)
		}
	}

	// Remove from podToNodeIndex
	for _, podUID := range podsToDelete {
		delete(a.podToNodeIndex, podUID)
	}

	// Clear podMetricsCache of this node's pods
	// Look up by namespace/name through podToNodeIndex (already cleared, but metrics may remain)
	keysToDelete := make([]string, 0)
	for key, pm := range a.podMetricsCache {
		// Check by UID or through the informer
		found := false
		for _, podUID := range podsToDelete {
			if string(pm.UID) == podUID {
				found = true
				break
			}
		}
		if found {
			keysToDelete = append(keysToDelete, key)
		}
	}

	for _, key := range keysToDelete {
		delete(a.podMetricsCache, key)
	}

	a.indexMutex.Unlock()

	// 3. Send the deletion event to all subscribers
	a.broadcastNodeDeletion(node.Name)

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":          a.config.ClusterName,
		"node":             node.Name,
		"podsCleanedUp":    len(podsToDelete),
		"metricsCleanedUp": len(keysToDelete),
	}).Info("Node deleted - cache and indexes cleaned up")
}

// isPodTerminated reports whether a pod is in a terminated state
func isPodTerminated(pod *corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
}

// resourcesChanged reports whether a pod's effective requests or limits changed.
// Compares the whole-pod PodRequests/PodLimits ResourceLists (map-equality), which
// fold regular containers, classic-init (max), native sidecars (KEP-753) and
// Pod.Spec.Overhead — so init/sidecar/overhead/non-cpu-mem edits are all detected.
func resourcesChanged(oldPod, newPod *corev1.Pod) bool {
	opts := resourcehelper.PodResourcesOptions{}
	if !resourceListsEqual(resourcehelper.PodRequests(oldPod, opts), resourcehelper.PodRequests(newPod, opts)) {
		return true
	}
	if !resourceListsEqual(resourcehelper.PodLimits(oldPod, opts), resourcehelper.PodLimits(newPod, opts)) {
		return true
	}
	return false
}

// resourceListsEqual reports whether two ResourceLists have identical keysets and
// per-key quantities (order-independent).
func resourceListsEqual(a, b corev1.ResourceList) bool {
	if len(a) != len(b) {
		return false
	}
	for name, qa := range a {
		qb, ok := b[name]
		if !ok || qa.Cmp(qb) != 0 {
			return false
		}
	}
	return true
}

// statusChanged reports whether a pod's status changed (terminated/running)
func statusChanged(oldPod, newPod *corev1.Pod) bool {
	return oldPod.Status.Phase != newPod.Status.Phase
}
