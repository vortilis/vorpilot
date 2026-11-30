// Package service contains gRPC service implementations.
//
// auth.go implements AuthService - RBAC permissions API using Kubernetes
// SelfSubjectRulesReview to query effective permissions for the current user.
//
// Provides two methods:
// - GetPermissionsSummary: cluster-scope permissions only (fast)
// - GetAllPermissions: cluster + per-namespace permissions with aggregation
//
// The Desktop namespace scope (SetNamespaceScope / GetNamespaceScope)
// lives in auth_scope.go; the single create check
// (CheckCreateAccess) in auth_create_access.go.
//
// All returned PermissionSets include wildcard propagation: verbs from wildcard
// rules (*/* , group/* , */resource) are merged into matching specific entries
// so that every field reflects effective K8s RBAC permissions.
package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	logpkg "vortilis.com/vorpilot/pkg/logger"

	// K8s authorization API
	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// AuthService implements gRPC AuthService for RBAC permissions queries.
// Uses Kubernetes SelfSubjectRulesReview API to get effective permissions.
type AuthService struct {
	pbv1.UnimplementedAuthServiceServer // Required for gRPC forward compatibility

	clusterManager *kubernetes.ClusterManager
	logger         *logpkg.Logger
	config         *config.AuthConfig // Passed as &cfg.Lifecycle.Auth from app.go

	// accessRegistry is the Desktop access scope (auth_scope.go);
	// nil on every other deployment. Set once at wiring.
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
	}
}

// authorizationReviewer abstracts K8s SelfSubjectRulesReview API for testability
type authorizationReviewer interface {
	Create(ctx context.Context, review *authorizationv1.SelfSubjectRulesReview, opts metav1.CreateOptions) (*authorizationv1.SelfSubjectRulesReview, error)
}

// Compile-time interface check
var _ pbv1.AuthServiceServer = (*AuthService)(nil)

// getPermissionsForNamespace calls SelfSubjectRulesReview for a single namespace.
// Returns PermissionSet with resolved effective permissions — wildcard verbs
// (*/* , group/* , */resource) are propagated into matching specific entries.
//
// NOTE: ResourceNames are dropped during wildcard resolution (same as aggregation).
// Use namespace="" for cluster-scoped permissions.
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

	// Resolve wildcard verbs: merge */* , group/* , */resource verbs
	// into matching specific entries for effective permission view.
	resolveWildcardVerbs(permSet)

	return permSet, nil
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

// GetPermissionsSummary returns cluster-scope permissions only (no per-namespace queries).
// This is faster than GetAllPermissions and suitable for quick permission checks.
func (s *AuthService) GetPermissionsSummary(
	ctx context.Context,
	req *pbv1.GetPermissionsSummaryRequest,
) (*pbv1.GetPermissionsSummaryResponse, error) {
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": req.ClusterId,
	}).Info("GetPermissionsSummary request")

	// 1. Get K8s client (with impersonation)
	client, err := s.clusterManager.GetCallerClient(ctx, req.ClusterId)
	if err != nil {
		return nil, authClientError(err, req.ClusterId)
	}

	// 2. Get cluster-scope permissions using "default" namespace as baseline
	// NOTE: SelfSubjectRulesReview requires a namespace. We use "default" as a proxy
	// for cluster-scope permissions. Most cluster-wide roles include access to "default".
	clusterPerms, err := s.getPermissionsForNamespace(ctx, client.AuthorizationV1().SelfSubjectRulesReviews(), "default")
	if err != nil {
		s.logger.TypedError(logpkg.LogTypeGRPC,
			fmt.Sprintf("Failed to get cluster permissions for %s: %v", req.ClusterId, err))
		return nil, status.Errorf(codes.Unavailable, "failed to get cluster permissions: %v", err)
	}

	// 3. For Summary: aggregated == cluster_scope (no per-namespace queries)
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": req.ClusterId,
	}).Info("GetPermissionsSummary completed")

	return &pbv1.GetPermissionsSummaryResponse{
		ClusterScope: clusterPerms,
		Aggregated:   clusterPerms, // Same as cluster_scope for API consistency
	}, nil
}

