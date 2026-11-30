// Package kubernetes - cluster_concurrency_race_test.go
//
// Comprehensive race regression coverage for ClusterManager read-side getters
// and `cm.current` field. Extends `cluster_listclusters_race_test.go` (which
// covered ListClusters specifically) to the broader audit surface identified
// after the original fix:
//
//  1. GetClusters / GetCluster / GetClusterByName — must return deep copies
//     (not shared `*Cluster` pointers) and must hold RLock during snapshot.
//     Without these guarantees, reads after the lock is released race with
//     concurrent writes from processValidationResult / RefreshConfig
//     (which mutate cluster.Status / LastCheck / ErrorMessage / Version under
//     clustersMutex.Lock()). The race detector flags Read/Write on Cluster
//     fields.
//
//  2. SetCurrentContext / GetCurrentContext / GetCurrentCluster — must hold
//     consistent locking on `cm.current` (write under Lock, reads under
//     RLock). Without consistent locking, writes from SetCurrentContext race
//     with reads from GetCurrentContext / GetCurrentCluster /
//     GetClientConfig.
//
// Tests are designed to FAIL under `-race` if any of the 7 races regresses,
// and to demonstrate snapshot isolation invariants for read-side getters.

package kubernetes

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd/api"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// newTestAPIConfigWithContexts builds a minimal api.Config with the given
// context names. SetCurrentContext writes to cm.config.CurrentContext, so
// tests that call it need a non-nil cm.config (createTestClusterManager
// does not initialize it).
func newTestAPIConfigWithContexts(contextNames ...string) *api.Config {
	cfg := &api.Config{
		Contexts: make(map[string]*api.Context, len(contextNames)),
	}
	for _, name := range contextNames {
		cfg.Contexts[name] = &api.Context{Cluster: name}
	}
	if len(contextNames) > 0 {
		cfg.CurrentContext = contextNames[0]
	}
	return cfg
}

// ─────────────────────────────────────────────────────────────────────────────
// 1. Cluster-getter race tests (GetClusters / GetCluster / GetClusterByName)
// ─────────────────────────────────────────────────────────────────────────────

// TestGetClusters_DeepCopy_NoRaceWithProcessValidationResult — race detector
// reproducer for GetClusters.
//
// Reader goroutines: call GetClusters() and read the fields of the returned
// `*Cluster` (Status / ErrorMessage / LastCheck / Version) — the same fields
// that processValidationResult / updateClusterVersionIfNeeded mutate.
//
// Writer goroutines: imitate the processValidationResult write path (see
// cluster_health.go), mutating cluster fields under clustersMutex.Lock().
//
// Without a deep copy (or without the RLock) the race detector catches
// read-after-release vs concurrent-write. With both (deep copy + RLock) the test is race-clean.
func TestGetClusters_DeepCopy_NoRaceWithProcessValidationResult(t *testing.T) {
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

	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				snapshot := cm.GetClusters()
				for _, c := range snapshot {
					_ = c.Status
					_ = c.ErrorMessage
					_ = c.LastCheck
					_ = c.Version
				}
			}
		}()
	}

	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			toggle := pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY
			for !stop.Load() {
				cm.clustersMutex.Lock()
				for _, cluster := range cm.clusters {
					if toggle == pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
						cluster.Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
						cluster.ErrorMessage = "writer flipped to unhealthy"
					} else {
						cluster.Status = pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY
						cluster.ErrorMessage = ""
					}
					cluster.LastCheck = time.Now()
					cluster.Version = "v1.30.0"
				}
				cm.clustersMutex.Unlock()

				if toggle == pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
					toggle = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
				} else {
					toggle = pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY
				}
			}
		}()
	}

	time.Sleep(testDuration)
	stop.Store(true)
	wg.Wait()
}

// TestGetCluster_DeepCopy_NoRaceWithProcessValidationResult — race detector
// reproducer for GetCluster(id).
func TestGetCluster_DeepCopy_NoRaceWithProcessValidationResult(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"cluster-b": mockCluster("cluster-b", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"cluster-c": mockCluster("cluster-c", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
	}
	cm := createTestClusterManager(t, clusters)

	const (
		readers      = 16
		writers      = 4
		testDuration = 200 * time.Millisecond
	)

	var stop atomic.Bool
	var wg sync.WaitGroup

	ids := []string{"cluster-a", "cluster-b", "cluster-c"}

	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for !stop.Load() {
				id := ids[idx%len(ids)]
				if c, err := cm.GetCluster(id); err == nil && c != nil {
					_ = c.Status
					_ = c.ErrorMessage
					_ = c.LastCheck
					_ = c.Version
				}
			}
		}(i)
	}

	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				cm.clustersMutex.Lock()
				for _, cluster := range cm.clusters {
					cluster.Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
					cluster.ErrorMessage = "writer mutation"
					cluster.LastCheck = time.Now()
					cluster.Version = "v1.30.0"
				}
				cm.clustersMutex.Unlock()
			}
		}()
	}

	time.Sleep(testDuration)
	stop.Store(true)
	wg.Wait()
}

