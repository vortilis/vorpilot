// Package metrics - namespace_aggregator_test.go
//
// Unit tests for NamespaceMetricsAggregator:
// - Constructor validation
// - Spec aggregation (scheduled/pending split, init containers, terminated pods)
// - Usage cache injection and retrieval
// - Fast path (all-namespace recalculation via onMetricsUpdate first callback)
// - Debounce (coalescing multiple events into single recalculation)
// - Empty namespace cleanup (last pod deleted → entry removed)
// - invalidateUsageCache (usage cleared, spec preserved, broadcast fires)
// - Reference counting, state transitions, deep copy safety
//
// Strategy: Direct testing of pure aggregation function + cache injection via
// internal field access. For debounce and event handler tests, uses a real
// InformerPool with fake dynamic client (standard Go testing pattern).
package metrics

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

// ============================================================================
// TEST HELPERS
// ============================================================================

// newMinimalNamespaceAggregator creates a namespace aggregator without real informer.
// For tests that only need cache operations, ref counting, state transitions.
func newMinimalNamespaceAggregator(t *testing.T) *NamespaceMetricsAggregator {
	t.Helper()
	logger := newTestLogger(t)
	cm := newTestClusterManager()
	pp := NewMetricsPollerPool(nil, logger)
	ip, _ := newTestInformerPoolWithCluster(nil, logger)

	agg, err := NewNamespaceMetricsAggregator(&NamespaceMetricsAggregatorConfig{
		ClusterName:      "test-cluster",
		DebounceInterval: 100 * time.Millisecond,
	}, ip, cm, pp, logger)
	require.NoError(t, err)
	return agg
}

// newNamespaceDynamicClient creates a fake dynamic client with test pods.
func newNamespaceDynamicClient(pods ...*corev1.Pod) *dynamicfake.FakeDynamicClient {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = metricsv1beta1.AddToScheme(scheme)

	objs := make([]runtime.Object, len(pods))
	for i, p := range pods {
		objs[i] = p
	}

	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		scheme,
		map[schema.GroupVersionResource]string{
			{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "podmetrics"}:  "PodMetricsList",
			{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "nodemetrics"}: "NodeMetricsList",
		},
		objs...,
	)
}

// newStartedNamespaceAggregator creates and starts a namespace aggregator with fake pods.
// The aggregator has a real Pod informer backed by a fake dynamic client.
func newStartedNamespaceAggregator(t *testing.T, debounce time.Duration, pods ...*corev1.Pod) *NamespaceMetricsAggregator {
	t.Helper()
	logger := newTestLogger(t)
	dynamicClient := newNamespaceDynamicClient(pods...)
	pool, clusterManager := newTestInformerPoolWithCluster(dynamicClient, logger)
	pollerPool := NewMetricsPollerPool(nil, logger)

	agg, err := NewNamespaceMetricsAggregator(&NamespaceMetricsAggregatorConfig{
		ClusterName:         "test-cluster",
		EnableMetricsServer: false, // no real metrics-server in unit tests
		DebounceInterval:    debounce,
	}, pool, clusterManager, pollerPool, logger)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = agg.Start(ctx)
	require.NoError(t, err)

	// Wait for informer cache sync
	time.Sleep(200 * time.Millisecond)

	return agg
}

// makePod creates a corev1.Pod for test dynamic client injection.
func makePod(namespace, name, nodeName string, phase corev1.PodPhase, cpuReq, memReq string) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		},
		Spec: corev1.PodSpec{
			NodeName: nodeName,
			Containers: []corev1.Container{
				{
					Name: "main",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse(cpuReq),
							corev1.ResourceMemory: resource.MustParse(memReq),
						},
					},
				},
			},
		},
		Status: corev1.PodStatus{
			Phase: phase,
		},
	}
	return pod
}

