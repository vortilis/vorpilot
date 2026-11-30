// Package subscription - manager_subscribe_scope.go
//
// Source mode of an all-namespaces subscription. When the caller —
// the kubeconfig user of Scout's own credential, or a caller an extension acts
// as (on remote clusters too) —
// may not list and watch the resource across the cluster:
//   - a namespaced resource is served by a NamespaceSetInformer over the
//     namespaces the access scope says the caller may read, kept in step with
//     the scope (new namespace → Add, lost one → Delete);
//   - the namespaces stream is served by a NamespaceListSource — the scope's
//     accessible namespaces (S6);
//   - any other cluster-scoped one gets a DeniedSource, so the refusal arrives
//     inside the stream as PERMISSION_DENIED;
//   - a scope that cannot decide or be evaluated now gets a failed source: a
//     retryable error that ends the stream (stage 2).
//
// Everything else — a namespace in the request, no scope (no registry, a
// caller no extension acts as), a cluster-wide right — keeps the single
// informer it always had; the API server authorizes those reads either way.
package subscription

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"google.golang.org/protobuf/types/known/timestamppb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

type sourceKind int

const (
	sourceSingle sourceKind = iota
	sourceNamespaceSet
	sourceDenied
	// sourceNamespaceList: the namespaces stream itself, served from the scope (S6).
	sourceNamespaceList
	// sourceFailed: the scope could not decide or be evaluated now — a
	// retryable error that ends the stream (stage 2, review 2, N1, N6).
	sourceFailed
)

// sourceMode is what Subscribe serves a request from.
type sourceMode struct {
	kind  sourceKind
	gvr   schema.GroupVersionResource
	scope *access.Scope
	// releaseScope gives back the reference on scope. Only the kinds that
	// follow the scope (a namespace set, the namespace list) keep one; it goes
	// with the subscription's source (review 1, R7).
	releaseScope func()
	// clusterWide: an all-namespaces request served by one cluster-wide informer.
	clusterWide bool
	// limitedEnrichment: enrichers follow the scope too — a registry of
	// Scout's own credential, which is the user's. For callers they read as Scout's
	// ServiceAccount across the cluster, filtered by the
	// subscription's own cache.
	limitedEnrichment bool
	// failure: why a sourceFailed mode failed.
	failure error
}

// scopeSnapshot is what the subscription metadata reports about its source.
type scopeSnapshot struct {
	scope      pbv1.SubscriptionScope
	namespaces []string
	truncated  bool
}

// scopeState holds a subscription's current scopeSnapshot.
type scopeState struct{ current atomic.Pointer[scopeSnapshot] }

// chooseSourceMode decides the source before enrichers are acquired (R6). A
// returned mode of a kind that follows the scope carries a reference on it
// (releaseScope); every other mode has given it back already.
func (sm *SubscriptionManager) chooseSourceMode(ctx context.Context, request SubscribeRequest) sourceMode {
	single := sourceMode{kind: sourceSingle, clusterWide: request.Namespace == "", releaseScope: func() {}}
	if sm.accessRegistry == nil || request.Namespace != "" || sm.informerPool == nil {
		return single
	}
	clusterManager := sm.informerPool.GetClusterManager()
	if clusterManager == nil {
		return single
	}
	scope, release := sm.accessRegistry.Acquire(ctx, request.ClusterName)
	if scope == nil {
		return single
	}
	gvr, err := clusterManager.ParseGVRContext(ctx, request.ClusterName, request.ResourceType)
	if err != nil {
		release()
		return unresolvedTypeMode(sm.accessRegistry.ForCallers(), request.ResourceType, err, single)
	}
	limited, err := sm.limitedFor(ctx, scope, gvr)
	if err != nil {
		release()
		return sourceMode{kind: sourceFailed, gvr: gvr, failure: err, releaseScope: func() {}}
	}
	if !limited {
		release()
		return single
	}
	return sm.limitedMode(ctx, request, gvr, scope, release, single)
}

