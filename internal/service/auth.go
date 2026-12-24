// Package service contains gRPC service implementations.
//
// auth.go implements AuthService - RBAC permissions API using Kubernetes
// SelfSubjectRulesReview to query effective permissions for the current user.
//
// Provides two methods:
//   - GetPermissionsSummary: what the caller may do across the cluster (one query)
//   - GetAllPermissions: that and the permissions in each namespace; it answers
//     in time with what it has and names the namespaces it did not get to
//
// The namespace scope (SetNamespaceScope / GetNamespaceScope) lives in
// auth_scope.go; the single create check (CheckCreateAccess) in
// auth_create_access.go; how the rules of a review become the report's entries
// in auth_rules.go.
package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"

	// K8s authorization API
	authorizationv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sclient "k8s.io/client-go/kubernetes"
)

// AuthService implements gRPC AuthService for RBAC permissions queries.
// Uses Kubernetes SelfSubjectRulesReview API to get effective permissions.
type AuthService struct {
	pbv1.UnimplementedAuthServiceServer // Required for gRPC forward compatibility

	clusterManager *kubernetes.ClusterManager
	logger         *logpkg.Logger
	config         *config.AuthConfig // Passed as &cfg.Lifecycle.Auth from app.go

	// reviewClient builds the client of the rules reviews, acting as the caller.
	// Its request rate follows ConcurrencyLimit: at client-go's default (5 a
	// second) a report over some hundred namespaces ran out of its time.
	reviewClient func(ctx context.Context, clusterID string) (k8sclient.Interface, error)

	// accessRegistry is the access scope (auth_scope.go); nil where the
	// deployment has none. Set once at wiring.
	accessRegistry *access.Registry
}

// NewAuthService creates a new AuthService instance.
func NewAuthService(
	clusterManager *kubernetes.ClusterManager,
	logger *logpkg.Logger,
	config *config.AuthConfig,
) *AuthService {
	return &AuthService{
		clusterManager: clusterManager,
		logger:         logger,
		config:         config,
		reviewClient:   kubernetes.NewAccessBackend(clusterManager, config.ConcurrencyLimit).ClientFor,
	}
}

// authorizationReviewer abstracts K8s SelfSubjectRulesReview API for testability
type authorizationReviewer interface {
	Create(ctx context.Context, review *authorizationv1.SelfSubjectRulesReview, opts metav1.CreateOptions) (*authorizationv1.SelfSubjectRulesReview, error)
}

// Compile-time interface check
var _ pbv1.AuthServiceServer = (*AuthService)(nil)

// getPermissionsForNamespace calls SelfSubjectRulesReview for a single namespace
// and resolves its rules (resolveWildcardVerbs).
func (s *AuthService) getPermissionsForNamespace(
	ctx context.Context,
	reviewer authorizationReviewer,
	namespace string,
) (*pbv1.PermissionSet, error) {
	review := &authorizationv1.SelfSubjectRulesReview{
		Spec: authorizationv1.SelfSubjectRulesReviewSpec{
			Namespace: namespace,
		},
	}

	result, err := reviewer.Create(ctx, review, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("SelfSubjectRulesReview failed: %w", err)
	}

	// Convert K8s ResourceRules to proto
	// NOTE: NonResourceRules (URLs like /healthz) are intentionally skipped.
	// AuthService focuses on resource-based permissions for UI filtering.
	rules := make([]*pbv1.ResourceRule, 0, len(result.Status.ResourceRules))
	for _, r := range result.Status.ResourceRules {
		rules = append(rules, &pbv1.ResourceRule{
			Verbs:         r.Verbs,
			ApiGroups:     r.APIGroups,
			Resources:     r.Resources,
			ResourceNames: r.ResourceNames,
		})
	}

	permSet := &pbv1.PermissionSet{
		ResourceRules: rules,
		Incomplete:    result.Status.Incomplete,
	}
	resolveWildcardVerbs(permSet)

	return permSet, nil
}

