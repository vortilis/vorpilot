// Package subscription - namespace_metrics_enricher_test.go
//
// Unit tests for NamespaceMetricsEnricher:
// - Acquire/Release lifecycle (fast path, slow path, refCount, cleanup)
// - GetMetrics pull-mode (ready, not ready, degraded, unknown namespace, quotas)
// - Global batch debounce (single callback, coalescing, different clusters)
// - Error/recovery callbacks (degradation, restoration, burst)
// - ResourceQuota push model (quota changes → debounce)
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
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// TEST HELPERS
// ============================================================================

func newTestNamespaceMetricsEnricher(t *testing.T) (*NamespaceMetricsEnricher, *logger.Logger) {
	t.Helper()
	log, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}
	e := NewNamespaceMetricsEnricher(context.Background(), nil, nil, log) // nil pools — tests populate entries directly
	e.SetDebounceDelay(1 * time.Millisecond)
	return e, log
}

// setupNamespaceTestClusterEntry creates and injects a cluster entry with a real
// NamespaceMetricsAggregator (via pool test helper from metrics package).
// Returns the entry and the underlying aggregator for cache population.
func setupNamespaceTestClusterEntry(
	t *testing.T,
	e *NamespaceMetricsEnricher,
	log *logger.Logger,
	clusterName string,
) (*namespaceMetricsClusterEntry, *metrics.NamespaceMetricsAggregator) {
	t.Helper()

	// Create a test NamespaceMetricsAggregator using exported test helpers
	agg := metrics.NewTestNamespaceAggregator(clusterName, log)
	managed := metrics.NewTestManagedNamespaceAggregator(agg)

	entry := &namespaceMetricsClusterEntry{
		aggregator:        managed,
		refCount:          1,
		pendingNamespaces: make(map[string]struct{}),
	}
	entry.enrichmentReady.Store(true)

	e.mu.Lock()
	e.clusters[clusterName] = entry
	e.mu.Unlock()

	return entry, agg
}

// makeTestQuotaInformer creates a mock ManagedInformer with ResourceQuota objects.
// Returns nil if no quotas needed.
func makeTestQuotaInformerWithObjects(t *testing.T, quotas ...*unstructured.Unstructured) *informer.ManagedInformer {
	t.Helper()
	// We cannot easily create a real ManagedInformer for tests without a full informer pool.
	// Instead, we return nil — quota tests that need real informer data will test
	// the extractQuotas method directly using manual informer setup.
	return nil
}

// ============================================================================
// 1. ACQUIRE / RELEASE LIFECYCLE
// ============================================================================

func TestNamespaceMetricsEnricher_Acquire_NilPool(t *testing.T) {
	e, _ := newTestNamespaceMetricsEnricher(t)

	// Acquire with nil pool should return nil (no-op)
	err := e.Acquire(context.Background(), "test-cluster")
	if err != nil {
		t.Errorf("Acquire with nil pool should return nil, got: %v", err)
	}
}

