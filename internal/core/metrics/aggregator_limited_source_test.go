// aggregator_limited_source_test.go — the workload and namespace
// aggregators read pods from the limited source when one applies (a namespace
// set over the namespaces Scout's identity may read), never take a cluster-wide
// pods informer then, and release exactly the source they took — once, across
// Start, soft invalidation, re-acquisition and Stop.
package metrics

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/cache"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

// countingLimited is a LimitedSourceFunc over a namespace set of the given
// namespaces; it counts acquisitions and the releases of each one.
type countingLimited struct {
	namespaces []string
	acquired   atomic.Int32
	released   atomic.Int32
	mu         sync.Mutex
	sets       []*informer.NamespaceSetInformer
}

func (c *countingLimited) source(
	ctx context.Context, pool *informer.InformerPool, clusterID, resourceType string, _ schema.GroupVersionResource,
) (informer.Source, func(), bool, error) {
	set, err := pool.AcquireNamespaceSet(ctx, informer.NamespaceSetOptions{
		ClusterName: clusterID, ResourceType: resourceType,
	}, c.namespaces)
	if err != nil {
		return nil, nil, true, err
	}
	c.acquired.Add(1)
	c.mu.Lock()
	c.sets = append(c.sets, set)
	c.mu.Unlock()
	return set, func() {
		c.released.Add(1)
		set.Close()
	}, true, nil
}

func (c *countingLimited) lastSet() *informer.NamespaceSetInformer {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sets[len(c.sets)-1]
}

func limitedTestPods() []*corev1.Pod {
	pods := []*corev1.Pod{
		makePod("team-a", "a1", "node-1", corev1.PodRunning, "100m", "64Mi"),
		makePod("team-b", "b1", "node-1", corev1.PodRunning, "200m", "128Mi"),
	}
	for _, pod := range pods {
		pod.UID = types.UID(pod.Namespace + "-" + pod.Name)
	}
	return pods
}

func TestNamespaceAggregator_LimitedSourceServesOnlyItsNamespaces(t *testing.T) {
	logger := newTestLogger(t)
	pool, clusterManager := newTestInformerPoolWithCluster(newNamespaceDynamicClient(limitedTestPods()...), logger)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	limited := &countingLimited{namespaces: []string{"team-a"}}

	agg, err := NewNamespaceMetricsAggregator(&NamespaceMetricsAggregatorConfig{
		ClusterName: "test-cluster", DebounceInterval: 10 * time.Millisecond, LimitedSource: limited.source,
	}, pool, clusterManager, NewMetricsPollerPool(nil, logger), logger)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, agg.Start(ctx))

	// Without metrics-server the first full pass is what the poller's first
	// callback would run.
	require.Eventually(t, func() bool {
		agg.recalculateAllNamespacesOptimized()
		return agg.GetMetricsForNamespace("team-a") != nil
	}, 5*time.Second, 20*time.Millisecond, "team-a pods never reached the aggregator")
	require.Nil(t, agg.GetMetricsForNamespace("team-b"), "a namespace outside the set was aggregated")
	require.Nil(t, pool.Peek("test-cluster", "pods", "", ""), "a cluster-wide pods informer was taken")

	require.NoError(t, agg.Stop())
	select {
	case <-limited.lastSet().Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not close the namespace set")
	}
	require.Equal(t, int32(1), limited.acquired.Load())
	require.Equal(t, int32(1), limited.released.Load())
}

// A soft invalidation releases the set, recovery takes a new one, Stop releases
// that one: each acquisition is released exactly once.
func TestNamespaceAggregator_LimitedSourceReleasedOnceAcrossReacquire(t *testing.T) {
	logger := newTestLogger(t)
	pool, clusterManager := newTestInformerPoolWithCluster(newNamespaceDynamicClient(limitedTestPods()...), logger)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	limited := &countingLimited{namespaces: []string{"team-a"}}

	agg, err := NewNamespaceMetricsAggregator(&NamespaceMetricsAggregatorConfig{
		ClusterName: "test-cluster", DebounceInterval: 10 * time.Millisecond, LimitedSource: limited.source,
	}, pool, clusterManager, NewMetricsPollerPool(nil, logger), logger)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, agg.Start(ctx))

	agg.OnInvalidation(pbv1.ClusterUpdate_CHANGE_TYPE_METADATA, "token rotated")
	require.Equal(t, int32(1), limited.released.Load(), "invalidation must release the set it held")
	agg.OnInvalidation(pbv1.ClusterUpdate_CHANGE_TYPE_METADATA, "rotated again") // nothing left to release
	require.Equal(t, int32(1), limited.released.Load())

	agg.reconcileSource()
	require.Equal(t, int32(2), limited.acquired.Load())
	require.Equal(t, AggregatorStateRunning, agg.GetState())
	agg.reconcileSource() // current source: nothing to do
	require.Equal(t, int32(2), limited.acquired.Load())
	require.NoError(t, agg.Stop())
	require.Equal(t, int32(2), limited.released.Load(), "every acquisition released exactly once")
}

