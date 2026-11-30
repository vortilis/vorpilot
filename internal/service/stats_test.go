// stats_test.go contains unit tests for StatsService.
// Tests cover internal functions: classifyKubeletGRPCError and validation logic.
// Validation tests use nil deps (requests fail before ClusterManager is called).
// Full GetNodeStats flow is covered by integration tests against a real cluster.
//
// Follows auth_test.go pattern: concrete deps, unit tests for internal functions only.
package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// newTestStatsService returns a StatsService with nil deps for validation-only tests.
// This mirrors the auth_test.go pattern: clusterManager=nil is safe when the
// request fails validation before reaching the ClusterManager call.
func newTestStatsService() *StatsService {
	log, _ := logpkg.New(logpkg.DefaultConfig())
	cfg := &config.KubeletStatsConfig{
		RequestTimeout: 30 * time.Second,
		KubeletTimeout: 25 * time.Second,
	}
	return NewStatsService(nil, nil, log, cfg)
}

// ============================================================================
// TestStatsService_GetNodeStats_Validation
// ============================================================================

func TestStatsService_GetNodeStats_Validation(t *testing.T) {
	svc := newTestStatsService()
	ctx := context.Background()

	tests := []struct {
		name    string
		req     *pbv1.GetNodeStatsRequest
		wantErr codes.Code
	}{
		{
			name:    "missing cluster_id",
			req:     &pbv1.GetNodeStatsRequest{ClusterId: "", NodeName: "node-1"},
			wantErr: codes.InvalidArgument,
		},
		{
			name:    "missing node_name",
			req:     &pbv1.GetNodeStatsRequest{ClusterId: "spoke", NodeName: ""},
			wantErr: codes.InvalidArgument,
		},
		{
			name:    "both missing",
			req:     &pbv1.GetNodeStatsRequest{ClusterId: "", NodeName: ""},
			wantErr: codes.InvalidArgument,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := svc.GetNodeStats(ctx, tt.req)
			if err == nil {
				t.Fatal("Expected error, got nil")
			}
			st, ok := status.FromError(err)
			if !ok {
				t.Fatalf("Expected gRPC status error, got %T", err)
			}
			if st.Code() != tt.wantErr {
				t.Errorf("Expected code %v, got %v (msg: %s)", tt.wantErr, st.Code(), st.Message())
			}
		})
	}
}

// ============================================================================
// TestStatsService_ClassifyGRPCError
// ============================================================================

