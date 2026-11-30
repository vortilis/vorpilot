// Package metrics - namespace_aggregator_pool.go
//
// NamespaceMetricsAggregatorPool manages NamespaceMetricsAggregator instances
// with TTL-based lifecycle and reference counting.
//
// Identical pattern to MetricsAggregatorPool:
// - GetOrCreate/GetOrCreateWithContext for context-aware acquisition
// - Release with TTL timer (default 5 min) before Stop
// - Invalidation callback for kubeconfig token rotation
// - Thread-safe concurrent access
//
// API improvement over MetricsAggregatorPool:
// Both GetOrCreate and GetOrCreateWithContext return *ManagedNamespaceAggregator
// (consistent API). The caller uses .GetAggregator() when needed.
// MetricsAggregatorPool returns different types from each method.
//
// Files:
// - namespace_aggregator_pool.go: Structs, public API, Release, TTL, Stop
// - namespace_aggregator_pool_create.go: Creation helpers (initAndStart, blocking, context-aware)
package metrics

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ErrNamespaceAggregatorStartInProgress is returned by GetOrCreateWithContext when
// the aggregator's Start() has not completed within the caller's context timeout.
// The caller still owns a reference (refCount incremented) and can use StartDone()
// channel to wait for completion.
var ErrNamespaceAggregatorStartInProgress = errors.New("namespace aggregator start in progress")

// ============================================================================
// MANAGED WRAPPER
// ============================================================================

// ManagedNamespaceAggregator wraps NamespaceMetricsAggregator with lifecycle management.
//
// Contains:
// - aggregator: the NamespaceMetricsAggregator instance
// - ttlTimer: timer for automatic cleanup when refCount=0
// - createdAt: creation timestamp
// - mutex: protects ttlTimer
// - startWait: sync.WaitGroup for blocking GetOrCreate (race protection)
// - startDone: channel for select-based GetOrCreateWithContext
type ManagedNamespaceAggregator struct {
	// aggregator — the NamespaceMetricsAggregator instance
	aggregator *NamespaceMetricsAggregator

	// ttlTimer — timer for automatic removal when refCount=0
	ttlTimer *time.Timer

	// createdAt — creation timestamp
	createdAt time.Time

	// mutex — protects ttlTimer
	mutex sync.RWMutex

	// clusterName — cluster key in the pool
	clusterName string

	// startWait — sync.WaitGroup for blocking wait during Start()
	// Add(1) before LoadOrStore, Done() after Start(), Wait() on race loser path
	startWait sync.WaitGroup

	// startDone — channel closed when Start() completes (success or failure).
	// Coexists with startWait: startWait for blocking GetOrCreate,
	// startDone for select-based GetOrCreateWithContext.
	startDone chan struct{}
}

func (m *ManagedNamespaceAggregator) lockTTL()              { m.mutex.Lock() }
func (m *ManagedNamespaceAggregator) unlockTTL()            { m.mutex.Unlock() }
func (m *ManagedNamespaceAggregator) refCountForTTL() int32 { return m.aggregator.GetRefCount() }
func (m *ManagedNamespaceAggregator) clearTTLTimer()        { m.ttlTimer = nil }
func (m *ManagedNamespaceAggregator) cancelTTLTimer() {
	if m.ttlTimer != nil {
		m.ttlTimer.Stop()
		m.ttlTimer = nil
	}
}
func (m *ManagedNamespaceAggregator) stopForTTL() error          { return m.aggregator.Stop() }
func (m *ManagedNamespaceAggregator) createdAtForTTL() time.Time { return m.createdAt }

// GetAggregator returns the underlying NamespaceMetricsAggregator.
func (m *ManagedNamespaceAggregator) GetAggregator() *NamespaceMetricsAggregator {
	return m.aggregator
}

// StartDone returns a channel that is closed when Start() completes (success or failure).
// Used for hybrid Acquire (select on startDone vs ctx.Done()).
func (m *ManagedNamespaceAggregator) StartDone() <-chan struct{} {
	return m.startDone
}

// ============================================================================
// POOL CONFIG
// ============================================================================

// NamespaceMetricsAggregatorPoolConfig contains pool-level + forwarded aggregator config.
//
// Note: MetricsAggregatorPool hardcodes DebounceInterval via DefaultMetricsAggregatorConfig() (100ms).
// NamespaceMetricsAggregatorPool passes DebounceInterval explicitly for ENV configurability.
// This is a deliberate pattern improvement — MetricsAggregatorPool may adopt this later.
type NamespaceMetricsAggregatorPoolConfig struct {
	// TTL — time before idle aggregator is stopped and removed (default 5m)
	TTL time.Duration

	// StartTimeout — timeout for aggregator Start() including cache sync (default 60s)
	StartTimeout time.Duration

	// DebounceInterval — forwarded to NamespaceMetricsAggregatorConfig at creation (default 100ms)
	DebounceInterval time.Duration
}

