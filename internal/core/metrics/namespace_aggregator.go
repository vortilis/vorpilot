// Package metrics - namespace_aggregator.go
//
// NamespaceMetricsAggregator aggregates pod spec and usage metrics
// per namespace. Completely independent from MetricsAggregator —
// own lifecycle, own caches, own event handlers.
//
// Shared infrastructure (via refcount pools):
// - Pod informer: InformerPool (same physical informer as MetricsAggregator)
// - Metrics poller: MetricsPollerPool (same physical poller)
//
// Zero modifications to existing MetricsAggregator code.
//
// Files in namespace aggregator module:
// - namespace_aggregator.go: Core struct, constructor, state helpers, public getters
// - namespace_aggregator_subscriptions.go: Debounce, callback registration, broadcast
// - namespace_aggregator_events.go: Pod event handlers (Add/Update/Delete)
// - namespace_aggregator_recalculate.go: Spec/usage recalculation paths
// - namespace_aggregator_lifecycle.go: Start/Stop/OnInvalidation
package metrics

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// NamespaceMetricsAggregatorConfig holds configuration for NamespaceMetricsAggregator.
type NamespaceMetricsAggregatorConfig struct {
	// ClusterName — cluster for which metrics are aggregated
	ClusterName string

	// EnableMetricsServer — whether to attempt metrics-server usage polling
	EnableMetricsServer bool

	// DebounceInterval — sliding window for namespace recalculation debounce (default 100ms)
	DebounceInterval time.Duration

	// LimitedSource (Desktop only) serves pods from the namespaces the
	// kubeconfig user may read when pods are refused cluster-wide.
	LimitedSource LimitedSourceFunc
}

// NamespaceMetricsAggregator aggregates pod spec and usage metrics per namespace.
//
// Architecture:
// 1. Receives Pod events from shared Pod informer (same informer as MetricsAggregator)
// 2. Recalculates aggregated spec metrics per namespace (scheduled/pending split)
// 3. Receives PodMetrics from shared MetricsPoller (same poller as MetricsAggregator)
// 4. Recalculates aggregated usage metrics per namespace
// 5. Notifies external consumer (NamespaceMetricsEnricher) via single-slot callbacks
//
// Thread-safety:
// - namespaceSpecCache: protected by specMutex (RWMutex)
// - namespaceUsageCache: protected by usageMutex (RWMutex)
// - podMetricsCache: protected by podMetricsMutex (RWMutex)
// - debounce state: protected by debounceMutex (Mutex)
// - callbacks: protected by subMutex (RWMutex)
// - refCount: atomic operations
// - state: atomic operations
type NamespaceMetricsAggregator struct {
	// Configuration
	config *NamespaceMetricsAggregatorConfig

	// Dependencies (injected)
	logger         *logpkg.Logger
	informerPool   *informer.InformerPool
	clusterManager *kubernetes.ClusterManager
	pollerPool     *MetricsPollerPool

	// Namespace-indexed caches
	namespaceSpecCache  map[string]*NamespaceSpecMetrics // protected by specMutex
	specMutex           sync.RWMutex
	namespaceUsageCache map[string]*NamespaceUsageMetrics // protected by usageMutex
	usageMutex          sync.RWMutex

	// Pod metrics cache (no podNamespaceIndex — handlers use oldPod/newPod directly)
	podMetricsCache map[string]*metricsv1beta1.PodMetrics // "namespace/name" → PodMetrics
	podMetricsMutex sync.RWMutex

	// Debounce
	pendingNamespaces      map[string]struct{}
	namespaceDebounceTimer *time.Timer
	debounceMutex          sync.Mutex

	// External callbacks (single-slot — no collision possible)
	subMutex                  sync.RWMutex
	onNamespaceMetricsChanged func(namespaceName string)
	onMetricsError            func(err error)
	onMetricsRecovery         func()

	// Reference counting
	refCount int32 // atomic

	// First callback flag
	receivedFirstCallback atomic.Bool

	// Metrics server availability
	metricsServerAvailable bool
	metricsServerMutex     sync.RWMutex

	// sources: the pods source (cluster-wide informer, or a namespace set on a
	// limited Desktop), its handler registration and the lifecycle
	// lock (aggregator_source.go).
	sources *podAggregatorSources

	// Health check
	healthCheckInterval time.Duration
	healthCheckStop     chan struct{}

	// Poller integration
	pollerEntry        *PollerEntry
	pollerCallbackID   string
	errorCallbackID    string
	recoveryCallbackID string

	// Lifecycle
	ctx     context.Context
	cancel  context.CancelFunc
	started atomic.Bool
	state   int32 // AggregatorState via atomic — reuses existing enum
}

