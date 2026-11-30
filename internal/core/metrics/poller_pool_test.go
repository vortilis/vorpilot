package metrics

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"

	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// testLogger creates a logger for tests
func testLogger() *logpkg.Logger {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelError, // Minimize output in tests
		Format: "json",
		Output: "stdout",
	})
	if err != nil {
		panic(err) // Should not happen in tests
	}
	return logger
}

// TestPollerPool_AcquireCreate checks that a new entry is created on the first Acquire
func TestPollerPool_AcquireCreate(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	clusterManager := &kubernetes.ClusterManager{} // Mock for the test
	config := DefaultPollerConfig(clusterID)

	// Act
	entry, err := pool.Acquire(clusterID, clusterManager, config)

	// Assert
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	if entry == nil {
		t.Fatal("Expected non-nil entry")
	}

	if entry.clusterID != clusterID {
		t.Errorf("Expected clusterID '%s', got '%s'", clusterID, entry.clusterID)
	}

	refCount := atomic.LoadInt32(&entry.refCount)
	if refCount != 1 {
		t.Errorf("Expected refCount 1, got %d", refCount)
	}

	// Check that the entry was added to the pool
	pool.mu.RLock()
	_, exists := pool.entries[clusterID]
	pool.mu.RUnlock()

	if !exists {
		t.Error("Expected entry to be added to pool")
	}
}

// TestPollerPool_AcquireReuse checks that an existing entry is reused
func TestPollerPool_AcquireReuse(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig(clusterID)

	// First Acquire
	entry1, err := pool.Acquire(clusterID, clusterManager, config)
	if err != nil {
		t.Fatalf("First Acquire failed: %v", err)
	}

	// Act - Second Acquire (should reuse)
	entry2, err := pool.Acquire(clusterID, clusterManager, config)

	// Assert
	if err != nil {
		t.Fatalf("Second Acquire failed: %v", err)
	}

	// Should be the same entry (pointer equality)
	if entry1 != entry2 {
		t.Error("Expected same entry to be reused")
	}

	refCount := atomic.LoadInt32(&entry1.refCount)
	if refCount != 2 {
		t.Errorf("Expected refCount 2 after second Acquire, got %d", refCount)
	}
}

// TestPollerPool_ReferenceCount checks correct refCount increment/decrement
func TestPollerPool_ReferenceCount(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig(clusterID)

	// Act - Multiple Acquires
	entry1, _ := pool.Acquire(clusterID, clusterManager, config)
	entry2, _ := pool.Acquire(clusterID, clusterManager, config)
	entry3, _ := pool.Acquire(clusterID, clusterManager, config)

	// Assert after 3 acquires
	refCount := atomic.LoadInt32(&entry1.refCount)
	if refCount != 3 {
		t.Errorf("Expected refCount 3, got %d", refCount)
	}

	// Act - Release one
	pool.Release(clusterID)

	// Assert after 1 release
	refCount = atomic.LoadInt32(&entry1.refCount)
	if refCount != 2 {
		t.Errorf("Expected refCount 2 after one release, got %d", refCount)
	}

	// Act - Release remaining
	pool.Release(clusterID)
	pool.Release(clusterID)

	// Assert after all releases
	refCount = atomic.LoadInt32(&entry1.refCount)
	if refCount != 0 {
		t.Errorf("Expected refCount 0 after all releases, got %d", refCount)
	}

	// Entry should still exist (TTL not expired)
	pool.mu.RLock()
	_, exists := pool.entries[clusterID]
	pool.mu.RUnlock()

	if !exists {
		t.Error("Expected entry to still exist (TTL not expired)")
	}

	// Suppress "declared but not used" warnings
	_, _, _ = entry1, entry2, entry3
}

// TestPollerPool_TTLCleanup checks cleanup of idle pollers after TTL expiration
func TestPollerPool_TTLCleanup(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	pool.defaultTTL = 100 * time.Millisecond     // Short TTL for the test
	pool.cleanupInterval = 50 * time.Millisecond // Fast cleanup for the test

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pool.Start(ctx)
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig(clusterID)

	// Act - Acquire and Release
	entry, _ := pool.Acquire(clusterID, clusterManager, config)
	pool.Release(clusterID)

	// Assert - Entry should exist immediately after release
	pool.mu.RLock()
	_, exists := pool.entries[clusterID]
	pool.mu.RUnlock()

	if !exists {
		t.Error("Expected entry to exist immediately after release")
	}

	// Wait for TTL to expire and cleanup to run
	time.Sleep(200 * time.Millisecond)

	// Assert - Entry should be cleaned up
	pool.mu.RLock()
	_, exists = pool.entries[clusterID]
	pool.mu.RUnlock()

	if exists {
		t.Error("Expected entry to be cleaned up after TTL expiration")
	}

	_ = entry
}

