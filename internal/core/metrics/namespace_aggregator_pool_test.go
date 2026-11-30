// Package metrics - namespace_aggregator_pool_test.go
//
// Unit tests for NamespaceMetricsAggregatorPool:
// - Constructor with defaults and custom config
// - GetOrCreate creates and returns existing aggregator
// - Release starts TTL timer, re-Acquire cancels it
// - TTL expiry stops and removes aggregator
// - Concurrent access safety
// - Stop (graceful shutdown)
//
// Strategy: Uses real InformerPool with fake dynamic client.
// Pool tests verify reference counting and TTL behavior.
package metrics

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
)

// ============================================================================
// TEST HELPERS
// ============================================================================

// newTestNamespacePool creates a pool with short TTL for testing.
func newTestNamespacePool(t *testing.T) *NamespaceMetricsAggregatorPool {
	t.Helper()
	logger := newTestLogger(t)

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = metricsv1beta1.AddToScheme(scheme)

	dynamicClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		scheme,
		map[schema.GroupVersionResource]string{
			{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "podmetrics"}:  "PodMetricsList",
			{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "nodemetrics"}: "NodeMetricsList",
		},
	)

	pool, clusterManager := newTestInformerPoolWithCluster(dynamicClient, logger)
	pollerPool := NewMetricsPollerPool(nil, logger)

	return NewNamespaceMetricsAggregatorPool(
		&NamespaceMetricsAggregatorPoolConfig{
			TTL:              200 * time.Millisecond, // short for tests
			StartTimeout:     5 * time.Second,
			DebounceInterval: 1 * time.Millisecond,
		},
		pool, clusterManager, pollerPool, logger,
	)
}

// ============================================================================
// 1. CONSTRUCTOR
// ============================================================================

func TestNamespaceAggregatorPool_Constructor_Defaults(t *testing.T) {
	logger := newTestLogger(t)
	pool, cm := newTestInformerPoolWithCluster(nil, logger)
	pp := NewMetricsPollerPool(nil, logger)

	p := NewNamespaceMetricsAggregatorPool(nil, pool, cm, pp, logger)
	require.NotNil(t, p)

	stats := p.GetStats()
	assert.Equal(t, int32(0), stats.ActiveAggregators)
	assert.Equal(t, 5*time.Minute, stats.TTLDuration)
}

func TestNamespaceAggregatorPool_Constructor_CustomConfig(t *testing.T) {
	logger := newTestLogger(t)
	pool, cm := newTestInformerPoolWithCluster(nil, logger)
	pp := NewMetricsPollerPool(nil, logger)

	p := NewNamespaceMetricsAggregatorPool(&NamespaceMetricsAggregatorPoolConfig{
		TTL:              10 * time.Minute,
		StartTimeout:     30 * time.Second,
		DebounceInterval: 50 * time.Millisecond,
	}, pool, cm, pp, logger)

	stats := p.GetStats()
	assert.Equal(t, 10*time.Minute, stats.TTLDuration)
}

// ============================================================================
// 2. LIFECYCLE: GetOrCreate
// ============================================================================

func TestNamespaceAggregatorPool_GetOrCreate_New(t *testing.T) {
	pool := newTestNamespacePool(t)
	defer func() { _ = pool.Stop(5 * time.Second) }()

	managed, err := pool.GetOrCreate("test-cluster")
	require.NoError(t, err)
	require.NotNil(t, managed)
	require.NotNil(t, managed.GetAggregator())

	assert.Equal(t, int32(1), managed.GetAggregator().GetRefCount())
	assert.True(t, managed.GetAggregator().IsStarted())
	assert.Equal(t, []string{"test-cluster"}, pool.ListAggregators())
}

func TestNamespaceAggregatorPool_GetOrCreate_Existing(t *testing.T) {
	pool := newTestNamespacePool(t)
	defer func() { _ = pool.Stop(5 * time.Second) }()

	managed1, err := pool.GetOrCreate("test-cluster")
	require.NoError(t, err)

	managed2, err := pool.GetOrCreate("test-cluster")
	require.NoError(t, err)

	// Same aggregator, refCount incremented
	assert.Equal(t, managed1.GetAggregator(), managed2.GetAggregator())
	assert.Equal(t, int32(2), managed2.GetAggregator().GetRefCount())
}

func TestNamespaceAggregatorPool_GetOrCreateWithContext(t *testing.T) {
	pool := newTestNamespacePool(t)
	defer func() { _ = pool.Stop(5 * time.Second) }()

	ctx := context.Background()
	managed, err := pool.GetOrCreateWithContext(ctx, "test-cluster")
	require.NoError(t, err)
	require.NotNil(t, managed)
	assert.True(t, managed.GetAggregator().IsStarted())
}

// ============================================================================
// 3. RELEASE + TTL
// ============================================================================

