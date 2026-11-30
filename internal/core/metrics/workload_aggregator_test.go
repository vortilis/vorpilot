// Package metrics - workload_aggregator_test.go
//
// Unit tests for WorkloadMetricsAggregator — Part 1: Ownership & Aggregation.
// - Ownership resolution (Deployment, DaemonSet, StatefulSet, Job, standalone)
// - Spec aggregation (single workload, mixed types, pending pods excluded)
// - Usage aggregation (single/multiple workloads, podWorkloadIndex mapping)
// - Recalculation paths (fast path, slow path, empty workload cleanup)
// - Metrics-server unavailable (usage cleared, spec preserved)
//
// Part 2 (events, debounce, lifecycle): workload_aggregator_events_test.go
package metrics

import (
	"context"
	"sync"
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
)

// ============================================================================
// TEST HELPERS (shared with workload_aggregator_events_test.go)
// ============================================================================

// newMinimalWorkloadAggregator creates a workload aggregator without real informer.
// For tests that only need cache operations, ref counting, state transitions.
func newMinimalWorkloadAggregator(t *testing.T) *WorkloadMetricsAggregator {
	t.Helper()
	logger := newTestLogger(t)
	cm := newTestClusterManager()
	pp := NewMetricsPollerPool(nil, logger)
	ip, _ := newTestInformerPoolWithCluster(nil, logger)

	agg, err := NewWorkloadMetricsAggregator(&WorkloadMetricsAggregatorConfig{
		ClusterName:      "test-cluster",
		DebounceInterval: 100 * time.Millisecond,
	}, ip, cm, pp, logger)
	require.NoError(t, err)
	return agg
}