// makePodWithInit creates a Pod with both regular and init containers.
func makePodWithInit(namespace, name, nodeName string, phase corev1.PodPhase, cpuReq, memReq, initCPU, initMem string) *corev1.Pod {
	pod := makePod(namespace, name, nodeName, phase, cpuReq, memReq)
	pod.Spec.InitContainers = []corev1.Container{
		{
			Name: "init",
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse(initCPU),
					corev1.ResourceMemory: resource.MustParse(initMem),
				},
			},
		},
	}
	return pod
}

// ============================================================================
// 1. CONSTRUCTOR VALIDATION
// ============================================================================

func TestNewNamespaceMetricsAggregator_Validation(t *testing.T) {
	logger := newTestLogger(t)
	cm := newTestClusterManager()
	pp := NewMetricsPollerPool(nil, logger)
	ip, _ := newTestInformerPoolWithCluster(nil, logger)
	cfg := &NamespaceMetricsAggregatorConfig{ClusterName: "test"}

	t.Run("nil config", func(t *testing.T) {
		_, err := NewNamespaceMetricsAggregator(nil, ip, cm, pp, logger)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "config is required")
	})
	t.Run("nil informerPool", func(t *testing.T) {
		_, err := NewNamespaceMetricsAggregator(cfg, nil, cm, pp, logger)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "informerPool is required")
	})
	t.Run("nil clusterManager", func(t *testing.T) {
		_, err := NewNamespaceMetricsAggregator(cfg, ip, nil, pp, logger)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "clusterManager is required")
	})
	t.Run("nil pollerPool", func(t *testing.T) {
		_, err := NewNamespaceMetricsAggregator(cfg, ip, cm, nil, logger)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "pollerPool is required")
	})
	t.Run("nil logger", func(t *testing.T) {
		_, err := NewNamespaceMetricsAggregator(cfg, ip, cm, pp, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "logger is required")
	})
	t.Run("valid config", func(t *testing.T) {
		agg, err := NewNamespaceMetricsAggregator(cfg, ip, cm, pp, logger)
		require.NoError(t, err)
		assert.NotNil(t, agg)
		assert.Equal(t, int32(1), agg.GetRefCount())
		assert.Equal(t, AggregatorStateInitializing, agg.GetState())
	})
}

// ============================================================================
// 2. SPEC AGGREGATION (pure function)
// ============================================================================

// namespaceSpecOf sums pods as recalculateNamespace does: from compact cached
// pods' records and summaries.
func namespaceSpecOf(t *testing.T, pods ...*corev1.Pod) *NamespaceSpecMetrics {
	t.Helper()
	stored := make([]interface{}, 0, len(pods))
	for _, pod := range pods {
		content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(pod)
		require.NoError(t, err)
		u := &unstructured.Unstructured{Object: content}
		u.SetAPIVersion("v1")
		u.SetKind("Pod")
		stored = append(stored, u)
	}
	spec := &NamespaceSpecMetrics{}
	records := informer.PodSummaries(informer.NewTestManagedInformer(stored), "")
	for i := range records {
		addToNamespaceSpec(spec, &records[i])
	}
	return spec
}

func withInit(pod *corev1.Pod, cpu, memory string) *corev1.Pod {
	pod.Spec.InitContainers = append(pod.Spec.InitContainers, corev1.Container{
		Name: "init", Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
			corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(memory),
		}},
	})
	return pod
}

func TestAggregateNamespaceSpec_AllScheduled(t *testing.T) {
	result := namespaceSpecOf(t,
		makePod("ns1", "pod1", "node1", corev1.PodRunning, "100m", "128Mi"),
		makePod("ns1", "pod2", "node2", corev1.PodRunning, "200m", "256Mi"))

	assert.Equal(t, int64(2), result.PodCountTotal)
	assert.Equal(t, int64(2), result.PodCountScheduled)
	assert.Equal(t, int64(0), result.PodCountPending)
	assert.Equal(t, "300m", result.ScheduledCPURequests.String())
	assert.Equal(t, "384Mi", result.ScheduledMemoryRequests.String())
	assert.True(t, result.PendingCPURequests.IsZero())
}

