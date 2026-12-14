// Package service provides the gRPC service implementations of Scout.
//
// watch.go serves WatchService.WatchResources: entry checks (request,
// cluster visibility, readiness), the table-cell extractor with its CRD
// printer-column cache, and the subscription lifecycle of one stream. The
// stream is scoped to its cluster in the StreamGate, so a policy
// change that hides the cluster closes it with the entry check's answer.
package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/core/printers"
	"vortilis.com/vorpilot/internal/core/subscription"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// WatchService implements the gRPC WatchService for streaming resource updates.
type WatchService struct {
	pbv1.UnimplementedWatchServiceServer

	subscriptionManager *subscription.SubscriptionManager
	printerRegistry     *printers.Registry // Table cells extractor registry
	clusterManager      *kubernetes.ClusterManager
	crdColumns          bool          // Look up CRD printer columns (see NewWatchService)
	heartbeatInterval   time.Duration // Interval for heartbeat messages
	logger              *logpkg.Logger

	// CRD extractor cache: key = "clusterID/group/resource", value = *printers.CRDExtractor
	crdExtractorCache sync.Map
}

// crdCacheCallbackID is the callback ID for CRD cache invalidation.
const crdCacheCallbackID = "watch-service-crd-cache"

// NewWatchService creates a new WatchService.
//
// clientPool only switches the CRD printer-column lookup: nil turns it off
// (tests and fixtures pass nil for that). The lookup never takes a pooled
// client — the pool is for user-intent configs and this read is a background
// one (fetchCRDPrinterColumns).
func NewWatchService(
	subscriptionManager *subscription.SubscriptionManager,
	printerRegistry *printers.Registry,
	clusterManager *kubernetes.ClusterManager,
	clientPool *kubernetes.ClientPool,
	heartbeatInterval time.Duration,
	logger *logpkg.Logger,
) *WatchService {
	ws := &WatchService{
		subscriptionManager: subscriptionManager,
		printerRegistry:     printerRegistry,
		clusterManager:      clusterManager,
		crdColumns:          clientPool != nil,
		heartbeatInterval:   heartbeatInterval,
		logger:              logger,
	}

	// Register a callback to clear the CRD cache when a cluster changes
	if clusterManager != nil {
		// Register for all clusters (empty clusterID = global callback)
		clusterManager.RegisterInvalidationCallback("", crdCacheCallbackID, ws.onClusterInvalidation)
		logger.TypedInfo(logpkg.LogTypeGRPC, "Registered CRD cache invalidation callback")
	}

	return ws
}

// onClusterInvalidation is called when a cluster changes.
// It clears the CRD extractor cache for that cluster.
func (s *WatchService) onClusterInvalidation(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
	// Global callback - clear the whole cache on any cluster change.
	// This is safe because entries are recreated on the next request
	s.clearAllCRDCache(reason)
}

// Stop gracefully stops WatchService and cleans up resources.
// Should be called during application shutdown.
func (s *WatchService) Stop() {
	// Unregister invalidation callback to prevent memory leaks
	if s.clusterManager != nil {
		s.clusterManager.UnregisterInvalidationCallback("", crdCacheCallbackID)
		s.logger.TypedInfo(logpkg.LogTypeGRPC, "Unregistered CRD cache invalidation callback")
	}

	// Clear CRD cache
	s.clearAllCRDCache("shutdown")
}

// clearAllCRDCache clears the whole CRD cache.
// Called on global cluster changes (kubeconfig reload).
func (s *WatchService) clearAllCRDCache(reason string) {
	count := 0

	s.crdExtractorCache.Range(func(key, value any) bool {
		s.crdExtractorCache.Delete(key)
		count++
		return true
	})

	if count > 0 {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"entries_cleared": count,
			"reason":          reason,
		}).Info("Cleared all CRD extractor cache entries")
	}
}

