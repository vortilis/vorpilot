// Package subscription - workload_metrics_enricher_test.go
//
// Unit tests for WorkloadMetricsEnricher:
// - Acquire/Release lifecycle (nil pool, refCount, cleanup, pending debounce)
// - GetMetrics pull-mode (ready, not ready, degraded, unknown workload, usage nil)
// - Multi-resource-type sharing (single aggregator per cluster)
// - Global batch debounce (single callback, coalescing, different clusters, WorkloadKey parsing)
// - Error/recovery callbacks (degradation, restoration, burst)
// - Concurrent access (GetMetrics, callbacks, Release)
package subscription

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// TEST HELPERS
// ============================================================================

func newTestWorkloadMetricsEnricher(t *testing.T) (*WorkloadMetricsEnricher, *logger.Logger) {
	t.Helper()
	log, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}
	e := NewWorkloadMetricsEnricher(context.Background(), nil, log) // nil pool — tests populate entries directly
	e.SetDebounceDelay(1 * time.Millisecond)
	return e, log
}

// setupWorkloadTestClusterEntry creates and injects a cluster entry with a real
// WorkloadMetricsAggregator (via test helper from metrics package).
// Returns the entry and the underlying aggregator for cache population.
func setupWorkloadTestClusterEntry(
	t *testing.T,
	e *WorkloadMetricsEnricher,
	log *logger.Logger,
	clusterName string,
) (*workloadMetricsClusterEntry, *metrics.WorkloadMetricsAggregator) {
	t.Helper()

	agg := metrics.NewTestWorkloadAggregator(clusterName, log)
	managed := metrics.NewTestManagedWorkloadAggregator(agg)

	entry := &workloadMetricsClusterEntry{
		aggregator:       managed,
		refCount:         1,
		pendingWorkloads: make(map[string]struct{}),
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

func TestWorkloadMetricsEnricher_Acquire_NilPool(t *testing.T) {
	e, _ := newTestWorkloadMetricsEnricher(t)

	err := e.Acquire(context.Background(), "test-cluster")
	if err != nil {
		t.Errorf("Acquire with nil pool should return nil, got: %v", err)
	}
}

func TestWorkloadMetricsEnricher_Release_Cleanup(t *testing.T) {
	e, _ := newTestWorkloadMetricsEnricher(t)

	entry := &workloadMetricsClusterEntry{
		refCount:         1,
		pendingWorkloads: make(map[string]struct{}),
	}
	entry.enrichmentReady.Store(true)

	e.mu.Lock()
	e.clusters["test-cluster"] = entry
	e.mu.Unlock()

	// Set pending timer to verify it gets cancelled
	entry.pendingMu.Lock()
	entry.pendingWorkloads["default/Deployment/nginx"] = struct{}{}
	entry.debounceTimer = time.AfterFunc(1*time.Hour, func() {
		t.Error("Timer should have been cancelled")
	})
	entry.pendingMu.Unlock()

	e.Release("test-cluster")

	e.mu.Lock()
	_, exists := e.clusters["test-cluster"]
	e.mu.Unlock()
	if exists {
		t.Error("Entry should be removed after Release with refCount=1")
	}
}

func TestWorkloadMetricsEnricher_Release_RefCountDecrement(t *testing.T) {
	e, _ := newTestWorkloadMetricsEnricher(t)

	entry := &workloadMetricsClusterEntry{
		refCount:         2,
		pendingWorkloads: make(map[string]struct{}),
	}
	entry.enrichmentReady.Store(true)

	e.mu.Lock()
	e.clusters["test-cluster"] = entry
	e.mu.Unlock()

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

func TestWorkloadMetricsEnricher_Release_Nonexistent(t *testing.T) {
	e, _ := newTestWorkloadMetricsEnricher(t)
	// Should not panic
	e.Release("nonexistent-cluster")
}

func TestWorkloadMetricsEnricher_Release_PendingDebounce_Cancelled(t *testing.T) {
	e, _ := newTestWorkloadMetricsEnricher(t)

	timerFired := make(chan struct{}, 1)
	entry := &workloadMetricsClusterEntry{
		refCount:         1,
		pendingWorkloads: make(map[string]struct{}),
	}
	entry.enrichmentReady.Store(true)

	entry.pendingMu.Lock()
	entry.debounceTimer = time.AfterFunc(50*time.Millisecond, func() {
		timerFired <- struct{}{}
	})
	entry.pendingMu.Unlock()

	e.mu.Lock()
	e.clusters["test-cluster"] = entry
	e.mu.Unlock()

	e.Release("test-cluster")

	time.Sleep(100 * time.Millisecond)
	select {
	case <-timerFired:
		t.Error("Debounce timer should have been cancelled by Release")
	default:
		// OK — timer was cancelled
	}
}

// ============================================================================
// 2. GETMETRICS PULL-MODE
// ============================================================================

func TestWorkloadMetricsEnricher_GetMetrics_Ready(t *testing.T) {
	e, log := newTestWorkloadMetricsEnricher(t)
	_, agg := setupWorkloadTestClusterEntry(t, e, log, "test-cluster")

	agg.SetTestWorkloadSpecMetrics("default/Deployment/nginx", &metrics.WorkloadSpecMetrics{
		CPURequests:    resource.MustParse("500m"),
		MemoryRequests: resource.MustParse("256Mi"),
	})
	agg.SetTestWorkloadUsageMetrics("default/Deployment/nginx", &metrics.WorkloadUsageMetrics{
		CPUUsage:    resource.MustParse("120m"),
		MemoryUsage: resource.MustParse("180Mi"),
	})

	result := e.GetMetrics("test-cluster", "Deployment", "default", "nginx")
	if result == nil {
		t.Fatal("GetMetrics should return non-nil when enricher is ready")
	}

	if result["cpu_requests"] != "500m" {
		t.Errorf("cpu_requests = %v, want 500m", result["cpu_requests"])
	}
	if result["memory_requests"] != "256Mi" {
		t.Errorf("memory_requests = %v, want 256Mi", result["memory_requests"])
	}
	if result["cpu_usage"] != "120m" {
		t.Errorf("cpu_usage = %v, want 120m", result["cpu_usage"])
	}
	if result["memory_usage"] != "180Mi" {
		t.Errorf("memory_usage = %v, want 180Mi", result["memory_usage"])
	}
}

func TestWorkloadMetricsEnricher_GetMetrics_NotReady(t *testing.T) {
	e, log := newTestWorkloadMetricsEnricher(t)
	entry, _ := setupWorkloadTestClusterEntry(t, e, log, "test-cluster")
	entry.enrichmentReady.Store(false)

	result := e.GetMetrics("test-cluster", "Deployment", "default", "nginx")
	if result != nil {
		t.Errorf("GetMetrics should return nil when not ready, got %v", result)
	}
}

func TestWorkloadMetricsEnricher_GetMetrics_Degraded(t *testing.T) {
	e, log := newTestWorkloadMetricsEnricher(t)
	entry, _ := setupWorkloadTestClusterEntry(t, e, log, "test-cluster")
	entry.metricsDegraded.Store(true)

	result := e.GetMetrics("test-cluster", "Deployment", "default", "nginx")
	if result != nil {
		t.Errorf("GetMetrics should return nil when degraded, got %v", result)
	}
}

func TestWorkloadMetricsEnricher_GetMetrics_WorkloadNotFound(t *testing.T) {
	e, log := newTestWorkloadMetricsEnricher(t)
	setupWorkloadTestClusterEntry(t, e, log, "test-cluster")

	result := e.GetMetrics("test-cluster", "Deployment", "default", "nonexistent")
	if result != nil {
		t.Errorf("GetMetrics should return nil for unknown workload, got %v", result)
	}
}

func TestWorkloadMetricsEnricher_GetMetrics_UsageNil(t *testing.T) {
	e, log := newTestWorkloadMetricsEnricher(t)
	_, agg := setupWorkloadTestClusterEntry(t, e, log, "test-cluster")

	// Only spec, no usage (metrics-server unavailable)
	agg.SetTestWorkloadSpecMetrics("default/Deployment/nginx", &metrics.WorkloadSpecMetrics{
		CPURequests:    resource.MustParse("500m"),
		MemoryRequests: resource.MustParse("256Mi"),
	})

	result := e.GetMetrics("test-cluster", "Deployment", "default", "nginx")
	if result == nil {
		t.Fatal("GetMetrics should return non-nil with spec only")
	}
	if result["cpu_requests"] != "500m" {
		t.Errorf("cpu_requests = %v, want 500m", result["cpu_requests"])
	}
	if _, ok := result["cpu_usage"]; ok {
		t.Error("cpu_usage should not be present when Usage is nil")
	}
	if _, ok := result["memory_usage"]; ok {
		t.Error("memory_usage should not be present when Usage is nil")
	}
}

func TestWorkloadMetricsEnricher_GetMetrics_ClusterNotFound(t *testing.T) {
	e, _ := newTestWorkloadMetricsEnricher(t)

	result := e.GetMetrics("nonexistent", "Deployment", "default", "nginx")
	if result != nil {
		t.Errorf("GetMetrics should return nil for unknown cluster, got %v", result)
	}
}

// ============================================================================
// 3. MULTI-RESOURCE-TYPE SHARING
// ============================================================================

func TestWorkloadMetricsEnricher_MultiResourceType_SharedAggregator(t *testing.T) {
	e, log := newTestWorkloadMetricsEnricher(t)
	_, agg := setupWorkloadTestClusterEntry(t, e, log, "test-cluster")

	// Same aggregator serves all three resource types
	agg.SetTestWorkloadSpecMetrics("default/Deployment/nginx", &metrics.WorkloadSpecMetrics{
		CPURequests: resource.MustParse("500m"),
	})
	agg.SetTestWorkloadSpecMetrics("kube-system/DaemonSet/kube-proxy", &metrics.WorkloadSpecMetrics{
		CPURequests: resource.MustParse("100m"),
	})
	agg.SetTestWorkloadSpecMetrics("default/StatefulSet/postgres", &metrics.WorkloadSpecMetrics{
		CPURequests: resource.MustParse("1000m"),
	})

	// All three kinds from same cluster entry
	r1 := e.GetMetrics("test-cluster", "Deployment", "default", "nginx")
	r2 := e.GetMetrics("test-cluster", "DaemonSet", "kube-system", "kube-proxy")
	r3 := e.GetMetrics("test-cluster", "StatefulSet", "default", "postgres")

	if r1 == nil || r2 == nil || r3 == nil {
		t.Fatal("All three resource types should return non-nil metrics")
	}
	if r1["cpu_requests"] != "500m" {
		t.Errorf("Deployment cpu_requests = %v, want 500m", r1["cpu_requests"])
	}
	if r2["cpu_requests"] != "100m" {
		t.Errorf("DaemonSet cpu_requests = %v, want 100m", r2["cpu_requests"])
	}
	if r3["cpu_requests"] != "1" {
		t.Errorf("StatefulSet cpu_requests = %v, want 1", r3["cpu_requests"])
	}
}

func TestWorkloadMetricsEnricher_MultiResourceType_RefCountShared(t *testing.T) {
	e, _ := newTestWorkloadMetricsEnricher(t)

	entry := &workloadMetricsClusterEntry{
		refCount:         1,
		pendingWorkloads: make(map[string]struct{}),
	}
	entry.enrichmentReady.Store(true)

	e.mu.Lock()
	e.clusters["test-cluster"] = entry
	e.mu.Unlock()

	// Simulate second Acquire (different resource type, same cluster)
	e.mu.Lock()
	if existing, exists := e.clusters["test-cluster"]; exists {
		existing.refCount++
	}
	e.mu.Unlock()

	if entry.refCount != 2 {
		t.Errorf("refCount should be 2 after second Acquire, got %d", entry.refCount)
	}

	// First Release
	e.Release("test-cluster")
	if entry.refCount != 1 {
		t.Errorf("refCount should be 1 after first Release, got %d", entry.refCount)
	}

	// Entry should still exist
	e.mu.Lock()
	_, exists := e.clusters["test-cluster"]
	e.mu.Unlock()
	if !exists {
		t.Error("Entry should still exist when refCount > 0")
	}
}

// ============================================================================
// 4. GLOBAL BATCH DEBOUNCE
// ============================================================================

func TestWorkloadMetricsEnricher_Debounce_SingleCallback(t *testing.T) {
	e, log := newTestWorkloadMetricsEnricher(t)
	setupWorkloadTestClusterEntry(t, e, log, "test-cluster")

	var received []WorkloadRef
	var mu sync.Mutex
	done := make(chan struct{})

	e.SetOnChange(func(clusterName string, refs []WorkloadRef) {
		mu.Lock()
		received = append(received, refs...)
		mu.Unlock()
		close(done)
	})

	e.onWorkloadMetricsChangedCallback("test-cluster", "default/Deployment/nginx")

	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("Timeout waiting for onChange callback")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(received) != 1 {
		t.Fatalf("Expected 1 ref, got %d", len(received))
	}
	if received[0].Kind != "Deployment" || received[0].Namespace != "default" || received[0].Name != "nginx" {
		t.Errorf("Expected {Deployment default nginx}, got %+v", received[0])
	}
}

func TestWorkloadMetricsEnricher_Debounce_Coalescing(t *testing.T) {
	e, log := newTestWorkloadMetricsEnricher(t)
	setupWorkloadTestClusterEntry(t, e, log, "test-cluster")
	e.SetDebounceDelay(50 * time.Millisecond)

	var callCount atomic.Int32
	done := make(chan struct{})

	e.SetOnChange(func(clusterName string, refs []WorkloadRef) {
		count := callCount.Add(1)
		if count == 1 {
			close(done)
		}
	})

	// Rapid-fire 100 callbacks → should coalesce into 1 fire
	for i := 0; i < 100; i++ {
		e.onWorkloadMetricsChangedCallback("test-cluster", "default/Deployment/nginx")
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Timeout waiting for onChange callback")
	}

	time.Sleep(100 * time.Millisecond)

	if callCount.Load() != 1 {
		t.Errorf("Expected 1 onChange call (coalesced), got %d", callCount.Load())
	}
}

func TestWorkloadMetricsEnricher_Debounce_MultipleWorkloads(t *testing.T) {
	e, log := newTestWorkloadMetricsEnricher(t)
	setupWorkloadTestClusterEntry(t, e, log, "test-cluster")
	e.SetDebounceDelay(50 * time.Millisecond)

	var receivedRefs []WorkloadRef
	var mu sync.Mutex
	done := make(chan struct{})

	e.SetOnChange(func(clusterName string, refs []WorkloadRef) {
		mu.Lock()
		receivedRefs = append(receivedRefs, refs...)
		mu.Unlock()
		close(done)
	})

	e.onWorkloadMetricsChangedCallback("test-cluster", "default/Deployment/nginx")
	e.onWorkloadMetricsChangedCallback("test-cluster", "kube-system/DaemonSet/kube-proxy")
	e.onWorkloadMetricsChangedCallback("test-cluster", "default/StatefulSet/postgres")

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Timeout waiting for onChange callback")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(receivedRefs) != 3 {
		t.Errorf("Expected 3 refs in batch, got %d: %v", len(receivedRefs), receivedRefs)
	}
}

func TestWorkloadMetricsEnricher_Debounce_DifferentClusters(t *testing.T) {
	e, log := newTestWorkloadMetricsEnricher(t)
	setupWorkloadTestClusterEntry(t, e, log, "cluster-a")
	setupWorkloadTestClusterEntry(t, e, log, "cluster-b")
	e.SetDebounceDelay(50 * time.Millisecond)

	var calls sync.Map
	var wg sync.WaitGroup
	wg.Add(2)

	e.SetOnChange(func(clusterName string, refs []WorkloadRef) {
		calls.Store(clusterName, refs)
		wg.Done()
	})

	e.onWorkloadMetricsChangedCallback("cluster-a", "default/Deployment/nginx")
	e.onWorkloadMetricsChangedCallback("cluster-b", "default/Deployment/redis")

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Timeout waiting for onChange callbacks from both clusters")
	}

	_, okA := calls.Load("cluster-a")
	_, okB := calls.Load("cluster-b")
	if !okA || !okB {
		t.Error("Both clusters should have fired independently")
	}
}

func TestWorkloadMetricsEnricher_Debounce_NotReady(t *testing.T) {
	e, log := newTestWorkloadMetricsEnricher(t)
	entry, _ := setupWorkloadTestClusterEntry(t, e, log, "test-cluster")
	entry.enrichmentReady.Store(false)

	called := false
	e.SetOnChange(func(clusterName string, refs []WorkloadRef) {
		called = true
	})

	e.onWorkloadMetricsChangedCallback("test-cluster", "default/Deployment/nginx")
	time.Sleep(50 * time.Millisecond)

	if called {
		t.Error("onChange should NOT be called when enrichmentReady is false")
	}
}

func TestWorkloadMetricsEnricher_Debounce_WorkloadKeyParsing(t *testing.T) {
	e, log := newTestWorkloadMetricsEnricher(t)
	setupWorkloadTestClusterEntry(t, e, log, "test-cluster")

	var received []WorkloadRef
	var mu sync.Mutex
	done := make(chan struct{})

	e.SetOnChange(func(clusterName string, refs []WorkloadRef) {
		mu.Lock()
		received = refs
		mu.Unlock()
		close(done)
	})

	// Test all three key formats
	e.onWorkloadMetricsChangedCallback("test-cluster", "ns1/Deployment/app1")
	e.onWorkloadMetricsChangedCallback("test-cluster", "ns2/DaemonSet/node-exporter")
	e.onWorkloadMetricsChangedCallback("test-cluster", "ns3/StatefulSet/db")

	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("Timeout waiting for onChange callback")
	}

	mu.Lock()
	defer mu.Unlock()

	if len(received) != 3 {
		t.Fatalf("Expected 3 refs, got %d", len(received))
	}

	// Verify parsing correctness (order may vary since map iteration is random)
	kindMap := make(map[string]WorkloadRef)
	for _, ref := range received {
		kindMap[ref.Kind] = ref
	}

	if r, ok := kindMap["Deployment"]; !ok || r.Namespace != "ns1" || r.Name != "app1" {
		t.Errorf("Deployment ref mismatch: %+v", r)
	}
	if r, ok := kindMap["DaemonSet"]; !ok || r.Namespace != "ns2" || r.Name != "node-exporter" {
		t.Errorf("DaemonSet ref mismatch: %+v", r)
	}
	if r, ok := kindMap["StatefulSet"]; !ok || r.Namespace != "ns3" || r.Name != "db" {
		t.Errorf("StatefulSet ref mismatch: %+v", r)
	}
}