// GetAllPermissions returns full permissions report with parallel namespace queries.
// Includes cluster-scope, per-namespace, and aggregated permissions.
func (s *AuthService) GetAllPermissions(
	ctx context.Context,
	req *pbv1.GetAllPermissionsRequest,
) (*pbv1.GetAllPermissionsResponse, error) {
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": req.ClusterId,
	}).Info("GetAllPermissions request")

	// Apply total request timeout (SCOUT_AUTH_REQUEST_TIMEOUT)
	ctx, cancel := context.WithTimeout(ctx, s.config.RequestTimeout)
	defer cancel()

	// Get K8s client (with impersonation)
	client, err := s.clusterManager.GetCallerClient(ctx, req.ClusterId)
	if err != nil {
		return nil, authClientError(err, req.ClusterId)
	}

	// Get cluster-scope permissions first (using "default" namespace as baseline)
	// NOTE: SelfSubjectRulesReview requires a namespace. We use "default" as a proxy.
	reviewer := client.AuthorizationV1().SelfSubjectRulesReviews()
	clusterPerms, err := s.getPermissionsForNamespace(ctx, reviewer, "default")
	if err != nil {
		s.logger.TypedError(logpkg.LogTypeGRPC,
			fmt.Sprintf("Failed to get cluster permissions for %s: %v", req.ClusterId, err))
		return nil, status.Errorf(codes.Unavailable, "failed to get cluster permissions: %v", err)
	}

	// List all namespaces
	nsList, err := client.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	if err != nil {
		// Graceful degradation: return cluster-scope only
		s.logger.TypedWarnf(logpkg.LogTypeKubernetes,
			"Cannot list namespaces: %v, returning cluster-scope only", err)
		return &pbv1.GetAllPermissionsResponse{
			ClusterScope: clusterPerms,
			Aggregated:   clusterPerms,
		}, nil
	}

	// Parallel queries with concurrency limit (errgroup + semaphore)
	var (
		mu               sync.Mutex
		nsPermissions    = make(map[string]*pbv1.PermissionSet)
		failedNamespaces int32
	)

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(s.config.ConcurrencyLimit) // Semaphore: max N concurrent

	for _, ns := range nsList.Items {
		ns := ns // capture for goroutine
		g.Go(func() error {
			// Per-namespace timeout
			nsCtx, cancel := context.WithTimeout(gctx, s.config.SingleTimeout)
			defer cancel()

			perms, err := s.getPermissionsForNamespace(nsCtx, reviewer, ns.Name)
			if err != nil {
				s.logger.TypedDebugf(logpkg.LogTypeKubernetes,
					"Failed to get permissions for namespace %s: %v", ns.Name, err)
				atomic.AddInt32(&failedNamespaces, 1)
				return nil // Don't fail entire operation
			}

			mu.Lock()
			nsPermissions[ns.Name] = perms
			mu.Unlock()
			return nil
		})
	}

	// Wait for all goroutines
	// NOTE: On context cancellation, returns partial results with collected permissions
	_ = g.Wait()

	// Aggregate all permissions
	aggregated := s.aggregatePermissions(clusterPerms, nsPermissions)

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":        req.ClusterId,
		"namespace_count":   len(nsList.Items),
		"failed_namespaces": failedNamespaces,
	}).Info("GetAllPermissions completed")

	return &pbv1.GetAllPermissionsResponse{
		ClusterScope:     clusterPerms,
		Namespaces:       nsPermissions,
		Aggregated:       aggregated,
		NamespaceCount:   int32(len(nsList.Items)),
		FailedNamespaces: failedNamespaces,
	}, nil
}

// aggregatePermissions merges cluster-scope and all namespace permissions into unified view.
// Deduplicates verbs and handles wildcard superseding specific verbs.
//
// After the initial merge pass, propagates verbs from wildcard rules into
// matching specific entries (K8s RBAC semantics: "*" matches all values):
//   - */* (global) — merges into all specific entries
//   - group/* (apiGroup wildcard) — merges into entries with same apiGroup
//   - */resource (resource wildcard) — merges into entries with same resource
//
// NOTE: ResourceNames are dropped during wildcard resolution and aggregation.
// All PermissionSets contain resolved effective permissions for UI display.
func (s *AuthService) aggregatePermissions(
	clusterPerms *pbv1.PermissionSet,
	nsPermissions map[string]*pbv1.PermissionSet,
) *pbv1.PermissionSet {
	allRules := make([]*pbv1.ResourceRule, 0)
	if clusterPerms != nil {
		allRules = append(allRules, clusterPerms.ResourceRules...)
	}
	for _, perms := range nsPermissions {
		if perms != nil {
			allRules = append(allRules, perms.ResourceRules...)
		}
	}

	merged := mergePermissionRules(allRules)

	// Propagate wildcard verbs into matching specific entries.
	// K8s RBAC: "*" in apiGroup/resource matches all values.
	// Without this, "*/*" verbs stay isolated from "apps/deployments" etc.
	propagateWildcardVerbs(merged)

	// Convert map to slice
	result := make([]*pbv1.ResourceRule, 0, len(merged))
	for _, rule := range merged {
		result = append(result, rule)
	}

	return &pbv1.PermissionSet{
		ResourceRules: result,
		Incomplete:    permissionsIncomplete(clusterPerms, nsPermissions),
	}
}