// TestPollerPool_ConcurrentAcquire checks thread-safety under concurrent Acquire
func TestPollerPool_ConcurrentAcquire(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig(clusterID)

	const goroutines = 100
	var wg sync.WaitGroup
	wg.Add(goroutines)

	// Act - Concurrent Acquires
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			_, err := pool.Acquire(clusterID, clusterManager, config)
			if err != nil {
				t.Errorf("Acquire failed: %v", err)
			}
		}()
	}

	wg.Wait()

	// Assert - Should have exactly one entry
	pool.mu.RLock()
	entry, exists := pool.entries[clusterID]
	pool.mu.RUnlock()

	if !exists {
		t.Fatal("Expected entry to exist")
	}

	// RefCount should be exactly goroutines count
	refCount := atomic.LoadInt32(&entry.refCount)
	if refCount != goroutines {
		t.Errorf("Expected refCount %d, got %d", goroutines, refCount)
	}
}

// TestPollerEntry_CallbackRegistration checks register/unregister of callbacks
func TestPollerEntry_CallbackRegistration(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig(clusterID)

	entry, _ := pool.Acquire(clusterID, clusterManager, config)

	var called atomic.Int32

	callback := func(podMetrics []*metricsv1beta1.PodMetrics, nodeMetrics []*metricsv1beta1.NodeMetrics) {
		called.Add(1)
	}

	// Act - Register callback
	callbackID := entry.RegisterCallback(callback)

	// Assert - Callback registered
	if callbackID == "" {
		t.Error("Expected non-empty callbackID")
	}

	entry.callbacksMutex.RLock()
	callbackCount := len(entry.callbacks)
	entry.callbacksMutex.RUnlock()

	if callbackCount != 1 {
		t.Errorf("Expected 1 callback, got %d", callbackCount)
	}

	// Act - Notify callbacks
	entry.notifyCallbacks(nil, nil)

	// Wait for callback goroutine
	time.Sleep(50 * time.Millisecond)

	// Assert - Callback was called
	if called.Load() != 1 {
		t.Errorf("Expected callback to be called once, got %d", called.Load())
	}

	// Act - Unregister callback
	entry.UnregisterCallback(callbackID)

	// Assert - Callback removed
	entry.callbacksMutex.RLock()
	callbackCount = len(entry.callbacks)
	entry.callbacksMutex.RUnlock()

	if callbackCount != 0 {
		t.Errorf("Expected 0 callbacks after unregister, got %d", callbackCount)
	}
}

// TestPollerEntry_CacheOperations checks updateCache, GetPodMetrics, GetNodeMetrics
func TestPollerEntry_CacheOperations(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig(clusterID)

	entry, _ := pool.Acquire(clusterID, clusterManager, config)

	// Create test metrics
	podMetrics := []*metricsv1beta1.PodMetrics{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pod1",
				Namespace: "default",
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pod2",
				Namespace: "kube-system",
			},
		},
	}

	nodeMetrics := []*metricsv1beta1.NodeMetrics{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "node1",
			},
		},
	}

	// Act - Update cache
	entry.updateCache(podMetrics, nodeMetrics)

	// Assert - GetPodMetrics
	pm1, found := entry.GetPodMetrics("default", "pod1")
	if !found {
		t.Error("Expected to find pod1 in cache")
	}
	if pm1.Name != "pod1" {
		t.Errorf("Expected pod name 'pod1', got '%s'", pm1.Name)
	}

	pm2, found := entry.GetPodMetrics("kube-system", "pod2")
	if !found {
		t.Error("Expected to find pod2 in cache")
	}
	if pm2.Name != "pod2" {
		t.Errorf("Expected pod name 'pod2', got '%s'", pm2.Name)
	}

	// Not found case
	_, found = entry.GetPodMetrics("default", "nonexistent")
	if found {
		t.Error("Expected not to find nonexistent pod")
	}

	// Assert - GetNodeMetrics
	nm1, found := entry.GetNodeMetrics("node1")
	if !found {
		t.Error("Expected to find node1 in cache")
	}
	if nm1.Name != "node1" {
		t.Errorf("Expected node name 'node1', got '%s'", nm1.Name)
	}

	// Not found case
	_, found = entry.GetNodeMetrics("nonexistent")
	if found {
		t.Error("Expected not to find nonexistent node")
	}

	// Assert - GetAllPodMetrics
	allPods := entry.GetAllPodMetrics()
	if len(allPods) != 2 {
		t.Errorf("Expected 2 pods, got %d", len(allPods))
	}

	// Assert - GetAllNodeMetrics
	allNodes := entry.GetAllNodeMetrics()
	if len(allNodes) != 1 {
		t.Errorf("Expected 1 node, got %d", len(allNodes))
	}
}

