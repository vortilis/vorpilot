// aggregator_lifecycle_test.go — an aggregator keeps
// exactly one handler on the informers it holds across Stop, restart,
// invalidation and the source reconcile; it releases exactly what it took;
// Stop during Start leaves nothing; the replay of the cache at Start counts;
// the informer pool's invalidation hook brings an invalidated aggregator back.
package metrics

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

func lifecycleClient(objects ...runtime.Object) *dynamicfake.FakeDynamicClient {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = metricsv1beta1.AddToScheme(scheme)
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme, map[schema.GroupVersionResource]string{
		{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "podmetrics"}:  "PodMetricsList",
		{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "nodemetrics"}: "NodeMetricsList",
	}, objects...)
}

func lifecycleNode(name string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("uid-" + name)},
		Status: corev1.NodeStatus{Capacity: corev1.ResourceList{
			corev1.ResourceCPU: resource.MustParse("4"), corev1.ResourceMemory: resource.MustParse("8Gi"),
		}},
	}
}

func lifecyclePod(name, node string) *corev1.Pod {
	pod := makePod("default", name, node, corev1.PodRunning, "100m", "64Mi")
	pod.UID = types.UID("uid-" + name)
	return pod
}

// lifecyclePool is an informer pool over a fake cluster with one node and one
// pod on it.
func lifecyclePool(t *testing.T) (*informer.InformerPool, *kubernetes.ClusterManager) {
	t.Helper()
	pool, clusterManager := newTestInformerPoolWithCluster(lifecycleClient(lifecycleNode("n1"), lifecyclePod("p1", "n1")), newTestLogger(t))
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	return pool, clusterManager
}

func startNodeAggregator(t *testing.T, pool *informer.InformerPool, clusterManager *kubernetes.ClusterManager) *MetricsAggregator {
	t.Helper()
	logger := newTestLogger(t)
	config := DefaultMetricsAggregatorConfig("test-cluster")
	config.EnableMetricsServer = false
	agg, err := NewMetricsAggregator(config, pool, clusterManager, NewMetricsPollerPool(nil, logger), logger)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, agg.Start(ctx))
	return agg
}

// handlers is the number of registrations on the pool's current informer.
func handlers(t *testing.T, pool *informer.InformerPool, resource string) int {
	t.Helper()
	mi := pool.Peek("test-cluster", resource, "", "")
	require.NotNil(t, mi, "no %s informer in the pool", resource)
	return mi.WithRegistrationHandlerCountForTesting()
}

func TestMetricsAggregator_StopAndRestartKeepOneHandler(t *testing.T) {
	pool, clusterManager := lifecyclePool(t)
	// A second holder keeps both informers alive across the aggregator's Stop.
	for _, resource := range []string{"pods", "nodes"} {
		_, err := pool.GetOrCreate(context.Background(), "test-cluster", resource, "")
		require.NoError(t, err)
	}

	agg := startNodeAggregator(t, pool, clusterManager)
	assert.Equal(t, 1, handlers(t, pool, "pods"))
	assert.Equal(t, 1, handlers(t, pool, "nodes"))

	require.NoError(t, agg.Stop())
	assert.Equal(t, 0, handlers(t, pool, "pods"), "a stopped aggregator stayed on the pods informer")
	assert.Equal(t, 0, handlers(t, pool, "nodes"))
	assert.Equal(t, int32(1), pool.Peek("test-cluster", "pods", "", "").GetRefCount(), "the second holder's reference is untouched")

	restarted := startNodeAggregator(t, pool, clusterManager)
	t.Cleanup(func() { _ = restarted.Stop() })
	assert.Equal(t, 1, handlers(t, pool, "pods"))
	assert.Equal(t, 1, handlers(t, pool, "nodes"))
}

