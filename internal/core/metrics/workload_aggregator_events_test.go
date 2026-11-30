// Package metrics - workload_aggregator_events_test.go
//
// Unit tests for WorkloadMetricsAggregator — Part 2: Events & Lifecycle.
// - Events (pod add/update/delete, tombstone unwrap, non-workload early exit)
// - Debounce coalescing (multiple events → single recalculate)
// - Reference counting, state transitions, deep copy safety, callbacks
// - Helper functions (podKeyFromObj, unwrapTombstone)
//
// Part 1 (ownership, aggregation): workload_aggregator_test.go
package metrics

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/cache"
)

// ============================================================================
// 1. EVENT HANDLERS
// ============================================================================

func TestWorkloadAggregator_EventHandler_OnAdd_WorkloadPod(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)
	agg.started.Store(true)
	handler := &workloadPodEventHandler{aggregator: agg}

	pod := makeUnstructuredWorkloadPod("ns1", "nginx-abc-pod1", "node1", corev1.PodRunning, "100m", "128Mi",
		"ReplicaSet", "nginx-abc", map[string]string{"pod-template-hash": "abc"})

	handler.OnAdd(pod)

	agg.indexMutex.RLock()
	wk := agg.podWorkloadIndex["ns1/nginx-abc-pod1"]
	agg.indexMutex.RUnlock()
	assert.Equal(t, "ns1/Deployment/nginx", wk)

	agg.debounceMutex.Lock()
	_, hasPending := agg.pendingWorkloads["ns1/Deployment/nginx"]
	agg.debounceMutex.Unlock()
	assert.True(t, hasPending)
}

func TestWorkloadAggregator_EventHandler_OnAdd_NonWorkloadPod(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)
	agg.started.Store(true)
	handler := &workloadPodEventHandler{aggregator: agg}

	pod := &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{"namespace": "ns1", "name": "standalone"},
		"spec":     map[string]interface{}{"nodeName": "node1", "containers": []interface{}{}},
		"status":   map[string]interface{}{"phase": string(corev1.PodRunning)},
	}}

	handler.OnAdd(pod)

	agg.indexMutex.RLock()
	assert.Empty(t, agg.podWorkloadIndex)
	agg.indexMutex.RUnlock()

	agg.debounceMutex.Lock()
	assert.Empty(t, agg.pendingWorkloads)
	agg.debounceMutex.Unlock()
}

func TestWorkloadAggregator_EventHandler_OnUpdate_SchedulingTransition(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)
	agg.started.Store(true)
	handler := &workloadPodEventHandler{aggregator: agg}

	labels := map[string]string{"pod-template-hash": "abc"}

	oldPod := makeUnstructuredWorkloadPod("ns1", "nginx-abc-pod1", "", corev1.PodPending, "100m", "128Mi",
		"ReplicaSet", "nginx-abc", labels)
	newPod := makeUnstructuredWorkloadPod("ns1", "nginx-abc-pod1", "node1", corev1.PodRunning, "100m", "128Mi",
		"ReplicaSet", "nginx-abc", labels)

	handler.OnUpdate(oldPod, newPod)

	agg.debounceMutex.Lock()
	_, hasPending := agg.pendingWorkloads["ns1/Deployment/nginx"]
	agg.debounceMutex.Unlock()
	assert.True(t, hasPending, "Pending→Scheduled transition should trigger recalculate")

	agg.indexMutex.RLock()
	wk := agg.podWorkloadIndex["ns1/nginx-abc-pod1"]
	agg.indexMutex.RUnlock()
	assert.Equal(t, "ns1/Deployment/nginx", wk)
}

