// cluster_auth_detect_resume_test.go — unit coverage for ResumeOnSilentSuccess, the
// RECOVERY twin of SoftHoldOnSignInExpired (the early-detect path). A background
// exec re-mint that SILENTLY succeeds (e.g. the user completes the auto-popped sign-in
// browser with no explicit ProbeCluster) must resume + green a cluster the early-detect
// timer soft-held — otherwise the early soft-hold sticks red.
// The call is idempotent and nil-safe but NOT unconditional: the owner
// flip (OnSuccess) always runs, while the visible projection (ResumeCluster plus the
// status write) runs only when a HOLD was in effect on entry — silent success may
// RESTORE a status an auth-hold took away, never ESTABLISH one.
//
// "A hold was in effect" is TWO predicates, `wasNeedsAuth || wasSuspended`, NOT the auth
// owner alone: the informer relist backstop suspends a cluster without
// ever calling OnAuthFailure, so an owner-only gate would strand it. Do not narrow this
// description — or the gate — back to the owner;
// TestResumeOnSilentSuccess_PoolSuspendedNoOwner_StillResumes is the term's guard.
package kubernetes

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// resumeTrackPool stubs InformerPoolInterface (InvalidateCluster / ResumeCluster /
// SuspendCluster / IsSuspended) and records ResumeCluster + SuspendCluster calls per
// cluster.
type resumeTrackPool struct {
	resumeCalls  map[string]int
	suspendCalls map[string]int
	// suspendedSet is the pool-side soft-hold flag the gate reads via
	// InformerPoolInterface.IsSuspended. A test stages "held by the informer relist
	// backstop" by setting it DIRECTLY, without calling SuspendCluster — which is exactly
	// what that seam does to the auth owner: nothing (pool_informer.go never calls
	// OnAuthFailure). That asymmetry is what this stub has to reproduce.
	suspendedSet map[string]bool
}

func (p *resumeTrackPool) InvalidateCluster(clusterName string) error { return nil }

// ResumeCluster counts the call AND clears the soft-hold flag, because the real
// InformerPool.ResumeCluster does exactly that (informer/pool.go: delete(p.suspended, …)).
// The fidelity is load-bearing: without it a stub would report IsSuspended==true forever
// and no test could observe that the gate CLOSES again once the hold is lifted
// (TestResumeOnSilentSuccess_SuspendHoldLiftedThenSilentSuccess_NoSecondGreen).
func (p *resumeTrackPool) ResumeCluster(clusterName string) {
	if p.resumeCalls == nil {
		p.resumeCalls = map[string]int{}
	}
	p.resumeCalls[clusterName]++
	delete(p.suspendedSet, clusterName)
}
func (p *resumeTrackPool) SuspendCluster(clusterName string) error {
	if p.suspendCalls == nil {
		p.suspendCalls = map[string]int{}
	}
	p.suspendCalls[clusterName]++
	return nil
}

func (p *resumeTrackPool) IsSuspended(clusterName string) bool {
	return p.suspendedSet[clusterName]
}

// markSuspended stages the soft-hold WITHOUT touching the auth owner.
func (p *resumeTrackPool) markSuspended(clusterName string) {
	if p.suspendedSet == nil {
		p.suspendedSet = map[string]bool{}
	}
	p.suspendedSet[clusterName] = true
}

// TestResumeOnSilentSuccess_ResumesAndGreens proves the recovery twin un-does an early
// soft-hold: after SoftHoldOnSignInExpired reds the cluster, a silent-success
// ResumeOnSilentSuccess calls ResumeCluster and flips the status back to HEALTHY with
// the NEEDS_AUTH reason cleared — without an explicit ProbeCluster.
func TestResumeOnSilentSuccess_ResumesAndGreens(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	pool := &resumeTrackPool{}
	cm.informerPool = pool

	// Early detector soft-held it (red + NEEDS_AUTH).
	cm.SoftHoldOnSignInExpired("cluster1")

	// Silent re-mint success recovers it (no ProbeCluster click).
	cm.ResumeOnSilentSuccess("cluster1")

	if pool.resumeCalls["cluster1"] != 1 {
		t.Fatalf("ResumeCluster calls = %d, want 1", pool.resumeCalls["cluster1"])
	}

	cm.clustersMutex.RLock()
	status := cm.clusters["cluster1"].Status
	reason := cm.clusters["cluster1"].Reason
	cm.clustersMutex.RUnlock()

	if status != pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
		t.Fatalf("status after recovery = %v, want HEALTHY", status)
	}
	if reason != pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED {
		t.Fatalf("reason after recovery = %v, want UNSPECIFIED (cleared)", reason)
	}
}

