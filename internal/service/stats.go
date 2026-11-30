// stats.go implements StatsService — GetNodeStats, node-level resource
// statistics via the API server proxy to kubelet, with the caller's
// credentials and no cached state. GetClusterUsage (stats_usage.go) serves the
// metrics-store source, whose per-cluster cache lives in
// internal/core/metricsstore, not here; GetUsageHistory (stats_history.go)
// reads object histories from the same store. Graceful shutdown handled by
// gRPC server drain.
//
// Added: 2026-03-05
package service

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// StatsService implements gRPC StatsService: kubelet node statistics and the
// metrics-store usage of a cluster.
type StatsService struct {
	pbv1.UnimplementedStatsServiceServer // Required for gRPC forward compatibility

	clusterManager *kubernetes.ClusterManager
	kubeletClient  *kubernetes.KubeletStatsClient
	logger         *logpkg.Logger
	config         *config.KubeletStatsConfig

	// Set once by SetMetricsStore before serving.
	metricsStore   UsageStore
	accessRegistry *access.Registry
	// historyReadTimeout bounds GetUsageHistory's read of the object
	// (set by SetHistoryReadTimeout).
	historyReadTimeout time.Duration
}

// Compile-time interface check — fails if StatsService doesn't satisfy server interface.
var _ pbv1.StatsServiceServer = (*StatsService)(nil)

// NewStatsService creates a new StatsService instance.
func NewStatsService(
	clusterManager *kubernetes.ClusterManager,
	kubeletClient *kubernetes.KubeletStatsClient,
	logger *logpkg.Logger,
	cfg *config.KubeletStatsConfig,
) *StatsService {
	return &StatsService{
		clusterManager:     clusterManager,
		kubeletClient:      kubeletClient,
		logger:             logger,
		config:             cfg,
		historyReadTimeout: config.DefaultLifecycleConfig().MetricsStore.History.ReadTimeout,
	}
}

// GetNodeStats returns node-level resource statistics and per-pod breakdown.
// Proxies kubelet /stats/summary via Kubernetes API Server using caller credentials.
func (s *StatsService) GetNodeStats(ctx context.Context, req *pbv1.GetNodeStatsRequest) (*pbv1.GetNodeStatsResponse, error) {
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": req.GetClusterId(),
		"node_name":  req.GetNodeName(),
	}).Info("GetNodeStats request")

	// Validate required fields
	if req.GetClusterId() == "" {
		return nil, status.Error(codes.InvalidArgument, "cluster_id is required")
	}
	if req.GetNodeName() == "" {
		return nil, status.Error(codes.InvalidArgument, "node_name is required")
	}

	// Refuse resource access on a not-ready cluster (FailedPrecondition).
	if err := requireClusterReady(ctx, s.clusterManager, req.GetClusterId()); err != nil {
		return nil, err
	}

	// Apply request-level timeout (kubelet client applies its own inner timeout)
	ctx, cancel := context.WithTimeout(ctx, s.config.RequestTimeout)
	defer cancel()

	// Acquire clientset for the cluster (with impersonation)
	// Use KubeletTimeout as HTTP-level timeout — kubelet /stats/summary can be slow
	// on heavy nodes (500+ pods). Default GetClientForContext uses 10s which is insufficient.
	clientset, requestInfo, err := s.clusterManager.GetCallerClientWithTimeoutAndRequestInfo(
		ctx, req.GetClusterId(), s.config.KubeletTimeout,
	)
	if err != nil {
		return nil, statsClientError(err, req.GetClusterId())
	}

	// Fetch stats from kubelet via API Server proxy
	resp, err := s.kubeletClient.GetNodeStats(ctx, clientset, req.GetNodeName())
	if err != nil {
		clusterID := req.GetClusterId()
		failure := s.clusterManager.ClassifyAuthFailure(err, clusterID, requestInfo)
		s.clusterManager.ProjectDataPathAuthFailure(clusterID, failure)
		return nil, classifyKubeletGRPCError(err, req.GetClusterId())
	}

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": req.GetClusterId(),
		"node_name":  req.GetNodeName(),
		"pod_count":  len(resp.GetPods()),
	}).Info("GetNodeStats completed")

	return resp, nil
}

// statsClientError maps a failure to get the cluster's client. An unknown
// cluster keeps the documented InvalidArgument contract of GetNodeStats (k8sstatus
// alone would make it NotFound); a remote cluster whose credential or
// connection is unavailable gets that code instead.
func statsClientError(err error, clusterID string) error {
	code := codes.InvalidArgument
	if !errors.Is(err, kubernetes.ErrClusterContextNotFound) {
		code = k8sstatus.Code(err, clusterID, codes.InvalidArgument)
	}
	return status.Errorf(code, "invalid cluster_id %q: %v", clusterID, err)
}

// classifyKubeletGRPCError maps KubeletStatsError codes to gRPC status codes.
// A cluster 401 is neither Unauthenticated nor PermissionDenied (see
// k8sstatus), and an unclassified kubelet error keeps the code of its cause:
// a tunnel or transport failure is Unavailable, not Internal.
func classifyKubeletGRPCError(err error, clusterID string) error {
	var kubeletErr *kubernetes.KubeletStatsError
	if !errors.As(err, &kubeletErr) {
		// Defensive: KubeletStatsClient wraps every failure it returns in a
		// KubeletStatsError today, so this branch serves only other clients.
		return k8sstatus.Errorf(err, clusterID, "unexpected error: %v", err)
	}
	switch kubeletErr.Code {
	case kubernetes.ErrNodeNotFound:
		return status.Errorf(codes.NotFound, "%s", kubeletErr.Message)
	case kubernetes.ErrPermissionDenied:
		return status.Errorf(codes.PermissionDenied, "%s", kubeletErr.Message)
	case kubernetes.ErrUnauthorized:
		return status.Errorf(k8sstatus.UnauthorizedCode(clusterID), "%s", kubeletErr.Message)
	case kubernetes.ErrKubeletUnavailable:
		return status.Errorf(codes.Unavailable, "%s", kubeletErr.Message)
	case kubernetes.ErrTimeout:
		return status.Errorf(codes.DeadlineExceeded, "%s", kubeletErr.Message)
	default:
		// err, not Cause: err is never nil, and it unwraps to Cause.
		return k8sstatus.Errorf(err, clusterID, "%s", kubeletErr.Message)
	}
}
