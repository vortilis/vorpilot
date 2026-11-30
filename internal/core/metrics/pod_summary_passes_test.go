// pod_summary_passes_test.go — the namespace and workload passes
// over pod records keep the values the passes over decoded pods gave. A
// terminated pod, one whose bytes do not decode and (for workloads) an
// unscheduled or unowned one count nowhere; a namespace or workload with
// nothing counted is absent, not zero; a pending workload pass writes only
// its own workloads and index entries.
package metrics

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

// publishStoredPods hands the aggregator a compact cache of objects, as a
// started aggregator holds one.
func publishStoredPods(sources *podAggregatorSources, objects ...interface{}) {
	sources.pods.publish(&heldSource[informer.Source]{
		source: informer.NewTestManagedInformer(objects), release: func() {},
	})
}

func storedPod(t *testing.T, pod *corev1.Pod) *unstructured.Unstructured {
	t.Helper()
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(pod)
	require.NoError(t, err)
	u := &unstructured.Unstructured{Object: content}
	u.SetAPIVersion("v1")
	u.SetKind("Pod")
	return u
}

func webPod(namespace, name, node string, phase corev1.PodPhase, cpu string) *unstructured.Unstructured {
	u := makeUnstructuredWorkloadPod(namespace, name, node, phase, cpu, "64Mi",
		"ReplicaSet", "web-5d8f", map[string]string{"pod-template-hash": "5d8f"})
	u.SetAPIVersion("v1")
	u.SetKind("Pod")
	return u
}

func TestRecalculateAllNamespaces_CountsOnlyLiveDecodablePods(t *testing.T) {
	agg := newMinimalNamespaceAggregator(t)
	publishStoredPods(agg.sources,
		storedPod(t, makePod("live", "a", "node-1", corev1.PodRunning, "100m", "64Mi")),
		storedPod(t, makePod("live", "b", "", corev1.PodPending, "50m", "32Mi")),
		storedPod(t, makePod("done", "c", "node-1", corev1.PodSucceeded, "200m", "64Mi")),
		informer.BrokenPlacedPodForTest("broken", "d", "uid-d", "node-1"))
	agg.SetTestNamespaceSpecMetrics("gone", &NamespaceSpecMetrics{PodCountTotal: 1})

	agg.recalculateAllNamespacesOptimized()

	agg.specMutex.RLock()
	defer agg.specMutex.RUnlock()
	require.Len(t, agg.namespaceSpecCache, 1, "only a namespace with a counted pod: %v", agg.namespaceSpecCache)
	spec := agg.namespaceSpecCache["live"]
	require.NotNil(t, spec)
	assert.EqualValues(t, 2, spec.PodCountTotal)
	assert.Equal(t, "100m", spec.ScheduledCPURequests.String())
	assert.Equal(t, "50m", spec.PendingCPURequests.String())
}

func TestRecalculateAllWorkloads_CountsScheduledLiveOwnedPods(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)
	publishStoredPods(agg.sources,
		webPod("ns1", "web-5d8f-a", "node-1", corev1.PodRunning, "100m"),
		webPod("ns1", "web-5d8f-b", "node-2", corev1.PodRunning, "50m"),
		webPod("ns1", "web-5d8f-done", "node-1", corev1.PodFailed, "400m"),
		webPod("ns1", "web-5d8f-pending", "", corev1.PodPending, "800m"),
		storedPod(t, makePod("ns1", "standalone", "node-1", corev1.PodRunning, "300m", "64Mi")),
		informer.BrokenPlacedPodForTest("ns1", "broken", "uid-broken", "node-1"))
	agg.workloadSpecCache["ns1/Deployment/gone"] = &WorkloadSpecMetrics{}

	agg.recalculateAllWorkloadsOptimized()

	agg.specMutex.RLock()
	require.Len(t, agg.workloadSpecCache, 1, "%v", agg.workloadSpecCache)
	spec := agg.workloadSpecCache["ns1/Deployment/web"]
	require.NotNil(t, spec)
	assert.Equal(t, "150m", spec.CPURequests.String())
	assert.Equal(t, "128Mi", spec.MemoryRequests.String())
	agg.specMutex.RUnlock()
	agg.indexMutex.RLock()
	defer agg.indexMutex.RUnlock()
	assert.Equal(t, map[string]string{
		"ns1/web-5d8f-a": "ns1/Deployment/web", "ns1/web-5d8f-b": "ns1/Deployment/web",
	}, agg.podWorkloadIndex)
}

func TestRecalculatePendingWorkloads_WritesOnlyItsWorkloads(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)
	api := makeUnstructuredWorkloadPod("ns1", "api-77c4-a", "node-1", corev1.PodRunning, "700m", "64Mi",
		"ReplicaSet", "api-77c4", map[string]string{"pod-template-hash": "77c4"})
	api.SetAPIVersion("v1")
	api.SetKind("Pod")
	publishStoredPods(agg.sources, webPod("ns1", "web-5d8f-a", "node-1", corev1.PodRunning, "100m"), api)
	stale := &WorkloadSpecMetrics{}
	agg.workloadSpecCache["ns1/Deployment/api"] = stale
	agg.workloadSpecCache["ns1/Deployment/gone"] = &WorkloadSpecMetrics{}

	agg.recalculateWorkloadsFromPendingSet(map[string]struct{}{"ns1/Deployment/web": {}, "ns1/Deployment/gone": {}})

	agg.specMutex.RLock()
	assert.Equal(t, "100m", agg.workloadSpecCache["ns1/Deployment/web"].CPURequests.String())
	assert.NotContains(t, agg.workloadSpecCache, "ns1/Deployment/gone", "a pending workload without pods is removed")
	assert.Same(t, stale, agg.workloadSpecCache["ns1/Deployment/api"], "a workload not pending is left as it was")
	agg.specMutex.RUnlock()
	agg.indexMutex.RLock()
	defer agg.indexMutex.RUnlock()
	assert.Equal(t, map[string]string{"ns1/web-5d8f-a": "ns1/Deployment/web"}, agg.podWorkloadIndex)
}