// TestResumeOnSilentSuccess_HealthyClusterNoHarm proves a silent refresh on a cluster
// that was never soft-held leaves it HEALTHY. It passes because the
// projection is SKIPPED (owner was not NeedsAuth), not executed as a benign no-op. The
// resume-counter assertion is what distinguishes those two worlds — without it, a
// regression that re-opened the gate would leave this test, and the whole file, green.
func TestResumeOnSilentSuccess_HealthyClusterNoHarm(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	pool := &resumeTrackPool{}
	cm.informerPool = pool

	cm.ResumeOnSilentSuccess("cluster1")

	assert.Equal(t, 0, pool.resumeCalls["cluster1"],
		"no auth-hold → projection skipped entirely, not run as a no-op")

	cm.clustersMutex.RLock()
	status := cm.clusters["cluster1"].Status
	lastCheck := cm.clusters["cluster1"].LastCheck
	cm.clustersMutex.RUnlock()

	if status != pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
		t.Fatalf("status = %v, want HEALTHY (no harm on a healthy cluster)", status)
	}
	assert.True(t, lastCheck.IsZero(), "no status write happened at all")
}

// TestResumeOnSilentSuccess_NilPoolNoOp proves nil-pool safety (server/standalone /
// embedded — no informer pool, dispatched on a goroutine post-teardown must not panic).
func TestResumeOnSilentSuccess_NilPoolNoOp(t *testing.T) {
	cm := newTestCM(t) // informerPool left nil
	cm.ResumeOnSilentSuccess("cluster1")
}

// TestSilentReval_NoPluginLaunch_OnDisallowedAndSuccess pins the storm-safety
// contract in the two halves each surface can genuinely observe (the resumeTrackPool
// has no launch counter, and validateClusterFn stubs out the exec path):
//
//	(1) RESUME contract — success→1 resume, disallowed→0 resume (no false-green),
//	(2) BROWSERLESS contract — gateForIntent(ExecIntentBackground) is interactive=false
//	    for every exec class (the M-7 seam; this is the no-browser proof, NOT a
//	    phantom launch counter on the silent-reval path).
func TestSilentReval_NoPluginLaunch_OnDisallowedAndSuccess(t *testing.T) {
	t.Run("success path resumes (resume contract)", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		}
		cm := createTestClusterManager(t, clusters)
		pool := &resumeTrackPool{}
		cm.informerPool = pool
		cm.SoftHoldOnSignInExpired("cluster1")                                    // red + NEEDS_AUTH
		cm.validateClusterFn = func(context.Context, string) error { return nil } // valid token

		cm.silentRevalidateNeedsAuth("cluster1") // call the helper directly (synchronous)

		assert.Equal(t, 1, pool.resumeCalls["cluster1"], "success → ResumeCluster once")
	})

	t.Run("disallowed path no resume (no false-green)", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		}
		cm := createTestClusterManager(t, clusters)
		pool := &resumeTrackPool{}
		cm.informerPool = pool
		cm.SoftHoldOnSignInExpired("cluster1")
		cm.validateClusterFn = func(context.Context, string) error { return NewSignInExpiredError() }

		cm.silentRevalidateNeedsAuth("cluster1")

		assert.Equal(t, 0, pool.resumeCalls["cluster1"], "disallowed → no resume, stays NEEDS_AUTH")
	})

	// Owner-change race (augmented coverage): ServerVersion SUCCEEDS but a
	// concurrent ProbeCluster click already greened the cluster mid-dial, so the
	// owner is no longer NeedsAuth. The helper's IsNeedsAuth re-check (the owner-change
	// guard, mirrors the worker's :359) must short-circuit BEFORE ResumeOnSilentSuccess
	// — no spurious resume/RecordProbeResult on an already-OK cluster. Exercises the
	// previously-uncovered guarded-return branch (cluster_reachability.go:155-157).
	t.Run("success but owner already cleared (owner-change race) no resume", func(t *testing.T) {
		clusters := map[string]*Cluster{
			"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		}
		cm := createTestClusterManager(t, clusters)
		pool := &resumeTrackPool{}
		cm.informerPool = pool
		// NOT soft-held → cluster is HEALTHY / owner authOK (IsNeedsAuth == false),
		// simulating the concurrent click that greened it before the goroutine acted.
		cm.validateClusterFn = func(context.Context, string) error { return nil } // valid token

		cm.silentRevalidateNeedsAuth("cluster1")

		assert.False(t, cm.IsNeedsAuth("cluster1"), "precondition: owner already cleared")
		assert.Equal(t, 0, pool.resumeCalls["cluster1"],
			"already-green cluster → the owner re-check short-circuits, no spurious resume")
	})

	// Browserless-by-construction: the silent reval's production exec path is
	// ExecIntentBackground, which the gate maps to interactive=false for ALL
	// classes — exactly the no-browser guarantee. Mirrors the existing
	// TestHealthValidation_UsesBackgroundIntent (cluster_health_test.go:1031).
	t.Run("ExecIntentBackground is non-interactive for all classes (browserless)", func(t *testing.T) {
		cm := newBypassTestCM(t) // carries a real engine (gateForIntent reads InCooldown)
		for name, exec := range map[string]*clientcmdapi.ExecConfig{
			"silent":            silentExecProvider(),
			"likelyinteractive": interactiveExecProvider(),
			"unknown":           unknownExecProvider(),
		} {
			interactive := cm.gateForIntent("silentreval-"+name, exec, ExecIntentBackground).interactive
			require.False(t, interactive,
				"silent reval ExecIntentBackground must be non-interactive (no browser) for class %q", name)
		}
	})
}