// TestPollerEntry_IsStale checks staleness detection (>4 minutes)
func TestPollerEntry_IsStale(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig(clusterID)

	entry, _ := pool.Acquire(clusterID, clusterManager, config)

	// Fresh metrics (just updated)
	entry.cacheMutex.Lock()
	entry.lastUpdateTime = time.Now()
	entry.cacheMutex.Unlock()

	// Assert - Not stale
	if entry.IsStale() {
		t.Error("Expected metrics to not be stale immediately after update")
	}

	// Old metrics (>4 minutes ago)
	entry.cacheMutex.Lock()
	entry.lastUpdateTime = time.Now().Add(-5 * time.Minute)
	entry.cacheMutex.Unlock()

	// Assert - Stale
	if !entry.IsStale() {
		t.Error("Expected metrics to be stale after 5 minutes")
	}

	// Just under 4 minutes (3 minutes 59 seconds - should NOT be stale)
	entry.cacheMutex.Lock()
	entry.lastUpdateTime = time.Now().Add(-3*time.Minute - 59*time.Second)
	entry.cacheMutex.Unlock()

	// Assert - Not stale (just under threshold)
	if entry.IsStale() {
		t.Error("Expected metrics to NOT be stale at 3m59s (< threshold)")
	}

	// Just over 4 minutes (4 minutes + 1 millisecond - should be stale)
	entry.cacheMutex.Lock()
	entry.lastUpdateTime = time.Now().Add(-4*time.Minute - time.Millisecond)
	entry.cacheMutex.Unlock()

	// Assert - Stale (just over threshold)
	if !entry.IsStale() {
		t.Error("Expected metrics to be stale at 4 minutes + 1ms")
	}
}

// TestPollerEntry_InvalidateCache checks that the cache is cleared on degradation
func TestPollerEntry_InvalidateCache(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig(clusterID)

	entry, _ := pool.Acquire(clusterID, clusterManager, config)

	// Populate cache
	podMetrics := []*metricsv1beta1.PodMetrics{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pod1",
				Namespace: "default",
			},
		},
	}

	entry.updateCache(podMetrics, nil)

	// Assert - Cache has data
	_, found := entry.GetPodMetrics("default", "pod1")
	if !found {
		t.Error("Expected cache to have data before invalidation")
	}

	// Act - Invalidate cache
	entry.InvalidateCache()

	// Assert - Cache is empty
	_, found = entry.GetPodMetrics("default", "pod1")
	if found {
		t.Error("Expected cache to be empty after invalidation")
	}

	// Assert - lastUpdateTime is zero
	lastUpdate := entry.GetLastUpdateTime()
	if !lastUpdate.IsZero() {
		t.Error("Expected lastUpdateTime to be zero after invalidation")
	}

	// Assert - IsStale returns true
	if !entry.IsStale() {
		t.Error("Expected metrics to be stale after invalidation")
	}
}

// TestPollerEntry_NotifyCallbacks checks that all registered callbacks are called
func TestPollerEntry_NotifyCallbacks(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig(clusterID)

	entry, _ := pool.Acquire(clusterID, clusterManager, config)

	var called1, called2, called3 atomic.Int32

	callback1 := func(pods []*metricsv1beta1.PodMetrics, nodes []*metricsv1beta1.NodeMetrics) {
		called1.Add(1)
	}
	callback2 := func(pods []*metricsv1beta1.PodMetrics, nodes []*metricsv1beta1.NodeMetrics) {
		called2.Add(1)
	}
	callback3 := func(pods []*metricsv1beta1.PodMetrics, nodes []*metricsv1beta1.NodeMetrics) {
		called3.Add(1)
	}

	// Register multiple callbacks
	entry.RegisterCallback(callback1)
	entry.RegisterCallback(callback2)
	entry.RegisterCallback(callback3)

	// Act - Notify all callbacks
	entry.notifyCallbacks(nil, nil)

	// Wait for callback goroutines
	time.Sleep(100 * time.Millisecond)

	// Assert - All callbacks were called
	if called1.Load() != 1 {
		t.Errorf("Expected callback1 to be called once, got %d", called1.Load())
	}
	if called2.Load() != 1 {
		t.Errorf("Expected callback2 to be called once, got %d", called2.Load())
	}
	if called3.Load() != 1 {
		t.Errorf("Expected callback3 to be called once, got %d", called3.Load())
	}
}

// TestPollerEntry_CallbackPanic checks failure isolation (panic recovery)
func TestPollerEntry_CallbackPanic(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig(clusterID)

	entry, _ := pool.Acquire(clusterID, clusterManager, config)

	var calledBefore, calledAfter atomic.Int32

	callbackPanic := func(pods []*metricsv1beta1.PodMetrics, nodes []*metricsv1beta1.NodeMetrics) {
		panic("test panic")
	}

	callbackBefore := func(pods []*metricsv1beta1.PodMetrics, nodes []*metricsv1beta1.NodeMetrics) {
		calledBefore.Add(1)
	}

	callbackAfter := func(pods []*metricsv1beta1.PodMetrics, nodes []*metricsv1beta1.NodeMetrics) {
		calledAfter.Add(1)
	}

	// Register callbacks (panic in the middle)
	entry.RegisterCallback(callbackBefore)
	entry.RegisterCallback(callbackPanic)
	entry.RegisterCallback(callbackAfter)

	// Act - Notify callbacks (should not crash despite panic)
	entry.notifyCallbacks(nil, nil)

	// Wait for callback goroutines
	time.Sleep(100 * time.Millisecond)

	// Assert - Other callbacks were still called despite panic
	if calledBefore.Load() != 1 {
		t.Errorf("Expected callbackBefore to be called, got %d", calledBefore.Load())
	}
	if calledAfter.Load() != 1 {
		t.Errorf("Expected callbackAfter to be called despite panic, got %d", calledAfter.Load())
	}
}