// The informer survives the invalidation (another holder): reacquiring it must
// not add a second handler — the duplicate handler.
func TestMetricsAggregator_InvalidationCyclesKeepOneHandler(t *testing.T) {
	pool, clusterManager := lifecyclePool(t)
	for _, resource := range []string{"pods", "nodes"} {
		_, err := pool.GetOrCreate(context.Background(), "test-cluster", resource, "")
		require.NoError(t, err)
	}
	agg := startNodeAggregator(t, pool, clusterManager)
	t.Cleanup(func() { _ = agg.Stop() })

	for i := 0; i < 3; i++ {
		agg.OnInvalidation(pbv1.ClusterUpdate_CHANGE_TYPE_METADATA, "token rotated")
		require.Equal(t, AggregatorStateInvalidating, agg.GetState())
		assert.Equal(t, 0, handlers(t, pool, "pods"), "invalidation left the handler")
		agg.reconcileSource()
		require.Equal(t, AggregatorStateRunning, agg.GetState())
		assert.Equal(t, 1, handlers(t, pool, "pods"), "cycle %d", i)
		assert.Equal(t, 1, handlers(t, pool, "nodes"), "cycle %d", i)
	}
	agg.reconcileSource()
	assert.Equal(t, 1, handlers(t, pool, "pods"), "a reconcile with current informers changes nothing")
}

// After the pool replaced the informers (an invalidation), Stop releases what
// the aggregator took, never the new entry under the same key.
func TestMetricsAggregator_StopLeavesTheNewInformerAlone(t *testing.T) {
	pool, clusterManager := lifecyclePool(t)
	agg := startNodeAggregator(t, pool, clusterManager)
	agg.OnInvalidation(pbv1.ClusterUpdate_CHANGE_TYPE_METADATA, "token rotated")
	require.NoError(t, pool.InvalidateCluster("test-cluster"))
	fresh, err := pool.GetOrCreate(context.Background(), "test-cluster", "pods", "")
	require.NoError(t, err)

	require.NoError(t, agg.Stop())
	assert.Equal(t, int32(1), fresh.GetRefCount(), "Stop took the new informer's reference")
}

// A second invalidation, or one the aggregator never saw, leaves it RUNNING on
// informers the pool no longer serves: the reconcile finds and replaces them.
func TestMetricsAggregator_ReconcileReplacesStaleInformers(t *testing.T) {
	pool, clusterManager := lifecyclePool(t)
	agg := startNodeAggregator(t, pool, clusterManager)
	t.Cleanup(func() { _ = agg.Stop() })
	old, _ := agg.pods.get()

	require.NoError(t, pool.InvalidateCluster("test-cluster"))
	require.Equal(t, AggregatorStateRunning, agg.GetState())
	agg.setTestNodeSpecMetrics("gone", &NodeSpecMetrics{NodeName: "gone"})
	agg.reconcileSource()

	current, ok := agg.pods.get()
	require.True(t, ok)
	assert.NotSame(t, old, current)
	assert.Same(t, pool.Peek("test-cluster", "pods", "", ""), current)
	assert.Equal(t, 1, handlers(t, pool, "pods"))
	require.Eventually(t, func() bool {
		_, found := agg.GetMetricsForNode("gone")
		return !found && !agg.lifecycle.rebuildPending.Load()
	}, 5*time.Second, 10*time.Millisecond, "the spec was not rebuilt from the new caches")
}

// started is set before the handlers are registered: the replay
// of the caches builds the node's spec and the pod index without a poll.
func TestMetricsAggregator_ReplayAtStartBuildsSpec(t *testing.T) {
	pool, clusterManager := lifecyclePool(t)
	agg := startNodeAggregator(t, pool, clusterManager)
	t.Cleanup(func() { _ = agg.Stop() })

	require.Eventually(t, func() bool {
		metrics, ok := agg.GetMetricsForNode("n1")
		return ok && metrics.PodCountCurrent == 1
	}, 5*time.Second, 20*time.Millisecond, "the replay did not reach the node's spec")
	agg.indexMutex.RLock()
	defer agg.indexMutex.RUnlock()
	assert.Equal(t, "n1", agg.podToNodeIndex["uid-p1"])
}

func TestMetricsAggregator_FullPassDropsGoneNodesAndRebuildsTheIndex(t *testing.T) {
	pool, clusterManager := lifecyclePool(t)
	agg := startNodeAggregator(t, pool, clusterManager)
	t.Cleanup(func() { _ = agg.Stop() })
	agg.setTestNodeSpecMetrics("gone", &NodeSpecMetrics{NodeName: "gone"})
	agg.setTestNodeUsageMetrics("gone", &NodeUsageMetrics{NodeName: "gone"})
	agg.indexMutex.Lock()
	agg.podToNodeIndex["uid-deleted"] = "gone"
	agg.indexMutex.Unlock()

	agg.recalculateAllNodesOptimized(agg.getAllNodeNames())
	_, found := agg.GetMetricsForNode("gone")
	assert.False(t, found, "a node gone from the cache kept its metrics")
	agg.indexMutex.RLock()
	defer agg.indexMutex.RUnlock()
	assert.Equal(t, map[string]string{"uid-p1": "n1"}, agg.podToNodeIndex)
}

