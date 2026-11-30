// cluster_auth_state_clear_acquiring_test.go — coverage augmentation.
// ADDITIVE to exec_resolve_kill_test.go, which drives
// ClearAcquiring through the live supersede-kill / build-error defer paths. These
// cases pin the ClearAcquiring transition table DIRECTLY — in particular the
// no-downgrade guard (ClearAcquiring must NOT clear an armed NeedsAuth episode,
// symmetric with OnResolveStart) and the no-op-on-OK branch — the residual
// uncovered arm (ClearAcquiring was 85.7%). Same-package white-box; goes through
// authStatesMu like every owner method (no ad-hoc atomic flag).
package kubernetes

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// authPhaseOf reads the per-cluster phase directly under the lock (same-package).
func authPhaseOf(cm *ClusterManager, clusterID string) clusterAuthPhase {
	cm.authStatesMu.RLock()
	defer cm.authStatesMu.RUnlock()
	st, ok := cm.authStates[clusterID]
	if !ok {
		return authOK
	}
	return st.phase
}

// TestClearAcquiring_ClearsTransientAcquiring covers the happy arm: a transient
// Acquiring left by an aborted/superseded resolve is neutrally cleared to OK (not
// to NeedsAuth — no downgrade UP either).
func TestClearAcquiring_ClearsTransientAcquiring(t *testing.T) {
	cm := &ClusterManager{}
	cm.OnResolveStart("c") // OK → Acquiring (in-flight resolve)
	require.Equal(t, authAcquiring, authPhaseOf(cm, "c"))

	cm.ClearAcquiring("c") // supersede-kill / build-error defer path
	require.Equal(t, authOK, authPhaseOf(cm, "c"),
		"a transient Acquiring must be neutrally cleared to OK (N11)")
	require.False(t, cm.IsBackgroundPaused("c"))
}

// TestClearAcquiring_DoesNotDowngradeNeedsAuth pins the no-downgrade guard
// (ClearAcquiring early-skips when phase != Acquiring): a soft-held NeedsAuth
// cluster stays red even if a stray ClearAcquiring fires (the symmetric
// invariant to OnResolveStart). This is the previously-uncovered branch.
func TestClearAcquiring_DoesNotDowngradeNeedsAuth(t *testing.T) {
	cm := &ClusterManager{}
	cm.OnAuthFailure("c", true /*signInExpired*/, false /*not Silent*/)
	require.Equal(t, authNeedsAuth, authPhaseOf(cm, "c"))
	require.True(t, cm.IsBackgroundPaused("c"))

	cm.ClearAcquiring("c") // must NOT clear an armed NeedsAuth episode
	require.Equal(t, authNeedsAuth, authPhaseOf(cm, "c"),
		"ClearAcquiring must not downgrade a soft-held NeedsAuth episode (N11 no-downgrade)")
	require.True(t, cm.IsBackgroundPaused("c"), "cluster stays red until a genuine OnSuccess")
}

// TestClearAcquiring_NoopOnOK covers the other early-skip arm: ClearAcquiring on an
// already-OK (or never-touched) cluster is an idempotent no-op — never spuriously
// allocates a paused state or mutates the reason projection.
func TestClearAcquiring_NoopOnOK(t *testing.T) {
	cm := &ClusterManager{}
	cm.ClearAcquiring("fresh") // unknown cluster → authStateLocked makes an OK entry, no change
	require.Equal(t, authOK, authPhaseOf(cm, "fresh"))
	require.False(t, cm.IsBackgroundPaused("fresh"))

	// Idempotent: a second call on an OK entry is still a no-op.
	cm.ClearAcquiring("fresh")
	require.Equal(t, authOK, authPhaseOf(cm, "fresh"))
}

// TestClearAcquiring_NilReceiverGuard locks the nil-safety contract for the
// method (the embedded/early-init path), matching the other owner methods.
func TestClearAcquiring_NilReceiverGuard(t *testing.T) {
	var cm *ClusterManager
	require.NotPanics(t, func() { cm.ClearAcquiring("c") },
		"ClearAcquiring must be a nil-safe no-op")
}

// TestClearAcquiring_ReentersAcquiringAfterClear is the N11-no-downgrade interplay:
// after a transient clear to OK, a reconnect's fresh OnResolveStart can re-enter
// Acquiring (the no-downgrade guard at OnResolveStart:111 does NOT stick because the
// phase is OK, not NeedsAuth). Proves the supersede-kill path leaves the cluster
// re-acquirable rather than wedged.
func TestClearAcquiring_ReentersAcquiringAfterClear(t *testing.T) {
	cm := &ClusterManager{}
	cm.OnResolveStart("c") // Acquiring
	cm.ClearAcquiring("c") // supersede → OK
	require.Equal(t, authOK, authPhaseOf(cm, "c"))

	cm.OnResolveStart("c") // reconnect's fresh Do re-enters Acquiring
	require.Equal(t, authAcquiring, authPhaseOf(cm, "c"),
		"a fresh resolve after a neutral clear must re-enter Acquiring (no-downgrade does not block OK→Acquiring)")
}