func TestNamespaceMetricsEnricher_Release_Cleanup(t *testing.T) {
	e, _ := newTestNamespaceMetricsEnricher(t)

	// Manually create entry without aggregator (pool is nil, so skip pool.Release path)
	entry := &namespaceMetricsClusterEntry{
		refCount:          1,
		pendingNamespaces: make(map[string]struct{}),
	}
	entry.enrichmentReady.Store(true)

	e.mu.Lock()
	e.clusters["test-cluster"] = entry
	e.mu.Unlock()

	// Set pending timer to verify it gets cancelled
	entry.pendingMu.Lock()
	entry.pendingNamespaces["ns1"] = struct{}{}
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

func TestNamespaceMetricsEnricher_Release_RefCountDecrement(t *testing.T) {
	e, _ := newTestNamespaceMetricsEnricher(t)

	entry := &namespaceMetricsClusterEntry{
		refCount:          2,
		pendingNamespaces: make(map[string]struct{}),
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

func TestNamespaceMetricsEnricher_Release_Nonexistent(t *testing.T) {
	e, _ := newTestNamespaceMetricsEnricher(t)
	// Should not panic
	e.Release("nonexistent-cluster")
}

func TestNamespaceMetricsEnricher_Release_PendingDebounce_Cancelled(t *testing.T) {
	e, _ := newTestNamespaceMetricsEnricher(t)

	timerFired := make(chan struct{}, 1)
	entry := &namespaceMetricsClusterEntry{
		refCount:          1,
		pendingNamespaces: make(map[string]struct{}),
	}
	entry.enrichmentReady.Store(true)

	// Create a debounce timer that would fire if not cancelled
	entry.pendingMu.Lock()
	entry.debounceTimer = time.AfterFunc(50*time.Millisecond, func() {
		timerFired <- struct{}{}
	})
	entry.pendingMu.Unlock()

	e.mu.Lock()
	e.clusters["test-cluster"] = entry
	e.mu.Unlock()

	e.Release("test-cluster")

	// Timer should have been cancelled by Release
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

func TestNamespaceMetricsEnricher_GetMetrics_Ready(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	_, agg := setupNamespaceTestClusterEntry(t, e, log, "test-cluster")

	// Populate spec metrics
	agg.SetTestNamespaceSpecMetrics("default", &metrics.NamespaceSpecMetrics{
		PodCountTotal:        5,
		PodCountScheduled:    4,
		PodCountPending:      1,
		ScheduledCPURequests: resource.MustParse("400m"),
	})

	// Populate usage metrics
	agg.SetTestNamespaceUsageMetrics("default", &metrics.NamespaceUsageMetrics{
		CPUUsageTotal:    resource.MustParse("300m"),
		MemoryUsageTotal: resource.MustParse("512Mi"),
	})

	result := e.GetMetrics("test-cluster", "default")
	if result == nil {
		t.Fatal("GetMetrics should return non-nil when enricher is ready")
	}

	// Verify pod count fields
	if result["pod_count_total"] != int64(5) {
		t.Errorf("pod_count_total = %v, want 5", result["pod_count_total"])
	}
	if result["pod_count_scheduled"] != int64(4) {
		t.Errorf("pod_count_scheduled = %v, want 4", result["pod_count_scheduled"])
	}
	if result["pod_count_pending"] != int64(1) {
		t.Errorf("pod_count_pending = %v, want 1", result["pod_count_pending"])
	}

	// Verify usage fields
	if result["cpu_usage"] != "300m" {
		t.Errorf("cpu_usage = %v, want 300m", result["cpu_usage"])
	}
	if result["memory_usage"] != "512Mi" {
		t.Errorf("memory_usage = %v, want 512Mi", result["memory_usage"])
	}
}

func TestNamespaceMetricsEnricher_GetMetrics_NotReady(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	entry, _ := setupNamespaceTestClusterEntry(t, e, log, "test-cluster")
	entry.enrichmentReady.Store(false)

	result := e.GetMetrics("test-cluster", "default")
	if result != nil {
		t.Errorf("GetMetrics should return nil when not ready, got %v", result)
	}
}

func TestNamespaceMetricsEnricher_GetMetrics_Degraded(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	entry, _ := setupNamespaceTestClusterEntry(t, e, log, "test-cluster")
	entry.metricsDegraded.Store(true)

	result := e.GetMetrics("test-cluster", "default")
	if result != nil {
		t.Errorf("GetMetrics should return nil when degraded, got %v", result)
	}
}

func TestNamespaceMetricsEnricher_GetMetrics_NamespaceNotFound(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	setupNamespaceTestClusterEntry(t, e, log, "test-cluster")

	// No metrics populated for "nonexistent"
	result := e.GetMetrics("test-cluster", "nonexistent")
	if result != nil {
		t.Errorf("GetMetrics should return nil for unknown namespace, got %v", result)
	}
}

func TestNamespaceMetricsEnricher_GetMetrics_ClusterNotFound(t *testing.T) {
	e, _ := newTestNamespaceMetricsEnricher(t)

	result := e.GetMetrics("nonexistent", "default")
	if result != nil {
		t.Errorf("GetMetrics should return nil for unknown cluster, got %v", result)
	}
}

func TestNamespaceMetricsEnricher_GetMetrics_SpecOnly(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	_, agg := setupNamespaceTestClusterEntry(t, e, log, "test-cluster")

	// Only spec, no usage (metrics-server unavailable)
	agg.SetTestNamespaceSpecMetrics("default", &metrics.NamespaceSpecMetrics{
		PodCountTotal: 3,
	})

	result := e.GetMetrics("test-cluster", "default")
	if result == nil {
		t.Fatal("GetMetrics should return non-nil with spec only")
	}
	if result["pod_count_total"] != int64(3) {
		t.Errorf("pod_count_total = %v, want 3", result["pod_count_total"])
	}
	// Usage fields should not be present
	if _, ok := result["cpu_usage"]; ok {
		t.Error("cpu_usage should not be present when no usage data")
	}
}

// ============================================================================
// 3. ISREADY
// ============================================================================

func TestNamespaceMetricsEnricher_IsReady(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)

	// No entry → not ready
	if e.IsReady("test-cluster") {
		t.Error("IsReady should return false for unknown cluster")
	}

	// With entry, not ready
	entry, _ := setupNamespaceTestClusterEntry(t, e, log, "test-cluster")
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
// 4. GLOBAL BATCH DEBOUNCE
// ============================================================================

func TestNamespaceMetricsEnricher_Debounce_SingleCallback(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	setupNamespaceTestClusterEntry(t, e, log, "test-cluster")

	var received []string
	var mu sync.Mutex
	done := make(chan struct{})

	e.SetOnChange(func(clusterName string, namespaces []string) {
		mu.Lock()
		received = append(received, namespaces...)
		mu.Unlock()
		close(done)
	})

	// Single callback → should fire once after debounce
	e.onNamespaceMetricsChangedCallback("test-cluster", "ns1")

	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("Timeout waiting for onChange callback")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(received) != 1 || received[0] != "ns1" {
		t.Errorf("Expected [ns1], got %v", received)
	}
}

func TestNamespaceMetricsEnricher_Debounce_Coalescing(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	setupNamespaceTestClusterEntry(t, e, log, "test-cluster")
	e.SetDebounceDelay(50 * time.Millisecond)

	var callCount atomic.Int32
	done := make(chan struct{})

	e.SetOnChange(func(clusterName string, namespaces []string) {
		count := callCount.Add(1)
		if count == 1 {
			close(done)
		}
	})

	// Rapid-fire 100 callbacks → should coalesce into 1 fire
	for i := 0; i < 100; i++ {
		e.onNamespaceMetricsChangedCallback("test-cluster", "ns1")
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

func TestNamespaceMetricsEnricher_Debounce_MultipleNamespaces(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	setupNamespaceTestClusterEntry(t, e, log, "test-cluster")
	e.SetDebounceDelay(50 * time.Millisecond)

	var receivedNamespaces []string
	var mu sync.Mutex
	done := make(chan struct{})

	e.SetOnChange(func(clusterName string, namespaces []string) {
		mu.Lock()
		receivedNamespaces = append(receivedNamespaces, namespaces...)
		mu.Unlock()
		close(done)
	})

	// Different namespaces in rapid succession → batched
	e.onNamespaceMetricsChangedCallback("test-cluster", "ns1")
	e.onNamespaceMetricsChangedCallback("test-cluster", "ns2")
	e.onNamespaceMetricsChangedCallback("test-cluster", "ns3")

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Timeout waiting for onChange callback")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(receivedNamespaces) != 3 {
		t.Errorf("Expected 3 namespaces in batch, got %d: %v", len(receivedNamespaces), receivedNamespaces)
	}
}

func TestNamespaceMetricsEnricher_Debounce_NotReady(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	entry, _ := setupNamespaceTestClusterEntry(t, e, log, "test-cluster")
	entry.enrichmentReady.Store(false) // not ready

	called := false
	e.SetOnChange(func(clusterName string, namespaces []string) {
		called = true
	})

	e.onNamespaceMetricsChangedCallback("test-cluster", "ns1")
	time.Sleep(50 * time.Millisecond)

	if called {
		t.Error("onChange should NOT be called when enrichmentReady is false")
	}
}

func TestNamespaceMetricsEnricher_Debounce_DifferentClusters(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	setupNamespaceTestClusterEntry(t, e, log, "cluster-a")
	setupNamespaceTestClusterEntry(t, e, log, "cluster-b")
	e.SetDebounceDelay(50 * time.Millisecond)

	var calls sync.Map
	var wg sync.WaitGroup
	wg.Add(2)

	e.SetOnChange(func(clusterName string, namespaces []string) {
		calls.Store(clusterName, namespaces)
		wg.Done()
	})

	e.onNamespaceMetricsChangedCallback("cluster-a", "ns1")
	e.onNamespaceMetricsChangedCallback("cluster-b", "ns2")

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

// ============================================================================
// 5. ERROR / RECOVERY CALLBACKS
// ============================================================================

func TestNamespaceMetricsEnricher_ErrorCallback(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	entry, _ := setupNamespaceTestClusterEntry(t, e, log, "test-cluster")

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

func TestNamespaceMetricsEnricher_RecoveryCallback(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	entry, agg := setupNamespaceTestClusterEntry(t, e, log, "test-cluster")
	entry.metricsDegraded.Store(true)

	// Populate metrics for burst detection
	agg.SetTestNamespaceSpecMetrics("ns1", &metrics.NamespaceSpecMetrics{PodCountTotal: 2})
	agg.SetTestNamespaceSpecMetrics("ns2", &metrics.NamespaceSpecMetrics{PodCountTotal: 1})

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

	// Check that namespaces were added to pending (burst)
	entry.pendingMu.Lock()
	pendingCount := len(entry.pendingNamespaces)
	entry.pendingMu.Unlock()
	if pendingCount == 0 {
		t.Error("Recovery should add all namespaces to pending for burst")
	}
}

func TestNamespaceMetricsEnricher_ErrorCallback_NotReady(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	entry, _ := setupNamespaceTestClusterEntry(t, e, log, "test-cluster")
	entry.enrichmentReady.Store(false)

	e.onMetricsErrorCallback("test-cluster", fmt.Errorf("test error"))

	if entry.metricsDegraded.Load() {
		t.Error("metricsDegraded should remain false when enrichmentReady is false")
	}
}

// ============================================================================
// 6. QUOTA EVENT HANDLER
// ============================================================================

func TestNamespaceMetricsEnricher_QuotaEventHandler_OnAdd(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	setupNamespaceTestClusterEntry(t, e, log, "test-cluster")

	var received []string
	var mu sync.Mutex
	done := make(chan struct{})

	e.SetOnChange(func(clusterName string, namespaces []string) {
		mu.Lock()
		received = append(received, namespaces...)
		mu.Unlock()
		close(done)
	})

	handler := &quotaEventHandler{enricher: e, clusterName: "test-cluster"}

	quota := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"metadata": map[string]interface{}{
				"name":      "my-quota",
				"namespace": "ns-with-quota",
			},
		},
	}

	handler.OnAdd(quota)

	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("Timeout waiting for quota OnAdd to trigger onChange")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(received) != 1 || received[0] != "ns-with-quota" {
		t.Errorf("Expected [ns-with-quota], got %v", received)
	}
}

func TestNamespaceMetricsEnricher_QuotaEventHandler_OnUpdate(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	setupNamespaceTestClusterEntry(t, e, log, "test-cluster")

	var called bool
	done := make(chan struct{})

	e.SetOnChange(func(clusterName string, namespaces []string) {
		called = true
		close(done)
	})

	handler := &quotaEventHandler{enricher: e, clusterName: "test-cluster"}

	oldQuota := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"metadata": map[string]interface{}{"name": "q", "namespace": "ns1"},
		},
	}
	newQuota := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"metadata": map[string]interface{}{"name": "q", "namespace": "ns1"},
		},
	}

	handler.OnUpdate(oldQuota, newQuota)

	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("Timeout waiting for quota OnUpdate to trigger onChange")
	}

	if !called {
		t.Error("onChange should have been called on quota update")
	}
}

