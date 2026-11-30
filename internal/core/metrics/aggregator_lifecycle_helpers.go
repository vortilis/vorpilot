// aggregator_lifecycle_helpers.go shares the pods-source lifecycle of the
// namespace and workload aggregators: Start, Stop, the soft invalidation and
// the source reconcile, under the lifecycle lock of
// aggregator_source.go.
package metrics

import (
	"context"
	"fmt"
	"sync"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/cache"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

type podAggregatorLifecycleConfig struct {
	clusterName          string
	metricsServerEnabled bool
	clusterManager       *kubernetes.ClusterManager
	informerPool         *informer.InformerPool
	limitedSource        LimitedSourceFunc
	logger               *logpkg.Logger
	logType              string
	alreadyStartedError  string
	startingMessage      string
	successMessage       string
}

type podAggregatorLifecycle interface {
	IsStarted() bool
	GetState() AggregatorState
	IsMetricsServerAvailable() bool
	lifecycleConfig() podAggregatorLifecycleConfig
	podSources() *podAggregatorSources
	newPodHandler() informer.EventHandler
	setStarted(bool)
	startMetricsPoller(context.Context) error
	cleanupPollerResources()
	setMetricsAvailability(bool)
	startHealthCheckLoop()
	stopHealthCheck()
	setState(AggregatorState)
	reconcileSource()
	// rebuildSpec is the aggregator's full spec pass over its published source
	// (the one the first poll runs), run by finishReconcile.
	rebuildSpec()
	// notifyRecovery tells the external recovery callback (the enricher).
	notifyRecovery()
}

// podAggregatorSources is a pod aggregator's pods source and handler
// registration, under its lifecycle lock.
type podAggregatorSources struct {
	lifecycle *aggregatorLifecycle
	pods      sourceSlot[informer.Source]
	// registration is the published handler's; under lifecycle.mu.
	registration cache.ResourceEventHandlerRegistration
}

func newPodAggregatorSources() *podAggregatorSources {
	return &podAggregatorSources{lifecycle: newAggregatorLifecycle()}
}

// attachLocked publishes held — before the registration, so a flush running on
// the replay finds it — and registers handler; a failed registration gives the
// source back. Requires lifecycle.mu.
func (s *podAggregatorSources) attachLocked(held *heldSource[informer.Source], handler informer.EventHandler) error {
	s.pods.publish(held)
	registration, err := held.source.AddEventHandlerWithRegistration(handler)
	if err != nil {
		s.pods.unpublishAndRelease()
		return err
	}
	s.registration = registration
	return nil
}

// detachLocked removes the handler and releases the source, each once.
// Requires lifecycle.mu.
func (s *podAggregatorSources) detachLocked() error {
	source, _ := s.pods.get()
	err := removeRegistration(source, s.registration)
	s.registration = nil
	s.pods.unpublishAndRelease()
	return err
}

// LimitedSourceFunc is access.Registry.LimitedSource: on Desktop, a
// NamespaceSetInformer over the namespaces Scout's identity — the kubeconfig
// user — may read, when it may not read the resource cluster-wide (ok=true).
// nil, or ok=false, keeps the cluster-wide informer.
type LimitedSourceFunc func(
	ctx context.Context, pool *informer.InformerPool, clusterID, resourceType string, gvr schema.GroupVersionResource,
) (source informer.Source, release func(), ok bool, err error)

var podsGVR = schema.GroupVersionResource{Version: "v1", Resource: "pods"}

// acquirePodSource returns an aggregator's pods source and the one-shot release
// of exactly it: the limited namespace set when limited applies, else the
// cluster-wide informer read with Scout's identity.
func acquirePodSource(ctx context.Context, pool *informer.InformerPool, clusterName string, limited LimitedSourceFunc) (informer.Source, func(), error) {
	if limited != nil {
		source, release, ok, err := limited(ctx, pool, clusterName, "pods", podsGVR)
		if ok {
			if err != nil {
				return nil, nil, err
			}
			return source, sync.OnceFunc(release), nil
		}
	}
	podInformer, release, err := acquireInformer(ctx, pool, clusterName, "pods")
	if err != nil {
		return nil, nil, err
	}
	return podInformer, release, nil
}

// startPodAggregator: started is set before the handler is registered
// — client-go replays the cache to a new handler, and a replay
// dropped by the started guard left the workload index and every spec empty
// until a pod changed (without metrics-server, for good). The source is taken
// and the sync awaited outside the lifecycle lock; a Stop meanwhile wins, and
// Start gives back only what it has not published (Stop owns the rest).
func startPodAggregator(ctx context.Context, aggregator podAggregatorLifecycle) error {
	config := aggregator.lifecycleConfig()
	sources := aggregator.podSources()
	if aggregator.IsStarted() {
		return fmt.Errorf("%s", config.alreadyStartedError)
	}
	config.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": config.clusterName,
	}).Info(config.startingMessage)

	aggregator.setStarted(true)
	generation := sources.lifecycle.invalidations.Load()
	source, release, err := acquirePodSource(ctx, config.informerPool, config.clusterName, config.limitedSource)
	if err != nil {
		aggregator.setStarted(false)
		return fmt.Errorf("failed to get Pod informer: %w", err)
	}
	sources.lifecycle.mu.Lock()
	if sources.lifecycle.stopping {
		sources.lifecycle.mu.Unlock()
		release()
		aggregator.setStarted(false) // a Stop that came before started was set did nothing
		return errAggregatorStopping
	}
	held := &heldSource[informer.Source]{source: source, release: release, generation: generation}
	if err := sources.attachLocked(held, aggregator.newPodHandler()); err != nil {
		sources.lifecycle.mu.Unlock()
		aggregator.setStarted(false)
		return fmt.Errorf("failed to register event handlers: %w", err)
	}
	sources.lifecycle.mu.Unlock()

	if err := waitSynced(ctx, sources.lifecycle.stopped, source); err != nil {
		sources.lifecycle.mu.Lock()
		if !sources.lifecycle.stopping {
			_ = sources.detachLocked()
			aggregator.setStarted(false)
		}
		sources.lifecycle.mu.Unlock()
		return fmt.Errorf("failed to sync Pod cache: %w", err)
	}

	available := metricsAPIAvailable(ctx, config.metricsServerEnabled, config.clusterManager, config.clusterName, config.logger)
	sources.lifecycle.mu.Lock()
	defer sources.lifecycle.mu.Unlock()
	if sources.lifecycle.stopping {
		return errAggregatorStopping
	}
	startAggregatorPoller(ctx, available, config.clusterName, config.logger, aggregator.startMetricsPoller, aggregator.setMetricsAvailability)
	aggregator.startHealthCheckLoop()
	// An invalidation while Start ran removed the source it published: the
	// reconcile takes the new one.
	if sources.pods.current(config.informerPool, sources.lifecycle) {
		aggregator.setState(AggregatorStateRunning)
	} else {
		aggregator.setState(AggregatorStateInvalidating)
		go aggregator.reconcileSource()
	}
	config.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":                config.clusterName,
		"metricsServerAvailable": aggregator.IsMetricsServerAvailable(),
		"state":                  aggregator.GetState().String(),
	}).Info(config.successMessage)
	return nil
}

