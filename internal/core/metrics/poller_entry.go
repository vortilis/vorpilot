// Package metrics - poller_entry.go
//
// Implements PollerEntry - the shared entry for one cluster in MetricsPollerPool.
//
// PollerEntry holds:
// - poller: the MetricsPoller instance (polls the metrics.k8s.io API)
// - refCount: number of active consumers (atomic)
// - cache: shared PodMetrics/NodeMetrics (updated by the poller)
// - callbacks: registered callbacks (see poller_entry_callbacks_*.go)
//
// This file contains:
// - PollerEntry struct definition
// - Cache accessors (GetPodMetrics, GetNodeMetrics, GetAll*)
// - State queries (GetLastUpdateTime, IsStale, IsInError)
// - Cache mutators (updateCache, InvalidateCache)
// - CreatePoller (lazy poller instantiation)
// - PollerDebugInfo type
//
// The callback registration/notification logic lives in:
// - poller_entry_callbacks_update.go (MetricsUpdateCallback - the main update flow)
// - poller_entry_callbacks_resilience.go (Degradation/Restoration/Error/Recovery)
package metrics

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// PollerEntry represents one shared poller for a cluster
//
// Holds:
// - poller: the MetricsPoller instance (does the polling)
// - refCount: number of active consumers
// - cache: shared PodMetrics/NodeMetrics (updated by the poller)
// - callbacks: list of registered callbacks
//
// Lifecycle:
// 1. Created on the first Acquire
// 2. refCount++ on every Acquire
// 3. refCount-- on every Release
// 4. When refCount=0, the TTL timer starts
// 5. If the TTL expires and refCount is still 0 → cleanup
//
// Thread-safe: all fields are guarded by a mutex or atomic operations
type PollerEntry struct {
	// poller - MetricsPoller instance (atomic.Pointer for lock-free reads)
	//
	// Lock-free access: Load() returns the current poller (nil before the first CreatePoller),
	// CompareAndSwap(nil, new) is used in CreatePoller for idempotent lazy init.
	//
	// IMPORTANT: change this field ONLY through atomic methods. Direct assignments are forbidden.
	// See CreatePoller (CAS-based lazy init) and IsInError (load-once pattern).
	//
	// Guards against a TOCTOU race between CreatePoller and IsInError/Stop/performCleanup/GetDebugInfo
	poller atomic.Pointer[MetricsPoller]

	// clusterID - cluster identifier
	clusterID string

	// refCount - number of active consumers
	// Atomic operations only (Load, Add, CompareAndSwap)
	refCount int32

	// lastAccessTime - time of the last Acquire or Release
	// Used for TTL cleanup
	// Protected by mu
	lastAccessTime time.Time

	// ttl - TTL for this entry (usually = pool.defaultTTL)
	ttl time.Duration

	// mu - guards lastAccessTime and other mutable fields
	mu sync.RWMutex

	// podMetricsCache - PodMetrics cache
	// Key: "namespace/name" -> *PodMetrics
	// Updated by the poller on every successful poll
	// Read by consumers through GetPodMetrics
	podMetricsCache map[string]*metricsv1beta1.PodMetrics

	// nodeMetricsCache - NodeMetrics cache
	// Key: nodeName -> *NodeMetrics
	// Updated by the poller on every successful poll
	nodeMetricsCache map[string]*metricsv1beta1.NodeMetrics

	// cacheMutex - guards pod/nodeMetricsCache
	// RWMutex for concurrent reads (GetPodMetrics is called often)
	cacheMutex sync.RWMutex

	// lastUpdateTime - time of the last successful poll
	// Used for staleness detection (IsStale)
	// Protected by cacheMutex (updated together with the cache)
	lastUpdateTime time.Time

	// callbacks - map callbackID -> callback
	// Registered through RegisterCallback, called on poll updates
	callbacks map[string]MetricsUpdateCallback

	// callbacksMutex - guards the callbacks map
	callbacksMutex sync.RWMutex

	// nextCallbackID - counter for generating unique callback IDs
	// Atomic increment only
	nextCallbackID int64

	// Degradation/Restoration callbacks
	// degradationCallbacks - map callbackID -> callback
	// Registered through RegisterDegradationCallback
	// Called when the metrics-server API is lost
	degradationCallbacks map[string]MetricsDegradationCallback

	// restorationCallbacks - map callbackID -> callback
	// Registered through RegisterRestorationCallback
	// Called when the metrics-server API is restored
	restorationCallbacks map[string]MetricsRestorationCallback

	// lifecycleCallbacksMutex - guards degradation/restoration callbacks
	// A separate mutex is used for lifecycle callbacks
	lifecycleCallbacksMutex sync.RWMutex

	// Error/Recovery callbacks for the Hybrid Resilience Pattern
	// errorCallbacks - map callbackID -> callback
	// Registered through RegisterErrorCallback
	// Called on the FIRST poll error (short-term, 2min timeout)
	errorCallbacks map[string]MetricsErrorCallback

	// recoveryCallbacks - map callbackID -> callback
	// Registered through RegisterRecoveryCallback
	// Called on recovery after an error (part of the ERROR → RECONNECTED flow)
	recoveryCallbacks map[string]MetricsRecoveryCallback

	// errorCallbacksMutex - guards error/recovery callbacks
	// A separate mutex from lifecycleCallbacksMutex
	errorCallbacksMutex sync.RWMutex

	// logger - logger for the entry (with clusterID in context)
	logger *logpkg.Logger

	// pollerConfig - config for creating the poller (saved on Acquire)
	// Used for deferred poller creation after a callback is registered
	pollerConfig *PollerConfig

	// clusterManager - cluster manager (saved on Acquire)
	// Used to create the MetricsPoller
	clusterManager *kubernetes.ClusterManager
}

