// Package metrics - poller_pool.go
//
// Implements MetricsPollerPool - a singleton pool that manages shared MetricsPoller instances.
//
// The key problem:
// MetricsPoller makes periodic requests to the metrics.k8s.io API.
// If every consumer (MetricsAggregator, SubscriptionManager) creates its own poller,
// the API server gets excess load (N consumers = N× poll requests).
//
// The solution:
// MetricsPollerPool manages one shared poller per cluster.
// It uses reference counting for automatic lifecycle management.
//
// Key capabilities:
// - Reference counting: the poller is created on the first Acquire and removed when refCount=0
// - TTL-based cleanup: idle pollers (refCount=0) are removed after the TTL (default 5 minutes)
// - Callback mechanism: consumers register callbacks for poll update notifications
// - Shared cache: PodMetrics/NodeMetrics are kept in the entry and available to all consumers
// - Thread-safe: all operations are thread-safe (mutex, atomic operations)
//
// Consumers:
// 1. MetricsAggregator - registers a callback for the aggregation logic
// 2. SubscriptionManager - uses the cache for pod enrichment (on-demand lookup)
//
// Methods:
// - NewMetricsPollerPool: creates the pool
// - Start: starts the background cleanup goroutine
// - Stop: stops all pollers and cleans up
// - Acquire: gets a shared poller entry (or creates a new one)
// - Release: decreases refCount (with a TTL for cleanup)
//
// Thread-safety: all public methods are thread-safe
//
// The callback types (MetricsUpdateCallback, MetricsDegradationCallback,
// MetricsRestorationCallback, MetricsErrorCallback, MetricsRecoveryCallback)
// are declared here because they are part of the public API of the whole poller pool subsystem.
// The callback mechanism implementation is split between:
// - poller_entry_callbacks_update.go (the main update flow)
// - poller_entry_callbacks_resilience.go (degradation/restoration/error/recovery)
package metrics

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// MetricsUpdateCallback is called when the poller has updated the cache
//
// Parameters:
// - podMetrics: full list of PodMetrics from the last poll
// - nodeMetrics: full list of NodeMetrics from the last poll
//
// Called from the poller goroutine after a successful poll.
// Each callback runs in a separate goroutine (non-blocking).
//
// Used by:
// - MetricsAggregator: to recalculate aggregated metrics
// - Other consumers as needed
type MetricsUpdateCallback func(
	podMetrics []*metricsv1beta1.PodMetrics,
	nodeMetrics []*metricsv1beta1.NodeMetrics,
)

// MetricsDegradationCallback is called when the metrics-server API becomes unavailable
//
// Parameters:
// - clusterID: ID of the cluster where the degradation happened
//
// Called from the health check goroutine when loss of the metrics API is detected.
// Each callback runs in a separate goroutine (non-blocking).
//
// Used by:
// - SubscriptionManager: to send METRICS_DEGRADED events to clients
// - Other consumers for graceful degradation logic
//
// Degradation/Restoration Flow
type MetricsDegradationCallback func(clusterID string)

// MetricsRestorationCallback is called when the metrics-server API is restored
//
// Parameters:
// - clusterID: ID of the cluster where the restoration happened
// - podMetrics: first successful poll after restoration (may be empty)
//
// Called from the health check goroutine on the first successful poll after restoration.
// Each callback runs in a separate goroutine (non-blocking).
//
// Used by:
// - SubscriptionManager: to send METRICS_RESTORED + bulk METRICS_UPDATE events
// - Other consumers to restore state after degradation
//
// Degradation/Restoration Flow
type MetricsRestorationCallback func(clusterID string, podMetrics []*metricsv1beta1.PodMetrics)

// MetricsErrorCallback is called on the FIRST poll error (Hybrid Resilience Pattern)
//
// Parameters:
// - err: the error that happened while polling
//
// Called from the MetricsPoller polling loop on the first error.
// Each callback runs in a separate goroutine (non-blocking).
//
// Difference from MetricsDegradationCallback:
// - MetricsErrorCallback: called IMMEDIATELY on the first error (short-term, 2min timeout)
// - MetricsDegradationCallback: called on prolonged degradation (long-term, no timeout)
//
// Used by:
// - MetricsAggregator: to send an ERROR event → auto-recovery → RECONNECTED event
//
// Resilience - WatchAggregatedNodeMetrics Error Handling
type MetricsErrorCallback func(err error)

