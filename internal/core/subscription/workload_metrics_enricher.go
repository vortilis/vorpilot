// Package subscription - workload_metrics_enricher.go
//
// WorkloadMetricsEnricher provides aggregated pod metrics for workload resources
// (Deployment, DaemonSet, StatefulSet) in WatchResources enrichment pipeline.
//
// Thin bridge pattern (same as NodeMetricsEnricher/NamespaceMetricsEnricher):
// - Acquire: get WorkloadMetricsAggregator from pool (refcount)
// - Release: return to pool
// - GetMetrics: pull model for BULK_SYNC enrichment
// - Push model: debounced synthetic MODIFIED events via SM callback
//
// Key difference from NamespaceMetricsEnricher:
// - No ResourceQuota informer — enricher is pure bridge, zero extra informers
// - Multi-resource-type: single aggregator serves deployments + daemonsets + statefulsets
package subscription

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"vortilis.com/vorpilot/internal/core/metrics"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// WorkloadRef identifies a specific workload for push model routing.
type WorkloadRef struct {
	Kind      string // "Deployment", "DaemonSet", "StatefulSet"
	Namespace string
	Name      string
}

// WorkloadMetricsEnricher enriches WatchResources("deployments"/"daemonsets"/"statefulsets")
// with aggregated pod metrics (cpu/memory requests and usage).
// Thin bridge to WorkloadMetricsAggregator — reads from aggregator caches via public API.
type WorkloadMetricsEnricher struct {
	workloadAggregatorPool *metrics.WorkloadMetricsAggregatorPool
	logger                 *logpkg.Logger
	ctx                    context.Context    // for cancelling waitForStart goroutines on Stop()
	cancel                 context.CancelFunc // called by Stop()

	// Per-cluster state
	mu       sync.Mutex
	clusters map[string]*workloadMetricsClusterEntry

	// Callbacks to SM (wired via setters after SM creation)
	onChange      func(clusterName string, changedWorkloads []WorkloadRef) // push model: metrics changed
	onDegradation func(clusterName string, isDegraded bool)                // degradation/restoration

	// Configuration
	debounceDelay  time.Duration // default 500ms, set from config
	acquireTimeout time.Duration // default 5s, set from config
}

// workloadMetricsClusterEntry holds per-cluster enricher state.
type workloadMetricsClusterEntry struct {
	aggregator      *metrics.ManagedWorkloadAggregator
	refCount        int32
	enrichmentReady atomic.Bool // false until aggregator fully started
	metricsDegraded atomic.Bool // true when aggregator reports error

	// Global batch debounce
	pendingMu        sync.Mutex
	pendingWorkloads map[string]struct{} // workload keys
	debounceTimer    *time.Timer
}

// NewWorkloadMetricsEnricher creates a new WorkloadMetricsEnricher.
// ctx is used to cancel background goroutines (waitForStart) on Stop().
// workloadAggregatorPool may be nil — in that case, Acquire will always skip silently.
func NewWorkloadMetricsEnricher(
	ctx context.Context,
	workloadAggregatorPool *metrics.WorkloadMetricsAggregatorPool,
	logger *logpkg.Logger,
) *WorkloadMetricsEnricher {
	ctx, cancel := context.WithCancel(ctx)
	return &WorkloadMetricsEnricher{
		ctx:                    ctx,
		cancel:                 cancel,
		workloadAggregatorPool: workloadAggregatorPool,
		logger:                 logger,
		clusters:               make(map[string]*workloadMetricsClusterEntry),
		debounceDelay:          500 * time.Millisecond, // safety fallback
		acquireTimeout:         5 * time.Second,        // safety fallback
	}
}

// Stop cancels all background goroutines (waitForStart).
// Called from SM.Stop() after all Unsubscribe/Release completed.
func (e *WorkloadMetricsEnricher) Stop() {
	e.cancel()
	e.logger.TypedInfo(logpkg.LogTypeSubscription, "WorkloadMetricsEnricher: stopped")
}

// ============================================================================
// SETTERS (called once at SM initialization, not thread-safe by design)
// ============================================================================

// SetOnChange sets the callback invoked when workload metrics change (debounced batch).
func (e *WorkloadMetricsEnricher) SetOnChange(fn func(clusterName string, changedWorkloads []WorkloadRef)) {
	e.onChange = fn
}