// unresolvedTypeMode is the source of a type that could not be resolved. For
// callers (forCallers), discovery not answering leaves the caller's right
// unchecked: never the cluster-wide informer a shared entry would hand out — a
// retryable failure until discovery answers. A type that does not exist, and
// every failure of Scout's own credential, take the single path,
// which fails as before.
func unresolvedTypeMode(forCallers bool, resourceType string, err error, single sourceMode) sourceMode {
	if forCallers && errors.Is(err, kubernetes.ErrDiscoveryUnavailable) {
		return sourceMode{kind: sourceFailed, failure: apierrors.NewServiceUnavailable(fmt.Sprintf(
			"resource type %q could not be resolved now: %v", resourceType, err)), releaseScope: func() {}}
	}
	return single
}

// limitedMode is the source of a caller who may not read gvr across the
// cluster: a namespace set, the namespace list, or a refusal. It keeps the
// scope reference only for the kinds that follow the scope.
func (sm *SubscriptionManager) limitedMode(
	ctx context.Context,
	request SubscribeRequest,
	gvr schema.GroupVersionResource,
	scope *access.Scope,
	release func(),
	single sourceMode,
) sourceMode {
	limitedEnrichment := !sm.accessRegistry.ForCallers()
	namespaced, err := sm.informerPool.GetClusterManager().IsNamespacedContext(ctx, request.ClusterName, request.ResourceType)
	if err != nil {
		release()
		if !limitedEnrichment {
			// Callers: the caller's right is not confirmed, so never the
			// cluster-wide informer — retry once discovery answers.
			return sourceMode{kind: sourceFailed, gvr: gvr, failure: apierrors.NewServiceUnavailable(fmt.Sprintf(
				"whether %s is namespaced could not be checked now: %v", gvr.Resource, err)), releaseScope: func() {}}
		}
		return single
	}
	if namespaced {
		return sourceMode{kind: sourceNamespaceSet, gvr: gvr, scope: scope, releaseScope: release, limitedEnrichment: limitedEnrichment}
	}
	if gvr.Group == "" && gvr.Resource == "namespaces" {
		return sourceMode{kind: sourceNamespaceList, gvr: gvr, scope: scope, releaseScope: release, limitedEnrichment: limitedEnrichment}
	}
	// A refusal does not follow the scope: nothing to hold.
	release()
	return sourceMode{kind: sourceDenied, gvr: gvr, releaseScope: func() {}}
}

// limitedFor decides whether the caller reads gvr from the namespaces it may
// read rather than across the cluster.
//   - Scout's own credential: by the user's own right; an unknown answer keeps the
//     cluster-wide path, whose reads the API server authorizes (one user, no
//     shared informers).
//   - callers (review 2, N1): by the groups set's right first — cached per
//     scope, the same for everyone in the set, and a shared informer is
//     then safe to share; then by the caller's own (personal bindings). An
//     unknown answer never opens the cluster-wide informer: unknown for the
//     set is a retryable error, unknown for the caller reads the set's
//     namespaces.
func (sm *SubscriptionManager) limitedFor(ctx context.Context, scope *access.Scope, gvr schema.GroupVersionResource) (bool, error) {
	if !sm.accessRegistry.ForCallers() {
		allowed, known := scope.ClusterWideList(ctx, gvr)
		return known && !allowed, nil
	}
	allowed, known := scope.GroupWideList(ctx, gvr)
	if !known {
		return false, apierrors.NewServiceUnavailable(fmt.Sprintf(
			"whether your groups may list %s across the cluster could not be checked now", gvr.Resource))
	}
	if allowed {
		return false, nil
	}
	allowed, known = scope.ClusterWideList(ctx, gvr)
	return !known || !allowed, nil
}

// failedSource is the source of a mode or scope that failed now: retryable,
// and it ends the stream for the client to reconnect (review 2, N6).
func failedSource(subscription *Subscription, cause error) informer.Source {
	subscription.setRelease(func() {})
	if !apierrors.IsServiceUnavailable(cause) {
		cause = apierrors.NewServiceUnavailable(fmt.Sprintf("the namespaces you may read could not be evaluated now: %v", cause))
	}
	return informer.NewFailedSource(cause)
}

