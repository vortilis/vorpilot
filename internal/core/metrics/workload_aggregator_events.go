// Package metrics - workload_aggregator_events.go
//
// Workload-specific Pod event handlers for WorkloadMetricsAggregator.
// Registered on the shared Pod informer (same physical informer as other aggregators).
//
// Key differences from NamespaceMetricsAggregator's handlers:
//   - started.Load() guard at step 0: drops events after Stop (started is set
//     before the handler is registered, so the initial replay passes it);
//     namespace handlers have no such guard
//   - resolveWorkloadOwner (~0.01ms) runs BEFORE extractPodSpecMetrics (~0.5ms)
//     for early exit on non-workload pods
//   - Maintains podWorkloadIndex ("ns/podName" → "ns/Kind/name")
//   - Pending pods (nodeName=="") are EXCLUDED (unlike namespace which includes them)
//   - onPodDelete calls unwrapTombstone (required: podWorkloadIndex would leak entries)
package metrics

import (
	"k8s.io/client-go/tools/cache"
)

// workloadPodEventHandler implements cache.ResourceEventHandler for workload aggregation.
type workloadPodEventHandler struct {
	aggregator *WorkloadMetricsAggregator
}

// OnAdd handles pod addition.
func (h *workloadPodEventHandler) OnAdd(obj interface{}) {
	// 0. Guard: prevent events during teardown
	if !h.aggregator.started.Load() {
		return
	}

	// 1. resolveWorkloadOwner — cheapest check first (~0.01ms)
	workloadKey := resolveWorkloadOwner(obj)
	if workloadKey == "" {
		return // non-workload pod, skip extraction
	}

	// 2. extractPodSpecMetrics (~0.5ms)
	metrics, err := extractPodSpecMetrics(obj, h.aggregator.logger)
	if err != nil || metrics == nil {
		return
	}

	// 3. Skip terminated pods
	if isPodTerminatedPhase(metrics.Phase) {
		return
	}

	// 4. Skip pending pods (only scheduled pods for workload metrics)
	if metrics.NodeName == "" {
		return
	}

	// 5. Update podWorkloadIndex
	podKey := metrics.Namespace + "/" + metrics.Name
	h.aggregator.indexMutex.Lock()
	h.aggregator.podWorkloadIndex[podKey] = workloadKey
	h.aggregator.indexMutex.Unlock()

	// 6. Schedule recalculation
	h.aggregator.scheduleWorkloadRecalculate(workloadKey)
}

// OnUpdate handles pod updates.
func (h *workloadPodEventHandler) OnUpdate(oldObj, newObj interface{}) {
	// 0. Guard: prevent events during teardown
	if !h.aggregator.started.Load() {
		return
	}

	// 1. resolveWorkloadOwner for new object — cheapest check first
	newWorkloadKey := resolveWorkloadOwner(newObj)

	// 2. Read podWorkloadIndex for old workload key (RLock)
	newPodKey := podKeyFromObj(newObj)
	h.aggregator.indexMutex.RLock()
	oldWorkloadKey := h.aggregator.podWorkloadIndex[newPodKey]
	h.aggregator.indexMutex.RUnlock()

	// 3. If both empty — neither belongs to workload, early exit
	if newWorkloadKey == "" && oldWorkloadKey == "" {
		return
	}

	// 4. extractPodSpecMetrics for both
	oldMetrics, errOld := extractPodSpecMetrics(oldObj, h.aggregator.logger)
	newMetrics, errNew := extractPodSpecMetrics(newObj, h.aggregator.logger)
	if errOld != nil || errNew != nil || oldMetrics == nil || newMetrics == nil {
		return
	}

	oldWorkloadKey = h.updateWorkloadIndex(newPodKey, newWorkloadKey, newMetrics)
	needNew, needOld := workloadRecalculationNeeds(oldWorkloadKey, newWorkloadKey, oldMetrics, newMetrics)
	h.scheduleWorkloadRecalculations(oldWorkloadKey, newWorkloadKey, needOld, needNew)
}