// TestPollerEntry_ThreadSafety checks concurrent cache access (race detector)
func TestPollerEntry_ThreadSafety(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig(clusterID)

	entry, _ := pool.Acquire(clusterID, clusterManager, config)

	const goroutines = 50
	var wg sync.WaitGroup
	wg.Add(goroutines * 3) // 3 operations per goroutine

	// Create test data
	podMetrics := []*metricsv1beta1.PodMetrics{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pod1",
				Namespace: "default",
			},
		},
	}

	// Act - Concurrent operations
	// Writer goroutines (updateCache)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			entry.updateCache(podMetrics, nil)
		}()
	}

	// Reader goroutines (GetPodMetrics)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			_, _ = entry.GetPodMetrics("default", "pod1")
		}()
	}

	// Reader goroutines (GetAllPodMetrics)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			_ = entry.GetAllPodMetrics()
		}()
	}

	wg.Wait()

	// Assert - No data races (will be caught by -race flag)
	// If we reach here without panic, test passes
}

// TestPollerPool_MultipleCluster checks working with several clusters
func TestPollerPool_MultipleClusters(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig("test")

	// Act - Acquire entries for multiple clusters
	entry1, _ := pool.Acquire("cluster1", clusterManager, config)
	entry2, _ := pool.Acquire("cluster2", clusterManager, config)
	entry3, _ := pool.Acquire("cluster3", clusterManager, config)

	// Assert - All entries are different
	if entry1 == entry2 || entry1 == entry3 || entry2 == entry3 {
		t.Error("Expected different entries for different clusters")
	}

	// Assert - Pool has 3 entries
	pool.mu.RLock()
	entriesCount := len(pool.entries)
	pool.mu.RUnlock()

	if entriesCount != 3 {
		t.Errorf("Expected 3 entries in pool, got %d", entriesCount)
	}

	// Assert - Each entry has correct clusterID
	if entry1.clusterID != "cluster1" {
		t.Errorf("Expected clusterID 'cluster1', got '%s'", entry1.clusterID)
	}
	if entry2.clusterID != "cluster2" {
		t.Errorf("Expected clusterID 'cluster2', got '%s'", entry2.clusterID)
	}
	if entry3.clusterID != "cluster3" {
		t.Errorf("Expected clusterID 'cluster3', got '%s'", entry3.clusterID)
	}
}

// TestPollerPool_Stop checks graceful shutdown
func TestPollerPool_Stop(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pool.Start(ctx)

	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig("test")

	// Acquire some entries
	_, _ = pool.Acquire("cluster1", clusterManager, config)
	_, _ = pool.Acquire("cluster2", clusterManager, config)

	// Act - Stop pool
	err := pool.Stop()

	// Assert - No error
	if err != nil {
		t.Errorf("Expected no error on Stop, got %v", err)
	}

	// Assert - All entries removed
	pool.mu.RLock()
	entriesCount := len(pool.entries)
	pool.mu.RUnlock()

	if entriesCount != 0 {
		t.Errorf("Expected 0 entries after Stop, got %d", entriesCount)
	}
}

// ============================================================================
// LIFECYCLE CALLBACKS TESTS
// ============================================================================

// TestPollerEntry_RegisterDegradationCallback checks registering a degradation callback
func TestPollerEntry_RegisterDegradationCallback(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	config := DefaultPollerConfig(clusterID)
	entry, _ := pool.Acquire(clusterID, &kubernetes.ClusterManager{}, config)

	// Act
	callbackID := entry.RegisterDegradationCallback(func(clusterID string) {
		// No-op callback for test
	})

	// Assert
	if callbackID == "" {
		t.Error("Expected non-empty callbackID")
	}

	entry.lifecycleCallbacksMutex.RLock()
	callbacksCount := len(entry.degradationCallbacks)
	entry.lifecycleCallbacksMutex.RUnlock()

	if callbacksCount != 1 {
		t.Errorf("Expected 1 degradation callback, got %d", callbacksCount)
	}
}

// TestPollerEntry_RegisterRestorationCallback checks registering a restoration callback
func TestPollerEntry_RegisterRestorationCallback(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	config := DefaultPollerConfig(clusterID)
	entry, _ := pool.Acquire(clusterID, &kubernetes.ClusterManager{}, config)

	// Act
	callbackID := entry.RegisterRestorationCallback(func(clusterID string, podMetrics []*metricsv1beta1.PodMetrics) {
		// No-op callback for test
	})

	// Assert
	if callbackID == "" {
		t.Error("Expected non-empty callbackID")
	}

	entry.lifecycleCallbacksMutex.RLock()
	callbacksCount := len(entry.restorationCallbacks)
	entry.lifecycleCallbacksMutex.RUnlock()

	if callbacksCount != 1 {
		t.Errorf("Expected 1 restoration callback, got %d", callbacksCount)
	}
}