// ============================================================================
// POOL STRUCT
// ============================================================================

// NamespaceMetricsAggregatorPool manages NamespaceMetricsAggregator instances
// with TTL-based lifecycle and reference counting.
//
// Architecture:
// - sync.Map for concurrent-safe storage
// - One aggregator per cluster
// - TTL cleanup of unused aggregators
// - Graceful shutdown of all aggregators
//
// Thread-safety: all public methods are thread-safe
type NamespaceMetricsAggregatorPool struct {
	// aggregators — concurrent map
	// Key: cluster name, Value: *ManagedNamespaceAggregator
	aggregators sync.Map

	// Dependencies
	informerPool   *informer.InformerPool
	clusterManager *kubernetes.ClusterManager
	pollerPool     *MetricsPollerPool
	logger         *logpkg.Logger

	// Config
	config *NamespaceMetricsAggregatorPoolConfig

	// Lifecycle
	ctx    context.Context
	cancel context.CancelFunc

	// shutdownOnce — ensures single shutdown
	shutdownOnce sync.Once

	// limitedSource (Desktop only) — handed to every aggregator.
	limitedSource LimitedSourceFunc
}

// SetLimitedSource wires the Desktop access scope into the aggregators this
// pool creates. Call before serving.
func (p *NamespaceMetricsAggregatorPool) SetLimitedSource(fn LimitedSourceFunc) {
	p.limitedSource = fn
}

// NewNamespaceMetricsAggregatorPool creates a new pool.
//
// Parameters:
// - cfg: pool configuration (TTL, StartTimeout, DebounceInterval). nil uses defaults.
// - informerPool: shared informer pool for Pod informer access
// - clusterManager: cluster manager for metrics-server discovery + invalidation callbacks
// - pollerPool: shared poller pool for metrics-server polling
// - logger: structured logger
func NewNamespaceMetricsAggregatorPool(
	cfg *NamespaceMetricsAggregatorPoolConfig,
	informerPool *informer.InformerPool,
	clusterManager *kubernetes.ClusterManager,
	pollerPool *MetricsPollerPool,
	logger *logpkg.Logger,
) *NamespaceMetricsAggregatorPool {
	ctx, cancel := context.WithCancel(context.Background())

	// Apply defaults
	resolvedCfg := &NamespaceMetricsAggregatorPoolConfig{
		TTL:              5 * time.Minute,
		StartTimeout:     60 * time.Second,
		DebounceInterval: 100 * time.Millisecond,
	}
	if cfg != nil {
		if cfg.TTL > 0 {
			resolvedCfg.TTL = cfg.TTL
		}
		if cfg.StartTimeout > 0 {
			resolvedCfg.StartTimeout = cfg.StartTimeout
		}
		if cfg.DebounceInterval > 0 {
			resolvedCfg.DebounceInterval = cfg.DebounceInterval
		}
	}

	pool := &NamespaceMetricsAggregatorPool{
		informerPool:   informerPool,
		clusterManager: clusterManager,
		pollerPool:     pollerPool,
		logger:         logger,
		config:         resolvedCfg,
		ctx:            ctx,
		cancel:         cancel,
	}

	logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"ttl":              resolvedCfg.TTL,
		"startTimeout":     resolvedCfg.StartTimeout,
		"debounceInterval": resolvedCfg.DebounceInterval,
	}).Info("NamespaceMetricsAggregatorPool initialized")

	// After the informer pool removed a cluster's entries (an invalidation), the
	// cluster's aggregator takes a new pods source at once.
	if informerPool != nil {
		informerPool.OnClusterInvalidated(pool.reconcileCluster)
	}

	return pool
}

// reconcileCluster runs the source reconcile of clusterName's aggregator, off
// the invalidation's goroutine.
func (p *NamespaceMetricsAggregatorPool) reconcileCluster(clusterName string) {
	if value, ok := p.aggregators.Load(clusterName); ok {
		value.(*ManagedNamespaceAggregator).aggregator.clusterInvalidated()
	}
}

// ============================================================================
// ACQUIRE: GetOrCreate / GetOrCreateWithContext
// ============================================================================

