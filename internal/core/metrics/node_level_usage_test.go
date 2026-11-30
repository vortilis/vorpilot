// Package metrics - node_level_usage_test.go
//
// Characterization tests for node-level usage (CPUUsageNode/MemoryUsageNode).
// Node-level usage is the metrics-server NodeMetrics.Usage sample (= `kubectl top
// nodes`) — it includes system overhead and is DISTINCT from the pod-summed
// CPUUsageTotal/MemoryUsageTotal. These tests pin:
//   - recalculateNodeUsage reads it from nodeMetricsUsageCache and sets it + the
//     HasNodeUsage presence flag, independently of the pod-sum;
//   - absence of a node-level sample leaves HasNodeUsage=false (absence ≠ zero);
//   - the fields propagate through mergeNodeMetrics into AggregatedNodeMetrics.
package metrics

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// newStartedTestAggregator builds a MetricsAggregator marked started+running with
// metrics-server available — enough to drive recalculateNodeUsage without informers
// (empty podMetricsCache → pod-sum 0; no pods informer → node filter skipped).
func newStartedTestAggregator(t *testing.T) *MetricsAggregator {
	t.Helper()
	logger := newTestLogger(t)
	pool := newTestInformerPool(t)
	config := DefaultMetricsAggregatorConfig("test-cluster")

	agg, err := NewMetricsAggregator(config, pool, newTestClusterManager(), newTestPollerPool(t), logger)
	require.NoError(t, err)

	agg.started.Store(true)
	agg.setState(AggregatorStateRunning)
	return agg
}

// TestRecalculateNodeUsage_NodeLevel_SetFromCache pins that recalculateNodeUsage
// pulls node-level usage from nodeMetricsUsageCache and that it is independent of
// the pod-summed usage (which stays 0 here — no pods).
func TestRecalculateNodeUsage_NodeLevel_SetFromCache(t *testing.T) {
	agg := newStartedTestAggregator(t)

	// Seed the raw node-level poll data (as onMetricsUpdate would from NodeMetrics.Usage).
	agg.indexMutex.Lock()
	agg.nodeMetricsUsageCache["node-1"] = corev1.ResourceList{
		corev1.ResourceCPU:    resource.MustParse("1500m"),
		corev1.ResourceMemory: resource.MustParse("6Gi"),
	}
	agg.indexMutex.Unlock()

	agg.recalculateNodeUsage("node-1", nil)

	m, ok := agg.GetMetricsForNode("node-1")
	require.True(t, ok)
	require.NotNil(t, m)

	assert.True(t, m.HasNodeUsage, "node-level sample present → HasNodeUsage true")
	assert.Equal(t, "1500m", m.CPUUsageNode.String())
	assert.Equal(t, "6Gi", m.MemoryUsageNode.String())

	// Pod-summed usage is a SEPARATE quantity — no pods here, so it stays 0,
	// while node-level carries the true (system-inclusive) sample.
	assert.Equal(t, "0", m.CPUUsageTotal.String(), "pod-sum independent of node-level")
	assert.Equal(t, "0", m.MemoryUsageTotal.String())
}

// TestRecalculateNodeUsage_NodeLevel_AbsentSample pins that with no node-level
// sample the presence flag stays false (absence ≠ zero → emitter omits the keys).
func TestRecalculateNodeUsage_NodeLevel_AbsentSample(t *testing.T) {
	agg := newStartedTestAggregator(t)

	// No nodeMetricsUsageCache entry for node-2.
	agg.recalculateNodeUsage("node-2", nil)

	m, ok := agg.GetMetricsForNode("node-2")
	require.True(t, ok)
	require.NotNil(t, m)

	assert.False(t, m.HasNodeUsage, "no node-level sample → HasNodeUsage false")
	assert.True(t, m.CPUUsageNode.IsZero())
	assert.True(t, m.MemoryUsageNode.IsZero())
}

// TestMergeNodeMetrics_NodeLevel_Propagates pins that the node-level fields survive
// the spec+usage merge into AggregatedNodeMetrics.
func TestMergeNodeMetrics_NodeLevel_Propagates(t *testing.T) {
	agg := newStartedTestAggregator(t)

	agg.SetTestAggregatedMetrics("node-3", &AggregatedNodeMetrics{
		NodeName:        "node-3",
		CPUUsageTotal:   resource.MustParse("800m"),  // pod-sum
		CPUUsageNode:    resource.MustParse("1200m"), // node-level ≥ pod-sum (overhead)
		MemoryUsageNode: resource.MustParse("5Gi"),
		HasNodeUsage:    true,
	})

	m, ok := agg.GetMetricsForNode("node-3")
	require.True(t, ok)
	assert.True(t, m.HasNodeUsage)
	assert.Equal(t, "1200m", m.CPUUsageNode.String())
	assert.Equal(t, "5Gi", m.MemoryUsageNode.String())
	// node-level ≥ pod-sum by the system overhead in the fixture.
	assert.Equal(t, 1, m.CPUUsageNode.Cmp(m.CPUUsageTotal), "node-level > pod-sum by overhead")
}

// TestInvalidateUsageCache_ClearsNodeLevel pins that node-level raw poll data is
// cleared on metrics-server degradation (parallel to nodeUsageCache).
func TestInvalidateUsageCache_ClearsNodeLevel(t *testing.T) {
	agg := newStartedTestAggregator(t)

	agg.indexMutex.Lock()
	agg.nodeMetricsUsageCache["node-1"] = corev1.ResourceList{
		corev1.ResourceCPU: resource.MustParse("1"),
	}
	agg.indexMutex.Unlock()

	agg.invalidateUsageCache()

	agg.indexMutex.RLock()
	_, present := agg.nodeMetricsUsageCache["node-1"]
	agg.indexMutex.RUnlock()
	assert.False(t, present, "node-level cache cleared on degraded")
}
