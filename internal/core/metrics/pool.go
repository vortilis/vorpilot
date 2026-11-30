// Package metrics - pool.go
//
// Implements MetricsAggregatorPool - lifecycle management of aggregators
// with reference counting and TTL cleanup.
//
// Architecture:
// - One MetricsAggregator per cluster
// - Reference counting to manage the lifecycle
// - TTL cleanup when there are no active subscriptions
// - Thread-safe operations
//
// Lifecycle:
// 1. GetOrCreate(cluster) → creates or reuses an aggregator
// 2. Aggregator.Subscribe() → increases refCount
// 3. Aggregator.Unsubscribe() → decreases refCount
// 4. When refCount = 0 → the TTL starts
// 5. After the TTL → the aggregator is stopped and removed
//
// Thread-safety: all operations are thread-safe via sync.Map and atomic
package metrics

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ErrStartInProgress is returned by GetOrCreateWithContext when the aggregator's Start()
// has not completed within the caller's context timeout. The caller still owns a reference
// (refCount incremented) and can use StartDone() channel to wait for completion.
var ErrStartInProgress = errors.New("aggregator start in progress")

// ManagedAggregator wraps MetricsAggregator with lifecycle management
//
// Holds:
// - aggregator: the MetricsAggregator itself
// - ttlTimer: timer for cleanup
// - createdAt: creation time
// - mutex: guards ttlTimer
// - startWait: synchronizes aggregator start (race protection)
type ManagedAggregator struct {
	// aggregator - the MetricsAggregator itself
	aggregator *MetricsAggregator

	// ttlTimer - timer for automatic removal
	// Started when refCount reaches 0
	ttlTimer *time.Timer

	// createdAt - aggregator creation time
	createdAt time.Time

	// mutex - guards ttlTimer
	mutex sync.RWMutex

	// clusterName - cluster name (the key in the pool)
	clusterName string

	// startWait - sync.WaitGroup that synchronizes the aggregator start
	// Used to prevent a race condition with multiple Acquire() calls
	// Add(1) before LoadOrStore, Done() after Start(), Wait() when loaded=true
	startWait sync.WaitGroup

	// startDone - channel closed when Start() completes (success or failure).
	// Coexists with startWait: startWait for blocking GetOrCreate, startDone for select-based GetOrCreateWithContext.
	// sync.WaitGroup.Wait() cannot participate in select — a channel can.
	startDone chan struct{}
}

func (m *ManagedAggregator) lockTTL()              { m.mutex.Lock() }
func (m *ManagedAggregator) unlockTTL()            { m.mutex.Unlock() }
func (m *ManagedAggregator) refCountForTTL() int32 { return m.aggregator.GetRefCount() }
func (m *ManagedAggregator) clearTTLTimer()        { m.ttlTimer = nil }
func (m *ManagedAggregator) cancelTTLTimer() {
	if m.ttlTimer != nil {
		m.ttlTimer.Stop()
		m.ttlTimer = nil
	}
}
func (m *ManagedAggregator) stopForTTL() error          { return m.aggregator.Stop() }
func (m *ManagedAggregator) createdAtForTTL() time.Time { return m.createdAt }

// GetAggregator returns the underlying MetricsAggregator.
// Used by NodeMetricsEnricher to call GetMetricsForNode, GetAllMetrics, etc.
func (m *ManagedAggregator) GetAggregator() *MetricsAggregator { return m.aggregator }

// StartDone returns a channel that is closed when Start() completes (success or failure).
// Used by NodeMetricsEnricher for hybrid Acquire (select on startDone vs ctx.Done()).
func (m *ManagedAggregator) StartDone() <-chan struct{} { return m.startDone }

// MetricsAggregatorPool manages a pool of MetricsAggregators
//
// One aggregator per cluster with reference counting.
//
// Architecture:
// - sync.Map for concurrent-safe storage
// - TTL cleanup of unused aggregators
// - Graceful shutdown of all aggregators
//
// Thread-safety: all public methods are thread-safe
type MetricsAggregatorPool struct {
	// aggregators - concurrent map of aggregators
	// Key: cluster name, Value: *ManagedAggregator
	aggregators sync.Map

	// informerPool - informer pool used to create aggregators
	informerPool *informer.InformerPool

	// clusterManager - cluster manager used to create the metrics client
	clusterManager *kubernetes.ClusterManager

	// pollerPool - shared pool of MetricsPoller
	// Passed to aggregators for a shared poller
	pollerPool *MetricsPollerPool

	// logger - structured logger
	logger *logpkg.Logger

	// ttlDuration - lifetime of an unused aggregator
	// Default: 5 minutes (same as InformerPool)
	ttlDuration time.Duration

	// startTimeout - timeout for aggregator Start() (cache sync).
	// Default: 60s, configurable via SCOUT_AGGREGATOR_START_TIMEOUT.
	startTimeout time.Duration

	// ctx - context for graceful shutdown
	ctx context.Context

	// cancel - context cancel function
	cancel context.CancelFunc

	// shutdownOnce - guarantees a single shutdown
	shutdownOnce sync.Once
}

