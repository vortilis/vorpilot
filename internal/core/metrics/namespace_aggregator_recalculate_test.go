// namespace_aggregator_recalculate_test.go — unit test for
// NamespaceMetricsAggregator.onPollerError auth projection. A base credential
// failure updates cluster health without a user-gated soft-hold; transient errors
// remain local. Reuses recordingSeamPool (aggregator_recalculate_test.go).
package metrics

import (
	"errors"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes"
)

func newRecordingNamespaceAggregator(t *testing.T) (*NamespaceMetricsAggregator, *recordingSeamPool, *kubernetes.ClusterManager) {
	t.Helper()
	logger := newTestLogger(t)
	cm := newTestClusterManager()
	recPool := &recordingSeamPool{}
	cm.SetDependencies(nil, recPool, nil, nil)

	cfg := &NamespaceMetricsAggregatorConfig{ClusterName: "test-cluster"}
	agg, err := NewNamespaceMetricsAggregator(cfg, newTestInformerPool(t), cm, newTestPollerPool(t), logger)
	if err != nil {
		t.Fatalf("NewNamespaceMetricsAggregator: %v", err)
	}
	return agg, recPool, cm
}

func TestNamespaceOnPollerError_BaseCredentialFailureProjectsHealth(t *testing.T) {
	t.Run("positive 401 projects base health", func(t *testing.T) {
		agg, recPool, cm := newRecordingNamespaceAggregator(t)
		cm.RecordProbeResult("test-cluster", nil)
		agg.onPollerError(apierrors.NewUnauthorized("expired"))
		cluster, err := cm.GetCluster("test-cluster")
		if err != nil {
			t.Fatal(err)
		}
		if recPool.suspendCalls["test-cluster"] != 0 || cm.IsBackgroundPaused("test-cluster") ||
			cluster.Status != pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY ||
			cluster.Reason != pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED || cluster.ErrorMessage != "expired" {
			t.Fatalf("base projection = cluster=%+v suspends=%d paused=%v", cluster,
				recPool.suspendCalls["test-cluster"], cm.IsBackgroundPaused("test-cluster"))
		}
	})

	t.Run("transient error does not fire the seam", func(t *testing.T) {
		agg, recPool, _ := newRecordingNamespaceAggregator(t)
		agg.onPollerError(errors.New("transient timeout"))
		if recPool.suspendCalls["test-cluster"] != 0 {
			t.Fatalf("SuspendCluster calls = %d, want 0", recPool.suspendCalls["test-cluster"])
		}
	})
}

// TestNamespaceOnPollerError_StillForwardsToOnMetricsError is a regression guard:
// the data-plane auth seam is ADDITIVE, so onPollerError must STILL forward
// to the installed onMetricsError callback in BOTH the seam-firing (401) and
// transient paths. Asserted by call count so a future edit that drops the forward
// (subscription-degradation signal lost) fails the test — not just a non-nil check.
func TestNamespaceOnPollerError_StillForwardsToOnMetricsError(t *testing.T) {
	t.Run("positive 401 projects AND still forwards", func(t *testing.T) {
		agg, recPool, _ := newRecordingNamespaceAggregator(t)
		var forwardCalls int
		agg.SetOnMetricsError(func(error) { forwardCalls++ })

		agg.onPollerError(apierrors.NewUnauthorized("expired"))

		if recPool.suspendCalls["test-cluster"] != 0 {
			t.Fatalf("SuspendCluster calls = %d, want 0 for base credentials", recPool.suspendCalls["test-cluster"])
		}
		if forwardCalls != 1 {
			t.Fatalf("onMetricsError forward calls = %d, want 1 (STILL forwards on 401)", forwardCalls)
		}
	})

	t.Run("transient — no seam but still forwards", func(t *testing.T) {
		agg, recPool, _ := newRecordingNamespaceAggregator(t)
		var forwardCalls int
		agg.SetOnMetricsError(func(error) { forwardCalls++ })

		agg.onPollerError(errors.New("transient timeout"))

		if recPool.suspendCalls["test-cluster"] != 0 {
			t.Fatalf("SuspendCluster calls = %d, want 0", recPool.suspendCalls["test-cluster"])
		}
		if forwardCalls != 1 {
			t.Fatalf("onMetricsError forward calls = %d, want 1 (STILL forwards on transient)", forwardCalls)
		}
	})
}