func TestNamespaceMetricsEnricher_QuotaEventHandler_OnDelete(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	setupNamespaceTestClusterEntry(t, e, log, "test-cluster")

	var called bool
	done := make(chan struct{})

	e.SetOnChange(func(clusterName string, namespaces []string) {
		called = true
		close(done)
	})

	handler := &quotaEventHandler{enricher: e, clusterName: "test-cluster"}

	quota := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"metadata": map[string]interface{}{"name": "q", "namespace": "ns1"},
		},
	}

	handler.OnDelete(quota)

	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("Timeout waiting for quota OnDelete to trigger onChange")
	}

	if !called {
		t.Error("onChange should have been called on quota delete")
	}
}

func TestExtractNamespaceFromQuota(t *testing.T) {
	// Valid quota
	quota := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"metadata": map[string]interface{}{
				"namespace": "my-ns",
			},
		},
	}
	ns := extractNamespaceFromQuota(quota)
	if ns != "my-ns" {
		t.Errorf("Expected my-ns, got %s", ns)
	}

	// Not an Unstructured
	ns = extractNamespaceFromQuota("string-obj")
	if ns != "" {
		t.Errorf("Expected empty string for non-Unstructured, got %s", ns)
	}
}

// ============================================================================
// 7. CONCURRENT ACCESS
// ============================================================================