// GetPodMetrics returns the metrics of a specific pod
//
// Parameters:
// - namespace: pod namespace
// - name: pod name
//
// Returns:
// - *PodMetrics: pod metrics (may be nil)
// - bool: true if the metrics were found
//
// Thread-safe (RWMutex read lock).
func (e *PollerEntry) GetPodMetrics(namespace, name string) (*metricsv1beta1.PodMetrics, bool) {
	key := namespace + "/" + name

	e.cacheMutex.RLock()
	metrics, found := e.podMetricsCache[key]
	e.cacheMutex.RUnlock()

	return metrics, found
}

// GetNodeMetrics returns the metrics of a node
//
// Parameters:
// - nodeName: node name
//
// Returns:
// - *NodeMetrics: node metrics (may be nil)
// - bool: true if the metrics were found
//
// Thread-safe (RWMutex read lock).
func (e *PollerEntry) GetNodeMetrics(nodeName string) (*metricsv1beta1.NodeMetrics, bool) {
	e.cacheMutex.RLock()
	metrics, found := e.nodeMetricsCache[nodeName]
	e.cacheMutex.RUnlock()

	return metrics, found
}

// GetAllPodMetrics returns a copy of the whole pod metrics cache
//
// Used by MetricsAggregator for bulk aggregation.
//
// Returns:
// - []*PodMetrics: slice of all PodMetrics
//
// Thread-safe (copies the data under the read lock).
func (e *PollerEntry) GetAllPodMetrics() []*metricsv1beta1.PodMetrics {
	e.cacheMutex.RLock()
	defer e.cacheMutex.RUnlock()

	metrics := make([]*metricsv1beta1.PodMetrics, 0, len(e.podMetricsCache))
	for _, pm := range e.podMetricsCache {
		metrics = append(metrics, pm)
	}

	return metrics
}