func TestAggregateNamespaceSpec_MixedScheduledPending(t *testing.T) {
	result := namespaceSpecOf(t,
		makePod("ns1", "pod1", "node1", corev1.PodRunning, "100m", "128Mi"),
		makePod("ns1", "pod2", "", corev1.PodPending, "50m", "64Mi"))

	assert.Equal(t, int64(2), result.PodCountTotal)
	assert.Equal(t, int64(1), result.PodCountScheduled)
	assert.Equal(t, int64(1), result.PodCountPending)
	assert.Equal(t, "100m", result.ScheduledCPURequests.String())
	assert.Equal(t, "50m", result.PendingCPURequests.String())
}

func TestAggregateNamespaceSpec_PendingPodsCounted(t *testing.T) {
	result := namespaceSpecOf(t, makePod("ns1", "pending-pod", "", corev1.PodPending, "250m", "512Mi"))

	assert.Equal(t, int64(1), result.PodCountTotal)
	assert.Equal(t, int64(0), result.PodCountScheduled)
	assert.Equal(t, int64(1), result.PodCountPending)
	assert.Equal(t, "250m", result.PendingCPURequests.String())
}

func TestAggregateNamespaceSpec_InitContainerRequests(t *testing.T) {
	result := namespaceSpecOf(t,
		withInit(makePod("ns1", "pod1", "node1", corev1.PodRunning, "100m", "128Mi"), "500m", "1Gi"),
		withInit(makePod("ns1", "pod2", "", corev1.PodPending, "50m", "64Mi"), "200m", "256Mi"))

	assert.Equal(t, "500m", result.ScheduledInitCPURequests.String())
	assert.Equal(t, "1Gi", result.ScheduledInitMemoryRequests.String())
	assert.Equal(t, "200m", result.PendingInitCPURequests.String())
	assert.Equal(t, "256Mi", result.PendingInitMemoryRequests.String())
}

// A terminated pod, and one whose bytes do not decode, count nowhere.
func TestAggregateNamespaceSpec_SkipsTerminatedAndUndecodable(t *testing.T) {
	spec := &NamespaceSpecMetrics{}
	stored := []interface{}{informer.BrokenPlacedPodForTest("ns1", "broken", "uid-broken", "node1")}
	records := informer.PodSummaries(informer.NewTestManagedInformer(stored), "")
	require.Len(t, records, 1, "the record needs no decode")
	assert.False(t, addToNamespaceSpec(spec, &records[0]))

	result := namespaceSpecOf(t, makePod("ns1", "done", "node1", corev1.PodSucceeded, "100m", "128Mi"))
	assert.Zero(t, result.PodCountTotal+spec.PodCountTotal)
}

func TestIsPodTerminatedPhase(t *testing.T) {
	assert.True(t, isPodTerminatedPhase(corev1.PodSucceeded))
	assert.True(t, isPodTerminatedPhase(corev1.PodFailed))
	assert.False(t, isPodTerminatedPhase(corev1.PodRunning))
	assert.False(t, isPodTerminatedPhase(corev1.PodPending))
	assert.False(t, isPodTerminatedPhase(corev1.PodUnknown))
}

// ============================================================================
// 3. USAGE AGGREGATION (cache injection)
// ============================================================================

func TestNamespaceAggregator_Usage_SingleNamespace(t *testing.T) {
	agg := newMinimalNamespaceAggregator(t)

	agg.usageMutex.Lock()
	agg.namespaceUsageCache["ns1"] = &NamespaceUsageMetrics{
		CPUUsageTotal:    resource.MustParse("500m"),
		MemoryUsageTotal: resource.MustParse("1Gi"),
	}
	agg.usageMutex.Unlock()

	m := agg.GetMetricsForNamespace("ns1")
	require.NotNil(t, m)
	require.NotNil(t, m.Usage)
	assert.Equal(t, "500m", m.Usage.CPUUsageTotal.String())
	assert.Equal(t, "1Gi", m.Usage.MemoryUsageTotal.String())
	assert.Nil(t, m.Spec, "No spec should be present")
}