// TestResumeOnSilentSuccess_OwnerNotNeedsAuth_SkipsProjection is THE core guard for
// the "silent success must not establish a status" defect. A fresh UNVERIFIED cluster with an OK auth owner (never soft-held) must not
// be touched by a silent re-mint success: a plugin exiting 0 proves only that it printed
// a token, so writing HEALTHY here would ESTABLISH a status with no API evidence. Two
// independent witnesses that RecordProbeResult never ran: the status is unchanged AND
// LastCheck is still the zero time (processValidationResult always stamps it).
func TestResumeOnSilentSuccess_OwnerNotNeedsAuth_SkipsProjection(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED),
	}
	cm := createTestClusterManager(t, clusters)
	pool := &resumeTrackPool{}
	cm.informerPool = pool

	// No soft-hold: the owner is authOK. This is the startup shape — the seam fires on
	// every successful background re-mint, not only after a hold.
	require.False(t, cm.IsNeedsAuth("cluster1"), "precondition: owner must not be NeedsAuth")

	cm.ResumeOnSilentSuccess("cluster1")

	assert.Equal(t, 0, pool.resumeCalls["cluster1"],
		"no auth-hold → no ResumeCluster (nothing was suspended)")

	cm.clustersMutex.RLock()
	status := cm.clusters["cluster1"].Status
	lastCheck := cm.clusters["cluster1"].LastCheck
	cm.clustersMutex.RUnlock()

	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, status,
		"silent success must NOT promote UNVERIFIED → HEALTHY without an API verdict")
	assert.True(t, lastCheck.IsZero(),
		"LastCheck still zero proves RecordProbeResult never ran")
}

// TestResumeOnSilentSuccess_OwnerFlipsEvenWhenProjectionSkipped proves the gate did not
// eat the un-pause. Even on the skipped-projection path OnSuccess must have run, so
// every skip-tick vector (A2–A7, B1) resumes on its next tick. This is the test that
// fails if someone "simplifies" the gate into an early return placed BEFORE OnSuccess.
//
// The discriminating assertion is the PHASE, read directly under the lock. Acquiring is
// not surfaced by IsBackgroundPaused or IsNeedsAuth — both return false for Acquiring and
// for OK alike — so those two predicates pass either way and cannot catch the early
// return. Only Acquiring→OK distinguishes "OnSuccess ran" from "OnSuccess was skipped".
func TestResumeOnSilentSuccess_OwnerFlipsEvenWhenProjectionSkipped(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED),
	}
	cm := createTestClusterManager(t, clusters)
	pool := &resumeTrackPool{}
	cm.informerPool = pool

	// Drive the owner to Acquiring (not NeedsAuth) so the projection is gated out while
	// there is still a real owner transition for OnSuccess to perform.
	cm.OnResolveStart("cluster1")
	require.Equal(t, authAcquiring, authPhaseOf(cm, "cluster1"),
		"precondition: Acquiring, not NeedsAuth — a real transition for OnSuccess to make")

	cm.ResumeOnSilentSuccess("cluster1")

	assert.Equal(t, 0, pool.resumeCalls["cluster1"], "projection skipped (owner was not NeedsAuth)")
	assert.Equal(t, authOK, authPhaseOf(cm, "cluster1"),
		"OnSuccess must run UNCONDITIONALLY — an early return placed BEFORE it leaves the owner stuck in Acquiring")
	// Derived consequences of the flip, asserted for the contract every skip-tick
	// vector actually consumes. They are NOT the discriminator (see the doc comment).
	assert.False(t, cm.IsBackgroundPaused("cluster1"),
		"the un-pause survives the gate")
	assert.False(t, cm.IsNeedsAuth("cluster1"), "owner is OK after the flip")
}

