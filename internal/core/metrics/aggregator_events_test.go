// Package metrics - aggregator_events_test.go
//
// Tests for MetricsAggregator with fake Kubernetes clients.
//
// Scenarios under test:
// - Pod events (Add/Update/Delete) → recalculation of requests/limits
// - Node events (Update/Delete) → capacity update
// - Aggregation of several pods on one node
// - Pod deletion → the node metrics are zeroed
package metrics

import (
	"context"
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
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
)

// newTestScheme creates a scheme with core + metrics API
func newTestScheme() *runtime.Scheme {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = metricsv1beta1.AddToScheme(scheme)
	return scheme
}

// newTestDynamicClient creates a fake dynamic client with custom list kinds for metrics
func newTestDynamicClient() *dynamicfake.FakeDynamicClient {
	scheme := newTestScheme()

	// Register custom list kinds for the metrics API
	// This is needed because InformerPool uses the names "podmetrics" and "nodemetrics"
	// without the 'es' ending
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		scheme,
		map[schema.GroupVersionResource]string{
			{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "podmetrics"}:  "PodMetricsList",
			{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "nodemetrics"}: "NodeMetricsList",
		},
	)
}

// TestMetricsAggregator_PodEventFlow tests handling of Pod events
func TestMetricsAggregator_PodEventFlow(t *testing.T) {
	// Create a fake dynamic client
	dynamicClient := newTestDynamicClient()

	// Create an InformerPool with a ClusterManager for tests
	logger := newTestLogger(t)
	pool, clusterManager := newTestInformerPoolWithCluster(dynamicClient, logger)

	// Create the MetricsAggregator
	config := DefaultMetricsAggregatorConfig("test-cluster")
	aggregator, err := NewMetricsAggregator(config, pool, clusterManager, newTestPollerPool(t), logger)
	require.NoError(t, err)

	// Start the aggregator
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = aggregator.Start(ctx)
	require.NoError(t, err)
	defer func() { _ = aggregator.Stop() }()

	// Wait for sync
	time.Sleep(200 * time.Millisecond)

	// Create a test Pod
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "default",
			UID:       "test-pod-uid",
		},
		Spec: corev1.PodSpec{
			NodeName: "test-node",
			Containers: []corev1.Container{
				{
					Name: "app",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("100m"),
							corev1.ResourceMemory: resource.MustParse("128Mi"),
						},
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("200m"),
							corev1.ResourceMemory: resource.MustParse("256Mi"),
						},
					},
				},
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
		},
	}

	// Convert to unstructured
	unstructuredPod, err := runtime.DefaultUnstructuredConverter.ToUnstructured(pod)
	require.NoError(t, err)

	// Add the Pod through the fake client - this should trigger an OnAdd event
	gvr := corev1.SchemeGroupVersion.WithResource("pods")
	_, err = dynamicClient.Resource(gvr).Namespace("default").Create(
		ctx,
		&unstructured.Unstructured{Object: unstructuredPod},
		metav1.CreateOptions{},
	)
	require.NoError(t, err)

	// Wait for the event to be handled
	time.Sleep(200 * time.Millisecond)

	// Check that the metrics were recalculated
	metrics, exists := aggregator.GetMetricsForNode("test-node")
	assert.True(t, exists, "Node metrics should exist")
	if exists {
		assert.Equal(t, "100m", metrics.Requests.Cpu().String())
		assert.Equal(t, "128Mi", metrics.Requests.Memory().String())
		assert.Equal(t, "200m", metrics.Limits.Cpu().String())
		assert.Equal(t, "256Mi", metrics.Limits.Memory().String())
		assert.Equal(t, int64(1), metrics.PodCountCurrent)
	}
}

// TestMetricsAggregator_NodeEventFlow tests handling of Node events
func TestMetricsAggregator_NodeEventFlow(t *testing.T) {
	// Create a fake dynamic client
	dynamicClient := newTestDynamicClient()

	// Create an InformerPool with a ClusterManager for tests
	logger := newTestLogger(t)
	pool, clusterManager := newTestInformerPoolWithCluster(dynamicClient, logger)

	// Create the MetricsAggregator
	config := DefaultMetricsAggregatorConfig("test-cluster")
	aggregator, err := NewMetricsAggregator(config, pool, clusterManager, newTestPollerPool(t), logger)
	require.NoError(t, err)

	// Start the aggregator
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = aggregator.Start(ctx)
	require.NoError(t, err)
	defer func() { _ = aggregator.Stop() }()

	// Wait for sync
	time.Sleep(200 * time.Millisecond)

	// Create a test Node
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-node",
		},
		Status: corev1.NodeStatus{
			Capacity: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
				corev1.ResourcePods:   resource.MustParse("110"),
			},
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("3800m"),
				corev1.ResourceMemory: resource.MustParse("7Gi"),
				corev1.ResourcePods:   resource.MustParse("100"),
			},
		},
	}

	// Convert to unstructured
	unstructuredNode, err := runtime.DefaultUnstructuredConverter.ToUnstructured(node)
	require.NoError(t, err)

	// Add the Node through the fake client
	gvr := corev1.SchemeGroupVersion.WithResource("nodes")
	_, err = dynamicClient.Resource(gvr).Create(
		ctx,
		&unstructured.Unstructured{Object: unstructuredNode},
		metav1.CreateOptions{},
	)
	require.NoError(t, err)

	// Wait for the event to be handled
	time.Sleep(200 * time.Millisecond)

	// Check that the capacity was updated
	metrics, exists := aggregator.GetMetricsForNode("test-node")
	assert.True(t, exists, "Node metrics should exist")
	if exists {
		assert.Equal(t, "4", metrics.CPUCapacity.String())
		assert.Equal(t, "8Gi", metrics.MemoryCapacity.String())
		assert.Equal(t, int64(110), metrics.PodsCapacity)
	}
}