// acquireLimitedSource builds the source of a non-single mode and records its
// release, which also gives the mode's scope reference back; every failure
// gives it back at once. The caller has already registered the subscription.
func (sm *SubscriptionManager) acquireLimitedSource(
	ctx context.Context,
	subscription *Subscription,
	request SubscribeRequest,
	mode sourceMode,
) (informer.Source, error) {
	clusterManager := sm.informerPool.GetClusterManager()
	if err := clusterManager.CheckAccess(ctx, request.ClusterName); err != nil {
		mode.releaseScope()
		return nil, fmt.Errorf("cluster %s: %w", request.ClusterName, err)
	}
	switch mode.kind {
	case sourceFailed:
		return failedSource(subscription, mode.failure), nil
	case sourceDenied:
		subscription.setRelease(mode.releaseScope)
		return informer.NewDeniedSource(apierrors.NewForbidden(
			schema.GroupResource{Group: mode.gvr.Group, Resource: mode.gvr.Resource}, "",
			fmt.Errorf("listing %s across the cluster is not allowed for this user", mode.gvr.Resource),
		)), nil
	case sourceNamespaceList:
		list, err := access.NewNamespaceListSource(ctx, mode.scope)
		if err != nil {
			mode.releaseScope()
			return failedSource(subscription, err), nil
		}
		subscription.setRelease(func() {
			list.Close()
			mode.releaseScope()
		})
		// The list follows the scope itself; the client hears of a new set
		// as from a namespace set (otherwise its footer keeps the first count).
		// The hook goes first and the first snapshot only fills an empty slot:
		// the list already follows the scope, and a change landing between the
		// two must neither go untold nor be overwritten by the older names.
		list.OnNamesChanged(func() { sm.followNamespaceList(subscription, list) })
		subscription.scope.current.CompareAndSwap(nil, &scopeSnapshot{
			scope: pbv1.SubscriptionScope_SUBSCRIPTION_SCOPE_NAMESPACES, namespaces: list.Names(),
		})
		return list, nil
	}

	namespaces, truncated, err := mode.scope.NamespacesFor(ctx, mode.gvr)
	if err != nil {
		mode.releaseScope()
		return failedSource(subscription, err), nil
	}
	callerCtx, hooks := sm.namespaceSetHooks(subscription, request, mode)
	// Each member reads as the caller's identity for its own namespace
	// The groups bindings name differ from namespace to namespace.
	// The grants are waited for once, here: grants that cannot be read now
	// are a retryable refusal of the stream, not members that fail
	// one by one on the set's goroutine.
	identity := subscription.identity
	_, decision, err := sm.resolveIdentity(ctx, identity, "")
	if err != nil {
		mode.releaseScope()
		return failedSource(subscription, err), nil
	}
	countIdentity(decision)
	set, err := sm.informerPool.AcquireNamespaceSet(ctx, informer.NamespaceSetOptions{
		ClusterName: request.ClusterName, ResourceType: request.ResourceType,
		IdentityFor: func(namespace string) (informer.Identity, error) {
			id, _, err := sm.resolveIdentity(context.Background(), identity, namespace)
			return id, err
		},
		MaxMembers: sm.accessRegistry.Config().MaxNamespaces, Hooks: hooks,
	}, namespaces)
	if err != nil {
		mode.releaseScope()
		return nil, err
	}
	subscription.scope.current.Store(&scopeSnapshot{
		scope: pbv1.SubscriptionScope_SUBSCRIPTION_SCOPE_NAMESPACES, namespaces: namespaces, truncated: truncated,
	})
	if sm.callerRegistry() != nil {
		subscription.namespaceSet.Store(set) // its members follow binding changes
	}
	cancelScope := mode.scope.SubscribeAs(callerCtx, func() { sm.followScope(subscription, set, mode) })
	subscription.setRelease(func() {
		cancelScope()
		set.Close()
		mode.releaseScope()
	})
	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.GetSubscriptionID(), "cluster": request.ClusterName,
		"resourceType": request.ResourceType, "namespaces": len(namespaces), "truncated": truncated,
	}).Info("Serving an all-namespaces subscription from the namespaces the user may read")
	return set, nil
}

