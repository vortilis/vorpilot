// cluster_stop_test.go covers ClusterManager.Stop() pass-drain semantics:
// blocks-until-drain, no-op-when-never-started, and abandonment preservation.
package kubernetes

import (
	"context"
	"testing"
	"time"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// Stop() blocks until the in-flight pass drains (synchronization-derived).
func TestClusterManager_StopBlocksUntilPassDrains(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{
		"c1": mockCluster("c1", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
	})

	// Gate the worker so the pass is in-flight when we call Stop().
	workerEntered := make(chan struct{})
	releaseWorker := make(chan struct{})
	cm.validateClusterFn = func(ctx context.Context, _ string) error {
		close(workerEntered)
		<-releaseWorker // hold the pass open until the test releases it
		return nil
	}

	// Register + run a pass exactly as startHealthValidator would.
	go cm.validateAllClusters(context.Background(), 1, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
	<-workerEntered // pass is now registered on validationPassWG (Add(1) ran)

	// Mark started so Stop() proceeds past the !wasStarted early-return.
	cm.clustersMutex.Lock()
	cm.started = true
	cm.clustersMutex.Unlock()
	// Provide closed done-channels so Stop()'s existing waits don't block.
	close(cm.healthValidatorDone)
	close(cm.fileWatcherDone)

	stopReturned := make(chan struct{})
	go func() { _ = cm.Stop(); close(stopReturned) }()

	// Stop() must still be blocked on validationPassWG.Wait() — worker held.
	select {
	case <-stopReturned:
		t.Fatal("Stop() returned before the in-flight pass drained")
	case <-time.After(100 * time.Millisecond):
		// expected: still blocked
	}

	close(releaseWorker) // let the worker finish → Done() → Wait() unblocks

	select {
	case <-stopReturned: // expected
	case <-time.After(2 * time.Second):
		t.Fatal("Stop() did not return after the pass drained")
	}
}

// Stop() is a no-op drain on a never-started / no-pass CM.
func TestClusterManager_StopNoOpDrainWhenNeverStarted(t *testing.T) {
	cm := createTestClusterManager(t, make(map[string]*Cluster))
	// started == false (zero value); no validation pass ever ran.
	done := make(chan struct{})
	go func() { _ = cm.Stop(); close(done) }()
	select {
	case <-done: // expected: returns immediately via the !wasStarted early-return;
		// even if reached, validationPassWG.Wait() is a no-op at count 0.
	case <-time.After(time.Second):
		t.Fatal("Stop() blocked on a never-started CM — drain must be a no-op")
	}
}

// The drain does not break abandonment / validatingNow release,
// and the WaitGroup is balanced after an abandoned pass.
func TestClusterManager_StopPreservesAbandonmentAndGate(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{
		"c1": mockCluster("c1", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
	})
	cm.managerConfig.ValidationHardTimeout = 50 * time.Millisecond
	cm.managerConfig.ValidationTimeout = 10 * time.Second

	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	cm.validateClusterFn = func(ctx context.Context, _ string) error {
		select {
		case <-block:
		case <-ctx.Done():
		}
		return nil
	}

	if !cm.validatingNow.CompareAndSwap(false, true) {
		t.Fatal("gate must be free initially")
	}
	passDone := make(chan struct{})
	go func() {
		cm.validateAllClusters(context.Background(), 1, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
		cm.validatingNow.Store(false)
		close(passDone)
	}()

	select {
	case <-passDone: // hard-timeout abandoned the in-flight worker, coordinator returned
	case <-time.After(2 * time.Second):
		t.Fatal("validateAllClusters did not return after hard-timeout — abandonment regressed")
	}

	// Gate released unconditionally despite abandonment.
	if !cm.validatingNow.CompareAndSwap(false, true) {
		t.Fatal("validatingNow gate not released after hard-timeout abandonment")
	}
	cm.validatingNow.Store(false)

	// WaitGroup balanced: coordinator's defer Done() ran on the abandonment exit,
	// so a subsequent Wait() (what Stop() does) returns promptly.
	wgDrained := make(chan struct{})
	go func() { cm.validationPassWG.Wait(); close(wgDrained) }()
	select {
	case <-wgDrained: // expected
	case <-time.After(time.Second):
		t.Fatal("validationPassWG not balanced after abandoned pass — Stop() would wedge")
	}
}
