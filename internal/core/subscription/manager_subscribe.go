// Package subscription - SubscriptionManager Subscribe operation
//
// Contains Subscribe() — subscription creation (informer-based),
// plus the shared globals and the period-interval resolver used by Subscribe.
// The enrichers (metrics/endpoints) for remote clusters start only when
// the cluster's own access identity may read it (remoteEnrichmentGate).
//
// Related files:
// - manager_unsubscribe.go:       Unsubscribe + UnsubscribeByStream
// - manager_subscribe_events.go:  subscriptionEventHandler (informer event routing)
// - manager_event_handler.go:     subscriptionEventHandler type (informer handler adapter)
//
// Refactor history:
// - 2025-10-11: extracted from manager.go
// - 2026-01-30: the subscriptionEventHandler type moved to manager_event_handler.go
// - 2026-04-20: Subscribe/Unsubscribe split into separate files
package subscription

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/fields"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// workloadResourceTypes defines resource types that use WorkloadMetricsEnricher.
// Package-level var avoids map allocation on every Subscribe call.
// Reused in Subscribe and the push handler.
var workloadResourceTypes = map[string]bool{
	"deployments": true, "daemonsets": true, "statefulsets": true,
}

// enrichableResourceType maps accepted resource type forms to canonical short names.
// Clients may send extended format ("apps.deployments") which ParseGVR resolves
// correctly for informer creation, but enrichment conditions compare against
// short names. This whitelist normalizes only known enrichable resources,
// avoiding unsafe blind stripping (e.g. "events" vs "events.k8s.io.events").
var enrichableResourceType = map[string]string{
	"pods":              "pods",
	"services":          "services",
	"nodes":             "nodes",
	"namespaces":        "namespaces",
	"deployments":       "deployments",
	"apps.deployments":  "deployments",
	"daemonsets":        "daemonsets",
	"apps.daemonsets":   "daemonsets",
	"statefulsets":      "statefulsets",
	"apps.statefulsets": "statefulsets",
}

// resolveRepairInterval converts client-provided bulk_sync_interval_min to the
// periodic repair interval (the field no longer drives a full bulk
// sync). 0 = server default, -1 = repair only after a dropped event, >0 =
// client-specified interval in minutes.
func (sm *SubscriptionManager) resolveRepairInterval(clientMinutes int32) time.Duration {
	switch {
	case clientMinutes < 0:
		return 0
	case clientMinutes == 0:
		return sm.lifecycleConfig.SubscriptionRepair.Interval
	default:
		return time.Duration(clientMinutes) * time.Minute
	}
}

