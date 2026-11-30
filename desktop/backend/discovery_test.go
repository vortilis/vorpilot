// discovery_test.go — regression test for the stale-Stop race.
//
// TestRapidStopWatchCyclesNoEventDrop simulates the production scenario that
// originally motivated the fix: the 60s watchdog fires, JS issues
// Stop(old) and Watch(new) in unordered Wails IPC, and on the legacy
// shared-key registry one of the two calls would race-cancel the OTHER
// subscription's context (because both shared the same composite key like
// "discovery:{clusterId}").
//
// Each subscription owns a fresh UUID subId. Stop targets
// strictly the matching info entry; the new subscription is registered
// under its own ID — they cannot collide by construction. The test runs
// 100 iterations of randomised Stop/Watch ordering against the registry
// and asserts:
//   - the new subscription remains registered after each cycle
//   - the new subscription's cancel function was NEVER invoked by the
//     old-sub Stop
//
// We exercise this at the registry level (not via WatchApiDiscovery itself)
// because the gRPC streaming client is an external dependency. The race
// the test guards against lives in the registry semantics, so registry-
// level coverage is the load-bearing assertion.
package backend

import (
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
)

func TestRapidStopWatchCyclesNoEventDrop(t *testing.T) {
	r := newSubscriptionRegistry()
	const iterations = 100

	// Seed deterministic but varied stop/watch ordering across runs.
	rng := rand.New(rand.NewSource(0x416))

	// Bootstrap an "old" subscription that the loop will repeatedly replace.
	var oldCancelCount atomic.Int64
	oldSubID := fmt.Sprintf("sub-bootstrap")
	if err := r.Register(oldSubID, "client-1", "discovery", func() { oldCancelCount.Add(1) }, make(chan struct{})); err != nil {
		t.Fatalf("bootstrap Register failed: %v", err)
	}

	for i := 0; i < iterations; i++ {
		newSubID := fmt.Sprintf("sub-%d", i)
		var newCancelFlag atomic.Bool
		var prevOldCount = oldCancelCount.Load()

		// Race the Stop(old) and Register(new) — the unordered Wails IPC the
		// production scenario reproduced.
		var wg sync.WaitGroup
		wg.Add(2)
		if rng.Intn(2) == 0 {
			go func() { defer wg.Done(); r.CancelBySubID(oldSubID) }()
			go func() {
				defer wg.Done()
				if err := r.Register(newSubID, "client-1", "discovery",
					func() { newCancelFlag.Store(true) }, make(chan struct{})); err != nil {
					t.Errorf("iter %d: Register failed: %v", i, err)
				}
			}()
		} else {
			go func() {
				defer wg.Done()
				if err := r.Register(newSubID, "client-1", "discovery",
					func() { newCancelFlag.Store(true) }, make(chan struct{})); err != nil {
					t.Errorf("iter %d: Register failed: %v", i, err)
				}
			}()
			go func() { defer wg.Done(); r.CancelBySubID(oldSubID) }()
		}
		wg.Wait()

		// Stop+Register completed.
		// Invariant 1: new sub is alive and registered.
		r.mu.Lock()
		_, present := r.subs[newSubID]
		r.mu.Unlock()
		if !present {
			t.Fatalf("iter %d: new subscription %s not present in registry after race", i, newSubID)
		}

		// Invariant 2: new sub's cancel was NOT invoked by the old-sub Stop.
		if newCancelFlag.Load() {
			t.Fatalf("iter %d: new subscription %s cancelled by old-sub Stop — the stale-Stop regression", i, newSubID)
		}

		// Invariant 3: exactly one CancelBySubID call landed against the old
		// sub on the first iteration; subsequent iterations have already
		// removed it, so CancelBySubID is a no-op (oldCancelCount must not
		// double-fire). NB: monotonic — the bootstrap cancel happens once.
		if i == 0 {
			if oldCancelCount.Load()-prevOldCount != 1 {
				t.Fatalf("iter 0: expected exactly 1 old-sub cancel, got %d", oldCancelCount.Load()-prevOldCount)
			}
		} else {
			// CancelBySubID on a removed sub is a silent no-op (covered by
			// subscription_registry_test.go::TestCancelBySubID_NoOpOnMissing).
			if oldCancelCount.Load()-prevOldCount != 0 {
				t.Fatalf("iter %d: unexpected extra old-sub cancel", i)
			}
		}

		// Cleanup: simulate the goroutine exit defer chain for the new sub —
		// RemoveOnExit drops the map entry so the next iteration's Stop hits
		// the no-op path. We DO NOT cancel the new sub here; that would
		// invalidate Invariant 2.
		r.RemoveOnExit(newSubID)
		oldSubID = newSubID // The new sub is now the "old" for the next iter.
	}
}
