// Package metrics - lifecycle.go
//
// Implements the lifecycle methods of MetricsAggregator:
// - Start: takes the pod and node informers, registers event handlers, waits for sync
// - Stop: removes the handlers, releases the informers, cleans up resources
//
// Key aspects:
//   - Dependency management: informers from InformerPool, published atomically
//     (aggregator_source.go): handlers are removed on Stop and on invalidation
//   - Graceful degradation: works without metrics-server
//   - Resource cleanup: resources are released on stop
package metrics

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Start starts MetricsAggregator
//
// It does the following:
//  1. Marks started BEFORE registering the handlers: the replay of the caches
//     to the new handlers builds the pod→node index and node specs instead of being dropped
//  2. Takes the pod and node informers (outside the lifecycle lock), publishes them,
//     registers handlers that can be removed
//  3. Waits for the caches to sync (Stop interrupts the wait)
//  4. Checks metrics.k8s.io and starts the poller (graceful degradation without it)
//  5. Health check loop, RUNNING
//
// A Stop during Start wins: Start gives back only what it has not yet
// published, Stop releases the rest.
//
// Thread-safe: can be called only once
func (a *MetricsAggregator) Start(ctx context.Context) error {
	if a.started.Load() {
		return fmt.Errorf("aggregator already started")
	}

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
	}).Info("Starting MetricsAggregator")

	a.started.Store(true)
	pods, releasePods, nodes, releaseNodes, err := a.acquireInformers(ctx)
	if err != nil {
		a.started.Store(false)
		return fmt.Errorf("failed to start required informers: %w", err)
	}
	a.lifecycle.mu.Lock()
	if a.lifecycle.stopping {
		a.lifecycle.mu.Unlock()
		releasePods()
		releaseNodes()
		a.started.Store(false) // a Stop that came before started was set did nothing
		return errAggregatorStopping
	}
	if err := a.attachLocked(pods, releasePods, nodes, releaseNodes); err != nil {
		a.lifecycle.mu.Unlock()
		a.started.Store(false)
		return fmt.Errorf("failed to register event handlers: %w", err)
	}
	a.lifecycle.mu.Unlock()

	if err := waitSynced(ctx, a.lifecycle.stopped, pods, nodes); err != nil {
		a.lifecycle.mu.Lock()
		if !a.lifecycle.stopping {
			_ = a.detachLocked()
			a.started.Store(false)
		}
		a.lifecycle.mu.Unlock()
		a.cleanup()
		return fmt.Errorf("failed to sync caches: %w", err)
	}
	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
	}).Info("All informer caches synced")

	available := metricsAPIAvailable(ctx, a.config.EnableMetricsServer, a.informerPool.GetClusterManager(), a.config.ClusterName, a.logger)
	a.lifecycle.mu.Lock()
	defer a.lifecycle.mu.Unlock()
	if a.lifecycle.stopping {
		return errAggregatorStopping
	}
	// Poller AFTER sync and started=true: the immediate callback finds the synced
	// informers and recalculates the spec of all nodes.
	startAggregatorPoller(ctx, available, a.config.ClusterName, a.logger, a.startMetricsPoller, a.setMetricsAvailability)

	// Start the health check loop ALWAYS (for Graceful Restore, detecting loss of the API
	// and re-reconciling the sources)
	a.startHealthCheckLoop()

	// An invalidation while Start ran removed the informers it published: the
	// reconcile takes the new ones.
	if a.sourcesCurrentLocked() {
		a.setState(AggregatorStateRunning)
	} else {
		a.setState(AggregatorStateInvalidating)
		go a.reconcileSource()
	}

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":                a.config.ClusterName,
		"metricsServerAvailable": a.IsMetricsServerAvailable(),
		"state":                  a.GetState().String(),
	}).Info("MetricsAggregator started successfully")

	return nil
}

// acquireInformers takes the cluster-wide pod and node informers read with
// Scout's identity, each with the one-shot release of exactly it. Outside the
// lifecycle lock: GetOrCreate may build a client.
func (a *MetricsAggregator) acquireInformers(ctx context.Context) (
	pods *informer.ManagedInformer, releasePods func(),
	nodes *informer.ManagedInformer, releaseNodes func(),
	err error,
) {
	pods, releasePods, err = acquireInformer(ctx, a.informerPool, a.config.ClusterName, "pods")
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("failed to get Pod informer: %w", err)
	}
	nodes, releaseNodes, err = acquireInformer(ctx, a.informerPool, a.config.ClusterName, "nodes")
	if err != nil {
		releasePods()
		return nil, nil, nil, nil, fmt.Errorf("failed to get Node informer: %w", err)
	}
	return pods, releasePods, nodes, releaseNodes, nil
}