// NewMetricsAggregatorPool creates a new pool of aggregators
//
// Parameters:
// - cfg: AggregatorPool configuration (TTL for unused aggregators)
// - informerPool: informer pool for the aggregators
// - clusterManager: cluster manager used to create the metrics client
// - pollerPool: shared pool of MetricsPoller
// - logger: structured logger
//
// The TTL comes from cfg.TTL. If cfg == nil, the default of 5 minutes is used.
//
// Usage:
//
//	pool := NewMetricsAggregatorPool(&cfg.Lifecycle.AggregatorPool, informerPool, clusterManager, pollerPool, logger)
//	defer pool.Stop(5 * time.Second)
//
//	aggregator, err := pool.GetOrCreate("my-cluster")
//	if err != nil {
//	    return err
//	}
func NewMetricsAggregatorPool(
	cfg *config.AggregatorPoolConfig,
	informerPool *informer.InformerPool,
	clusterManager *kubernetes.ClusterManager,
	pollerPool *MetricsPollerPool,
	logger *logpkg.Logger,
) *MetricsAggregatorPool {
	ctx, cancel := context.WithCancel(context.Background())

	// Default TTL if no config is given
	ttl := 5 * time.Minute
	if cfg != nil && cfg.TTL > 0 {
		ttl = cfg.TTL
	}

	// Default start timeout
	startTimeout := 60 * time.Second
	if cfg != nil && cfg.StartTimeout > 0 {
		startTimeout = cfg.StartTimeout
	}

	pool := &MetricsAggregatorPool{
		informerPool:   informerPool,
		clusterManager: clusterManager,
		pollerPool:     pollerPool,
		logger:         logger,
		ttlDuration:    ttl,
		startTimeout:   startTimeout,
		ctx:            ctx,
		cancel:         cancel,
	}

	// After the informer pool removed a cluster's entries (an invalidation), the
	// cluster's aggregator takes the new informers at once.
	if informerPool != nil {
		informerPool.OnClusterInvalidated(pool.reconcileCluster)
	}

	logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"ttl": ttl,
	}).Info("MetricsAggregatorPool initialized")
	return pool
}

// reconcileCluster runs the source reconcile of clusterName's aggregator, off
// the invalidation's goroutine.
func (p *MetricsAggregatorPool) reconcileCluster(clusterName string) {
	if value, ok := p.aggregators.Load(clusterName); ok {
		value.(*ManagedAggregator).aggregator.clusterInvalidated()
	}
}

// GetOrCreate gets an existing aggregator or creates a new one
//
// Parameters:
// - clusterName: cluster name
//
// Returns:
// - *MetricsAggregator: the aggregator for the cluster
// - error: creation error
//
// Thread-safe: uses sync.Map.LoadOrStore
//
// Lifecycle:
// - If the aggregator exists → increases refCount, cancels the TTL
// - If the aggregator does not exist → creates a new one and starts it
func (p *MetricsAggregatorPool) GetOrCreate(clusterName string) (*MetricsAggregator, error) {
	// Try to find an existing aggregator
	if value, exists := p.aggregators.Load(clusterName); exists {
		managed := value.(*ManagedAggregator)

		// RACE PROTECTION: wait until the aggregator has fully started
		// If the first goroutine is still in Start(), this blocks the caller
		// until Start() completes or fails
		// This is critical to prevent an "aggregator is not started" error
		// with many simultaneous subscriptions
		managed.startWait.Wait()

		// Increase refCount
		newRefCount := managed.aggregator.IncrementRefCount()

		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":  clusterName,
			"refCount": newRefCount,
		}).Debug("Retrieved existing aggregator")

		// Cancel the TTL if it is active
		managed.mutex.Lock()
		if managed.ttlTimer != nil {
			managed.ttlTimer.Stop()
			managed.ttlTimer = nil
			p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster": clusterName,
			}).Debug("Cancelled TTL timer for existing aggregator")
		}
		managed.mutex.Unlock()

		return managed.aggregator, nil
	}

	// Create a new aggregator
	return p.createNewAggregator(clusterName)
}