// stopPodAggregatorSources is the lifecycle half of a pod aggregator's Stop:
// it marks the aggregator stopping (an in-progress Start or reconcile gives back
// what it took), stops the poller and health check and removes the handler and
// source. false when the aggregator was not started.
func stopPodAggregatorSources(aggregator podAggregatorLifecycle) bool {
	config := aggregator.lifecycleConfig()
	sources := aggregator.podSources()
	sources.lifecycle.mu.Lock()
	defer sources.lifecycle.mu.Unlock()
	sources.lifecycle.markStopping()
	if !aggregator.IsStarted() {
		return false
	}
	aggregator.setState(AggregatorStateStopping)
	aggregator.setStarted(false)
	aggregator.stopHealthCheck()
	aggregator.cleanupPollerResources()
	if err := sources.detachLocked(); err != nil {
		config.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": config.clusterName,
			"error":   err.Error(),
		}).Warn("Failed to remove Pod event handler")
	}
	return true
}

// invalidatePodAggregator is the soft (METADATA) invalidation of a pod
// aggregator: INVALIDATING, handler removed, source released. A second
// invalidation while the first is not reconciled yet releases what a reconcile
// published meanwhile, too. wasRunning reports the RUNNING → INVALIDATING edge.
func invalidatePodAggregator(aggregator podAggregatorLifecycle) (invalidated, wasRunning bool) {
	config := aggregator.lifecycleConfig()
	sources := aggregator.podSources()
	sources.lifecycle.mu.Lock()
	defer sources.lifecycle.mu.Unlock()
	state := aggregator.GetState()
	if sources.lifecycle.stopping || (state != AggregatorStateRunning && state != AggregatorStateInvalidating) {
		return false, false
	}
	aggregator.setState(AggregatorStateInvalidating)
	if err := sources.detachLocked(); err != nil {
		config.logger.TypedWithFields(config.logType, map[string]any{
			"cluster": config.clusterName,
			"error":   err.Error(),
		}).Warn("Failed to remove Pod event handler during invalidation")
	}
	if state == AggregatorStateRunning {
		sources.lifecycle.recoveryPending.Store(true) // the error callback is told now
	}
	return true, state == AggregatorStateRunning
}