// attachLocked publishes both informers — before the registrations, so a
// flush running on the replay finds them — and registers the handlers; any
// failure gives back what this call took. Requires lifecycle.mu.
func (a *MetricsAggregator) attachLocked(
	pods *informer.ManagedInformer, releasePods func(),
	nodes *informer.ManagedInformer, releaseNodes func(),
) error {
	a.pods.publish(&heldSource[*informer.ManagedInformer]{source: pods, release: releasePods})
	a.nodes.publish(&heldSource[*informer.ManagedInformer]{source: nodes, release: releaseNodes})
	podRegistration, err := pods.AddEventHandlerWithRegistration(&podEventHandler{aggregator: a})
	if err != nil {
		a.pods.unpublishAndRelease()
		a.nodes.unpublishAndRelease()
		return err
	}
	nodeRegistration, err := nodes.AddEventHandlerWithRegistration(&nodeEventHandler{aggregator: a})
	if err != nil {
		_ = pods.RemoveEventHandler(podRegistration)
		a.pods.unpublishAndRelease()
		a.nodes.unpublishAndRelease()
		return err
	}
	a.podRegistration, a.nodeRegistration = podRegistration, nodeRegistration
	return nil
}

// detachLocked removes both handlers and releases both informers, each once.
// Requires lifecycle.mu.
func (a *MetricsAggregator) detachLocked() error {
	var errs []error
	if pods, ok := a.pods.get(); ok {
		errs = append(errs, removeRegistration(pods, a.podRegistration))
	}
	if nodes, ok := a.nodes.get(); ok {
		errs = append(errs, removeRegistration(nodes, a.nodeRegistration))
	}
	a.podRegistration, a.nodeRegistration = nil, nil
	a.pods.unpublishAndRelease()
	a.nodes.unpublishAndRelease()
	return errors.Join(errs...)
}

// sourcesCurrentLocked: both informers published and still the pool's entries.
func (a *MetricsAggregator) sourcesCurrentLocked() bool {
	return a.pods.current(a.informerPool, a.lifecycle) && a.nodes.current(a.informerPool, a.lifecycle)
}

// setMetricsAvailability sets the metrics-server flag.
func (a *MetricsAggregator) setMetricsAvailability(available bool) {
	a.metricsServerMutex.Lock()
	a.metricsServerAvailable = available
	a.metricsServerMutex.Unlock()
}

// checkMetricsServerAPI delegates to the standalone function in discovery.go.
func (a *MetricsAggregator) checkMetricsServerAPI(ctx context.Context) (bool, error) {
	return checkMetricsServerAPI(ctx, a.informerPool.GetClusterManager(), a.config.ClusterName, a.logger)
}

// cleanupPollerResources releases all resources tied to the MetricsPoller
//
// It does the following:
// 1. Unregisters all callbacks (aggregation, error, recovery)
// 2. Stops the periodic timeout checker
// 3. Releases the poller entry in the pool
// 4. Clears the callback IDs
//
// Thread-safe: can be called several times (idempotent)
// Called from:
// - startMetricsPoller() - for idempotent behavior
// - Stop() - when the aggregator stops
func (a *MetricsAggregator) cleanupPollerResources() {
	if a.pollerEntry == nil {
		return
	}

	// 1. Unregister aggregation callback
	if a.pollerCallbackID != "" {
		a.pollerEntry.UnregisterCallback(a.pollerCallbackID)
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":    a.config.ClusterName,
			"callbackID": a.pollerCallbackID,
		}).Debug("Unregistered aggregation callback during cleanup")
		a.pollerCallbackID = ""
	}

	// 2. Unregister error callback
	if a.errorCallbackID != "" {
		a.pollerEntry.UnregisterErrorCallback(a.errorCallbackID)
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":    a.config.ClusterName,
			"callbackID": a.errorCallbackID,
		}).Debug("Unregistered error callback during cleanup")
		a.errorCallbackID = ""
	}

	// 3. Unregister recovery callback
	if a.recoveryCallbackID != "" {
		a.pollerEntry.UnregisterRecoveryCallback(a.recoveryCallbackID)
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":    a.config.ClusterName,
			"callbackID": a.recoveryCallbackID,
		}).Debug("Unregistered recovery callback during cleanup")
		a.recoveryCallbackID = ""
	}

	// 4. Release poller entry (refCount--)
	a.pollerPool.Release(a.config.ClusterName)
	a.pollerEntry = nil

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
	}).Info("Cleaned up poller resources")
}

