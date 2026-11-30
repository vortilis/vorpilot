// Package metrics - aggregator.go
//
// Implements MetricsAggregator, the central component that collects and
// aggregates performance metrics from Kubernetes clusters.
//
// Key model: Event-Driven Reactive Aggregation
// - Reacts to informer events (Pod, Node, PodMetrics, NodeMetrics)
// - Recalculates aggregated metrics immediately
// - Sends updates to all subscribers
//
// Module files:
// - aggregator.go: Core struct, constructor, basic getters
// - aggregator_subscriptions.go: Subscribe/Unsubscribe, broadcast, streaming
// - aggregator_recalculate.go: Recalculate, merge, callbacks
// - aggregator_resilience.go: Error handling, recovery, state transitions
//
// Thread-safety: all public methods are thread-safe
package metrics

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/tools/cache"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// AggregatorState represents the current state of MetricsAggregator
//
// State transitions:
//
//	INITIALIZING → RUNNING (Start() completes successfully)
//	INITIALIZING → INVALIDATING (Start() finds its sources invalidated meanwhile)
//	RUNNING → INVALIDATING (OnInvalidation() called with METADATA changeType)
//	INVALIDATING → RUNNING (reconcileSource took current sources — informer pool
//	                        hook, health check tick or poller recovery)
//	RUNNING → RUNNING (reconcileSource replaced sources the pool no longer serves)
//	RUNNING → STOPPING (Stop() called)
//	INVALIDATING → STOPPING (Stop() called during invalidation)
//	STOPPING → STOPPED (Cleanup complete)
//
// Every transition is made under the aggregator's lifecycle lock.
//
// States:
//
//	INITIALIZING: Aggregator created but not yet started
//	RUNNING: Normal operation, informers active, metrics collection working
//	INVALIDATING: Graceful recovery in progress (METADATA invalidation - token rotation)
//	             Aggregator sends ERROR events, its handlers are removed, the
//	             source reconcile takes the informers of the new client
//	STOPPING: Shutdown in progress
//	STOPPED: Aggregator fully stopped, resources cleaned up
type AggregatorState int32

const (
	AggregatorStateInitializing AggregatorState = iota
	AggregatorStateRunning
	AggregatorStateInvalidating
	AggregatorStateStopping
	AggregatorStateStopped
)

// String returns string representation of state
func (s AggregatorState) String() string {
	switch s {
	case AggregatorStateInitializing:
		return "INITIALIZING"
	case AggregatorStateRunning:
		return "RUNNING"
	case AggregatorStateInvalidating:
		return "INVALIDATING"
	case AggregatorStateStopping:
		return "STOPPING"
	case AggregatorStateStopped:
		return "STOPPED"
	default:
		return fmt.Sprintf("UNKNOWN(%d)", s)
	}
}

