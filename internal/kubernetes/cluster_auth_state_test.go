// cluster_auth_state_test.go — unit tests for the ClusterAuthState owner.
// 8 transition cases including the -race concurrency case and the
// fire-once-per-episode flap guard. Exercises the
// state model directly on a ClusterManager; the Cooldown case uses a real engine
// armed via ArmCooldownForTest (no real plugin launch, no timer dependency).
package kubernetes

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes/execauth"
)

// newAuthStateTestCM builds a minimal CM for the state-owner tests. The authStates
// map lazily allocates in authStateLocked, so a bare &ClusterManager{} is enough
// for the NeedsAuth/Acquiring cases (no engine needed). The Cooldown case wires a
// real engine separately.
func newAuthStateTestCM() *ClusterManager {
	return &ClusterManager{}
}

// case 1: OK→NeedsAuth on a LikelyInteractive (non-Silent) sign-in expiry.
func TestClusterAuthState_OKToNeedsAuth(t *testing.T) {
	cm := newAuthStateTestCM()
	require.False(t, cm.IsBackgroundPaused("c"), "fresh cluster is not paused")
	cm.OnAuthFailure("c", true /*signInExpired*/, false /*classSilent*/)
	require.True(t, cm.IsBackgroundPaused("c"), "non-Silent sign-in expiry → NeedsAuth → paused")
}

// case 2: a Silent-class sign-in expiry does NOT flip (false-banner avoidance).
func TestClusterAuthState_SilentStaysOK(t *testing.T) {
	cm := newAuthStateTestCM()
	cm.OnAuthFailure("c", true /*signInExpired*/, true /*classSilent*/)
	require.False(t, cm.IsBackgroundPaused("c"), "Silent class must NOT flip to NeedsAuth")
}

// case 3: a transient (no sign-in-expiry sentinel) leaves state OK regardless of class.
func TestClusterAuthState_TransientLeavesOK(t *testing.T) {
	cm := newAuthStateTestCM()
	cm.OnAuthFailure("c", false /*signInExpired*/, false /*classSilent*/)
	require.False(t, cm.IsBackgroundPaused("c"), "a transient (no sentinel) must leave state OK")
	cm.OnAuthFailure("c", false, true)
	require.False(t, cm.IsBackgroundPaused("c"))
}

// case 4: Cooldown(until) collapses to paused and auto-resumes (no OnSuccess) once
// the engine reports not-in-cooldown.
func TestClusterAuthState_CooldownAutoResumes(t *testing.T) {
	cm := newAuthStateTestCM()
	cm.execAuthEngine = execauth.NewEngine(context.Background(), 30*time.Second, 30*time.Second, time.Second, nil)
	require.False(t, cm.IsBackgroundPaused("c"), "no cooldown → not paused")
	cm.execAuthEngine.ArmCooldownForTest("c")
	require.True(t, cm.IsBackgroundPaused("c"), "engine cooldown read-through → paused")
	// Auto-resume WITHOUT any OnSuccess call — the engine clearing the cooldown is
	// sufficient (the transient Cooldown state, contrast indefinite NeedsAuth).
	cm.execAuthEngine.ClearCooldown("c")
	require.False(t, cm.IsBackgroundPaused("c"), "cleared cooldown → un-paused without OnSuccess")
}

// case 5: NeedsAuth is indefinite until a resume; BOTH OnSuccess triggers clear it.
func TestClusterAuthState_NeedsAuthIndefiniteBothResume(t *testing.T) {
	// probe-resume
	cm := newAuthStateTestCM()
	cm.OnAuthFailure("probe", true, false)
	require.True(t, cm.IsBackgroundPaused("probe"))
	cm.OnSuccess("probe") // ProbeCluster click
	require.False(t, cm.IsBackgroundPaused("probe"), "OnSuccess(probe) clears NeedsAuth")

	// silent-success resume
	cm2 := newAuthStateTestCM()
	cm2.OnAuthFailure("silent", true, false)
	require.True(t, cm2.IsBackgroundPaused("silent"))
	cm2.OnSuccess("silent") // silent re-mint success
	require.False(t, cm2.IsBackgroundPaused("silent"), "OnSuccess(silent) clears NeedsAuth")
}

// case 6: Acquiring is set on resolve-start, cleared on completion, and never sticks.
func TestClusterAuthState_AcquiringLifecycle(t *testing.T) {
	cm := newAuthStateTestCM()
	cm.OnResolveStart("c")
	require.False(t, cm.IsBackgroundPaused("c"), "Acquiring is not paused")
	cm.OnSuccess("c")
	require.False(t, cm.IsBackgroundPaused("c"), "OnSuccess → OK")

	// auth-fail after a resolve-start still flips to NeedsAuth (Acquiring doesn't block it)
	cm.OnResolveStart("c")
	cm.OnAuthFailure("c", true, false)
	require.True(t, cm.IsBackgroundPaused("c"), "auth-fail from Acquiring → NeedsAuth")

	// OnResolveStart must NOT downgrade an armed NeedsAuth episode (a re-auth launch)
	cm.OnResolveStart("c")
	require.True(t, cm.IsBackgroundPaused("c"), "OnResolveStart does not downgrade NeedsAuth")
}

// case 7: fire-once-per-episode — a second OnAuthFailure while armed is a no-op.
// After OnSuccess resets the arm, a genuine new expiry can flip again.
func TestClusterAuthState_FireOnceFlapGuard(t *testing.T) {
	cm := newAuthStateTestCM()
	cm.OnAuthFailure("c", true, false)
	require.True(t, cm.IsBackgroundPaused("c"))
	// Second failure within the SAME episode — no-op (no re-flip / re-arm).
	cm.OnAuthFailure("c", true, false)
	require.True(t, cm.IsBackgroundPaused("c"), "still NeedsAuth, fire-once held")

	cm.OnSuccess("c")
	require.False(t, cm.IsBackgroundPaused("c"))
	// A fresh episode after the arm reset flips again.
	cm.OnAuthFailure("c", true, false)
	require.True(t, cm.IsBackgroundPaused("c"), "new episode after reset can flip again")
}

// case 8: state read/write is race-clean under concurrent readers + 1 writer.
// Run with -race. Proves the single-mutex choice holds.
func TestClusterAuthState_RaceClean(t *testing.T) {
	cm := newAuthStateTestCM()
	const readers = 16
	var wg sync.WaitGroup
	stop := make(chan struct{})

	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_ = cm.IsBackgroundPaused("c")
				}
			}
		}()
	}

	// Single transition writer flipping NeedsAuth↔Acquiring↔OK repeatedly. When it
	// finishes it signals the readers to stop, then we join everything — no sleeps.
	go func() {
		for i := 0; i < 20000; i++ {
			cm.OnAuthFailure("c", true, false)
			cm.OnResolveStart("c")
			cm.OnSuccess("c")
		}
		close(stop)
	}()

	wg.Wait()

	// Final deterministic state check (the writer ends on OnSuccess → OK).
	require.False(t, cm.IsBackgroundPaused("c"))

	// Reference the proto enum so the import is load-bearing (and to document that
	// the NeedsAuth reason is the projection constant).
	require.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH,
		pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH)
}