// Subscribe creates a new subscription and integrates it with the InformerPool.
func (sm *SubscriptionManager) Subscribe(request SubscribeRequest, stream grpc.ServerStream) (*Subscription, error) {
	// Validate the request
	if err := request.Validate(); err != nil {
		return nil, fmt.Errorf("invalid subscribe request: %w", err)
	}

	// Normalize extended resource type format for enrichment matching.
	// "apps.deployments" → "deployments" (via whitelist, not blind stripping).
	// Unknown formats pass through unchanged — ParseGVR handles them for informer creation.
	if canonical, ok := enrichableResourceType[request.ResourceType]; ok {
		request.ResourceType = canonical
	}

	subscription := sm.newSubscription(request, stream)

	// Create the advanced filters
	resourceFilters, err := NewResourceFilters(
		request.LabelSelector,
		request.FieldSelector,
		request.Namespace,
		"", // ResourceVersion is not used when creating a subscription
	)
	if err != nil {
		subscription.cancel()
		return nil, fmt.Errorf("failed to create resource filters: %w", err)
	}

	// Filters that match everything are no filters: nil keeps the
	// bulk sync and the event path off decoding for them.
	if !resourceFilters.IsEmpty() {
		resourceFilters.resource = request.ResourceType
		subscription.filters = resourceFilters
	}

	// Create the StateManager that manages the state
	subscription.stateManager = NewStateManager(subscription, sm.logger)

	// The source is chosen before enrichers: a namespace
	// set or a denied source must not take cluster-wide enrichment reads the
	// kubeconfig user is refused.
	streamCtx := stream.Context()
	mode := sm.chooseSourceMode(streamCtx, request)
	switch mode.kind {
	case sourceSingle:
		sm.acquireSubscriptionEnrichers(request, subscription)
	case sourceNamespaceSet, sourceNamespaceList:
		// Scout's own credential: the enrichers follow the scope; callers:
		// Scout's ServiceAccount across the cluster, filtered by the own cache
		if mode.limitedEnrichment {
			sm.acquireLimitedEnrichers(request, subscription)
		} else {
			sm.acquireSubscriptionEnrichers(request, subscription)
		}
	}

	// Add the subscription to the collection
	sm.addSubscription(subscription)

	// The only delivery path is the InformerPool.
	// The informer key follows the caller-credential decision for the stream's
	// caller (ClusterManager.CallerKey): a key whenever Scout acts as them — a
	// user without groups included — and "" only when it does not (no
	// extension, or it declines). A key-less informer reads as Scout's
	// ServiceAccount and is shared with the background enrichers.
	//
	// The informer's identity — and so its key — is the caller's
	// groups that the bindings of the request's scope name (informer_identity.go);
	// the subscription keeps the caller to recompute it when bindings change.
	subscription.identity = sm.newSubscriptionIdentity(streamCtx, request.ClusterName)

	source, err := sm.acquireSource(streamCtx, subscription, request, mode)
	if err != nil {
		subscription.identity.releaseHold()
		sm.releaseSubscriptionEnrichers(subscription)
		subscription.cancel()
		sm.removeSubscription(subscription.GetSubscriptionID())
		return nil, fmt.Errorf("failed to get or create informer: %w", err)
	}
	subscription.ownCache.Store(cacheViewOf(source))

	// Start the event handling goroutine for this subscription through the InformerPool
	go sm.subscriptionEventHandler(subscription, source)

	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"subscription_id": subscription.GetSubscriptionID(),
	}).Info("Started informer-based subscription")

	return subscription, nil
}

// acquireSource takes the subscription's source for mode and records how to
// release exactly it (never a release by a regenerated key, which
// after an invalidation could name someone else's entry).
func (sm *SubscriptionManager) acquireSource(
	ctx context.Context,
	subscription *Subscription,
	request SubscribeRequest,
	mode sourceMode,
) (informer.Source, error) {
	if mode.kind != sourceSingle {
		return sm.acquireLimitedSource(ctx, subscription, request, mode)
	}
	id, decision, err := sm.resolveIdentity(ctx, subscription.identity, request.Namespace)
	if err != nil {
		if apierrors.IsServiceUnavailable(err) {
			mode.releaseScope()
			return failedSource(subscription, err), nil
		}
		return nil, err
	}
	var managedInformer *informer.ManagedInformer
	target := &rekeyTarget{namespace: request.Namespace}
	name, single := singleObjectName(request.FieldSelector)
	if single {
		// A detail page: an informer on the one object, not
		// on its whole namespace — unless the server refuses the selector for
		// this resource (an aggregated API).
		managedInformer, err = sm.informerPool.GetOrCreateObjectAs(
			ctx, request.ClusterName, request.ResourceType, request.Namespace, name, id,
		)
		if err == nil {
			target.objectName = name
		}
	}
	if !single || errors.Is(err, informer.ErrObjectSelectorUnsupported) {
		managedInformer, err = sm.informerPool.GetOrCreateAs(
			ctx, request.ClusterName, request.ResourceType, request.Namespace, id,
		)
	}
	if errors.Is(err, informer.ErrIdentityNotActed) {
		// The cluster credential no longer acts as the identity chosen above:
		// retryable, the reconnect chooses again.
		mode.releaseScope()
		return failedSource(subscription, err), nil
	}
	if err != nil {
		return nil, err
	}
	subscription.setRelease(func() { sm.releaseAcquiredInformer(subscription, managedInformer) })
	subscription.identity.setCurrent(id, decision.Generation)
	countIdentity(decision)
	if id.FollowsGrants() {
		// A source whose identity follows the bindings (manager_rekey.go).
		subscription.rekeyTarget.Store(target)
		sm.checkRekeyRace(subscription, decision.Generation)
	}
	if mode.clusterWide {
		subscription.scope.current.Store(&scopeSnapshot{scope: pbv1.SubscriptionScope_SUBSCRIPTION_SCOPE_CLUSTER})
	}
	return managedInformer, nil
}