func TestWorkloadAggregator_EventHandler_OnUpdate_OwnerChange(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)
	agg.started.Store(true)
	handler := &workloadPodEventHandler{aggregator: agg}

	agg.indexMutex.Lock()
	agg.podWorkloadIndex["ns1/pod1"] = "ns1/DaemonSet/old-owner"
	agg.indexMutex.Unlock()

	oldPod := makeUnstructuredWorkloadPod("ns1", "pod1", "node1", corev1.PodRunning, "100m", "128Mi",
		"DaemonSet", "old-owner", nil)
	newPod := makeUnstructuredWorkloadPod("ns1", "pod1", "node1", corev1.PodRunning, "100m", "128Mi",
		"DaemonSet", "new-owner", nil)

	handler.OnUpdate(oldPod, newPod)

	agg.debounceMutex.Lock()
	_, hasOld := agg.pendingWorkloads["ns1/DaemonSet/old-owner"]
	_, hasNew := agg.pendingWorkloads["ns1/DaemonSet/new-owner"]
	agg.debounceMutex.Unlock()
	assert.True(t, hasOld, "Old owner should be recalculated")
	assert.True(t, hasNew, "New owner should be recalculated")
}

func TestWorkloadAggregator_EventHandler_OnDelete_TombstoneUnwrap(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)
	agg.started.Store(true)
	handler := &workloadPodEventHandler{aggregator: agg}

	agg.indexMutex.Lock()
	agg.podWorkloadIndex["ns1/pod1"] = "ns1/Deployment/nginx"
	agg.indexMutex.Unlock()

	innerPod := &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{"namespace": "ns1", "name": "pod1"},
		"spec":     map[string]interface{}{"nodeName": "node1"},
		"status":   map[string]interface{}{"phase": string(corev1.PodRunning)},
	}}
	tombstone := cache.DeletedFinalStateUnknown{
		Key: "ns1/pod1",
		Obj: innerPod,
	}

	handler.OnDelete(tombstone)

	agg.indexMutex.RLock()
	_, exists := agg.podWorkloadIndex["ns1/pod1"]
	agg.indexMutex.RUnlock()
	assert.False(t, exists, "Pod should be removed from index after delete")

	agg.debounceMutex.Lock()
	_, hasPending := agg.pendingWorkloads["ns1/Deployment/nginx"]
	agg.debounceMutex.Unlock()
	assert.True(t, hasPending, "Workload should be scheduled for recalculation")
}

func TestWorkloadAggregator_EventHandler_OnAdd_NotStarted(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)
	handler := &workloadPodEventHandler{aggregator: agg}

	pod := makeUnstructuredWorkloadPod("ns1", "pod1", "node1", corev1.PodRunning, "100m", "128Mi",
		"DaemonSet", "node-exporter", nil)

	handler.OnAdd(pod)

	agg.indexMutex.RLock()
	assert.Empty(t, agg.podWorkloadIndex, "Guard should prevent processing when not started")
	agg.indexMutex.RUnlock()
}

// ============================================================================
// 2. DEBOUNCE COALESCING
// ============================================================================

func TestWorkloadAggregator_Debounce_Coalescing(t *testing.T) {
	agg := newStartedWorkloadAggregator(t, 50*time.Millisecond,
		makeWorkloadPod("ns1", "nginx-abc-pod1", "node1", corev1.PodRunning, "100m", "128Mi",
			"ReplicaSet", "nginx-abc", map[string]string{"pod-template-hash": "abc"}),
	)
	defer func() { _ = agg.Stop() }()

	var broadcastCount int32
	agg.SetOnWorkloadMetricsChanged(func(_ string) {
		atomic.AddInt32(&broadcastCount, 1)
	})

	for i := 0; i < 10; i++ {
		agg.scheduleWorkloadRecalculate("ns1/Deployment/nginx")
	}

	time.Sleep(200 * time.Millisecond)

	count := atomic.LoadInt32(&broadcastCount)
	assert.Equal(t, int32(1), count, "10 events should coalesce into 1 flush")
}

// ============================================================================
// 3. REFERENCE COUNTING
// ============================================================================

func TestWorkloadAggregator_RefCount(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)

	assert.Equal(t, int32(1), agg.GetRefCount())

	agg.IncrementRefCount()
	assert.Equal(t, int32(2), agg.GetRefCount())

	agg.DecrementRefCount()
	assert.Equal(t, int32(1), agg.GetRefCount())

	agg.DecrementRefCount()
	assert.Equal(t, int32(0), agg.GetRefCount())
}

// ============================================================================
// 4. STATE TRANSITIONS
// ============================================================================