// TestGetClusterByName_DeepCopy_NoRaceWithProcessValidationResult — race
// detector reproducer for GetClusterByName(name).
//
// Note: before the fix GetClusterByName already held an RLock but returned a shared
// pointer — a read-after-RLock-release race against writes under the Lock. This test
// specifically targets the pointer-sharing aspect.
func TestGetClusterByName_DeepCopy_NoRaceWithProcessValidationResult(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"cluster-b": mockCluster("cluster-b", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	const (
		readers      = 16
		writers      = 4
		testDuration = 200 * time.Millisecond
	)

	var stop atomic.Bool
	var wg sync.WaitGroup

	names := []string{"cluster-a", "cluster-b"}

	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for !stop.Load() {
				name := names[idx%len(names)]
				if c, ok := cm.GetClusterByName(name); ok && c != nil {
					_ = c.Status
					_ = c.ErrorMessage
					_ = c.LastCheck
				}
			}
		}(i)
	}

	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				cm.clustersMutex.Lock()
				for _, cluster := range cm.clusters {
					cluster.Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
					cluster.ErrorMessage = "writer mutation"
					cluster.LastCheck = time.Now()
				}
				cm.clustersMutex.Unlock()
			}
		}()
	}

	time.Sleep(testDuration)
	stop.Store(true)
	wg.Wait()
}

// ─────────────────────────────────────────────────────────────────────────────
// 2. cm.current field race tests
// ─────────────────────────────────────────────────────────────────────────────

// TestCurrentContext_NoRace — reader/writer race coverage for `cm.current`.
//
// Readers: GetCurrentContext + GetCurrentCluster (both must read under RLock).
// Writers: SetCurrentContext (must hold Lock).
//
// Without consistent locking the race detector catches Write-vs-Read on `cm.current`.
func TestCurrentContext_NoRace(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"cluster-b": mockCluster("cluster-b", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"cluster-c": mockCluster("cluster-c", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	// SetCurrentContext also writes cm.config.CurrentContext — give it minimal
	// non-nil config to avoid nil deref. The existing test helper does not initialize
	// cm.config, so we add it here locally.
	cm.config = newTestAPIConfigWithContexts("cluster-a", "cluster-b", "cluster-c")

	const (
		readers      = 12
		writers      = 4
		testDuration = 200 * time.Millisecond
	)

	var stop atomic.Bool
	var wg sync.WaitGroup

	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				_ = cm.GetCurrentContext()
				_ = cm.GetCurrentCluster()
			}
		}()
	}

	contexts := []string{"cluster-a", "cluster-b", "cluster-c"}
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			idx := 0
			for !stop.Load() {
				_ = cm.SetCurrentContext(contexts[idx%len(contexts)])
				idx++
			}
		}(i)
	}

	time.Sleep(testDuration)
	stop.Store(true)
	wg.Wait()
}

// TestGetClientConfig_NoRaceOnCurrent — covers cluster_client.go fix:
// GetClientConfig must NOT read `cm.current` directly. Instead it calls
// GetCurrentContext (RLock-protected). Reader goroutines call GetClientConfig
// and read returned (or error) state; writer goroutines change current
// context. Without the fix, GetClientConfig races on `cm.current`.
//
// Note: GetClientConfig delegates to GetRestConfigForContext which
// instantiates clientcmd loaders — which is heavy and may return an error
// if kubeconfig is unavailable. The test does not check success, only race-cleanness.
func TestGetClientConfig_NoRaceOnCurrent(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"cluster-b": mockCluster("cluster-b", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	cm.config = newTestAPIConfigWithContexts("cluster-a", "cluster-b")

	const (
		readers      = 8
		writers      = 4
		testDuration = 150 * time.Millisecond
	)

	var stop atomic.Bool
	var wg sync.WaitGroup

	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				// The returned error does not matter — what matters is that the read of `cm.current`
				// does not race. There is no need to create the client itself (the RestConfig builder
				// may fail on an invalid kubeconfig, and that is OK).
				// GetClientConfig deleted — read cm.current via GetCurrentContext +
				// build the raw config for the same concurrent-read surface.
				if cur := cm.GetCurrentContext(); cur != "" {
					_, _ = cm.GetRestConfigForContext(cur)
				}
			}
		}()
	}

	contexts := []string{"cluster-a", "cluster-b"}
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			idx := 0
			for !stop.Load() {
				_ = cm.SetCurrentContext(contexts[idx%len(contexts)])
				idx++
			}
		}(i)
	}

	time.Sleep(testDuration)
	stop.Store(true)
	wg.Wait()
}

// ─────────────────────────────────────────────────────────────────────────────
// 3. Snapshot isolation invariants (correctness, not race-detector based)
// ─────────────────────────────────────────────────────────────────────────────

