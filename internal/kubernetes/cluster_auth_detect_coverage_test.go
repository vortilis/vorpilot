// cluster_auth_detect_coverage_test.go — coverage gap-fill. Exercises:
//
//   - markUnverifiedClustersLocked / markUnverifiedClusters
//     (UNKNOWN → UNVERIFIED flip; idempotent on HEALTHY)
//   - RecordProbeResult (public wrapper for ProbeCluster gRPC handler)
//
// These tests use the same newTestCM helper from cluster_auth_detect_test.go
// (same package).
package kubernetes

import (
	"errors"
	"testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
)

// TestMarkUnverifiedClusters_FlipsUnknownClusters verifies the UNKNOWN →
// UNVERIFIED transition for clusters whose exec block is LikelyInteractive
// when defer-exec-auth-probe is enabled.
func TestMarkUnverifiedClusters_FlipsUnknownClusters(t *testing.T) {
	t.Setenv("SCOUT_DEFER_EXEC_AUTH_PROBE", "true")

	cm := newTestCM(t)
	cm.appConfig = &config.Config{Embedded: true}

	// Two clusters: one with interactive exec, one without (token only).
	// Use buildKubeconfigWithExec/Token to compose the kubeconfig.
	cfg := buildKubeconfigWithExec("interactive-ctx", "user-int")
	tokCfg := buildKubeconfigWithToken("token-ctx", "user-tok")
	// Merge token user/context into the same Config.
	cfg.AuthInfos["user-tok"] = tokCfg.AuthInfos["user-tok"]
	cfg.Contexts["token-ctx"] = tokCfg.Contexts["token-ctx"]
	cm.config = cfg

	cm.clusters = map[string]*Cluster{
		"interactive-ctx": {
			ID:     "interactive-ctx",
			Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN,
		},
		"token-ctx": {
			ID:     "token-ctx",
			Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN,
		},
		"already-healthy": {
			ID:     "already-healthy",
			Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
		},
	}

	cm.markUnverifiedClusters() // public wrapper acquires clustersMutex

	if got := cm.clusters["interactive-ctx"].Status; got != pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED {
		t.Errorf("interactive cluster: want UNVERIFIED, got %v", got)
	}
	if got := cm.clusters["token-ctx"].Status; got != pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN {
		t.Errorf("token cluster: want UNKNOWN (no exec), got %v", got)
	}
	// HEALTHY must NOT be downgraded — RefreshConfig must never regress a
	// previously-validated cluster (load-bearing invariant per the comment
	// on markUnverifiedClustersLocked).
	if got := cm.clusters["already-healthy"].Status; got != pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
		t.Errorf("healthy cluster: want HEALTHY (unchanged), got %v", got)
	}
}

// TestMarkUnverifiedClusters_DisabledByConfig verifies the defer-exec-auth-
// probe early-return: when the feature flag is off, no cluster is touched
// even if it has an interactive exec plugin.
func TestMarkUnverifiedClusters_DisabledByConfig(t *testing.T) {
	cm := newTestCM(t)
	cm.appConfig = &config.Config{Embedded: false} // standalone — defer disabled
	cm.config = buildKubeconfigWithExec("ctx1", "u")
	cm.clusters = map[string]*Cluster{
		"ctx1": {ID: "ctx1", Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN},
	}

	cm.markUnverifiedClusters()

	if got := cm.clusters["ctx1"].Status; got != pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN {
		t.Errorf("feature disabled: cluster must stay UNKNOWN, got %v", got)
	}
}

// TestMarkUnverifiedClusters_NilAppConfig verifies the nil-appConfig guard
// in markUnverifiedClustersLocked.
func TestMarkUnverifiedClusters_NilAppConfig(t *testing.T) {
	cm := newTestCM(t)
	cm.appConfig = nil
	cm.config = buildKubeconfigWithExec("ctx1", "u")
	cm.clusters = map[string]*Cluster{
		"ctx1": {ID: "ctx1", Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN},
	}

	// Must not panic; cluster must remain UNKNOWN.
	cm.markUnverifiedClusters()

	if got := cm.clusters["ctx1"].Status; got != pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN {
		t.Errorf("nil appConfig: cluster must stay UNKNOWN, got %v", got)
	}
}

// TestRecordProbeResult_Healthy / _Unhealthy verify the public wrapper
// (wiring used by the ProbeCluster gRPC handler). Nil err → HEALTHY;
// non-nil err → UNHEALTHY with the error message preserved on the cluster.
func TestRecordProbeResult_Healthy(t *testing.T) {
	cm := newTestCM(t)
	cm.clusters = map[string]*Cluster{
		"c1": {ID: "c1", Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED},
	}

	cm.RecordProbeResult("c1", nil)

	if got := cm.clusters["c1"].Status; got != pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
		t.Errorf("nil err: want HEALTHY, got %v", got)
	}
}

func TestRecordProbeResult_Unhealthy(t *testing.T) {
	cm := newTestCM(t)
	cm.clusters = map[string]*Cluster{
		"c1": {ID: "c1", Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED},
	}

	probeErr := errors.New("probe failed: timeout")
	cm.RecordProbeResult("c1", probeErr)

	cluster := cm.clusters["c1"]
	if cluster.Status != pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY {
		t.Errorf("non-nil err: want UNHEALTHY, got %v", cluster.Status)
	}
	if cluster.ErrorMessage == "" {
		t.Errorf("non-nil err: ErrorMessage must be populated")
	}
}