// A Delete that carries only metadata (a namespace set retracting a pod it
// delivered, a final-state-unknown tombstone) still recalculates the namespace,
// so a namespace that left the set does not keep its totals.
func TestNamespaceAggregator_MetadataOnlyDeleteRecalculates(t *testing.T) {
	agg := newStartedNamespaceAggregator(t, 10*time.Millisecond,
		makePod("team-a", "a1", "node-1", corev1.PodRunning, "100m", "64Mi"))
	t.Cleanup(func() { _ = agg.Stop() })
	agg.SetTestNamespaceSpecMetrics("team-b", &NamespaceSpecMetrics{PodCountTotal: 1})
	require.NotNil(t, agg.GetMetricsForNamespace("team-b"))

	handler := &namespacePodEventHandler{aggregator: agg}
	handler.OnDelete(&unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]interface{}{"name": "b1", "namespace": "team-b", "uid": "u-b1"},
	}})
	require.Eventually(t, func() bool { return agg.GetMetricsForNamespace("team-b") == nil },
		2*time.Second, 10*time.Millisecond, "a metadata-only Delete left the namespace's totals")

	agg.SetTestNamespaceSpecMetrics("team-c", &NamespaceSpecMetrics{PodCountTotal: 1})
	handler.OnDelete(cache.DeletedFinalStateUnknown{Key: "team-c/c1", Obj: &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{"name": "c1", "namespace": "team-c"},
	}}})
	require.Eventually(t, func() bool { return agg.GetMetricsForNamespace("team-c") == nil },
		2*time.Second, 10*time.Millisecond, "a final-state-unknown Delete left the namespace's totals")
}

// On a namespace set over compact member caches the namespace
// aggregator follows add, update, delete and a namespace retract through events
// alone; the set hands it typed pods, as an ordinary informer does
// (the forms are pinned in the informer package's namespace set tests).
func TestNamespaceAggregator_LimitedSourceFollowsCompactEvents(t *testing.T) {
	logger := newTestLogger(t)
	dyn := newNamespaceDynamicClient(limitedTestPods()...)
	pool, clusterManager := newTestInformerPoolWithCluster(dyn, logger)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	limited := &countingLimited{namespaces: []string{"team-a", "team-b"}}
	agg, err := NewNamespaceMetricsAggregator(&NamespaceMetricsAggregatorConfig{
		ClusterName: "test-cluster", DebounceInterval: 10 * time.Millisecond, LimitedSource: limited.source,
	}, pool, clusterManager, NewMetricsPollerPool(nil, logger), logger)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, agg.Start(ctx))
	t.Cleanup(func() { _ = agg.Stop() })

	pods := func(namespace string) int64 {
		if m := agg.GetMetricsForNamespace(namespace); m != nil && m.Spec != nil {
			return m.Spec.PodCountTotal
		}
		return 0
	}
	eventually := func(what string, cond func() bool) {
		t.Helper()
		require.Eventually(t, cond, 5*time.Second, 20*time.Millisecond, what)
	}
	// Without metrics-server the first full pass is what the poller's first
	// callback would run; everything after it comes from events.
	eventually("initial pass", func() bool {
		agg.recalculateAllNamespacesOptimized()
		return pods("team-a") == 1 && pods("team-b") == 1
	})

	gvr := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	added := makePod("team-a", "a2", "node-1", corev1.PodRunning, "50m", "32Mi")
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(added)
	require.NoError(t, err)
	_, err = dyn.Resource(gvr).Namespace("team-a").Create(context.Background(), &unstructured.Unstructured{Object: content}, metav1.CreateOptions{})
	require.NoError(t, err)
	eventually("add", func() bool { return pods("team-a") == 2 })

	finished, err := dyn.Resource(gvr).Namespace("team-a").Get(context.Background(), "a2", metav1.GetOptions{})
	require.NoError(t, err)
	require.NoError(t, unstructured.SetNestedField(finished.Object, string(corev1.PodSucceeded), "status", "phase"))
	_, err = dyn.Resource(gvr).Namespace("team-a").Update(context.Background(), finished, metav1.UpdateOptions{})
	require.NoError(t, err)
	eventually("update to a terminated phase", func() bool { return pods("team-a") == 1 })

	require.NoError(t, dyn.Resource(gvr).Namespace("team-a").Delete(context.Background(), "a1", metav1.DeleteOptions{}))
	eventually("delete", func() bool { return pods("team-a") == 0 })

	limited.lastSet().SetNamespaces([]string{"team-a"})
	eventually("namespace retract", func() bool { return pods("team-b") == 0 })
}