func TestStatsService_ClassifyGRPCError(t *testing.T) {
	tunnel := &url.Error{Op: "Get", URL: "https://r-1.tunnel.svc:443/api/v1/nodes/n/proxy/stats/summary", Err: errors.New("dial remote cluster through tunnel: dial timeout")}
	tests := []struct {
		name     string
		err      error
		cluster  string
		wantCode codes.Code
	}{
		{
			name:     "ErrUnauthorized on a direct cluster → codes.FailedPrecondition",
			err:      &kubernetes.KubeletStatsError{Code: kubernetes.ErrUnauthorized, Message: "cluster rejected the credentials"},
			wantCode: codes.FailedPrecondition,
		},
		{
			name:     "ErrUnauthorized on a remote cluster → codes.Unavailable",
			err:      &kubernetes.KubeletStatsError{Code: kubernetes.ErrUnauthorized, Message: "cluster rejected the credentials"},
			cluster:  "remote-449c19fd-50ce-488f-beb0-1176135ac909",
			wantCode: codes.Unavailable,
		},
		{
			name:     "ErrInternal caused by a tunnel transport failure → codes.Unavailable",
			err:      &kubernetes.KubeletStatsError{Code: kubernetes.ErrInternal, Message: "internal error", Cause: tunnel},
			wantCode: codes.Unavailable,
		},
		{
			name: "ErrInternal caused by a tunnel error only its classifier knows → codes.Unavailable",
			err: &kubernetes.KubeletStatsError{Code: kubernetes.ErrInternal, Message: "internal error",
				Cause: errTestTunnelInvalidated},
			wantCode: codes.Unavailable,
		},
		{
			name:     "ErrNodeNotFound → codes.NotFound",
			err:      &kubernetes.KubeletStatsError{Code: kubernetes.ErrNodeNotFound, Message: "node not found"},
			wantCode: codes.NotFound,
		},
		{
			name:     "ErrPermissionDenied → codes.PermissionDenied",
			err:      &kubernetes.KubeletStatsError{Code: kubernetes.ErrPermissionDenied, Message: "permission denied"},
			wantCode: codes.PermissionDenied,
		},
		{
			name:     "ErrKubeletUnavailable → codes.Unavailable",
			err:      &kubernetes.KubeletStatsError{Code: kubernetes.ErrKubeletUnavailable, Message: "kubelet unavailable"},
			wantCode: codes.Unavailable,
		},
		{
			name:     "ErrTimeout → codes.DeadlineExceeded",
			err:      &kubernetes.KubeletStatsError{Code: kubernetes.ErrTimeout, Message: "timed out"},
			wantCode: codes.DeadlineExceeded,
		},
		{
			name:     "ErrInternal → codes.Internal",
			err:      &kubernetes.KubeletStatsError{Code: kubernetes.ErrInternal, Message: "internal error"},
			wantCode: codes.Internal,
		},
		{
			name:     "unknown error (not KubeletStatsError) → codes.Internal",
			err:      fmt.Errorf("unknown error"),
			wantCode: codes.Internal,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := tt.cluster
			if cluster == "" {
				cluster = "prod"
			}
			grpcErr := classifyKubeletGRPCError(tt.err, cluster)
			st, ok := status.FromError(grpcErr)
			if !ok {
				t.Fatalf("Expected gRPC status error, got %T", grpcErr)
			}
			if st.Code() != tt.wantCode {
				t.Errorf("Expected code %v, got %v", tt.wantCode, st.Code())
			}
		})
	}
}