// GetOrCreate returns an existing aggregator or creates a new one.
// Blocks until Start() completes on the race loser path.
//
// Returns *ManagedNamespaceAggregator (improved API: same type as GetOrCreateWithContext).
//
// Lifecycle:
// - Existing: increments refCount, cancels TTL timer
// - New: creates aggregator, starts it, registers invalidation callback
//
// Thread-safe: uses sync.Map.LoadOrStore
func (p *NamespaceMetricsAggregatorPool) GetOrCreate(clusterName string) (*ManagedNamespaceAggregator, error) {
	// Try to find existing
	if value, exists := p.aggregators.Load(clusterName); exists {
		managed := value.(*ManagedNamespaceAggregator)

		// RACE PROTECTION: Wait for Start() to complete (blocking)
		managed.startWait.Wait()

		// Increment refCount
		newRefCount := managed.aggregator.IncrementRefCount()

		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":  clusterName,
			"refCount": newRefCount,
		}).Debug("NamespaceAggregatorPool: retrieved existing aggregator")

		// Cancel TTL if active
		managed.mutex.Lock()
		if managed.ttlTimer != nil {
			managed.ttlTimer.Stop()
			managed.ttlTimer = nil
			p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster": clusterName,
			}).Debug("NamespaceAggregatorPool: cancelled TTL timer")
		}
		managed.mutex.Unlock()

		return managed, nil
	}

	// Create new
	return p.createNewAggregatorBlocking(clusterName)
}

// GetOrCreateWithContext is like GetOrCreate but accepts a context for timeout control.
// If Start() doesn't complete before ctx expires, returns ManagedNamespaceAggregator
// with ErrNamespaceAggregatorStartInProgress. The caller owns a reference regardless.
//
// Returns *ManagedNamespaceAggregator (same type as GetOrCreate — improved API).
func (p *NamespaceMetricsAggregatorPool) GetOrCreateWithContext(ctx context.Context, clusterName string) (*ManagedNamespaceAggregator, error) {
	// Try to find existing
	if value, exists := p.aggregators.Load(clusterName); exists {
		managed := value.(*ManagedNamespaceAggregator)

		// Wait with context instead of blocking indefinitely
		select {
		case <-managed.startDone:
			// Start completed — proceed normally
		case <-ctx.Done():
			// Timeout — increment refCount and return sentinel error
			managed.aggregator.IncrementRefCount()
			return managed, ErrNamespaceAggregatorStartInProgress
		}

		// Increment refCount
		newRefCount := managed.aggregator.IncrementRefCount()

		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":  clusterName,
			"refCount": newRefCount,
		}).Debug("NamespaceAggregatorPool: GetOrCreateWithContext retrieved existing")

		// Cancel TTL if active
		managed.mutex.Lock()
		if managed.ttlTimer != nil {
			managed.ttlTimer.Stop()
			managed.ttlTimer = nil
		}
		managed.mutex.Unlock()

		return managed, nil
	}

	// Create new with context
	return p.createNewAggregatorWithContext(ctx, clusterName)
}

// ============================================================================
// RELEASE + TTL
// ============================================================================

// Release decrements refCount and starts TTL when it reaches 0.
//
// Returns error if aggregator not found.
func (p *NamespaceMetricsAggregatorPool) Release(clusterName string) error {
	value, exists := p.aggregators.Load(clusterName)
	if !exists {
		return fmt.Errorf("namespace aggregator for cluster %s not found", clusterName)
	}

	managed := value.(*ManagedNamespaceAggregator)

	// Decrement refCount
	newRefCount := managed.aggregator.DecrementRefCount()

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":  clusterName,
		"refCount": newRefCount,
	}).Debug("NamespaceAggregatorPool: released aggregator reference")

	// Guard against negative refCount
	if newRefCount < 0 {
		atomic.StoreInt32(&managed.aggregator.refCount, 0)
		return fmt.Errorf("namespace aggregator %s has negative refCount, possible double release", clusterName)
	}

	// Start TTL when refCount reaches 0
	if newRefCount == 0 {
		p.startTTL(managed)
	}

	return nil
}

// startTTL starts the TTL timer for an aggregator.
// Called when refCount reaches 0.
func (p *NamespaceMetricsAggregatorPool) startTTL(managed *ManagedNamespaceAggregator) {
	managed.mutex.Lock()
	defer managed.mutex.Unlock()

	// Check that TTL is not already running
	if managed.ttlTimer != nil {
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": managed.clusterName,
		}).Debug("NamespaceAggregatorPool: TTL timer already running")
		return
	}

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": managed.clusterName,
		"ttl":     p.config.TTL,
	}).Info("NamespaceAggregatorPool: starting TTL timer")

	managed.ttlTimer = time.AfterFunc(p.config.TTL, func() {
		p.executeTTL(managed.clusterName)
	})
}

