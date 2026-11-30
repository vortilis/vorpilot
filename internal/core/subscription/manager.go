// Package subscription manages subscriptions to Kubernetes resources,
// integrated with the InformerPool to provide real-time events.
//
// Architecture:
//
// manager.go                  - the SubscriptionManager type
// manager_core.go             - constructor, CRUD, getters, Stop(), query methods
// manager_subscribe.go        - Subscribe/Unsubscribe and event handlers
// manager_streaming.go        - BroadcastEvent, sendEventToStream, filters, statistics
// manager_bulk.go             - performBulkSync, processChunk, prepopulate, cleanup
// manager_metrics.go          - registerMetricsCallback, handleMetricsPolled, METRICS_UPDATE
// manager_helpers.go          - sanitize utilities for protobuf
// manager_event_handler.go    - event handler extraction
// manager_degradation.go      - degradation/restoration handling
// manager_error_handling.go   - error handling, recovery, resilience
// manager_endpoint_updates.go         - endpoint-triggered MODIFIED events
// manager_namespace_metrics_updates.go - namespace-metrics-triggered MODIFIED events
// manager_enrichment.go              - enrichment methods (enrichNode/Namespace/WorkloadStructuredData)
// manager_node_metrics_updates.go    - node-metrics-triggered MODIFIED events
// manager_workload_metrics_updates.go - workload-metrics-triggered MODIFIED events
// manager_subscribe_scope.go         - source mode for all-namespaces subscriptions
package subscription

import (
	"context"
	"sync"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// TYPES
// ============================================================================

// SubscriptionManager manages all active subscriptions.
type SubscriptionManager struct {
	// Subscription collection
	subscriptions map[string]*Subscription
	mutex         sync.RWMutex

	// InformerPool integration
	informerPool *informer.InformerPool

	// MetricsPollerPool for pod enrichment
	pollerPool *metrics.MetricsPollerPool

	// Context for graceful shutdown
	ctx    context.Context
	cancel context.CancelFunc

	// Bulk sync configuration
	bulkSyncConfig *config.BulkSyncConfig

	// Lifecycle configuration for error handling
	lifecycleConfig *config.LifecycleConfig

	// EndpointEnricher for service endpoint enrichment
	endpointEnricher *EndpointEnricher

	// NodeMetricsEnricher for node metrics enrichment via MetricsAggregator
	nodeMetricsEnricher *NodeMetricsEnricher

	// NamespaceMetricsEnricher for namespace metrics enrichment
	namespaceMetricsEnricher *NamespaceMetricsEnricher

	// WorkloadMetricsEnricher for workload metrics enrichment
	workloadMetricsEnricher *WorkloadMetricsEnricher

	// accessRegistry is the access registry: an all-namespaces subscription
	// the caller may not list cluster-wide is served from the namespaces it
	// may read. nil — every subscription stays as it was.
	// Set once at wiring, before any Subscribe.
	accessRegistry *access.Registry

	// rekeySlots bounds the subscriptions moved to a new informer identity
	// at once (manager_rekey.go).
	rekeySlots chan struct{}

	// remoteEnrichment decides whether a remote cluster's subscriptions get the
	// background enrichers (remote_enrichment_gate.go); nil without
	// an informer pool.
	remoteEnrichment *remoteEnrichmentGate

	// Logger
	logger *logpkg.Logger
}

// SetAccessRegistry wires the access scope. Call before serving.
// The quota enricher reads as Scout's own credential, so it gets only a
// registry of that credential (the kubeconfig user's); for callers it
// reads as Scout's ServiceAccount.
func (sm *SubscriptionManager) SetAccessRegistry(registry *access.Registry) {
	sm.accessRegistry = registry
	if sm.namespaceMetricsEnricher != nil && !registry.ForCallers() {
		sm.namespaceMetricsEnricher.SetAccessRegistry(registry)
	}
	if registry.ForCallers() {
		// A binding change may widen an open subscription's
		// informer identity (manager_rekey.go).
		registry.OnSubjectsChanged(sm.subjectsChanged)
	}
}
