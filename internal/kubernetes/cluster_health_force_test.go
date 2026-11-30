package kubernetes

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// ============================================================================
// Tests for concurrency gate (TryAcquireValidationGate, RunValidationAll)
// ============================================================================

func TestTryAcquireValidationGate_Success(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"cluster-b": mockCluster("cluster-b", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"cluster-c": mockCluster("cluster-c", pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	acquired, count := cm.TryAcquireValidationGate()

	assert.True(t, acquired, "gate should be acquired when free")
	assert.Equal(t, 3, count, "should return cluster count")
	assert.True(t, cm.validatingNow.Load(), "gate should be held after acquire")

	// Cleanup: release gate
	cm.validatingNow.Store(false)
}

func TestTryAcquireValidationGate_PreventsOverlap(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	// Pre-occupy gate
	cm.validatingNow.Store(true)

	acquired, count := cm.TryAcquireValidationGate()

	assert.False(t, acquired, "gate should NOT be acquired when busy")
	assert.Equal(t, 0, count, "count should be 0 when not acquired")

	// Cleanup
	cm.validatingNow.Store(false)
}

func TestTryAcquireValidationGate_SequentialAcquireRelease(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	// First acquire
	acquired1, _ := cm.TryAcquireValidationGate()
	assert.True(t, acquired1)

	// Second acquire while first holds gate
	acquired2, _ := cm.TryAcquireValidationGate()
	assert.False(t, acquired2, "second acquire should fail")

	// Release gate
	cm.validatingNow.Store(false)

	// Third acquire after release
	acquired3, count3 := cm.TryAcquireValidationGate()
	assert.True(t, acquired3, "acquire should succeed after release")
	assert.Equal(t, 1, count3)

	// Cleanup
	cm.validatingNow.Store(false)
}

func TestRunValidationAll_ReleasesGate(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	// Pre-acquire gate (simulating TryAcquireValidationGate)
	cm.validatingNow.Store(true)

	cm.RunValidationAll()

	assert.False(t, cm.validatingNow.Load(), "gate should be released after RunValidationAll")
}

func TestRunValidationAll_ReleasesGateOnEmptyClusters(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{})

	// Pre-acquire gate
	cm.validatingNow.Store(true)

	cm.RunValidationAll()

	assert.False(t, cm.validatingNow.Load(), "gate should be released even with zero clusters")
}

func TestRunValidationAll_UpdatesLastValidation(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	before := time.Now()
	cm.validatingNow.Store(true)
	cm.RunValidationAll()
	after := time.Now()

	cm.clustersMutex.RLock()
	lastValidation := cm.lastValidation
	cm.clustersMutex.RUnlock()

	assert.False(t, lastValidation.IsZero(), "lastValidation should be set")
	assert.True(t, !lastValidation.Before(before), "lastValidation should be >= before")
	assert.True(t, !lastValidation.After(after), "lastValidation should be <= after")
}

func TestGetClusterByName_ThreadSafe(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"cluster-b": mockCluster("cluster-b", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	var wg sync.WaitGroup
	const goroutines = 50

	// Concurrent reads
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = cm.GetClusterByName("cluster-a")
		}()
	}

	// Concurrent write (simulating kubeconfig reload)
	wg.Add(1)
	go func() {
		defer wg.Done()
		cm.clustersMutex.Lock()
		cm.clusters["cluster-c"] = mockCluster("cluster-c", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)
		cm.clustersMutex.Unlock()
	}()

	wg.Wait()
}

func TestListClusters_ThreadSafe(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"cluster-b": mockCluster("cluster-b", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	var wg sync.WaitGroup
	const goroutines = 50

	// Concurrent reads
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = cm.ListClusters()
		}()
	}

	// Concurrent write
	wg.Add(1)
	go func() {
		defer wg.Done()
		cm.clustersMutex.Lock()
		cm.clusters["cluster-c"] = mockCluster("cluster-c", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)
		cm.clustersMutex.Unlock()
	}()

	wg.Wait()
}

// ============================================================================
// Tests for TriggerSingleValidation
// ============================================================================

func TestTriggerSingleValidation_ClusterNotFound(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{})

	found := cm.TriggerSingleValidation("nonexistent")

	assert.False(t, found, "should return false for nonexistent cluster")
}

func TestTriggerSingleValidation_ExistingCluster(t *testing.T) {
	clusters := map[string]*Cluster{
		"test-cluster": mockCluster("test-cluster", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	// Register a watcher to verify notification
	watchCh := make(chan *pbv1.ClusterUpdate, 10)
	cm.RegisterWatcher(watchCh)
	defer cm.UnregisterWatcher(watchCh)

	found := cm.TriggerSingleValidation("test-cluster")

	assert.True(t, found, "should return true for existing cluster")

	// Verify cluster status was updated (validation will fail → UNHEALTHY since no real K8s)
	cm.clustersMutex.RLock()
	cluster := cm.clusters["test-cluster"]
	require.NotNil(t, cluster)
	assert.False(t, cluster.LastCheck.IsZero(), "LastCheck should be updated")
	cm.clustersMutex.RUnlock()
}

func TestTriggerSingleValidation_DoesNotUseGate(t *testing.T) {
	clusters := map[string]*Cluster{
		"test-cluster": mockCluster("test-cluster", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	// Pre-occupy gate
	cm.validatingNow.Store(true)

	// TriggerSingleValidation should still work (no gate dependency)
	found := cm.TriggerSingleValidation("test-cluster")

	assert.True(t, found, "single validation should work even when gate is busy")
	assert.True(t, cm.validatingNow.Load(), "gate should remain occupied (not touched by single)")

	// Cleanup
	cm.validatingNow.Store(false)
}
