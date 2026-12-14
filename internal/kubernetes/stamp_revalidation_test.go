// stamp_revalidation_test.go covers the re-check of data-path auth marks on a
// replica without the health validator: nothing is scheduled unless enabled or
// where the validator runs; an UNHEALTHY mark is re-checked until a background
// health check passes, a NeedsAuth hold until the silent re-check does; every
// UNHEALTHY write schedules, a key without a context does not; a verdict of a
// check a validator epoch superseded is dropped; a starting validator takes
// the set over, a stopping one hands over the clusters it leaves held; a
// removed context leaves the set; the loop ends with an empty set and for good
// with Stop (the package goleak gate catches a loop left running).
package kubernetes

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// newRecheckTestManager is a manager whose re-check is enabled, with a short
// interval and a validation seam that fails until ok is set.
func newRecheckTestManager(t *testing.T, ok *atomic.Bool, checks *atomic.Int64) *ClusterManager {
	t.Helper()
	cm := createTestClusterManager(t, map[string]*Cluster{
		"c": mockCluster("c", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	})
	cm.managerConfig.ValidationInterval = 20 * time.Millisecond
	cm.validateClusterFn = func(context.Context, string) error {
		checks.Add(1)
		if ok.Load() {
			return nil
		}
		return errors.New("credentials rejected")
	}
	cm.reachabilityDialFn = func(string, string, time.Duration) (net.Conn, error) {
		return nil, errors.New("unreachable")
	}
	cm.EnableAuthMarkRecheck()
	t.Cleanup(func() { _ = cm.Stop() })
	return cm
}

func (r *stampRevalidator) state() (pending int, running bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pending), r.running
}

func TestAuthMarkRecheck_OnlyWhereEnabledAndNoValidatorRuns(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{
		"c": mockCluster("c", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	})
	t.Cleanup(func() { _ = cm.Stop() })
	cm.RecordProbeResult("c", errors.New("credentials rejected"))
	pending, running := cm.stampRevalidation.state()
	assert.Zero(t, pending, "not enabled: the core starts its own validator")
	assert.False(t, running)

	cm.EnableAuthMarkRecheck()
	cm.validatorRunning.Store(true)
	cm.RecordProbeResult("c", errors.New("credentials rejected"))
	cm.OnAuthFailure("c", true, false)
	pending, _ = cm.stampRevalidation.state()
	assert.Zero(t, pending, "the validator re-checks every cluster itself")
}

func TestAuthMarkRecheck_UnhealthyMarkClearsOnceTheCheckPasses(t *testing.T) {
	var ok atomic.Bool
	var checks atomic.Int64
	cm := newRecheckTestManager(t, &ok, &checks)

	cm.RecordProbeResult("c", errors.New("credentials rejected"))
	require.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, cm.clusterStatus("c"))
	require.Eventually(t, func() bool { return checks.Load() >= 2 }, 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, cm.clusterStatus("c"), "a failed check keeps the mark")

	ok.Store(true)
	require.Eventually(t, func() bool {
		return cm.clusterStatus("c") == pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY
	}, 5*time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool {
		pending, running := cm.stampRevalidation.state()
		return pending == 0 && !running
	}, 5*time.Second, 5*time.Millisecond, "the loop ends with an empty set")
	settled := checks.Load()
	time.Sleep(60 * time.Millisecond)
	assert.Equal(t, settled, checks.Load(), "no checks without a mark")
}

func TestAuthMarkRecheck_NeedsAuthEndsWithTheSilentRecheck(t *testing.T) {
	var ok atomic.Bool
	var checks atomic.Int64
	cm := newRecheckTestManager(t, &ok, &checks)

	cm.OnAuthFailure("c", true, false)
	require.True(t, cm.IsNeedsAuth("c"))
	require.Eventually(t, func() bool { return checks.Load() >= 1 }, 5*time.Second, 5*time.Millisecond)
	assert.True(t, cm.IsNeedsAuth("c"), "a failed silent re-check keeps the hold")

	ok.Store(true)
	require.Eventually(t, func() bool { return !cm.IsNeedsAuth("c") }, 5*time.Second, 5*time.Millisecond)
	assert.False(t, cm.IsBackgroundPaused("c"), "port-forward and discovery may retry again")
}