// SetOnDegradation sets the callback for metrics degradation/restoration.
func (e *WorkloadMetricsEnricher) SetOnDegradation(fn func(clusterName string, isDegraded bool)) {
	e.onDegradation = fn
}

// SetDebounceDelay sets the global batch debounce delay.
func (e *WorkloadMetricsEnricher) SetDebounceDelay(d time.Duration) {
	e.debounceDelay = d
}

// SetAcquireTimeout sets the hybrid Acquire blocking timeout.
func (e *WorkloadMetricsEnricher) SetAcquireTimeout(d time.Duration) {
	e.acquireTimeout = d
}

// ============================================================================
// ACQUIRE / RELEASE LIFECYCLE
// ============================================================================

// Acquire connects to WorkloadMetricsAggregatorPool for the cluster.
// Uses two-phase insertion: pool acquire outside lock, map insert only on success.
// The ctx parameter is the caller's context (SM passes sm.ctx).
func (e *WorkloadMetricsEnricher) Acquire(ctx context.Context, clusterName string) error {
	if e.workloadAggregatorPool == nil {
		return nil // no pool — skip silently
	}

	e.mu.Lock()
	// Check existing entry — increment refCount
	if entry, exists := e.clusters[clusterName]; exists {
		entry.refCount++
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock() // release lock — pool acquire may block

	// Step 1: Pool acquire (outside lock — may block up to acquireTimeout)
	var acquireCtx context.Context
	var acquireCancel context.CancelFunc
	if e.acquireTimeout > 0 {
		acquireCtx, acquireCancel = context.WithTimeout(ctx, e.acquireTimeout)
	} else {
		acquireCtx, acquireCancel = context.WithCancel(ctx)
	}
	defer acquireCancel()

	managed, err := e.workloadAggregatorPool.GetOrCreateWithContext(acquireCtx, clusterName)

	// Handle fatal error (not ErrStartInProgress)
	if err != nil && err != metrics.ErrWorkloadAggregatorStartInProgress {
		return err // no entry in map — nothing to clean up
	}

	// Step 2: Re-lock and insert (only on success/slow-path)
	e.mu.Lock()
	// Re-check: concurrent Acquire may have won the race
	if existing, exists := e.clusters[clusterName]; exists {
		existing.refCount++
		e.mu.Unlock()
		// Release our pool reference (concurrent Acquire already acquired)
		if releaseErr := e.workloadAggregatorPool.Release(clusterName); releaseErr != nil {
			e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"cluster": clusterName,
				"error":   releaseErr.Error(),
			}).Debug("WorkloadMetricsEnricher: pool.Release failed in concurrent race loser")
		}
		return nil
	}

	// Create fully-initialized entry and insert
	entry := &workloadMetricsClusterEntry{
		aggregator:       managed,
		refCount:         1,
		pendingWorkloads: make(map[string]struct{}),
	}
	e.clusters[clusterName] = entry
	e.mu.Unlock()

	if err == metrics.ErrWorkloadAggregatorStartInProgress {
		// Slow path: aggregator still starting
		e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster": clusterName,
		}).Info("WorkloadMetricsEnricher: slow path — aggregator still starting, deferred activation")

		go e.waitForStart(clusterName, managed)
		return nil
	}

	// Fast path: aggregator already started — register callbacks
	entry.enrichmentReady.Store(true)
	e.registerCallbacks(clusterName, managed.GetAggregator())

	e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"cluster": clusterName,
	}).Info("WorkloadMetricsEnricher: fast path — acquired and ready")

	return nil
}

