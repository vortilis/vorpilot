// Package service - upgrade.go: UpgradeService, the upgrade-readiness check of
// a cluster (internal/core/upgrade). It reads with the caller's credentials —
// on Server as the impersonated user, through the cluster visibility gate of
// GetExecRestConfig — and keeps nothing between calls. A check is bounded in
// time and the checks one process runs at once are bounded too: each lists
// pods, nodes, volumes and the releases' records, and asks a few kubelets for
// their metrics through the API server, which costs the API server.
package service

import (
	"context"
	"errors"
	"io"
	"net/url"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	clientset "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/helm"
	"vortilis.com/vorpilot/internal/core/upgrade"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Bounds of the upgrade check.
const (
	// upgradeBudget bounds one call, the wait for a slot included: under the
	// 60s idle timeout common in front of a server, so a slow cluster answers
	// partial rather than not at all.
	upgradeBudget = 45 * time.Second
	// upgradeCollectorTimeout bounds each collector within the budget.
	upgradeCollectorTimeout = 30 * time.Second
	// upgradeConcurrentChecks bounds the checks one process runs at once, and
	// upgradeQueueWait how long a call waits for its turn (out of the budget).
	upgradeConcurrentChecks = 2
	upgradeQueueWait        = 10 * time.Second
	// The check's own client rate: client-go's default (5 QPS) would spend
	// most of the budget waiting on the limiter for a few hundred releases.
	upgradeQPS   = 50
	upgradeBurst = 100
)

// upgradeClusterManager is what UpgradeService needs of the ClusterManager.
type upgradeClusterManager interface {
	GetExecRestConfig(ctx context.Context, contextName string, intent kubernetes.ExecIntent) (*rest.Config, error)
	helm.Resolver
}

// UpgradeService implements pbv1.UpgradeServiceServer.
type UpgradeService struct {
	pbv1.UnimplementedUpgradeServiceServer

	clusterManager upgradeClusterManager
	accessRegistry *access.Registry // nil without one: no namespace-by-namespace Helm read
	logger         *logpkg.Logger
	checks         chan struct{}
	now            func() time.Time
}

// NewUpgradeService returns the service; registry may be nil.
func NewUpgradeService(clusterManager upgradeClusterManager, registry *access.Registry, logger *logpkg.Logger) *UpgradeService {
	return &UpgradeService{
		clusterManager: clusterManager, accessRegistry: registry, logger: logger,
		checks: make(chan struct{}, upgradeConcurrentChecks), now: time.Now,
	}
}

// CheckUpgradeReadiness implements pbv1.UpgradeServiceServer.
func (s *UpgradeService) CheckUpgradeReadiness(ctx context.Context, req *pbv1.CheckUpgradeReadinessRequest) (*pbv1.CheckUpgradeReadinessResponse, error) {
	clusterID := req.GetClusterId()
	if clusterID == "" {
		return nil, status.Error(codes.InvalidArgument, "cluster_id is required")
	}
	// The Background intent, as every read: a check never pops an exec
	// plugin's sign-in.
	config, err := s.clusterManager.GetExecRestConfig(ctx, clusterID, kubernetes.ExecIntentBackground)
	if err != nil {
		return nil, k8sstatus.Errorf(err, clusterID, "failed to get client config for cluster %s: %v", clusterID, err)
	}
	ctx, cancel := context.WithTimeout(ctx, upgradeBudget)
	defer cancel()
	if err := s.acquire(ctx); err != nil {
		return nil, err
	}
	defer func() { <-s.checks }()

	support, err := upgrade.LoadSupport()
	if err != nil {
		return nil, status.Errorf(codes.Internal, "upgrade data: %v", err)
	}
	sources, err := s.sources(clusterID, config)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create clients for cluster %s: %v", clusterID, err)
	}
	report, err := upgrade.Check(ctx, sources, support, upgrade.Options{Now: s.now(), CollectorTimeout: upgradeCollectorTimeout})
	if err != nil {
		if errors.Is(err, upgrade.ErrVersionUnreadable) {
			return nil, status.Errorf(codes.FailedPrecondition, "cluster %s: %v", clusterID, err)
		}
		return nil, k8sstatus.Errorf(err, clusterID, "failed to check cluster %s: %v", clusterID, err)
	}
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster": clusterID, "version": report.Server.Git, "platform": report.Platform,
		"steps": len(report.Steps), "findings": len(report.Findings),
	}).Debug("Checked upgrade readiness")
	return upgradeResponse(report), nil
}

// acquire waits for a check slot, at most upgradeQueueWait.
func (s *UpgradeService) acquire(ctx context.Context) error {
	timer := time.NewTimer(upgradeQueueWait)
	defer timer.Stop()
	select {
	case s.checks <- struct{}{}:
		return nil
	case <-timer.C:
		return status.Error(codes.Unavailable, "too many upgrade checks are running; try again shortly")
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	}
}

// sources builds the check's clients over a copy of the caller's config: the
// check's own rate, protobuf for the typed lists.
func (s *UpgradeService) sources(clusterID string, config *rest.Config) (upgrade.Sources, error) {
	base := rest.CopyConfig(config)
	base.QPS, base.Burst = upgradeQPS, upgradeBurst
	typed := rest.CopyConfig(base)
	typed.ContentType = "application/vnd.kubernetes.protobuf"
	typed.AcceptContentTypes = "application/vnd.kubernetes.protobuf,application/json"
	core, err := clientset.NewForConfig(typed)
	if err != nil {
		return upgrade.Sources{}, err
	}
	meta, err := metadata.NewForConfig(base)
	if err != nil {
		return upgrade.Sources{}, err
	}
	reader, err := helm.NewReader(clusterID, base, s.clusterManager, helmReadableNamespaces(s.accessRegistry, clusterID))
	if err != nil {
		return upgrade.Sources{}, err
	}
	return upgrade.Sources{Core: core, Metadata: meta, Raw: rawGetter(core.Discovery().RESTClient()), Helm: reader}, nil
}

// rawGetter GETs absolute paths with client.
func rawGetter(client rest.Interface) upgrade.RawGetter {
	return func(ctx context.Context, path string, params url.Values, accept string) (io.ReadCloser, error) {
		request := client.Get().AbsPath(path).SetHeader("Accept", accept)
		for key, values := range params {
			for _, value := range values {
				request = request.Param(key, value)
			}
		}
		return request.Stream(ctx)
	}
}
