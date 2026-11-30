// Package subscription - namespace_metrics_enricher.go
//
// NamespaceMetricsEnricher enriches WatchResources("namespaces") subscriptions
// with aggregated pod metrics (counts, requests, usage) and ResourceQuota data.
//
// Thin bridge: reads from NamespaceMetricsAggregator caches via public API.
// ResourceQuota data read from own informer (one per cluster).
//
// Lifecycle: Acquire/Release per cluster with ref counting.
// Push model: OnNamespaceMetricsChanged callback → global batch debounce → synthetic MODIFIED.
// Pull model: GetMetrics() → aggregator.GetMetricsForNamespace() + quota from informer.
//
// When Scout's own credential is limited the quota source is a NamespaceSetInformer
// over the namespaces where Scout's identity may read ResourceQuotas; either
// way the entry keeps the one-shot release of exactly the source it took.
//
// Files:
// - namespace_metrics_enricher.go: Struct, Acquire/Release lifecycle, quota handler
// - namespace_metrics_enricher_metrics.go: GetMetrics, debounce, error/recovery callbacks
package subscription

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/cache"
	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

var resourceQuotasGVR = schema.GroupVersionResource{Version: "v1", Resource: "resourcequotas"}

// NamespaceMetricsEnricher enriches WatchResources("namespaces") with aggregated metrics.
// Thin bridge to NamespaceMetricsAggregator — reads from aggregator caches via public API.
// ResourceQuota data read from own informer (one per cluster).
type NamespaceMetricsEnricher struct {
	namespaceAggregatorPool *metrics.NamespaceMetricsAggregatorPool
	informerPool            *informer.InformerPool
	accessRegistry          *access.Registry // of Scout's own credential, or nil; set once at wiring
	logger                  *logpkg.Logger
	ctx                     context.Context    // for cancelling waitForStart goroutines on Stop()
	cancel                  context.CancelFunc // called by Stop()

	// Per-cluster state
	mu       sync.Mutex
	clusters map[string]*namespaceMetricsClusterEntry

	// Callbacks to SM (wired via setters after SM creation)
	onChange      func(clusterName string, pendingNamespaces []string) // push model: metrics changed
	onDegradation func(clusterName string, isDegraded bool)            // degradation/restoration

	// Configuration
	debounceDelay  time.Duration // default 500ms, set from config
	acquireTimeout time.Duration // default 5s, set from config
}

// namespaceMetricsClusterEntry holds per-cluster enricher state.
type namespaceMetricsClusterEntry struct {
	aggregator               *metrics.ManagedNamespaceAggregator
	quotaInformer            informer.Source
	quotaRelease             func() // one-shot release of exactly quotaInformer
	quotaHandlerRegistration cache.ResourceEventHandlerRegistration
	refCount                 int32
	enrichmentReady          atomic.Bool // false until aggregator fully started
	metricsDegraded          atomic.Bool // true when aggregator reports error

	// Global batch debounce
	pendingMu         sync.Mutex
	pendingNamespaces map[string]struct{}
	debounceTimer     *time.Timer
}

// NewNamespaceMetricsEnricher creates a new NamespaceMetricsEnricher.
// ctx is used to cancel background goroutines (waitForStart) on Stop().
// namespaceAggregatorPool may be nil — in that case, Acquire will always skip silently.
func NewNamespaceMetricsEnricher(
	ctx context.Context,
	namespaceAggregatorPool *metrics.NamespaceMetricsAggregatorPool,
	informerPool *informer.InformerPool,
	logger *logpkg.Logger,
) *NamespaceMetricsEnricher {
	ctx, cancel := context.WithCancel(ctx)
	return &NamespaceMetricsEnricher{
		ctx:                     ctx,
		cancel:                  cancel,
		namespaceAggregatorPool: namespaceAggregatorPool,
		informerPool:            informerPool,
		logger:                  logger,
		clusters:                make(map[string]*namespaceMetricsClusterEntry),
		debounceDelay:           500 * time.Millisecond, // safety fallback
		acquireTimeout:          5 * time.Second,        // safety fallback
	}
}