// ============================================================================
// 5. ERROR / RECOVERY CALLBACKS
// ============================================================================

func TestWorkloadMetricsEnricher_ErrorCallback(t *testing.T) {
	e, log := newTestWorkloadMetricsEnricher(t)
	entry, _ := setupWorkloadTestClusterEntry(t, e, log, "test-cluster")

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

func TestWorkloadMetricsEnricher_RecoveryCallback(t *testing.T) {
	e, log := newTestWorkloadMetricsEnricher(t)
	entry, agg := setupWorkloadTestClusterEntry(t, e, log, "test-cluster")
	entry.metricsDegraded.Store(true)

	// Populate metrics for burst detection
	agg.SetTestWorkloadSpecMetrics("default/Deployment/nginx", &metrics.WorkloadSpecMetrics{
		CPURequests: resource.MustParse("500m"),
	})
	agg.SetTestWorkloadSpecMetrics("default/DaemonSet/node-exporter", &metrics.WorkloadSpecMetrics{
		CPURequests: resource.MustParse("100m"),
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

	// Check that workloads were added to pending (burst)
	entry.pendingMu.Lock()
	pendingCount := len(entry.pendingWorkloads)
	entry.pendingMu.Unlock()
	if pendingCount == 0 {
		t.Error("Recovery should add all workloads to pending for burst")
	}
}

// ============================================================================
// 6. CONCURRENT ACCESS
// ============================================================================

func TestWorkloadMetricsEnricher_ConcurrentGetMetrics(t *testing.T) {
	e, log := newTestWorkloadMetricsEnricher(t)
	_, agg := setupWorkloadTestClusterEntry(t, e, log, "test-cluster")

	agg.SetTestWorkloadSpecMetrics("default/Deployment/nginx", &metrics.WorkloadSpecMetrics{
		CPURequests: resource.MustParse("500m"),
	})

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = e.GetMetrics("test-cluster", "Deployment", "default", "nginx")
		}()
	}
	wg.Wait()
	// No panic or race = pass
}

func TestWorkloadMetricsEnricher_ConcurrentCallbackAndRelease(t *testing.T) {
	e, _ := newTestWorkloadMetricsEnricher(t)

	entry := &workloadMetricsClusterEntry{
		refCount:         2,
		pendingWorkloads: make(map[string]struct{}),
	}
	entry.enrichmentReady.Store(true)

	e.mu.Lock()
	e.clusters["test-cluster"] = entry
	e.mu.Unlock()

	e.SetOnChange(func(clusterName string, refs []WorkloadRef) {})

	var wg sync.WaitGroup

	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.onWorkloadMetricsChangedCallback("test-cluster", "default/Deployment/nginx")
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(5 * time.Millisecond)
		e.Release("test-cluster")
	}()

	wg.Wait()
	// No panic or race = pass
}

// ============================================================================
// 7. STOP
// ============================================================================

func TestWorkloadMetricsEnricher_Stop(t *testing.T) {
	e, _ := newTestWorkloadMetricsEnricher(t)
	// Stop should not panic even with no entries
	e.Stop()
}
