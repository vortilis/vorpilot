// cluster_ready_test.go — coverage for the readiness gate:
// the pure clusterAccessBlockedStatus predicate, the requireClusterReady helper
// (nil-CM / absent / UNHEALTHY / HEALTHY), and representative per-RPC wiring
// (streaming WatchResources + unary GetResource) proving the gate rejects a
// not-ready cluster with FailedPrecondition before any client/informer work.
package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/core/printers"
	"vortilis.com/vorpilot/internal/core/subscription"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/pkg/logger"
)

// TestClusterAccessBlockedStatus exhaustively covers the predicate: reject the two
// not-ready states, allow HEALTHY and the transient UNKNOWN.
func TestClusterAccessBlockedStatus(t *testing.T) {
	cases := []struct {
		status pbv1.ClusterStatus
		want   bool
	}{
		{pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN, false},
		{pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, false},
		{pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, true},
		{pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, true},
	}
	for _, c := range cases {
		if got := clusterAccessBlockedStatus(c.status); got != c.want {
			t.Errorf("clusterAccessBlockedStatus(%s) = %v, want %v", c.status, got, c.want)
		}
	}
}

// TestRequireClusterReady_NilCM: embedded / no ClusterManager → always allowed.
func TestRequireClusterReady_NilCM(t *testing.T) {
	if err := requireClusterReady(context.Background(), nil, "any"); err != nil {
		t.Fatalf("nil CM must be allowed (nil), got %v", err)
	}
}

// TestRequireClusterReady_Statuses drives the helper against a real CM: absent →
// allowed; UNHEALTHY → FailedPrecondition; HEALTHY → allowed.
func TestRequireClusterReady_Statuses(t *testing.T) {
	cm, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("NewClusterManager: %v", err)
	}
	clusters := cm.ListClusters()
	if len(clusters) == 0 {
		t.Skip("no clusters in local kubeconfig — requires at least one registered cluster")
	}
	name := clusters[0].Context

	// Absent cluster → allowed (left to existing not-found handling).
	if err := requireClusterReady(context.Background(), cm, "definitely-absent-cluster-phase4"); err != nil {
		t.Fatalf("absent cluster must be allowed (nil), got %v", err)
	}

	// UNHEALTHY → FailedPrecondition.
	cm.RecordProbeResult(name, errors.New("down"))
	err = requireClusterReady(context.Background(), cm, name)
	if err == nil {
		t.Fatalf("UNHEALTHY cluster must be rejected")
	}
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("want FailedPrecondition, got %s (%v)", status.Code(err), err)
	}

	// HEALTHY → allowed.
	cm.RecordProbeResult(name, nil)
	if err := requireClusterReady(context.Background(), cm, name); err != nil {
		t.Fatalf("HEALTHY cluster must be allowed (nil), got %v", err)
	}
}

// readyTestCluster builds a real CM from the local kubeconfig and returns the
// first cluster's context name forced to UNHEALTHY (not ready), or skips.
func readyTestCluster(t *testing.T) (*kubernetes.ClusterManager, string) {
	t.Helper()
	cm, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("NewClusterManager: %v", err)
	}
	clusters := cm.ListClusters()
	if len(clusters) == 0 {
		t.Skip("no clusters in local kubeconfig")
	}
	name := clusters[0].Context
	cm.RecordProbeResult(name, errors.New("down")) // → UNHEALTHY (not ready)
	return cm, name
}

// TestWatchResources_RejectsNotReadyCluster: the streaming-RPC wiring — a
// subscription to a not-ready cluster is rejected with FailedPrecondition and NO
// updates are sent (no informer/subscription created).
func TestWatchResources_RejectsNotReadyCluster(t *testing.T) {
	cm, name := readyTestCluster(t)

	testLogger, err := logger.New(&logger.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	informerPool := informer.NewInformerPool(nil, cm, testLogger)
	pollerPool := metrics.NewMetricsPollerPool(nil, testLogger)
	sm := subscription.NewSubscriptionManager(informerPool, pollerPool, nil, nil, nil, testLogger)
	t.Cleanup(func() { _ = sm.Stop() })
	ws := NewWatchService(sm, printers.NewRegistry(printers.NewFallbackExtractor(true)), cm, nil, 30*time.Second, testLogger)

	mockStream := &MockWatchResourcesServer{ctx: context.Background()}
	err = ws.WatchResources(&pbv1.WatchResourcesRequest{ClusterId: name, ResourceType: "pods"}, mockStream)
	if err == nil {
		t.Fatalf("WatchResources on a not-ready cluster must be rejected")
	}
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("want FailedPrecondition, got %s (%v)", status.Code(err), err)
	}
	if len(mockStream.updates) != 0 {
		t.Fatalf("rejected subscription must not send updates, got %d", len(mockStream.updates))
	}
}

// TestGetResource_RejectsNotReadyCluster: the unary-RPC wiring — GetResource on a
// not-ready cluster returns FailedPrecondition (and never builds a client).
func TestGetResource_RejectsNotReadyCluster(t *testing.T) {
	cm, name := readyTestCluster(t)

	testLogger, err := logger.New(&logger.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	api := NewApiService(cm, testLogger)
	_, err = api.GetResource(context.Background(), &pbv1.GetResourceRequest{
		Resource: &pbv1.ResourceIdentifier{ClusterId: name, ResourceType: "pods", Name: "x"},
	})
	if err == nil {
		t.Fatalf("GetResource on a not-ready cluster must be rejected")
	}
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("want FailedPrecondition, got %s (%v)", status.Code(err), err)
	}
}