// reconcilePodAggregator gives an aggregator a current pods source when it has
// none (INVALIDATING) or the pool no longer serves the one it holds — a second
// invalidation, one during Start, a CONFIGURATION change.
// Idempotent; called by the informer pool's invalidation hook, the health check
// tick (which also retries a failed acquire) and poller recovery. Skipped while
// the cluster is paused or needs sign-in: no background requests then.
// Once the new source has listed, finishReconcile rebuilds the spec and tells
// the recovery callback.
func reconcilePodAggregator(aggregator podAggregatorLifecycle) {
	config := aggregator.lifecycleConfig()
	if config.clusterManager != nil && config.clusterManager.IsBackgroundPaused(config.clusterName) {
		return
	}
	sources := aggregator.podSources()
	needed := func() bool { // requires lifecycle.mu
		if sources.lifecycle.stopping || !aggregator.IsStarted() {
			return false
		}
		switch aggregator.GetState() {
		case AggregatorStateInvalidating:
			return true
		case AggregatorStateRunning:
			return !sources.pods.current(config.informerPool, sources.lifecycle)
		}
		return false
	}
	sources.lifecycle.mu.Lock()
	need := needed()
	sources.lifecycle.mu.Unlock()
	if !need {
		return
	}

	generation := sources.lifecycle.invalidations.Load()
	ctx, cancel := context.WithTimeout(context.Background(), sourceAcquireTimeout)
	defer cancel()
	source, release, err := acquirePodSource(ctx, config.informerPool, config.clusterName, config.limitedSource)
	if err != nil {
		logReconcileFailure(sources.lifecycle, config.logger, config.logType, config.clusterName, err)
		return
	}
	sources.lifecycle.reconcileFailing.Store(false)
	held := &heldSource[informer.Source]{source: source, release: release, generation: generation}
	sources.lifecycle.mu.Lock()
	if !needed() || !heldCurrent(config.informerPool, held, sources.lifecycle) {
		sources.lifecycle.mu.Unlock()
		release()
		return
	}
	_ = sources.detachLocked()
	if err := sources.attachLocked(held, aggregator.newPodHandler()); err != nil {
		aggregator.setState(AggregatorStateInvalidating)
		sources.lifecycle.mu.Unlock()
		config.logger.TypedWithFields(config.logType, map[string]any{
			"cluster": config.clusterName,
			"error":   err.Error(),
		}).Warn("Re-registering the pod handler failed; retried on the next health check")
		return
	}
	sources.lifecycle.rebuildPending.Store(true)
	aggregator.setState(AggregatorStateRunning)
	sources.lifecycle.mu.Unlock()
	config.logger.TypedWithFields(config.logType, map[string]any{
		"cluster": config.clusterName,
	}).Info("Re-acquired the pods source and re-registered the event handler")

	go awaitReconciledSync(sources.lifecycle,
		func() []informer.Source {
			if published, ok := sources.pods.get(); ok {
				return []informer.Source{published}
			}
			return nil
		},
		sources.pods.synced, aggregator.rebuildSpec, aggregator.notifyRecovery)
}

// finishPodAggregatorReconcile is finishReconcile for a pod aggregator; the
// health check calls it for a sync that outlasted the reconcile's wait.
func finishPodAggregatorReconcile(aggregator podAggregatorLifecycle) {
	sources := aggregator.podSources()
	finishReconcile(sources.lifecycle, sources.pods.synced, aggregator.rebuildSpec, aggregator.notifyRecovery)
}

// clusterInvalidatedHook is what an aggregator pool's InformerPool hook runs:
// the invalidation generation is raised at once — a namespace set taken
// before it is stale — and the reconcile runs off the invalidation's goroutine.
func clusterInvalidatedHook(lifecycle *aggregatorLifecycle, reconcile func()) {
	lifecycle.invalidations.Add(1)
	go reconcile()
}

// logReconcileFailure logs a failed acquire: the first of a run as a warning,
// the rest at debug (a removed cluster fails every health check until the
// aggregator is let go).
func logReconcileFailure(lifecycle *aggregatorLifecycle, logger *logpkg.Logger, logType, clusterName string, err error) {
	entry := logger.TypedWithFields(logType, map[string]any{
		"cluster": clusterName,
		"error":   err.Error(),
	})
	if lifecycle.reconcileFailing.Swap(true) {
		entry.Debug("Re-acquiring the source still fails; retried on the next health check")
		return
	}
	entry.Warn("Re-acquiring the source failed; retried on the next health check")
}

