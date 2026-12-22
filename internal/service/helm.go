// Package service - helm.go: HelmService, the Helm releases of a cluster:
// the reads (core/helm), here; the operations, in helm_ops.go. Every read
// takes the release Secrets with
// the caller's credentials — on Server as the impersonated user, through the
// cluster visibility gate of GetExecRestConfig — and keeps nothing: reading a
// release is reading a Secret, and the record holds the chart and the values.
// The values are never logged.
package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/helm"
	"vortilis.com/vorpilot/internal/core/helm/ops"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// helmClusterManager is what HelmService needs of the ClusterManager.
type helmClusterManager interface {
	GetExecRestConfig(ctx context.Context, contextName string, intent kubernetes.ExecIntent) (*rest.Config, error)
	GetExecRestConfigLongLived(ctx context.Context, contextName string, intent kubernetes.ExecIntent) (*rest.Config, error)
	helm.Resolver
}

var helmSecretsGVR = schema.GroupVersionResource{Version: "v1", Resource: "secrets"}

// HelmService implements pbv1.HelmServiceServer.
type HelmService struct {
	pbv1.UnimplementedHelmServiceServer

	clusterManager helmClusterManager
	accessRegistry *access.Registry // nil without one (Server CE): no namespace-by-namespace read
	logger         *logpkg.Logger
	ops            helmOps
	sources        *helmSources // nil: no chart sources (tests)
}

// HelmServiceOption configures a HelmService.
type HelmServiceOption func(*HelmService)

// WithHelmOperationTimeout bounds one operation (0 keeps the default).
func WithHelmOperationTimeout(timeout time.Duration) HelmServiceOption {
	return func(s *HelmService) {
		if timeout > 0 {
			s.ops.timeout = timeout
		}
	}
}

// NewHelmService returns the service; registry may be nil. It learns once
// where this Scout runs, to refuse operations on its own release.
func NewHelmService(clusterManager helmClusterManager, registry *access.Registry, logger *logpkg.Logger, options ...HelmServiceOption) *HelmService {
	s := &HelmService{
		clusterManager: clusterManager, accessRegistry: registry, logger: logger,
		ops: helmOps{self: helm.DetectSelf(), timeout: ops.DefaultTimeout, running: map[string]struct{}{}, ended: map[string]int{}},
	}
	for _, option := range options {
		option(s)
	}
	return s
}

// reader builds the caller's reader of clusterID. The Background intent, as
// GetResource: a read never pops an exec plugin's sign-in.
func (s *HelmService) reader(ctx context.Context, clusterID string) (*helm.Reader, error) {
	if clusterID == "" {
		return nil, status.Error(codes.InvalidArgument, "cluster_id is required")
	}
	config, err := s.clusterManager.GetExecRestConfig(ctx, clusterID, kubernetes.ExecIntentBackground)
	if err != nil {
		return nil, k8sstatus.Errorf(err, clusterID, "failed to get client config for cluster %s: %v", clusterID, err)
	}
	reader, err := helm.NewReader(clusterID, config, s.clusterManager, s.readableNamespaces(clusterID))
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create clients for cluster %s: %v", clusterID, err)
	}
	return reader, nil
}

// readableNamespaces lists where the caller may read Secrets, for a caller
// refused cluster-wide; nil without an access registry.
func (s *HelmService) readableNamespaces(clusterID string) helm.ReadableNamespaces {
	return helmReadableNamespaces(s.accessRegistry, clusterID)
}

// helmReadableNamespaces lists where the caller may read release Secrets in
// clusterID, for a caller refused cluster-wide; nil without a registry.
func helmReadableNamespaces(registry *access.Registry, clusterID string) helm.ReadableNamespaces {
	if registry == nil {
		return nil
	}
	return func(ctx context.Context) ([]string, bool, error) {
		scope, release := registry.Acquire(ctx, clusterID)
		defer release()
		if scope == nil {
			return nil, false, nil
		}
		namespaces, err := scope.ReadableNamespaces(ctx, helmSecretsGVR)
		if err != nil {
			return nil, false, err
		}
		return namespaces, true, nil
	}
}

// helmError maps a reader error to a gRPC status.
func helmError(err error, clusterID, what string) error {
	if st, ok := status.FromError(err); ok && st.Code() != codes.Unknown {
		return err // already a status (a refusal decided here)
	}
	switch {
	case errors.Is(err, helm.ErrInvalidArgument):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, helm.ErrRecordDamaged), errors.Is(err, helm.ErrRecordTooLarge):
		return status.Errorf(codes.DataLoss, "%s: %v", what, err)
	}
	return k8sstatus.Errorf(err, clusterID, "%s: %v", what, err)
}