// TestPollerEntry_UnregisterDegradationCallback checks removing a degradation callback
func TestPollerEntry_UnregisterDegradationCallback(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	config := DefaultPollerConfig(clusterID)
	entry, _ := pool.Acquire(clusterID, &kubernetes.ClusterManager{}, config)

	callbackID := entry.RegisterDegradationCallback(func(clusterID string) {})

	// Act
	entry.UnregisterDegradationCallback(callbackID)

	// Assert
	entry.lifecycleCallbacksMutex.RLock()
	callbacksCount := len(entry.degradationCallbacks)
	entry.lifecycleCallbacksMutex.RUnlock()

	if callbacksCount != 0 {
		t.Errorf("Expected 0 degradation callbacks after unregister, got %d", callbacksCount)
	}
}

// TestPollerEntry_UnregisterRestorationCallback checks removing a restoration callback
func TestPollerEntry_UnregisterRestorationCallback(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	config := DefaultPollerConfig(clusterID)
	entry, _ := pool.Acquire(clusterID, &kubernetes.ClusterManager{}, config)

	callbackID := entry.RegisterRestorationCallback(func(clusterID string, podMetrics []*metricsv1beta1.PodMetrics) {})

	// Act
	entry.UnregisterRestorationCallback(callbackID)

	// Assert
	entry.lifecycleCallbacksMutex.RLock()
	callbacksCount := len(entry.restorationCallbacks)
	entry.lifecycleCallbacksMutex.RUnlock()

	if callbacksCount != 0 {
		t.Errorf("Expected 0 restoration callbacks after unregister, got %d", callbacksCount)
	}
}

// TestPollerEntry_NotifyDegradation checks that degradation callbacks are called
func TestPollerEntry_NotifyDegradation(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	config := DefaultPollerConfig(clusterID)
	entry, _ := pool.Acquire(clusterID, &kubernetes.ClusterManager{}, config)

	var callbackCalled atomic.Bool
	var receivedClusterID string
	var wg sync.WaitGroup
	wg.Add(1)

	entry.RegisterDegradationCallback(func(cluster string) {
		receivedClusterID = cluster
		callbackCalled.Store(true)
		wg.Done()
	})

	// Act
	entry.NotifyDegradation()

	// Wait for callback (executed in goroutine)
	wg.Wait()

	// Assert
	if !callbackCalled.Load() {
		t.Error("Expected degradation callback to be called")
	}

	if receivedClusterID != clusterID {
		t.Errorf("Expected clusterID '%s', got '%s'", clusterID, receivedClusterID)
	}
}

// TestPollerEntry_NotifyRestoration checks that restoration callbacks are called
func TestPollerEntry_NotifyRestoration(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	config := DefaultPollerConfig(clusterID)
	entry, _ := pool.Acquire(clusterID, &kubernetes.ClusterManager{}, config)

	var callbackCalled atomic.Bool
	var receivedClusterID string
	var receivedPodMetrics []*metricsv1beta1.PodMetrics
	var wg sync.WaitGroup
	wg.Add(1)

	entry.RegisterRestorationCallback(func(cluster string, podMetrics []*metricsv1beta1.PodMetrics) {
		receivedClusterID = cluster
		receivedPodMetrics = podMetrics
		callbackCalled.Store(true)
		wg.Done()
	})

	// Prepare the test metrics
	testPodMetrics := []*metricsv1beta1.PodMetrics{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-pod",
				Namespace: "default",
			},
		},
	}

	// Act
	entry.NotifyRestoration(testPodMetrics)

	// Wait for callback (executed in goroutine)
	wg.Wait()

	// Assert
	if !callbackCalled.Load() {
		t.Error("Expected restoration callback to be called")
	}

	if receivedClusterID != clusterID {
		t.Errorf("Expected clusterID '%s', got '%s'", clusterID, receivedClusterID)
	}

	if len(receivedPodMetrics) != 1 {
		t.Errorf("Expected 1 pod metric, got %d", len(receivedPodMetrics))
	}
}

// TestPollerEntry_NotifyDegradation_MultipleCallbacks checks that several callbacks are called
func TestPollerEntry_NotifyDegradation_MultipleCallbacks(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	config := DefaultPollerConfig(clusterID)
	entry, _ := pool.Acquire(clusterID, &kubernetes.ClusterManager{}, config)

	var callback1Called atomic.Bool
	var callback2Called atomic.Bool
	var wg sync.WaitGroup
	wg.Add(2)

	entry.RegisterDegradationCallback(func(cluster string) {
		callback1Called.Store(true)
		wg.Done()
	})

	entry.RegisterDegradationCallback(func(cluster string) {
		callback2Called.Store(true)
		wg.Done()
	})

	// Act
	entry.NotifyDegradation()

	// Wait for callbacks
	wg.Wait()

	// Assert
	if !callback1Called.Load() {
		t.Error("Expected callback 1 to be called")
	}

	if !callback2Called.Load() {
		t.Error("Expected callback 2 to be called")
	}
}