// waitForStart runs in background goroutine for slow path.
// Waits for aggregator Start() to complete OR enricher Stop() (context cancellation).
// Guard + IsStarted check merged under one lock to eliminate race with concurrent Release.
func (e *WorkloadMetricsEnricher) waitForStart(
	clusterName string,
	managed *metrics.ManagedWorkloadAggregator,
) {
	// Wait for Start() completion OR enricher Stop()
	select {
	case <-managed.StartDone():
		// Start completed — proceed to guard + activation
	case <-e.ctx.Done():
		// Enricher stopped — exit WITHOUT pool Release
		e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster": clusterName,
		}).Debug("WorkloadMetricsEnricher: waitForStart cancelled by Stop()")
		return
	}

	// Guard + IsStarted check under ONE lock (no race with concurrent Release)
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	if !exists || entry.aggregator != managed {
		e.mu.Unlock()
		// Entry deleted by Release() — pool references already released there.
		e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster": clusterName,
		}).Debug("WorkloadMetricsEnricher: waitForStart woke up but entry was released")
		return
	}

	// Check if Start actually succeeded (under same lock — no race with Release)
	agg := managed.GetAggregator()
	if !agg.IsStarted() {
		delete(e.clusters, clusterName)
		e.mu.Unlock()
		// WE are cleaning up (not Release) — pool release IS needed
		if releaseErr := e.workloadAggregatorPool.Release(clusterName); releaseErr != nil {
			e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"cluster": clusterName,
				"error":   releaseErr.Error(),
			}).Debug("WorkloadMetricsEnricher: pool.Release failed in waitForStart cleanup")
		}
		e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster": clusterName,
		}).Warn("WorkloadMetricsEnricher: slow path — aggregator start failed")
		return
	}
	e.mu.Unlock()

	// Start succeeded — register callbacks, mark ready
	e.registerCallbacks(clusterName, agg)
	entry.enrichmentReady.Store(true)

	// Add ALL workloads from GetAllWorkloadMetrics to pending (burst for initial enrichment)
	allMetrics := agg.GetAllWorkloadMetrics()
	if len(allMetrics) > 0 {
		entry.pendingMu.Lock()
		for key := range allMetrics {
			entry.pendingWorkloads[key] = struct{}{}
		}
		e.resetDebounceTimer(entry, clusterName)
		entry.pendingMu.Unlock()
	}

	e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"cluster":       clusterName,
		"workloadCount": len(allMetrics),
	}).Info("WorkloadMetricsEnricher: slow path — activated with initial workloads")
}

// Release decrements refCount, cleans up on zero.
func (e *WorkloadMetricsEnricher) Release(clusterName string) {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	if !exists {
		e.mu.Unlock()
		return
	}

	if entry.refCount <= 0 {
		e.mu.Unlock()
		e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster":  clusterName,
			"refCount": entry.refCount,
		}).Warn("WorkloadMetricsEnricher: Release called with refCount <= 0")
		return
	}

	entry.refCount--
	if entry.refCount > 0 {
		e.mu.Unlock()
		return
	}

	// refCount == 0: cleanup
	delete(e.clusters, clusterName)
	e.mu.Unlock()

	// Clear callbacks on aggregator (safe — independent lifecycle, single-slot)
	if entry.aggregator != nil {
		entry.aggregator.GetAggregator().ClearCallbacks()
	}

	// Cancel pending debounce timer
	entry.pendingMu.Lock()
	if entry.debounceTimer != nil {
		entry.debounceTimer.Stop()
		entry.debounceTimer = nil
	}
	entry.pendingMu.Unlock()

	// Release aggregator pool reference
	if entry.aggregator != nil {
		if err := e.workloadAggregatorPool.Release(clusterName); err != nil {
			e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"cluster": clusterName,
				"error":   err.Error(),
			}).Debug("WorkloadMetricsEnricher: pool.Release failed in cleanup")
		}
	}

	e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"cluster": clusterName,
	}).Info("WorkloadMetricsEnricher: released")
}

// ============================================================================
// CALLBACK REGISTRATION
// ============================================================================

// registerCallbacks registers WorkloadMetricsAggregator callbacks with closure wrapping.
func (e *WorkloadMetricsEnricher) registerCallbacks(clusterName string, aggregator *metrics.WorkloadMetricsAggregator) {
	aggregator.SetOnWorkloadMetricsChanged(func(workloadKey string) {
		e.onWorkloadMetricsChangedCallback(clusterName, workloadKey)
	})
	aggregator.SetOnMetricsError(func(err error) {
		e.onMetricsErrorCallback(clusterName, err)
	})
	aggregator.SetOnMetricsRecovery(func() {
		e.onMetricsRecoveryCallback(clusterName)
	})
}

// ============================================================================
// GETMETRICS (PULL MODE)
// ============================================================================