// newWorkloadDynamicClient creates a fake dynamic client with test pods.
func newWorkloadDynamicClient(pods ...*corev1.Pod) *dynamicfake.FakeDynamicClient {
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

// newStartedWorkloadAggregator creates and starts a workload aggregator with fake pods.
func newStartedWorkloadAggregator(t *testing.T, debounce time.Duration, pods ...*corev1.Pod) *WorkloadMetricsAggregator {
	t.Helper()
	logger := newTestLogger(t)
	dynamicClient := newWorkloadDynamicClient(pods...)
	pool, clusterManager := newTestInformerPoolWithCluster(dynamicClient, logger)
	pollerPool := NewMetricsPollerPool(nil, logger)

	agg, err := NewWorkloadMetricsAggregator(&WorkloadMetricsAggregatorConfig{
		ClusterName:         "test-cluster",
		EnableMetricsServer: false,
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

// makeWorkloadPod creates a pod with ownerReference for dynamic client injection.
func makeWorkloadPod(namespace, name, nodeName string, phase corev1.PodPhase, cpuReq, memReq string, ownerKind, ownerName string, labels map[string]string) *corev1.Pod {
	controller := true
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels:    labels,
			OwnerReferences: []metav1.OwnerReference{
				{
					Kind:       ownerKind,
					Name:       ownerName,
					Controller: &controller,
				},
			},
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

// makeUnstructuredWorkloadPod creates an *unstructured.Unstructured pod for event handler tests.
func makeUnstructuredWorkloadPod(namespace, name, nodeName string, phase corev1.PodPhase, cpuReq, memReq string, ownerKind, ownerName string, labels map[string]string) *unstructured.Unstructured {
	ownerRefs := []interface{}{
		map[string]interface{}{
			"kind":       ownerKind,
			"name":       ownerName,
			"controller": true,
		},
	}

	containers := []interface{}{
		map[string]interface{}{
			"name": "main",
			"resources": map[string]interface{}{
				"requests": map[string]interface{}{
					"cpu":    cpuReq,
					"memory": memReq,
				},
			},
		},
	}

	lbls := make(map[string]interface{})
	for k, v := range labels {
		lbls[k] = v
	}

	return &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{
			"namespace":       namespace,
			"name":            name,
			"labels":          lbls,
			"ownerReferences": ownerRefs,
		},
		"spec": map[string]interface{}{
			"nodeName":   nodeName,
			"containers": containers,
		},
		"status": map[string]interface{}{
			"phase": string(phase),
		},
	}}
}

// ============================================================================
// 1. OWNERSHIP RESOLUTION
// ============================================================================

func TestResolveWorkloadOwner(t *testing.T) {
	t.Run("Deployment via pod-template-hash", func(t *testing.T) {
		pod := makeUnstructuredWorkloadPod("ns1", "nginx-abc123-xyz", "node1", corev1.PodRunning, "100m", "128Mi",
			"ReplicaSet", "nginx-abc123",
			map[string]string{"pod-template-hash": "abc123"})
		assert.Equal(t, "ns1/Deployment/nginx", resolveWorkloadOwner(pod))
	})

	t.Run("DaemonSet direct", func(t *testing.T) {
		pod := makeUnstructuredWorkloadPod("ns1", "fluentd-xyz", "node1", corev1.PodRunning, "100m", "128Mi",
			"DaemonSet", "fluentd", nil)
		assert.Equal(t, "ns1/DaemonSet/fluentd", resolveWorkloadOwner(pod))
	})

	t.Run("StatefulSet direct", func(t *testing.T) {
		pod := makeUnstructuredWorkloadPod("ns1", "mysql-0", "node1", corev1.PodRunning, "500m", "1Gi",
			"StatefulSet", "mysql", nil)
		assert.Equal(t, "ns1/StatefulSet/mysql", resolveWorkloadOwner(pod))
	})

	t.Run("Standalone RS (no hash) → skip", func(t *testing.T) {
		pod := makeUnstructuredWorkloadPod("ns1", "standalone-rs-pod", "node1", corev1.PodRunning, "100m", "128Mi",
			"ReplicaSet", "standalone-rs", nil)
		assert.Equal(t, "", resolveWorkloadOwner(pod))
	})

	t.Run("Standalone pod (no owner) → skip", func(t *testing.T) {
		pod := &unstructured.Unstructured{Object: map[string]interface{}{
			"metadata": map[string]interface{}{
				"namespace": "ns1",
				"name":      "standalone-pod",
			},
			"spec":   map[string]interface{}{"nodeName": "node1"},
			"status": map[string]interface{}{"phase": string(corev1.PodRunning)},
		}}
		assert.Equal(t, "", resolveWorkloadOwner(pod))
	})

	t.Run("Job-owned pod → skip", func(t *testing.T) {
		pod := makeUnstructuredWorkloadPod("ns1", "batch-job-xyz", "node1", corev1.PodRunning, "100m", "128Mi",
			"Job", "batch-job", nil)
		assert.Equal(t, "", resolveWorkloadOwner(pod))
	})

	t.Run("controller:true filter (not [0] index)", func(t *testing.T) {
		pod := &unstructured.Unstructured{Object: map[string]interface{}{
			"metadata": map[string]interface{}{
				"namespace": "ns1",
				"name":      "multi-owner-pod",
				"labels":    map[string]interface{}{},
				"ownerReferences": []interface{}{
					map[string]interface{}{
						"kind":       "ConfigMap",
						"name":       "not-controller",
						"controller": false,
					},
					map[string]interface{}{
						"kind":       "DaemonSet",
						"name":       "actual-controller",
						"controller": true,
					},
				},
			},
			"spec":   map[string]interface{}{"nodeName": "node1"},
			"status": map[string]interface{}{"phase": string(corev1.PodRunning)},
		}}
		assert.Equal(t, "ns1/DaemonSet/actual-controller", resolveWorkloadOwner(pod))
	})
}

// ============================================================================
// 2. SPEC AGGREGATION
// ============================================================================

func TestWorkloadAggregator_Spec_SingleWorkload(t *testing.T) {
	agg := newStartedWorkloadAggregator(t, 1*time.Millisecond,
		makeWorkloadPod("ns1", "nginx-abc123-pod1", "node1", corev1.PodRunning, "100m", "128Mi",
			"ReplicaSet", "nginx-abc123", map[string]string{"pod-template-hash": "abc123"}),
		makeWorkloadPod("ns1", "nginx-abc123-pod2", "node2", corev1.PodRunning, "100m", "128Mi",
			"ReplicaSet", "nginx-abc123", map[string]string{"pod-template-hash": "abc123"}),
	)
	defer func() { _ = agg.Stop() }()

	agg.onMetricsUpdate(nil, nil)
	time.Sleep(100 * time.Millisecond)

	m := agg.GetMetricsForWorkload("ns1/Deployment/nginx")
	require.NotNil(t, m)
	require.NotNil(t, m.Spec)
	assert.Equal(t, "200m", m.Spec.CPURequests.String())
	assert.Equal(t, "256Mi", m.Spec.MemoryRequests.String())
}

func TestWorkloadAggregator_Spec_MixedWorkloadTypes(t *testing.T) {
	agg := newStartedWorkloadAggregator(t, 1*time.Millisecond,
		makeWorkloadPod("ns1", "web-abc-pod1", "node1", corev1.PodRunning, "100m", "128Mi",
			"ReplicaSet", "web-abc", map[string]string{"pod-template-hash": "abc"}),
		makeWorkloadPod("ns1", "fluentd-node1", "node1", corev1.PodRunning, "50m", "64Mi",
			"DaemonSet", "fluentd", nil),
		makeWorkloadPod("ns1", "fluentd-node2", "node2", corev1.PodRunning, "50m", "64Mi",
			"DaemonSet", "fluentd", nil),
	)
	defer func() { _ = agg.Stop() }()

	agg.onMetricsUpdate(nil, nil)
	time.Sleep(100 * time.Millisecond)

	web := agg.GetMetricsForWorkload("ns1/Deployment/web")
	require.NotNil(t, web)
	assert.Equal(t, "100m", web.Spec.CPURequests.String())

	fluentd := agg.GetMetricsForWorkload("ns1/DaemonSet/fluentd")
	require.NotNil(t, fluentd)
	assert.Equal(t, "100m", fluentd.Spec.CPURequests.String())
	assert.Equal(t, "128Mi", fluentd.Spec.MemoryRequests.String())
}

func TestWorkloadAggregator_Spec_PendingPodsExcluded(t *testing.T) {
	agg := newStartedWorkloadAggregator(t, 1*time.Millisecond,
		makeWorkloadPod("ns1", "nginx-abc-pod1", "node1", corev1.PodRunning, "100m", "128Mi",
			"ReplicaSet", "nginx-abc", map[string]string{"pod-template-hash": "abc"}),
		makeWorkloadPod("ns1", "nginx-abc-pod2", "", corev1.PodPending, "100m", "128Mi",
			"ReplicaSet", "nginx-abc", map[string]string{"pod-template-hash": "abc"}),
	)
	defer func() { _ = agg.Stop() }()

	agg.onMetricsUpdate(nil, nil)
	time.Sleep(100 * time.Millisecond)

	m := agg.GetMetricsForWorkload("ns1/Deployment/nginx")
	require.NotNil(t, m)
	assert.Equal(t, "100m", m.Spec.CPURequests.String(), "Only scheduled pod should be counted")
}

// ============================================================================
// 3. USAGE AGGREGATION (covers edge case #9)
// ============================================================================

func TestWorkloadAggregator_Usage_SingleWorkload(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)

	agg.usageMutex.Lock()
	agg.workloadUsageCache["ns1/Deployment/nginx"] = &WorkloadUsageMetrics{
		CPUUsage:    resource.MustParse("500m"),
		MemoryUsage: resource.MustParse("1Gi"),
	}
	agg.usageMutex.Unlock()

	m := agg.GetMetricsForWorkload("ns1/Deployment/nginx")
	require.NotNil(t, m)
	require.NotNil(t, m.Usage)
	assert.Equal(t, "500m", m.Usage.CPUUsage.String())
	assert.Equal(t, "1Gi", m.Usage.MemoryUsage.String())
	assert.Nil(t, m.Spec, "No spec injected")
}

func TestWorkloadAggregator_Usage_MultipleWorkloads(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)

	agg.usageMutex.Lock()
	agg.workloadUsageCache["ns1/Deployment/web"] = &WorkloadUsageMetrics{CPUUsage: resource.MustParse("300m")}
	agg.workloadUsageCache["ns1/DaemonSet/node-exporter"] = &WorkloadUsageMetrics{CPUUsage: resource.MustParse("100m")}
	agg.usageMutex.Unlock()

	all := agg.GetAllWorkloadMetrics()
	assert.Len(t, all, 2)
	assert.Equal(t, "300m", all["ns1/Deployment/web"].Usage.CPUUsage.String())
	assert.Equal(t, "100m", all["ns1/DaemonSet/node-exporter"].Usage.CPUUsage.String())
}

func TestWorkloadAggregator_Usage_UsesIndex(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)

	agg.indexMutex.Lock()
	agg.podWorkloadIndex["ns1/pod1"] = "ns1/Deployment/web"
	agg.podWorkloadIndex["ns1/pod2"] = "ns1/Deployment/web"
	agg.indexMutex.Unlock()

	agg.podMetricsMutex.Lock()
	agg.podMetricsCache["ns1/pod1"] = &metricsv1beta1.PodMetrics{
		Containers: []metricsv1beta1.ContainerMetrics{{
			Usage: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("200m"),
				corev1.ResourceMemory: resource.MustParse("256Mi"),
			},
		}},
	}
	agg.podMetricsCache["ns1/pod2"] = &metricsv1beta1.PodMetrics{
		Containers: []metricsv1beta1.ContainerMetrics{{
			Usage: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("300m"),
				corev1.ResourceMemory: resource.MustParse("512Mi"),
			},
		}},
	}
	agg.podMetricsMutex.Unlock()

	agg.recalculateWorkloadUsageBatch()

	m := agg.GetMetricsForWorkload("ns1/Deployment/web")
	require.NotNil(t, m)
	require.NotNil(t, m.Usage)
	assert.Equal(t, "500m", m.Usage.CPUUsage.String())
	assert.Equal(t, "768Mi", m.Usage.MemoryUsage.String())
}