// Until the informers are published and listed, a poll changes nothing.
func TestMetricsAggregator_PollWithoutInformersIsSkipped(t *testing.T) {
	agg, err := NewTestAggregator("no-informers", newTestLogger(t))
	require.NoError(t, err)
	agg.setTestNodeUsageMetrics("n1", &NodeUsageMetrics{NodeName: "n1"})

	agg.onMetricsUpdate([]*metricsv1beta1.PodMetrics{cachePodMetrics("a")}, nil)
	assert.False(t, agg.receivedFirstCallback.Load(), "the first-callback rebuild ran without informers")
	assert.Empty(t, agg.podMetricsCache)
	_, found := agg.GetMetricsForNode("n1")
	assert.True(t, found, "the last usage must stay")
}

// Stop during Start wins: Start gives back what it took, nothing stays.
func TestPodAggregator_StopDuringStartLeavesNothing(t *testing.T) {
	logger := newTestLogger(t)
	pool, clusterManager := newTestInformerPoolWithCluster(lifecycleClient(), logger)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	source := &recordingSource{}
	released := make(chan struct{}, 1)
	limited := func(context.Context, *informer.InformerPool, string, string, schema.GroupVersionResource) (informer.Source, func(), bool, error) {
		return source, func() { released <- struct{}{} }, true, nil
	}
	agg, err := NewWorkloadMetricsAggregator(&WorkloadMetricsAggregatorConfig{
		ClusterName: "test-cluster", LimitedSource: limited,
	}, pool, clusterManager, NewMetricsPollerPool(nil, logger), logger)
	require.NoError(t, err)

	started := make(chan error, 1)
	go func() { started <- agg.Start(context.Background()) }()
	require.Eventually(t, func() bool { return source.added.Load() == 1 }, 5*time.Second, 5*time.Millisecond)
	require.NoError(t, agg.Stop())

	select {
	case err := <-started:
		require.ErrorIs(t, err, errAggregatorStopping)
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not end the sync wait")
	}
	<-released
	assert.Equal(t, int32(1), source.removed.Load())
	assert.Equal(t, AggregatorStateStopped, agg.GetState())
	assert.False(t, agg.IsStarted())
	_, published := agg.sources.pods.get()
	assert.False(t, published)
}

// The informer pool's hook brings an invalidated aggregator back without a
// poll error and without metrics-server — twice in a row too (a kubens), and
// after a CONFIGURATION change the pool does not stop it for.
func TestNamespaceAggregatorPool_InvalidationHookReconciles(t *testing.T) {
	logger := newTestLogger(t)
	pool, clusterManager := newTestInformerPoolWithCluster(lifecycleClient(lifecyclePod("p1", "n1")), logger)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	aggregators := NewNamespaceMetricsAggregatorPool(nil, pool, clusterManager, NewMetricsPollerPool(nil, logger), logger)
	t.Cleanup(func() { _ = aggregators.Stop(2 * time.Second) })
	managed, err := aggregators.GetOrCreate("test-cluster")
	require.NoError(t, err)
	agg := managed.aggregator

	settled := func(what string) {
		t.Helper()
		require.Eventually(t, func() bool {
			current, ok := agg.sources.pods.get()
			return ok && agg.GetState() == AggregatorStateRunning && current == informer.Source(pool.Peek("test-cluster", "pods", "", ""))
		}, 5*time.Second, 10*time.Millisecond, what)
		assert.Equal(t, 1, handlers(t, pool, "pods"), what)
	}
	agg.OnInvalidation(pbv1.ClusterUpdate_CHANGE_TYPE_METADATA, "token rotated")
	require.NoError(t, pool.InvalidateCluster("test-cluster"))
	settled("METADATA")

	agg.OnInvalidation(pbv1.ClusterUpdate_CHANGE_TYPE_METADATA, "namespace switched")
	require.NoError(t, pool.InvalidateCluster("test-cluster"))
	agg.OnInvalidation(pbv1.ClusterUpdate_CHANGE_TYPE_METADATA, "namespace switched again")
	require.NoError(t, pool.InvalidateCluster("test-cluster"))
	settled("two METADATA invalidations in a row")

	agg.OnInvalidation(pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION, "server changed")
	require.NoError(t, pool.InvalidateCluster("test-cluster"))
	settled("CONFIGURATION")
}