// MetricsAggregator collects and aggregates performance metrics
//
// Architecture:
// 1. Receives events from informers (Pod, Node, PodMetrics, NodeMetrics)
// 2. Recalculates aggregated metrics for the affected nodes
// 3. Sends updates to all subscribers with ACL filtering
//
// Lifecycle:
// 1. Create: NewMetricsAggregator()
// 2. Start: starts informers and begins processing events
// 3. Subscribe: clients subscribe to updates
// 4. Events: handles informer events
// 5. Stop: stops informers and releases resources
//
// Thread-safety and cache isolation:
// - nodeSpecCache: guarded by specMutex (RWMutex) - updated on Pod/Node events
// - nodeUsageCache: guarded by usageMutex (RWMutex) - updated on metrics polling
// - podToNodeIndex: guarded by indexMutex (RWMutex)
// - podMetricsCache: guarded by indexMutex (RWMutex)
// - subscribers: guarded by subMutex (RWMutex)
// - refCount: atomic operations
//
// Cache isolation design:
// Spec and usage metrics are stored separately to avoid a race condition:
// - Spec (requests/limits) is updated often (burst of Pod events during deployments)
// - Usage is updated rarely (polling ~30s)
// On broadcast both caches are merged via mergeNodeMetrics()
type MetricsAggregator struct {
	// config - aggregator configuration
	config *MetricsAggregatorConfig

	// logger - structured logger
	logger *logpkg.Logger

	// informerPool - informer pool for access to Kubernetes data
	informerPool *informer.InformerPool

	// nodeSpecCache - cache of spec metrics (requests/limits) per node
	// Key: node name, Value: *NodeSpecMetrics
	// Updated on Pod events (high frequency)
	// Protected by specMutex
	nodeSpecCache map[string]*NodeSpecMetrics

	// specMutex - guards nodeSpecCache against concurrent access
	specMutex sync.RWMutex

	// nodeUsageCache - cache of usage metrics per node
	// Key: node name, Value: *NodeUsageMetrics
	// Updated on metrics polling (low frequency ~30s)
	// Protected by usageMutex
	nodeUsageCache map[string]*NodeUsageMetrics

	// usageMutex - guards nodeUsageCache against concurrent access
	usageMutex sync.RWMutex

	// Debouncing for Pod events
	// pendingNodes - set of nodes waiting for recalculation
	// Protected by debounceMutex
	pendingNodes map[string]struct{}

	// debounceTimer - timer that groups events
	// Protected by debounceMutex
	debounceTimer *time.Timer

	// debounceMutex - guards the debouncing state
	debounceMutex sync.Mutex

	// podToNodeIndex - index for fast lookup of a node by pod UID
	// Key: pod UID, Value: node name
	// Read in onPodDelete and onNodeDelete; the first poll's full pass
	// rebuilds it from the cache (after start and after a source reconcile)
	// Protected by indexMutex
	podToNodeIndex map[string]string

	// podMetricsCache - PodMetrics cache for usage recalculation
	// Key: namespace/name, Value: *PodMetrics
	// Needed by recalculateNodeUsage() because the poller creates no informer cache
	// Protected by indexMutex
	podMetricsCache map[string]*metricsv1beta1.PodMetrics

	// nodeMetricsUsageCache - node-level usage cache from the last poll (NodeMetrics.Usage).
	// Key: node name, Value: ResourceList (cpu + memory) = `kubectl top nodes`.
	// Replaced in onMetricsUpdate with the poll result, read in recalculateNodeUsage.
	// Symmetric to podMetricsCache - raw poll data.
	// Protected by indexMutex
	nodeMetricsUsageCache map[string]corev1.ResourceList

	// indexMutex - guards podToNodeIndex, podMetricsCache and nodeMetricsUsageCache
	indexMutex sync.RWMutex

	// subMutex - guards external callbacks
	subMutex sync.RWMutex

	// External callbacks for NodeMetricsEnricher (set/nil'd under subMutex.Lock, copied under subMutex.RLock)
	onNodeMetricsChanged func(nodeName string) // called per-node after broadcastUpdate
	onMetricsError       func(err error)       // called on poller error / health check failure
	onMetricsRecovery    func()                // called on poller recovery / health check restore

	// refCount - aggregator reference counter
	// Used by MetricsAggregatorPool to manage the lifecycle
	// Atomic operations only
	refCount int32

	// receivedFirstCallback - whether the first metrics callback has arrived
	// false = not yet (the immediate callback does a full spec recalculation)
	// true = already received (regular poll updates; after a source reconcile
	// finishReconcile rebuilds spec, not the poll)
	// Atomic operations only
	receivedFirstCallback atomic.Bool

	// metricsServerAvailable - whether metrics-server is available
	// Set in Start() when trying to create the PodMetrics informer
	// If false, usage metrics are always zero
	// Atomic access via mutex (could optionally be an atomic.Bool)
	metricsServerAvailable bool

	// metricsServerMutex - guards the metricsServerAvailable flag
	metricsServerMutex sync.RWMutex

	// healthCheckInterval - interval of the metrics-server availability check
	// Used only if metrics-server was unavailable at start
	healthCheckInterval time.Duration

	// healthCheckStop - channel that stops the health check goroutine
	healthCheckStop chan struct{}

	// ctx - context for graceful shutdown
	ctx context.Context

	// cancel - context cancel function
	cancel context.CancelFunc

	// started - whether the aggregator is started
	// Atomic access
	started atomic.Bool

	// state - current aggregator state (INITIALIZING, RUNNING, INVALIDATING, STOPPING, STOPPED)
	// Used for graceful recovery on token rotation (INVALIDATING state)
	// Atomic access via atomic.LoadInt32/StoreInt32
	state int32

	// pods, nodes - Pod (requests/limits) and Node (capacity/allocatable) informers,
	// published for lock-free reads; their handler registrations and the
	// lifecycle lock that guards all of it (aggregator_source.go).
	pods             sourceSlot[*informer.ManagedInformer]
	nodes            sourceSlot[*informer.ManagedInformer]
	podRegistration  cache.ResourceEventHandlerRegistration // under lifecycle.mu
	nodeRegistration cache.ResourceEventHandlerRegistration // under lifecycle.mu
	lifecycle        *aggregatorLifecycle

	// metricsPoller - poller for the metrics.k8s.io API
	// DEPRECATED: Replaced by pollerEntry (shared via pool)
	// Used instead of informers for PodMetrics/NodeMetrics
	// The Metrics API does not support watch, only List
	metricsPoller *MetricsPoller

	// pollerPool - shared pool of MetricsPoller
	// One pool per application, reused across aggregators and subscription managers
	pollerPool *MetricsPollerPool

	// pollerEntry - pool entry for this cluster
	// Shared poller for aggregation and enrichment
	pollerEntry *PollerEntry

	// pollerCallbackID - ID of the registered callback, to unregister on Stop
	// Needed to clean up the callback on shutdown
	pollerCallbackID string

	// Error/Recovery callbacks for the Hybrid Resilience Pattern
	// errorCallbackID - ID of the error callback, to unregister on Stop
	// Resilience - WatchAggregatedNodeMetrics Error Handling
	errorCallbackID string

	// recoveryCallbackID - ID of the recovery callback, to unregister on Stop
	// Resilience - WatchAggregatedNodeMetrics Error Handling
	recoveryCallbackID string

	// clusterManager - cluster manager used to create the metrics client
	clusterManager *kubernetes.ClusterManager
}

