// probe_timeout_test.go — regression coverage for the
// class-aware probe deadline. ClusterManager.ProbeTimeout returns the SHORT
// non-interactive budget for a Silent exec plugin (it never opens a browser, so a
// 300s interactive budget just hangs the reconnect banner on an unreachable
// endpoint) and the long interactive budget for Interactive/Unknown (the
// GET-headroom sizing, preserved). Asserts the configured budget, not a
// wall-clock hang. Config-only, cross-platform.
package kubernetes

import (
	"testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// TestProbeTimeout_SilentUsesShortBudget pins that a Silent exec cluster's
// probe budget is strictly less than InteractiveSignInTimeout (the short branch);
// an Interactive/Unknown cluster keeps the long budget (>= interactive length).
func TestProbeTimeout_SilentUsesShortBudget(t *testing.T) {
	t.Run("silent_short", func(t *testing.T) {
		const id = "silent-probe"
		cm := createTestClusterManager(t, map[string]*Cluster{
			id: mockCluster(id, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		})
		writeSilentExecKubeconfigShared(t, id, "https://10.255.255.1:443")

		got := cm.ProbeTimeout(id)
		if got >= cm.InteractiveSignInTimeout() {
			t.Fatalf("Silent probe budget = %v, want the short NonInteractiveTimeout (< interactive length %v)",
				got, cm.InteractiveSignInTimeout())
		}
	})

	t.Run("interactive_long", func(t *testing.T) {
		const id = "interactive-probe"
		cm := createTestClusterManager(t, map[string]*Cluster{
			id: mockCluster(id, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		})
		writeInteractiveExecKubeconfigShared(t, id, "https://10.255.255.1:443")

		got := cm.ProbeTimeout(id)
		if got < cm.InteractiveSignInTimeout() {
			t.Fatalf("Interactive probe budget = %v, want >= InteractiveSignInTimeout %v (long budget preserved)",
				got, cm.InteractiveSignInTimeout())
		}
	})

	t.Run("unknown_long", func(t *testing.T) {
		const id = "unknown-probe"
		cm := createTestClusterManager(t, map[string]*Cluster{
			id: mockCluster(id, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		})
		writeUnknownExecKubeconfigShared(t, id, "https://10.255.255.1:443")

		got := cm.ProbeTimeout(id)
		if got < cm.InteractiveSignInTimeout() {
			t.Fatalf("Unknown probe budget = %v, want >= InteractiveSignInTimeout %v (conservative non-Silent)",
				got, cm.InteractiveSignInTimeout())
		}
	})
}
