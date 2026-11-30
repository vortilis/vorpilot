// Package metrics - workload_aggregator_pool.go
//
// WorkloadMetricsAggregatorPool manages WorkloadMetricsAggregator instances per cluster.
// Same pattern as NamespaceMetricsAggregatorPool:
// - TTL-based lifecycle (5 min default, configurable via pool config)
// - Reference counting (GetOrCreate/Release)
// - sync.Map for concurrent access
// - Background start with WaitGroup + startDone channel
// - RegisterInvalidationCallback on ClusterManager after Start (same as namespace pool)
//
// Files:
// - workload_aggregator_pool.go: Structs, public API, Release, TTL, Stop
// - workload_aggregator_pool_create.go: Creation helpers (initAndStart, blocking, context-aware)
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

// ErrWorkloadAggregatorStartInProgress is returned by GetOrCreateWithContext when
// the aggregator's Start() has not completed within the caller's context timeout.
// The caller still owns a reference (refCount incremented) and can use StartDone()
// channel to wait for completion.
var ErrWorkloadAggregatorStartInProgress = errors.New("workload aggregator start in progress")

// ============================================================================
// MANAGED WRAPPER
// ============================================================================

// ManagedWorkloadAggregator wraps WorkloadMetricsAggregator with lifecycle management.
type ManagedWorkloadAggregator struct {
	aggregator  *WorkloadMetricsAggregator
	ttlTimer    *time.Timer
	createdAt   time.Time
	mutex       sync.RWMutex
	clusterName string
	startWait   sync.WaitGroup
	startDone   chan struct{}
}

func (m *ManagedWorkloadAggregator) lockTTL()              { m.mutex.Lock() }
func (m *ManagedWorkloadAggregator) unlockTTL()            { m.mutex.Unlock() }
func (m *ManagedWorkloadAggregator) refCountForTTL() int32 { return m.aggregator.GetRefCount() }
func (m *ManagedWorkloadAggregator) clearTTLTimer()        { m.ttlTimer = nil }
func (m *ManagedWorkloadAggregator) cancelTTLTimer() {
	if m.ttlTimer != nil {
		m.ttlTimer.Stop()
		m.ttlTimer = nil
	}
}
func (m *ManagedWorkloadAggregator) stopForTTL() error          { return m.aggregator.Stop() }
func (m *ManagedWorkloadAggregator) createdAtForTTL() time.Time { return m.createdAt }

// GetAggregator returns the underlying WorkloadMetricsAggregator.
func (m *ManagedWorkloadAggregator) GetAggregator() *WorkloadMetricsAggregator {
	return m.aggregator
}

// StartDone returns a channel that is closed when Start() completes (success or failure).
func (m *ManagedWorkloadAggregator) StartDone() <-chan struct{} {
	return m.startDone
}

// ============================================================================
// POOL CONFIG
// ============================================================================

// WorkloadMetricsAggregatorPoolConfig contains pool-level + forwarded aggregator config.
//
// Shared TTL (conscious decision): TTL is passed from cfg.Lifecycle.AggregatorPool.TTL —
// the same config field used by MetricsAggregatorPool and NamespaceMetricsAggregatorPool.
// All three pools share one TTL value. If a per-pool TTL is needed in the future,
// add WorkloadAggregatorPool config section to LifecycleConfig.
type WorkloadMetricsAggregatorPoolConfig struct {
	TTL              time.Duration // passed from cfg.Lifecycle.AggregatorPool.TTL (default 5 min if 0)
	StartTimeout     time.Duration // passed from cfg.Lifecycle.AggregatorPool.StartTimeout
	DebounceInterval time.Duration // default 100ms
}

// ============================================================================
// POOL STRUCT
// ============================================================================

// WorkloadMetricsAggregatorPool manages WorkloadMetricsAggregator instances
// with TTL-based lifecycle and reference counting.
type WorkloadMetricsAggregatorPool struct {
	aggregators    sync.Map // map[string]*ManagedWorkloadAggregator
	informerPool   *informer.InformerPool
	clusterManager *kubernetes.ClusterManager
	pollerPool     *MetricsPollerPool
	logger         *logpkg.Logger
	config         *WorkloadMetricsAggregatorPoolConfig
	ctx            context.Context
	cancel         context.CancelFunc
	shutdownOnce   sync.Once
	// limitedSource (Desktop only) — handed to every aggregator.
	limitedSource LimitedSourceFunc
}

// SetLimitedSource wires the Desktop access scope into the aggregators this
// pool creates. Call before serving.
func (p *WorkloadMetricsAggregatorPool) SetLimitedSource(fn LimitedSourceFunc) {
	p.limitedSource = fn
}