// singleObjectName returns the name when selector is exactly one
// metadata.name=<name> term — a subscription to one object (a detail page,
// one node's metrics). Any other selector keeps the namespace informer.
func singleObjectName(selector string) (string, bool) {
	if selector == "" {
		return "", false
	}
	parsed, err := fields.ParseSelector(selector)
	if err != nil || len(parsed.Requirements()) != 1 {
		return "", false
	}
	name, ok := parsed.RequiresExactMatch("metadata.name")
	return name, ok && name != ""
}

func (sm *SubscriptionManager) newSubscription(
	request SubscribeRequest,
	stream grpc.ServerStream,
) *Subscription {
	ctx, cancel := context.WithCancel(sm.ctx)
	bufferSize := sm.lifecycleConfig.Subscription.BufferSize // SCOUT_SUBSCRIPTION_BUFFER_SIZE
	if bufferSize <= 0 {
		bufferSize = 1000
	}
	config := &SubscriptionConfig{
		BufferSize: bufferSize, HeartbeatInterval: 30 * time.Second,
		EnableCompression: false, MaxRetryCount: 3, WatchFields: []string{},
		BulkSyncChunkSize: sm.bulkSyncConfig.ChunkSize,
		BulkSyncMaxChunks: sm.bulkSyncConfig.MaxChunks,
	}
	now := time.Now()
	stats := &SubscriptionStats{LastEventTime: now, LastHeartbeatTime: now}
	return &Subscription{
		subscriptionID: sm.generateSubscriptionID(), clusterName: request.ClusterName,
		resourceType: request.ResourceType, namespace: request.Namespace, stream: stream,
		eventChannel: make(chan ResourceEvent, config.BufferSize), status: INITIALIZING,
		createdAt: now, lastActivity: now, config: config, stats: stats,
		includeTableCells: request.IncludeTableCells, includeObject: request.IncludeObject,
		cellExtractor: request.CellExtractor, preferJsonEncoding: request.PreferJsonEncoding,
		resyncSignal:       make(chan struct{}, 1),
		repairInterval:     sm.resolveRepairInterval(request.BulkSyncIntervalMin),
		repairSignal:       make(chan struct{}, 1),
		swapSignal:         make(chan struct{}, 1),
		maxDirty:           sm.lifecycleConfig.SubscriptionRepair.MaxDirty,
		streamSendTimeout:  sm.lifecycleConfig.Subscription.StreamSendTimeout,
		streamSendInterval: sm.lifecycleConfig.Subscription.StreamSendInterval,
		ctx:                ctx, cancel: cancel,
		hybridBuffer: NewHybridBuffer(sm.lifecycleConfig.Subscription.EventBufferSize),
		sentObjects:  make(map[string]sentRecord),
	}
}

func (sm *SubscriptionManager) acquireSubscriptionEnrichers(
	request SubscribeRequest,
	subscription *Subscription,
) {
	if sm.skipRemoteClusterEnrichers(request) {
		return
	}
	if request.ResourceType == "pods" && sm.pollerPool != nil {
		sm.acquirePodMetrics(request, subscription)
	}
	if request.ResourceType == "services" && sm.endpointEnricher != nil {
		sm.acquireEndpointEnricher(request, subscription)
	}
	if request.ResourceType == "nodes" && sm.nodeMetricsEnricher != nil && !sm.podsRefusedClusterWide(request.ClusterName) {
		sm.acquireNodeMetricsEnricher(request, subscription)
	}
	if request.ResourceType == "namespaces" && sm.namespaceMetricsEnricher != nil {
		sm.acquireNamespaceMetricsEnricher(request, subscription)
	}
	if workloadResourceTypes[request.ResourceType] && sm.workloadMetricsEnricher != nil {
		sm.acquireWorkloadMetricsEnricher(request, subscription)
	}
}