// Stop cancels all background goroutines (waitForStart).
// Called from SM.Stop() after all Unsubscribe/Release completed.
func (e *NamespaceMetricsEnricher) Stop() {
	e.cancel()
	e.logger.TypedInfo(logpkg.LogTypeSubscription, "NamespaceMetricsEnricher: stopped")
}

// ============================================================================
// SETTERS (called once at SM initialization, not thread-safe by design)
// ============================================================================

// SetOnChange sets the callback invoked when namespace metrics change (debounced batch).
func (e *NamespaceMetricsEnricher) SetOnChange(fn func(clusterName string, pendingNamespaces []string)) {
	e.onChange = fn
}

// SetOnDegradation sets the callback for metrics degradation/restoration.
func (e *NamespaceMetricsEnricher) SetOnDegradation(fn func(clusterName string, isDegraded bool)) {
	e.onDegradation = fn
}

// SetDebounceDelay sets the global batch debounce delay.
func (e *NamespaceMetricsEnricher) SetDebounceDelay(d time.Duration) {
	e.debounceDelay = d
}

// SetAcquireTimeout sets the hybrid Acquire blocking timeout.
func (e *NamespaceMetricsEnricher) SetAcquireTimeout(d time.Duration) {
	e.acquireTimeout = d
}

// SetAccessRegistry wires the access registry of Scout's own credential.
func (e *NamespaceMetricsEnricher) SetAccessRegistry(registry *access.Registry) {
	e.accessRegistry = registry
}

// acquireQuotaSource takes the ResourceQuota source and the one-shot release of
// exactly it: the limited namespace set when Scout's identity may not list
// quotas cluster-wide, else the cluster-wide informer.
func (e *NamespaceMetricsEnricher) acquireQuotaSource(ctx context.Context, clusterName string) (informer.Source, func(), error) {
	source, release, ok, err := e.accessRegistry.LimitedSource(ctx, e.informerPool, clusterName, "resourcequotas", resourceQuotasGVR)
	if ok {
		if err != nil {
			return nil, nil, err
		}
		return source, sync.OnceFunc(release), nil
	}
	quotaInformer, err := e.informerPool.GetOrCreate(ctx, clusterName, "resourcequotas", "")
	if err != nil {
		return nil, nil, err
	}
	return quotaInformer, sync.OnceFunc(func() {
		if releaseErr := e.informerPool.ReleaseInformer(quotaInformer); releaseErr != nil {
			e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"cluster": clusterName,
				"error":   releaseErr.Error(),
			}).Debug("NamespaceMetricsEnricher: quota informer release failed")
		}
	}), nil
}

// ============================================================================
// ACQUIRE / RELEASE LIFECYCLE
// ============================================================================

