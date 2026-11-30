// poller_kick_test.go — unit tests for MetricsPoller.Kick().
//
// Covers four cases:
//  1. Kick() triggers a prompt extra doPoll and resets the ticker to FastInterval.
//  2. A second Kick() while one is pending does not block and coalesces (buffer 1).
//  3. Many concurrent Kick() calls are race-clean (-race).
//  4. Stop() immediately after Kick() terminates the loop cleanly; a post-Stop
//     Kick() neither blocks nor panics (goroutine termination).
//
// Unit test: NO //go:build integration tag, NO OIDC import. Drives a real
// MetricsPoller via the existing pool harness (Acquire + CreatePoller) with an
// empty ClusterManager mock — doPoll errors early on GetMetricsClient (cluster
// not found) but still increments pollCount, which is the observable for "a poll
// ran". The kick case sets the interval to FastInterval unconditionally, so the
// interval assertion holds regardless of poll outcome.
package metrics

import (
	"sync"
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/kubernetes"
)

// kickTestPoller builds a started *MetricsPoller through the pool harness with a
// large BaseInterval (so no scheduled tick fires during the test window) and a
// distinct FastInterval. Returns the poller plus a cleanup func.
func kickTestPoller(t *testing.T, baseInterval, fastInterval time.Duration) (*MetricsPoller, func()) {
	t.Helper()

	pool := NewMetricsPollerPool(nil, testLogger())
	clusterID := "kick-cluster"
	clusterManager := &kubernetes.ClusterManager{} // empty mock — GetMetricsClient errors cleanly
	config := DefaultPollerConfig(clusterID)
	config.BaseInterval = baseInterval
	config.FastInterval = fastInterval

	entry, err := pool.Acquire(clusterID, clusterManager, config)
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	if err := entry.CreatePoller(); err != nil {
		t.Fatalf("CreatePoller failed: %v", err)
	}

	poller := entry.poller.Load()
	if poller == nil {
		t.Fatal("expected a live poller after CreatePoller")
	}

	cleanup := func() { _ = pool.Stop() }
	return poller, cleanup
}

func pollCount(p *MetricsPoller) uint64 {
	return p.pollCount.Load()
}

// waitForPollAbove polls (with timeout) until the poll count exceeds baseline.
func waitForPollAbove(t *testing.T, p *MetricsPoller, baseline uint64, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if pollCount(p) > baseline {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

func TestPollerKick_ImmediatePollAndResetToFast(t *testing.T) {
	// BaseInterval large so the scheduled tick never fires during the test;
	// the extra poll can only come from the kick.
	poller, cleanup := kickTestPoller(t, 10*time.Second, 30*time.Second)
	defer cleanup()

	// Let the initial doPoll (run unconditionally at loop start) settle.
	if !waitForPollAbove(t, poller, 0, time.Second) {
		t.Fatal("initial doPoll did not run")
	}
	baseline := pollCount(poller)

	// Act
	poller.Kick()

	// Assert: an extra doPoll ran beyond the baseline...
	if !waitForPollAbove(t, poller, baseline, time.Second) {
		t.Fatalf("Kick did not trigger an extra poll (count still %d)", pollCount(poller))
	}
	// ...and the interval reset to FastInterval.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if poller.GetCurrentInterval() == poller.config.FastInterval {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := poller.GetCurrentInterval(); got != poller.config.FastInterval {
		t.Errorf("interval after Kick = %v, want FastInterval %v", got, poller.config.FastInterval)
	}
}

func TestPollerKick_NonBlockingCoalesceOnFullBuffer(t *testing.T) {
	poller, cleanup := kickTestPoller(t, 10*time.Second, 30*time.Second)
	defer cleanup()

	// Act: two (or more) Kicks back-to-back must not block even if the buffer
	// is full and the loop has not drained it yet.
	done := make(chan struct{})
	go func() {
		for i := 0; i < 5; i++ {
			poller.Kick()
		}
		close(done)
	}()

	select {
	case <-done:
		// ok — none of the calls blocked
	case <-time.After(time.Second):
		t.Fatal("Kick() blocked — coalescing on the size-1 buffer failed")
	}
}

func TestPollerKick_ConcurrentRace(t *testing.T) {
	// Run with: go test -race ./internal/core/metrics/ -run TestPollerKick_ConcurrentRace
	poller, cleanup := kickTestPoller(t, 10*time.Second, 30*time.Second)
	defer cleanup()

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				poller.Kick()
			}
		}()
	}
	wg.Wait()

	// No data race reported by -race; the poller is still healthy. cleanup()
	// (pool.Stop → poller.Stop) must return cleanly below.
	if poller.GetStatus() != PollerStatusRunning {
		t.Errorf("poller status = %v, want Running after concurrent kicks", poller.GetStatus())
	}
}

func TestPollerKick_StopAfterKickDrains(t *testing.T) {
	poller, cleanup := kickTestPoller(t, 10*time.Second, 30*time.Second)

	// Act: kick immediately followed by Stop.
	poller.Kick()

	stopped := make(chan struct{})
	go func() {
		poller.Stop() // stopCh/ctx.Done win the select; Stop waits on stoppedCh
		close(stopped)
	}()

	select {
	case <-stopped:
		// Stop returned — the pollingLoop goroutine exited (no leak).
	case <-time.After(2 * time.Second):
		t.Fatal("Stop() did not return after Kick() — possible blocked send / goroutine leak")
	}

	// A post-Stop Kick must neither block nor panic (set-once buffer, abandoned).
	postKick := make(chan struct{})
	go func() {
		poller.Kick()
		close(postKick)
	}()
	select {
	case <-postKick:
		// ok
	case <-time.After(time.Second):
		t.Fatal("post-Stop Kick() blocked")
	}

	cleanup() // pool.Stop is idempotent on an already-stopped poller
}

// Kick resets the cadence to FastInterval even when the poller is
// currently on the SLOW cadence (the resume scenario: a soft-held poller has
// drifted to SlowInterval=120s and must snap back to Fast on resume, not crawl).
// Strengthens TestPollerKick_ImmediatePollAndResetToFast by starting from a
// non-Fast interval so the reset is observable as a transition, not a no-change.
func TestPollerKick_ResetsToFastFromSlowCadence(t *testing.T) {
	poller, cleanup := kickTestPoller(t, 10*time.Second, 30*time.Second)
	defer cleanup()

	// Let the initial doPoll settle.
	if !waitForPollAbove(t, poller, 0, time.Second) {
		t.Fatal("initial doPoll did not run")
	}

	// Simulate a poller that has drifted to the SLOW cadence (soft-held cluster).
	poller.currentInterval.Store(int64(poller.config.SlowInterval))
	if got := poller.GetCurrentInterval(); got != poller.config.SlowInterval {
		t.Fatalf("precondition: interval = %v, want SlowInterval %v", got, poller.config.SlowInterval)
	}

	baseline := pollCount(poller)

	// Act
	poller.Kick()

	// Assert: an extra poll ran AND the cadence snapped from Slow to Fast.
	if !waitForPollAbove(t, poller, baseline, time.Second) {
		t.Fatalf("Kick did not trigger an extra poll from slow cadence (count still %d)", pollCount(poller))
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if poller.GetCurrentInterval() == poller.config.FastInterval {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := poller.GetCurrentInterval(); got != poller.config.FastInterval {
		t.Errorf("interval after Kick from slow = %v, want FastInterval %v", got, poller.config.FastInterval)
	}
}
