// cluster_client_race_test.go — concurrency regression guard for the
// cluster-map data race that was fixed. The client / rest-config
// constructors in cluster_client.go now read cm.clusters under
// clustersMutex.RLock (via clusterExists), so a concurrent RefreshConfig map
// swap (cluster.go) can no longer trigger a fatal "concurrent map read and
// map write". Must be run with -race to be meaningful.
package kubernetes

import (
	"context"
	"sync"
	"testing"
)

// TestClientConstructors_ConcurrentRefreshNoRace hammers the four cluster
// client / rest-config constructors against a writer that swaps cm.clusters
// the same way RefreshConfig does, under -race.
//
// A missing context name is used deliberately: each constructor then exercises
// ONLY the guarded existence read (clusterExists) and early-returns an error,
// isolating the map access from clientcmd disk I/O and client construction.
// Pre-fix this test panics with "concurrent map read and map write" (or trips
// the race detector); post-fix it is clean.
func TestClientConstructors_ConcurrentRefreshNoRace(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{
		"seed": {ID: "seed", Name: "seed", Context: "seed"},
	})

	const iterations = 500
	var wg sync.WaitGroup

	// Writer: mimic RefreshConfig's locked whole-map swap (cluster.go).
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			cm.clustersMutex.Lock()
			cm.clusters = map[string]*Cluster{
				"seed": {ID: "seed", Name: "seed", Context: "seed"},
			}
			cm.clustersMutex.Unlock()
		}
	}()

	// Readers: each constructor reads cm.clusters via clusterExists. "missing"
	// is absent, so the call hits the guarded read then returns an error before
	// any clientcmd / NewForConfig work.
	readers := []func(){
		// The lazy GetClientForContext* builders were deleted; the eager
		// GetExecRestConfig / GetCallerRestConfig now front the same guarded read.
		func() { _, _ = cm.GetExecRestConfig(context.Background(), "missing", ExecIntentBackground) },
		func() { _, _ = cm.GetCallerRestConfig(context.Background(), "missing") },
		func() { _, _, _ = cm.GetMetricsClient("missing") },
		func() { _, _ = cm.GetRestConfigForContext("missing") },
	}
	for _, fn := range readers {
		wg.Add(1)
		go func(call func()) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				call()
			}
		}(fn)
	}

	wg.Wait()
}