// WatchResources streams resource changes.
func (s *WatchService) WatchResources(
	req *pbv1.WatchResourcesRequest,
	stream pbv1.WatchService_WatchResourcesServer,
) error {
	ctx := stream.Context()

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":             req.ClusterId,
		"resource_type":          req.ResourceType,
		"namespace":              req.Namespace,
		"label_selector":         req.LabelSelector,
		"field_selector":         req.FieldSelector,
		"include_table_cells":    req.IncludeTableCells,
		"include_object":         req.IncludeObject,
		"prefer_json_encoding":   req.PreferJsonEncoding,
		"bulk_sync_interval_min": req.BulkSyncIntervalMin,
	}).Info("New WatchResources request")

	// Validate the request
	if err := s.validateWatchResourcesRequest(req); err != nil {
		return status.Errorf(codes.InvalidArgument, "invalid request: %v", err)
	}

	// Scope the stream to its cluster BEFORE the entry check, so a
	// policy change racing this request is caught by the check or by the
	// StreamGate closure; a closed stream answers like the refused entry.
	clusterID := req.ClusterId
	clusteraccess.ScopeStream(ctx, clusterID, func() error {
		return watchRefusalStatus(clusterID, kubernetes.NewAccessRefusedError(clusterID))
	})

	// Visibility gate — first of all cluster work: the readiness gate
	// below would reveal a hidden cluster's status, the cell extractor would
	// read the shared discovery and CRD-column caches (and could cache a nil
	// extractor for everyone), and Subscribe acquires the enrichers before it
	// ever reaches InformerPool.GetOrCreate.
	if err := s.watchAccessError(ctx, req.ClusterId); err != nil {
		return err
	}

	// Backend defense-in-depth: refuse to open a subscription for a
	// not-ready cluster (UNVERIFIED = needs sign-in, UNHEALTHY = failed). Placed
	// BEFORE the extractor/Subscribe block so a rejected cluster never runs the
	// discovery-backed extractor and never acquires the poller/metrics/informer
	// (whose relist would otherwise fail → onSignInExpired → premature 🔴 + a dead
	// stream). Clean early return, no cleanup.
	if err := requireClusterReady(ctx, s.clusterManager, req.ClusterId); err != nil {
		return err
	}

	extractor := s.watchCellExtractor(ctx, req)
	sub, err := s.subscribeResources(req, extractor, stream)
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"error": err.Error(),
		}).Error("Failed to create subscription")
		return k8sstatus.Errorf(err, req.ClusterId, "failed to create subscription: %v", err)
	}

	subID := sub.GetSubscriptionID()

	// User sessions, where a deployment has them, are an extension's own
	// service. WatchResources does NOT register/deregister sessions — Watch is
	// data plane only.

	defer s.unsubscribeResources(subID)

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{"subscription_id": subID}).Info("Subscription created successfully")

	if err := s.sendInitialSubscriptionState(req, stream, sub, extractor); err != nil {
		return err
	}

	// Wait for client disconnect OR subscription force-close (e.g. monitorErrorTimeout).
	// Events are sent by SubscriptionManager, heartbeat by StateManager.
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-sub.Done():
		return nil
	}
}

// watchAccessError is the WatchResources entry check of the visibility gate.
// A refusal is returned as the status an absent cluster gets from the natural
// chain (Subscribe → InformerPool.GetOrCreate → rest.Config build), wrapped
// the same way at every layer, so a hidden cluster and an absent one are
// indistinguishable to the client; a not-loaded policy is Unavailable.
func (s *WatchService) watchAccessError(ctx context.Context, clusterID string) error {
	refusal := s.clusterManager.CheckAccess(ctx, clusterID)
	if refusal == nil {
		return nil
	}
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"error": refusal.Error(), "cluster_id": clusterID,
	}).Error("Failed to create subscription")
	return watchRefusalStatus(clusterID, refusal)
}

// watchRefusalStatus is the WatchResources status for a visibility refusal:
// the wrapping of the natural chain, so the entry check and a stream closed
// by a later policy change (StreamGate) answer exactly like an absent cluster.
func watchRefusalStatus(clusterID string, refusal error) error {
	err := fmt.Errorf("failed to get or create informer: failed to get rest config for cluster %s: %w", clusterID, refusal)
	return k8sstatus.Errorf(err, clusterID, "failed to create subscription: %v", err)
}