// restorePodAggregatorPoller starts the poller once metrics-server is back,
// unless the aggregator is stopping (the health check runs beside Stop).
func restorePodAggregatorPoller(ctx context.Context, aggregator podAggregatorLifecycle) {
	config := aggregator.lifecycleConfig()
	available, err := checkMetricsServerAPI(ctx, config.clusterManager, config.clusterName, config.logger)
	if err != nil {
		config.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": config.clusterName,
			"error":   err.Error(),
		}).Warn("Failed to check metrics-server API for restore")
		return
	}
	if !available {
		return
	}
	sources := aggregator.podSources()
	sources.lifecycle.mu.Lock()
	defer sources.lifecycle.mu.Unlock()
	if sources.lifecycle.stopping {
		return
	}
	config.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": config.clusterName,
	}).Info("Metrics-server API became available - starting poller")
	if err := aggregator.startMetricsPoller(ctx); err != nil {
		config.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": config.clusterName,
			"error":   err.Error(),
		}).Error("Failed to start metrics poller for restore")
		return
	}
	aggregator.setMetricsAvailability(true)
}

// handleAggregatorInvalidation logs an invalidation and, for METADATA, runs
// invalidate (INVALIDATING, handlers removed, sources released) and tells the
// error callback on the RUNNING → INVALIDATING edge. CONFIGURATION runs
// onConfiguration when given — the node aggregator, which its pool stops right
// after, marks itself stopping so the reconcile takes nothing meanwhile — and
// otherwise is left to the reconcile, which finds the source the pool no
// longer serves.
func handleAggregatorInvalidation(
	changeType pbv1.ClusterUpdate_ChangeType,
	reason string,
	clusterName string,
	logType string,
	logger *logpkg.Logger,
	invalidate func() (invalidated, wasRunning bool),
	onConfiguration func(),
	errorCallback func() func(error),
	successMessage string,
) {
	logger.TypedWithFields(logType, map[string]any{
		"cluster":     clusterName,
		"change_type": changeType.String(),
		"reason":      reason,
	}).Warn("OnInvalidation called - cluster invalidation detected")
	if changeType == pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION {
		if onConfiguration != nil {
			onConfiguration()
		}
		logger.TypedWithFields(logType, map[string]any{
			"cluster": clusterName,
			"reason":  reason,
		}).Warn("Hard invalidation (CONFIGURATION) - the aggregator is stopped or its source reconciled after the pool is cleared")
		return
	}
	if changeType != pbv1.ClusterUpdate_CHANGE_TYPE_METADATA {
		return
	}
	invalidated, wasRunning := invalidate()
	if !invalidated {
		logger.TypedWithFields(logType, map[string]any{
			"cluster": clusterName,
		}).Warn("Invalidation ignored - aggregator not running")
		return
	}
	if onError := errorCallback(); onError != nil && wasRunning {
		onError(fmt.Errorf("cluster invalidation: %s (change type: %s)", reason, changeType.String()))
	}
	logger.TypedWithFields(logType, map[string]any{
		"cluster": clusterName,
		"reason":  reason,
	}).Info(successMessage)
}

// metricsAPIAvailable checks the metrics.k8s.io API, outside any lock (a
// Discovery request).
func metricsAPIAvailable(
	ctx context.Context,
	enabled bool,
	clusterManager *kubernetes.ClusterManager,
	clusterName string,
	logger *logpkg.Logger,
) bool {
	if !enabled {
		return false
	}
	available, err := checkMetricsServerAPI(ctx, clusterManager, clusterName, logger)
	if err != nil {
		logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": clusterName,
			"error":   err.Error(),
		}).Warn("Failed to check metrics-server API availability")
	}
	return available
}

// startAggregatorPoller starts the poller when the API is available. Requires
// the lifecycle lock (Stop releases the poller under it).
func startAggregatorPoller(
	ctx context.Context,
	available bool,
	clusterName string,
	logger *logpkg.Logger,
	startPoller func(context.Context) error,
	setAvailable func(bool),
) {
	if !available {
		logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": clusterName,
		}).Info("Skipping metrics poller - API not available")
		setAvailable(false)
		return
	}
	if err := startPoller(ctx); err != nil {
		logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": clusterName,
			"error":   err.Error(),
		}).Warn("Failed to start metrics poller, continuing without usage data")
		setAvailable(false)
		return
	}
	setAvailable(true)
}