// skipRemoteClusterEnrichers reports whether an enrichable subscription targets
// a remote cluster whose enrichment must not start. Every enricher here
// (pod metrics poller, endpoints, node/namespace/workload metrics) reads the
// cluster in the background with the base credential and no impersonation; on
// a remote cluster that is the connection's own access identity, which reads
// only what the remote side grants it. So the enrichers start exactly as on a
// direct cluster when that identity may read the cluster
// (remoteEnrichmentGate), and otherwise the subscription is served without
// enrichment data, as when the corresponding pool is not configured, and
// Release has nothing to undo.
//
// Logs one Info line per skipped subscription; non-enrichable resource types
// and direct clusters return early without a review.
func (sm *SubscriptionManager) skipRemoteClusterEnrichers(request SubscribeRequest) bool {
	if _, enrichable := enrichableResourceType[request.ResourceType]; !enrichable || sm.informerPool == nil {
		return false
	}
	if !sm.informerPool.GetClusterManager().IsRemoteCluster(request.ClusterName) {
		return false
	}
	allowed, err := sm.remoteEnrichment.allowed(request.ClusterName)
	if allowed {
		return false
	}
	fields := map[string]any{
		"cluster": request.ClusterName, "resourceType": request.ResourceType, "namespace": request.Namespace,
	}
	if err != nil {
		fields["error"] = err.Error()
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, fields).
			Info("Remote cluster: subscription served without enrichment — its access identity's read access could not be checked")
		return true
	}
	sm.logger.TypedWithFields(logpkg.LogTypeSubscription, fields).
		Info("Remote cluster: subscription served without enrichment — its access identity may not read the cluster")
	return true
}

func (sm *SubscriptionManager) acquirePodMetrics(
	request SubscribeRequest,
	subscription *Subscription,
) {
	entry, err := sm.pollerPool.Acquire(
		request.ClusterName, sm.informerPool.GetClusterManager(),
		metrics.DefaultPollerConfig(request.ClusterName),
	)
	if err != nil {
		sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": request.ClusterName, "error": err.Error(),
		}).Warn("Failed to acquire metrics poller - pods will not have usage data")
		return
	}
	subscription.pollerEntry = entry
	subscription.metricsChangeDetector = NewMetricsChangeDetector(sm.logger)
	subscription.enricher = NewPodEnricher(entry, subscription.metricsChangeDetector, sm.logger)
	if err := entry.CreatePoller(); err != nil {
		sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": request.ClusterName, "error": err.Error(),
		}).Warn("Failed to create poller - pods will not have usage data")
	}
	sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": request.ClusterName,
	}).Info("Acquired metrics poller for pod enrichment")
	subscription.bulkSyncPhase.Store(true)
	if err := sm.registerMetricsCallback(subscription); err != nil {
		sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": request.ClusterName, "error": err.Error(),
		}).Warn("Failed to register metrics callback - METRICS_UPDATE events will not be sent")
	}
	sm.registerLifecycleCallbacks(subscription)
}

func (sm *SubscriptionManager) acquireEndpointEnricher(
	request SubscribeRequest,
	subscription *Subscription,
) {
	if err := sm.endpointEnricher.Acquire(request.ClusterName, request.Namespace); err != nil {
		sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": request.ClusterName, "namespace": request.Namespace, "error": err.Error(),
		}).Warn("Failed to acquire endpoint enricher - services will not have endpoint data")
		return
	}
	subscription.hasEndpointEnricher = true
	subscription.usesEndpointEnrichment = request.IncludeTableCells && !request.IncludeObject
	sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": request.ClusterName, "namespace": request.Namespace,
		"usesEndpointEnrichment": subscription.usesEndpointEnrichment,
	}).Info("Acquired endpoint enricher for service structured_data")
}