// NewNamespaceMetricsAggregator creates a new NamespaceMetricsAggregator.
//
// Parameters:
// - config: aggregator configuration
// - informerPool: shared informer pool for Pod informer access
// - clusterManager: cluster manager for metrics-server discovery
// - pollerPool: shared poller pool for metrics-server polling
// - logger: structured logger
//
// Returns error if any required dependency is nil.
func NewNamespaceMetricsAggregator(
	config *NamespaceMetricsAggregatorConfig,
	informerPool *informer.InformerPool,
	clusterManager *kubernetes.ClusterManager,
	pollerPool *MetricsPollerPool,
	logger *logpkg.Logger,
) (*NamespaceMetricsAggregator, error) {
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

	aggregator := &NamespaceMetricsAggregator{
		config:                 config,
		logger:                 logger,
		informerPool:           informerPool,
		clusterManager:         clusterManager,
		pollerPool:             pollerPool,
		namespaceSpecCache:     make(map[string]*NamespaceSpecMetrics),
		namespaceUsageCache:    make(map[string]*NamespaceUsageMetrics),
		podMetricsCache:        make(map[string]*metricsv1beta1.PodMetrics),
		pendingNamespaces:      make(map[string]struct{}),
		sources:                newPodAggregatorSources(),
		refCount:               1, // Start with 1 reference
		state:                  int32(AggregatorStateInitializing),
		ctx:                    ctx,
		cancel:                 cancel,
		metricsServerAvailable: config.EnableMetricsServer,
		healthCheckInterval:    60 * time.Second,
		healthCheckStop:        make(chan struct{}),
	}

	logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": config.ClusterName,
	}).Info("NamespaceMetricsAggregator created")

	return aggregator, nil
}

// ============================================================================
// REFERENCE COUNTING
// ============================================================================

// GetRefCount returns the current reference count.
func (a *NamespaceMetricsAggregator) GetRefCount() int32 {
	return atomic.LoadInt32(&a.refCount)
}

// IncrementRefCount atomically increments the reference count by 1.
func (a *NamespaceMetricsAggregator) IncrementRefCount() int32 {
	return atomic.AddInt32(&a.refCount, 1)
}

// DecrementRefCount atomically decrements the reference count by 1.
func (a *NamespaceMetricsAggregator) DecrementRefCount() int32 {
	return atomic.AddInt32(&a.refCount, -1)
}

// ============================================================================
// STATE MANAGEMENT
// ============================================================================

// IsStarted returns true if the aggregator has been started.
func (a *NamespaceMetricsAggregator) IsStarted() bool {
	return a.started.Load()
}

// GetClusterName returns the cluster name this aggregator serves.
func (a *NamespaceMetricsAggregator) GetClusterName() string {
	return a.config.ClusterName
}

// IsMetricsServerAvailable returns true if metrics-server is available.
func (a *NamespaceMetricsAggregator) IsMetricsServerAvailable() bool {
	a.metricsServerMutex.RLock()
	defer a.metricsServerMutex.RUnlock()
	return a.metricsServerAvailable
}

// GetState returns the current aggregator state.
func (a *NamespaceMetricsAggregator) GetState() AggregatorState {
	return AggregatorState(atomic.LoadInt32(&a.state))
}

// setState sets a new state (internal use only).
func (a *NamespaceMetricsAggregator) setState(newState AggregatorState) {
	atomic.StoreInt32(&a.state, int32(newState))
}