// startMetricsPoller creates and starts a MetricsPoller through PollerPool
//
// Uses MetricsPollerPool for a shared poller.
// IDEMPOTENT: can be called several times - cleanup before re-init.
//
// Algorithm:
// 1. Cleanup existing poller resources (idempotent)
// 2. Acquire a PollerEntry from the pool (or create a new one)
// 3. Register the callback for the aggregation logic
// 4. Create the poller in the entry (if not created yet)
// 5. The poller calls the callback automatically on every poll
//
// Returns an error if acquiring the entry or creating the poller failed.
// Requires the lifecycle lock (Stop releases the poller under it).
func (a *MetricsAggregator) startMetricsPoller(ctx context.Context) error {
	// Check that metrics-server is enabled
	if !a.config.EnableMetricsServer {
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": a.config.ClusterName,
		}).Info("Metrics-server disabled in configuration")
		return nil
	}

	// IDEMPOTENT: Cleanup existing resources before re-init
	// This prevents callback leak when called multiple times (e.g., during restore after degradation)
	a.cleanupPollerResources()

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
	}).Info("Starting metrics poller via PollerPool")

	// 1. Acquire a PollerEntry from the pool
	pollerConfig := DefaultPollerConfig(a.config.ClusterName)
	entry, err := a.pollerPool.Acquire(
		a.config.ClusterName,
		a.clusterManager,
		pollerConfig,
	)
	if err != nil {
		return fmt.Errorf("failed to acquire poller entry: %w", err)
	}

	// Keep the entry for cleanup in Stop
	a.pollerEntry = entry

	// 2. Register the callback for aggregation
	callbackID := entry.RegisterCallback(a.onMetricsUpdate)
	a.pollerCallbackID = callbackID

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":    a.config.ClusterName,
		"callbackID": callbackID,
	}).Info("Registered aggregation callback")

	// Resilience: register error/recovery callbacks for the Hybrid Resilience Pattern
	errorCallbackID := entry.RegisterErrorCallback(a.onPollerError)
	a.errorCallbackID = errorCallbackID

	recoveryCallbackID := entry.RegisterRecoveryCallback(a.onPollerRecovery)
	a.recoveryCallbackID = recoveryCallbackID

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":            a.config.ClusterName,
		"errorCallbackID":    errorCallbackID,
		"recoveryCallbackID": recoveryCallbackID,
	}).Info("Registered error/recovery callbacks for resilience")

	// 3. Create the poller in the entry (if not created yet)
	if err := entry.CreatePoller(); err != nil {
		return fmt.Errorf("failed to create poller: %w", err)
	}

	// Set the flag that metrics-server is available
	a.metricsServerMutex.Lock()
	a.metricsServerAvailable = true
	a.metricsServerMutex.Unlock()

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":  a.config.ClusterName,
		"interval": pollerConfig.BaseInterval.String(),
	}).Info("MetricsPoller started successfully via pool")

	return nil
}

// Stop stops MetricsAggregator
//
// It does the following (lifecycle lock — a Start or reconcile running in parallel gives back what it took):
// 1. Marks stopping, STOPPING, started=false
// 2. Stops the health check and the poller
// 3. Removes the handlers and releases exactly the informers taken
// 4. Clears the internal cache, cancels the context, STOPPED
//
// Thread-safe: can be called several times (idempotent) and during Start
func (a *MetricsAggregator) Stop() error {
	a.lifecycle.mu.Lock()
	a.lifecycle.markStopping()
	if !a.started.Load() {
		a.lifecycle.mu.Unlock()
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": a.config.ClusterName,
		}).Debug("Aggregator already stopped")
		return nil
	}

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
		"state":   a.GetState().String(),
	}).Info("Stopping MetricsAggregator")

	a.setState(AggregatorStateStopping)
	a.started.Store(false)
	a.stopHealthCheck()

	// Stop the metrics poller if it is running (old code)
	// DEPRECATED: Will be removed after the full migration to PollerPool
	if a.metricsPoller != nil {
		a.metricsPoller.Stop()
		a.metricsPoller = nil
	}

	// Cleanup poller resources (callbacks, timeout checker, release entry)
	a.cleanupPollerResources()

	if err := a.detachLocked(); err != nil {
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": a.config.ClusterName,
			"error":   err.Error(),
		}).Warn("Failed to remove an event handler")
	}
	a.lifecycle.mu.Unlock()

	// Clear the cache
	a.cleanup()

	// Cancel the context
	a.cancel()

	// Move to the STOPPED state
	a.setState(AggregatorStateStopped)

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
		"state":   a.GetState().String(),
	}).Info("MetricsAggregator stopped")

	return nil
}

// cleanup stops debounce and clears the caches (detachLocked releases the informers)
func (a *MetricsAggregator) cleanup() {
	// Stop the debounce timer
	a.debounceMutex.Lock()
	if a.debounceTimer != nil {
		a.debounceTimer.Stop()
		a.debounceTimer = nil
	}
	a.pendingNodes = make(map[string]struct{})
	a.debounceMutex.Unlock()

	// Clear the caches
	a.specMutex.Lock()
	a.nodeSpecCache = make(map[string]*NodeSpecMetrics)
	a.specMutex.Unlock()

	a.usageMutex.Lock()
	a.nodeUsageCache = make(map[string]*NodeUsageMetrics)
	a.usageMutex.Unlock()

	// Clear the index
	a.indexMutex.Lock()
	a.podToNodeIndex = make(map[string]string)
	a.podMetricsCache = make(map[string]*metricsv1beta1.PodMetrics)
	a.nodeMetricsUsageCache = make(map[string]corev1.ResourceList)
	a.indexMutex.Unlock()

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
	}).Debug("Cleanup completed")
}