// GetMetrics returns enriched workload metrics for pull-mode enrichment.
// Returns nil if enricher not ready, metrics degraded, or workload unknown.
func (e *WorkloadMetricsEnricher) GetMetrics(clusterName, kind, namespace, name string) map[string]any {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	if !exists || !entry.enrichmentReady.Load() || entry.metricsDegraded.Load() {
		e.mu.Unlock()
		return nil
	}
	agg := entry.aggregator.GetAggregator() // grab ref under lock
	e.mu.Unlock()

	workloadKey := namespace + "/" + kind + "/" + name
	m := agg.GetMetricsForWorkload(workloadKey)
	if m == nil || m.Spec == nil {
		return nil
	}

	result := map[string]any{
		"cpu_requests":    m.Spec.CPURequests.String(),
		"memory_requests": m.Spec.MemoryRequests.String(),
	}

	if m.Usage != nil {
		result["cpu_usage"] = m.Usage.CPUUsage.String()
		result["memory_usage"] = m.Usage.MemoryUsage.String()
	}

	return result
}

// ============================================================================
// DEBOUNCE (PUSH MODEL)
// ============================================================================

// onWorkloadMetricsChangedCallback is called from aggregator's broadcastWorkloadUpdate.
func (e *WorkloadMetricsEnricher) onWorkloadMetricsChangedCallback(clusterName, workloadKey string) {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	if !exists || !entry.enrichmentReady.Load() {
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()

	entry.pendingMu.Lock()
	entry.pendingWorkloads[workloadKey] = struct{}{}
	e.resetDebounceTimer(entry, clusterName)
	entry.pendingMu.Unlock()
}

// resetDebounceTimer resets the sliding-window debounce timer.
// MUST be called with entry.pendingMu held.
func (e *WorkloadMetricsEnricher) resetDebounceTimer(entry *workloadMetricsClusterEntry, clusterName string) {
	if entry.debounceTimer != nil {
		entry.debounceTimer.Stop()
	}
	entry.debounceTimer = time.AfterFunc(e.debounceDelay, func() {
		e.drainPendingWorkloads(clusterName)
	})
}

// drainPendingWorkloads fires when debounce timer expires.
// Escalation pattern: e.mu → pendingMu → release e.mu → drain → release pendingMu → onChange.
func (e *WorkloadMetricsEnricher) drainPendingWorkloads(clusterName string) {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	if !exists {
		e.mu.Unlock()
		return
	}

	entry.pendingMu.Lock()
	e.mu.Unlock() // escalation: release e.mu before drain

	// Swap pending set
	pending := entry.pendingWorkloads
	entry.pendingWorkloads = make(map[string]struct{})
	entry.debounceTimer = nil
	entry.pendingMu.Unlock()

	if len(pending) == 0 {
		return
	}

	// Parse workloadKeys → WorkloadRefs
	refs := make([]WorkloadRef, 0, len(pending))
	for key := range pending {
		parts := strings.SplitN(key, "/", 3)
		if len(parts) != 3 {
			continue
		}
		refs = append(refs, WorkloadRef{
			Namespace: parts[0],
			Kind:      parts[1],
			Name:      parts[2],
		})
	}

	if e.onChange != nil && len(refs) > 0 {
		e.onChange(clusterName, refs)
	}
}

// ============================================================================
// ERROR / RECOVERY HANDLERS
// ============================================================================

// onMetricsErrorCallback handles metrics degradation.
func (e *WorkloadMetricsEnricher) onMetricsErrorCallback(clusterName string, err error) {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	if !exists {
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()

	entry.metricsDegraded.Store(true)

	e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"cluster": clusterName,
		"error":   err.Error(),
	}).Warn("WorkloadMetricsEnricher: metrics degraded")

	if e.onDegradation != nil {
		e.onDegradation(clusterName, true)
	}
}

// onMetricsRecoveryCallback handles metrics restoration.
// Adds ALL workloads from GetAllWorkloadMetrics to pending (burst).
func (e *WorkloadMetricsEnricher) onMetricsRecoveryCallback(clusterName string) {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	if !exists {
		e.mu.Unlock()
		return
	}
	agg := entry.aggregator.GetAggregator()
	e.mu.Unlock()

	entry.metricsDegraded.Store(false)

	e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"cluster": clusterName,
	}).Info("WorkloadMetricsEnricher: metrics recovered")

	if e.onDegradation != nil {
		e.onDegradation(clusterName, false)
	}

	// Recovery burst: all workloads added to pending
	allMetrics := agg.GetAllWorkloadMetrics()
	if len(allMetrics) > 0 {
		entry.pendingMu.Lock()
		for key := range allMetrics {
			entry.pendingWorkloads[key] = struct{}{}
		}
		e.resetDebounceTimer(entry, clusterName)
		entry.pendingMu.Unlock()
	}
}