func (s *WatchService) watchCellExtractor(
	ctx context.Context,
	req *pbv1.WatchResourcesRequest,
) printers.CellExtractor {
	if !req.IncludeTableCells {
		return nil
	}
	includeNamespaceColumn := false
	if req.Namespace == "" && s.clusterManager != nil {
		if namespaced, err := s.clusterManager.IsNamespacedContext(ctx, req.ClusterId, req.ResourceType); err == nil {
			includeNamespaceColumn = namespaced
		}
	}
	return s.getExtractor(ctx, req.ClusterId, req.ResourceType, includeNamespaceColumn)
}

func (s *WatchService) subscribeResources(
	req *pbv1.WatchResourcesRequest,
	extractor printers.CellExtractor,
	stream pbv1.WatchService_WatchResourcesServer,
) (*subscription.Subscription, error) {
	return s.subscriptionManager.Subscribe(subscription.SubscribeRequest{
		ClusterName: req.ClusterId, ResourceType: req.ResourceType, Namespace: req.Namespace,
		LabelSelector: req.LabelSelector, FieldSelector: req.FieldSelector,
		IncludeTableCells: req.IncludeTableCells, IncludeObject: req.IncludeObject,
		CellExtractor: extractor, PreferJsonEncoding: req.PreferJsonEncoding,
		BulkSyncIntervalMin: req.BulkSyncIntervalMin,
	}, stream)
}

func (s *WatchService) unsubscribeResources(subscriptionID string) {
	if err := s.subscriptionManager.Unsubscribe(subscriptionID); err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"subscription_id": subscriptionID, "error": err.Error(),
		}).Warn("Failed to unsubscribe on stream end")
	}
}

func (s *WatchService) sendInitialSubscriptionState(
	req *pbv1.WatchResourcesRequest,
	stream pbv1.WatchService_WatchResourcesServer,
	sub *subscription.Subscription,
	extractor printers.CellExtractor,
) error {
	if err := s.sendSubscriptionMetadata(sub, pbv1.ResourceUpdate_STATE_UPDATE); err != nil {
		return err
	}
	if req.IncludeTableCells && extractor != nil {
		if err := s.sendTableDefinition(sub, extractor); err != nil {
			return err
		}
	}
	if req.IncludeBulkSync {
		return s.performBulkSync(stream, sub)
	}
	return nil
}

// validateWatchResourcesRequest validates a subscription request.
func (s *WatchService) validateWatchResourcesRequest(req *pbv1.WatchResourcesRequest) error {
	if req.ClusterId == "" {
		return fmt.Errorf("cluster_id is required")
	}
	if req.ResourceType == "" {
		return fmt.Errorf("resource_type is required")
	}
	// Note: include_object default semantic is "true" (backward compatible)
	// When include_table_cells=false, object is always included regardless of include_object
	// When include_table_cells=true && include_object=false → table-only mode
	return nil
}

// getExtractor returns the CellExtractor for the given resource type.
//
// It uses ClusterManager.ParseGVRContext() — the single type resolution
// (internal/kubernetes/gvr_resolve.go: the discovery cache, the static
// fallback and a discovery fetch, in tiers that depend on whether the health
// validator runs on this replica), shared by all paths: printer lookup,
// informer creation, unary API.
//
// This replaces the earlier hardcoded resourceTypeToGVR() switch, which
// duplicated knowledge from the Discovery API, did not support the extended
// resource type format (for example "discovery.k8s.io.endpointslices"), and
// could not reach the alpha/beta versions.
//
// Nil guard: in tests clusterManager may be nil → graceful fallback.
// In production clusterManager is never nil (validated in app.New/NewEmbedded).
func (s *WatchService) getExtractor(ctx context.Context, clusterID, resourceType string, includeNamespaceColumn bool) printers.CellExtractor {
	if s.clusterManager == nil {
		return s.printerRegistry.GetOrFallback("", includeNamespaceColumn)
	}
	resolved, err := s.clusterManager.ParseGVRContext(ctx, clusterID, resourceType)
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"resource_type": resourceType, "cluster_id": clusterID, "error": err.Error(),
		}).Error("Failed to resolve GVR for printer lookup")
		return s.printerRegistry.GetOrFallback("", includeNamespaceColumn)
	}
	gvrKey := printers.GVRKey(resolved.Group, resolved.Version, resolved.Resource)
	if extractor, ok := s.printerRegistry.Get(gvrKey); ok {
		return extractor
	}
	if extractor := s.getCRDExtractorWithGVR(ctx, clusterID, resourceType, resolved); extractor != nil {
		return extractor
	}
	return s.printerRegistry.GetOrFallback("", includeNamespaceColumn)
}