// GetOrCreateWithContext is like GetOrCreate but accepts a context for timeout control.
// If the aggregator's Start() doesn't complete before ctx expires, returns the ManagedAggregator
// with ErrStartInProgress. The caller owns a reference (refCount incremented) regardless.
//
// Used by NodeMetricsEnricher for hybrid Acquire: 5s timeout, fallback to deferred activation.
func (p *MetricsAggregatorPool) GetOrCreateWithContext(ctx context.Context, clusterName string) (*ManagedAggregator, error) {
	// Try to find existing aggregator
	if value, exists := p.aggregators.Load(clusterName); exists {
		managed := value.(*ManagedAggregator)

		// Wait with context instead of blocking indefinitely
		select {
		case <-managed.startDone:
			// Start completed — proceed normally
		case <-ctx.Done():
			// Timeout — increment refCount and return sentinel error
			managed.aggregator.IncrementRefCount()
			return managed, ErrStartInProgress
		}

		// Increment refCount
		newRefCount := managed.aggregator.IncrementRefCount()

		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":  clusterName,
			"refCount": newRefCount,
		}).Debug("GetOrCreateWithContext: retrieved existing aggregator")

		// Cancel TTL if active
		managed.mutex.Lock()
		if managed.ttlTimer != nil {
			managed.ttlTimer.Stop()
			managed.ttlTimer = nil
		}
		managed.mutex.Unlock()

		return managed, nil
	}

	// Delegate to createNewAggregatorWithContext for new aggregator creation
	return p.createNewAggregatorWithContext(ctx, clusterName)
}

// Release decreases the aggregator's refCount and starts the TTL when it reaches 0
//
// Parameters:
// - clusterName: cluster name
//
// Returns:
// - error: an error if the aggregator is not found
//
// IMPORTANT: This method is normally NOT called directly.
// RefCount is managed through Aggregator.Unsubscribe()
//
// Called only when manual lifecycle management is needed
func (p *MetricsAggregatorPool) Release(clusterName string) error {
	value, exists := p.aggregators.Load(clusterName)
	if !exists {
		return fmt.Errorf("aggregator for cluster %s not found", clusterName)
	}

	managed := value.(*ManagedAggregator)

	// Decrease refCount
	newRefCount := managed.aggregator.DecrementRefCount()

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":  clusterName,
		"refCount": newRefCount,
	}).Debug("Released aggregator reference")

	// Check whether refCount went negative
	if newRefCount < 0 {
		atomic.StoreInt32(&managed.aggregator.refCount, 0)
		return fmt.Errorf("aggregator %s has negative refCount, possible double release", clusterName)
	}

	// If refCount reached 0, start the TTL
	if newRefCount == 0 {
		p.startTTL(managed)
	}

	return nil
}

// startTTL starts the TTL timer for an aggregator
//
// Called when refCount reaches 0
func (p *MetricsAggregatorPool) startTTL(managed *ManagedAggregator) {
	managed.mutex.Lock()
	defer managed.mutex.Unlock()

	// Check that the TTL is not already running
	if managed.ttlTimer != nil {
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": managed.clusterName,
		}).Debug("TTL timer already running")
		return
	}

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":     managed.clusterName,
		"ttlDuration": p.ttlDuration,
	}).Info("Starting TTL timer for aggregator")

	// Start the TTL timer
	managed.ttlTimer = time.AfterFunc(p.ttlDuration, func() {
		p.executeTTL(managed.clusterName)
	})
}

// executeTTL runs the TTL - stops and removes the aggregator
//
// Called by the timer after the TTL expires
func (p *MetricsAggregatorPool) executeTTL(clusterName string) {
	executeAggregatorTTL(clusterName, p.logger, aggregatorTTLMessages{
		expired:          "TTL expired, removing aggregator",
		missing:          "Aggregator not found during TTL execution",
		cancelMessage:    "TTL execution cancelled - aggregator has active references",
		stopErrorMessage: "Failed to stop aggregator cleanly",
		removedMessage:   "Aggregator successfully removed by TTL",
	}, p.loadManagedAggregator,
		func() { p.clusterManager.UnregisterInvalidationCallback(clusterName, "aggregator_pool") },
		func() { p.aggregators.Delete(clusterName) })
}