func TestNamespaceAggregator_Usage_MultipleNamespaces(t *testing.T) {
	agg := newMinimalNamespaceAggregator(t)

	agg.specMutex.Lock()
	agg.namespaceSpecCache["ns1"] = &NamespaceSpecMetrics{PodCountTotal: 2}
	agg.namespaceSpecCache["ns2"] = &NamespaceSpecMetrics{PodCountTotal: 1}
	agg.specMutex.Unlock()

	agg.usageMutex.Lock()
	agg.namespaceUsageCache["ns1"] = &NamespaceUsageMetrics{CPUUsageTotal: resource.MustParse("500m")}
	agg.namespaceUsageCache["ns2"] = &NamespaceUsageMetrics{CPUUsageTotal: resource.MustParse("200m")}
	agg.usageMutex.Unlock()

	all := agg.GetAllNamespaceMetrics()
	assert.Len(t, all, 2)
	assert.Equal(t, "500m", all["ns1"].Usage.CPUUsageTotal.String())
	assert.Equal(t, "200m", all["ns2"].Usage.CPUUsageTotal.String())
}

func TestNamespaceAggregator_GetMetrics_UnknownNamespace(t *testing.T) {
	agg := newMinimalNamespaceAggregator(t)
	m := agg.GetMetricsForNamespace("nonexistent")
	assert.Nil(t, m)
}

// ============================================================================
// 4. FAST PATH (first poller callback → spec + usage recalculation)
// ============================================================================

func TestNamespaceAggregator_FastPath_FirstCallback(t *testing.T) {
	agg := newStartedNamespaceAggregator(t, 1*time.Millisecond,
		makePod("ns1", "pod1", "node1", corev1.PodRunning, "100m", "128Mi"),
		makePod("ns1", "pod2", "node2", corev1.PodRunning, "200m", "256Mi"),
		makePod("ns2", "pod3", "node1", corev1.PodRunning, "50m", "64Mi"),
		makePod("ns2", "pod4", "", corev1.PodPending, "75m", "96Mi"),
		makePod("ns1", "done", "node1", corev1.PodSucceeded, "100m", "128Mi"), // excluded
	)
	defer func() { _ = agg.Stop() }()

	// Track broadcasts
	var broadcastedNs sync.Map
	agg.SetOnNamespaceMetricsChanged(func(ns string) {
		broadcastedNs.Store(ns, true)
	})

	// Simulate first poller callback (triggers fast path)
	agg.onMetricsUpdate(nil, nil)

	// Wait for debounce + recalculation
	time.Sleep(200 * time.Millisecond)

	// ns1: 2 running pods (Succeeded excluded)
	m1 := agg.GetMetricsForNamespace("ns1")
	require.NotNil(t, m1)
	require.NotNil(t, m1.Spec)
	assert.Equal(t, int64(2), m1.Spec.PodCountTotal)
	assert.Equal(t, int64(2), m1.Spec.PodCountScheduled)
	assert.Equal(t, int64(0), m1.Spec.PodCountPending)

	// ns2: 1 scheduled + 1 pending
	m2 := agg.GetMetricsForNamespace("ns2")
	require.NotNil(t, m2)
	require.NotNil(t, m2.Spec)
	assert.Equal(t, int64(2), m2.Spec.PodCountTotal)
	assert.Equal(t, int64(1), m2.Spec.PodCountScheduled)
	assert.Equal(t, int64(1), m2.Spec.PodCountPending)

	// Broadcasts should have fired
	_, ok1 := broadcastedNs.Load("ns1")
	_, ok2 := broadcastedNs.Load("ns2")
	assert.True(t, ok1, "ns1 should have been broadcast")
	assert.True(t, ok2, "ns2 should have been broadcast")
}

