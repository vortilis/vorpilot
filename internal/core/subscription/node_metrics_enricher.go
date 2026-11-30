// Package subscription - node_metrics_enricher.go
//
// NodeMetricsEnricher enriches WatchResources("nodes") subscriptions with
// aggregated metrics (CPU/memory requests, limits, usage, capacity, pod count).
//
// Unlike EndpointEnricher (self-contained with own informers and cache),
// NodeMetricsEnricher is a thin bridge that reads from MetricsAggregator's
// existing caches via public API. No own informers, no own cache, no own
// change detection.
//
// Lifecycle: Acquire/Release per cluster with ref counting.
// Push model: OnNodeMetricsChanged callback -> global batch debounce -> synthetic MODIFIED events.
// Pull model: GetMetrics() -> MetricsAggregator.GetMetricsForNode().
package subscription

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	"vortilis.com/vorpilot/internal/core/metrics"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// NodeMetricsEnricher enriches WatchResources("nodes") with aggregated metrics.
// Thin bridge to MetricsAggregator — no own informers or cache.
type NodeMetricsEnricher struct {
	aggregatorPool *metrics.MetricsAggregatorPool
	logger         *logpkg.Logger
	ctx            context.Context    // for cancelling waitForStart goroutines on Stop()
	cancel         context.CancelFunc // called by Stop()

	// Per-cluster state
	mu       sync.Mutex
	clusters map[string]*nodeMetricsClusterEntry

	// Callbacks to SM (wired via setters after SM creation)
	onChange      func(clusterName string, pendingNodes []string) // push model: metrics changed
	onDegradation func(clusterName string, isDegraded bool)       // degradation: true=DEGRADED, false=RESTORED

	// Configuration
	debounceDelay  time.Duration // default 500ms, set from config
	acquireTimeout time.Duration // default 5s, set from config
}

// nodeMetricsClusterEntry holds per-cluster enricher state.
type nodeMetricsClusterEntry struct {
	aggregator      *metrics.ManagedAggregator
	refCount        int32
	enrichmentReady atomic.Bool // false until aggregator fully started
	metricsDegraded atomic.Bool // true when MetricsAggregator reports error

	// Global batch debounce (analysis Section 5)
	pendingMu     sync.Mutex
	pendingNodes  map[string]struct{}
	debounceTimer *time.Timer
}

// NewNodeMetricsEnricher creates a new NodeMetricsEnricher.
// ctx is used to cancel background goroutines (waitForStart) on Stop().
// aggregatorPool may be nil — in that case, Acquire will always fail gracefully.
func NewNodeMetricsEnricher(
	ctx context.Context,
	aggregatorPool *metrics.MetricsAggregatorPool,
	logger *logpkg.Logger,
) *NodeMetricsEnricher {
	ctx, cancel := context.WithCancel(ctx)
	return &NodeMetricsEnricher{
		ctx:            ctx,
		cancel:         cancel,
		aggregatorPool: aggregatorPool,
		logger:         logger,
		clusters:       make(map[string]*nodeMetricsClusterEntry),
		debounceDelay:  500 * time.Millisecond, // safety fallback
		acquireTimeout: 5 * time.Second,        // safety fallback
	}
}

// Stop cancels all background goroutines (waitForStart).
// Called from SM.Stop() after all Unsubscribe/Release completed.
func (e *NodeMetricsEnricher) Stop() {
	e.cancel()
	e.logger.TypedInfo(logpkg.LogTypeSubscription, "NodeMetricsEnricher: stopped")
}

// ============================================================================
// SETTERS (called once at SM initialization, not thread-safe by design)
// ============================================================================

// SetOnChange sets the callback invoked when node metrics change (debounced batch).
func (e *NodeMetricsEnricher) SetOnChange(fn func(clusterName string, pendingNodes []string)) {
	e.onChange = fn
}

// SetOnDegradation sets the callback for metrics degradation/restoration.
func (e *NodeMetricsEnricher) SetOnDegradation(fn func(clusterName string, isDegraded bool)) {
	e.onDegradation = fn
}

// SetDebounceDelay sets the global batch debounce delay.
func (e *NodeMetricsEnricher) SetDebounceDelay(d time.Duration) {
	e.debounceDelay = d
}