func TestWorkloadAggregator_Usage_MetricsServerUnavailable(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)

	agg.specMutex.Lock()
	agg.workloadSpecCache["ns1/Deployment/web"] = &WorkloadSpecMetrics{CPURequests: resource.MustParse("200m")}
	agg.specMutex.Unlock()

	agg.usageMutex.Lock()
	agg.workloadUsageCache["ns1/Deployment/web"] = &WorkloadUsageMetrics{CPUUsage: resource.MustParse("150m")}
	agg.usageMutex.Unlock()

	agg.podMetricsMutex.Lock()
	agg.podMetricsCache["ns1/pod1"] = &metricsv1beta1.PodMetrics{}
	agg.podMetricsMutex.Unlock()

	agg.invalidateUsageCache()

	agg.usageMutex.RLock()
	assert.Empty(t, agg.workloadUsageCache, "Usage should be cleared")
	agg.usageMutex.RUnlock()

	agg.specMutex.RLock()
	assert.Len(t, agg.workloadSpecCache, 1, "Spec should be preserved")
	agg.specMutex.RUnlock()

	agg.podMetricsMutex.RLock()
	assert.Empty(t, agg.podMetricsCache, "PodMetrics should be cleared")
	agg.podMetricsMutex.RUnlock()

	assert.False(t, agg.IsMetricsServerAvailable())
}