// clusterWidePermissions are those of cluster-wide bindings alone. A rules
// review needs a namespace and adds its bindings to them, so it is asked about
// one that does not exist; an existing one, "default" say, would pass a role
// there for a cluster-wide one.
func (s *AuthService) clusterWidePermissions(ctx context.Context, client k8sclient.Interface, clusterID string) (*pbv1.PermissionSet, error) {
	perms, err := s.getPermissionsForNamespace(ctx, client.AuthorizationV1().SelfSubjectRulesReviews(), access.BaselineNamespace())
	if err != nil {
		s.logger.TypedError(logpkg.LogTypeGRPC,
			fmt.Sprintf("Failed to get cluster permissions for %s: %v", clusterID, err))
		return nil, status.Errorf(codes.Unavailable, "failed to get cluster permissions: %v", err)
	}
	return perms, nil
}

// authClientError maps a failure to build the cluster's client. The documented
// contract is InvalidArgument — an absent cluster and one hidden by the
// visibility gate both keep it — except a visibility policy not loaded yet,
// which is transient and goes through k8sstatus (Unavailable) so a client
// retries instead of treating the cluster ID as wrong.
func authClientError(err error, clusterID string) error {
	if errors.Is(err, clusteraccess.ErrVisibilityNotLoaded) {
		return k8sstatus.Errorf(err, clusterID, "cluster %s unavailable: %v", clusterID, err)
	}
	return status.Errorf(codes.InvalidArgument, "invalid cluster_id: %v", err)
}

// GetPermissionsSummary returns the cluster-wide permissions only.
func (s *AuthService) GetPermissionsSummary(
	ctx context.Context,
	req *pbv1.GetPermissionsSummaryRequest,
) (*pbv1.GetPermissionsSummaryResponse, error) {
	client, err := s.reviewClient(ctx, req.ClusterId)
	if err != nil {
		return nil, authClientError(err, req.ClusterId)
	}
	clusterPerms, err := s.clusterWidePermissions(ctx, client, req.ClusterId)
	if err != nil {
		return nil, err
	}
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": req.ClusterId,
	}).Info("GetPermissionsSummary completed")
	return &pbv1.GetPermissionsSummaryResponse{ClusterScope: clusterPerms}, nil
}

// GetAllPermissions returns the cluster-wide permissions and those in each
// namespace, or in the namespaces the request names. Within the request timeout
// it answers with what it has: a namespace whose review failed or was not
// reached is named in unchecked_namespaces, and the client may ask for it again.
func (s *AuthService) GetAllPermissions(
	ctx context.Context,
	req *pbv1.GetAllPermissionsRequest,
) (*pbv1.GetAllPermissionsResponse, error) {
	// Names are checked before they reach a request or a log line. A review does
	// not tell whether its namespace exists, so any name may be asked about.
	asked, err := informer.NormalizeNamespaceSet(req.GetNamespaces(), 0)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "%v", err)
	}
	start := time.Now()

	// Apply total request timeout (SCOUT_AUTH_REQUEST_TIMEOUT)
	ctx, cancel := context.WithTimeout(ctx, s.config.RequestTimeout)
	defer cancel()

	client, err := s.reviewClient(ctx, req.ClusterId)
	if err != nil {
		return nil, authClientError(err, req.ClusterId)
	}

	var clusterPerms *pbv1.PermissionSet
	targets := reportNamespaces{names: asked}
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() (err error) {
		clusterPerms, err = s.clusterWidePermissions(gctx, client, req.ClusterId)
		return err
	})
	if len(asked) == 0 {
		g.Go(func() error {
			targets = s.namespacesToReport(gctx, client, req.ClusterId)
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}

	namespaces, unchecked := s.permissionsIn(ctx, client, targets.names)

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":           req.ClusterId,
		"namespace_count":      len(targets.names),
		"unchecked_namespaces": len(unchecked),
		"partial_request":      len(asked) > 0,
		"duration_ms":          time.Since(start).Milliseconds(),
	}).Info("GetAllPermissions completed")

	return &pbv1.GetAllPermissionsResponse{
		ClusterScope:        clusterPerms,
		Namespaces:          namespaces,
		NamespaceCount:      int32(len(targets.names)),
		UncheckedNamespaces: unchecked,
		NamespacesLimited:   targets.limited,
		NamespacesTruncated: targets.truncated,
		NamespacesProblem:   targets.problem,
	}, nil
}