// TestPollerEntry_NotifyDegradation_NoCallbacks checks that NotifyDegradation does not fail without callbacks
func TestPollerEntry_NotifyDegradation_NoCallbacks(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	config := DefaultPollerConfig(clusterID)
	entry, _ := pool.Acquire(clusterID, &kubernetes.ClusterManager{}, config)

	// Act - should not panic
	entry.NotifyDegradation()

	// Assert - no panic = success
}

// TestPollerEntry_NotifyRestoration_NoCallbacks checks that NotifyRestoration does not fail without callbacks
func TestPollerEntry_NotifyRestoration_NoCallbacks(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	config := DefaultPollerConfig(clusterID)
	entry, _ := pool.Acquire(clusterID, &kubernetes.ClusterManager{}, config)

	testPodMetrics := []*metricsv1beta1.PodMetrics{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "test-pod",
			},
		},
	}

	// Act - should not panic
	entry.NotifyRestoration(testPodMetrics)

	// Assert - no panic = success
}

// TestPollerEntry_NotifyDegradation_PanicRecovery checks recovery from a panic in a callback
func TestPollerEntry_NotifyDegradation_PanicRecovery(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	config := DefaultPollerConfig(clusterID)
	entry, _ := pool.Acquire(clusterID, &kubernetes.ClusterManager{}, config)

	var panicCallbackDone atomic.Bool
	var normalCallbackCalled atomic.Bool
	var wg sync.WaitGroup
	wg.Add(2)

	// A callback that panics
	entry.RegisterDegradationCallback(func(cluster string) {
		panicCallbackDone.Store(true)
		wg.Done()
		panic("test panic")
	})

	// A callback that does NOT panic
	entry.RegisterDegradationCallback(func(cluster string) {
		normalCallbackCalled.Store(true)
		wg.Done()
	})

	// Act
	entry.NotifyDegradation()

	// Wait for callbacks
	wg.Wait()

	// Give time for the recovery
	time.Sleep(100 * time.Millisecond)

	// Assert - both callbacks must be called (panic recovery does not block the others)
	if !panicCallbackDone.Load() {
		t.Error("Expected panic callback to be started")
	}

	if !normalCallbackCalled.Load() {
		t.Error("Expected normal callback to be called despite panic in another callback")
	}
}

// ============================================================================
// Resilience: Tests for Error/Recovery Callbacks
// ============================================================================

// TestPollerEntry_RegisterErrorCallback checks registering an error callback
func TestPollerEntry_RegisterErrorCallback(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	entry := &PollerEntry{
		clusterID:      clusterID,
		errorCallbacks: make(map[string]MetricsErrorCallback),
		logger:         testLogger(),
		nextCallbackID: 0,
	}

	// Act
	callbackID := entry.RegisterErrorCallback(func(err error) {
		// Test callback
	})

	// Assert
	if callbackID == "" {
		t.Error("Expected non-empty callbackID")
	}

	if len(entry.errorCallbacks) != 1 {
		t.Errorf("Expected 1 error callback, got %d", len(entry.errorCallbacks))
	}

	if _, exists := entry.errorCallbacks[callbackID]; !exists {
		t.Error("Expected callback to be registered")
	}
}

// TestPollerEntry_RegisterRecoveryCallback checks registering a recovery callback
func TestPollerEntry_RegisterRecoveryCallback(t *testing.T) {
	// Arrange
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster"
	entry := &PollerEntry{
		clusterID:         clusterID,
		recoveryCallbacks: make(map[string]MetricsRecoveryCallback),
		logger:            testLogger(),
		nextCallbackID:    0,
	}

	// Act
	callbackID := entry.RegisterRecoveryCallback(func(podMetrics []*metricsv1beta1.PodMetrics, nodeMetrics []*metricsv1beta1.NodeMetrics) {
		// Test callback
	})

	// Assert
	if callbackID == "" {
		t.Error("Expected non-empty callbackID")
	}

	if len(entry.recoveryCallbacks) != 1 {
		t.Errorf("Expected 1 recovery callback, got %d", len(entry.recoveryCallbacks))
	}

	if _, exists := entry.recoveryCallbacks[callbackID]; !exists {
		t.Error("Expected callback to be registered")
	}
}

// TestPollerEntry_UnregisterErrorCallback checks removing an error callback
func TestPollerEntry_UnregisterErrorCallback(t *testing.T) {
	// Arrange
	entry := &PollerEntry{
		clusterID:      "test-cluster",
		errorCallbacks: make(map[string]MetricsErrorCallback),
		logger:         testLogger(),
		nextCallbackID: 0,
	}

	callbackID := entry.RegisterErrorCallback(func(err error) {})

	// Act
	entry.UnregisterErrorCallback(callbackID)

	// Assert
	if len(entry.errorCallbacks) != 0 {
		t.Errorf("Expected 0 error callbacks after unregister, got %d", len(entry.errorCallbacks))
	}
}

