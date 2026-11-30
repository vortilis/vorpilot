// Package metrics - aggregator_callbacks_test.go
//
// Unit tests for MetricsAggregator external callback fields
// (onNodeMetricsChanged, onMetricsError, onMetricsRecovery).
// Tests registration, invocation via broadcastUpdate, and ClearCallbacks.
package metrics

import (
	"sync"
	"sync/atomic"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// ============================================================================
// CALLBACK REGISTRATION
// ============================================================================

func TestAggregator_SetOnNodeMetricsChanged_InvokedOnBroadcast(t *testing.T) {
	agg := newTestAggregatorForCallbacks(t)

	var called atomic.Bool
	var receivedNode string
	var mu sync.Mutex
	agg.SetOnNodeMetricsChanged(func(nodeName string) {
		mu.Lock()
		receivedNode = nodeName
		mu.Unlock()
		called.Store(true)
	})

	// Populate node metrics so broadcastUpdate finds them
	agg.setTestAggregatedMetrics("node-1", &AggregatedNodeMetrics{
		NodeName: "node-1",
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
	})

	agg.broadcastUpdate("node-1")

	// Callback should have been invoked
	if !called.Load() {
		t.Error("onNodeMetricsChanged should be called on broadcastUpdate")
	}
	mu.Lock()
	defer mu.Unlock()
	if receivedNode != "node-1" {
		t.Errorf("Received node = %q, want %q", receivedNode, "node-1")
	}
}

func TestAggregator_ClearCallbacks_PreventsInvocation(t *testing.T) {
	agg := newTestAggregatorForCallbacks(t)

	var called atomic.Bool
	agg.SetOnNodeMetricsChanged(func(nodeName string) {
		called.Store(true)
	})

	agg.ClearCallbacks()

	agg.setTestAggregatedMetrics("node-1", &AggregatedNodeMetrics{
		NodeName: "node-1",
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
	})

	agg.broadcastUpdate("node-1")

	if called.Load() {
		t.Error("onNodeMetricsChanged should NOT be called after ClearCallbacks")
	}
}

func TestAggregator_NilCallback_NoPanic(t *testing.T) {
	agg := newTestAggregatorForCallbacks(t)

	// No callback set — broadcastUpdate should not panic
	agg.setTestAggregatedMetrics("node-1", &AggregatedNodeMetrics{
		NodeName: "node-1",
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
	})

	// Should not panic
	agg.broadcastUpdate("node-1")
	agg.broadcastNodeDeletion("node-1")
}

// ============================================================================
// CALLBACK RACE SAFETY
// ============================================================================

func TestAggregator_ConcurrentBroadcastAndClear(t *testing.T) {
	agg := newTestAggregatorForCallbacks(t)

	agg.setTestAggregatedMetrics("node-1", &AggregatedNodeMetrics{
		NodeName: "node-1",
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
	})

	agg.SetOnNodeMetricsChanged(func(nodeName string) {
		// no-op — just verifying no crash
	})

	var wg sync.WaitGroup
	// Concurrent broadcastUpdate
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			agg.broadcastUpdate("node-1")
		}()
	}
	// Concurrent ClearCallbacks
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			agg.ClearCallbacks()
		}()
	}

	wg.Wait()
	// No panic or race = pass
}

func TestAggregator_ConcurrentSetAndBroadcast(t *testing.T) {
	agg := newTestAggregatorForCallbacks(t)

	agg.setTestAggregatedMetrics("node-1", &AggregatedNodeMetrics{
		NodeName: "node-1",
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
	})

	var wg sync.WaitGroup
	// Concurrent SetOnNodeMetricsChanged
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			agg.SetOnNodeMetricsChanged(func(nodeName string) {})
		}()
	}
	// Concurrent broadcastUpdate
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			agg.broadcastUpdate("node-1")
		}()
	}

	wg.Wait()
	// No crash = pass
}

// ============================================================================
// NODE DELETION CALLBACK
// ============================================================================

func TestAggregator_BroadcastNodeDeletion_InvokesCallback(t *testing.T) {
	agg := newTestAggregatorForCallbacks(t)

	var called atomic.Bool
	agg.SetOnNodeMetricsChanged(func(nodeName string) {
		called.Store(true)
	})

	// broadcastNodeDeletion also invokes onNodeMetricsChanged
	agg.broadcastNodeDeletion("node-1")

	if !called.Load() {
		t.Error("onNodeMetricsChanged should be called on broadcastNodeDeletion")
	}
}

// ============================================================================
// HELPER
// ============================================================================

func newTestAggregatorForCallbacks(t *testing.T) *MetricsAggregator {
	t.Helper()
	logger := newTestLogger(t)
	pool := newTestInformerPool(t)
	config := DefaultMetricsAggregatorConfig("test-cluster")

	agg, err := NewMetricsAggregator(config, pool, newTestClusterManager(), newTestPollerPool(t), logger)
	if err != nil {
		t.Fatalf("Failed to create aggregator: %v", err)
	}
	agg.setTestPollerEntry(newTestPollerEntry("test-cluster"))
	agg.setTestStarted(true)
	return agg
}