// getCRDExtractorWithGVR tries to get a CRD extractor for a custom resource.
// It takes the already resolved GVR from getExtractor() in order to:
//  1. Avoid a repeated ParseGVR call
//  2. Build the CRD name correctly from gvr.Resource (not from the raw
//     resourceType, which may be in the extended "group.resource" format)
//
// It makes one API call to get the CRD definition and caches the result.
// Returns nil if this is not a CRD or additionalPrinterColumns are not defined.
func (s *WatchService) getCRDExtractorWithGVR(ctx context.Context, clusterID, resourceType string, gvr schema.GroupVersionResource) printers.CellExtractor {
	// If the dependencies are not set (for example in tests), skip the CRD lookup
	if s.clusterManager == nil || !s.crdColumns {
		return nil
	}

	// The cache key is normalized through the resolved GVR (group + resource).
	// This ensures:
	// 1. "endpointslices" and "discovery.k8s.io.endpointslices" → one entry
	// 2. CRDs from different API groups with the same resource name → different entries
	cacheKey := clusterID + "/" + gvr.Group + "/" + gvr.Resource
	if cached, ok := s.crdExtractorCache.Load(cacheKey); ok {
		if extractor, ok := cached.(printers.CellExtractor); ok {
			return extractor
		}
		// nil in the cache means this is not a CRD or has no additionalPrinterColumns
		return nil
	}

	// CRD name: {resource}.{group} (uses gvr.Resource, not the raw resourceType)
	crdName := gvr.Resource
	if gvr.Group != "" {
		crdName = gvr.Resource + "." + gvr.Group
	}

	// Get the CRD definition
	crdColumns, err := s.fetchCRDPrinterColumns(ctx, clusterID, crdName)
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id": clusterID,
			"crd_name":   crdName,
			"error":      err.Error(),
		}).Debug("Failed to fetch CRD printer columns")
		// A visibility refusal (e.g. the policy changed after the entry
		// check) describes this caller, not the CRD: caching nil would strip
		// the columns from every caller that may see the cluster.
		if !kubernetes.IsAccessRefusal(err) {
			s.crdExtractorCache.Store(cacheKey, nil)
		}
		return nil
	}

	if len(crdColumns) == 0 {
		// A CRD without additionalPrinterColumns - use the fallback
		s.crdExtractorCache.Store(cacheKey, nil)
		return nil
	}

	// Create the CRD extractor
	extractor, err := printers.NewCRDExtractor(crdColumns)
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id": clusterID,
			"crd_name":   crdName,
			"error":      err.Error(),
		}).Warn("Failed to create CRD extractor")
		s.crdExtractorCache.Store(cacheKey, nil)
		return nil
	}

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":   clusterID,
		"crd_name":     crdName,
		"column_count": len(crdColumns),
	}).Info("Created CRD extractor from additionalPrinterColumns")

	s.crdExtractorCache.Store(cacheKey, extractor)
	return extractor
}