// TestPollerEntry_UnregisterRecoveryCallback checks removing a recovery callback
func TestPollerEntry_UnregisterRecoveryCallback(t *testing.T) {
	// Arrange
	entry := &PollerEntry{
		clusterID:         "test-cluster",
		recoveryCallbacks: make(map[string]MetricsRecoveryCallback),
		logger:            testLogger(),
		nextCallbackID:    0,
	}

	callbackID := entry.RegisterRecoveryCallback(func(podMetrics []*metricsv1beta1.PodMetrics, nodeMetrics []*metricsv1beta1.NodeMetrics) {})

	// Act
	entry.UnregisterRecoveryCallback(callbackID)

	// Assert
	if len(entry.recoveryCallbacks) != 0 {
		t.Errorf("Expected 0 recovery callbacks after unregister, got %d", len(entry.recoveryCallbacks))
	}
}

// TestPollerEntry_NotifyError checks that error callbacks are called
func TestPollerEntry_NotifyError(t *testing.T) {
	// Arrange
	entry := &PollerEntry{
		clusterID:      "test-cluster",
		errorCallbacks: make(map[string]MetricsErrorCallback),
		logger:         testLogger(),
		nextCallbackID: 0,
	}

	var called atomic.Bool
	var receivedErr error
	var mu sync.Mutex
	var wg sync.WaitGroup
	wg.Add(1)

	entry.RegisterErrorCallback(func(err error) {
		mu.Lock()
		receivedErr = err
		mu.Unlock()
		called.Store(true)
		wg.Done()
	})

	testErr := &testError{message: "test error"}

	// Act
	entry.notifyError(testErr)

	// Wait for callback
	wg.Wait()

	// Assert
	if !called.Load() {
		t.Error("Expected error callback to be called")
	}

	mu.Lock()
	if receivedErr == nil || receivedErr.Error() != "test error" {
		t.Errorf("Expected error 'test error', got %v", receivedErr)
	}
	mu.Unlock()
}

// TestPollerEntry_NotifyRecovery checks that recovery callbacks are called
func TestPollerEntry_NotifyRecovery(t *testing.T) {
	// Arrange
	entry := &PollerEntry{
		clusterID:         "test-cluster",
		recoveryCallbacks: make(map[string]MetricsRecoveryCallback),
		logger:            testLogger(),
		nextCallbackID:    0,
	}

	var called atomic.Bool
	var receivedPodCount, receivedNodeCount int
	var mu sync.Mutex
	var wg sync.WaitGroup
	wg.Add(1)

	entry.RegisterRecoveryCallback(func(podMetrics []*metricsv1beta1.PodMetrics, nodeMetrics []*metricsv1beta1.NodeMetrics) {
		mu.Lock()
		receivedPodCount = len(podMetrics)
		receivedNodeCount = len(nodeMetrics)
		mu.Unlock()
		called.Store(true)
		wg.Done()
	})

	// Create test metrics
	podMetrics := []*metricsv1beta1.PodMetrics{
		{ObjectMeta: metav1.ObjectMeta{Name: "pod1"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "pod2"}},
	}
	nodeMetrics := []*metricsv1beta1.NodeMetrics{
		{ObjectMeta: metav1.ObjectMeta{Name: "node1"}},
	}

	// Act
	entry.notifyRecovery(podMetrics, nodeMetrics)

	// Wait for callback
	wg.Wait()

	// Assert
	if !called.Load() {
		t.Error("Expected recovery callback to be called")
	}

	mu.Lock()
	if receivedPodCount != 2 {
		t.Errorf("Expected 2 pod metrics, got %d", receivedPodCount)
	}
	if receivedNodeCount != 1 {
		t.Errorf("Expected 1 node metric, got %d", receivedNodeCount)
	}
	mu.Unlock()
}

// TestPollerEntry_NotifyError_MultipleCallbacks checks that several error callbacks are called
func TestPollerEntry_NotifyError_MultipleCallbacks(t *testing.T) {
	// Arrange
	entry := &PollerEntry{
		clusterID:      "test-cluster",
		errorCallbacks: make(map[string]MetricsErrorCallback),
		logger:         testLogger(),
		nextCallbackID: 0,
	}

	var callback1Called, callback2Called atomic.Bool
	var wg sync.WaitGroup
	wg.Add(2)

	entry.RegisterErrorCallback(func(err error) {
		callback1Called.Store(true)
		wg.Done()
	})

	entry.RegisterErrorCallback(func(err error) {
		callback2Called.Store(true)
		wg.Done()
	})

	testErr := &testError{message: "test error"}

	// Act
	entry.notifyError(testErr)

	// Wait for callbacks
	wg.Wait()

	// Assert
	if !callback1Called.Load() {
		t.Error("Expected callback1 to be called")
	}
	if !callback2Called.Load() {
		t.Error("Expected callback2 to be called")
	}
}