// MetricsRecoveryCallback is called on recovery after an error (Hybrid Resilience Pattern)
//
// Parameters:
// - podMetrics: first successful poll after recovery
// - nodeMetrics: first successful poll after recovery
//
// Called from the MetricsPoller polling loop on the first successful poll after an error.
// Each callback runs in a separate goroutine (non-blocking).
//
// Difference from MetricsRestorationCallback:
// - MetricsRecoveryCallback: called after a short-term error (part of the ERROR → RECONNECTED flow)
// - MetricsRestorationCallback: called after long-term degradation
//
// Used by:
// - MetricsAggregator: to send a RECONNECTED event + full resync of node metrics
//
// Resilience - WatchAggregatedNodeMetrics Error Handling
type MetricsRecoveryCallback func(podMetrics []*metricsv1beta1.PodMetrics, nodeMetrics []*metricsv1beta1.NodeMetrics)

// MetricsPollerPool manages shared MetricsPoller instances
//
// A singleton pool with one entry per cluster.
// Automatic lifecycle management through reference counting and TTL.
//
// Thread-safe: all operations are guarded by a mutex.
type MetricsPollerPool struct {
	// entries - map clusterID -> PollerEntry
	// Each entry holds a poller, a cache and callbacks
	entries map[string]*PollerEntry

	// mu - guards the entries map and entry operations
	mu sync.RWMutex

	// logger - structured logger
	logger *logpkg.Logger

	// cleanupInterval - how often to check the TTL (default: 5 minutes)
	cleanupInterval time.Duration

	// defaultTTL - how long to keep an idle poller (default: 5 minutes)
	// After Release, if refCount=0 the poller lives for another TTL for quick reuse
	// Synchronized with the aggregator TTL to save resources
	defaultTTL time.Duration

	// ctx - context for graceful shutdown of the cleanup goroutine
	ctx context.Context

	// cancel - context cancel function
	cancel context.CancelFunc

	// wg - wait group to track goroutines
	wg sync.WaitGroup

	// podNamespaces (Desktop only) — see PollerConfig.PodNamespaces.
	// Set once at wiring, before any Acquire.
	podNamespaces PodNamespacesProvider
}

// PodNamespacesProvider is access.Registry.LimitedNamespaces for pod metrics:
// see PollerConfig.PodNamespaces.
type PodNamespacesProvider func(ctx context.Context, clusterID string) (namespaces []string, limited bool, err error)

// SetPodNamespacesProvider wires the Desktop access scope into every poller
// this pool creates. Call before serving.
func (p *MetricsPollerPool) SetPodNamespacesProvider(provider PodNamespacesProvider) {
	p.podNamespaces = provider
}

// NewMetricsPollerPool creates a new MetricsPollerPool
//
// Parameters:
// - cfg: PollerPool configuration (TTL and CleanupInterval)
// - logger: structured logger
//
// TTL and CleanupInterval come from cfg. If cfg == nil, the default of 5 minutes is used.
//
// After creation, Start() must be called to start the cleanup goroutine.
func NewMetricsPollerPool(cfg *config.PollerPoolConfig, logger *logpkg.Logger) *MetricsPollerPool {
	ctx, cancel := context.WithCancel(context.Background())

	// Defaults if no config is given
	ttl := 5 * time.Minute
	cleanupInterval := 5 * time.Minute
	if cfg != nil {
		if cfg.TTL > 0 {
			ttl = cfg.TTL
		}
		if cfg.CleanupInterval > 0 {
			cleanupInterval = cfg.CleanupInterval
		}
	}

	pool := &MetricsPollerPool{
		entries:         make(map[string]*PollerEntry),
		logger:          logger,
		cleanupInterval: cleanupInterval,
		defaultTTL:      ttl,
		ctx:             ctx,
		cancel:          cancel,
	}

	logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"ttl":              ttl,
		"cleanup_interval": cleanupInterval,
	}).Info("MetricsPollerPool created")

	return pool
}