func (sm *SubscriptionManager) acquireNodeMetricsEnricher(
	request SubscribeRequest,
	subscription *Subscription,
) {
	if err := sm.nodeMetricsEnricher.Acquire(sm.ctx, request.ClusterName); err != nil {
		sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": request.ClusterName, "error": err.Error(),
		}).Warn("Failed to acquire node metrics enricher - nodes will not have metrics data")
		return
	}
	subscription.hasNodeMetricsEnricher = true
	subscription.usesNodeMetricsEnrichment = request.IncludeTableCells && !request.IncludeObject
	sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":                   request.ClusterName,
		"usesNodeMetricsEnrichment": subscription.usesNodeMetricsEnrichment,
	}).Info("Acquired node metrics enricher for node structured_data")
}

func (sm *SubscriptionManager) acquireNamespaceMetricsEnricher(
	request SubscribeRequest,
	subscription *Subscription,
) {
	if err := sm.namespaceMetricsEnricher.Acquire(sm.ctx, request.ClusterName); err != nil {
		sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": request.ClusterName, "error": err.Error(),
		}).Warn("Failed to acquire namespace metrics enricher - namespaces will not have metrics data")
		return
	}
	subscription.hasNamespaceMetricsEnricher = true
	subscription.usesNamespaceMetricsEnrichment = request.IncludeTableCells && !request.IncludeObject
	sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":                        request.ClusterName,
		"usesNamespaceMetricsEnrichment": subscription.usesNamespaceMetricsEnrichment,
	}).Info("Acquired namespace metrics enricher for namespace structured_data")
}

func (sm *SubscriptionManager) acquireWorkloadMetricsEnricher(
	request SubscribeRequest,
	subscription *Subscription,
) {
	if err := sm.workloadMetricsEnricher.Acquire(sm.ctx, request.ClusterName); err != nil {
		sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": request.ClusterName, "error": err.Error(),
		}).Warn("Failed to acquire workload metrics enricher - workloads will not have metrics data")
		return
	}
	subscription.hasWorkloadMetricsEnricher = true
	subscription.usesWorkloadMetricsEnrichment = request.IncludeTableCells && !request.IncludeObject
	sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": request.ClusterName, "resourceType": request.ResourceType,
		"usesWorkloadMetricsEnrichment": subscription.usesWorkloadMetricsEnrichment,
	}).Info("Acquired workload metrics enricher for workload structured_data")
}

func (sm *SubscriptionManager) releaseSubscriptionEnrichers(subscription *Subscription) {
	if subscription.pollerEntry != nil && sm.pollerPool != nil {
		sm.unregisterMetricsCallback(subscription)
		sm.unregisterLifecycleCallbacks(subscription)
		sm.pollerPool.Release(subscription.clusterName)
		sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": subscription.clusterName, "subscriptionID": subscription.subscriptionID,
		}).Info("Released metrics poller for subscription")
	}
	if subscription.hasEndpointEnricher && sm.endpointEnricher != nil {
		sm.endpointEnricher.Release(subscription.clusterName, subscription.namespace)
		sm.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": subscription.clusterName, "namespace": subscription.namespace,
			"subscriptionID": subscription.subscriptionID,
		}).Info("Released endpoint enricher for subscription")
	}
	if subscription.hasNodeMetricsEnricher && sm.nodeMetricsEnricher != nil {
		sm.nodeMetricsEnricher.Release(subscription.clusterName)
	}
	if subscription.hasNamespaceMetricsEnricher && sm.namespaceMetricsEnricher != nil {
		sm.namespaceMetricsEnricher.Release(subscription.clusterName)
	}
	if subscription.hasWorkloadMetricsEnricher && sm.workloadMetricsEnricher != nil {
		sm.workloadMetricsEnricher.Release(subscription.clusterName)
	}
}