// executeTTL stops and removes an aggregator after TTL expiry.
func (p *NamespaceMetricsAggregatorPool) executeTTL(clusterName string) {
	executeAggregatorTTL(clusterName, p.logger, aggregatorTTLMessages{
		expired:          "NamespaceAggregatorPool: TTL expired, removing aggregator",
		missing:          "NamespaceAggregatorPool: aggregator not found during TTL execution",
		cancelMessage:    "NamespaceAggregatorPool: TTL cancelled — aggregator has active references",
		stopErrorMessage: "NamespaceAggregatorPool: failed to stop aggregator cleanly",
		removedMessage:   "NamespaceAggregatorPool: aggregator removed by TTL",
	}, p.loadManagedAggregator,
		func() { p.clusterManager.UnregisterInvalidationCallback(clusterName, "namespace_aggregator_pool") },
		func() { p.aggregators.Delete(clusterName) })
}

func (p *NamespaceMetricsAggregatorPool) loadManagedAggregator(clusterName string) (managedAggregatorTTL, bool) {
	value, exists := p.aggregators.Load(clusterName)
	if !exists {
		return nil, false
	}
	return value.(*ManagedNamespaceAggregator), true
}

// ============================================================================
// READ-ONLY ACCESSORS
// ============================================================================

// GetAggregator returns an aggregator for a cluster without changing refCount.
// Used for read-only operations.
func (p *NamespaceMetricsAggregatorPool) GetAggregator(clusterName string) (*NamespaceMetricsAggregator, bool) {
	value, exists := p.aggregators.Load(clusterName)
	if !exists {
		return nil, false
	}
	managed := value.(*ManagedNamespaceAggregator)
	return managed.aggregator, true
}

// ListAggregators returns a list of all active cluster names.
func (p *NamespaceMetricsAggregatorPool) ListAggregators() []string {
	var clusters []string
	p.aggregators.Range(func(key, _ interface{}) bool {
		clusters = append(clusters, key.(string))
		return true
	})
	return clusters
}

// NamespacePoolStats holds pool statistics.
type NamespacePoolStats struct {
	ActiveAggregators int32
	TTLDuration       time.Duration
}

// GetStats returns pool statistics.
func (p *NamespaceMetricsAggregatorPool) GetStats() NamespacePoolStats {
	var activeCount int32

	p.aggregators.Range(func(_, value interface{}) bool {
		managed := value.(*ManagedNamespaceAggregator)
		if managed.aggregator.GetRefCount() > 0 {
			activeCount++
		}
		return true
	})

	return NamespacePoolStats{
		ActiveAggregators: activeCount,
		TTLDuration:       p.config.TTL,
	}
}

// ============================================================================
// STOP (graceful shutdown)
// ============================================================================

// Stop performs graceful shutdown of all aggregators.
//
// Steps:
// 1. Cancel pool context
// 2. Stop all TTL timers
// 3. Stop all aggregators in parallel
// 4. Unregister all invalidation callbacks
// 5. Clear the pool map
//
// Thread-safe: uses sync.Once
func (p *NamespaceMetricsAggregatorPool) Stop(timeout time.Duration) error {
	var shutdownErr error
	p.shutdownOnce.Do(func() {
		shutdownErr = shutdownAggregatorPool(timeout, p.logger, &p.aggregators, p.cancel,
			func(clusterName string) func() {
				return func() {
					p.clusterManager.UnregisterInvalidationCallback(clusterName, "namespace_aggregator_pool")
				}
			}, aggregatorPoolShutdownOptions{
				startingMessage:  "Starting NamespaceMetricsAggregatorPool graceful shutdown",
				stoppingMessage:  "NamespaceAggregatorPool: stopping aggregators",
				completedMessage: "NamespaceAggregatorPool: all aggregators stopped successfully",
				timeoutError:     "namespace aggregator pool shutdown timeout exceeded",
				timeoutMessage:   "NamespaceAggregatorPool: shutdown timeout exceeded",
				errorsPrefix:     "namespace aggregator pool shutdown errors",
				stoppedMessage:   "NamespaceAggregatorPool: aggregator stopped",
				finalMessage:     "NamespaceMetricsAggregatorPool shutdown completed",
			})
	})
	return shutdownErr
}