// Start starts the background cleanup goroutine
//
// The cleanup goroutine periodically checks idle pollers (refCount=0)
// and removes those whose TTL has expired.
//
// Must be called after the pool is created.
// Thread-safe: can be called only once.
func (p *MetricsPollerPool) Start(ctx context.Context) {
	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{}).Info("Starting MetricsPollerPool")

	// Start the cleanup goroutine
	p.wg.Add(1)
	go p.cleanupIdlePollers()
}

// Stop stops all pollers and the cleanup goroutine
//
// It does the following:
// 1. Cancels ctx (stops the cleanup goroutine)
// 2. Stops all pollers
// 3. Clears the entries map
// 4. Waits for the goroutines to finish
//
// Thread-safe: can be called several times (idempotent).
func (p *MetricsPollerPool) Stop() error {
	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{}).Info("Stopping MetricsPollerPool")

	// Cancel the context (stops the cleanup goroutine)
	p.cancel()

	// Stop all pollers
	p.mu.Lock()
	for clusterID, entry := range p.entries {
		entry.logger.TypedInfo(logpkg.LogTypeMetrics, "Stopping poller during pool shutdown")
		if poller := entry.poller.Load(); poller != nil {
			poller.Stop()
		}
		delete(p.entries, clusterID)
	}
	p.mu.Unlock()

	// Wait for the cleanup goroutine to finish
	p.wg.Wait()

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{}).Info("MetricsPollerPool stopped")

	return nil
}

// Acquire gets or creates a PollerEntry for a cluster
//
// Algorithm:
//  1. Lock the entries map
//  2. Check whether an entry exists for clusterID
//  3. If NOT:
//     a. Create a new MetricsPoller
//     b. Create a PollerEntry with refCount=0
//     c. Start poller.Start()
//     d. Add it to the map
//  4. If it EXISTS:
//     a. Update lastAccessTime (reset the TTL)
//  5. Increment refCount (atomic)
//  6. Unlock
//  7. Return the entry
//
// Parameters:
// - clusterID: cluster identifier
// - clusterManager: used to create the poller (if a new one is needed)
// - config: poller configuration (if a new one is needed)
//
// Returns:
// - *PollerEntry: the shared entry for the cluster
// - error: if the poller could not be created
//
// Thread-safe: can be called concurrently from different goroutines.
func (p *MetricsPollerPool) Acquire(
	clusterID string,
	clusterManager *kubernetes.ClusterManager,
	config *PollerConfig,
) (*PollerEntry, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	// Check whether an entry already exists
	entry, exists := p.entries[clusterID]

	if !exists {
		// Create a new entry
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": clusterID,
		}).Info("Creating new PollerEntry")

		// Create the entry (no poller yet)
		entry = &PollerEntry{
			clusterID:            clusterID,
			ttl:                  p.defaultTTL,
			lastAccessTime:       time.Now(),
			podMetricsCache:      make(map[string]*metricsv1beta1.PodMetrics),
			nodeMetricsCache:     make(map[string]*metricsv1beta1.NodeMetrics),
			callbacks:            make(map[string]MetricsUpdateCallback),
			degradationCallbacks: make(map[string]MetricsDegradationCallback),
			restorationCallbacks: make(map[string]MetricsRestorationCallback),
			errorCallbacks:       make(map[string]MetricsErrorCallback),
			recoveryCallbacks:    make(map[string]MetricsRecoveryCallback),
			logger:               p.logger, // Use the same logger as the pool
		}

		// Create the poller
		// IMPORTANT: we CANNOT pass the aggregator now (circular dependency)
		// The poller is created later through the special method entry.createPoller()
		// For now just save the parameters for creation
		if p.podNamespaces != nil && config != nil {
			withScope := *config
			provider := p.podNamespaces
			withScope.PodNamespaces = func(ctx context.Context) ([]string, bool, error) { return provider(ctx, clusterID) }
			config = &withScope
		}
		entry.pollerConfig = config
		entry.clusterManager = clusterManager

		// Add to the map
		p.entries[clusterID] = entry

	} else {
		// The entry exists, update lastAccessTime (reset the TTL)
		entry.mu.Lock()
		entry.lastAccessTime = time.Now()
		entry.mu.Unlock()
	}

	// Increment refCount (atomic)
	newRefCount := atomic.AddInt32(&entry.refCount, 1)

	entry.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"refCount": newRefCount,
	}).Info("Acquired metrics poller")

	return entry, nil
}