// fetchCRDPrinterColumns fetches additionalPrinterColumns from CRD definition.
func (s *WatchService) fetchCRDPrinterColumns(ctx context.Context, clusterID, crdName string) ([]printers.CRDColumn, error) {
	// Eager Background build: impersonation stamped from ctx inside GetExecRestConfig.
	config, err := s.clusterManager.GetExecRestConfig(ctx, clusterID, kubernetes.ExecIntentBackground)
	if err != nil {
		return nil, fmt.Errorf("failed to get cluster config: %w", err)
	}

	// A client of its own, not a pooled one: a pooled client keeps the exec
	// intent of the config it was built from, and the pool serves user
	// operations (ClientPool.GetDynamicClient). The result is cached per CRD, so
	// the build is rare; on the cached path it reuses the transport client-go
	// keeps for this TLS config, and release closes a private one.
	client, cleanup, err := kubernetes.NewRequestDynamicClient(config)
	if err != nil {
		return nil, fmt.Errorf("failed to get dynamic client: %w", err)
	}
	defer cleanup()

	// Get the CRD through the API
	crdGVR := schema.GroupVersionResource{
		Group:    "apiextensions.k8s.io",
		Version:  "v1",
		Resource: "customresourcedefinitions",
	}

	crdObj, err := client.Resource(crdGVR).Get(ctx, crdName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to get CRD %s: %w", crdName, err)
	}

	// Parse additionalPrinterColumns from the spec
	spec, found, err := unstructured.NestedMap(crdObj.Object, "spec")
	if err != nil || !found {
		return nil, fmt.Errorf("CRD %s has no spec", crdName)
	}

	return printers.ParseCRDColumnsFromSpec(spec)
}

// sendTableDefinition sends a TABLE_DEFINITION message describing the columns.
// It routes through Subscription.SafeSendMsg (streamMu-protected)
// so parallel subscription setup cannot race with the main streaming loop.
// The raw stream is no longer needed — message fields come from sub.
func (s *WatchService) sendTableDefinition(
	sub *subscription.Subscription,
	extractor printers.CellExtractor,
) error {
	columns := extractor.Columns()

	// Convert to protobuf PrinterColumn
	pbColumns := make([]*pbv1.PrinterColumn, len(columns))
	for i, col := range columns {
		pbColumns[i] = &pbv1.PrinterColumn{
			Name:        col.Name,
			Type:        col.Type,
			Format:      col.Format,
			Description: col.Description,
			Priority:    col.Priority,
		}
	}

	update := &pbv1.ResourceUpdate{
		EventType: pbv1.ResourceUpdate_TABLE_DEFINITION,
		Timestamp: timestamppb.Now(),
		Metadata: &pbv1.SubscriptionMetadata{
			SubscriptionId: sub.GetSubscriptionID(),
			ClusterId:      sub.GetClusterName(),
			ResourceType:   sub.GetResourceType(),
			Namespace:      sub.GetNamespace(),
			Status:         s.convertSubscriptionStatus(sub.GetStatus()),
		},
		TableDefinition: &pbv1.TableDefinition{
			Columns: pbColumns,
		},
	}

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"subscription_id": sub.GetSubscriptionID(),
		"column_count":    len(columns),
	}).Info("Sending TABLE_DEFINITION")

	// Route through SafeSendMsg (streamMu-protected) to avoid
	// racing with the main streaming goroutine's sends on the same stream.
	return sub.SafeSendMsg(update)
}

// sendSubscriptionMetadata sends the subscription metadata.
// It routes through Subscription.SafeSendMsg (streamMu-protected)
// so parallel subscription setup cannot race with the main streaming loop.
// The raw stream is no longer needed — metadata fields come from sub.
func (s *WatchService) sendSubscriptionMetadata(
	sub *subscription.Subscription,
	eventType pbv1.ResourceUpdate_EventType,
) error {
	metadata := &pbv1.SubscriptionMetadata{
		SubscriptionId: sub.GetSubscriptionID(),
		ClusterId:      sub.GetClusterName(),
		ResourceType:   sub.GetResourceType(),
		Namespace:      sub.GetNamespace(),
		Status:         s.convertSubscriptionStatus(sub.GetStatus()),
		SequenceNumber: 0, // TODO: Implement sequence numbering
	}
	sub.FillScope(metadata) // where an all-namespaces subscription reads from

	update := &pbv1.ResourceUpdate{
		EventType: eventType,
		Timestamp: timestamppb.Now(),
		Metadata:  metadata,
	}

	return sub.SafeSendMsg(update)
}