// GetAllNodeMetrics returns a copy of the whole node metrics cache
//
// Returns:
// - []*NodeMetrics: slice of all NodeMetrics
//
// Thread-safe (copies the data under the read lock).
func (e *PollerEntry) GetAllNodeMetrics() []*metricsv1beta1.NodeMetrics {
	e.cacheMutex.RLock()
	defer e.cacheMutex.RUnlock()

	metrics := make([]*metricsv1beta1.NodeMetrics, 0, len(e.nodeMetricsCache))
	for _, nm := range e.nodeMetricsCache {
		metrics = append(metrics, nm)
	}

	return metrics
}

// GetLastUpdateTime returns the time of the last successful poll
//
// Used for staleness detection (IsStale).
//
// Returns:
// - time.Time: time of the last cache update
//
// Thread-safe (RWMutex read lock).
func (e *PollerEntry) GetLastUpdateTime() time.Time {
	e.cacheMutex.RLock()
	defer e.cacheMutex.RUnlock()

	return e.lastUpdateTime
}

// IsStale checks whether the staleness threshold (4 minutes) is exceeded
//
// Used by PodEnricher to decide whether to send metrics to the client.
// If the metrics were not updated for more than 4 minutes, they are considered stale.
//
// Returns:
// - bool: true if the metrics are stale (>4 minutes)
//
// Thread-safe.
func (e *PollerEntry) IsStale() bool {
	const stalenessThreshold = 4 * time.Minute

	lastUpdate := e.GetLastUpdateTime()

	// If lastUpdateTime is the zero value, there was never a successful poll
	if lastUpdate.IsZero() {
		return true
	}

	return time.Since(lastUpdate) > stalenessThreshold
}

// IsInError returns whether the poller is currently in error state
//
// Used by Subscribe() to check if metrics are unavailable when creating new subscription.
// If poller is in error, new subscription should receive ERROR event immediately.
//
// Returns:
// - isInError: true if poller is in error state
// - lastError: the last error encountered (nil if not in error)
//
// Thread-safe:
// - Reads the poller through atomic.Load (a single snapshot).
// - If the poller is not created yet (or was reset) it returns (false, nil).
// - The inner errorState is guarded by p.mutex (unchanged).
//
// # The load-once pattern avoids a TOCTOU race between the nil-check and mutex.RLock
//
// Resilience - WatchAggregatedNodeMetrics Error Handling
func (e *PollerEntry) IsInError() (bool, error) {
	p := e.poller.Load()
	if p == nil {
		return false, nil
	}

	p.mutex.RLock()
	defer p.mutex.RUnlock()

	return p.errorState.isInError, p.errorState.lastError
}

// updateCache updates the shared cache
//
// Called from MetricsPoller.pollLoop() after a successful poll.
//
// Parameters:
// - podMetrics: full list of PodMetrics
// - nodeMetrics: full list of NodeMetrics
//
// Thread-safe (write lock).
func (e *PollerEntry) updateCache(
	podMetrics []*metricsv1beta1.PodMetrics,
	nodeMetrics []*metricsv1beta1.NodeMetrics,
) {
	e.cacheMutex.Lock()
	defer e.cacheMutex.Unlock()

	// Clear the old cache (full replacement)
	e.podMetricsCache = make(map[string]*metricsv1beta1.PodMetrics)
	e.nodeMetricsCache = make(map[string]*metricsv1beta1.NodeMetrics)

	// Fill with the new data
	for _, pm := range podMetrics {
		key := pm.Namespace + "/" + pm.Name
		e.podMetricsCache[key] = pm
	}

	for _, nm := range nodeMetrics {
		e.nodeMetricsCache[nm.Name] = nm
	}

	// Update the timestamp
	e.lastUpdateTime = time.Now()
}