// Acquire connects to NamespaceMetricsAggregatorPool and ResourceQuota informer for the cluster.
// Uses two-phase insertion: pool acquire outside lock, map insert only on success.
// The ctx parameter is the caller's context (SM passes sm.ctx).
func (e *NamespaceMetricsEnricher) Acquire(ctx context.Context, clusterName string) error {
	if e.namespaceAggregatorPool == nil {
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

	// Step 1a: Pool acquire (outside lock — may block up to acquireTimeout)
	acquireCtx, acquireCancel := metricsAcquireContext(ctx, e.acquireTimeout)
	defer acquireCancel()

	managed, err := e.namespaceAggregatorPool.GetOrCreateWithContext(acquireCtx, clusterName)

	// Handle fatal error (not ErrStartInProgress)
	if err != nil && err != metrics.ErrNamespaceAggregatorStartInProgress {
		return err // no entry in map — nothing to clean up
	}

	// Step 1b: Acquire the ResourceQuota source (cluster-wide, or the limited set)
	quotaInformer, quotaRelease, quotaErr := e.acquireQuotaSource(ctx, clusterName)
	if quotaErr != nil {
		// Release aggregator pool reference since we can't complete Acquire
		if releaseErr := e.namespaceAggregatorPool.Release(clusterName); releaseErr != nil {
			e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"cluster": clusterName,
				"error":   releaseErr.Error(),
			}).Debug("NamespaceMetricsEnricher: pool.Release failed after quota informer error")
		}
		return quotaErr
	}

	// Step 2: Re-lock and insert (only on success/slow-path)
	e.mu.Lock()
	// Re-check: concurrent Acquire may have won the race
	if existing, exists := e.clusters[clusterName]; exists {
		existing.refCount++
		e.mu.Unlock()
		// Release our pool references (concurrent Acquire already acquired)
		if releaseErr := e.namespaceAggregatorPool.Release(clusterName); releaseErr != nil {
			e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"cluster": clusterName,
				"error":   releaseErr.Error(),
			}).Debug("NamespaceMetricsEnricher: pool.Release failed in concurrent race loser")
		}
		quotaRelease()
		return nil
	}

	// Create fully-initialized entry and insert
	entry := &namespaceMetricsClusterEntry{
		aggregator:        managed,
		quotaInformer:     quotaInformer,
		quotaRelease:      quotaRelease,
		refCount:          1,
		pendingNamespaces: make(map[string]struct{}),
	}
	e.clusters[clusterName] = entry
	e.mu.Unlock()

	if err == metrics.ErrNamespaceAggregatorStartInProgress {
		// Slow path: aggregator still starting
		e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster": clusterName,
		}).Info("NamespaceMetricsEnricher: slow path — aggregator still starting, deferred activation")

		go e.waitForStart(clusterName, managed, quotaInformer)
		return nil
	}

	// Fast path: aggregator already started — register callbacks and quota handler
	entry.enrichmentReady.Store(true)
	e.registerCallbacks(clusterName, managed.GetAggregator())
	e.registerQuotaHandler(clusterName, entry, quotaInformer)

	e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"cluster": clusterName,
	}).Info("NamespaceMetricsEnricher: fast path — acquired and ready")

	return nil
}

// waitForStart runs in background goroutine for slow path.
// Waits for aggregator Start() to complete OR enricher Stop() (context cancellation).
// Guard + IsStarted check merged under one lock to eliminate race with concurrent Release.
func (e *NamespaceMetricsEnricher) waitForStart(
	clusterName string,
	managed *metrics.ManagedNamespaceAggregator,
	quotaInformer informer.Source,
) {
	// Wait for Start() completion OR enricher Stop()
	select {
	case <-managed.StartDone():
		// Start completed — proceed to guard + activation
	case <-e.ctx.Done():
		// Enricher stopped — exit WITHOUT pool Release
		e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster": clusterName,
		}).Debug("NamespaceMetricsEnricher: waitForStart cancelled by Stop()")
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
		}).Debug("NamespaceMetricsEnricher: waitForStart woke up but entry was released")
		return
	}

	// Check if Start actually succeeded (under same lock — no race with Release)
	agg := managed.GetAggregator()
	if !agg.IsStarted() {
		delete(e.clusters, clusterName)
		e.mu.Unlock()
		// WE are cleaning up (not Release) — pool releases ARE needed
		if releaseErr := e.namespaceAggregatorPool.Release(clusterName); releaseErr != nil {
			e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"cluster": clusterName,
				"error":   releaseErr.Error(),
			}).Debug("NamespaceMetricsEnricher: pool.Release failed in waitForStart cleanup")
		}
		entry.quotaRelease()
		e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster": clusterName,
		}).Warn("NamespaceMetricsEnricher: slow path — aggregator start failed")
		return
	}
	e.mu.Unlock()

	// Start succeeded — register callbacks + quota handler, mark ready
	e.registerCallbacks(clusterName, agg)
	e.registerQuotaHandler(clusterName, entry, quotaInformer)
	entry.enrichmentReady.Store(true)

	// Add ALL namespaces from GetAllNamespaceMetrics to pending (burst for initial enrichment)
	allMetrics := agg.GetAllNamespaceMetrics()
	if len(allMetrics) > 0 {
		entry.pendingMu.Lock()
		for ns := range allMetrics {
			entry.pendingNamespaces[ns] = struct{}{}
		}
		e.resetDebounceTimer(entry, clusterName)
		entry.pendingMu.Unlock()
	}

	e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"cluster":        clusterName,
		"namespaceCount": len(allMetrics),
	}).Info("NamespaceMetricsEnricher: slow path — activated with initial namespaces")
}