// SetAcquireTimeout sets the hybrid Acquire blocking timeout.
func (e *NodeMetricsEnricher) SetAcquireTimeout(d time.Duration) {
	e.acquireTimeout = d
}

// ============================================================================
// ACQUIRE / RELEASE LIFECYCLE
// ============================================================================

// Acquire connects to MetricsAggregatorPool for the given cluster.
// Uses two-phase insertion: pool acquire outside lock, map insert only on success.
// The ctx parameter is the caller's context (SM passes sm.ctx).
func (e *NodeMetricsEnricher) Acquire(ctx context.Context, clusterName string) error {
	if e.aggregatorPool == nil {
		return nil
	}
	if e.retainNodeMetricsEntry(clusterName) {
		return nil
	}
	acquireCtx, acquireCancel := metricsAcquireContext(ctx, e.acquireTimeout)
	defer acquireCancel()
	managed, err := e.aggregatorPool.GetOrCreateWithContext(acquireCtx, clusterName)
	if err != nil && err != metrics.ErrStartInProgress {
		return err
	}
	entry, installed := e.installNodeMetricsEntry(clusterName, managed)
	if !installed {
		if err := e.aggregatorPool.Release(clusterName); err != nil {
			e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"cluster": clusterName,
				"error":   err.Error(),
			}).Debug("NodeMetricsEnricher: aggregatorPool.Release failed in concurrent race loser")
		}
		return nil
	}
	if err == metrics.ErrStartInProgress {
		e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster": clusterName,
		}).Info("NodeMetricsEnricher: slow path — aggregator still starting, deferred activation")
		go e.waitForStart(clusterName, managed)
		return nil
	}
	entry.enrichmentReady.Store(true)
	e.registerCallbacks(clusterName, managed.GetAggregator())
	e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"cluster": clusterName,
	}).Info("NodeMetricsEnricher: fast path — acquired and ready")
	return nil
}

func metricsAcquireContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout > 0 {
		return context.WithTimeout(ctx, timeout)
	}
	return context.WithCancel(ctx)
}

func (e *NodeMetricsEnricher) retainNodeMetricsEntry(clusterName string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	entry, exists := e.clusters[clusterName]
	if exists {
		entry.refCount++
	}
	return exists
}

func (e *NodeMetricsEnricher) installNodeMetricsEntry(
	clusterName string,
	managed *metrics.ManagedAggregator,
) (*nodeMetricsClusterEntry, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if existing, exists := e.clusters[clusterName]; exists {
		existing.refCount++
		return existing, false
	}
	entry := &nodeMetricsClusterEntry{
		aggregator: managed, refCount: 1, pendingNodes: make(map[string]struct{}),
	}
	e.clusters[clusterName] = entry
	return entry, true
}

// waitForStart runs in background goroutine for slow path.
// Waits for aggregator Start() to complete OR enricher Stop() (context cancellation).
// Guard + IsStarted check merged under one lock to eliminate race with concurrent Release.
func (e *NodeMetricsEnricher) waitForStart(clusterName string, managed *metrics.ManagedAggregator) {
	select {
	case <-managed.StartDone():
	case <-e.ctx.Done():
		e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster": clusterName,
		}).Debug("NodeMetricsEnricher: waitForStart cancelled by Stop()")
		return
	}
	entry, aggregator, status := e.resolveStartedNodeAggregator(clusterName, managed)
	switch status {
	case nodeStartReleased:
		e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster": clusterName,
		}).Debug("NodeMetricsEnricher: waitForStart woke up but entry was released")
		return
	case nodeStartFailed:
		if err := e.aggregatorPool.Release(clusterName); err != nil {
			e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"cluster": clusterName,
				"error":   err.Error(),
			}).Debug("NodeMetricsEnricher: pool.Release failed in waitForStart cleanup")
		}
		e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster": clusterName,
		}).Warn("NodeMetricsEnricher: slow path — aggregator start failed")
		return
	}
	e.registerCallbacks(clusterName, aggregator)
	entry.enrichmentReady.Store(true)
	allMetrics := aggregator.GetAllMetrics()
	if len(allMetrics) > 0 {
		entry.pendingMu.Lock()
		for nodeName := range allMetrics {
			entry.pendingNodes[nodeName] = struct{}{}
		}
		e.resetDebounceTimer(entry, clusterName)
		entry.pendingMu.Unlock()
	}

	e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"cluster":   clusterName,
		"nodeCount": len(allMetrics),
	}).Info("NodeMetricsEnricher: slow path — activated with initial nodes")
}