// ============================================================================
// 5. DEBOUNCE
// ============================================================================

func TestNamespaceAggregator_Debounce_Coalescing(t *testing.T) {
	agg := newStartedNamespaceAggregator(t, 50*time.Millisecond,
		makePod("ns1", "pod1", "node1", corev1.PodRunning, "100m", "128Mi"),
	)
	defer func() { _ = agg.Stop() }()

	var broadcastCount int32
	agg.SetOnNamespaceMetricsChanged(func(_ string) {
		atomic.AddInt32(&broadcastCount, 1)
	})

	// Schedule 10 recalculates for same namespace
	for i := 0; i < 10; i++ {
		agg.scheduleNamespaceRecalculate("ns1")
	}

	// Wait for debounce
	time.Sleep(200 * time.Millisecond)

	count := atomic.LoadInt32(&broadcastCount)
	assert.Equal(t, int32(1), count, "10 events should coalesce into 1 flush")
}

func TestNamespaceAggregator_Debounce_MultiNamespaceBatch(t *testing.T) {
	agg := newStartedNamespaceAggregator(t, 50*time.Millisecond,
		makePod("ns1", "pod1", "node1", corev1.PodRunning, "100m", "128Mi"),
		makePod("ns2", "pod2", "node1", corev1.PodRunning, "200m", "256Mi"),
	)
	defer func() { _ = agg.Stop() }()

	var broadcastedNs sync.Map
	agg.SetOnNamespaceMetricsChanged(func(ns string) {
		broadcastedNs.Store(ns, true)
	})

	// Schedule recalculates for two namespaces within debounce window
	agg.scheduleNamespaceRecalculate("ns1")
	agg.scheduleNamespaceRecalculate("ns2")

	time.Sleep(200 * time.Millisecond)

	_, ok1 := broadcastedNs.Load("ns1")
	_, ok2 := broadcastedNs.Load("ns2")
	assert.True(t, ok1, "ns1 should have been flushed")
	assert.True(t, ok2, "ns2 should have been flushed")
}

// ============================================================================
// 6. EMPTY NAMESPACE CLEANUP
// ============================================================================

func TestNamespaceAggregator_EmptyNamespaceCleanup(t *testing.T) {
	// Start with NO pods — the informer cache is empty.
	// Pre-populate spec cache as if pods existed, then trigger recalculation.
	// recalculateNamespace sees 0 pods → deletes the entry.
	agg := newStartedNamespaceAggregator(t, 1*time.Millisecond)
	defer func() { _ = agg.Stop() }()

	// Pre-populate cache with stale data
	agg.specMutex.Lock()
	agg.namespaceSpecCache["ns1"] = &NamespaceSpecMetrics{PodCountTotal: 2, PodCountScheduled: 2}
	agg.specMutex.Unlock()

	m := agg.GetMetricsForNamespace("ns1")
	require.NotNil(t, m, "ns1 should have pre-populated data")

	// Trigger recalculation — informer has 0 pods → entry cleaned up
	agg.scheduleNamespaceRecalculate("ns1")
	time.Sleep(100 * time.Millisecond)

	m = agg.GetMetricsForNamespace("ns1")
	assert.Nil(t, m, "Empty namespace should be cleaned up when 0 pods found")
}

// ============================================================================
// 7. INVALIDATE USAGE CACHE
// ============================================================================

