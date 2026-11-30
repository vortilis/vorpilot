// Package subscription - node_metrics_enricher_test.go
//
// Unit tests for NodeMetricsEnricher: Acquire/Release lifecycle, global batch
// debounce, GetMetrics pull-mode, error/recovery callbacks, concurrent access.
package subscription

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// TEST HELPERS
// ============================================================================

func newTestNodeMetricsEnricher(t *testing.T) (*NodeMetricsEnricher, *logger.Logger) {
	t.Helper()
	log, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}
	e := NewNodeMetricsEnricher(context.Background(), nil, log) // nil pool — tests populate entries directly
	e.SetDebounceDelay(1 * time.Millisecond)
	return e, log
}

// setupTestClusterEntry creates and injects a cluster entry with a real MetricsAggregator.
func setupTestClusterEntry(t *testing.T, e *NodeMetricsEnricher, log *logger.Logger, clusterName string) (*nodeMetricsClusterEntry, *metrics.MetricsAggregator) {
	t.Helper()
	agg, err := metrics.NewTestAggregator(clusterName, log)
	if err != nil {
		t.Fatalf("Failed to create test aggregator: %v", err)
	}
	managed := metrics.NewTestManagedAggregator(agg)

	entry := &nodeMetricsClusterEntry{
		aggregator:   managed,
		refCount:     1,
		pendingNodes: make(map[string]struct{}),
	}
	entry.enrichmentReady.Store(true)

	e.mu.Lock()
	e.clusters[clusterName] = entry
	e.mu.Unlock()

	return entry, agg
}

// ============================================================================
// 1. ACQUIRE / RELEASE LIFECYCLE
// ============================================================================

func TestNodeMetricsEnricher_Acquire_NilPool(t *testing.T) {
	e, _ := newTestNodeMetricsEnricher(t)

	// Acquire with nil pool should return nil (no-op)
	if err := e.Acquire(context.Background(), "test-cluster"); err != nil {
		t.Errorf("Acquire with nil pool should return nil, got: %v", err)
	}
}

func TestNodeMetricsEnricher_Release_Cleanup(t *testing.T) {
	e, _ := newTestNodeMetricsEnricher(t)

	// Manually create entry without aggregator (pool is nil in test, so skip pool.Release path)
	entry := &nodeMetricsClusterEntry{
		refCount:     1,
		pendingNodes: make(map[string]struct{}),
	}
	entry.enrichmentReady.Store(true)

	e.mu.Lock()
	e.clusters["test-cluster"] = entry
	e.mu.Unlock()

	// Set pending timer to verify it gets cancelled
	entry.pendingMu.Lock()
	entry.pendingNodes["node-1"] = struct{}{}
	entry.debounceTimer = time.AfterFunc(1*time.Hour, func() {
		t.Error("Timer should have been cancelled")
	})
	entry.pendingMu.Unlock()

	// Release
	e.Release("test-cluster")

	// Verify entry removed
	e.mu.Lock()
	_, exists := e.clusters["test-cluster"]
	e.mu.Unlock()
	if exists {
		t.Error("Entry should be removed after Release with refCount=1")
	}
}

func TestNodeMetricsEnricher_Release_RefCountDecrement(t *testing.T) {
	e, _ := newTestNodeMetricsEnricher(t)

	entry := &nodeMetricsClusterEntry{
		refCount:     2,
		pendingNodes: make(map[string]struct{}),
	}
	entry.enrichmentReady.Store(true)

	e.mu.Lock()
	e.clusters["test-cluster"] = entry
	e.mu.Unlock()

	// Release decrements refCount but doesn't remove
	e.Release("test-cluster")

	e.mu.Lock()
	_, exists := e.clusters["test-cluster"]
	e.mu.Unlock()
	if !exists {
		t.Error("Entry should still exist when refCount > 0")
	}
	if entry.refCount != 1 {
		t.Errorf("refCount should be 1, got %d", entry.refCount)
	}
}

func TestNodeMetricsEnricher_Release_Nonexistent(t *testing.T) {
	e, _ := newTestNodeMetricsEnricher(t)
	// Should not panic
	e.Release("nonexistent-cluster")
}

// ============================================================================
// 2. GLOBAL BATCH DEBOUNCE
// ============================================================================

func TestNodeMetricsEnricher_Debounce_SingleCallback(t *testing.T) {
	e, log := newTestNodeMetricsEnricher(t)
	setupTestClusterEntry(t, e, log, "test-cluster")

	var received []string
	var mu sync.Mutex
	done := make(chan struct{})

	e.SetOnChange(func(clusterName string, nodes []string) {
		mu.Lock()
		received = append(received, nodes...)
		mu.Unlock()
		close(done)
	})

	// Single callback → should fire once after debounce
	e.onNodeMetricsChangedCallback("test-cluster", "node-1")

	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("Timeout waiting for onChange callback")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(received) != 1 || received[0] != "node-1" {
		t.Errorf("Expected [node-1], got %v", received)
	}
}

