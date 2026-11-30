// Tests for the single-cluster forced validation route: the cluster is
// routed like a FORCED pass routes it, so interactive, UNVERIFIED and NeedsAuth
// clusters get the reachability workers and never an exec plugin launch.
package kubernetes

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestSingleValidationRoute(t *testing.T) {
	t.Run("unknown cluster", func(t *testing.T) {
		cm := reachTestCM(t)
		_, exists := cm.singleValidationRoute("missing")
		assert.False(t, exists)
	})

	t.Run("static credentials → full", func(t *testing.T) {
		cm := reachTestCM(t)
		route, exists := cm.singleValidationRoute("c1")
		require.True(t, exists)
		assert.Equal(t, []string{"c1"}, route.full)
		assert.Equal(t, 1, route.total())
	})

	t.Run("HEALTHY interactive → healthy reachability", func(t *testing.T) {
		cm := reachTestCMWithExec(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)
		route, _ := cm.singleValidationRoute("c1")
		assert.Equal(t, []string{"c1"}, route.healthyReach)
		assert.Equal(t, 1, route.total())
	})

	t.Run("UNVERIFIED → unverified reachability", func(t *testing.T) {
		cm := reachTestCMWithExec(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED)
		route, _ := cm.singleValidationRoute("c1")
		assert.Equal(t, []string{"c1"}, route.unverifiedReach)
		assert.Equal(t, 1, route.total())
	})

	t.Run("NeedsAuth → needs-auth reachability", func(t *testing.T) {
		cm := reachTestCMWithExec(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)
		cm.OnAuthFailure("c1", true, false)
		route, _ := cm.singleValidationRoute("c1")
		assert.Equal(t, []string{"c1"}, route.needsAuth)
		assert.Equal(t, 1, route.total())
	})

	// A forced revalidation is the way out of a cooldown for a Silent
	// cluster, so FORCED routing sends a paused Silent cluster to full.
	t.Run("Silent in cooldown → full", func(t *testing.T) {
		cm := singleRouteCMWithExec(t, silentExecProvider())
		cm.execAuthEngine.ArmCooldownForTest("c1")
		route, _ := cm.singleValidationRoute("c1")
		assert.Equal(t, []string{"c1"}, route.full)
		assert.Equal(t, 1, route.total())
	})
}

// singleRouteCMWithExec is reachTestCM with an exec engine and the given exec
// plugin bound to c1 in the kubeconfig, so the plugin's class decides the route.
func singleRouteCMWithExec(t *testing.T, exec *clientcmdapi.ExecConfig) *ClusterManager {
	t.Helper()
	cm := reachTestCM(t)
	cm.execAuthEngine = newBypassTestCM(t).execAuthEngine
	cm.config = &clientcmdapi.Config{
		Contexts:  map[string]*clientcmdapi.Context{"c1": {AuthInfo: "c1-user", Cluster: "c1"}},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{"c1-user": {Exec: exec}},
	}
	return cm
}

// The intent layer still admits class Unknown on ExecIntentForcedPass
// (exec_resolve_test.go), so the routing alone keeps the wake revalidation from
// launching an oidc-login / tsh / pinniped plugin. Pinned end to end: with the
// cooldown armed — the state in which the old route dropped the cooldown gate —
// the single route still does not resolve credentials.
func TestTriggerSingleValidation_UnknownCooldown_neverResolves(t *testing.T) {
	cm := singleRouteCMWithExec(t, unknownExecProvider())
	cm.execAuthEngine.ArmCooldownForTest("c1")
	cm.reachabilityDialFn = dialOK()

	require.True(t, cm.TriggerSingleValidation("c1"))

	cm.clustersMutex.RLock()
	c := cm.clusters["c1"]
	owner, lastCheck := c.Status, c.LastCheck
	cm.clustersMutex.RUnlock()
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, owner,
		"a resolve of the absent plugin would have stamped UNHEALTHY")
	assert.True(t, lastCheck.IsZero(), "no full validation ran")
}

// A full validation of the exec fixture would resolve credentials (the plugin is
// absent here, so it fails) and stamp the owner status UNHEALTHY with a LastCheck.
// The reachability worker only moves the overlay — the owner status and LastCheck
// staying put is what proves no plugin was resolved.
func TestTriggerSingleValidation_HealthyInteractive_reachabilityOnly(t *testing.T) {
	cm := reachTestCMWithExec(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)
	cm.reachabilityDialFn = dialFail()

	require.True(t, cm.TriggerSingleValidation("c1"))

	cm.clustersMutex.RLock()
	c := cm.clusters["c1"]
	owner, visible, lastCheck := c.Status, effectiveStatus(c), c.LastCheck
	cm.clustersMutex.RUnlock()
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, owner, "owner status untouched: no full validation")
	assert.True(t, lastCheck.IsZero(), "no full validation stamp")
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, visible, "dial failure sets the overlay")

	cm.reachabilityDialFn = dialOK()
	require.True(t, cm.TriggerSingleValidation("c1"))

	cm.clustersMutex.RLock()
	visible = effectiveStatus(cm.clusters["c1"])
	cm.clustersMutex.RUnlock()
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, visible, "reachable again clears the overlay")
}

func TestTriggerSingleValidation_Unverified_reachabilityOnly(t *testing.T) {
	cm := reachTestCMWithExec(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED)
	cm.reachabilityDialFn = dialFail()

	require.True(t, cm.TriggerSingleValidation("c1"))

	cm.clustersMutex.RLock()
	c := cm.clusters["c1"]
	owner, overlay := c.Status, c.unreachableOverlay
	cm.clustersMutex.RUnlock()
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, owner, "still waiting for the user's sign-in")
	assert.True(t, overlay, "dial failure sets the overlay")
}

func TestTriggerSingleValidation_NeedsAuth_reachabilityOnly(t *testing.T) {
	cm := reachTestCMWithExec(t, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)
	cm.OnAuthFailure("c1", true, false)
	cm.reachabilityDialFn = dialFail()

	require.True(t, cm.TriggerSingleValidation("c1"))

	cm.clustersMutex.RLock()
	status, reason := cm.clusters["c1"].Status, cm.clusters["c1"].Reason
	cm.clustersMutex.RUnlock()
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status, "the NeedsAuth arm demotes an unreachable NeedsAuth cluster")
	assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reason, "connectivity red, not NEEDS_AUTH")
}