func TestNamespaceAggregator_InvalidateUsageCache(t *testing.T) {
	agg := newMinimalNamespaceAggregator(t)

	// Populate both caches
	agg.specMutex.Lock()
	agg.namespaceSpecCache["ns1"] = &NamespaceSpecMetrics{PodCountTotal: 2}
	agg.namespaceSpecCache["ns2"] = &NamespaceSpecMetrics{PodCountTotal: 1}
	agg.specMutex.Unlock()

	agg.usageMutex.Lock()
	agg.namespaceUsageCache["ns1"] = &NamespaceUsageMetrics{CPUUsageTotal: resource.MustParse("500m")}
	agg.namespaceUsageCache["ns2"] = &NamespaceUsageMetrics{CPUUsageTotal: resource.MustParse("200m")}
	agg.usageMutex.Unlock()

	agg.podMetricsMutex.Lock()
	agg.podMetricsCache["ns1/pod1"] = &metricsv1beta1.PodMetrics{}
	agg.podMetricsMutex.Unlock()

	var broadcastedNs sync.Map
	agg.SetOnNamespaceMetricsChanged(func(ns string) {
		broadcastedNs.Store(ns, true)
	})

	agg.invalidateUsageCache()

	// Usage cache cleared
	agg.usageMutex.RLock()
	assert.Empty(t, agg.namespaceUsageCache)
	agg.usageMutex.RUnlock()

	// Spec cache preserved
	agg.specMutex.RLock()
	assert.Len(t, agg.namespaceSpecCache, 2)
	agg.specMutex.RUnlock()

	// PodMetrics cache cleared
	agg.podMetricsMutex.RLock()
	assert.Empty(t, agg.podMetricsCache)
	agg.podMetricsMutex.RUnlock()

	// Broadcasts fired for both namespaces
	_, ok1 := broadcastedNs.Load("ns1")
	_, ok2 := broadcastedNs.Load("ns2")
	assert.True(t, ok1)
	assert.True(t, ok2)
}

// ============================================================================
// 8. REFERENCE COUNTING
// ============================================================================

func TestNamespaceAggregator_RefCount(t *testing.T) {
	agg := newMinimalNamespaceAggregator(t)

	assert.Equal(t, int32(1), agg.GetRefCount())

	agg.IncrementRefCount()
	assert.Equal(t, int32(2), agg.GetRefCount())

	agg.DecrementRefCount()
	assert.Equal(t, int32(1), agg.GetRefCount())

	agg.DecrementRefCount()
	assert.Equal(t, int32(0), agg.GetRefCount())
}

// ============================================================================
// 9. STATE TRANSITIONS
// ============================================================================

// A second invalidation before the reconcile is still one (it
// releases what a reconcile may have published); a stopping aggregator is not
// invalidated.
func TestNamespaceAggregator_StateTransitions(t *testing.T) {
	agg := newMinimalNamespaceAggregator(t)
	agg.setState(AggregatorStateRunning)

	invalidated, wasRunning := invalidatePodAggregator(agg)
	assert.True(t, invalidated)
	assert.True(t, wasRunning, "RUNNING → INVALIDATING")
	assert.Equal(t, AggregatorStateInvalidating, agg.GetState())

	invalidated, wasRunning = invalidatePodAggregator(agg)
	assert.True(t, invalidated)
	assert.False(t, wasRunning, "INVALIDATING again: no second error callback")

	agg.setState(AggregatorStateStopping)
	invalidated, _ = invalidatePodAggregator(agg)
	assert.False(t, invalidated)
	assert.Equal(t, AggregatorStateStopping, agg.GetState())
}

// ============================================================================
// 10. DEEP COPY SAFETY
// ============================================================================

func TestNamespaceAggregator_CopyPreventsMutation(t *testing.T) {
	agg := newMinimalNamespaceAggregator(t)

	agg.specMutex.Lock()
	agg.namespaceSpecCache["ns1"] = &NamespaceSpecMetrics{
		PodCountTotal:        3,
		ScheduledCPURequests: resource.MustParse("300m"),
	}
	agg.specMutex.Unlock()

	m := agg.GetMetricsForNamespace("ns1")
	require.NotNil(t, m)

	// Mutate the copy
	m.Spec.PodCountTotal = 999
	m.Spec.ScheduledCPURequests.Add(resource.MustParse("1"))

	// Original unchanged
	agg.specMutex.RLock()
	orig := agg.namespaceSpecCache["ns1"]
	agg.specMutex.RUnlock()

	assert.Equal(t, int64(3), orig.PodCountTotal)
	assert.Equal(t, "300m", orig.ScheduledCPURequests.String())
}