// Release decreases refCount of an entry
//
// Algorithm:
//  1. Lock the entries map (read)
//  2. Find the entry for clusterID
//  3. Unlock (quickly)
//  4. If the entry is found:
//     a. Decrement refCount (atomic)
//     b. If refCount == 0:
//     - Update lastAccessTime (for the TTL)
//     - Do NOT remove right away! (there is a TTL)
//
// Parameters:
// - clusterID: cluster identifier
//
// Thread-safe: can be called concurrently from different goroutines.
func (p *MetricsPollerPool) Release(clusterID string) {
	p.mu.RLock()
	entry, exists := p.entries[clusterID]
	p.mu.RUnlock()

	if !exists {
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": clusterID,
		}).Warn("Attempted to release non-existent poller entry")
		return
	}

	// Decrement refCount (atomic)
	newRefCount := atomic.AddInt32(&entry.refCount, -1)

	// Do not allow a negative refCount
	if newRefCount < 0 {
		atomic.StoreInt32(&entry.refCount, 0)
		newRefCount = 0
		entry.logger.TypedWarn(logpkg.LogTypeMetrics, "RefCount went negative, resetting to 0")
	}

	entry.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"refCount": newRefCount,
	}).Info("Released metrics poller")

	// If refCount became 0, update lastAccessTime (for TTL cleanup)
	if newRefCount == 0 {
		entry.mu.Lock()
		entry.lastAccessTime = time.Now()
		entry.mu.Unlock()

		entry.logger.TypedInfo(logpkg.LogTypeMetrics, "PollerEntry refCount reached 0, TTL timer started")
	}
}

// Kick requests an immediate fast poll for a cluster's poller.
//
// Used by the resume seam (the service-direct Kicker): after a successful
// ProbeCluster the metrics must recover within seconds, not wait for a slow tick.
//
// CONTRACT:
//   - If a live entry for clusterID exists — Load() the atomic.Pointer and Kick().
//   - If the entry is absent OR the poller is not (or no longer) loaded — NO-OP.
//   - NEVER calls Acquire (that would increment refCount without a paired
//     Release — an orphan refCount, a leak).
//   - NEVER resets lastAccessTime and never resurrects a TTL-expiring poller.
//
// If there is no consumer there is nothing to render, so the kick is correctly a no-op.
//
// Thread-safe: reads entries under p.mu (RLock), the poller through the lock-free
// atomic.Pointer.Load() (the same pattern as at shutdown).
func (p *MetricsPollerPool) Kick(clusterID string) {
	p.mu.RLock()
	entry, exists := p.entries[clusterID]
	p.mu.RUnlock()

	if !exists {
		// No live entry — a correct no-op (no Acquire, no refCount).
		p.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{
			"cluster": clusterID,
		}).Debug("Pool.Kick: no live poller entry — no-op")
		return
	}

	poller := entry.poller.Load()
	if poller == nil {
		// The entry exists, but the poller is not created yet or already stopped — no-op.
		return
	}

	poller.Kick()
	p.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{
		"cluster": clusterID,
	}).Debug("Pool.Kick: forwarded to live poller")
}

// cleanupIdlePollers - background goroutine that cleans up idle pollers
//
// Algorithm:
// Every cleanupInterval (5 minutes):
//  1. Lock the entries map (write)
//  2. For each entry:
//     a. If refCount == 0 && time.Since(lastAccessTime) > TTL:
//     - entry.poller.Load().Stop()  (load-once, nil-checked)
//     - delete(entries, clusterID)
//     - logger.Info("Cleaned up idle poller")
//  3. Unlock
//
// Stops when ctx is cancelled (in Stop).
func (p *MetricsPollerPool) cleanupIdlePollers() {
	defer p.wg.Done()

	ticker := time.NewTicker(p.cleanupInterval)
	defer ticker.Stop()

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cleanupInterval": p.cleanupInterval.String(),
		"defaultTTL":      p.defaultTTL.String(),
	}).Info("Started cleanup goroutine for idle pollers")

	for {
		select {
		case <-p.ctx.Done():
			p.logger.TypedInfo(logpkg.LogTypeMetrics, "Cleanup goroutine stopped (context canceled)")
			return

		case <-ticker.C:
			p.performCleanup()
		}
	}
}