func (p *MetricsAggregatorPool) loadManagedAggregator(clusterName string) (managedAggregatorTTL, bool) {
	value, exists := p.aggregators.Load(clusterName)
	if !exists {
		return nil, false
	}
	return value.(*ManagedAggregator), true
}

// InvalidateCluster stops the aggregators of a cluster
func (p *MetricsAggregatorPool) InvalidateCluster(clusterName string) error {
	value, exists := p.aggregators.Load(clusterName)
	if !exists {
		// The cluster has no aggregator, nothing to do
		return nil
	}

	managed := value.(*ManagedAggregator)

	managed.mutex.Lock()

	// Cancel the TTL timer if it is running
	if managed.ttlTimer != nil {
		managed.ttlTimer.Stop()
		managed.ttlTimer = nil
	}

	managed.mutex.Unlock()

	// Stop the aggregator
	if err := managed.aggregator.Stop(); err != nil {
		p.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{
			"cluster": clusterName,
			"error":   err.Error(),
		}).Warn("Failed to stop aggregator during invalidation")
		return err
	}

	// Remove exactly this entry from the pool; remove the callback only if the key
	// was its own: a Stop during Start failed Start and freed the key, and a new
	// aggregator under it would lose both its entry and its callback.
	if p.aggregators.CompareAndDelete(clusterName, managed) {
		p.clusterManager.UnregisterInvalidationCallback(clusterName, "aggregator_pool")
	}

	p.logger.TypedInfof(logpkg.LogTypeMetrics,
		"Invalidated aggregator for cluster: %s", clusterName)

	return nil
}

// GetAggregator returns the aggregator for a cluster without changing refCount
//
// # Used for read-only operations
//
// Parameters:
// - clusterName: cluster name
//
// Returns:
// - *MetricsAggregator: the aggregator, or nil if not found
// - bool: true if the aggregator exists
func (p *MetricsAggregatorPool) GetAggregator(clusterName string) (*MetricsAggregator, bool) {
	value, exists := p.aggregators.Load(clusterName)
	if !exists {
		return nil, false
	}

	managed := value.(*ManagedAggregator)
	return managed.aggregator, true
}

// ListAggregators returns the list of all active aggregators
//
// Returns:
// - []string: list of cluster names
func (p *MetricsAggregatorPool) ListAggregators() []string {
	var clusters []string

	p.aggregators.Range(func(key, value interface{}) bool {
		clusters = append(clusters, key.(string))
		return true
	})

	return clusters
}

// GetStats returns pool statistics
//
// Returns:
// - PoolStats: the statistics
type PoolStats struct {
	ActiveAggregators int32
	TotalSubscribers  int32
	TTLDuration       time.Duration
}

func (p *MetricsAggregatorPool) GetStats() PoolStats {
	var activeCount int32
	var totalSubs int32

	p.aggregators.Range(func(key, value interface{}) bool {
		managed := value.(*ManagedAggregator)
		if managed.aggregator.GetRefCount() > 0 {
			activeCount++
		}
		// Legacy subscribers removed; totalSubs stays 0
		return true
	})

	return PoolStats{
		ActiveAggregators: activeCount,
		TotalSubscribers:  totalSubs,
		TTLDuration:       p.ttlDuration,
	}
}

// Stop performs a graceful shutdown of all aggregators
//
// Parameters:
// - timeout: maximum time for the shutdown
//
// Returns:
// - error: shutdown error
//
// Thread-safe: uses sync.Once
func (p *MetricsAggregatorPool) Stop(timeout time.Duration) error {
	var shutdownErr error
	p.shutdownOnce.Do(func() {
		shutdownErr = shutdownAggregatorPool(timeout, p.logger, &p.aggregators, p.cancel, nil,
			aggregatorPoolShutdownOptions{
				startingMessage:  "Starting MetricsAggregatorPool graceful shutdown",
				stoppingMessage:  "Stopping aggregators",
				completedMessage: "All aggregators stopped successfully",
				timeoutError:     "shutdown timeout exceeded",
				timeoutMessage:   "Shutdown timeout exceeded",
				errorsPrefix:     "shutdown errors",
				stoppedMessage:   "Aggregator stopped",
				finalMessage:     "MetricsAggregatorPool shutdown completed",
			})
	})
	return shutdownErr
}