// ListHelmReleases implements pbv1.HelmServiceServer.
func (s *HelmService) ListHelmReleases(ctx context.Context, req *pbv1.ListHelmReleasesRequest) (*pbv1.ListHelmReleasesResponse, error) {
	reader, err := s.reader(ctx, req.GetClusterId())
	if err != nil {
		return nil, err
	}
	list := reader.List
	if req.GetLabelsOnly() {
		list = reader.ListLabels
	}
	resp, err := list(ctx, req.GetNamespace())
	if err != nil {
		return nil, helmError(err, req.GetClusterId(), "failed to list helm releases")
	}
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster": req.GetClusterId(), "releases": len(resp.Releases), "partial": resp.Partial, "unreadable": resp.Unreadable,
		"labels_only": req.GetLabelsOnly(),
	}).Debug("Listed helm releases")
	return resp, nil
}

// GetHelmReleaseSummaries implements pbv1.HelmServiceServer.
func (s *HelmService) GetHelmReleaseSummaries(ctx context.Context, req *pbv1.GetHelmReleaseSummariesRequest) (*pbv1.GetHelmReleaseSummariesResponse, error) {
	if len(req.GetReleases()) > helm.MaxSummaries {
		return nil, status.Errorf(codes.InvalidArgument, "at most %d releases per call", helm.MaxSummaries)
	}
	reader, err := s.reader(ctx, req.GetClusterId())
	if err != nil {
		return nil, err
	}
	refs := make([]helm.RevisionRef, len(req.GetReleases()))
	for i, ref := range req.GetReleases() {
		refs[i] = helm.RevisionRef{Namespace: ref.GetNamespace(), Name: ref.GetName(), Revision: int(ref.GetRevision())}
	}
	summaries, unreadable, err := reader.Summaries(ctx, refs)
	if err != nil {
		return nil, helmError(err, req.GetClusterId(), "failed to read helm releases")
	}
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster": req.GetClusterId(), "releases": len(refs), "unreadable": unreadable,
	}).Debug("Read helm release summaries")
	return &pbv1.GetHelmReleaseSummariesResponse{Releases: summaries, Unreadable: int32(unreadable)}, nil
}

// GetHelmReleaseHistory implements pbv1.HelmServiceServer.
func (s *HelmService) GetHelmReleaseHistory(ctx context.Context, req *pbv1.GetHelmReleaseHistoryRequest) (*pbv1.GetHelmReleaseHistoryResponse, error) {
	reader, err := s.reader(ctx, req.GetClusterId())
	if err != nil {
		return nil, err
	}
	resp, err := reader.History(ctx, req.GetNamespace(), req.GetName())
	if err != nil {
		return nil, helmError(err, req.GetClusterId(), "failed to read helm release history")
	}
	return resp, nil
}

// GetHelmRelease implements pbv1.HelmServiceServer.
func (s *HelmService) GetHelmRelease(ctx context.Context, req *pbv1.GetHelmReleaseRequest) (*pbv1.GetHelmReleaseResponse, error) {
	if req.GetRevision() < 0 {
		return nil, status.Error(codes.InvalidArgument, "revision must not be negative")
	}
	reader, err := s.reader(ctx, req.GetClusterId())
	if err != nil {
		return nil, err
	}
	resp, err := reader.Release(ctx, req.GetNamespace(), req.GetName(), int(req.GetRevision()))
	if err != nil {
		return nil, helmError(err, req.GetClusterId(), "failed to read helm release")
	}
	if req.GetRevision() == 0 {
		resp.UnservedApis = unservedAPIs(ctx, reader, req.GetNamespace(), req.GetName())
		resp.OperationRunning = s.operationRunning(ctx, reader, req.GetClusterId(), req.GetNamespace(), req.GetName(), resp.GetSummary())
	}
	return resp, nil
}

// operationRunning is GetHelmReleaseResponse.operation_running for the latest
// revision (helm_running.go). The record is read again only when the summary
// is already in flight — the rare case — because the start of an uninstall is
// not in the summary. A failed read answers false: the page then shows the
// release as it does without the field.
func (s *HelmService) operationRunning(ctx context.Context, reader *helm.Reader, clusterID, namespace, name string,
	summary *pbv1.HelmReleaseSummary) bool {
	if st := summary.GetStatus(); st != "uninstalling" && !strings.HasPrefix(st, "pending-") {
		return false
	}
	key := operationKey(clusterID, namespace, name)
	if s.runsHere(key) {
		return true
	}
	latest, err := reader.Latest(ctx, namespace, name)
	if err != nil {
		return false
	}
	_, _, running := s.mayBeRunning(key, latest, time.Now())
	return running
}

// GetHelmReleaseFailure implements pbv1.HelmServiceServer.
func (s *HelmService) GetHelmReleaseFailure(ctx context.Context, req *pbv1.GetHelmReleaseFailureRequest) (*pbv1.GetHelmReleaseFailureResponse, error) {
	if req.GetRevision() < 0 {
		return nil, status.Error(codes.InvalidArgument, "revision must not be negative")
	}
	reader, err := s.reader(ctx, req.GetClusterId())
	if err != nil {
		return nil, err
	}
	resp, err := reader.Failure(ctx, req.GetNamespace(), req.GetName(), int(req.GetRevision()))
	if err != nil {
		return nil, helmError(err, req.GetClusterId(), "failed to explain helm release")
	}
	return resp, nil
}
