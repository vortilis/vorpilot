// poller_pool_kick_test.go — unit tests for MetricsPollerPool.Kick(clusterID).
//
// Covers three cases:
//  1. Kick(clusterID) on a live entry forwards to that poller's Kick() (the
//     forward reaches the live poller via atomic.Pointer.Load()).
//  2. Kick on an absent entry is a no-op and NEVER Acquires (no entry created,
//     no refCount change).
//  3. Kick does not resurrect or extend a TTL-expiring poller (lastAccessTime /
//     refCount unchanged) — ttl-based lifecycle.
//
// Unit test: no build tag. Same-package, so it reads unexported entries/refCount/
// lastAccessTime directly — the whole point is to prove Kick did NOT route
// through Acquire.
package metrics

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/kubernetes"
)

func TestPoolKick_ForwardsToLivePoller(t *testing.T) {
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "cluster-A"
	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig(clusterID)
	config.BaseInterval = 10 * time.Second // no scheduled tick during the test
	config.FastInterval = 30 * time.Second

	entry, err := pool.Acquire(clusterID, clusterManager, config)
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	if err := entry.CreatePoller(); err != nil {
		t.Fatalf("CreatePoller failed: %v", err)
	}
	poller := entry.poller.Load()
	if poller == nil {
		t.Fatal("expected a live poller")
	}

	// Let the initial doPoll settle, capture baseline.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && poller.pollCount.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	baseline := poller.pollCount.Load()

	// Act
	pool.Kick(clusterID)

	// Assert: the live poller fast-polled — count rose AND interval == Fast.
	rose := false
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if poller.pollCount.Load() > baseline {
			rose = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !rose {
		t.Fatalf("Pool.Kick did not forward to the live poller (poll count still %d)", poller.pollCount.Load())
	}
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if poller.GetCurrentInterval() == config.FastInterval {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := poller.GetCurrentInterval(); got != config.FastInterval {
		t.Errorf("interval after Pool.Kick = %v, want FastInterval %v", got, config.FastInterval)
	}
}

func TestPoolKick_MissingEntryIsNoOpNeverAcquires(t *testing.T) {
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	// Snapshot: empty pool.
	pool.mu.RLock()
	before := len(pool.entries)
	pool.mu.RUnlock()
	if before != 0 {
		t.Fatalf("expected empty pool, got %d entries", before)
	}

	// Act: kick a cluster that has no entry.
	pool.Kick("ghost")

	// Assert: no panic, no entry created (Kick must NOT Acquire).
	pool.mu.RLock()
	after := len(pool.entries)
	_, ghostExists := pool.entries["ghost"]
	pool.mu.RUnlock()
	if after != 0 {
		t.Errorf("entries count changed to %d — Kick created an entry (Acquired!)", after)
	}
	if ghostExists {
		t.Error("Kick created an entry for 'ghost' — it must be a no-op, never Acquire")
	}
}

func TestPoolKick_DoesNotResurrectTTLExpiringPoller(t *testing.T) {
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "cluster-B"
	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig(clusterID)
	config.BaseInterval = 10 * time.Second
	config.FastInterval = 30 * time.Second

	entry, err := pool.Acquire(clusterID, clusterManager, config)
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	if err := entry.CreatePoller(); err != nil {
		t.Fatalf("CreatePoller failed: %v", err)
	}
	// Release → refCount 0, idle (TTL-eligible). Release bumps lastAccessTime.
	pool.Release(clusterID)

	if rc := atomic.LoadInt32(&entry.refCount); rc != 0 {
		t.Fatalf("expected refCount 0 after Release, got %d", rc)
	}
	entry.mu.RLock()
	beforeAccess := entry.lastAccessTime
	entry.mu.RUnlock()

	// Sleep a hair so any (wrong) bump would be observably newer.
	time.Sleep(10 * time.Millisecond)

	// Act
	pool.Kick(clusterID)

	// Assert: lifecycle state untouched — lastAccessTime NOT bumped, refCount 0.
	entry.mu.RLock()
	afterAccess := entry.lastAccessTime
	entry.mu.RUnlock()
	if !afterAccess.Equal(beforeAccess) {
		t.Errorf("lastAccessTime bumped by Kick (before=%v after=%v) — TTL was reset/resurrected",
			beforeAccess, afterAccess)
	}
	if rc := atomic.LoadInt32(&entry.refCount); rc != 0 {
		t.Errorf("refCount changed to %d by Kick — must stay 0 (no Acquire)", rc)
	}
}

// Covers the entry-exists-but-poller-nil branch of Pool.Kick
// (poller_pool.go): an entry is Acquired but CreatePoller() was never
// called, so entry.poller.Load() returns nil. Kick must be a clean no-op (not a
// nil-pointer panic) — the only uncovered branch of the changed Pool.Kick.
func TestPoolKick_EntryWithoutLivePollerIsNoOp(t *testing.T) {
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "cluster-no-poller"
	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig(clusterID)

	// Acquire creates the entry but does NOT create a poller (CreatePoller omitted),
	// so entry.poller is the zero atomic.Pointer → Load() == nil.
	entry, err := pool.Acquire(clusterID, clusterManager, config)
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	if entry.poller.Load() != nil {
		t.Fatal("precondition: expected nil poller before CreatePoller")
	}

	// Act + Assert: must not panic, must not create a poller.
	pool.Kick(clusterID) // panics if the nil branch is missing

	if entry.poller.Load() != nil {
		t.Error("Kick created/loaded a poller on a nil-poller entry — must be a no-op")
	}
}

// Concurrent Pool.Kick on a live entry is race-clean. Exercises
// the pool-layer path (entries-map RLock + atomic.Pointer.Load → poller.Kick)
// under -race, complementing the poller-layer race test (TestPollerKick_ConcurrentRace).
// Run with: go test -race ./internal/core/metrics/ -run TestPoolKick_ConcurrentForwardRace
func TestPoolKick_ConcurrentForwardRace(t *testing.T) {
	pool := NewMetricsPollerPool(nil, testLogger())
	defer func() { _ = pool.Stop() }()

	clusterID := "cluster-race"
	clusterManager := &kubernetes.ClusterManager{}
	config := DefaultPollerConfig(clusterID)
	config.BaseInterval = 10 * time.Second // no scheduled tick during the test

	entry, err := pool.Acquire(clusterID, clusterManager, config)
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	if err := entry.CreatePoller(); err != nil {
		t.Fatalf("CreatePoller failed: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				pool.Kick(clusterID)
			}
		}()
	}
	wg.Wait()

	// No data race under -race; the live poller is still healthy.
	poller := entry.poller.Load()
	if poller == nil {
		t.Fatal("poller disappeared during concurrent Pool.Kick")
	}
	if poller.GetStatus() != PollerStatusRunning {
		t.Errorf("poller status = %v, want Running after concurrent Pool.Kick", poller.GetStatus())
	}
}