// TestResumeOnSilentSuccess_SnapshotPrecedesOnSuccess pins the ordering trap. The
// gate reads the owner, and OnSuccess CLEARS the owner — so an implementation that reads
// IsNeedsAuth AFTER calling OnSuccess always observes OK, skips the projection forever,
// and turns this fix into a stuck-RED regression on every soft-held cluster. A soft-held
// cluster must still green. This is the single most valuable regression test in the set.
func TestResumeOnSilentSuccess_SnapshotPrecedesOnSuccess(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	pool := &resumeTrackPool{}
	cm.informerPool = pool

	// Seed the owner DIRECTLY (hermetic): OnAuthFailure touches only authStates, whereas
	// SoftHoldOnSignInExpired would resolve the ambient kubeconfig for its class read.
	cm.OnAuthFailure("cluster1", true /* signInExpired */, false /* classSilent */)
	require.True(t, cm.IsNeedsAuth("cluster1"), "precondition: owner is NeedsAuth (soft-held)")
	cm.RecordProbeResult("cluster1", NewSignInExpiredError()) // red + NEEDS_AUTH

	cm.ResumeOnSilentSuccess("cluster1")

	assert.Equal(t, 1, pool.resumeCalls["cluster1"],
		"a soft-held cluster MUST still be resumed — the snapshot has to precede OnSuccess")

	cm.clustersMutex.RLock()
	status := cm.clusters["cluster1"].Status
	reason := cm.clusters["cluster1"].Reason
	cm.clustersMutex.RUnlock()

	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, status,
		"the RESTORE half of the invariant: an auth-held cluster greens again")
	assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reason,
		"NEEDS_AUTH cleared on restore")
}

// TestResumeOnSilentSuccess_PoolSuspendedNoOwner_StillResumes is the guard for the
// relist-backstop hold. The informer relist backstop (informer/pool_informer.go mi.onSignInExpired)
// soft-holds a cluster by SUSPENDING it and stamping NEEDS_AUTH — but it never calls
// OnAuthFailure, so the auth OWNER stays OK. A gate keyed only on the owner would see
// "no hold", skip the projection, and strand that cluster suspended until the user
// clicked reconnect. The gate is therefore keyed on "a hold exists":
// wasNeedsAuth || wasSuspended.
//
// This test stages exactly that asymmetry — suspended, but NOT owned — and it must FAIL
// if the `|| wasSuspended` term is deleted. Do not "simplify" the predicate back.
func TestResumeOnSilentSuccess_PoolSuspendedNoOwner_StillResumes(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	pool := &resumeTrackPool{}
	cm.informerPool = pool

	// The relist-backstop shape: the pool holds the cluster, the owner knows nothing.
	pool.markSuspended("cluster1")
	require.False(t, cm.IsNeedsAuth("cluster1"),
		"precondition: owner is NOT NeedsAuth — the relist seam never calls OnAuthFailure")
	require.True(t, cm.informerPool.IsSuspended("cluster1"),
		"precondition: the pool DOES hold the cluster")

	cm.ResumeOnSilentSuccess("cluster1")

	assert.Equal(t, 1, pool.resumeCalls["cluster1"],
		"a pool-suspended cluster MUST still be resumed — this is the assertion that dies if `|| wasSuspended` is removed")

	cm.clustersMutex.RLock()
	status := cm.clusters["cluster1"].Status
	reason := cm.clusters["cluster1"].Reason
	cm.clustersMutex.RUnlock()

	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, status,
		"RESTORE half of the invariant reaches the relist-held cluster too")
	assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reason,
		"NEEDS_AUTH cleared on restore")
}

