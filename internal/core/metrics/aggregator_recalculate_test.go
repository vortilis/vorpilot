// aggregator_recalculate_test.go — unit tests for MetricsAggregator.onPollerError
// auth projection. They cover base credential health, request-local impersonated
// Forbidden, and preservation of subscription-degradation forwarding.
package metrics

import (
	"errors"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// recordingSeamPool implements the (widened) InformerPoolInterface
// and counts SuspendCluster calls — the data-plane seam observation point. It is
// injected on the CM via SetDependencies so the seam (which calls
// cm.informerPool.SuspendCluster) is observable, NOT the aggregator's
// own informerPool.
type recordingSeamPool struct {
	suspendCalls map[string]int
}

func (r *recordingSeamPool) InvalidateCluster(clusterID string) error { return nil }
func (r *recordingSeamPool) ResumeCluster(clusterID string)           {}
func (r *recordingSeamPool) IsSuspended(clusterName string) bool      { return false }

func (r *recordingSeamPool) SuspendCluster(clusterName string) error {
	if r.suspendCalls == nil {
		r.suspendCalls = map[string]int{}
	}
	r.suspendCalls[clusterName]++
	return nil
}

// newRecordingAggregator builds a MetricsAggregator whose held clusterManager has
// a recording pool wired in via SetDependencies (the seam observation point), so
// onPollerError's classify-then-act is exercised end-to-end. ClusterName is
// "test-cluster" (matches newTestClusterManager).
func newRecordingAggregator(t *testing.T) (*MetricsAggregator, *recordingSeamPool, *kubernetes.ClusterManager) {
	t.Helper()
	logger := newTestLogger(t)
	cm := newTestClusterManager()
	t.Cleanup(func() { _ = cm.Stop() })
	recPool := &recordingSeamPool{}
	cm.SetDependencies(nil, recPool, nil, nil)

	cfg := DefaultMetricsAggregatorConfig("test-cluster")
	agg, err := NewMetricsAggregator(cfg, newTestInformerPool(t), cm, newTestPollerPool(t), logger)
	if err != nil {
		t.Fatalf("NewMetricsAggregator: %v", err)
	}
	return agg, recPool, cm
}

func TestOnPollerError_BaseCredentialFailureProjectsHealthAndStillForwards(t *testing.T) {
	agg, recPool, cm := newRecordingAggregator(t)
	cm.RecordProbeResult("test-cluster", nil)

	var forwardCalls int
	agg.SetOnMetricsError(func(e error) { forwardCalls++ }) // production install path

	agg.onPollerError(apierrors.NewUnauthorized("expired"))

	if recPool.suspendCalls["test-cluster"] != 0 {
		t.Fatalf("SuspendCluster calls = %d, want 0 (base failure must not user-gate retries)",
			recPool.suspendCalls["test-cluster"])
	}
	cluster, err := cm.GetCluster("test-cluster")
	if err != nil {
		t.Fatal(err)
	}
	if cluster.Status != pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY ||
		cluster.Reason != pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED ||
		cluster.ErrorMessage != "expired" || cm.IsBackgroundPaused("test-cluster") {
		t.Fatalf("base failure projection = cluster %+v paused=%v", cluster, cm.IsBackgroundPaused("test-cluster"))
	}
	if forwardCalls != 1 {
		t.Fatalf("onMetricsError forward calls = %d, want 1 (STILL forwards)", forwardCalls)
	}
}

// TestOnPollerError_TransientError_NoSoftHold_StillForwards: a non-IsSignInExpired
// poller error does NOT fire the seam but STILL forwards to onMetricsError — the
// load-bearing subscription-degradation carry-forward guard.
func TestOnPollerError_TransientError_NoSoftHold_StillForwards(t *testing.T) {
	agg, recPool, _ := newRecordingAggregator(t)

	var forwardCalls int
	agg.SetOnMetricsError(func(e error) { forwardCalls++ })

	agg.onPollerError(errors.New("transient timeout"))

	if recPool.suspendCalls["test-cluster"] != 0 {
		t.Fatalf("SuspendCluster calls = %d, want 0 (transient error must NOT fire the seam)",
			recPool.suspendCalls["test-cluster"])
	}
	if forwardCalls != 1 {
		t.Fatalf("onMetricsError forward calls = %d, want 1 (STILL forwards on transient)", forwardCalls)
	}
}

func TestOnPollerError_ProfileImpersonationForbiddenIsRequestLocal(t *testing.T) {
	logger := newTestLogger(t)
	cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{
		Host:        "https://localhost:6443",
		Impersonate: rest.ImpersonationConfig{UID: "viewer-uid"},
	}, "test-cluster")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cm.Stop() })
	recPool := &recordingSeamPool{}
	cm.SetDependencies(nil, recPool, nil, nil)
	cm.RecordProbeResult("test-cluster", nil)
	cfg := DefaultMetricsAggregatorConfig("test-cluster")
	agg, err := NewMetricsAggregator(cfg, newTestInformerPool(t), cm, newTestPollerPool(t), logger)
	if err != nil {
		t.Fatal(err)
	}

	agg.onPollerError(apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "p1", errors.New("denied")))
	cluster, _ := cm.GetCluster("test-cluster")
	if recPool.suspendCalls["test-cluster"] != 0 || cm.IsBackgroundPaused("test-cluster") ||
		cluster.Status != pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
		t.Fatalf("configured impersonation 403 changed global state: cluster=%+v suspends=%d paused=%v",
			cluster, recPool.suspendCalls["test-cluster"], cm.IsBackgroundPaused("test-cluster"))
	}
}