func mergePermissionRules(rules []*pbv1.ResourceRule) map[string]*pbv1.ResourceRule {
	merged := make(map[string]*pbv1.ResourceRule)
	for _, rule := range rules {
		for _, apiGroup := range rule.ApiGroups {
			for _, resource := range rule.Resources {
				key := apiGroup + "/" + resource
				if existing, ok := merged[key]; ok {
					existing.Verbs = mergeVerbs(existing.Verbs, rule.Verbs)
					continue
				}
				merged[key] = &pbv1.ResourceRule{
					Verbs: rule.Verbs, ApiGroups: []string{apiGroup}, Resources: []string{resource},
				}
			}
		}
	}
	return merged
}

func permissionsIncomplete(
	clusterPerms *pbv1.PermissionSet,
	nsPermissions map[string]*pbv1.PermissionSet,
) bool {
	if clusterPerms != nil && clusterPerms.Incomplete {
		return true
	}
	for _, perms := range nsPermissions {
		if perms != nil && perms.Incomplete {
			return true
		}
	}
	return false
}

// resolveWildcardVerbs applies wildcard verb propagation within a single PermissionSet.
// Decomposes multi-apiGroup/resource rules into single-key entries, propagates
// wildcard verbs, and replaces ResourceRules with the resolved result.
//
// NOTE: ResourceNames are dropped during decomposition (same as aggregatePermissions).
// The resolved view is intended for UI permission classification.
func resolveWildcardVerbs(perms *pbv1.PermissionSet) {
	if perms == nil || len(perms.ResourceRules) == 0 {
		return
	}

	merged := mergePermissionRules(perms.ResourceRules)

	// Propagate wildcard verbs into specific entries
	propagateWildcardVerbs(merged)

	// Replace rules with resolved result
	result := make([]*pbv1.ResourceRule, 0, len(merged))
	for _, rule := range merged {
		result = append(result, rule)
	}
	perms.ResourceRules = result
}

// propagateWildcardVerbs merges verbs from wildcard rules into matching specific entries.
// Handles three wildcard patterns:
//   - */* (global wildcard) — merges into all specific entries
//   - group/* (apiGroup wildcard) — merges into entries with same apiGroup
//   - */resource (resource wildcard) — merges into entries with same resource
//
// Wildcard entries themselves are preserved in the map (not removed).
func propagateWildcardVerbs(merged map[string]*pbv1.ResourceRule) {
	wildcardAll := merged["*/*"]
	apiGroupWildcards, resourceWildcards := collectWildcardRules(merged)

	for key, rule := range merged {
		parts := strings.SplitN(key, "/", 2)
		if len(parts) != 2 {
			continue
		}
		ag, res := parts[0], parts[1]

		// Skip wildcard entries themselves
		if ag == "*" || res == "*" {
			continue
		}

		rule.Verbs = mergeWildcardVerbs(rule.Verbs, wildcardAll, apiGroupWildcards[ag], resourceWildcards[res])
	}
}

func collectWildcardRules(
	merged map[string]*pbv1.ResourceRule,
) (map[string]*pbv1.ResourceRule, map[string]*pbv1.ResourceRule) {
	apiGroups := make(map[string]*pbv1.ResourceRule)
	resources := make(map[string]*pbv1.ResourceRule)
	for key, rule := range merged {
		parts := strings.SplitN(key, "/", 2)
		if len(parts) != 2 {
			continue
		}
		ag, resource := parts[0], parts[1]
		if ag != "*" && resource == "*" {
			apiGroups[ag] = rule
		}
		if ag == "*" && resource != "*" {
			resources[resource] = rule
		}
	}
	return apiGroups, resources
}

func mergeWildcardVerbs(
	verbs []string,
	wildcards ...*pbv1.ResourceRule,
) []string {
	for _, wildcard := range wildcards {
		if wildcard != nil {
			verbs = mergeVerbs(verbs, wildcard.Verbs)
		}
	}
	return verbs
}

// mergeVerbs combines two verb slices, deduplicates, and handles wildcard.
func mergeVerbs(a, b []string) []string {
	// If either has wildcard, return just wildcard
	for _, v := range a {
		if v == "*" {
			return []string{"*"}
		}
	}
	for _, v := range b {
		if v == "*" {
			return []string{"*"}
		}
	}

	// Deduplicate
	seen := make(map[string]bool)
	for _, v := range a {
		seen[v] = true
	}
	for _, v := range b {
		seen[v] = true
	}

	result := make([]string, 0, len(seen))
	for v := range seen {
		result = append(result, v)
	}
	return result
}