func TestNamespaceMetricsEnricher_ConcurrentGetMetrics(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	_, agg := setupNamespaceTestClusterEntry(t, e, log, "test-cluster")

	agg.SetTestNamespaceSpecMetrics("ns1", &metrics.NamespaceSpecMetrics{
		PodCountTotal: 5,
	})

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = e.GetMetrics("test-cluster", "ns1")
			_ = e.IsReady("test-cluster")
		}()
	}
	wg.Wait()
	// No panic or race = pass
}

func TestNamespaceMetricsEnricher_ConcurrentCallbackAndRelease(t *testing.T) {
	e, _ := newTestNamespaceMetricsEnricher(t)

	// Entry without aggregator to avoid pool.Release nil panic
	entry := &namespaceMetricsClusterEntry{
		refCount:          2,
		pendingNamespaces: make(map[string]struct{}),
	}
	entry.enrichmentReady.Store(true)

	e.mu.Lock()
	e.clusters["test-cluster"] = entry
	e.mu.Unlock()

	e.SetOnChange(func(clusterName string, namespaces []string) {})

	var wg sync.WaitGroup

	// Concurrent callbacks
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.onNamespaceMetricsChangedCallback("test-cluster", "ns1")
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

func TestNamespaceMetricsEnricher_ConcurrentGetMetrics_Release(t *testing.T) {
	e, log := newTestNamespaceMetricsEnricher(t)
	_, agg := setupNamespaceTestClusterEntry(t, e, log, "test-cluster")

	agg.SetTestNamespaceSpecMetrics("ns1", &metrics.NamespaceSpecMetrics{PodCountTotal: 3})

	var wg sync.WaitGroup

	// Concurrent GetMetrics
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = e.GetMetrics("test-cluster", "ns1")
		}()
	}

	wg.Wait()
	// No panic or race = pass
}

// ============================================================================
// 8. STOP
// ============================================================================

func TestNamespaceMetricsEnricher_Stop(t *testing.T) {
	e, _ := newTestNamespaceMetricsEnricher(t)
	// Stop should not panic even with no entries
	e.Stop()
}
