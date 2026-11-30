// pod_placement_metrics_test.go — the aggregators on the compact
// pods' placement. recalculateNode takes only its node's pods (terminated ones
// dropped, a phase this build does not know kept), and namespace usage counts
// a pod metric while its pod is cached and not terminated.
package metrics

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

func placedPod(name, node, phase, cpu string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]interface{}{"name": name, "namespace": "ns", "uid": "uid-" + name},
		"spec": map[string]interface{}{
			"nodeName": node,
			"containers": []interface{}{map[string]interface{}{
				"name": "app", "resources": map[string]interface{}{"requests": map[string]interface{}{"cpu": cpu}},
			}},
		},
		"status": map[string]interface{}{"phase": phase},
	}}
}

func TestRecalculateNode_TakesItsNodesLivePodsFromTheCompactCache(t *testing.T) {
	agg, err := NewTestAggregator("c1", testLogger())
	require.NoError(t, err)
	agg.pods.publish(&heldSource[*informer.ManagedInformer]{source: informer.NewTestManagedInformer([]interface{}{
		placedPod("running", "node-1", "Running", "100m"),
		placedPod("done", "node-1", "Succeeded", "200m"),         // terminated: dropped
		placedPod("new-phase", "node-1", "SomethingNew", "300m"), // unknown phase: not terminated
		placedPod("elsewhere", "node-2", "Running", "400m"),
		informer.BrokenPlacedPodForTest("ns", "broken", "uid-broken", "node-1"), // does not decode: skipped
	}), release: func() {}})

	agg.recalculateNode("node-1")

	agg.specMutex.RLock()
	spec := agg.nodeSpecCache["node-1"]
	agg.specMutex.RUnlock()
	require.NotNil(t, spec)
	assert.EqualValues(t, 2, spec.PodCountCurrent)
	assert.Equal(t, "400m", spec.Requests.Cpu().String())
}

// The full pass reads pod records — UID, node and phase without
// decoding — and rebuilds podToNodeIndex from them as it did from decoded
// pods: scheduled, live pods only.
func TestRecalculateAllNodes_RebuildsTheIndexFromRecords(t *testing.T) {
	agg, err := NewTestAggregator("c1", testLogger())
	require.NoError(t, err)
	agg.pods.publish(&heldSource[*informer.ManagedInformer]{source: informer.NewTestManagedInformer([]interface{}{
		placedPod("running", "node-1", "Running", "100m"),
		placedPod("other", "node-2", "Running", "200m"),
		placedPod("done", "node-1", "Succeeded", "300m"),                        // terminated: not indexed, not counted
		placedPod("pending", "", "Pending", "400m"),                             // unscheduled: not indexed
		informer.BrokenPlacedPodForTest("ns", "broken", "uid-broken", "node-1"), // does not decode: neither
	}), release: func() {}})

	agg.recalculateAllNodesOptimized([]string{"node-1", "node-2"})

	agg.indexMutex.RLock()
	index := agg.podToNodeIndex
	agg.indexMutex.RUnlock()
	assert.Equal(t, map[string]string{"uid-running": "node-1", "uid-other": "node-2"}, index)
	agg.specMutex.RLock()
	defer agg.specMutex.RUnlock()
	assert.EqualValues(t, 1, agg.nodeSpecCache["node-1"].PodCountCurrent)
	assert.Equal(t, "100m", agg.nodeSpecCache["node-1"].Requests.Cpu().String())
	assert.Equal(t, "200m", agg.nodeSpecCache["node-2"].Requests.Cpu().String())
}

func TestIncludePodUsage_OnPlacements(t *testing.T) {
	metric := func(name string) *metricsv1beta1.PodMetrics {
		return &metricsv1beta1.PodMetrics{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"}}
	}
	assert.True(t, includePodUsage(metric("any"), nil), "no pod source: every metric counts")

	placements := informer.PodPlacements(informer.NewTestManagedInformer([]interface{}{
		placedPod("running", "node-1", "Running", "100m"),
		placedPod("done", "node-1", "Failed", "100m"),
	}))
	assert.True(t, includePodUsage(metric("running"), placements))
	assert.False(t, includePodUsage(metric("done"), placements), "a terminated pod's metric is left out")
	assert.False(t, includePodUsage(metric("gone"), placements), "a pod no longer cached is left out")
}