// After the hook's reconcile the aggregator rebuilds
// its spec from the new cache by itself — without metrics-server, a namespace
// gone while it was invalidated leaves — and tells the recovery callback once
// for the error callback it told.
func TestNamespaceAggregatorPool_ReconcileRebuildsAndRecovers(t *testing.T) {
	logger := newTestLogger(t)
	pool, clusterManager := newTestInformerPoolWithCluster(lifecycleClient(lifecyclePod("p1", "n1")), logger)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	aggregators := NewNamespaceMetricsAggregatorPool(nil, pool, clusterManager, NewMetricsPollerPool(nil, logger), logger)
	t.Cleanup(func() { _ = aggregators.Stop(2 * time.Second) })
	managed, err := aggregators.GetOrCreate("test-cluster")
	require.NoError(t, err)
	agg := managed.aggregator
	var errors, recoveries atomic.Int32
	agg.SetOnMetricsError(func(error) { errors.Add(1) })
	agg.SetOnMetricsRecovery(func() { recoveries.Add(1) })
	agg.SetTestNamespaceSpecMetrics("ghost", &NamespaceSpecMetrics{PodCountTotal: 1})

	agg.OnInvalidation(pbv1.ClusterUpdate_CHANGE_TYPE_METADATA, "namespace switched")
	require.NoError(t, pool.InvalidateCluster("test-cluster"))

	require.Eventually(t, func() bool { return recoveries.Load() == 1 }, 5*time.Second, 10*time.Millisecond,
		"the recovery callback was not told after the reconcile")
	assert.Equal(t, int32(1), errors.Load())
	assert.Nil(t, agg.GetMetricsForNamespace("ghost"), "a namespace gone while invalidated stayed")
	assert.NotNil(t, agg.GetMetricsForNamespace("default"))

	agg.reconcileSource()
	finishPodAggregatorReconcile(agg)
	assert.Equal(t, int32(1), recoveries.Load(), "a reconcile with nothing to do tells nobody")
}

// With the poller in error (metrics-server scaled to 0)
// the reconcile still rebuilds the spec, but tells no recovery — the poller
// told the error and tells the recovery once metrics are back.
func TestNamespaceAggregatorPool_ReconcileLeavesRecoveryToAFailingPoller(t *testing.T) {
	logger := newTestLogger(t)
	pool, clusterManager := newTestInformerPoolWithCluster(lifecycleClient(lifecyclePod("p1", "n1")), logger)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	aggregators := NewNamespaceMetricsAggregatorPool(nil, pool, clusterManager, NewMetricsPollerPool(nil, logger), logger)
	t.Cleanup(func() { _ = aggregators.Stop(2 * time.Second) })
	managed, err := aggregators.GetOrCreate("test-cluster")
	require.NoError(t, err)
	agg := managed.aggregator
	var recoveries atomic.Int32
	agg.SetOnMetricsRecovery(func() { recoveries.Add(1) })
	agg.SetTestNamespaceSpecMetrics("ghost", &NamespaceSpecMetrics{PodCountTotal: 1})

	failing := newTestPollerEntry("test-cluster")
	poller := &MetricsPoller{}
	poller.errorState.isInError = true
	failing.poller.Store(poller)
	agg.sources.lifecycle.mu.Lock()
	agg.pollerEntry = failing
	agg.sources.lifecycle.mu.Unlock()
	t.Cleanup(func() {
		agg.sources.lifecycle.mu.Lock()
		agg.pollerEntry = nil // not the pool's: Stop must not release it
		agg.sources.lifecycle.mu.Unlock()
	})

	agg.OnInvalidation(pbv1.ClusterUpdate_CHANGE_TYPE_METADATA, "namespace switched")
	require.NoError(t, pool.InvalidateCluster("test-cluster"))

	require.Eventually(t, func() bool { return agg.GetMetricsForNamespace("ghost") == nil }, 5*time.Second, 10*time.Millisecond,
		"the reconcile did not rebuild the spec")
	assert.Never(t, func() bool { return recoveries.Load() > 0 }, 300*time.Millisecond, 10*time.Millisecond,
		"a recovery announced while the poller fails")
	assert.False(t, agg.sources.lifecycle.rebuildPending.Load())
}