// performCleanup runs one cleanup iteration
func (p *MetricsPollerPool) performCleanup() {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := time.Now()
	cleanedCount := 0

	for clusterID, entry := range p.entries {
		// Check refCount (atomic load)
		refCount := atomic.LoadInt32(&entry.refCount)

		if refCount == 0 {
			// Get lastAccessTime
			entry.mu.RLock()
			lastAccess := entry.lastAccessTime
			entry.mu.RUnlock()

			// Check the TTL
			idleTime := now.Sub(lastAccess)
			if idleTime > entry.ttl {
				// TTL expired - cleanup
				entry.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
					"idleTime": idleTime.String(),
					"ttl":      entry.ttl.String(),
				}).Info("Cleaning up idle poller (TTL expired)")

				// Stop the poller (load-once, lock-free)
				if poller := entry.poller.Load(); poller != nil {
					poller.Stop()
				}

				// Remove from the map
				delete(p.entries, clusterID)
				cleanedCount++
			}
		}
	}

	if cleanedCount > 0 {
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cleanedCount":   cleanedCount,
			"remainingCount": len(p.entries),
		}).Info("Cleanup completed")
	}
}

// PoolDebugInfo holds debug information about MetricsPollerPool
type PoolDebugInfo struct {
	TotalPollers    int                         `json:"total_pollers"`
	CleanupInterval time.Duration               `json:"cleanup_interval"`
	DefaultTTL      time.Duration               `json:"default_ttl"`
	Pollers         map[string]*PollerDebugInfo `json:"pollers"`
}

// GetDebugInfo returns debug information about all pollers in the pool
//
// Used by the debug server for the /debug/pollers endpoint
//
// Thread-safe: reads the data under locks.
func (p *MetricsPollerPool) GetDebugInfo() *PoolDebugInfo {
	p.mu.RLock()
	defer p.mu.RUnlock()

	info := &PoolDebugInfo{
		TotalPollers:    len(p.entries),
		CleanupInterval: p.cleanupInterval,
		DefaultTTL:      p.defaultTTL,
		Pollers:         make(map[string]*PollerDebugInfo),
	}

	now := time.Now()

	for clusterID, entry := range p.entries {
		// Read refCount (atomic)
		refCount := atomic.LoadInt32(&entry.refCount)

		// Read lastAccessTime
		entry.mu.RLock()
		lastAccess := entry.lastAccessTime
		ttl := entry.ttl
		entry.mu.RUnlock()

		// Read the callback count
		entry.callbacksMutex.RLock()
		callbackCount := len(entry.callbacks)
		entry.callbacksMutex.RUnlock()

		// Read the cache info
		entry.cacheMutex.RLock()
		podMetricsCount := len(entry.podMetricsCache)
		nodeMetricsCount := len(entry.nodeMetricsCache)
		lastUpdateTime := entry.lastUpdateTime
		entry.cacheMutex.RUnlock()

		// Compute the TTL remaining (only if refCount == 0)
		var ttlRemaining time.Duration
		if refCount == 0 {
			elapsed := now.Sub(lastAccess)
			ttlRemaining = ttl - elapsed
			if ttlRemaining < 0 {
				ttlRemaining = 0
			}
		}

		// Check the poller state (load-once, lock-free)
		poller := entry.poller.Load()
		pollerRunning := poller != nil && poller.GetStatus() == PollerStatusRunning

		info.Pollers[clusterID] = &PollerDebugInfo{
			ClusterID:        clusterID,
			RefCount:         refCount,
			CallbackCount:    callbackCount,
			LastUpdateTime:   lastUpdateTime,
			LastAccessTime:   lastAccess,
			TTL:              ttl,
			TTLRemaining:     ttlRemaining,
			PodMetricsCount:  podMetricsCount,
			NodeMetricsCount: nodeMetricsCount,
			PollerRunning:    pollerRunning,
		}
	}

	return info
}