type nodeStartStatus uint8

const (
	nodeStartReady nodeStartStatus = iota
	nodeStartReleased
	nodeStartFailed
)

func (e *NodeMetricsEnricher) resolveStartedNodeAggregator(
	clusterName string,
	managed *metrics.ManagedAggregator,
) (*nodeMetricsClusterEntry, *metrics.MetricsAggregator, nodeStartStatus) {
	e.mu.Lock()
	defer e.mu.Unlock()
	entry, exists := e.clusters[clusterName]
	if !exists || entry.aggregator != managed {
		return nil, nil, nodeStartReleased
	}
	aggregator := managed.GetAggregator()
	if !aggregator.IsStarted() {
		delete(e.clusters, clusterName)
		return nil, nil, nodeStartFailed
	}
	return entry, aggregator, nodeStartReady
}

// Release decrements refCount, cleans up on zero.
func (e *NodeMetricsEnricher) Release(clusterName string) {
	entry, status := e.releaseNodeMetricsEntry(clusterName)
	switch status {
	case nodeReleaseMissing, nodeReleaseRetained:
		return
	case nodeReleaseInvalid:
		e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster":  clusterName,
			"refCount": entry.refCount,
		}).Warn("NodeMetricsEnricher: Release called with refCount <= 0")
		return
	}
	e.cleanupNodeMetricsEntry(clusterName, entry)
}

type nodeReleaseStatus uint8

const (
	nodeReleaseRemoved nodeReleaseStatus = iota
	nodeReleaseMissing
	nodeReleaseInvalid
	nodeReleaseRetained
)

func (e *NodeMetricsEnricher) releaseNodeMetricsEntry(
	clusterName string,
) (*nodeMetricsClusterEntry, nodeReleaseStatus) {
	e.mu.Lock()
	defer e.mu.Unlock()
	entry, exists := e.clusters[clusterName]
	if !exists {
		return nil, nodeReleaseMissing
	}
	if entry.refCount <= 0 {
		return entry, nodeReleaseInvalid
	}
	entry.refCount--
	if entry.refCount > 0 {
		return entry, nodeReleaseRetained
	}
	delete(e.clusters, clusterName)
	return entry, nodeReleaseRemoved
}

func (e *NodeMetricsEnricher) cleanupNodeMetricsEntry(
	clusterName string,
	entry *nodeMetricsClusterEntry,
) {
	if entry.aggregator != nil {
		entry.aggregator.GetAggregator().ClearCallbacks()
	}
	entry.pendingMu.Lock()
	if entry.debounceTimer != nil {
		entry.debounceTimer.Stop()
		entry.debounceTimer = nil
	}
	entry.pendingMu.Unlock()
	if entry.aggregator != nil {
		if err := e.aggregatorPool.Release(clusterName); err != nil {
			e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"cluster": clusterName,
				"error":   err.Error(),
			}).Debug("NodeMetricsEnricher: aggregatorPool.Release failed in cleanup")
		}
	}
	e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"cluster": clusterName,
	}).Info("NodeMetricsEnricher: released")
}

// registerCallbacks registers MetricsAggregator callbacks with closure wrapping for clusterName.
func (e *NodeMetricsEnricher) registerCallbacks(clusterName string, aggregator *metrics.MetricsAggregator) {
	aggregator.SetOnNodeMetricsChanged(func(nodeName string) {
		e.onNodeMetricsChangedCallback(clusterName, nodeName)
	})
	aggregator.SetOnMetricsError(func(err error) {
		e.onMetricsErrorCallback(clusterName, err)
	})
	aggregator.SetOnMetricsRecovery(func() {
		e.onMetricsRecoveryCallback(clusterName)
	})
}

// ============================================================================
// GLOBAL BATCH DEBOUNCE
// ============================================================================

