// Package kubernetes - cluster_listclusters_race_test.go
//
// Regression coverage for a data race between ClusterManager.ListClusters() and
// processValidationResult(). Before the fix ListClusters returned a slice of shared
// `*Cluster` pointers — reads after the RLock was released raced with
// concurrent writes from processValidationResult (`cluster.Status = ...`) under
// clustersMutex.Lock().
//
// This test must reliably FAIL under `-race` if ListClusters starts returning
// shared pointers again (a regression). After the fix
// (a deep copy via Cluster.Clone()) every returned pointer is a
// freshly allocated copy, and concurrent writes to the internal `cm.clusters` do not
// affect the reader's snapshot.

package kubernetes

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// TestListClusters_DeepCopy_NoRaceWithProcessValidationResult — race detector
// reproducer.
//
// Reader goroutines: call ListClusters() and read each field of the returned
// `*Cluster` (Status, ErrorMessage, LastCheck) — the same fields that
// processValidationResult writes.
//
// Writer goroutine: imitates processValidationResult, holding
// clustersMutex.Lock() and mutating cluster.Status / LastCheck / ErrorMessage
// directly (the real-world write path).
//
// Without a deep copy the race detector catches read-after-RLock-release vs
// concurrent-write. With a deep copy the reader works on its own copy —
// race-clean.
//
// It must be run under `-race` (without the race detector the test is meaningless —
// a data race is undefined behavior, but without -race it may not fail
// deterministically).
func TestListClusters_DeepCopy_NoRaceWithProcessValidationResult(t *testing.T) {
	// Seed the cluster pool — several clusters so the reader iterates
	// longer and the race window is more likely.
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"cluster-b": mockCluster("cluster-b", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"cluster-c": mockCluster("cluster-c", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		"cluster-d": mockCluster("cluster-d", pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY),
		"cluster-e": mockCluster("cluster-e", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	const (
		readers      = 16
		writers      = 4
		testDuration = 200 * time.Millisecond
	)

	var stop atomic.Bool
	var wg sync.WaitGroup

	// Reader goroutines — call ListClusters() and read the mutated fields.
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				snapshot := cm.ListClusters()
				for _, c := range snapshot {
					// Touch fields that processValidationResult mutates.
					// Without a deep copy these reads would race with the writer.
					_ = c.Status
					_ = c.ErrorMessage
					_ = c.LastCheck
				}
			}
		}()
	}

	// Writer goroutines — imitate the processValidationResult write path
	// (see cluster_health.go).
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			toggle := pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY
			for !stop.Load() {
				cm.clustersMutex.Lock()
				for id, cluster := range cm.clusters {
					_ = id
					if toggle == pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
						cluster.Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
						cluster.ErrorMessage = "writer flipped to unhealthy"
					} else {
						cluster.Status = pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY
						cluster.ErrorMessage = ""
					}
					cluster.LastCheck = time.Now()
				}
				cm.clustersMutex.Unlock()

				if toggle == pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
					toggle = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
				} else {
					toggle = pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY
				}
			}
		}(i)
	}

	time.Sleep(testDuration)
	stop.Store(true)
	wg.Wait()

	// If the race detector reported nothing, the fix works (the deep copy
	// isolates the reader's snapshot from concurrent writer mutations).
}

// TestListClusters_DeepCopy_SnapshotIsolation — an independent correctness
// check: after ListClusters(), a mutation of the underlying cluster in `cm.clusters`
// must not be visible in the snapshot already returned.
func TestListClusters_DeepCopy_SnapshotIsolation(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	snapshot := cm.ListClusters()
	if len(snapshot) != 1 {
		t.Fatalf("expected 1 cluster in snapshot, got %d", len(snapshot))
	}
	originalStatus := snapshot[0].Status
	if originalStatus != pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
		t.Fatalf("expected initial snapshot status HEALTHY, got %v", originalStatus)
	}

	// Mutate the underlying cluster under the write lock (the real-world path).
	cm.clustersMutex.Lock()
	cm.clusters["cluster-a"].Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
	cm.clusters["cluster-a"].ErrorMessage = "post-snapshot mutation"
	cm.clustersMutex.Unlock()

	// The snapshot must not see the mutation (deep copy isolation).
	if snapshot[0].Status != originalStatus {
		t.Errorf("snapshot leaked mutation: expected Status %v (deep copy isolated), got %v",
			originalStatus, snapshot[0].Status)
	}
	if snapshot[0].ErrorMessage != "" {
		t.Errorf("snapshot leaked mutation: expected empty ErrorMessage, got %q",
			snapshot[0].ErrorMessage)
	}

	// A fresh snapshot must see the new state.
	freshSnapshot := cm.ListClusters()
	if freshSnapshot[0].Status != pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY {
		t.Errorf("fresh snapshot did not see mutation: expected UNHEALTHY, got %v",
			freshSnapshot[0].Status)
	}
	if freshSnapshot[0].ErrorMessage != "post-snapshot mutation" {
		t.Errorf("fresh snapshot did not see mutation: expected updated ErrorMessage, got %q",
			freshSnapshot[0].ErrorMessage)
	}

	// The pointers in the two snapshots must differ (the deep copy
	// invariant — every ListClusters allocates).
	if snapshot[0] == freshSnapshot[0] {
		t.Errorf("snapshots share pointer (expected deep copy to allocate): %p vs %p",
			snapshot[0], freshSnapshot[0])
	}
}