func TestWorkloadAggregator_GetMetrics_UnknownWorkload(t *testing.T) {
	agg := newMinimalWorkloadAggregator(t)
	m := agg.GetMetricsForWorkload("ns1/Deployment/nonexistent")
	assert.Nil(t, m)
}

// ============================================================================
// 4. RECALCULATION PATHS
// ============================================================================

func TestWorkloadAggregator_FastPath(t *testing.T) {
	agg := newStartedWorkloadAggregator(t, 1*time.Millisecond,
		makeWorkloadPod("ns1", "web-abc-pod1", "node1", corev1.PodRunning, "100m", "128Mi",
			"ReplicaSet", "web-abc", map[string]string{"pod-template-hash": "abc"}),
		makeWorkloadPod("ns2", "mysql-0", "node1", corev1.PodRunning, "500m", "1Gi",
			"StatefulSet", "mysql", nil),
		makeWorkloadPod("ns1", "web-abc-done", "node1", corev1.PodSucceeded, "100m", "128Mi",
			"ReplicaSet", "web-abc", map[string]string{"pod-template-hash": "abc"}),
	)
	defer func() { _ = agg.Stop() }()

	var broadcastedKeys sync.Map
	agg.SetOnWorkloadMetricsChanged(func(key string) {
		broadcastedKeys.Store(key, true)
	})

	agg.onMetricsUpdate(nil, nil)
	time.Sleep(100 * time.Millisecond)

	web := agg.GetMetricsForWorkload("ns1/Deployment/web")
	require.NotNil(t, web)
	assert.Equal(t, "100m", web.Spec.CPURequests.String())

	mysql := agg.GetMetricsForWorkload("ns2/StatefulSet/mysql")
	require.NotNil(t, mysql)
	assert.Equal(t, "500m", mysql.Spec.CPURequests.String())

	_, ok1 := broadcastedKeys.Load("ns1/Deployment/web")
	_, ok2 := broadcastedKeys.Load("ns2/StatefulSet/mysql")
	assert.True(t, ok1, "web should have been broadcast")
	assert.True(t, ok2, "mysql should have been broadcast")
}