// NewMetricsAggregator creates a new MetricsAggregator
//
// Parameters:
// - config: aggregator configuration
// - informerPool: informer pool for access to Kubernetes
// - clusterManager: cluster manager used to create the metrics client
// - pollerPool: shared pool of MetricsPoller
// - logger: structured logger
//
// Returns:
// - *MetricsAggregator: the created aggregator
// - error: creation error
//
// Usage:
//
//	config := DefaultMetricsAggregatorConfig("my-cluster")
//	aggregator, err := NewMetricsAggregator(config, pool, clusterManager, pollerPool, logger)
//	if err != nil {
//	    return err
//	}
//	defer aggregator.Stop()
//
//	if err := aggregator.Start(ctx); err != nil {
//	    return err
//	}
func NewMetricsAggregator(
	config *MetricsAggregatorConfig,
	informerPool *informer.InformerPool,
	clusterManager *kubernetes.ClusterManager,
	pollerPool *MetricsPollerPool,
	logger *logpkg.Logger,
) (*MetricsAggregator, error) {
	if config == nil {
		return nil, fmt.Errorf("config is required")
	}

	if informerPool == nil {
		return nil, fmt.Errorf("informerPool is required")
	}

	if clusterManager == nil {
		return nil, fmt.Errorf("clusterManager is required")
	}

	if pollerPool == nil {
		return nil, fmt.Errorf("pollerPool is required")
	}

	if logger == nil {
		return nil, fmt.Errorf("logger is required")
	}

	ctx, cancel := context.WithCancel(context.Background())

	aggregator := &MetricsAggregator{
		config:                 config,
		logger:                 logger,
		informerPool:           informerPool,
		clusterManager:         clusterManager,
		pollerPool:             pollerPool, // shared pool
		nodeSpecCache:          make(map[string]*NodeSpecMetrics),
		nodeUsageCache:         make(map[string]*NodeUsageMetrics),
		pendingNodes:           make(map[string]struct{}),
		podToNodeIndex:         make(map[string]string),
		podMetricsCache:        make(map[string]*metricsv1beta1.PodMetrics),
		nodeMetricsUsageCache:  make(map[string]corev1.ResourceList),
		lifecycle:              newAggregatorLifecycle(),
		refCount:               1,                                  // Start with one reference
		state:                  int32(AggregatorStateInitializing), // initial state
		ctx:                    ctx,
		cancel:                 cancel,
		metricsServerAvailable: config.EnableMetricsServer,
		healthCheckInterval:    60 * time.Second, // Check every 60 seconds
		healthCheckStop:        make(chan struct{}),
	}

	logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": config.ClusterName,
	}).Info("MetricsAggregator created")

	return aggregator, nil
}