// TestStatsClientError pins the client-acquisition contract: an unknown cluster
// stays InvalidArgument (as documented and asserted by the integration suite),
// while an unavailable remote credential is Unavailable.
func TestStatsClientError(t *testing.T) {
	for _, tt := range []struct {
		name    string
		err     error
		cluster string
		want    codes.Code
	}{
		{"unknown cluster", fmt.Errorf("get client: %w", kubernetes.ErrClusterContextNotFound), "nonexistent", codes.InvalidArgument},
		{"unavailable remote credential", fmt.Errorf("resolve: %w", errTestCredentialUnavailable), "remote-449c19fd-50ce-488f-beb0-1176135ac909", codes.Unavailable},
		{"unrecognized failure", errors.New("boom"), "prod", codes.InvalidArgument},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := status.Code(statsClientError(tt.err, tt.cluster)); got != tt.want {
				t.Fatalf("statsClientError() code = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGetNodeStats_UnknownClusterIsInvalidArgument(t *testing.T) {
	svc, _, _, _ := newStatsServiceWithTransport(t, &fakeRoundTripper{statusCode: http.StatusOK})
	_, err := svc.GetNodeStats(context.Background(), &pbv1.GetNodeStatsRequest{ClusterId: "nonexistent-cluster", NodeName: "node-1"})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("GetNodeStats code for an unknown cluster = %v, want InvalidArgument: %v", status.Code(err), err)
	}
}

// ============================================================================
// TestStatsService_CompileTimeCheck
// ============================================================================

func TestStatsService_ImplementsInterface(t *testing.T) {
	// Verify that the compile-time check var _ pbv1.StatsServiceServer = (*StatsService)(nil)
	// is effectively enforced. If StatsService doesn't implement the interface,
	// the package won't compile at all — this test documents that intent.
	var _ pbv1.StatsServiceServer = (*StatsService)(nil)
}

// ============================================================================
// GetNodeStats data-plane sign-in-expiry seam (classify-then-act)
// ============================================================================

// recordingPool implements the (widened) InformerPoolInterface and
// counts SuspendCluster calls — the observation point for the data-plane seam.
type recordingPool struct {
	suspendCalls map[string]int
}

func (r *recordingPool) InvalidateCluster(clusterID string) error { return nil }
func (r *recordingPool) ResumeCluster(clusterID string)           {}
func (r *recordingPool) IsSuspended(clusterName string) bool      { return false }

func (r *recordingPool) SuspendCluster(clusterName string) error {
	if r.suspendCalls == nil {
		r.suspendCalls = map[string]int{}
	}
	r.suspendCalls[clusterName]++
	return nil
}

// fakeRoundTripper returns a canned HTTP response (or transport error) so the
// real KubeletStatsClient.GetNodeStats produces a deterministic kubelet error
// WITHOUT a live API server. It is installed on the CM's embeddedRestConfig
// transport, which GetRestConfigForContext returns as-is (cluster_client.go:415),
// so the kubelet proxy GET hits this transport.
type fakeRoundTripper struct {
	statusCode int
	err        error
}

func (f *fakeRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if f.err != nil {
		return nil, f.err
	}
	body := ""
	if f.statusCode == http.StatusUnauthorized || f.statusCode == http.StatusForbidden {
		reason := metav1.StatusReasonUnauthorized
		message := "Unauthorized"
		if f.statusCode == http.StatusForbidden {
			reason = metav1.StatusReasonForbidden
			message = "nodes/proxy is forbidden for the impersonated user"
		}
		s := &metav1.Status{
			TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"},
			Status:   metav1.StatusFailure,
			Code:     int32(f.statusCode),
			Reason:   reason,
			Message:  message,
		}
		body = statusJSON(s)
	}
	return &http.Response{
		StatusCode: f.statusCode,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}, nil
}

func statusJSON(s *metav1.Status) string {
	return fmt.Sprintf(`{"kind":"Status","apiVersion":"v1","status":"%s","message":"%s","reason":"%s","code":%d}`,
		s.Status, s.Message, s.Reason, s.Code)
}

// newStatsServiceWithTransport builds a StatsService backed by a real
// KubeletStatsClient over a CM whose embedded rest.Config uses rt as its
// transport, plus a recording pool injected on the CM (the seam observation
// point). Returns the service, the recording pool, and clusterID.
func newStatsServiceWithConfig(t *testing.T, restCfg *rest.Config) (*StatsService, *recordingPool, *kubernetes.ClusterManager, string) {
	t.Helper()
	const clusterID = "c1"

	cm, err := kubernetes.NewClusterManagerWithConfig(restCfg, clusterID)
	if err != nil {
		t.Fatalf("NewClusterManagerWithConfig: %v", err)
	}
	t.Cleanup(func() { _ = cm.Stop() })
	recPool := &recordingPool{}
	cm.SetDependencies(nil, recPool, nil, nil) // seam observes cm.informerPool

	log, _ := logpkg.New(logpkg.DefaultConfig())
	cfg := &config.KubeletStatsConfig{
		RequestTimeout: 30 * time.Second,
		KubeletTimeout: 25 * time.Second,
	}
	kubeletClient := kubernetes.NewKubeletStatsClient(log, cfg)
	return NewStatsService(cm, kubeletClient, log, cfg), recPool, cm, clusterID
}

func newStatsServiceWithTransport(t *testing.T, rt http.RoundTripper) (*StatsService, *recordingPool, *kubernetes.ClusterManager, string) {
	t.Helper()
	return newStatsServiceWithConfig(t, &rest.Config{Host: "https://localhost:6443", Transport: rt})
}

func TestGetNodeStats_BaseUnauthorizedProjectsCauseWithoutSoftHold(t *testing.T) {
	svc, recPool, cm, clusterID := newStatsServiceWithTransport(t, &fakeRoundTripper{statusCode: http.StatusUnauthorized})
	cm.RecordProbeResult(clusterID, nil)

	_, err := svc.GetNodeStats(context.Background(), &pbv1.GetNodeStatsRequest{
		ClusterId: clusterID,
		NodeName:  "node-1",
	})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("GetNodeStats code on a direct-cluster 401 = %v, want FailedPrecondition (neither sign-out nor missing RBAC): %v", status.Code(err), err)
	}
	if recPool.suspendCalls[clusterID] != 0 {
		t.Fatalf("SuspendCluster(%q) calls = %d, want 0 (base credentials remain retryable)",
			clusterID, recPool.suspendCalls[clusterID])
	}
	cluster, getErr := cm.GetCluster(clusterID)
	if getErr != nil {
		t.Fatal(getErr)
	}
	if cluster.Status != pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY ||
		cluster.Reason != pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED ||
		!strings.Contains(cluster.ErrorMessage, "Unauthorized") || cm.IsBackgroundPaused(clusterID) {
		t.Fatalf("base 401 projection = cluster %+v paused=%v", cluster, cm.IsBackgroundPaused(clusterID))
	}
}

func TestGetNodeStats_ImpersonatedForbiddenHasNoGlobalSideEffects(t *testing.T) {
	restCfg := &rest.Config{
		Host:        "https://localhost:6443",
		Transport:   &fakeRoundTripper{statusCode: http.StatusForbidden},
		Impersonate: rest.ImpersonationConfig{Groups: []string{"viewer"}},
	}
	svc, recPool, cm, clusterID := newStatsServiceWithConfig(t, restCfg)
	cm.RecordProbeResult(clusterID, nil)
	before, _ := cm.GetCluster(clusterID)

	_, err := svc.GetNodeStats(context.Background(), &pbv1.GetNodeStatsRequest{ClusterId: clusterID, NodeName: "node-1"})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("GetNodeStats code = %v, want PermissionDenied: %v", status.Code(err), err)
	}
	after, _ := cm.GetCluster(clusterID)
	if recPool.suspendCalls[clusterID] != 0 || cm.IsBackgroundPaused(clusterID) ||
		after.Status != before.Status || after.Reason != before.Reason || after.ErrorMessage != before.ErrorMessage {
		t.Fatalf("impersonated 403 changed global state: before=%+v after=%+v suspends=%d paused=%v",
			before, after, recPool.suspendCalls[clusterID], cm.IsBackgroundPaused(clusterID))
	}
}