func TestWorkloadAggregator_EmptyWorkloadCleanup(t *testing.T) {
	agg := newStartedWorkloadAggregator(t, 1*time.Millisecond)
	defer func() { _ = agg.Stop() }()

	agg.specMutex.Lock()
	agg.workloadSpecCache["ns1/Deployment/deleted-app"] = &WorkloadSpecMetrics{
		CPURequests: resource.MustParse("500m"),
	}
	agg.specMutex.Unlock()

	m := agg.GetMetricsForWorkload("ns1/Deployment/deleted-app")
	require.NotNil(t, m, "Should have pre-populated data")

	agg.scheduleWorkloadRecalculate("ns1/Deployment/deleted-app")
	time.Sleep(200 * time.Millisecond)

	m = agg.GetMetricsForWorkload("ns1/Deployment/deleted-app")
	assert.Nil(t, m, "Empty workload should be cleaned up")
}

// ============================================================================
// 5. COMPARISON HELPER
// ============================================================================

func TestWorkloadResourcesChanged(t *testing.T) {
	base := &PodSpecMetrics{
		CPURequests:    resource.MustParse("100m"),
		MemoryRequests: resource.MustParse("128Mi"),
	}

	t.Run("same resources", func(t *testing.T) {
		same := &PodSpecMetrics{
			CPURequests:    resource.MustParse("100m"),
			MemoryRequests: resource.MustParse("128Mi"),
		}
		assert.False(t, workloadResourcesChanged(base, same))
	})

	t.Run("different CPU requests", func(t *testing.T) {
		diff := &PodSpecMetrics{
			CPURequests:    resource.MustParse("200m"),
			MemoryRequests: resource.MustParse("128Mi"),
		}
		assert.True(t, workloadResourcesChanged(base, diff))
	})

	t.Run("different memory requests", func(t *testing.T) {
		diff := &PodSpecMetrics{
			CPURequests:    resource.MustParse("100m"),
			MemoryRequests: resource.MustParse("256Mi"),
		}
		assert.True(t, workloadResourcesChanged(base, diff))
	})
}
