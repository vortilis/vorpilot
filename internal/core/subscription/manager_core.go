// Package subscription - SubscriptionManager core functionality
//
// Contains:
// - NewSubscriptionManager - the constructor
// - Basic CRUD methods (add/remove/get subscription)
// - Getters for components (ClusterManager, etc.)
// - Stop() - graceful shutdown
//
// Refactoring 2025-10-11: extracted from manager.go
package subscription

import (
	"context"
	"maps"
	"time"

	"github.com/google/uuid"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// NewSubscriptionManager creates a new subscription manager.
// aggregatorPool may be nil — in that case NodeMetricsEnricher won't be created.
// namespaceAggregatorPool may be nil — in that case NamespaceMetricsEnricher won't be created.
// workloadAggregatorPool may be nil — in that case WorkloadMetricsEnricher won't be created.
func NewSubscriptionManager(
	informerPool *informer.InformerPool,
	pollerPool *metrics.MetricsPollerPool,
	aggregatorPool *metrics.MetricsAggregatorPool,
	namespaceAggregatorPool *metrics.NamespaceMetricsAggregatorPool,
	workloadAggregatorPool *metrics.WorkloadMetricsAggregatorPool,
	logger *logpkg.Logger,
) *SubscriptionManager {
	ctx, cancel := context.WithCancel(context.Background())

	// Load the lifecycle configuration (includes BulkSync, Subscription resilience, etc)
	lifecycleConfig := config.LoadLifecycleConfigFromEnv()

	// Validate BulkSync config
	if err := lifecycleConfig.BulkSync.Validate(); err != nil {
		logger.TypedWithFields(logpkg.LogTypeConfig, map[string]any{"error": err.Error()}).Warn("Invalid bulk sync config, using defaults")
		lifecycleConfig.BulkSync = *config.DefaultBulkSyncConfig()
	}

	// Log configuration
	logger.TypedWithFields(logpkg.LogTypeConfig, map[string]any{
		"bulk_sync_chunk_size":   lifecycleConfig.BulkSync.ChunkSize,
		"bulk_sync_max_chunks":   lifecycleConfig.BulkSync.MaxChunks,
		"bulk_sync_max_objects":  lifecycleConfig.BulkSync.GetMaxObjects(),
		"error_timeout":          lifecycleConfig.Subscription.ErrorTimeout,
		"full_resync_batch_size": lifecycleConfig.Subscription.FullResyncBatchSize,
		"resync_batch_delay":     lifecycleConfig.Subscription.ResyncBatchDelay,
	}).Info("Loaded lifecycle configuration")

	manager := &SubscriptionManager{
		subscriptions:    make(map[string]*Subscription),
		rekeySlots:       make(chan struct{}, rekeyWorkers),
		informerPool:     informerPool,
		pollerPool:       pollerPool,
		ctx:              ctx,
		cancel:           cancel,
		bulkSyncConfig:   &lifecycleConfig.BulkSync,
		lifecycleConfig:  lifecycleConfig,                           // NEW (Resilience)
		endpointEnricher: NewEndpointEnricher(informerPool, logger), // NEW (structured_data)
		logger:           logger,
	}

	// Wire endpoint enricher callback and config AFTER SM creation (circular dependency resolution).
	// Both setters are one-time calls at initialization, not thread-safe by design.
	manager.endpointEnricher.SetOnChange(manager.onEndpointChanged)
	manager.endpointEnricher.SetDebounceDelay(lifecycleConfig.Subscription.EndpointEnricherDebounce)

	// Wire node metrics enricher (only if aggregatorPool provided)
	if aggregatorPool != nil {
		manager.nodeMetricsEnricher = NewNodeMetricsEnricher(manager.ctx, aggregatorPool, logger)
		manager.nodeMetricsEnricher.SetOnChange(manager.onNodeMetricsChanged)
		manager.nodeMetricsEnricher.SetOnDegradation(manager.onNodeMetricsDegradation)
		manager.nodeMetricsEnricher.SetDebounceDelay(lifecycleConfig.Subscription.NodeMetricsEnricherDebounce)
		manager.nodeMetricsEnricher.SetAcquireTimeout(lifecycleConfig.Subscription.NodeMetricsEnricherAcquireTimeout)
	}

	// Wire namespace metrics enricher (only if namespaceAggregatorPool provided)
	if namespaceAggregatorPool != nil {
		manager.namespaceMetricsEnricher = NewNamespaceMetricsEnricher(
			manager.ctx, namespaceAggregatorPool, informerPool, logger)
		manager.namespaceMetricsEnricher.SetOnChange(manager.onNamespaceMetricsChanged)
		manager.namespaceMetricsEnricher.SetOnDegradation(manager.onNamespaceMetricsDegradation)
		manager.namespaceMetricsEnricher.SetDebounceDelay(lifecycleConfig.Subscription.NamespaceMetricsEnricherDebounce)
		manager.namespaceMetricsEnricher.SetAcquireTimeout(lifecycleConfig.Subscription.NamespaceMetricsEnricherAcquireTimeout)
	}

	// Wire workload metrics enricher (only if workloadAggregatorPool provided)
	if workloadAggregatorPool != nil {
		manager.workloadMetricsEnricher = NewWorkloadMetricsEnricher(
			manager.ctx, workloadAggregatorPool, logger)
		manager.workloadMetricsEnricher.SetOnChange(manager.onWorkloadMetricsChanged)
		manager.workloadMetricsEnricher.SetOnDegradation(manager.onWorkloadMetricsDegradation)
		manager.workloadMetricsEnricher.SetDebounceDelay(lifecycleConfig.Subscription.WorkloadMetricsEnricherDebounce)
		manager.workloadMetricsEnricher.SetAcquireTimeout(lifecycleConfig.Subscription.WorkloadMetricsEnricherAcquireTimeout)
	}

	// A remote cluster is enriched only when its own access identity may
	// read it in the background. The answer lives as long as an
	// access evaluation (the registry's RefreshTTL) and the review is bounded by
	// the registry's single-review timeout; both are read at call time, since
	// the registry is wired after the manager (SetAccessRegistry; defaults
	// without one).
	if informerPool != nil {
		manager.remoteEnrichment = newRemoteEnrichmentGate(func(cluster string) (bool, error) {
			return informerPool.GetClusterManager().RemoteIdentityCanList(
				cluster, podsGVR, manager.accessRegistry.Config().SingleTimeout)
		}, func() time.Duration { return manager.accessRegistry.Config().RefreshTTL })
	}

	logger.TypedInfo(logpkg.LogTypeSubscription, "SubscriptionManager initialized successfully")
	return manager
}

// ============================================================================
// BASIC CRUD OPERATIONS
// ============================================================================

// generateSubscriptionID creates a unique subscription ID.
func (sm *SubscriptionManager) generateSubscriptionID() string {
	return uuid.New().String()
}

// addSubscription adds a subscription to the collection (thread-safe).
func (sm *SubscriptionManager) addSubscription(subscription *Subscription) {
	sm.mutex.Lock()
	defer sm.mutex.Unlock()
	sm.subscriptions[subscription.subscriptionID] = subscription
}

// removeSubscription removes a subscription from the collection (thread-safe).
func (sm *SubscriptionManager) removeSubscription(subscriptionID string) {
	sm.mutex.Lock()
	defer sm.mutex.Unlock()
	delete(sm.subscriptions, subscriptionID)
}

// getSubscription gets a subscription by ID (thread-safe).
func (sm *SubscriptionManager) getSubscription(subscriptionID string) (*Subscription, bool) {
	sm.mutex.RLock()
	defer sm.mutex.RUnlock()
	subscription, exists := sm.subscriptions[subscriptionID]
	return subscription, exists
}

// GetAllSubscriptions returns a copy of all subscriptions, for the debug endpoint.
func (sm *SubscriptionManager) GetAllSubscriptions() map[string]*Subscription {
	sm.mutex.RLock()
	defer sm.mutex.RUnlock()

	// Make a copy for safe access
	result := make(map[string]*Subscription, len(sm.subscriptions))
	maps.Copy(result, sm.subscriptions)
	return result
}

// SubscriptionsByCluster counts the open subscriptions per cluster (scraped
// by the operational metrics).
func (sm *SubscriptionManager) SubscriptionsByCluster() map[string]int {
	sm.mutex.RLock()
	defer sm.mutex.RUnlock()
	out := make(map[string]int)
	for _, subscription := range sm.subscriptions {
		out[subscription.GetClusterName()]++
	}
	return out
}

// GetSubscriptionCount returns the number of active subscriptions.
func (sm *SubscriptionManager) GetSubscriptionCount() int {
	sm.mutex.RLock()
	defer sm.mutex.RUnlock()
	return len(sm.subscriptions)
}

// ============================================================================
// COMPONENT GETTERS
// ============================================================================

// GetClusterManager returns the ClusterManager from the InformerPool.
func (sm *SubscriptionManager) GetClusterManager() *kubernetes.ClusterManager {
	return sm.informerPool.GetClusterManager()
}

// ============================================================================
// LIFECYCLE MANAGEMENT
// ============================================================================

// Stop stops the SubscriptionManager and frees its resources.
func (sm *SubscriptionManager) Stop() error {
	sm.logger.TypedInfo(logpkg.LogTypeSubscription, "Stopping SubscriptionManager")

	// Cancel the context
	sm.cancel()

	// Close all subscriptions
	sm.mutex.RLock()
	subscriptionIDs := make([]string, 0, len(sm.subscriptions))
	for id := range sm.subscriptions {
		subscriptionIDs = append(subscriptionIDs, id)
	}
	sm.mutex.RUnlock()

	// Unsubscribe each subscription
	for _, id := range subscriptionIDs {
		if err := sm.Unsubscribe(id); err != nil {
			sm.logger.WithFields(map[string]any{
				"subscription_id": id,
				"error":           err.Error(),
			}).Warn("Failed to unsubscribe during shutdown")
		}
	}

	// Stop enrichers AFTER all unsubscribes (releases) completed
	if sm.nodeMetricsEnricher != nil {
		sm.nodeMetricsEnricher.Stop()
	}
	if sm.namespaceMetricsEnricher != nil {
		sm.namespaceMetricsEnricher.Stop()
	}
	if sm.workloadMetricsEnricher != nil {
		sm.workloadMetricsEnricher.Stop()
	}

	sm.logger.TypedInfo(logpkg.LogTypeSubscription, "SubscriptionManager stopped successfully")
	return nil
}

// ============================================================================
// QUERY & STATS METHODS
// ============================================================================

// GetSubscriptionByID returns a subscription by ID.
func (sm *SubscriptionManager) GetSubscriptionByID(subscriptionID string) (*Subscription, bool) {
	sm.mutex.RLock()
	defer sm.mutex.RUnlock()

	subscription, exists := sm.subscriptions[subscriptionID]
	return subscription, exists
}

// GetFilteredSubscriptions returns subscriptions matching the filters.
func (sm *SubscriptionManager) GetFilteredSubscriptions(
	clusterID, resourceType, namespace string,
	status SubscriptionStatus,
) []*Subscription {
	sm.mutex.RLock()
	defer sm.mutex.RUnlock()

	var result []*Subscription
	for _, subscription := range sm.subscriptions {
		// Filter by cluster
		if clusterID != "" && subscription.clusterName != clusterID {
			continue
		}

		// Filter by resource type
		if resourceType != "" && subscription.resourceType != resourceType {
			continue
		}

		// Filter by namespace
		if namespace != "" && subscription.namespace != namespace {
			continue
		}

		// Filter by status
		if status != INITIALIZING && subscription.GetStatus() != status {
			continue
		}

		result = append(result, subscription)
	}

	return result
}