// GetRefCount returns the current refCount
//
// Used by MetricsAggregatorPool to manage the lifecycle
func (a *MetricsAggregator) GetRefCount() int32 {
	return atomic.LoadInt32(&a.refCount)
}

// IncrementRefCount increases refCount by 1
//
// Called on a new subscription to the aggregator
func (a *MetricsAggregator) IncrementRefCount() int32 {
	return atomic.AddInt32(&a.refCount, 1)
}

// DecrementRefCount decreases refCount by 1
//
// Called when a subscription closes
// When refCount reaches 0 the aggregator is marked for removal (TTL)
func (a *MetricsAggregator) DecrementRefCount() int32 {
	return atomic.AddInt32(&a.refCount, -1)
}

// IsStarted returns true if the aggregator is started
func (a *MetricsAggregator) IsStarted() bool {
	return a.started.Load()
}

// GetClusterName returns the cluster name
func (a *MetricsAggregator) GetClusterName() string {
	return a.config.ClusterName
}

// IsMetricsServerAvailable returns true if metrics-server is available
//
// The flag is set when the aggregator starts:
// - true if the PodMetrics and NodeMetrics informers were obtained
// - false if metrics-server is disabled or unavailable
//
// Thread-safe: uses a read lock
func (a *MetricsAggregator) IsMetricsServerAvailable() bool {
	a.metricsServerMutex.RLock()
	defer a.metricsServerMutex.RUnlock()
	return a.metricsServerAvailable
}

// GetState returns the current aggregator state
func (a *MetricsAggregator) GetState() AggregatorState {
	return AggregatorState(atomic.LoadInt32(&a.state))
}

// setState sets a new state (internal use only)
func (a *MetricsAggregator) setState(newState AggregatorState) {
	atomic.StoreInt32(&a.state, int32(newState))
}

// GetMetricsForNode returns aggregated metrics for a node
//
// Parameters:
// - nodeName: node name
//
// Returns:
// - *AggregatedNodeMetrics: node metrics (spec + usage merged)
// - bool: true if metrics were found
//
// Thread-safe: uses mergeNodeMetrics to merge the caches
func (a *MetricsAggregator) GetMetricsForNode(nodeName string) (*AggregatedNodeMetrics, bool) {
	return a.mergeNodeMetrics(nodeName)
}

// GetAllMetrics returns aggregated metrics for all nodes
//
// Returns:
// - map[string]*AggregatedNodeMetrics: metrics per node (spec + usage merged)
//
// Thread-safe: merges both caches
func (a *MetricsAggregator) GetAllMetrics() map[string]*AggregatedNodeMetrics {
	// Collect all unique node names from both caches
	nodeNames := make(map[string]struct{})

	a.specMutex.RLock()
	for nodeName := range a.nodeSpecCache {
		nodeNames[nodeName] = struct{}{}
	}
	a.specMutex.RUnlock()

	a.usageMutex.RLock()
	for nodeName := range a.nodeUsageCache {
		nodeNames[nodeName] = struct{}{}
	}
	a.usageMutex.RUnlock()

	// Build the result by merging each node
	result := make(map[string]*AggregatedNodeMetrics, len(nodeNames))
	for nodeName := range nodeNames {
		if metrics, exists := a.mergeNodeMetrics(nodeName); exists {
			result[nodeName] = metrics
		}
	}

	return result
}