// ============================================================================
// 11. EVENT HANDLERS
// ============================================================================

func TestNamespaceAggregator_EventHandler_OnAdd(t *testing.T) {
	agg := newStartedNamespaceAggregator(t, 1*time.Millisecond,
		makePod("ns1", "pod1", "node1", corev1.PodRunning, "100m", "128Mi"),
	)
	defer func() { _ = agg.Stop() }()

	// Trigger recalculation via the debounce path
	agg.scheduleNamespaceRecalculate("ns1")
	time.Sleep(100 * time.Millisecond)

	m := agg.GetMetricsForNamespace("ns1")
	require.NotNil(t, m)
	assert.Equal(t, int64(1), m.Spec.PodCountTotal)
}

func TestNamespaceAggregator_EventHandler_OnAdd_TerminatedSkipped(t *testing.T) {
	agg := newMinimalNamespaceAggregator(t)
	handler := &namespacePodEventHandler{aggregator: agg}

	// Create a terminated pod as unstructured
	pod := &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{"namespace": "ns1", "name": "done"},
		"spec":     map[string]interface{}{"nodeName": "node1", "containers": []interface{}{}},
		"status":   map[string]interface{}{"phase": string(corev1.PodSucceeded)},
	}}

	handler.OnAdd(pod)

	// No namespace should be pending (terminated pods skipped)
	agg.debounceMutex.Lock()
	pending := len(agg.pendingNamespaces)
	agg.debounceMutex.Unlock()
	assert.Equal(t, 0, pending)
}

func TestNamespaceAggregator_EventHandler_OnUpdate_SchedulingChange(t *testing.T) {
	agg := newMinimalNamespaceAggregator(t)
	handler := &namespacePodEventHandler{aggregator: agg}

	oldPod := &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{"namespace": "ns1", "name": "pod1"},
		"spec":     map[string]interface{}{"nodeName": "", "containers": []interface{}{}},
		"status":   map[string]interface{}{"phase": string(corev1.PodPending)},
	}}
	newPod := &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{"namespace": "ns1", "name": "pod1"},
		"spec":     map[string]interface{}{"nodeName": "node1", "containers": []interface{}{}},
		"status":   map[string]interface{}{"phase": string(corev1.PodRunning)},
	}}

	handler.OnUpdate(oldPod, newPod)

	// Scheduling change should trigger recalculate
	agg.debounceMutex.Lock()
	_, hasPending := agg.pendingNamespaces["ns1"]
	agg.debounceMutex.Unlock()
	assert.True(t, hasPending)
}

func TestNamespaceAggregator_EventHandler_OnUpdate_PendingToTerminated(t *testing.T) {
	agg := newMinimalNamespaceAggregator(t)
	handler := &namespacePodEventHandler{aggregator: agg}

	// Case 3: pending→terminated (both nodeName="")
	oldPod := &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{"namespace": "ns1", "name": "pod1"},
		"spec":     map[string]interface{}{"nodeName": "", "containers": []interface{}{}},
		"status":   map[string]interface{}{"phase": string(corev1.PodPending)},
	}}
	newPod := &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{"namespace": "ns1", "name": "pod1"},
		"spec":     map[string]interface{}{"nodeName": "", "containers": []interface{}{}},
		"status":   map[string]interface{}{"phase": string(corev1.PodFailed)},
	}}

	handler.OnUpdate(oldPod, newPod)

	agg.debounceMutex.Lock()
	_, hasPending := agg.pendingNamespaces["ns1"]
	agg.debounceMutex.Unlock()
	assert.True(t, hasPending, "Pending→Failed with nodeName='' should trigger recalculate")
}