// InvalidateCache clears the cache
//
// Called on graceful degradation (metrics API lost).
// Zeroes lastUpdateTime → IsStale() returns true.
//
// Thread-safe (write lock).
func (e *PollerEntry) InvalidateCache() {
	e.cacheMutex.Lock()
	defer e.cacheMutex.Unlock()

	// Clear the cache
	e.podMetricsCache = make(map[string]*metricsv1beta1.PodMetrics)
	e.nodeMetricsCache = make(map[string]*metricsv1beta1.NodeMetrics)

	// Zero lastUpdateTime → IsStale() returns true
	e.lastUpdateTime = time.Time{}

	e.logger.TypedWarn(logpkg.LogTypeMetrics, "Metrics cache invalidated due to API unavailability")
}

// CreatePoller creates and starts a MetricsPoller for this entry
//
// IMPORTANT: Must be called AFTER at least one callback is registered.
// Otherwise the poller runs idle (polls without consumers).
//
// Called from MetricsAggregator.Start() / NamespaceAggregator.Start() /
// WorkloadAggregator.Start() / SubscriptionManager.ensureMetricsPoller()
// when polling needs to be activated. These callers may run concurrently
// for the same clusterID (parallel WatchResources subscriptions on one cluster).
//
// Thread-safe & idempotent:
//   - Early exit if the poller is already created (Load before constructing).
//   - CompareAndSwap(nil, new) ensures exactly one winner in a race.
//   - The loser does NOT call Start() on its local poller → no goroutine leak
//     (NewMetricsPoller is a pure constructor, Start is the only goroutine spawner).
//
// Returns:
//   - error: if the poller could not be created (construction / Start).
//     nil if the poller already existed (idempotent no-op) or was created by this call.
//
// Guards against a TOCTOU race on e.poller
func (e *PollerEntry) CreatePoller() error {
	// Fast path: already created, nothing to do.
	if e.poller.Load() != nil {
		e.logger.TypedDebug(logpkg.LogTypeMetrics, "Poller already created, skipping")
		return nil
	}

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": e.clusterID,
	}).Info("Creating MetricsPoller for entry")

	// Create the poller locally - not visible from the entry yet, Start NOT called.
	poller, err := NewMetricsPoller(
		e.pollerConfig,
		e.clusterManager,
		e, // pass the entry itself for the callback mechanism
		e.logger,
	)
	if err != nil {
		return fmt.Errorf("failed to create poller: %w", err)
	}

	// Publish atomically: CAS(nil → poller).
	// If the CAS failed, someone else created the poller in a parallel call.
	// Drop the local poller (GC takes it) - Start() is NOT called yet, so no goroutine leak is possible.
	if !e.poller.CompareAndSwap(nil, poller) {
		e.logger.TypedDebug(logpkg.LogTypeMetrics,
			"Lost race to create poller — another goroutine won CAS, discarding local instance")
		return nil
	}

	// We won the CAS - now it is safe to start the polling loop.
	if err := poller.Start(); err != nil {
		// Start failed - roll back the field so the next CreatePoller can try again.
		// Use CAS so we never overwrite someone else's poller (there should be no
		// competitors at this point, but CAS protects the invariant cheaply).
		e.poller.CompareAndSwap(poller, nil)
		return fmt.Errorf("failed to start poller: %w", err)
	}

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":  e.clusterID,
		"interval": e.pollerConfig.BaseInterval.String(),
	}).Info("MetricsPoller created and started")

	return nil
}

// PollerDebugInfo holds debug information about a PollerEntry
type PollerDebugInfo struct {
	ClusterID        string        `json:"cluster_id"`
	RefCount         int32         `json:"ref_count"`
	CallbackCount    int           `json:"callback_count"`
	LastUpdateTime   time.Time     `json:"last_update_time"`
	LastAccessTime   time.Time     `json:"last_access_time"`
	TTL              time.Duration `json:"ttl"`
	TTLRemaining     time.Duration `json:"ttl_remaining"`
	PodMetricsCount  int           `json:"pod_metrics_count"`
	NodeMetricsCount int           `json:"node_metrics_count"`
	PollerRunning    bool          `json:"poller_running"`
}