func (h *workloadPodEventHandler) updateWorkloadIndex(
	podKey string,
	newWorkloadKey string,
	metrics *PodSpecMetrics,
) string {
	h.aggregator.indexMutex.Lock()
	defer h.aggregator.indexMutex.Unlock()
	oldWorkloadKey := h.aggregator.podWorkloadIndex[podKey]
	if isPodTerminatedPhase(metrics.Phase) || metrics.NodeName == "" || newWorkloadKey == "" {
		delete(h.aggregator.podWorkloadIndex, podKey)
		return oldWorkloadKey
	}
	h.aggregator.podWorkloadIndex[podKey] = newWorkloadKey
	return oldWorkloadKey
}

func workloadRecalculationNeeds(
	oldWorkloadKey, newWorkloadKey string,
	oldMetrics, newMetrics *PodSpecMetrics,
) (needNew, needOld bool) {
	newTerminated := isPodTerminatedPhase(newMetrics.Phase)
	newPending := newMetrics.NodeName == ""
	oldPending := oldMetrics.NodeName == ""
	if newWorkloadKey != "" {
		needNew = oldPending && !newPending && !newTerminated
		needNew = needNew || (!oldPending && newPending)
		needNew = needNew || newTerminated
		needNew = needNew || (!newPending && !newTerminated && workloadResourcesChanged(oldMetrics, newMetrics))
	}
	if oldWorkloadKey != "" && oldWorkloadKey != newWorkloadKey {
		return true, true
	}
	return needNew, false
}

func (h *workloadPodEventHandler) scheduleWorkloadRecalculations(
	oldWorkloadKey, newWorkloadKey string,
	needOld, needNew bool,
) {
	if needNew && newWorkloadKey != "" {
		h.aggregator.scheduleWorkloadRecalculate(newWorkloadKey)
	}
	if needOld && oldWorkloadKey != "" {
		h.aggregator.scheduleWorkloadRecalculate(oldWorkloadKey)
	}
}

// WantsTypedPods: compact cached pods arrive as *corev1.Pod; the
// handler also takes Unstructured (kill switch, a NamespaceSet's metadata-only
// tombstone); a NamespaceSet hands typed pods too.
func (h *workloadPodEventHandler) WantsTypedPods() {}

// OnDelete handles pod deletion.
func (h *workloadPodEventHandler) OnDelete(obj interface{}) {
	// 0. Guard: prevent events during teardown
	if !h.aggregator.started.Load() {
		return
	}

	// 1. unwrapTombstone — REQUIRED: DeletedFinalStateUnknown arrives here
	obj = unwrapTombstone(obj)

	// 2. podKeyFromObj — NOT extractPodSpecMetrics (delete path only needs pod key)
	//    Departure from analysis Section 6.3: podKeyFromObj is 50x cheaper
	podKey := podKeyFromObj(obj)
	if podKey == "" {
		return
	}

	// 3. Look up and remove from podWorkloadIndex
	h.aggregator.indexMutex.Lock()
	workloadKey := h.aggregator.podWorkloadIndex[podKey]
	delete(h.aggregator.podWorkloadIndex, podKey)
	h.aggregator.indexMutex.Unlock()

	// 4. Schedule recalculation if pod was tracked
	if workloadKey != "" {
		h.aggregator.scheduleWorkloadRecalculate(workloadKey)
	}
}

// unwrapTombstone extracts the object from DeletedFinalStateUnknown if needed.
// Inline implementation (same pattern as manager_event_handler.go,
// endpoint_enricher.go, pod_watcher.go — 4th copy, no shared utility exists).
func unwrapTombstone(obj interface{}) interface{} {
	tombstone, ok := obj.(cache.DeletedFinalStateUnknown)
	if ok {
		if tombstone.Obj != nil {
			return tombstone.Obj
		}
	}
	return obj
}