func TestNamespaceAggregatorPool_Release_StartsTTL(t *testing.T) {
	pool := newTestNamespacePool(t) // TTL = 200ms
	defer func() { _ = pool.Stop(5 * time.Second) }()

	managed, err := pool.GetOrCreate("test-cluster")
	require.NoError(t, err)

	// Release to refCount=0 → TTL starts
	err = pool.Release("test-cluster")
	require.NoError(t, err)
	assert.Equal(t, int32(0), managed.GetAggregator().GetRefCount())

	// Still in pool before TTL expires
	assert.Equal(t, 1, len(pool.ListAggregators()))

	// Wait for TTL expiry
	time.Sleep(400 * time.Millisecond)

	// Removed from pool
	assert.Equal(t, 0, len(pool.ListAggregators()))
}

func TestNamespaceAggregatorPool_ReAcquire_CancelsTTL(t *testing.T) {
	pool := newTestNamespacePool(t) // TTL = 200ms
	defer func() { _ = pool.Stop(5 * time.Second) }()

	_, err := pool.GetOrCreate("test-cluster")
	require.NoError(t, err)

	// Release → TTL starts
	err = pool.Release("test-cluster")
	require.NoError(t, err)

	// Re-acquire before TTL expires
	time.Sleep(50 * time.Millisecond)
	managed2, err := pool.GetOrCreate("test-cluster")
	require.NoError(t, err)
	assert.Equal(t, int32(1), managed2.GetAggregator().GetRefCount())

	// Wait past original TTL
	time.Sleep(300 * time.Millisecond)

	// Should still be in pool (TTL cancelled by re-acquire)
	assert.Equal(t, 1, len(pool.ListAggregators()))
}

func TestNamespaceAggregatorPool_Release_NotFound(t *testing.T) {
	pool := newTestNamespacePool(t)
	defer func() { _ = pool.Stop(5 * time.Second) }()

	err := pool.Release("nonexistent")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

// ============================================================================
// 4. REFCOUNT
// ============================================================================

func TestNamespaceAggregatorPool_MultipleAcquireRelease(t *testing.T) {
	pool := newTestNamespacePool(t)
	defer func() { _ = pool.Stop(5 * time.Second) }()

	// 3 acquires
	_, err := pool.GetOrCreate("test-cluster")
	require.NoError(t, err)
	_, err = pool.GetOrCreate("test-cluster")
	require.NoError(t, err)
	m, err := pool.GetOrCreate("test-cluster")
	require.NoError(t, err)
	assert.Equal(t, int32(3), m.GetAggregator().GetRefCount())

	// 2 releases — TTL should NOT start
	_ = pool.Release("test-cluster")
	_ = pool.Release("test-cluster")
	assert.Equal(t, int32(1), m.GetAggregator().GetRefCount())

	time.Sleep(300 * time.Millisecond)
	assert.Equal(t, 1, len(pool.ListAggregators()), "TTL should not start with refCount > 0")

	// Last release → TTL starts
	_ = pool.Release("test-cluster")
	time.Sleep(300 * time.Millisecond)
	assert.Equal(t, 0, len(pool.ListAggregators()))
}

// ============================================================================
// 5. STOP (graceful shutdown)
// ============================================================================

func TestNamespaceAggregatorPool_Stop(t *testing.T) {
	pool := newTestNamespacePool(t)

	_, err := pool.GetOrCreate("test-cluster")
	require.NoError(t, err)

	assert.Equal(t, 1, len(pool.ListAggregators()))

	err = pool.Stop(5 * time.Second)
	require.NoError(t, err)

	assert.Equal(t, 0, len(pool.ListAggregators()))
}

func TestNamespaceAggregatorPool_Stop_Idempotent(t *testing.T) {
	pool := newTestNamespacePool(t)

	err := pool.Stop(5 * time.Second)
	require.NoError(t, err)

	// Second stop should also succeed (sync.Once)
	err = pool.Stop(5 * time.Second)
	require.NoError(t, err)
}

// ============================================================================
// 6. READ-ONLY ACCESSORS
// ============================================================================

func TestNamespaceAggregatorPool_GetAggregator(t *testing.T) {
	pool := newTestNamespacePool(t)
	defer func() { _ = pool.Stop(5 * time.Second) }()

	// Not found
	agg, ok := pool.GetAggregator("test-cluster")
	assert.False(t, ok)
	assert.Nil(t, agg)

	// Create
	_, err := pool.GetOrCreate("test-cluster")
	require.NoError(t, err)

	// Found
	agg, ok = pool.GetAggregator("test-cluster")
	assert.True(t, ok)
	assert.NotNil(t, agg)
}

func TestNamespaceAggregatorPool_GetStats(t *testing.T) {
	pool := newTestNamespacePool(t)
	defer func() { _ = pool.Stop(5 * time.Second) }()

	// Empty pool
	stats := pool.GetStats()
	assert.Equal(t, int32(0), stats.ActiveAggregators)

	// One active
	_, err := pool.GetOrCreate("test-cluster")
	require.NoError(t, err)
	stats = pool.GetStats()
	assert.Equal(t, int32(1), stats.ActiveAggregators)

	// Release → refCount=0 (still in pool, but not active)
	_ = pool.Release("test-cluster")
	stats = pool.GetStats()
	assert.Equal(t, int32(0), stats.ActiveAggregators)
}