func TestGetNodeStats_ExplicitSignInSentinelStillFiresSoftHold(t *testing.T) {
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "nodes/proxy"}, "node-1", errors.New("denied"))
	explicit := errors.Join(kubernetes.NewSignInExpiredError(), forbidden)
	svc, recPool, cm, clusterID := newStatsServiceWithTransport(t, &fakeRoundTripper{err: explicit})
	cm.RecordProbeResult(clusterID, nil)

	_, err := svc.GetNodeStats(context.Background(), &pbv1.GetNodeStatsRequest{ClusterId: clusterID, NodeName: "node-1"})
	if err == nil {
		t.Fatal("expected explicit sign-in error")
	}
	if recPool.suspendCalls[clusterID] != 1 || !cm.IsBackgroundPaused(clusterID) {
		t.Fatalf("explicit sign-in sentinel did not soft-hold: suspends=%d paused=%v",
			recPool.suspendCalls[clusterID], cm.IsBackgroundPaused(clusterID))
	}
}

// TestGetNodeStats_TransientError_NoSoftHold: a transient kubelet error (a plain
// transport failure, NOT IsSignInExpired) does NOT fire the seam (the
// false-positive-red guard).
func TestGetNodeStats_TransientError_NoSoftHold(t *testing.T) {
	svc, recPool, _, clusterID := newStatsServiceWithTransport(t,
		&fakeRoundTripper{err: fmt.Errorf("dial tcp 127.0.0.1:6443: connect: connection refused")})

	_, err := svc.GetNodeStats(context.Background(), &pbv1.GetNodeStatsRequest{
		ClusterId: clusterID,
		NodeName:  "node-1",
	})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("GetNodeStats code on a transport failure = %v, want Unavailable: %v", status.Code(err), err)
	}
	if recPool.suspendCalls[clusterID] != 0 {
		t.Fatalf("SuspendCluster(%q) calls = %d, want 0 (transient error must NOT fire the seam)",
			clusterID, recPool.suspendCalls[clusterID])
	}
}