// NewWorkloadMetricsAggregatorPool creates a new pool.
func NewWorkloadMetricsAggregatorPool(
	cfg *WorkloadMetricsAggregatorPoolConfig,
	informerPool *informer.InformerPool,
	clusterManager *kubernetes.ClusterManager,
	pollerPool *MetricsPollerPool,
	logger *logpkg.Logger,
) *WorkloadMetricsAggregatorPool {
	ctx, cancel := context.WithCancel(context.Background())

	resolvedCfg := &WorkloadMetricsAggregatorPoolConfig{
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

	pool := &WorkloadMetricsAggregatorPool{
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
	}).Info("WorkloadMetricsAggregatorPool initialized")

	// After the informer pool removed a cluster's entries (an invalidation), the
	// cluster's aggregator takes a new pods source at once.
	if informerPool != nil {
		informerPool.OnClusterInvalidated(pool.reconcileCluster)
	}

	return pool
}

// reconcileCluster runs the source reconcile of clusterName's aggregator, off
// the invalidation's goroutine.
func (p *WorkloadMetricsAggregatorPool) reconcileCluster(clusterName string) {
	if value, ok := p.aggregators.Load(clusterName); ok {
		value.(*ManagedWorkloadAggregator).aggregator.clusterInvalidated()
	}
}

// ============================================================================
// ACQUIRE: GetOrCreate / GetOrCreateWithContext
// ============================================================================

// GetOrCreate returns an existing aggregator or creates a new one.
// Blocks until Start() completes on the race loser path.
func (p *WorkloadMetricsAggregatorPool) GetOrCreate(clusterName string) (*ManagedWorkloadAggregator, error) {
	if value, exists := p.aggregators.Load(clusterName); exists {
		managed := value.(*ManagedWorkloadAggregator)
		managed.startWait.Wait()

		newRefCount := managed.aggregator.IncrementRefCount()

		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":  clusterName,
			"refCount": newRefCount,
		}).Debug("WorkloadAggregatorPool: retrieved existing aggregator")

		managed.mutex.Lock()
		if managed.ttlTimer != nil {
			managed.ttlTimer.Stop()
			managed.ttlTimer = nil
			p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster": clusterName,
			}).Debug("WorkloadAggregatorPool: cancelled TTL timer")
		}
		managed.mutex.Unlock()

		return managed, nil
	}

	return p.createNewAggregatorBlocking(clusterName)
}

// GetOrCreateWithContext is like GetOrCreate but accepts a context for timeout control.
func (p *WorkloadMetricsAggregatorPool) GetOrCreateWithContext(ctx context.Context, clusterName string) (*ManagedWorkloadAggregator, error) {
	if value, exists := p.aggregators.Load(clusterName); exists {
		managed := value.(*ManagedWorkloadAggregator)

		select {
		case <-managed.startDone:
		case <-ctx.Done():
			managed.aggregator.IncrementRefCount()
			return managed, ErrWorkloadAggregatorStartInProgress
		}

		newRefCount := managed.aggregator.IncrementRefCount()

		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":  clusterName,
			"refCount": newRefCount,
		}).Debug("WorkloadAggregatorPool: GetOrCreateWithContext retrieved existing")

		managed.mutex.Lock()
		if managed.ttlTimer != nil {
			managed.ttlTimer.Stop()
			managed.ttlTimer = nil
		}
		managed.mutex.Unlock()

		return managed, nil
	}

	return p.createNewAggregatorWithContext(ctx, clusterName)
}

// ============================================================================
// RELEASE + TTL
// ============================================================================

// Release decrements refCount and starts TTL when it reaches 0.
func (p *WorkloadMetricsAggregatorPool) Release(clusterName string) error {
	value, exists := p.aggregators.Load(clusterName)
	if !exists {
		return fmt.Errorf("workload aggregator for cluster %s not found", clusterName)
	}

	managed := value.(*ManagedWorkloadAggregator)
	newRefCount := managed.aggregator.DecrementRefCount()

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":  clusterName,
		"refCount": newRefCount,
	}).Debug("WorkloadAggregatorPool: released aggregator reference")

	if newRefCount < 0 {
		atomic.StoreInt32(&managed.aggregator.refCount, 0)
		return fmt.Errorf("workload aggregator %s has negative refCount, possible double release", clusterName)
	}

	if newRefCount == 0 {
		p.startTTL(managed)
	}

	return nil
}

