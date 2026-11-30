// limited_source.go — the limited-mode source for background readers
// — metrics aggregators and the quota enricher read pods or
// quotas with Scout's own credential, which here is the kubeconfig user's.
// When that user may not read the resource across the cluster, the reader gets
// a NamespaceSetInformer over the namespaces it may read, kept in step with the
// scope — the same shape a limited subscription gets.
package access

import (
	"context"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

// LimitedSource returns a NamespaceSetInformer over the namespaces where the
// caller in ctx may read gvr, when it may not read gvr cluster-wide. ok=false
// (no scope, a cluster-wide right, or a review that could not answer) means the
// caller keeps its cluster-wide path. The source holds its scope until
// release, which stops following the scope, closes the set and
// gives the scope back; it is safe to call more than once. For a registry of
// Scout's own credential only: the app wires the background readers to it
// there and nowhere else.
func (r *Registry) LimitedSource(
	ctx context.Context,
	pool *informer.InformerPool,
	clusterID, resourceType string,
	gvr schema.GroupVersionResource,
) (source informer.Source, release func(), ok bool, err error) {
	scope, releaseScope := r.Acquire(ctx, clusterID)
	if scope == nil || pool == nil {
		releaseScope()
		return nil, nil, false, nil
	}
	if allowed, known := scope.ClusterWideList(ctx, gvr); allowed || !known {
		releaseScope()
		return nil, nil, false, nil
	}
	namespaces, _, err := scope.NamespacesFor(ctx, gvr)
	if err != nil {
		releaseScope()
		return nil, nil, true, err
	}
	set, err := pool.AcquireNamespaceSet(ctx, informer.NamespaceSetOptions{
		ClusterName: clusterID, ResourceType: resourceType, MaxMembers: r.cfg.MaxNamespaces,
		Hooks: informer.NamespaceSetHooks{
			OnForbidden: func(namespace string) { scope.ReportForbidden(namespace, gvr) },
		},
	}, namespaces)
	if err != nil {
		releaseScope()
		return nil, nil, true, err
	}
	cancel := scope.Subscribe(func() {
		followCtx, done := context.WithTimeout(context.Background(), r.cfg.EvaluationTimeout)
		defer done()
		if next, _, nsErr := scope.NamespacesFor(followCtx, gvr); nsErr == nil {
			set.SetNamespaces(next)
		}
	})
	return set, func() {
		cancel()
		set.Close()
		releaseScope()
	}, true, nil
}

// CanRead reports whether the caller may list and watch gvr in namespace, by
// the scope's evaluation (and its pins). False without a scope. Holds the
// scope only for the call. Like LimitedSource and
// LimitedNamespaces it reads the set's evaluation, not a caller's personal
// layer: in a registry for callers it is called without an identity, which
// gets no scope at all.
func (r *Registry) CanRead(ctx context.Context, clusterID, namespace string, gvr schema.GroupVersionResource) bool {
	scope, release := r.Acquire(ctx, clusterID)
	defer release()
	if scope == nil {
		return false
	}
	eval, err := scope.ensure(ctx)
	if err != nil || scope.isPinned(namespace, gvr) {
		return false
	}
	return scope.readableIn(ctx, eval, namespace, gvr)
}

// LimitedNamespaces returns the namespaces where the caller may read gvr when
// it may not read gvr cluster-wide (limited=true); limited=false means "read
// cluster-wide as before". For pollers that list rather than watch. err: the
// limited scope could not be evaluated now — the caller skips this round
// rather than reading nothing.
func (r *Registry) LimitedNamespaces(ctx context.Context, clusterID string, gvr schema.GroupVersionResource) (namespaces []string, limited bool, err error) {
	// Holds the scope only for the call.
	scope, release := r.Acquire(ctx, clusterID)
	defer release()
	if scope == nil {
		return nil, false, nil
	}
	if allowed, known := scope.ClusterWideList(ctx, gvr); allowed || !known {
		return nil, false, nil
	}
	namespaces, _, err = scope.NamespacesFor(ctx, gvr)
	if err != nil {
		return nil, true, err
	}
	return namespaces, true, nil
}