func TestNodeMetricsEnricher_Debounce_Coalescing(t *testing.T) {
	e, log := newTestNodeMetricsEnricher(t)
	setupTestClusterEntry(t, e, log, "test-cluster")
	e.SetDebounceDelay(50 * time.Millisecond)

	var callCount atomic.Int32
	var receivedNodes []string
	var mu sync.Mutex
	done := make(chan struct{})

	e.SetOnChange(func(clusterName string, nodes []string) {
		count := callCount.Add(1)
		mu.Lock()
		receivedNodes = append(receivedNodes, nodes...)
		mu.Unlock()
		if count == 1 {
			close(done)
		}
	})

	// Rapid-fire 100 callbacks → should coalesce into 1 fire
	for i := 0; i < 100; i++ {
		e.onNodeMetricsChangedCallback("test-cluster", "node-1")
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Timeout waiting for onChange callback")
	}

	// Allow extra time for potential extra fires
	time.Sleep(100 * time.Millisecond)

	if callCount.Load() != 1 {
		t.Errorf("Expected 1 onChange call (coalesced), got %d", callCount.Load())
	}
}

func TestNodeMetricsEnricher_Debounce_NotReady(t *testing.T) {
	e, log := newTestNodeMetricsEnricher(t)
	entry, _ := setupTestClusterEntry(t, e, log, "test-cluster")
	entry.enrichmentReady.Store(false) // not ready

	called := false
	e.SetOnChange(func(clusterName string, nodes []string) {
		called = true
	})

	e.onNodeMetricsChangedCallback("test-cluster", "node-1")
	time.Sleep(50 * time.Millisecond)

	if called {
		t.Error("onChange should NOT be called when enrichmentReady is false")
	}
}

// ============================================================================
// 3. GETMETRICS PULL-MODE
// ============================================================================

func TestNodeMetricsEnricher_GetMetrics_Ready(t *testing.T) {
	e, log := newTestNodeMetricsEnricher(t)
	_, agg := setupTestClusterEntry(t, e, log, "test-cluster")

	// Populate test metrics
	agg.SetTestAggregatedMetrics("node-1", &metrics.AggregatedNodeMetrics{
		NodeName: "node-1",
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("4"),
			corev1.ResourceMemory: resource.MustParse("8Gi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("8"),
			corev1.ResourceMemory: resource.MustParse("16Gi"),
		},
		Allocatable: corev1.ResourceList{
			corev1.ResourceCPU:              resource.MustParse("15800m"),
			corev1.ResourceMemory:           resource.MustParse("31Gi"),
			corev1.ResourceEphemeralStorage: resource.MustParse("100Gi"),
		},
		CPUUsageTotal:    resource.MustParse("2"),
		MemoryUsageTotal: resource.MustParse("4Gi"),
		CPUUsageNode:     resource.MustParse("2500m"), // node-level ≥ pod-sum (system overhead)
		MemoryUsageNode:  resource.MustParse("5Gi"),
		HasNodeUsage:     true,
		CPUCapacity:      resource.MustParse("16"),
		MemoryCapacity:   resource.MustParse("32Gi"),
		PodsCapacity:     110,
		PodCountCurrent:  42,
	})

	result := e.GetMetrics("test-cluster", "node-1")
	if result == nil {
		t.Fatal("GetMetrics should return non-nil when enricher is ready")
	}

	// Verify all 12 fields present
	expectedFields := []string{
		"cpu_requests", "memory_requests", "cpu_limits", "memory_limits",
		"cpu_usage", "memory_usage", "cpu_capacity", "memory_capacity",
		"cpu_allocatable", "memory_allocatable",
		"pods_capacity", "pod_count",
	}
	for _, field := range expectedFields {
		if _, ok := result[field]; !ok {
			t.Errorf("Missing field %q in metrics result", field)
		}
	}

	// Verify specific values
	if result["pod_count"] != int64(42) {
		t.Errorf("pod_count = %v, want 42", result["pod_count"])
	}
	if result["pods_capacity"] != int64(110) {
		t.Errorf("pods_capacity = %v, want 110", result["pods_capacity"])
	}

	// Nested generic maps present alongside the 12 flat keys.
	// Type is map[string]any (string leaves) — the structpb-safe emission type (P3-1).
	for _, nested := range []string{"requests", "limits", "allocatable"} {
		m, ok := result[nested].(map[string]any)
		if !ok {
			t.Fatalf("nested %q should be map[string]any, got %T", nested, result[nested])
		}
		if _, ok := m["cpu"]; !ok {
			t.Errorf("nested %q missing cpu key", nested)
		}
	}
	// Non-cpu/mem resource surfaces in the nested allocatable map (the % base).
	// Leaf values are string, boxed in any → compare against the string literal.
	if alloc := result["allocatable"].(map[string]any); alloc["ephemeral-storage"] != "100Gi" {
		t.Errorf("allocatable[ephemeral-storage] = %v, want 100Gi", alloc["ephemeral-storage"])
	}

	// node-level usage keys present when a sample exists, ADDITIVE to the pod-summed
	// cpu_usage/memory_usage (which stay as-is), and distinct in value (system overhead).
	if result["cpu_usage_node"] != "2500m" {
		t.Errorf("cpu_usage_node = %v, want 2500m", result["cpu_usage_node"])
	}
	if result["memory_usage_node"] != "5Gi" {
		t.Errorf("memory_usage_node = %v, want 5Gi", result["memory_usage_node"])
	}
	if result["cpu_usage"] != "2" {
		t.Errorf("cpu_usage (pod-sum) = %v, want 2 (unchanged, distinct from node-level)", result["cpu_usage"])
	}
}