// onNodeMetricsChangedCallback is the internal callback registered on MetricsAggregator.
// Called from broadcastUpdate goroutine. Adds node to pending set with debounce.
// Lock ordering: e.mu → pendingMu → release e.mu → release pendingMu (escalation).
func (e *NodeMetricsEnricher) onNodeMetricsChangedCallback(clusterName, nodeName string) {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	if !exists || !entry.enrichmentReady.Load() {
		e.mu.Unlock()
		return // not ready or released
	}
	entry.pendingMu.Lock()
	e.mu.Unlock() // release AFTER pendingMu acquired — entry pinned
	entry.pendingNodes[nodeName] = struct{}{}
	e.resetDebounceTimer(entry, clusterName)
	entry.pendingMu.Unlock()
}

// resetDebounceTimer resets or creates debounce timer. MUST be called under entry.pendingMu.Lock.
func (e *NodeMetricsEnricher) resetDebounceTimer(entry *nodeMetricsClusterEntry, clusterName string) {
	if entry.debounceTimer != nil {
		entry.debounceTimer.Reset(e.debounceDelay)
		return
	}
	entry.debounceTimer = time.AfterFunc(e.debounceDelay, func() {
		e.drainPendingNodes(clusterName)
	})
}

// drainPendingNodes fires when debounce timer expires. Drains pending nodes and calls onChange.
// Lock ordering: e.mu → pendingMu → release e.mu → release pendingMu (escalation).
func (e *NodeMetricsEnricher) drainPendingNodes(clusterName string) {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	if !exists {
		e.mu.Unlock()
		return
	}
	entry.pendingMu.Lock()
	e.mu.Unlock() // release AFTER pendingMu acquired — entry pinned

	// Atomic drain: swap pendingNodes with empty set
	pending := entry.pendingNodes
	entry.pendingNodes = make(map[string]struct{}, len(pending))
	entry.debounceTimer = nil
	entry.pendingMu.Unlock()

	if len(pending) == 0 {
		return
	}

	// Convert to slice
	nodeNames := make([]string, 0, len(pending))
	for name := range pending {
		nodeNames = append(nodeNames, name)
	}

	// Notify SM
	if e.onChange != nil {
		e.onChange(clusterName, nodeNames)
	}
}

// ============================================================================
// PULL-MODE: GetMetrics + IsReady
// ============================================================================

// GetMetrics returns aggregated metrics for a node as map[string]any for structured_data.
// Returns nil if enricher not ready, degraded, or node not in aggregator cache.
// Grabs aggregator ref under e.mu, calls GetMetricsForNode outside lock (hot path).
func (e *NodeMetricsEnricher) GetMetrics(clusterName, nodeName string) map[string]any {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	if !exists || !entry.enrichmentReady.Load() || entry.metricsDegraded.Load() {
		e.mu.Unlock()
		return nil
	}
	agg := entry.aggregator.GetAggregator() // grab ref under lock
	e.mu.Unlock()

	m, ok := agg.GetMetricsForNode(nodeName)
	if !ok {
		return nil
	}

	out := map[string]any{
		// 12 flat keys — backward-compat contract, DERIVED from the ResourceList maps.
		"cpu_requests":       m.Requests.Cpu().String(),
		"memory_requests":    m.Requests.Memory().String(),
		"cpu_limits":         m.Limits.Cpu().String(),
		"memory_limits":      m.Limits.Memory().String(),
		"cpu_usage":          m.CPUUsageTotal.String(),
		"memory_usage":       m.MemoryUsageTotal.String(),
		"cpu_capacity":       m.CPUCapacity.String(),
		"memory_capacity":    m.MemoryCapacity.String(),
		"cpu_allocatable":    m.Allocatable.Cpu().String(),
		"memory_allocatable": m.Allocatable.Memory().String(),
		"pods_capacity":      m.PodsCapacity,
		"pod_count":          m.PodCountCurrent,
		// Nested generic maps — every resource type (cpu, memory, ephemeral-storage,
		// hugepages-*, GPU, custom). Omitted (nil) when the map is empty.
		"requests":    resourceListToStringMap(m.Requests),
		"limits":      resourceListToStringMap(m.Limits),
		"allocatable": resourceListToStringMap(m.Allocatable),
	}

	// node-level usage (metrics-server NodeMetrics.Usage = `kubectl top nodes`) —
	// ADDITIVE, distinct from the pod-summed cpu_usage/memory_usage above. Emitted only
	// when a node-level sample exists this recalc; absence ≠ zero, so keys are omitted
	// (frontend degrades to pods%-only).
	if m.HasNodeUsage {
		out["cpu_usage_node"] = m.CPUUsageNode.String()
		out["memory_usage_node"] = m.MemoryUsageNode.String()
	}

	return out
}

