// Package service - auth_scope.go
//
// AuthService.SetNamespaceScope / GetNamespaceScope: the access
// scope over the API.
//
//   - Desktop: a kubeconfig user with permissions in only some namespaces
//     cannot list them; the client names the namespaces it works in (hints,
//     kept per cluster in Scout while the cluster exists) and reads back which
//     of them — plus the kubeconfig context's — it may work with.
//   - Server, direct and remote clusters: Scout finds the
//     caller's namespaces itself, from the RoleBindings of its groups (on a
//     remote cluster read with that connection's own access identity, which
//     the remote side lets list them); there are no hints, so
//     SetNamespaceScope answers FAILED_PRECONDITION. The answer is the
//     caller's groups set's with the caller's personal layer on top — its own
//     bindings' namespaces and permissions — minus namespaces bound
//     only to every authenticated user where nothing is readable;
//     limited is the caller's own. A layer that cannot be evaluated
//     now answers UNAVAILABLE.
//
// The same scope drives limited all-namespaces subscriptions. Without a scope —
// Server CE, a caller Scout does not impersonate — both methods answer
// FAILED_PRECONDITION.
package service

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// SetAccessRegistry wires the access scope. Call before serving; nil (no
// registry for this deployment) leaves the scope methods unavailable.
func (s *AuthService) SetAccessRegistry(registry *access.Registry) {
	s.accessRegistry = registry
}

// SetNamespaceScope replaces the caller's hints for the cluster and returns the
// re-evaluated scope. Desktop only.
func (s *AuthService) SetNamespaceScope(
	ctx context.Context,
	req *pbv1.SetNamespaceScopeRequest,
) (*pbv1.NamespaceScope, error) {
	// Hints are for a registry of Scout's own credential (Desktop) only.
	if s.accessRegistry == nil || s.accessRegistry.ForCallers() {
		return nil, errNamespaceScopeUnavailable()
	}
	// Names are checked before they reach a key, a request or a log line.
	namespaces, err := informer.NormalizeNamespaceSet(req.GetNamespaces(), 0)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "%v", err)
	}
	if limit := s.accessRegistry.Config().MaxHints; len(namespaces) > limit {
		return nil, status.Errorf(codes.ResourceExhausted, "%d namespaces exceed the limit of %d", len(namespaces), limit)
	}
	if err := s.checkScopeCluster(ctx, req.GetClusterId()); err != nil {
		return nil, err
	}
	s.accessRegistry.SetHints(req.GetClusterId(), namespaces)
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": req.GetClusterId(), "hints": len(namespaces),
	}).Info("SetNamespaceScope: hints registered")
	return s.namespaceScope(ctx, req.GetClusterId(), false)
}

// GetNamespaceScope returns the caller's scope for the cluster; refresh
// re-evaluates at once (on Server at most once per 30 s per groups set, and
// per caller for its personal layer).
func (s *AuthService) GetNamespaceScope(
	ctx context.Context,
	req *pbv1.GetNamespaceScopeRequest,
) (*pbv1.NamespaceScope, error) {
	if s.accessRegistry == nil {
		return nil, errNamespaceScopeUnavailable()
	}
	if err := s.checkScopeCluster(ctx, req.GetClusterId()); err != nil {
		return nil, err
	}
	return s.namespaceScope(ctx, req.GetClusterId(), req.GetRefresh())
}

func errNamespaceScopeUnavailable() error {
	return status.Error(codes.FailedPrecondition, "namespace scope is not available in this deployment")
}

// checkScopeCluster refuses a cluster the caller cannot reach — absent, or
// hidden by the visibility gate — before any hint is kept for it, so the
// registry never grows on arbitrary IDs.
func (s *AuthService) checkScopeCluster(ctx context.Context, clusterID string) error {
	if _, err := s.clusterManager.GetCallerClient(ctx, clusterID); err != nil {
		return authClientError(err, clusterID)
	}
	return nil
}

// namespaceScope evaluates (or serves the cached evaluation of) the scope.
func (s *AuthService) namespaceScope(ctx context.Context, clusterID string, refresh bool) (*pbv1.NamespaceScope, error) {
	// Held for the call; the evaluation outlives it until the scope is removed
	// for lack of references (RefreshTTL).
	scope, release := s.accessRegistry.Acquire(ctx, clusterID)
	defer release()
	server := s.accessRegistry.ForCallers()
	if scope == nil {
		if server {
			// Scout does not act as this caller.
			return nil, status.Error(codes.FailedPrecondition, "namespace scope is not available for this cluster")
		}
		return nil, status.Error(codes.Unavailable, "namespace scope is shutting down")
	}
	ctx, cancel := context.WithTimeout(ctx, s.accessRegistry.Config().EvaluationTimeout)
	defer cancel()
	if refresh {
		if err := scope.Refresh(ctx); err != nil {
			return nil, scopeError(err, clusterID, "refresh namespace scope")
		}
	}
	view, err := scope.View(ctx)
	if err != nil {
		return nil, scopeError(err, clusterID, "evaluate namespace scope")
	}
	out := namespaceScopeProto(view, server)
	if server {
		out.Limited = !scope.CallerMayListNamespaces(ctx)
	}
	return out, nil
}

// scopeError: a failure worth retrying is UNAVAILABLE; a Kubernetes error keeps
// its mapping.
func scopeError(err error, clusterID, what string) error {
	if access.IsTemporary(err) {
		return status.Errorf(codes.Unavailable, "%s: %v", what, err)
	}
	return k8sstatus.Errorf(err, clusterID, "%s: %v", what, err)
}

// namespaceScopeProto converts view. On Server a candidate bound only to every
// authenticated user is kept only where something is readable (N12).
func namespaceScopeProto(view access.View, server bool) *pbv1.NamespaceScope {
	out := &pbv1.NamespaceScope{
		Limited:          view.Limited,
		ContextNamespace: view.ContextNamespace,
		Truncated:        view.Truncated,
		UnlistedNoAccess: view.UnlistedNoAccess,
		Problem:          view.Problem,
		Namespaces:       make([]*pbv1.NamespaceAccess, 0, len(view.Namespaces)),
	}
	for _, ns := range view.Namespaces {
		if server && ns.Shared && ns.State != access.StateAccessible {
			continue
		}
		out.Namespaces = append(out.Namespaces, &pbv1.NamespaceAccess{
			Name: ns.Name, State: namespaceStateProto(ns.State), FromContext: ns.FromContext, Hinted: ns.Hinted,
		})
	}
	return out
}

func namespaceStateProto(state access.NamespaceState) pbv1.NamespaceAccessState {
	switch state {
	case access.StateAccessible:
		return pbv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_ACCESSIBLE
	case access.StateNoAccess:
		return pbv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_NO_ACCESS
	case access.StateNotFound:
		return pbv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_NOT_FOUND
	default:
		return pbv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_UNKNOWN
	}
}