// TestResumeOnSilentSuccess_HeldClusterNilPool_NoPanicNoStatusWrite covers the nil-pool
// guard on the path that can still REACH it — the HELD one.
//
// Why this test exists: TestResumeOnSilentSuccess_NilPoolNoOp above
// was written when the projection was unconditional, so a nil-pool CM fell through to
// `if cm.informerPool == nil { return }`. Since the gate landed, an unheld cluster
// returns at the GATE instead, and that nil-pool guard became unreached by any test
// (measured: the cover profile marks the `informerPool == nil` block 0). The guard is
// still live in production — embedded/standalone CMs have no informer pool, and a held
// cluster does reach it — so it needs a witness of its own.
//
// It also pins the (pre-existing) behaviour that a pool-less CM does
// NOT green a held cluster: the function returns before RecordProbeResult. The owner
// flip still happens, because it is unconditional and runs above both guards.
func TestResumeOnSilentSuccess_HeldClusterNilPool_NoPanicNoStatusWrite(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY),
	}
	cm := createTestClusterManager(t, clusters) // informerPool deliberately left nil

	// Hold it on the OWNER term — the only hold term available without a pool.
	cm.OnAuthFailure("cluster1", true /* signInExpired */, false /* classSilent */)
	require.True(t, cm.IsNeedsAuth("cluster1"), "precondition: the gate must be passed")
	require.Nil(t, cm.informerPool, "precondition: no informer pool (embedded/standalone)")

	cm.ResumeOnSilentSuccess("cluster1") // must not panic

	assert.Equal(t, authOK, authPhaseOf(cm, "cluster1"),
		"the unconditional owner flip runs above the nil-pool guard")

	cm.clustersMutex.RLock()
	status := cm.clusters["cluster1"].Status
	lastCheck := cm.clusters["cluster1"].LastCheck
	cm.clustersMutex.RUnlock()

	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status,
		"a pool-less CM returns before RecordProbeResult — no status write")
	assert.True(t, lastCheck.IsZero(), "LastCheck untouched proves RecordProbeResult never ran")
}

// TestResumeOnSilentSuccess_NilReceiverNoPanic pins the nil-CM guard the doc comment
// promises. The seam is dispatched on a GOROUTINE from the fork's clearOnSuccess, so it
// can land after teardown with a nil manager; a panic there kills the process, not just
// the callback. No other test in the package exercises this branch (cover profile: 0).
func TestResumeOnSilentSuccess_NilReceiverNoPanic(t *testing.T) {
	var cm *ClusterManager
	cm.ResumeOnSilentSuccess("cluster1")
}

// TestResumeOnSilentSuccess_SuspendHoldLiftedThenSilentSuccess_NoSecondGreen proves the
// suspended-pool arm is a ONE-SHOT restore, not a standing licence to paint HEALTHY.
//
// The relist backstop fires on the ~2.5 min sweep while the exec plugin keeps re-minting
// in the background, so the seam fires REPEATEDLY on the same cluster. The first silent
// success lifts the hold (ResumeCluster clears the pool flag, exactly as the real
// InformerPool does); every later one must find no hold on either term and skip the
// projection. Without this, the widened predicate could have re-opened defect A through
// the back door — a cluster whose status keeps being re-established from a plugin exit
// code long after the hold is gone.
func TestResumeOnSilentSuccess_SuspendHoldLiftedThenSilentSuccess_NoSecondGreen(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	pool := &resumeTrackPool{}
	cm.informerPool = pool

	pool.markSuspended("cluster1")
	cm.ResumeOnSilentSuccess("cluster1") // first success: RESTORE
	require.Equal(t, 1, pool.resumeCalls["cluster1"], "precondition: the restore happened")
	require.False(t, pool.IsSuspended("cluster1"), "precondition: the hold is now lifted")

	// Drive the cluster back to a non-HEALTHY status by a path that is NOT an auth-hold
	// (an ordinary failed probe), then let the seam fire again.
	cm.RecordProbeResult("cluster1", context.DeadlineExceeded)
	require.False(t, cm.IsNeedsAuth("cluster1"), "precondition: no owner hold either")

	cm.ResumeOnSilentSuccess("cluster1")

	assert.Equal(t, 1, pool.resumeCalls["cluster1"],
		"the second silent success must find no hold and skip the projection")

	cm.clustersMutex.RLock()
	status := cm.clusters["cluster1"].Status
	cm.clustersMutex.RUnlock()
	assert.NotEqual(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, status,
		"a plugin exit code must never re-ESTABLISH HEALTHY once the hold is gone")
}