// namespaceSetHooks returns the caller's context a namespace set reads and
// reports with, and the set's hooks. The subscription's own context carries no
// caller (it derives from the manager's): every later read and report
// rebuilds it, so they see the caller's personal layer.
func (sm *SubscriptionManager) namespaceSetHooks(subscription *Subscription, request SubscribeRequest, mode sourceMode) (context.Context, informer.NamespaceSetHooks) {
	callerCtx := subscription.identity.callerContext(context.Background())
	hooks := informer.NamespaceSetHooks{
		OnForbidden: func(namespace string) { mode.scope.ReportForbiddenAs(callerCtx, namespace, mode.gvr) },
	}
	if mode.limitedEnrichment {
		sm.attachEndpointHooks(&hooks, subscription, request)
	}
	return callerCtx, hooks
}

// acquireLimitedEnrichers takes the enrichment a namespace-set or namespace-list
// subscription can have: enrichers whose background reads follow
// the access scope — the pod-metrics poller polls per namespace (the
// MetricsPollerPool provider), the workload and namespace aggregators read pods
// (and the namespace enricher quotas) through the registry's limited source.
// Endpoints come per member through the set's hooks (attachEndpointHooks).
// Nodes are cluster-scoped and served denied, so they take nothing.
func (sm *SubscriptionManager) acquireLimitedEnrichers(request SubscribeRequest, subscription *Subscription) {
	if sm.skipRemoteClusterEnrichers(request) {
		return
	}
	if request.ResourceType == "pods" && sm.pollerPool != nil {
		sm.acquirePodMetrics(request, subscription)
	}
	if request.ResourceType == "namespaces" && sm.namespaceMetricsEnricher != nil {
		sm.acquireNamespaceMetricsEnricher(request, subscription)
	}
	if workloadResourceTypes[request.ResourceType] && sm.workloadMetricsEnricher != nil {
		sm.acquireWorkloadMetricsEnricher(request, subscription)
	}
}

var (
	endpointsGVR      = schema.GroupVersionResource{Version: "v1", Resource: "endpoints"}
	endpointSlicesGVR = schema.GroupVersionResource{Group: "discovery.k8s.io", Version: "v1", Resource: "endpointslices"}
	podsGVR           = schema.GroupVersionResource{Version: "v1", Resource: "pods"}
)

// podsRefusedClusterWide reports whether, with a limited own credential, Scout's identity
// may not list pods across the cluster. The node metrics aggregator reads every
// pod, so a nodes subscription the user may list then goes without it:
// no refused informer, no acquire wait. False for callers (no such registry) and
// when the review cannot answer.
func (sm *SubscriptionManager) podsRefusedClusterWide(cluster string) bool {
	// Held only for the call (review 2, N10).
	scope, release := sm.accessRegistry.Acquire(sm.ctx, cluster)
	defer release()
	if scope == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(sm.ctx, sm.accessRegistry.Config().SingleTimeout)
	defer cancel()
	allowed, known := scope.ClusterWideList(ctx, podsGVR)
	return known && !allowed
}

// attachEndpointHooks wires per-namespace endpoint enrichment into a services
// namespace set: a member that attaches takes the
// endpoint enricher for its namespace when the user may read endpoints and
// endpointslices there, a member that leaves gives it back. Both hooks run on
// the set's run goroutine, so acquisitions and releases are serialized, and the
// set's teardown at Unsubscribe releases every namespace taken.
func (sm *SubscriptionManager) attachEndpointHooks(hooks *informer.NamespaceSetHooks, subscription *Subscription, request SubscribeRequest) {
	if request.ResourceType != "services" || sm.endpointEnricher == nil || sm.skipRemoteClusterEnrichers(request) {
		return
	}
	subscription.usesEndpointEnrichment = request.IncludeTableCells && !request.IncludeObject
	cluster := request.ClusterName
	taken := make(map[string]bool)
	var mu sync.Mutex
	hooks.OnMemberAttached = func(namespace string) {
		ctx, cancel := context.WithTimeout(context.Background(), sm.accessRegistry.Config().SingleTimeout)
		readable := sm.accessRegistry.CanRead(ctx, cluster, namespace, endpointsGVR) &&
			sm.accessRegistry.CanRead(ctx, cluster, namespace, endpointSlicesGVR)
		cancel()
		if !readable {
			return
		}
		// No sync wait here: this runs on the set's goroutine.
		if err := sm.endpointEnricher.AcquireNoWait(cluster, namespace); err != nil {
			sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"cluster": cluster, "namespace": namespace, "error": err.Error(),
			}).Warn("Endpoint enrichment unavailable for a namespace of a limited services subscription")
			return
		}
		mu.Lock()
		taken[namespace] = true
		mu.Unlock()
	}
	hooks.OnMemberDetached = func(namespace string) {
		mu.Lock()
		held := taken[namespace]
		delete(taken, namespace)
		mu.Unlock()
		if held {
			sm.endpointEnricher.Release(cluster, namespace)
		}
	}
}