// TestNodeMetricsEnricher_GetMetrics_NodeUsageOmitted pins that without a node-level
// sample (HasNodeUsage=false) the cpu_usage_node/memory_usage_node keys are OMITTED
// (absence ≠ zero), while the pod-summed cpu_usage/memory_usage keys stay present.
func TestNodeMetricsEnricher_GetMetrics_NodeUsageOmitted(t *testing.T) {
	e, log := newTestNodeMetricsEnricher(t)
	_, agg := setupTestClusterEntry(t, e, log, "test-cluster")

	agg.SetTestAggregatedMetrics("node-1", &metrics.AggregatedNodeMetrics{
		NodeName:         "node-1",
		Requests:         corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
		CPUUsageTotal:    resource.MustParse("500m"),
		MemoryUsageTotal: resource.MustParse("1Gi"),
		// HasNodeUsage omitted → false: no node-level sample.
	})

	result := e.GetMetrics("test-cluster", "node-1")
	if result == nil {
		t.Fatal("GetMetrics should return non-nil when enricher is ready")
	}

	if _, ok := result["cpu_usage_node"]; ok {
		t.Errorf("cpu_usage_node must be omitted when no node-level sample")
	}
	if _, ok := result["memory_usage_node"]; ok {
		t.Errorf("memory_usage_node must be omitted when no node-level sample")
	}
	// Pod-summed usage still present.
	if _, ok := result["cpu_usage"]; !ok {
		t.Errorf("cpu_usage (pod-sum) must still be present")
	}
}

func TestNodeMetricsEnricher_GetMetrics_NotReady(t *testing.T) {
	e, log := newTestNodeMetricsEnricher(t)
	entry, _ := setupTestClusterEntry(t, e, log, "test-cluster")
	entry.enrichmentReady.Store(false)

	result := e.GetMetrics("test-cluster", "node-1")
	if result != nil {
		t.Errorf("GetMetrics should return nil when not ready, got %v", result)
	}
}

func TestNodeMetricsEnricher_GetMetrics_Degraded(t *testing.T) {
	e, log := newTestNodeMetricsEnricher(t)
	entry, _ := setupTestClusterEntry(t, e, log, "test-cluster")
	entry.metricsDegraded.Store(true)

	result := e.GetMetrics("test-cluster", "node-1")
	if result != nil {
		t.Errorf("GetMetrics should return nil when degraded, got %v", result)
	}
}

func TestNodeMetricsEnricher_GetMetrics_NodeNotFound(t *testing.T) {
	e, log := newTestNodeMetricsEnricher(t)
	setupTestClusterEntry(t, e, log, "test-cluster")

	// No metrics populated for "missing-node"
	result := e.GetMetrics("test-cluster", "missing-node")
	if result != nil {
		t.Errorf("GetMetrics should return nil for missing node, got %v", result)
	}
}

func TestNodeMetricsEnricher_GetMetrics_ClusterNotFound(t *testing.T) {
	e, _ := newTestNodeMetricsEnricher(t)

	result := e.GetMetrics("nonexistent", "node-1")
	if result != nil {
		t.Errorf("GetMetrics should return nil for unknown cluster, got %v", result)
	}
}

// ============================================================================
// 4. ISREADY
// ============================================================================