// suspendPool is a concurrency-safe InformerPoolInterface whose soft-hold the
// test sets directly — as the informer relist backstop does, without the auth
// owner — and whose ResumeCluster lifts it, as the real pool's does.
type suspendPool struct {
	mu        sync.Mutex
	suspended map[string]bool
	resumed   int
}

func (p *suspendPool) InvalidateCluster(string) error { return nil }
func (p *suspendPool) SuspendCluster(string) error    { return nil }

func (p *suspendPool) ResumeCluster(clusterID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.suspended, clusterID)
	p.resumed++
}

func (p *suspendPool) IsSuspended(clusterID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.suspended[clusterID]
}

func TestAuthMarkRecheck_SoftHeldInformersResumeWithoutTheOwner(t *testing.T) {
	var ok atomic.Bool
	var checks atomic.Int64
	cm := newRecheckTestManager(t, &ok, &checks)
	pool := &suspendPool{suspended: map[string]bool{"c": true}}
	cm.informerPool = pool

	cm.RecordProbeResult("c", NewSignInExpiredError()) // the relist backstop: UNHEALTHY + suspended, owner OK
	require.False(t, cm.IsNeedsAuth("c"))
	require.Eventually(t, func() bool { return checks.Load() >= 1 }, 5*time.Second, 5*time.Millisecond)
	assert.True(t, pool.IsSuspended("c"), "a failed silent re-check keeps the informers held")

	ok.Store(true)
	require.Eventually(t, func() bool { return !pool.IsSuspended("c") }, 5*time.Second, 5*time.Millisecond,
		"the informers resume")
	require.Eventually(t, func() bool {
		return cm.clusterStatus("c") == pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY
	}, 5*time.Second, 5*time.Millisecond)
}

func TestAuthMarkRecheck_StartingValidatorTakesTheSetOver(t *testing.T) {
	var ok atomic.Bool
	var checks atomic.Int64
	cm := newRecheckTestManager(t, &ok, &checks)

	cm.RecordProbeResult("c", errors.New("credentials rejected"))
	require.Eventually(t, func() bool { return checks.Load() >= 1 }, 5*time.Second, 5*time.Millisecond)
	require.NoError(t, cm.Start(context.Background())) // this replica becomes the leader
	require.Eventually(t, func() bool {
		pending, running := cm.stampRevalidation.state()
		return pending == 0 && !running
	}, 5*time.Second, 5*time.Millisecond, "the validator owns every cluster now")
	cm.RecordProbeResult("c", errors.New("credentials rejected"))
	pending, _ := cm.stampRevalidation.state()
	assert.Zero(t, pending, "nothing is scheduled while it runs")
}

// A cluster marked again while its check runs stays in the set.
func TestAuthMarkRecheck_RemarkDuringTheCheckIsKept(t *testing.T) {
	r := &stampRevalidator{pending: map[string]uint64{"c": 1}, gen: 1}
	var validatorRunning atomic.Bool
	round := r.snapshot(&validatorRunning)
	r.mu.Lock()
	r.gen++
	r.pending["c"] = r.gen // scheduleStampRevalidation during the check
	r.mu.Unlock()
	r.remove("c", round["c"])
	pending, _ := r.state()
	assert.Equal(t, 1, pending, "the newer mark is not removed")

	validatorRunning.Store(true)
	assert.Nil(t, r.snapshot(&validatorRunning))
	pending, _ = r.state()
	assert.Zero(t, pending, "a running validator drops the set")
}

// A verdict reached while a validator epoch began here (validationGen moved) is
// that epoch's to write: the re-check writes nothing, lifts nothing and keeps
// the cluster in the set.
func TestAuthMarkRecheck_VerdictOfASupersededCheckIsDropped(t *testing.T) {
	for name, mark := range map[string]func(*ClusterManager){
		"unhealthy": func(cm *ClusterManager) { cm.RecordProbeResult("c", errors.New("credentials rejected")) },
		"held":      func(cm *ClusterManager) { cm.OnAuthFailure("c", true, false) },
	} {
		t.Run(name, func(t *testing.T) {
			var ok atomic.Bool
			var checks atomic.Int64
			cm := newRecheckTestManager(t, &ok, &checks)
			cm.managerConfig.ValidationInterval = time.Hour // the loop stays out of the way
			mark(cm)
			status, held := cm.clusterStatus("c"), cm.stampHeld("c")
			require.True(t, held || status == pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY)
			cm.validateClusterFn = func(context.Context, string) error {
				cm.validationGen.Add(1) // a validator pass began while the check ran
				return nil
			}

			assert.False(t, cm.revalidateStamp(context.Background(), "c"), "the cluster stays in the set")
			assert.Equal(t, status, cm.clusterStatus("c"), "the check's verdict is not written")
			assert.Equal(t, held, cm.stampHeld("c"), "nor is the hold lifted")
		})
	}
}