// resourceListToStringMap renders a ResourceList as a nested string-valued map for
// structured_data.metrics (nested requests/limits/allocatable).
//
// The Go type MUST be map[string]any (NOT map[string]string): the table-only node
// enrichment path serializes structured_data via a RAW structpb.NewStruct(structuredData)
// (serializeStructuredData in manager_streaming.go) with NO sanitizer on that branch, and structpb.NewValue only
// recurses into map[string]any (v1.36.9 struct.pb.go). A map[string]string value hits the
// NewValue default → "invalid type: map[string]string" → NewStruct returns an error and the
// WHOLE structured_data (including the 12 backward-compat flat keys) is dropped for that
// node update on the native gRPC path. map[string]any (string leaves) is the universal
// convention already used for _scout_metrics / objectToMap / every other enricher.
// Returns nil for an empty list (serializes to an empty struct {} on the native path, null
// on the JSON path — both harmless).
func resourceListToStringMap(rl corev1.ResourceList) map[string]any {
	if len(rl) == 0 {
		return nil
	}
	out := make(map[string]any, len(rl))
	for name, qty := range rl {
		out[string(name)] = qty.String()
	}
	return out
}

// IsReady returns whether enrichment is available for the cluster.
func (e *NodeMetricsEnricher) IsReady(clusterName string) bool {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	e.mu.Unlock()

	if !exists {
		return false
	}
	return entry.enrichmentReady.Load()
}

// ============================================================================
// ERROR / RECOVERY CALLBACKS
// ============================================================================

// onMetricsErrorCallback handles MetricsAggregator error notification.
// Sets metricsDegraded under e.mu, calls onDegradation callback outside lock.
func (e *NodeMetricsEnricher) onMetricsErrorCallback(clusterName string, err error) {
	e.mu.Lock()
	entry, exists := e.clusters[clusterName]
	if !exists || !entry.enrichmentReady.Load() {
		e.mu.Unlock()
		return
	}
	entry.metricsDegraded.Store(true)
	e.mu.Unlock()

	// Callback outside lock (may call back into SM)
	if e.onDegradation != nil {
		e.onDegradation(clusterName, true)
	}

	e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"cluster": clusterName,
		"error":   err.Error(),
	}).Warn("NodeMetricsEnricher: metrics degraded")
}

// onMetricsRecoveryCallback handles MetricsAggregator recovery notification.
// Lock ordering: e.mu → release e.mu → [onDegradation callback] → pendingMu → release pendingMu (sequential).
// Callback safely outside both locks. Race window between e.mu unlock and pendingMu lock is benign.
func (e *NodeMetricsEnricher) onMetricsRecoveryCallback(clusterName string) {
	entry, aggregator := e.recoverNodeMetricsEntry(clusterName)
	if entry == nil {
		return
	}
	if e.onDegradation != nil {
		e.onDegradation(clusterName, false)
	}
	allMetrics := aggregator.GetAllMetrics()
	e.queueRecoveredNodeMetrics(entry, clusterName, allMetrics)
	e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"cluster": clusterName, "nodeCount": len(allMetrics),
	}).Info("NodeMetricsEnricher: metrics recovered, burst queued")
}

func (e *NodeMetricsEnricher) recoverNodeMetricsEntry(
	clusterName string,
) (*nodeMetricsClusterEntry, *metrics.MetricsAggregator) {
	e.mu.Lock()
	defer e.mu.Unlock()
	entry, exists := e.clusters[clusterName]
	if !exists || !entry.enrichmentReady.Load() {
		return nil, nil
	}
	entry.metricsDegraded.Store(false)
	return entry, entry.aggregator.GetAggregator()
}

func (e *NodeMetricsEnricher) queueRecoveredNodeMetrics(
	entry *nodeMetricsClusterEntry,
	clusterName string,
	allMetrics map[string]*metrics.AggregatedNodeMetrics,
) {
	if len(allMetrics) == 0 {
		return
	}
	entry.pendingMu.Lock()
	defer entry.pendingMu.Unlock()
	for nodeName := range allMetrics {
		entry.pendingNodes[nodeName] = struct{}{}
	}
	e.resetDebounceTimer(entry, clusterName)
}
