// cluster_auth_state_augment_test.go — coverage augmentation.
// These tests are ADDITIVE to cluster_auth_state_test.go's 8 mandatory
// transition contracts; they close the residual uncovered branches in the NEW state
// model (cluster_auth_state.go): the phase String() projection (log/stream
// rendering), the nil-receiver guards on every owner method, the OnResolveStart
// OK→Acquiring forward edge + its no-downgrade-from-NeedsAuth guard, and the
// IsBackgroundPaused Cooldown read-through with no engine. No production behavior is
// asserted twice — each case targets a line the baseline 8 do not reach.
package kubernetes

import (
	"testing"

	"github.com/stretchr/testify/require"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// TestClusterAuthPhase_StringAllPhases covers clusterAuthPhase.String() for every
// named phase plus the out-of-range fallback — the GAP-F status-stream / log
// projection. Baseline tests never render the phase, so String() was 0% covered.
func TestClusterAuthPhase_StringAllPhases(t *testing.T) {
	require.Equal(t, "OK", authOK.String())
	require.Equal(t, "Acquiring", authAcquiring.String())
	require.Equal(t, "NeedsAuth", authNeedsAuth.String())
	require.Equal(t, "Cooldown", authCooldown.String())
	// Out-of-range value → "Unknown" (defensive default; never produced by the
	// transition table but rendered safely for an unexpected/persisted value).
	require.Equal(t, "Unknown", clusterAuthPhase(200).String())
}

// TestClusterAuthState_NilReceiverGuards locks the nil-safety contract: every
// owner method is a no-op on a nil *ClusterManager (the embedded/early-init path
// where a vector may consult the owner before the CM is fully wired). No panic,
// and IsBackgroundPaused reports not-paused.
func TestClusterAuthState_NilReceiverGuards(t *testing.T) {
	var cm *ClusterManager // nil receiver
	require.NotPanics(t, func() {
		cm.OnAuthFailure("c", true, false)
		cm.OnResolveStart("c")
		cm.OnSuccess("c")
	}, "owner writes must be nil-safe no-ops")
	require.False(t, cm.IsBackgroundPaused("c"), "nil CM is never paused")
}

// TestClusterAuthState_TransientSignInFalseLeavesOK_Acquiring exercises the
// OnResolveStart OK→Acquiring forward edge AND confirms that a transient (no
// sign-in sentinel) auth failure from Acquiring does NOT flip — the Acquiring
// phase is the in-flight eager-resolve marker, not a paused state.
func TestClusterAuthState_ResolveStartForwardEdgeAndTransient(t *testing.T) {
	cm := &ClusterManager{}
	cm.OnResolveStart("c") // OK → Acquiring (forward edge)
	require.False(t, cm.IsBackgroundPaused("c"), "Acquiring is not paused")

	// A transient failure (signInExpired=false) from Acquiring must NOT flip.
	cm.OnAuthFailure("c", false /*transient*/, false)
	require.False(t, cm.IsBackgroundPaused("c"), "transient from Acquiring leaves not-paused")

	// And OnSuccess returns the entry to OK with the reason cleared.
	cm.OnSuccess("c")
	require.False(t, cm.IsBackgroundPaused("c"))
}

// TestClusterAuthState_ResolveStartDoesNotDowngradeNeedsAuth pins the
// no-downgrade guard (OnResolveStart early-return when phase==NeedsAuth): a
// re-auth's own resolve launch must not make a soft-held cluster look "Acquiring"
// and silently un-pause the background vectors.
func TestClusterAuthState_ResolveStartDoesNotDowngradeNeedsAuth(t *testing.T) {
	cm := &ClusterManager{}
	cm.OnAuthFailure("c", true, false)
	require.True(t, cm.IsBackgroundPaused("c"))
	cm.OnResolveStart("c") // the re-auth launch — must NOT downgrade
	require.True(t, cm.IsBackgroundPaused("c"), "OnResolveStart must not downgrade NeedsAuth")
}

// TestClusterAuthState_ReasonProjectionField asserts the reason field the GAP-F
// status stream projects: NEEDS_AUTH while armed, UNSPECIFIED once OnSuccess
// clears it. Reads the entry directly under the lock (same-package access).
func TestClusterAuthState_ReasonProjectionField(t *testing.T) {
	cm := &ClusterManager{}
	cm.OnAuthFailure("c", true, false)

	cm.authStatesMu.RLock()
	armed := cm.authStates["c"]
	cm.authStatesMu.RUnlock()
	require.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH, armed.reason,
		"armed NeedsAuth entry projects the NEEDS_AUTH reason")

	cm.OnSuccess("c")
	cm.authStatesMu.RLock()
	cleared := cm.authStates["c"]
	cm.authStatesMu.RUnlock()
	require.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, cleared.reason,
		"OnSuccess clears the reason projection back to UNSPECIFIED")
}

// TestIsBackgroundPaused_NoEngineNoCooldown covers the IsBackgroundPaused
// engine==nil branch of the Cooldown read-through: with no engine wired and an OK
// state, the predicate returns false without consulting a cooldown timer (the
// engine-less embedded path).
func TestIsBackgroundPaused_NoEngineNoCooldown(t *testing.T) {
	cm := &ClusterManager{} // no execAuthEngine
	require.False(t, cm.IsBackgroundPaused("never-touched"),
		"unknown cluster, no engine → not paused (engine-nil Cooldown branch)")
	// After an OK-resolving transition the entry exists but is not paused.
	cm.OnResolveStart("known")
	cm.OnSuccess("known")
	require.False(t, cm.IsBackgroundPaused("known"))
}
