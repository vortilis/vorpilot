// Package metrics - workload_aggregator_lifecycle.go
//
// Start/Stop/OnInvalidation lifecycle for WorkloadMetricsAggregator. The source
// lifecycle is shared with NamespaceMetricsAggregator (aggregator_lifecycle_helpers.go);
// Stop removes the handler with started already false, then stops the debounce timer.
//
// Shared infrastructure:
// - Pods source: acquirePodSource (cluster-wide, or a namespace set on a limited Desktop)
// - Poller: MetricsPollerPool.Acquire(cluster)
//
// Zero extra K8s API connections (no ReplicaSet informer).
package metrics

import (
	"context"
	"fmt"
	"time"

	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Start acquires shared infrastructure, registers handlers, and begins aggregation.
//
// Steps (startPodAggregator):
//  1. Mark started — the replay of the cache to the new handler fills the
//     workload index and schedules the spec
//  2. Acquire the pods source via InformerPool (refcount++)
//  3. Register workload-specific event handlers via AddEventHandlerWithRegistration
//  4. Wait for the cache sync
//  5. Check metrics.k8s.io API availability, start the poller (if available)
//  6. Start health check loop (always)
//  7. Transition to RUNNING
//
// Thread-safe: can only be called once.
func (a *WorkloadMetricsAggregator) Start(ctx context.Context) error {
	return startPodAggregator(ctx, a)
}

func (a *WorkloadMetricsAggregator) lifecycleConfig() podAggregatorLifecycleConfig {
	return podAggregatorLifecycleConfig{
		clusterName:          a.config.ClusterName,
		metricsServerEnabled: a.config.EnableMetricsServer,
		clusterManager:       a.clusterManager,
		informerPool:         a.informerPool,
		limitedSource:        a.config.LimitedSource,
		logger:               a.logger,
		logType:              logpkg.LogTypeKubernetes,
		alreadyStartedError:  "workload aggregator already started",
		startingMessage:      "Starting WorkloadMetricsAggregator",
		successMessage:       "WorkloadMetricsAggregator started successfully",
	}
}

func (a *WorkloadMetricsAggregator) podSources() *podAggregatorSources { return a.sources }

func (a *WorkloadMetricsAggregator) newPodHandler() informer.EventHandler {
	return &workloadPodEventHandler{aggregator: a}
}

// reconcileSource gives the aggregator a current pods source when it lost it
// (reconcilePodAggregator); spec and index are then rebuilt from its cache.
func (a *WorkloadMetricsAggregator) reconcileSource() { reconcilePodAggregator(a) }

// clusterInvalidated is the informer pool's invalidation hook.
func (a *WorkloadMetricsAggregator) clusterInvalidated() {
	clusterInvalidatedHook(a.sources.lifecycle, a.reconcileSource)
}

func (a *WorkloadMetricsAggregator) rebuildSpec() { a.recalculateAllWorkloadsOptimized() }

func (a *WorkloadMetricsAggregator) notifyRecovery() {
	if pollerInError(a.sources.lifecycle, &a.pollerEntry) {
		return
	}
	a.subMutex.RLock()
	onRecovery := a.onMetricsRecovery
	a.subMutex.RUnlock()
	if onRecovery != nil {
		onRecovery()
	}
}

func (a *WorkloadMetricsAggregator) setMetricsAvailability(available bool) {
	a.metricsServerMutex.Lock()
	a.metricsServerAvailable = available
	a.metricsServerMutex.Unlock()
}

// Stop deregisters handlers, releases resources, and clears caches.
//
// The handler is removed with started already false: an event still in flight
// returns at its guard, and the debounce timer is stopped after that, so no
// flush runs on a torn-down aggregator.
//
// Thread-safe: idempotent — can be called multiple times, and during Start.
func (a *WorkloadMetricsAggregator) Stop() error {
	// 1–5. STOPPING, not started, health check and poller stopped, handler
	// removed and source released — under the lifecycle lock.
	if !stopPodAggregatorSources(a) {
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": a.config.ClusterName,
		}).Debug("Workload aggregator already stopped")
		return nil
	}

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
		"state":   a.GetState().String(),
	}).Info("Stopping WorkloadMetricsAggregator")

	// 6. Stop debounce timer
	a.debounceMutex.Lock()
	if a.workloadDebounceTimer != nil {
		a.workloadDebounceTimer.Stop()
		a.workloadDebounceTimer = nil
	}
	a.pendingWorkloads = make(map[string]struct{})
	a.debounceMutex.Unlock()

	// 7. Clear all caches (4 caches)
	a.specMutex.Lock()
	a.workloadSpecCache = make(map[string]*WorkloadSpecMetrics)
	a.specMutex.Unlock()

	a.usageMutex.Lock()
	a.workloadUsageCache = make(map[string]*WorkloadUsageMetrics)
	a.usageMutex.Unlock()

	a.indexMutex.Lock()
	a.podWorkloadIndex = make(map[string]string)
	a.indexMutex.Unlock()

	a.podMetricsMutex.Lock()
	a.podMetricsCache = make(map[string]*metricsv1beta1.PodMetrics)
	a.podMetricsMutex.Unlock()

	// 8. Cancel context
	a.cancel()

	// 9. Transition to STOPPED
	a.setState(AggregatorStateStopped)

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
		"state":   a.GetState().String(),
	}).Info("WorkloadMetricsAggregator stopped")

	return nil
}