func TestNodeMetricsEnricher_IsReady(t *testing.T) {
	e, log := newTestNodeMetricsEnricher(t)

	// No entry → not ready
	if e.IsReady("test-cluster") {
		t.Error("IsReady should return false for unknown cluster")
	}

	// With entry, not ready
	entry, _ := setupTestClusterEntry(t, e, log, "test-cluster")
	entry.enrichmentReady.Store(false)
	if e.IsReady("test-cluster") {
		t.Error("IsReady should return false when enrichmentReady=false")
	}

	// With entry, ready
	entry.enrichmentReady.Store(true)
	if !e.IsReady("test-cluster") {
		t.Error("IsReady should return true when enrichmentReady=true")
	}
}

// ============================================================================
// 5. ERROR / RECOVERY CALLBACKS
// ============================================================================

func TestNodeMetricsEnricher_ErrorCallback(t *testing.T) {
	e, log := newTestNodeMetricsEnricher(t)
	entry, _ := setupTestClusterEntry(t, e, log, "test-cluster")

	var degradedCalled bool
	var isDegradedValue bool
	e.SetOnDegradation(func(clusterName string, isDegraded bool) {
		degradedCalled = true
		isDegradedValue = isDegraded
	})

	e.onMetricsErrorCallback("test-cluster", fmt.Errorf("test error"))

	if !entry.metricsDegraded.Load() {
		t.Error("metricsDegraded should be true after error callback")
	}
	if !degradedCalled {
		t.Error("onDegradation should be called")
	}
	if !isDegradedValue {
		t.Error("onDegradation should be called with isDegraded=true")
	}
}

func TestNodeMetricsEnricher_RecoveryCallback(t *testing.T) {
	e, log := newTestNodeMetricsEnricher(t)
	entry, agg := setupTestClusterEntry(t, e, log, "test-cluster")
	entry.metricsDegraded.Store(true)

	// Populate some metrics for the burst
	agg.SetTestAggregatedMetrics("node-1", &metrics.AggregatedNodeMetrics{
		NodeName: "node-1",
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
	})

	var degradedCalled bool
	var isDegradedValue bool
	e.SetOnDegradation(func(clusterName string, isDegraded bool) {
		degradedCalled = true
		isDegradedValue = isDegraded
	})

	e.onMetricsRecoveryCallback("test-cluster")

	if entry.metricsDegraded.Load() {
		t.Error("metricsDegraded should be false after recovery callback")
	}
	if !degradedCalled {
		t.Error("onDegradation should be called")
	}
	if isDegradedValue {
		t.Error("onDegradation should be called with isDegraded=false (recovery)")
	}

	// Check that nodes were added to pending (burst)
	entry.pendingMu.Lock()
	pendingCount := len(entry.pendingNodes)
	entry.pendingMu.Unlock()
	if pendingCount == 0 {
		t.Error("Recovery should add all nodes to pending for burst")
	}
}

func TestNodeMetricsEnricher_ErrorCallback_NotReady(t *testing.T) {
	e, log := newTestNodeMetricsEnricher(t)
	entry, _ := setupTestClusterEntry(t, e, log, "test-cluster")
	entry.enrichmentReady.Store(false)

	e.onMetricsErrorCallback("test-cluster", fmt.Errorf("test error"))

	// Should be a no-op when not ready
	if entry.metricsDegraded.Load() {
		t.Error("metricsDegraded should remain false when enrichmentReady is false")
	}
}

// ============================================================================
// 6. CONCURRENT ACCESS
// ============================================================================

func TestNodeMetricsEnricher_ConcurrentGetMetrics(t *testing.T) {
	e, log := newTestNodeMetricsEnricher(t)
	_, agg := setupTestClusterEntry(t, e, log, "test-cluster")

	agg.SetTestAggregatedMetrics("node-1", &metrics.AggregatedNodeMetrics{
		NodeName:     "node-1",
		Requests:     corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
		CPUCapacity:  resource.MustParse("4"),
		PodsCapacity: 110,
	})

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = e.GetMetrics("test-cluster", "node-1")
			_ = e.IsReady("test-cluster")
		}()
	}
	wg.Wait()
	// No panic or race = pass
}

func TestNodeMetricsEnricher_ConcurrentCallbackAndRelease(t *testing.T) {
	e, _ := newTestNodeMetricsEnricher(t)

	// Entry without aggregator to avoid pool.Release nil panic
	entry := &nodeMetricsClusterEntry{
		refCount:     2,
		pendingNodes: make(map[string]struct{}),
	}
	entry.enrichmentReady.Store(true)

	e.mu.Lock()
	e.clusters["test-cluster"] = entry
	e.mu.Unlock()

	e.SetOnChange(func(clusterName string, nodes []string) {})

	var wg sync.WaitGroup

	// Concurrent callbacks
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.onNodeMetricsChangedCallback("test-cluster", "node-1")
		}()
	}

	// Concurrent Release (decrements to 1, no full cleanup)
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(5 * time.Millisecond)
		e.Release("test-cluster")
	}()

	wg.Wait()
	// No panic or race = pass
}