// permissionsIn reviews the namespaces, ConcurrencyLimit at a time, and returns
// those that did not answer by name.
func (s *AuthService) permissionsIn(
	ctx context.Context, client k8sclient.Interface, names []string,
) (map[string]*pbv1.PermissionSet, []string) {
	var (
		mu        sync.Mutex
		perms     = make(map[string]*pbv1.PermissionSet, len(names))
		unchecked []string
	)
	reviewer := client.AuthorizationV1().SelfSubjectRulesReviews()
	var g errgroup.Group
	g.SetLimit(s.config.ConcurrencyLimit)
	for _, name := range names {
		g.Go(func() error {
			nsCtx, cancel := context.WithTimeout(ctx, s.config.SingleTimeout)
			defer cancel()
			found, err := s.getPermissionsForNamespace(nsCtx, reviewer, name)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				s.logger.TypedDebugf(logpkg.LogTypeKubernetes,
					"Failed to get permissions for namespace %s: %v", name, err)
				unchecked = append(unchecked, name)
				return nil // the others are still worth asking about
			}
			perms[name] = found
			return nil
		})
	}
	_ = g.Wait()
	slices.Sort(unchecked)
	return perms, unchecked
}

// reportNamespaces are the namespaces a report covers and what is known to be
// missing; problem is a sentence for the user.
type reportNamespaces struct {
	names              []string
	limited, truncated bool
	problem            string
}

const (
	problemListFailed   = "The cluster did not list its namespaces. Refresh to try again."
	problemScopePending = "Your namespaces are still being looked up. Refresh in a moment."
	problemNoScope      = "You may not list the namespaces of this cluster, so only cluster-wide permissions are shown."
)

// namespacesToReport lists the cluster's namespaces, or for a caller who may not
// list them takes those of its access scope. Whatever fails, the report still
// has the cluster-wide permissions, with the reason.
func (s *AuthService) namespacesToReport(ctx context.Context, client k8sclient.Interface, clusterID string) reportNamespaces {
	list, err := client.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	if err == nil {
		names := make([]string, 0, len(list.Items))
		for i := range list.Items {
			names = append(names, list.Items[i].Name)
		}
		return reportNamespaces{names: names}
	}
	if !apierrors.IsForbidden(err) {
		s.logger.TypedWarnf(logpkg.LogTypeKubernetes, "Permissions report of %s: cannot list namespaces: %v", clusterID, err)
		return reportNamespaces{problem: problemListFailed}
	}
	if s.accessRegistry == nil {
		return reportNamespaces{limited: true, problem: problemNoScope}
	}

	// The first evaluation of a scope may take longer than the whole report has
	// (access.Config.EvaluationTimeout); it goes on without this caller.
	scopeCtx, cancel := context.WithTimeout(ctx, s.config.RequestTimeout*2/5)
	defer cancel()
	scope, err := s.namespaceScope(scopeCtx, clusterID, false)
	if err != nil {
		s.logger.TypedWarnf(logpkg.LogTypeKubernetes, "Permissions report of %s: no namespace scope: %v", clusterID, err)
		if status.Code(err) == codes.FailedPrecondition { // Scout does not act as this caller
			return reportNamespaces{limited: true, problem: problemNoScope}
		}
		return reportNamespaces{limited: true, problem: problemScopePending}
	}
	out := reportNamespaces{limited: true, truncated: scope.GetTruncated(), problem: scope.GetProblem()}
	for _, ns := range scope.GetNamespaces() {
		// "No access" is about reading lists: a role that only creates, or on
		// objects by name, is a permission too.
		if ns.GetState() != pbv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_NOT_FOUND {
			out.names = append(out.names, ns.GetName())
		}
	}
	return out
}