func TestWorkloadAggregator_LimitedSourceTakesNoClusterWidePods(t *testing.T) {
	logger := newTestLogger(t)
	pool, clusterManager := newTestInformerPoolWithCluster(newWorkloadDynamicClient(limitedTestPods()...), logger)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	limited := &countingLimited{namespaces: []string{"team-a", "team-b"}}

	agg, err := NewWorkloadMetricsAggregator(&WorkloadMetricsAggregatorConfig{
		ClusterName: "test-cluster", DebounceInterval: 10 * time.Millisecond, LimitedSource: limited.source,
	}, pool, clusterManager, NewMetricsPollerPool(nil, logger), logger)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, agg.Start(ctx))
	require.Nil(t, pool.Peek("test-cluster", "pods", "", ""), "a cluster-wide pods informer was taken")
	require.NoError(t, agg.Stop())
	require.Equal(t, int32(1), limited.released.Load())
}

func TestAcquirePodSource_LimitedErrorIsNotPaperedOver(t *testing.T) {
	logger := newTestLogger(t)
	pool, _ := newTestInformerPoolWithCluster(newNamespaceDynamicClient(), logger)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	refused := errors.New("evaluation failed")
	failing := func(context.Context, *informer.InformerPool, string, string, schema.GroupVersionResource) (informer.Source, func(), bool, error) {
		return nil, nil, true, refused
	}
	_, _, err := acquirePodSource(context.Background(), pool, "test-cluster", failing)
	require.ErrorIs(t, err, refused)
	require.Nil(t, pool.Peek("test-cluster", "pods", "", ""), "a limited failure fell back to the cluster-wide informer")
}

// Without a limited source the cluster-wide informer is released by object: a
// release that outlives an invalidation leaves the fresh entry alone.
func TestAcquirePodSource_ClusterWideReleaseIsByObject(t *testing.T) {
	logger := newTestLogger(t)
	pool, _ := newTestInformerPoolWithCluster(newNamespaceDynamicClient(), logger)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	notLimited := func(context.Context, *informer.InformerPool, string, string, schema.GroupVersionResource) (informer.Source, func(), bool, error) {
		return nil, nil, false, nil
	}
	source, release, err := acquirePodSource(context.Background(), pool, "test-cluster", notLimited)
	require.NoError(t, err)
	_, isManaged := source.(*informer.ManagedInformer)
	require.True(t, isManaged)

	require.NoError(t, pool.InvalidateCluster("test-cluster"))
	fresh, err := pool.GetOrCreate(context.Background(), "test-cluster", "pods", "")
	require.NoError(t, err)
	release()
	release()
	require.Equal(t, int32(1), fresh.GetRefCount(), "a stale release touched the fresh informer")
}

// recordingSource fails nothing but never syncs.
type recordingSource struct {
	informer.Source
	added, removed atomic.Int32
}

func (s *recordingSource) HasSynced() bool { return false }

type recordingRegistration struct{}

func (recordingRegistration) HasSynced() bool { return true }

func (recordingRegistration) HasSyncedChecker() cache.DoneChecker {
	return informer.SyncedChecker("recording source")
}

func (s *recordingSource) AddEventHandlerWithRegistration(informer.EventHandler) (cache.ResourceEventHandlerRegistration, error) {
	s.added.Add(1)
	return recordingRegistration{}, nil
}

func (s *recordingSource) RemoveEventHandler(cache.ResourceEventHandlerRegistration) error {
	s.removed.Add(1)
	return nil
}

func TestStartPodAggregator_SyncFailureUndoesEverything(t *testing.T) {
	logger := newTestLogger(t)
	pool, clusterManager := newTestInformerPoolWithCluster(newNamespaceDynamicClient(), logger)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	source := &recordingSource{}
	var released atomic.Int32
	limited := func(context.Context, *informer.InformerPool, string, string, schema.GroupVersionResource) (informer.Source, func(), bool, error) {
		return source, func() { released.Add(1) }, true, nil
	}
	agg, err := NewNamespaceMetricsAggregator(&NamespaceMetricsAggregatorConfig{
		ClusterName: "test-cluster", LimitedSource: limited,
	}, pool, clusterManager, NewMetricsPollerPool(nil, logger), logger)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	require.Error(t, agg.Start(ctx))
	require.Equal(t, int32(1), source.added.Load())
	require.Equal(t, int32(1), source.removed.Load(), "the handler stayed registered after a failed sync")
	require.Equal(t, int32(1), released.Load())
	_, published := agg.sources.pods.get()
	require.False(t, published)
	require.False(t, agg.IsStarted())
}