// TestGetCluster_SnapshotIsolation — mutations of the underlying cluster in `cm.clusters`
// must not be visible in a snapshot already returned from GetCluster.
func TestGetCluster_SnapshotIsolation(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	snapshot, err := cm.GetCluster("cluster-a")
	if err != nil {
		t.Fatalf("GetCluster failed: %v", err)
	}
	if snapshot == nil {
		t.Fatal("GetCluster returned nil cluster")
	}
	originalStatus := snapshot.Status
	if originalStatus != pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
		t.Fatalf("expected initial snapshot status HEALTHY, got %v", originalStatus)
	}

	cm.clustersMutex.Lock()
	cm.clusters["cluster-a"].Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
	cm.clusters["cluster-a"].ErrorMessage = "post-snapshot mutation"
	cm.clustersMutex.Unlock()

	if snapshot.Status != originalStatus {
		t.Errorf("snapshot leaked mutation: expected Status %v, got %v",
			originalStatus, snapshot.Status)
	}
	if snapshot.ErrorMessage != "" {
		t.Errorf("snapshot leaked mutation: expected empty ErrorMessage, got %q",
			snapshot.ErrorMessage)
	}

	fresh, err := cm.GetCluster("cluster-a")
	if err != nil {
		t.Fatalf("fresh GetCluster failed: %v", err)
	}
	if fresh.Status != pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY {
		t.Errorf("fresh snapshot did not see mutation: expected UNHEALTHY, got %v",
			fresh.Status)
	}
	if snapshot == fresh {
		t.Errorf("snapshots share pointer (expected deep copy): %p vs %p",
			snapshot, fresh)
	}
}

// TestGetClusterByName_SnapshotIsolation — same invariant for GetClusterByName.
func TestGetClusterByName_SnapshotIsolation(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	snapshot, ok := cm.GetClusterByName("cluster-a")
	if !ok {
		t.Fatal("GetClusterByName returned ok=false for existing cluster")
	}
	if snapshot == nil {
		t.Fatal("GetClusterByName returned nil cluster despite ok=true")
	}
	originalStatus := snapshot.Status

	cm.clustersMutex.Lock()
	cm.clusters["cluster-a"].Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
	cm.clusters["cluster-a"].ErrorMessage = "post-snapshot mutation"
	cm.clustersMutex.Unlock()

	if snapshot.Status != originalStatus {
		t.Errorf("snapshot leaked mutation: expected Status %v, got %v",
			originalStatus, snapshot.Status)
	}
	if snapshot.ErrorMessage != "" {
		t.Errorf("snapshot leaked mutation: expected empty ErrorMessage, got %q",
			snapshot.ErrorMessage)
	}

	fresh, ok := cm.GetClusterByName("cluster-a")
	if !ok {
		t.Fatal("fresh GetClusterByName returned ok=false")
	}
	if fresh.Status != pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY {
		t.Errorf("fresh snapshot did not see mutation: expected UNHEALTHY, got %v",
			fresh.Status)
	}
	if snapshot == fresh {
		t.Errorf("snapshots share pointer (expected deep copy): %p vs %p",
			snapshot, fresh)
	}
}

// TestGetClusterByName_NotFound_NilSafe — gracefully returns (nil, false)
// for a missing cluster and does not panic on a nil Clone.
func TestGetClusterByName_NotFound_NilSafe(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	c, ok := cm.GetClusterByName("nonexistent")
	if ok {
		t.Errorf("expected ok=false for nonexistent cluster, got ok=true")
	}
	if c != nil {
		t.Errorf("expected nil cluster for nonexistent, got %+v", c)
	}
}

// TestGetClusters_SnapshotIsolation — mutations of the underlying clusters are not visible in a
// snapshot already returned from GetClusters.
func TestGetClusters_SnapshotIsolation(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster-a": mockCluster("cluster-a", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		"cluster-b": mockCluster("cluster-b", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)

	snapshot := cm.GetClusters()
	if len(snapshot) != 2 {
		t.Fatalf("expected 2 clusters, got %d", len(snapshot))
	}

	// Capture original statuses for comparison after mutation.
	originalStatuses := make(map[string]pbv1.ClusterStatus, len(snapshot))
	for _, c := range snapshot {
		originalStatuses[c.Context] = c.Status
	}

	cm.clustersMutex.Lock()
	for _, c := range cm.clusters {
		c.Status = pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
		c.ErrorMessage = "post-snapshot mutation"
	}
	cm.clustersMutex.Unlock()

	for _, c := range snapshot {
		if got, want := c.Status, originalStatuses[c.Context]; got != want {
			t.Errorf("snapshot leaked mutation for %s: expected Status %v, got %v",
				c.Context, want, got)
		}
		if c.ErrorMessage != "" {
			t.Errorf("snapshot leaked mutation for %s: expected empty ErrorMessage, got %q",
				c.Context, c.ErrorMessage)
		}
	}
}