// Release decrements refCount, cleans up on zero.
func (e *NamespaceMetricsEnricher) Release(clusterName string) {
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
		}).Warn("NamespaceMetricsEnricher: Release called with refCount <= 0")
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

	// Remove quota event handler
	if entry.quotaInformer != nil && entry.quotaHandlerRegistration != nil {
		if err := entry.quotaInformer.RemoveEventHandler(entry.quotaHandlerRegistration); err != nil {
			e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"cluster": clusterName,
				"error":   err.Error(),
			}).Debug("NamespaceMetricsEnricher: RemoveEventHandler failed for quota informer")
		}
	}

	// Cancel pending debounce timer
	entry.pendingMu.Lock()
	if entry.debounceTimer != nil {
		entry.debounceTimer.Stop()
		entry.debounceTimer = nil
	}
	entry.pendingMu.Unlock()

	// Release exactly the ResourceQuota source this entry took
	if entry.quotaRelease != nil {
		entry.quotaRelease()
	}

	// Release aggregator pool reference
	if entry.aggregator != nil {
		if err := e.namespaceAggregatorPool.Release(clusterName); err != nil {
			e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
				"cluster": clusterName,
				"error":   err.Error(),
			}).Debug("NamespaceMetricsEnricher: pool.Release failed in cleanup")
		}
	}

	e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
		"cluster": clusterName,
	}).Info("NamespaceMetricsEnricher: released")
}

// ============================================================================
// CALLBACK REGISTRATION
// ============================================================================

// registerCallbacks registers NamespaceMetricsAggregator callbacks with closure wrapping.
func (e *NamespaceMetricsEnricher) registerCallbacks(clusterName string, aggregator *metrics.NamespaceMetricsAggregator) {
	aggregator.SetOnNamespaceMetricsChanged(func(namespace string) {
		e.onNamespaceMetricsChangedCallback(clusterName, namespace)
	})
	aggregator.SetOnMetricsError(func(err error) {
		e.onMetricsErrorCallback(clusterName, err)
	})
	aggregator.SetOnMetricsRecovery(func() {
		e.onMetricsRecoveryCallback(clusterName)
	})
}

// registerQuotaHandler registers a ResourceQuota event handler on the quota informer.
// Quota changes trigger scheduleNamespaceReenrich via the enricher's debounce timer.
func (e *NamespaceMetricsEnricher) registerQuotaHandler(
	clusterName string,
	entry *namespaceMetricsClusterEntry,
	quotaInformer informer.Source,
) {
	handler := &quotaEventHandler{enricher: e, clusterName: clusterName}
	registration, err := quotaInformer.AddEventHandlerWithRegistration(handler)
	if err != nil {
		e.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"cluster": clusterName,
			"error":   err.Error(),
		}).Warn("NamespaceMetricsEnricher: failed to register quota event handler")
		return
	}
	entry.quotaHandlerRegistration = registration
}

// ============================================================================
// QUOTA EVENT HANDLER
// ============================================================================

// quotaEventHandler handles ResourceQuota informer events.
// Extracts namespace from quota metadata and schedules namespace re-enrichment.
type quotaEventHandler struct {
	enricher    *NamespaceMetricsEnricher
	clusterName string
}

// OnAdd handles new ResourceQuota creation.
func (h *quotaEventHandler) OnAdd(obj interface{}) {
	ns := extractNamespaceFromQuota(obj)
	if ns != "" {
		h.enricher.onNamespaceMetricsChangedCallback(h.clusterName, ns)
	}
}

// OnUpdate handles ResourceQuota changes.
func (h *quotaEventHandler) OnUpdate(_, newObj interface{}) {
	ns := extractNamespaceFromQuota(newObj)
	if ns != "" {
		h.enricher.onNamespaceMetricsChangedCallback(h.clusterName, ns)
	}
}

// OnDelete handles ResourceQuota deletion.
func (h *quotaEventHandler) OnDelete(obj interface{}) {
	ns := extractNamespaceFromQuota(obj)
	if ns != "" {
		h.enricher.onNamespaceMetricsChangedCallback(h.clusterName, ns)
	}
}

// extractNamespaceFromQuota extracts the namespace from an unstructured ResourceQuota.
func extractNamespaceFromQuota(obj interface{}) string {
	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return ""
	}
	return u.GetNamespace()
}