// TestPollerEntry_NotifyError_NoCallbacks checks the behavior without callbacks
func TestPollerEntry_NotifyError_NoCallbacks(t *testing.T) {
	// Arrange
	entry := &PollerEntry{
		clusterID:      "test-cluster",
		errorCallbacks: make(map[string]MetricsErrorCallback),
		logger:         testLogger(),
		nextCallbackID: 0,
	}

	testErr := &testError{message: "test error"}

	// Act & Assert - should not panic
	entry.notifyError(testErr)
}

// TestPollerEntry_ErrorCallback_PanicRecovery checks recovery from a panic in a callback
func TestPollerEntry_ErrorCallback_PanicRecovery(t *testing.T) {
	// Arrange
	entry := &PollerEntry{
		clusterID:      "test-cluster",
		errorCallbacks: make(map[string]MetricsErrorCallback),
		logger:         testLogger(),
		nextCallbackID: 0,
	}

	var panicCallbackDone atomic.Bool
	var normalCallbackCalled atomic.Bool
	var wg sync.WaitGroup
	wg.Add(2)

	// Callback that panics
	entry.RegisterErrorCallback(func(err error) {
		panicCallbackDone.Store(true)
		wg.Done()
		panic("test panic in error callback")
	})

	// Normal callback
	entry.RegisterErrorCallback(func(err error) {
		normalCallbackCalled.Store(true)
		wg.Done()
	})

	testErr := &testError{message: "test error"}

	// Act
	entry.notifyError(testErr)

	// Wait for callbacks
	wg.Wait()

	// Give time for the recovery
	time.Sleep(100 * time.Millisecond)

	// Assert - both callbacks must be called (panic recovery does not block the others)
	if !panicCallbackDone.Load() {
		t.Error("Expected panic callback to be started")
	}

	if !normalCallbackCalled.Load() {
		t.Error("Expected normal callback to be called despite panic in another callback")
	}
}

// testError - helper struct for tests
type testError struct {
	message string
}

func (e *testError) Error() string {
	return e.message
}

// TestPollerEntry_CreatePoller_Concurrent checks that concurrent calls to
// CreatePoller on one entry:
//  1. do NOT create a race condition (go test -race)
//  2. result in exactly one poller being created
//  3. do NOT cause a goroutine leak (CAS losers do not Start)
//
// Reproduces the scenario of parallel WatchResources subscriptions
// on one cluster → concurrent CreatePoller().
//
// Covers the atomic.Pointer + CAS-based idempotent CreatePoller
func TestPollerEntry_CreatePoller_Concurrent(t *testing.T) {
	const numGoroutines = 50

	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "test-cluster-concurrent"
	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig(clusterID)

	entry, err := pool.Acquire(clusterID, clusterManager, config)
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}

	// Baseline for the goroutine count: collect garbage BEFORE the test to stabilize the number of goroutines.
	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	goroutinesBefore := runtime.NumGoroutine()

	// Arrange: a synchronizing barrier (start channel) + WaitGroup.
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(numGoroutines)

	errs := make(chan error, numGoroutines)

	for i := 0; i < numGoroutines; i++ {
		go func() {
			defer wg.Done()
			<-start // all start at the same time — maximizes the chance of a race
			if err := entry.CreatePoller(); err != nil {
				errs <- err
			}
		}()
	}

	// Act: release everyone at once.
	close(start)
	wg.Wait()
	close(errs)

	// Assert 1: no call returned an error.
	for err := range errs {
		t.Errorf("CreatePoller returned unexpected error: %v", err)
	}

	// Assert 2: the entry holds exactly ONE poller (non-nil).
	loaded := entry.poller.Load()
	if loaded == nil {
		t.Fatal("Expected entry.poller to be non-nil after CreatePoller")
	}

	// Assert 3: a repeated call is idempotent — creates no new poller, the same pointer.
	if err := entry.CreatePoller(); err != nil {
		t.Fatalf("Second CreatePoller after success should be nil: %v", err)
	}
	if entry.poller.Load() != loaded {
		t.Error("Second CreatePoller changed entry.poller pointer — not idempotent")
	}

	// Stop the poller so its pollingLoop goroutine finishes BEFORE the goroutine count is compared.
	loaded.Stop()

	// Forced GC + sleep — wait for the CAS-losing pollers to be collected.
	runtime.GC()
	time.Sleep(100 * time.Millisecond)

	// Assert 4: no goroutine leak.
	// Expect goroutinesBefore - 1 (Stop ended pollingLoop) ± 1 (jitter from GC goroutines).
	//
	// The point: if the CAS losers called Start(), numGoroutines - 1 = 49 extra goroutines
	// would live here. A tolerance of ≤ 2 can in no way mask a leak of 49 goroutines.
	goroutinesAfter := runtime.NumGoroutine()
	leak := goroutinesAfter - goroutinesBefore
	if leak > 2 {
		t.Errorf("Goroutine leak detected: before=%d, after=%d, delta=%d (expected ≤ 2)",
			goroutinesBefore, goroutinesAfter, leak)
	}
}