// setStarted sets the started flag (internal use only).
func (a *NamespaceMetricsAggregator) setStarted(started bool) { a.started.Store(started) }

// ============================================================================
// PUBLIC GETTERS
// ============================================================================

// GetMetricsForNamespace returns merged spec+usage metrics for a single namespace.
// Returns nil if no data is available for the namespace.
//
// Thread-safe: acquires RLock on both spec and usage caches.
func (a *NamespaceMetricsAggregator) GetMetricsForNamespace(ns string) *AggregatedNamespaceMetrics {
	a.specMutex.RLock()
	spec := a.namespaceSpecCache[ns]
	a.specMutex.RUnlock()

	a.usageMutex.RLock()
	usage := a.namespaceUsageCache[ns]
	a.usageMutex.RUnlock()

	if spec == nil && usage == nil {
		return nil
	}

	result := &AggregatedNamespaceMetrics{}
	if spec != nil {
		// Return a copy to prevent caller from modifying cache
		specCopy := copyNamespaceSpecMetrics(spec)
		result.Spec = specCopy
	}
	if usage != nil {
		usageCopy := copyNamespaceUsageMetrics(usage)
		result.Usage = usageCopy
	}

	return result
}

// GetAllNamespaceMetrics returns merged spec+usage for all known namespaces.
// Returns a new map — caller owns the result.
//
// Thread-safe: acquires RLock on both caches.
func (a *NamespaceMetricsAggregator) GetAllNamespaceMetrics() map[string]*AggregatedNamespaceMetrics {
	// Collect all namespace names from both caches
	nsNames := make(map[string]struct{})

	a.specMutex.RLock()
	for ns := range a.namespaceSpecCache {
		nsNames[ns] = struct{}{}
	}
	a.specMutex.RUnlock()

	a.usageMutex.RLock()
	for ns := range a.namespaceUsageCache {
		nsNames[ns] = struct{}{}
	}
	a.usageMutex.RUnlock()

	result := make(map[string]*AggregatedNamespaceMetrics, len(nsNames))
	for ns := range nsNames {
		if m := a.GetMetricsForNamespace(ns); m != nil {
			result[ns] = m
		}
	}
	return result
}

// ============================================================================
// COPY HELPERS
// ============================================================================

// copyNamespaceSpecMetrics creates a deep copy of NamespaceSpecMetrics.
// resource.Quantity must be copied via DeepCopy() to avoid shared internal state.
func copyNamespaceSpecMetrics(src *NamespaceSpecMetrics) *NamespaceSpecMetrics {
	return &NamespaceSpecMetrics{
		PodCountTotal:     src.PodCountTotal,
		PodCountScheduled: src.PodCountScheduled,
		PodCountPending:   src.PodCountPending,

		ScheduledCPURequests:    src.ScheduledCPURequests.DeepCopy(),
		ScheduledMemoryRequests: src.ScheduledMemoryRequests.DeepCopy(),

		PendingCPURequests:    src.PendingCPURequests.DeepCopy(),
		PendingMemoryRequests: src.PendingMemoryRequests.DeepCopy(),

		ScheduledInitCPURequests:    src.ScheduledInitCPURequests.DeepCopy(),
		ScheduledInitMemoryRequests: src.ScheduledInitMemoryRequests.DeepCopy(),

		PendingInitCPURequests:    src.PendingInitCPURequests.DeepCopy(),
		PendingInitMemoryRequests: src.PendingInitMemoryRequests.DeepCopy(),
	}
}

// copyNamespaceUsageMetrics creates a deep copy of NamespaceUsageMetrics.
func copyNamespaceUsageMetrics(src *NamespaceUsageMetrics) *NamespaceUsageMetrics {
	return &NamespaceUsageMetrics{
		CPUUsageTotal:    src.CPUUsageTotal.DeepCopy(),
		MemoryUsageTotal: src.MemoryUsageTotal.DeepCopy(),
	}
}