// A namespace set (Desktop, permissions in part of the
// namespaces) taken before the cluster's invalidation is stale even though
// open — the hook's reconcile replaces it.
func TestNamespaceAggregatorPool_HookReplacesTheNamespaceSet(t *testing.T) {
	logger := newTestLogger(t)
	pool, clusterManager := newTestInformerPoolWithCluster(newNamespaceDynamicClient(limitedTestPods()...), logger)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	limited := &countingLimited{namespaces: []string{"team-a"}}
	aggregators := NewNamespaceMetricsAggregatorPool(nil, pool, clusterManager, NewMetricsPollerPool(nil, logger), logger)
	aggregators.SetLimitedSource(limited.source)
	t.Cleanup(func() { _ = aggregators.Stop(2 * time.Second) })
	managed, err := aggregators.GetOrCreate("test-cluster")
	require.NoError(t, err)
	agg := managed.aggregator

	// No OnInvalidation: the aggregator stays RUNNING on the old set.
	require.NoError(t, pool.InvalidateCluster("test-cluster"))
	require.Eventually(t, func() bool { return limited.acquired.Load() == 2 }, 5*time.Second, 10*time.Millisecond,
		"the hook did not replace the namespace set")
	require.Eventually(t, func() bool { return limited.released.Load() == 1 }, 5*time.Second, 10*time.Millisecond)
	current, ok := agg.sources.pods.get()
	require.True(t, ok)
	assert.Same(t, limited.lastSet(), current)
	assert.Equal(t, AggregatorStateRunning, agg.GetState())
}

// The namespace aggregator, too, keeps one handler across Stop and a new
// aggregator on an informer a second holder keeps alive.
func TestNamespaceAggregator_StopAndRestartKeepOneHandler(t *testing.T) {
	logger := newTestLogger(t)
	pool, clusterManager := newTestInformerPoolWithCluster(lifecycleClient(lifecyclePod("p1", "n1")), logger)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	_, err := pool.GetOrCreate(context.Background(), "test-cluster", "pods", "")
	require.NoError(t, err)
	start := func() *NamespaceMetricsAggregator {
		agg, err := NewNamespaceMetricsAggregator(&NamespaceMetricsAggregatorConfig{ClusterName: "test-cluster"},
			pool, clusterManager, NewMetricsPollerPool(nil, logger), logger)
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, agg.Start(ctx))
		return agg
	}

	first := start()
	assert.Equal(t, 1, handlers(t, pool, "pods"))
	require.NoError(t, first.Stop())
	assert.Equal(t, 0, handlers(t, pool, "pods"))
	second := start()
	t.Cleanup(func() { _ = second.Stop() })
	assert.Equal(t, 1, handlers(t, pool, "pods"))
	assert.Equal(t, int32(2), pool.Peek("test-cluster", "pods", "", "").GetRefCount(), "second holder + the new aggregator")
}

// The workload aggregator's replay at Start fills its index and spec without a
// poll — the case that stayed empty without metrics-server.
func TestWorkloadAggregator_ReplayAtStartBuildsSpec(t *testing.T) {
	pod := makeWorkloadPod("default", "web-abc-1", "n1", corev1.PodRunning, "100m", "64Mi",
		"ReplicaSet", "web-abc", map[string]string{"pod-template-hash": "abc"})
	agg := newStartedWorkloadAggregator(t, 10*time.Millisecond, pod)
	t.Cleanup(func() { _ = agg.Stop() })

	require.Eventually(t, func() bool {
		agg.specMutex.RLock()
		defer agg.specMutex.RUnlock()
		return len(agg.workloadSpecCache) == 1
	}, 5*time.Second, 20*time.Millisecond, "the replay did not reach the workload's spec")
	agg.indexMutex.RLock()
	defer agg.indexMutex.RUnlock()
	assert.Len(t, agg.podWorkloadIndex, 1)
}