// OnInvalidation handles cluster invalidation (token rotation, config change).
//
// METADATA (soft): INVALIDATING, handler removed, source released, error
// callback; the informer pool's invalidation hook then reconciles the source.
// CONFIGURATION (hard): the same hook finds the source stale and reconciles.
func (a *WorkloadMetricsAggregator) OnInvalidation(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
	handleAggregatorInvalidation(
		changeType, reason, a.config.ClusterName, logpkg.LogTypeKubernetes, a.logger,
		func() (bool, bool) { return invalidatePodAggregator(a) },
		nil,
		func() func(error) {
			a.subMutex.RLock()
			defer a.subMutex.RUnlock()
			onError := a.onMetricsError
			return onError
		},
		"Soft invalidation (METADATA) - informers released, waiting for the source reconcile",
	)
}

// ============================================================================
// INTERNAL: Poller management
// ============================================================================

// startMetricsPoller acquires PollerEntry and registers callbacks.
func (a *WorkloadMetricsAggregator) startMetricsPoller(_ context.Context) error {
	if !a.config.EnableMetricsServer {
		return nil
	}

	a.cleanupPollerResources()

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
	}).Info("Starting metrics poller via PollerPool")

	pollerConfig := DefaultPollerConfig(a.config.ClusterName)
	entry, err := a.pollerPool.Acquire(
		a.config.ClusterName,
		a.clusterManager,
		pollerConfig,
	)
	if err != nil {
		return fmt.Errorf("failed to acquire poller entry: %w", err)
	}
	a.pollerEntry = entry

	a.pollerCallbackID = entry.RegisterCallback(a.onMetricsUpdate)
	a.errorCallbackID = entry.RegisterErrorCallback(a.onPollerError)
	a.recoveryCallbackID = entry.RegisterRecoveryCallback(a.onPollerRecovery)

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":            a.config.ClusterName,
		"callbackID":         a.pollerCallbackID,
		"errorCallbackID":    a.errorCallbackID,
		"recoveryCallbackID": a.recoveryCallbackID,
	}).Info("Registered poller callbacks")

	if err := entry.CreatePoller(); err != nil {
		return fmt.Errorf("failed to create poller: %w", err)
	}

	a.metricsServerMutex.Lock()
	a.metricsServerAvailable = true
	a.metricsServerMutex.Unlock()

	return nil
}

// cleanupPollerResources unregisters callbacks and releases PollerEntry.
func (a *WorkloadMetricsAggregator) cleanupPollerResources() {
	if a.pollerEntry == nil {
		return
	}

	if a.pollerCallbackID != "" {
		a.pollerEntry.UnregisterCallback(a.pollerCallbackID)
		a.pollerCallbackID = ""
	}
	if a.errorCallbackID != "" {
		a.pollerEntry.UnregisterErrorCallback(a.errorCallbackID)
		a.errorCallbackID = ""
	}
	if a.recoveryCallbackID != "" {
		a.pollerEntry.UnregisterRecoveryCallback(a.recoveryCallbackID)
		a.recoveryCallbackID = ""
	}

	a.pollerPool.Release(a.config.ClusterName)
	a.pollerEntry = nil

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
	}).Debug("Cleaned up poller resources")
}

// ============================================================================
// INTERNAL: Health check loop
// ============================================================================

// startHealthCheckLoop starts a goroutine that periodically checks metrics-server availability.
func (a *WorkloadMetricsAggregator) startHealthCheckLoop() {
	go func() {
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":  a.config.ClusterName,
			"interval": a.healthCheckInterval.String(),
		}).Info("Starting workload metrics health check loop")

		ticker := time.NewTicker(a.healthCheckInterval)
		defer ticker.Stop()

		for {
			select {
			case <-a.healthCheckStop:
				return
			case <-a.ctx.Done():
				return
			case <-ticker.C:
				// Skip the metrics-server restore probe while this cluster is
				// paused. The loop SURVIVES (continue).
				// Consult the cluster manager directly (the aggregator holds it). nil-safe.
				if a.clusterManager != nil && a.clusterManager.IsBackgroundPaused(a.config.ClusterName) {
					continue
				}
				// The source reconcile's retry: a failed re-acquire, an
				// invalidation no hook reported, a sync that outlasted the
				// reconcile's wait.
				a.reconcileSource()
				finishPodAggregatorReconcile(a)
				a.metricsServerMutex.RLock()
				available := a.metricsServerAvailable
				a.metricsServerMutex.RUnlock()

				if !available {
					a.tryRestoreMetricsServer()
				}
			}
		}
	}()
}

// stopHealthCheck stops the health check goroutine.
func (a *WorkloadMetricsAggregator) stopHealthCheck() {
	select {
	case <-a.healthCheckStop:
		// Already closed
	default:
		close(a.healthCheckStop)
	}
}

// tryRestoreMetricsServer checks metrics API and starts poller if available.
func (a *WorkloadMetricsAggregator) tryRestoreMetricsServer() {
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	restorePodAggregatorPoller(ctx, a)
}