func TestNamespaceAggregator_EventHandler_OnDelete_Unconditional(t *testing.T) {
	agg := newMinimalNamespaceAggregator(t)
	handler := &namespacePodEventHandler{aggregator: agg}

	// Delete of pending pod (nodeName="") — should still trigger recalculate
	pod := &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{"namespace": "ns1", "name": "pending-pod"},
		"spec":     map[string]interface{}{"nodeName": "", "containers": []interface{}{}},
		"status":   map[string]interface{}{"phase": string(corev1.PodPending)},
	}}

	handler.OnDelete(pod)

	agg.debounceMutex.Lock()
	_, hasPending := agg.pendingNamespaces["ns1"]
	agg.debounceMutex.Unlock()
	assert.True(t, hasPending, "Delete of pending pod should trigger recalculate (unconditional)")
}

// ============================================================================
// 12. COMPARISON HELPER
// ============================================================================

func TestNamespaceResourcesChanged(t *testing.T) {
	base := &PodSpecMetrics{
		CPURequests:    resource.MustParse("100m"),
		MemoryRequests: resource.MustParse("128Mi"),
		CPULimits:      resource.MustParse("200m"),
		MemoryLimits:   resource.MustParse("256Mi"),
	}

	t.Run("same resources", func(t *testing.T) {
		same := &PodSpecMetrics{
			CPURequests:    resource.MustParse("100m"),
			MemoryRequests: resource.MustParse("128Mi"),
			CPULimits:      resource.MustParse("200m"),
			MemoryLimits:   resource.MustParse("256Mi"),
		}
		assert.False(t, namespaceResourcesChanged(base, same))
	})

	t.Run("different CPU requests", func(t *testing.T) {
		diff := &PodSpecMetrics{
			CPURequests:    resource.MustParse("150m"),
			MemoryRequests: resource.MustParse("128Mi"),
			CPULimits:      resource.MustParse("200m"),
			MemoryLimits:   resource.MustParse("256Mi"),
		}
		assert.True(t, namespaceResourcesChanged(base, diff))
	})

	t.Run("different init CPU requests", func(t *testing.T) {
		diff := &PodSpecMetrics{
			CPURequests:     resource.MustParse("100m"),
			MemoryRequests:  resource.MustParse("128Mi"),
			CPULimits:       resource.MustParse("200m"),
			MemoryLimits:    resource.MustParse("256Mi"),
			InitCPURequests: resource.MustParse("50m"),
		}
		assert.True(t, namespaceResourcesChanged(base, diff))
	})
}

// ============================================================================
// 13. CALLBACKS
// ============================================================================

func TestNamespaceAggregator_Callbacks_SetAndClear(t *testing.T) {
	agg := newMinimalNamespaceAggregator(t)

	var changed bool
	var errored bool
	var recovered bool

	agg.SetOnNamespaceMetricsChanged(func(_ string) { changed = true })
	agg.SetOnMetricsError(func(_ error) { errored = true })
	agg.SetOnMetricsRecovery(func() { recovered = true })

	// Trigger each
	agg.broadcastNamespaceUpdate("ns1")
	assert.True(t, changed)

	agg.subMutex.RLock()
	onError := agg.onMetricsError
	onRecovery := agg.onMetricsRecovery
	agg.subMutex.RUnlock()
	onError(nil)
	onRecovery()
	assert.True(t, errored)
	assert.True(t, recovered)

	// Clear
	agg.ClearCallbacks()
	agg.subMutex.RLock()
	assert.Nil(t, agg.onNamespaceMetricsChanged)
	assert.Nil(t, agg.onMetricsError)
	assert.Nil(t, agg.onMetricsRecovery)
	agg.subMutex.RUnlock()
}