// performBulkSync performs the initial synchronization.
func (s *WatchService) performBulkSync(
	stream pbv1.WatchService_WatchResourcesServer,
	sub *subscription.Subscription,
) error {
	_ = stream // Bulk sync is now done entirely in the subscription manager
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{"subscription_id": sub.GetSubscriptionID()}).Info("Starting bulk sync")

	// Bulk sync is now done entirely in the subscription manager.
	// It sends BULK_SYNC_START, all objects (ADDED), and BULK_SYNC_END.
	// Nothing to do here - the subscription manager handles it all synchronously

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{"subscription_id": sub.GetSubscriptionID()}).Info("Bulk sync completed")
	return nil
}

// convertSubscriptionStatus converts the internal status to the protobuf status.
func (s *WatchService) convertSubscriptionStatus(status subscription.SubscriptionStatus) pbv1.SubscriptionStatus {
	switch status {
	case subscription.INITIALIZING:
		return pbv1.SubscriptionStatus_SUBSCRIPTION_INITIALIZING
	case subscription.SYNCHRONIZING:
		return pbv1.SubscriptionStatus_SUBSCRIPTION_SYNCHRONIZING
	case subscription.LIVE:
		return pbv1.SubscriptionStatus_SUBSCRIPTION_LIVE
	case subscription.DISCONNECTED:
		return pbv1.SubscriptionStatus_SUBSCRIPTION_DISCONNECTED
	default:
		return pbv1.SubscriptionStatus_SUBSCRIPTION_INITIALIZING
	}
}

// WatchDiscoveryAPI streams Discovery API changes.
// DEPRECATED: old API, use DiscoveryService.WatchKubernetesApiDiscovery instead.
// TODO: Remove after clients migrate to the new API
func (s *WatchService) WatchDiscoveryAPI(
	req *pbv1.WatchDiscoveryRequest,
	stream pbv1.WatchService_WatchDiscoveryAPIServer,
) error {
	return status.Error(codes.Unimplemented, "WatchDiscoveryAPI is deprecated, use DiscoveryService.WatchKubernetesApiDiscovery instead")
}

// ListSubscriptions returns the list of active subscriptions.
func (s *WatchService) ListSubscriptions(
	ctx context.Context,
	req *pbv1.ListSubscriptionsRequest,
) (*pbv1.ListSubscriptionsResponse, error) {
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":    req.ClusterId,
		"resource_type": req.ResourceType,
		"namespace":     req.Namespace,
		"page_size":     req.PageSize,
	}).Info("ListSubscriptions request")

	// Get the filtered subscriptions
	subscriptions := s.subscriptionManager.GetFilteredSubscriptions(
		req.ClusterId,
		req.ResourceType,
		req.Namespace,
		s.convertProtobufToSubscriptionStatus(req.Status),
	)

	// Convert to the protobuf format
	var pbSubscriptions []*pbv1.SubscriptionInfo
	for _, sub := range subscriptions {
		pbSub := s.convertSubscriptionToProtobuf(sub)
		pbSubscriptions = append(pbSubscriptions, pbSub)
	}

	// TODO: Implement pagination
	return &pbv1.ListSubscriptionsResponse{
		Subscriptions: pbSubscriptions,
		TotalCount:    int32(len(pbSubscriptions)),
	}, nil
}

// GetSubscription returns information about one subscription.
func (s *WatchService) GetSubscription(
	ctx context.Context,
	req *pbv1.GetSubscriptionRequest,
) (*pbv1.GetSubscriptionResponse, error) {
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{"subscription_id": req.SubscriptionId}).Info("GetSubscription request")

	subscription, exists := s.subscriptionManager.GetSubscriptionByID(req.SubscriptionId)
	if !exists {
		return nil, status.Errorf(codes.NotFound, "subscription not found: %s", req.SubscriptionId)
	}

	pbSub := s.convertSubscriptionToProtobuf(subscription)
	return &pbv1.GetSubscriptionResponse{
		Subscription: pbSub,
	}, nil
}