// Every UNHEALTHY write schedules the re-check, not only the data path's
// RecordProbeResult: a verdict landing after the validator stopped too.
func TestAuthMarkRecheck_AnyUnhealthyWriteIsScheduled(t *testing.T) {
	var ok atomic.Bool
	var checks atomic.Int64
	cm := newRecheckTestManager(t, &ok, &checks)
	cm.managerConfig.ValidationInterval = time.Hour

	cm.processValidationResult("c", errors.New("credentials rejected"), true)
	require.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, cm.clusterStatus("c"))
	pending, running := cm.stampRevalidation.state()
	assert.Equal(t, 1, pending)
	assert.True(t, running)
}

func TestAuthMarkRecheck_KeyWithoutAContextIsIgnored(t *testing.T) {
	var ok atomic.Bool
	var checks atomic.Int64
	cm := newRecheckTestManager(t, &ok, &checks)

	cm.scheduleStampRevalidation("ghost")
	pending, running := cm.stampRevalidation.state()
	assert.Zero(t, pending)
	assert.False(t, running)
}

func TestAuthMarkRecheck_StoppingValidatorHandsOverHeldClusters(t *testing.T) {
	var ok atomic.Bool
	var checks atomic.Int64
	cm := newRecheckTestManager(t, &ok, &checks)
	cm.managerConfig.ValidationInterval = time.Hour // the validator's own passes stay out of the way

	epoch, end := context.WithCancel(context.Background())
	require.NoError(t, cm.Start(epoch))
	require.Eventually(t, cm.validatorRunning.Load, 5*time.Second, time.Millisecond)
	cm.OnAuthFailure("c", true, false)
	pending, _ := cm.stampRevalidation.state()
	require.Zero(t, pending, "held while the validator runs: its job")

	cm.clustersMutex.RLock()
	done := cm.healthValidatorDone
	cm.clustersMutex.RUnlock()
	end()
	<-done
	pending, _ = cm.stampRevalidation.state()
	assert.Equal(t, 1, pending, "the former leader's held cluster joins the re-check")
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN, cm.clusterStatus("c"), "its status was reset")
	assert.True(t, cm.IsNeedsAuth("c"), "its pause was not")
	// The re-check itself is TestAuthMarkRecheck_NeedsAuthEndsWithTheSilentRecheck;
	// this loop runs at the hour-long interval, and Stop ends it.
	require.NoError(t, cm.Stop())
}

func TestAuthMarkRecheck_RemovedContextLeavesTheSet(t *testing.T) {
	var ok atomic.Bool
	var checks atomic.Int64
	cm := newRecheckTestManager(t, &ok, &checks)

	cm.RecordProbeResult("c", errors.New("credentials rejected"))
	cm.clustersMutex.Lock()
	delete(cm.clusters, "c")
	cm.clustersMutex.Unlock()
	require.Eventually(t, func() bool {
		pending, running := cm.stampRevalidation.state()
		return pending == 0 && !running
	}, 5*time.Second, 5*time.Millisecond)
}

func TestAuthMarkRecheck_StopIsFinal(t *testing.T) {
	var ok atomic.Bool
	var checks atomic.Int64
	cm := newRecheckTestManager(t, &ok, &checks)

	cm.RecordProbeResult("c", errors.New("credentials rejected"))
	require.Eventually(t, func() bool { return checks.Load() >= 1 }, 5*time.Second, 5*time.Millisecond)
	require.NoError(t, cm.Stop())
	_, running := cm.stampRevalidation.state()
	assert.False(t, running)

	cm.OnAuthFailure("c", true, false)
	pending, running := cm.stampRevalidation.state()
	assert.Zero(t, pending, "nothing is scheduled after Stop")
	assert.False(t, running)
}