// startTTL starts the TTL timer for an aggregator.
func (p *WorkloadMetricsAggregatorPool) startTTL(managed *ManagedWorkloadAggregator) {
	managed.mutex.Lock()
	defer managed.mutex.Unlock()

	if managed.ttlTimer != nil {
		p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": managed.clusterName,
		}).Debug("WorkloadAggregatorPool: TTL timer already running")
		return
	}

	p.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": managed.clusterName,
		"ttl":     p.config.TTL,
	}).Info("WorkloadAggregatorPool: starting TTL timer")

	managed.ttlTimer = time.AfterFunc(p.config.TTL, func() {
		p.executeTTL(managed.clusterName)
	})
}

// executeTTL stops and removes an aggregator after TTL expiry.
func (p *WorkloadMetricsAggregatorPool) executeTTL(clusterName string) {
	executeAggregatorTTL(clusterName, p.logger, aggregatorTTLMessages{
		expired:          "WorkloadAggregatorPool: TTL expired, removing aggregator",
		missing:          "WorkloadAggregatorPool: aggregator not found during TTL execution",
		cancelMessage:    "WorkloadAggregatorPool: TTL cancelled — aggregator has active references",
		stopErrorMessage: "WorkloadAggregatorPool: failed to stop aggregator cleanly",
		removedMessage:   "WorkloadAggregatorPool: aggregator removed by TTL",
	}, p.loadManagedAggregator,
		func() { p.clusterManager.UnregisterInvalidationCallback(clusterName, "workload_aggregator_pool") },
		func() { p.aggregators.Delete(clusterName) })
}

func (p *WorkloadMetricsAggregatorPool) loadManagedAggregator(clusterName string) (managedAggregatorTTL, bool) {
	value, exists := p.aggregators.Load(clusterName)
	if !exists {
		return nil, false
	}
	return value.(*ManagedWorkloadAggregator), true
}

// ============================================================================
// READ-ONLY ACCESSORS
// ============================================================================

// GetAggregator returns an aggregator for a cluster without changing refCount.
func (p *WorkloadMetricsAggregatorPool) GetAggregator(clusterName string) (*WorkloadMetricsAggregator, bool) {
	value, exists := p.aggregators.Load(clusterName)
	if !exists {
		return nil, false
	}
	managed := value.(*ManagedWorkloadAggregator)
	return managed.aggregator, true
}

// ListAggregators returns a list of all active cluster names.
func (p *WorkloadMetricsAggregatorPool) ListAggregators() []string {
	var clusters []string
	p.aggregators.Range(func(key, _ interface{}) bool {
		clusters = append(clusters, key.(string))
		return true
	})
	return clusters
}

// WorkloadPoolStats holds pool statistics.
type WorkloadPoolStats struct {
	ActiveAggregators int32
	TTLDuration       time.Duration
}

// GetStats returns pool statistics.
func (p *WorkloadMetricsAggregatorPool) GetStats() WorkloadPoolStats {
	var activeCount int32
	p.aggregators.Range(func(_, value interface{}) bool {
		managed := value.(*ManagedWorkloadAggregator)
		if managed.aggregator.GetRefCount() > 0 {
			activeCount++
		}
		return true
	})

	return WorkloadPoolStats{
		ActiveAggregators: activeCount,
		TTLDuration:       p.config.TTL,
	}
}

// ============================================================================
// STOP (graceful shutdown)
// ============================================================================

// Stop performs graceful shutdown of all aggregators.
func (p *WorkloadMetricsAggregatorPool) Stop(timeout time.Duration) error {
	var shutdownErr error
	p.shutdownOnce.Do(func() {
		shutdownErr = shutdownAggregatorPool(timeout, p.logger, &p.aggregators, p.cancel,
			func(clusterName string) func() {
				return func() {
					p.clusterManager.UnregisterInvalidationCallback(clusterName, "workload_aggregator_pool")
				}
			}, aggregatorPoolShutdownOptions{
				startingMessage:  "Starting WorkloadMetricsAggregatorPool graceful shutdown",
				stoppingMessage:  "WorkloadAggregatorPool: stopping aggregators",
				completedMessage: "WorkloadAggregatorPool: all aggregators stopped successfully",
				timeoutError:     "workload aggregator pool shutdown timeout exceeded",
				timeoutMessage:   "WorkloadAggregatorPool: shutdown timeout exceeded",
				errorsPrefix:     "workload aggregator pool shutdown errors",
				stoppedMessage:   "WorkloadAggregatorPool: aggregator stopped",
				finalMessage:     "WorkloadMetricsAggregatorPool shutdown completed",
			})
	})
	return shutdownErr
}
