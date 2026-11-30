// Package metrics - workload_aggregator.go
//
// WorkloadMetricsAggregator aggregates pod spec and usage metrics
// per workload (Deployment, DaemonSet, StatefulSet). Completely independent
// from MetricsAggregator and NamespaceMetricsAggregator — own lifecycle,
// own caches, own event handlers.
//
// Shared infrastructure (via refcount pools):
// - Pod informer: InformerPool (same physical informer as other aggregators)
// - Metrics poller: MetricsPollerPool (same physical poller)
//
// Pod → Workload ownership resolution:
// - DaemonSet, StatefulSet: direct from ownerReferences
// - Deployment: pod-template-hash label (no ReplicaSet informer)
//
// Zero modifications to existing MetricsAggregator or NamespaceMetricsAggregator code.
package metrics

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// WorkloadMetricsAggregatorConfig contains configuration for WorkloadMetricsAggregator.
type WorkloadMetricsAggregatorConfig struct {
	ClusterName         string
	EnableMetricsServer bool
	DebounceInterval    time.Duration // default 100ms
	// LimitedSource (Desktop only) serves pods from the namespaces the
	// kubeconfig user may read when pods are refused cluster-wide.
	LimitedSource LimitedSourceFunc
}

// WorkloadMetricsAggregator aggregates pod spec and usage metrics per workload.
// Each workload is identified by key "namespace/Kind/name" (e.g., "default/Deployment/nginx").
type WorkloadMetricsAggregator struct {
	// Configuration
	config *WorkloadMetricsAggregatorConfig

	// Dependencies (injected)
	logger         *logpkg.Logger
	informerPool   *informer.InformerPool
	clusterManager *kubernetes.ClusterManager
	pollerPool     *MetricsPollerPool

	// Workload-indexed caches
	workloadSpecCache  map[string]*WorkloadSpecMetrics // "ns/Kind/name" → spec
	specMutex          sync.RWMutex
	workloadUsageCache map[string]*WorkloadUsageMetrics // "ns/Kind/name" → usage
	usageMutex         sync.RWMutex

	// Pod → Workload index
	podWorkloadIndex map[string]string // "ns/podName" → "ns/Kind/name"
	indexMutex       sync.RWMutex

	// Pod metrics cache (separate mutex — same pattern as NamespaceMetricsAggregator)
	podMetricsCache map[string]*metricsv1beta1.PodMetrics // "ns/podName" → PodMetrics
	podMetricsMutex sync.RWMutex

	// Debounce
	pendingWorkloads      map[string]struct{}
	workloadDebounceTimer *time.Timer
	debounceMutex         sync.Mutex

	// External callbacks (single-slot)
	subMutex                 sync.RWMutex
	onWorkloadMetricsChanged func(workloadKey string)
	onMetricsError           func(err error)
	onMetricsRecovery        func()

	// Reference counting (atomic)
	refCount int32

	// Metrics server availability
	receivedFirstCallback  atomic.Bool
	metricsServerAvailable bool
	metricsServerMutex     sync.RWMutex

	// sources: the pods source (cluster-wide informer, or a namespace set on a
	// limited Desktop), its handler registration and the lifecycle
	// lock (aggregator_source.go).
	sources *podAggregatorSources

	// Health check
	healthCheckInterval time.Duration
	healthCheckStop     chan struct{}

	// Poller callback IDs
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

// NewWorkloadMetricsAggregator creates a new WorkloadMetricsAggregator.
// Returns error if config or dependencies are nil.
func NewWorkloadMetricsAggregator(
	config *WorkloadMetricsAggregatorConfig,
	informerPool *informer.InformerPool,
	clusterManager *kubernetes.ClusterManager,
	pollerPool *MetricsPollerPool,
	logger *logpkg.Logger,
) (*WorkloadMetricsAggregator, error) {
	if config == nil {
		return nil, fmt.Errorf("workload aggregator config is nil")
	}
	if informerPool == nil {
		return nil, fmt.Errorf("informer pool is nil")
	}
	if clusterManager == nil {
		return nil, fmt.Errorf("cluster manager is nil")
	}
	if pollerPool == nil {
		return nil, fmt.Errorf("poller pool is nil")
	}
	if logger == nil {
		return nil, fmt.Errorf("logger is nil")
	}

	if config.DebounceInterval == 0 {
		config.DebounceInterval = 100 * time.Millisecond
	}

	ctx, cancel := context.WithCancel(context.Background())

	return &WorkloadMetricsAggregator{
		config:                 config,
		logger:                 logger,
		informerPool:           informerPool,
		clusterManager:         clusterManager,
		pollerPool:             pollerPool,
		workloadSpecCache:      make(map[string]*WorkloadSpecMetrics),
		workloadUsageCache:     make(map[string]*WorkloadUsageMetrics),
		podWorkloadIndex:       make(map[string]string),
		podMetricsCache:        make(map[string]*metricsv1beta1.PodMetrics),
		pendingWorkloads:       make(map[string]struct{}),
		sources:                newPodAggregatorSources(),
		healthCheckInterval:    60 * time.Second,
		healthCheckStop:        make(chan struct{}),
		ctx:                    ctx,
		cancel:                 cancel,
		refCount:               1,
		metricsServerAvailable: config.EnableMetricsServer,
		state:                  int32(AggregatorStateInitializing),
	}, nil
}

// --- State helpers (same pattern as NamespaceMetricsAggregator) ---

// GetState returns the current aggregator state.
func (a *WorkloadMetricsAggregator) GetState() AggregatorState {
	return AggregatorState(atomic.LoadInt32(&a.state))
}

// setState sets the aggregator state atomically.
func (a *WorkloadMetricsAggregator) setState(newState AggregatorState) {
	atomic.StoreInt32(&a.state, int32(newState))
}

// setStarted sets the started flag (internal use only).
func (a *WorkloadMetricsAggregator) setStarted(started bool) { a.started.Store(started) }

// IsStarted returns whether the aggregator has been started.
func (a *WorkloadMetricsAggregator) IsStarted() bool {
	return a.started.Load()
}

// GetRefCount returns the current reference count.
func (a *WorkloadMetricsAggregator) GetRefCount() int32 {
	return atomic.LoadInt32(&a.refCount)
}

// IncrementRefCount atomically increments and returns the new reference count.
func (a *WorkloadMetricsAggregator) IncrementRefCount() int32 {
	return atomic.AddInt32(&a.refCount, 1)
}

// DecrementRefCount atomically decrements and returns the new reference count.
func (a *WorkloadMetricsAggregator) DecrementRefCount() int32 {
	return atomic.AddInt32(&a.refCount, -1)
}

// GetClusterName returns the cluster name this aggregator is associated with.
func (a *WorkloadMetricsAggregator) GetClusterName() string {
	return a.config.ClusterName
}

// IsMetricsServerAvailable returns whether the metrics-server is available.
func (a *WorkloadMetricsAggregator) IsMetricsServerAvailable() bool {
	a.metricsServerMutex.RLock()
	defer a.metricsServerMutex.RUnlock()
	return a.metricsServerAvailable
}

// --- Public getters ---

// GetMetricsForWorkload returns aggregated metrics for a specific workload.
// Returns nil if workload is unknown. Deep-copies Quantity fields.
func (a *WorkloadMetricsAggregator) GetMetricsForWorkload(workloadKey string) *AggregatedWorkloadMetrics {
	a.specMutex.RLock()
	spec := a.workloadSpecCache[workloadKey]
	a.specMutex.RUnlock()

	a.usageMutex.RLock()
	usage := a.workloadUsageCache[workloadKey]
	a.usageMutex.RUnlock()

	if spec == nil && usage == nil {
		return nil
	}

	result := &AggregatedWorkloadMetrics{}
	if spec != nil {
		result.Spec = copyWorkloadSpecMetrics(spec)
	}
	if usage != nil {
		result.Usage = copyWorkloadUsageMetrics(usage)
	}
	return result
}

// GetAllWorkloadMetrics returns aggregated metrics for all known workloads.
// Used by enricher's recovery burst. Deep-copies all Quantity fields.
func (a *WorkloadMetricsAggregator) GetAllWorkloadMetrics() map[string]*AggregatedWorkloadMetrics {
	a.specMutex.RLock()
	specSnapshot := make(map[string]*WorkloadSpecMetrics, len(a.workloadSpecCache))
	for k, v := range a.workloadSpecCache {
		specSnapshot[k] = v
	}
	a.specMutex.RUnlock()

	a.usageMutex.RLock()
	usageSnapshot := make(map[string]*WorkloadUsageMetrics, len(a.workloadUsageCache))
	for k, v := range a.workloadUsageCache {
		usageSnapshot[k] = v
	}
	a.usageMutex.RUnlock()

	// Merge all known keys
	allKeys := make(map[string]struct{})
	for k := range specSnapshot {
		allKeys[k] = struct{}{}
	}
	for k := range usageSnapshot {
		allKeys[k] = struct{}{}
	}

	result := make(map[string]*AggregatedWorkloadMetrics, len(allKeys))
	for k := range allKeys {
		m := &AggregatedWorkloadMetrics{}
		if s, ok := specSnapshot[k]; ok {
			m.Spec = copyWorkloadSpecMetrics(s)
		}
		if u, ok := usageSnapshot[k]; ok {
			m.Usage = copyWorkloadUsageMetrics(u)
		}
		result[k] = m
	}
	return result
}

// --- resolveWorkloadOwner ---

// resolveWorkloadOwner resolves pod → workload ownership on the event path:
// workloadKey ("ns/Kind/name") or "" if the pod is not owned by a supported
// workload. The rule is informer.WorkloadOwner, which the recalculations read
// from a pod's summary. Any object with metadata:
// *corev1.Pod from typed delivery, *unstructured.Unstructured with the kill
// switch.
func resolveWorkloadOwner(obj interface{}) string {
	accessor, err := meta.Accessor(obj)
	if err != nil {
		return ""
	}
	return informer.WorkloadOwner(accessor)
}

// --- Helpers ---

// workloadResourcesChanged compares aggregate CPU/memory requests.
// Simpler than namespaceResourcesChanged (2 comparisons vs 6).
func workloadResourcesChanged(old, new *PodSpecMetrics) bool {
	return old.CPURequests.Cmp(new.CPURequests) != 0 ||
		old.MemoryRequests.Cmp(new.MemoryRequests) != 0
}

// copyWorkloadSpecMetrics deep-copies spec (Quantity.DeepCopy).
func copyWorkloadSpecMetrics(src *WorkloadSpecMetrics) *WorkloadSpecMetrics {
	return &WorkloadSpecMetrics{
		CPURequests:    src.CPURequests.DeepCopy(),
		MemoryRequests: src.MemoryRequests.DeepCopy(),
	}
}

// copyWorkloadUsageMetrics deep-copies usage (Quantity.DeepCopy).
func copyWorkloadUsageMetrics(src *WorkloadUsageMetrics) *WorkloadUsageMetrics {
	return &WorkloadUsageMetrics{
		CPUUsage:    src.CPUUsage.DeepCopy(),
		MemoryUsage: src.MemoryUsage.DeepCopy(),
	}
}

// podKeyFromObj extracts "namespace/name" from a pod object
// without full spec parsing. Cheaper than extractPodSpecMetrics (~0.01ms vs ~0.5ms).
func podKeyFromObj(obj interface{}) string {
	// *unstructured.Unstructured or *corev1.Pod (typed delivery).
	u, err := meta.Accessor(obj)
	if err != nil {
		return ""
	}
	ns := u.GetNamespace()
	name := u.GetName()
	if ns == "" || name == "" {
		return ""
	}
	return ns + "/" + name
}