func TestWorkloadAggregator_StateTransitions(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)
	agg.setState(AggregatorStateRunning)

	invalidated, wasRunning := invalidatePodAggregator(agg)
	assert.True(t, invalidated)
	assert.True(t, wasRunning, "RUNNING → INVALIDATING")
	assert.Equal(t, AggregatorStateInvalidating, agg.GetState())

	invalidated, wasRunning = invalidatePodAggregator(agg)
	assert.True(t, invalidated)
	assert.False(t, wasRunning, "INVALIDATING again: no second error callback")
}

// ============================================================================
// 5. DEEP COPY SAFETY
// ============================================================================

func TestWorkloadAggregator_CopyPreventsMutation(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)

	agg.specMutex.Lock()
	agg.workloadSpecCache["ns1/Deployment/web"] = &WorkloadSpecMetrics{
		CPURequests:    resource.MustParse("300m"),
		MemoryRequests: resource.MustParse("512Mi"),
	}
	agg.specMutex.Unlock()

	m := agg.GetMetricsForWorkload("ns1/Deployment/web")
	require.NotNil(t, m)

	m.Spec.CPURequests.Add(resource.MustParse("1"))

	agg.specMutex.RLock()
	orig := agg.workloadSpecCache["ns1/Deployment/web"]
	agg.specMutex.RUnlock()

	assert.Equal(t, "300m", orig.CPURequests.String(), "Original should be unchanged after mutation")
}

// ============================================================================
// 6. CALLBACKS
// ============================================================================

func TestWorkloadAggregator_Callbacks_SetAndClear(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)

	var changed bool
	var errored bool
	var recovered bool

	agg.SetOnWorkloadMetricsChanged(func(_ string) { changed = true })
	agg.SetOnMetricsError(func(_ error) { errored = true })
	agg.SetOnMetricsRecovery(func() { recovered = true })

	agg.broadcastWorkloadUpdate("ns1/Deployment/web")
	assert.True(t, changed)

	agg.subMutex.RLock()
	onError := agg.onMetricsError
	onRecovery := agg.onMetricsRecovery
	agg.subMutex.RUnlock()
	onError(nil)
	onRecovery()
	assert.True(t, errored)
	assert.True(t, recovered)

	agg.ClearCallbacks()
	agg.subMutex.RLock()
	assert.Nil(t, agg.onWorkloadMetricsChanged)
	assert.Nil(t, agg.onMetricsError)
	assert.Nil(t, agg.onMetricsRecovery)
	agg.subMutex.RUnlock()
}

// ============================================================================
// 7. HELPER FUNCTIONS
// ============================================================================

func TestPodKeyFromObj(t *testing.T) {
	t.Run("valid pod", func(t *testing.T) {
		pod := &unstructured.Unstructured{Object: map[string]interface{}{
			"metadata": map[string]interface{}{"namespace": "ns1", "name": "pod1"},
		}}
		assert.Equal(t, "ns1/pod1", podKeyFromObj(pod))
	})

	t.Run("missing namespace", func(t *testing.T) {
		pod := &unstructured.Unstructured{Object: map[string]interface{}{
			"metadata": map[string]interface{}{"name": "pod1"},
		}}
		assert.Equal(t, "", podKeyFromObj(pod))
	})

	t.Run("non-unstructured", func(t *testing.T) {
		assert.Equal(t, "", podKeyFromObj("not-a-pod"))
	})
}

func TestUnwrapTombstone(t *testing.T) {
	t.Run("regular object", func(t *testing.T) {
		obj := &unstructured.Unstructured{}
		assert.Equal(t, obj, unwrapTombstone(obj))
	})

	t.Run("tombstone with object", func(t *testing.T) {
		inner := &unstructured.Unstructured{}
		tombstone := cache.DeletedFinalStateUnknown{Obj: inner}
		assert.Equal(t, inner, unwrapTombstone(tombstone))
	})

	t.Run("tombstone with nil object", func(t *testing.T) {
		tombstone := cache.DeletedFinalStateUnknown{Obj: nil}
		result := unwrapTombstone(tombstone)
		assert.Equal(t, tombstone, result)
	})
}