// TestMetricsAggregator_MultiPodAggregation tests aggregation of several pods
func TestMetricsAggregator_MultiPodAggregation(t *testing.T) {
	// Create a fake dynamic client
	dynamicClient := newTestDynamicClient()

	// Create an InformerPool with a ClusterManager for tests
	logger := newTestLogger(t)
	pool, clusterManager := newTestInformerPoolWithCluster(dynamicClient, logger)

	// Create the MetricsAggregator
	config := DefaultMetricsAggregatorConfig("test-cluster")
	aggregator, err := NewMetricsAggregator(config, pool, clusterManager, newTestPollerPool(t), logger)
	require.NoError(t, err)

	// Start the aggregator
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = aggregator.Start(ctx)
	require.NoError(t, err)
	defer func() { _ = aggregator.Stop() }()

	// Wait for sync
	time.Sleep(200 * time.Millisecond)

	// Create 3 pods on one node
	gvr := corev1.SchemeGroupVersion.WithResource("pods")
	for i := 1; i <= 3; i++ {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pod-" + string(rune('0'+i)),
				Namespace: "default",
				UID:       types.UID("pod-uid-" + string(rune('0'+i))),
			},
			Spec: corev1.PodSpec{
				NodeName: "node-1",
				Containers: []corev1.Container{
					{
						Name: "app",
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("100m"),
								corev1.ResourceMemory: resource.MustParse("100Mi"),
							},
						},
					},
				},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		}

		unstructuredPod, err := runtime.DefaultUnstructuredConverter.ToUnstructured(pod)
		require.NoError(t, err)

		_, err = dynamicClient.Resource(gvr).Namespace("default").Create(
			ctx,
			&unstructured.Unstructured{Object: unstructuredPod},
			metav1.CreateOptions{},
		)
		require.NoError(t, err)
	}

	// Wait for all events to be handled
	time.Sleep(300 * time.Millisecond)

	// Check the aggregated metrics
	metrics, exists := aggregator.GetMetricsForNode("node-1")
	assert.True(t, exists, "Node metrics should exist")
	if exists {
		assert.Equal(t, "300m", metrics.Requests.Cpu().String(), "Should sum CPU from 3 pods")
		assert.Equal(t, "300Mi", metrics.Requests.Memory().String(), "Should sum memory from 3 pods")
		assert.Equal(t, int64(3), metrics.PodCountCurrent, "Should count 3 pods")
	}
}

// TestMetricsAggregator_PodDelete tests pod deletion
func TestMetricsAggregator_PodDelete(t *testing.T) {
	// Create a fake dynamic client
	dynamicClient := newTestDynamicClient()

	// Create an InformerPool with a ClusterManager for tests
	logger := newTestLogger(t)
	pool, clusterManager := newTestInformerPoolWithCluster(dynamicClient, logger)

	// Create the MetricsAggregator
	config := DefaultMetricsAggregatorConfig("test-cluster")
	aggregator, err := NewMetricsAggregator(config, pool, clusterManager, newTestPollerPool(t), logger)
	require.NoError(t, err)

	// Start the aggregator
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = aggregator.Start(ctx)
	require.NoError(t, err)
	defer func() { _ = aggregator.Stop() }()

	// Wait for sync
	time.Sleep(200 * time.Millisecond)

	// Create a Pod
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "default",
			UID:       "test-pod-uid",
		},
		Spec: corev1.PodSpec{
			NodeName: "test-node",
			Containers: []corev1.Container{
				{
					Name: "app",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("500m"),
							corev1.ResourceMemory: resource.MustParse("512Mi"),
						},
					},
				},
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
		},
	}

	unstructuredPod, err := runtime.DefaultUnstructuredConverter.ToUnstructured(pod)
	require.NoError(t, err)

	gvr := corev1.SchemeGroupVersion.WithResource("pods")
	_, err = dynamicClient.Resource(gvr).Namespace("default").Create(
		ctx,
		&unstructured.Unstructured{Object: unstructuredPod},
		metav1.CreateOptions{},
	)
	require.NoError(t, err)

	// Wait for handling
	time.Sleep(200 * time.Millisecond)

	// Check that the metrics are there
	metrics, exists := aggregator.GetMetricsForNode("test-node")
	assert.True(t, exists)
	assert.Equal(t, "500m", metrics.Requests.Cpu().String())

	// Delete the Pod
	err = dynamicClient.Resource(gvr).Namespace("default").Delete(
		ctx,
		"test-pod",
		metav1.DeleteOptions{},
	)
	require.NoError(t, err)

	// Wait for the delete event to be handled
	time.Sleep(200 * time.Millisecond)

	// Check that the metrics were zeroed
	metrics, exists = aggregator.GetMetricsForNode("test-node")
	if exists {
		assert.Equal(t, "0", metrics.Requests.Cpu().String(), "CPU should be 0 after pod deletion")
		assert.Equal(t, "0", metrics.Requests.Memory().String(), "Memory should be 0 after pod deletion")
		assert.Equal(t, int64(0), metrics.PodCountCurrent, "Pod count should be 0")
	}
}