// GetSubscriptionStats returns subscription statistics.
func (s *WatchService) GetSubscriptionStats(
	ctx context.Context,
	req *pbv1.GetSubscriptionStatsRequest,
) (*pbv1.GetSubscriptionStatsResponse, error) {
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":               req.ClusterId,
		"resource_type":            req.ResourceType,
		"include_individual_stats": req.IncludeIndividualStats,
	}).Info("GetSubscriptionStats request")

	// Get the aggregated statistics
	aggregateStats := s.subscriptionManager.GetAggregatedStats()
	pbAggregateStats := s.convertStatsToProtobuf(aggregateStats)

	response := &pbv1.GetSubscriptionStatsResponse{
		AggregateStats: pbAggregateStats,
		CollectedAt:    timestamppb.Now(),
	}

	// Add the individual statistics if requested
	if req.IncludeIndividualStats {
		subscriptions := s.subscriptionManager.GetFilteredSubscriptions(
			req.ClusterId,
			req.ResourceType,
			"",                        // All namespaces
			subscription.INITIALIZING, // All statuses (a dummy value is used)
		)

		var individualStats []*pbv1.SubscriptionInfo
		for _, sub := range subscriptions {
			pbSub := s.convertSubscriptionToProtobuf(sub)
			individualStats = append(individualStats, pbSub)
		}

		response.IndividualStats = individualStats
	}

	return response, nil
}

// convertSubscriptionToProtobuf converts the internal subscription to the protobuf format.
func (s *WatchService) convertSubscriptionToProtobuf(sub *subscription.Subscription) *pbv1.SubscriptionInfo {
	config := sub.GetConfig()
	stats := sub.GetStats()
	statsData := stats.ToStatsData()

	metadata := &pbv1.SubscriptionMetadata{
		SubscriptionId: sub.GetSubscriptionID(),
		ClusterId:      sub.GetClusterName(),
		ResourceType:   sub.GetResourceType(),
		Namespace:      sub.GetNamespace(),
		Status:         s.convertSubscriptionStatus(sub.GetStatus()),
		SequenceNumber: statsData.SequenceNumber,
		Config: &pbv1.SubscriptionConfig{
			BufferSize:               int32(config.BufferSize),
			HeartbeatIntervalSeconds: int32(config.HeartbeatInterval.Seconds()),
			EnableCompression:        config.EnableCompression,
			MaxRetryCount:            int32(config.MaxRetryCount),
			WatchFields:              config.WatchFields,
		},
		Stats:        s.convertStatsToProtobuf(statsData),
		CreatedAt:    timestamppb.New(sub.GetCreatedAt()),
		LastActivity: timestamppb.New(sub.GetLastActivity()),
	}

	return &pbv1.SubscriptionInfo{
		Metadata:   metadata,
		ClientInfo: "gRPC client", // TODO: Get the real client information
		ActiveFilters: []string{
			sub.GetLabelSelector(),
			sub.GetFieldSelector(),
		},
	}
}

// convertStatsToProtobuf converts the statistics to the protobuf format.
func (s *WatchService) convertStatsToProtobuf(stats subscription.StatsData) *pbv1.SubscriptionStats {
	return &pbv1.SubscriptionStats{
		EventsSent:        stats.EventsSent,
		EventsDropped:     stats.EventsDropped,
		ErrorsCount:       stats.ErrorsCount,
		LastEventTime:     timestamppb.New(stats.LastEventTime),
		LastHeartbeatTime: timestamppb.New(stats.LastHeartbeatTime),
		AverageLatencyMs:  stats.AverageLatencyMs,
	}
}

// convertProtobufToSubscriptionStatus converts the protobuf status to the internal one.
func (s *WatchService) convertProtobufToSubscriptionStatus(status pbv1.SubscriptionStatus) subscription.SubscriptionStatus {
	switch status {
	case pbv1.SubscriptionStatus_SUBSCRIPTION_INITIALIZING:
		return subscription.INITIALIZING
	case pbv1.SubscriptionStatus_SUBSCRIPTION_SYNCHRONIZING:
		return subscription.SYNCHRONIZING
	case pbv1.SubscriptionStatus_SUBSCRIPTION_LIVE:
		return subscription.LIVE
	case pbv1.SubscriptionStatus_SUBSCRIPTION_DISCONNECTED:
		return subscription.DISCONNECTED
	default:
		return subscription.INITIALIZING // By default return all statuses
	}
}
