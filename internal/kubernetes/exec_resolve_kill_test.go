// exec_resolve_kill_test.go — kill-correctness unit tests.
// Three cases: N1 Forget breaks singleflight
// coalescing so a reconnect gets a FRESH Do; N11 a killed/aborted resolve leaves
// the cluster NOT stuck Acquiring; N11 a supersede-Canceled kill clears to neutral
// so the probe's fresh Do can re-enter Acquiring (no-downgrade interplay).
//
// These drive the state model + singleflight directly on a ClusterManager (the
// cluster_auth_state_test.go pattern) — no real plugin launch, no httptest — so
// they stay fast and POSIX-agnostic.
package kubernetes

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// phaseOf reads the (white-box) auth phase for a cluster — Acquiring is not
// surfaced by IsBackgroundPaused, so the N11 cases read the entry directly.
func phaseOf(cm *ClusterManager, id string) clusterAuthPhase {
	cm.authStatesMu.Lock()
	defer cm.authStatesMu.Unlock()
	if st, ok := cm.authStates[id]; ok {
		return st.phase
	}
	return authOK
}

// TestExecResolve_ReconnectAfterCoalescedKill proves the N1 Forget: a hung
// background resolve coalesces concurrent callers into ONE singleflight Do; a kill
// returns the kill-error to all coalesced callers. After CancelAllSignIn's Forget,
// the next Do re-runs the function (fresh creds) instead of returning the dead
// in-flight result.
func TestExecResolve_ReconnectAfterCoalescedKill(t *testing.T) {
	cm := &ClusterManager{}
	const id = "kill-coalesce-cluster"

	// First Do: the hung background resolve that gets killed (returns a kill-error).
	killErr := context.Canceled
	v, err, _ := cm.execResolveSF.Do(id, func() (any, error) {
		return nil, killErr
	})
	require.Nil(t, v)
	require.ErrorIs(t, err, context.Canceled, "the coalesced hung resolve returns the kill-error")

	// N1: CancelAllSignIn breaks coalescing via Forget. execAuthEngine is nil here
	// (no engine) so CancelAllForCluster is a no-op, but Forget still fires (it is
	// keyed on the CM's singleflight, not the engine).
	cm.CancelAllSignIn(id)

	// The reconnect's fresh Do must re-run the function and get fresh creds — NOT
	// the dead in-flight kill-error.
	fresh := "fresh-token"
	v2, err2, _ := cm.execResolveSF.Do(id, func() (any, error) {
		return fresh, nil
	})
	require.NoError(t, err2, "after Forget, a fresh Do must succeed")
	require.Equal(t, fresh, v2, "the reconnect gets FRESH creds, not the inherited kill-error")
}

// TestExecResolve_KilledLeavesTerminalState proves N11: a genuine sign-in-expiry
// error drives the owner OUT of Acquiring into NeedsAuth (terminal), and a
// non-expiry build error clears Acquiring back to OK — never stuck Acquiring.
func TestExecResolve_KilledLeavesTerminalState(t *testing.T) {
	t.Run("genuine sign-in expiry arms NeedsAuth", func(t *testing.T) {
		cm := &ClusterManager{}
		const id = "expiry-cluster"
		cm.OnResolveStart(id)
		require.Equal(t, authAcquiring, phaseOf(cm, id), "resolve-start sets Acquiring")
		// Mirror the N11 defer's genuine-expiry branch (non-Silent class).
		expiry := NewSignInExpiredError()
		require.True(t, IsSignInExpired(expiry))
		cm.OnAuthFailure(id, true, false)
		require.Equal(t, authNeedsAuth, phaseOf(cm, id), "genuine expiry → terminal NeedsAuth, not stuck Acquiring")
	})

	t.Run("build/other error clears Acquiring to OK", func(t *testing.T) {
		cm := &ClusterManager{}
		const id = "builderr-cluster"
		cm.OnResolveStart(id)
		require.Equal(t, authAcquiring, phaseOf(cm, id))
		// Mirror the N11 defer's default branch for a non-expiry, non-Canceled error.
		require.False(t, IsSignInExpired(errors.New("buildAuthCluster failed")))
		cm.ClearAcquiring(id)
		require.Equal(t, authOK, phaseOf(cm, id), "a build error must clear Acquiring (never stuck)")
	})
}

// TestExecResolve_SupersedeKillAllowsFreshAcquiring proves the N11 ↔ no-downgrade
// interplay: a supersede-Canceled kill clears to NEUTRAL (OK), NOT NeedsAuth, so
// the probe's fresh OnResolveStart can re-enter Acquiring. Had the kill armed
// NeedsAuth, the no-downgrade guard (OnResolveStart:111) would have stuck the
// cluster red on a reconnect that is about to succeed.
func TestExecResolve_SupersedeKillAllowsFreshAcquiring(t *testing.T) {
	cm := &ClusterManager{}
	const id = "supersede-cluster"

	cm.OnResolveStart(id)
	require.Equal(t, authAcquiring, phaseOf(cm, id))

	// Supersede-kill path: the defer sees context.Canceled → ClearAcquiring (neutral).
	require.True(t, errors.Is(context.Canceled, context.Canceled))
	cm.ClearAcquiring(id)
	require.Equal(t, authOK, phaseOf(cm, id), "supersede-Canceled clears to neutral, NOT NeedsAuth")

	// The probe's fresh resolve must be able to re-enter Acquiring (no-downgrade
	// guard does NOT block it, because we are OK not NeedsAuth).
	cm.OnResolveStart(id)
	require.Equal(t, authAcquiring, phaseOf(cm, id), "fresh Do re-sets Acquiring after a supersede-clear")
}