// followScope re-reads the scope after a change and moves the set. It runs on
// this subscription's own Scope subscriber goroutine — never on the set's run,
// never two at once, and a slow stream send holds back no other subscriber.
func (sm *SubscriptionManager) followScope(subscription *Subscription, set *informer.NamespaceSetInformer, mode sourceMode) {
	if subscription.ctx.Err() != nil {
		return
	}
	// The caller's identity on the subscription's lifetime (B1).
	ctx, cancel := context.WithTimeout(subscription.identity.callerContext(subscription.ctx), sm.accessRegistry.Config().EvaluationTimeout)
	defer cancel()
	namespaces, truncated, err := mode.scope.NamespacesFor(ctx, mode.gvr)
	if err != nil {
		return
	}
	set.SetNamespaces(namespaces)
	next := &scopeSnapshot{
		scope: pbv1.SubscriptionScope_SUBSCRIPTION_SCOPE_NAMESPACES, namespaces: namespaces, truncated: truncated,
	}
	if previous := subscription.scope.current.Swap(next); previous != nil && sameScope(previous, next) {
		return
	}
	sm.sendScopeUpdate(subscription)
}

// followNamespaceList records the namespace list's new names and tells the
// client. It runs on the list's scope notification goroutine, after the list
// delivered the rows' changes.
func (sm *SubscriptionManager) followNamespaceList(subscription *Subscription, list *access.NamespaceListSource) {
	if subscription.ctx.Err() != nil {
		return
	}
	next := &scopeSnapshot{scope: pbv1.SubscriptionScope_SUBSCRIPTION_SCOPE_NAMESPACES, namespaces: list.Names()}
	if previous := subscription.scope.current.Swap(next); previous != nil && sameScope(previous, next) {
		return
	}
	sm.sendScopeUpdate(subscription)
}

// sendScopeUpdate tells the client the source changed (STATE_UPDATE) with the
// subscription's current status, under the stream's send timeout.
func (sm *SubscriptionManager) sendScopeUpdate(subscription *Subscription) {
	metadata := &pbv1.SubscriptionMetadata{
		SubscriptionId: subscription.GetSubscriptionID(),
		ClusterId:      subscription.GetClusterName(),
		ResourceType:   subscription.GetResourceType(),
		Namespace:      subscription.GetNamespace(),
		Status:         sm.convertStatusToProto(subscription.GetStatus()),
	}
	subscription.FillScope(metadata)
	update := &pbv1.ResourceUpdate{
		EventType: pbv1.ResourceUpdate_STATE_UPDATE, Timestamp: timestamppb.Now(), Metadata: metadata,
	}
	if err := subscription.SendWithTimeout(update); err != nil {
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.GetSubscriptionID(), "error": err.Error(),
		}).Debug("Scope update not delivered")
	}
}

// FillScope writes the subscription's source into metadata: CLUSTER for an
// all-namespaces subscription on one informer, NAMESPACES with the namespaces
// for a namespace set, nothing for a namespaced request.
func (s *Subscription) FillScope(metadata *pbv1.SubscriptionMetadata) {
	if metadata == nil {
		return
	}
	snapshot := s.scope.current.Load()
	if snapshot == nil {
		return
	}
	metadata.Scope = snapshot.scope
	metadata.ScopeNamespaces = append([]string(nil), snapshot.namespaces...)
	metadata.ScopeTruncated = snapshot.truncated
}

func sameScope(a, b *scopeSnapshot) bool {
	if a.scope != b.scope || a.truncated != b.truncated || len(a.namespaces) != len(b.namespaces) {
		return false
	}
	for i := range a.namespaces {
		if a.namespaces[i] != b.namespaces[i] {
			return false
		}
	}
	return true
}
