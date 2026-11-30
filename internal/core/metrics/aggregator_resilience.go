// Package metrics - aggregator_resilience.go
//
// Resilience and error handling for MetricsAggregator:
// - OnInvalidation: handles invalidation from ClusterManager
// - invalidate / reconcileSource: release informers and take new ones
// - finishReconcile: rebuild spec from the new caches and signal recovery
//
// Thread-safety: all methods are thread-safe; state and informers change under
// the lifecycle lock (aggregator_source.go)
package metrics

import (
	"context"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// OnInvalidation is called when ClusterManager detects an upcoming invalidation
//
// Behavior:
//
//   - METADATA changes (token rotation): Soft Invalidation
//     → Move to INVALIDATING state, handlers removed, informers released
//     → Notify external consumer via onMetricsError callback
//     → After the informer pool is cleared, its hook calls reconcileSource:
//     new informers with the new client → RUNNING → spec rebuild → onMetricsRecovery
//
//   - CONFIGURATION changes (server URL): Hard Invalidation
//     → The aggregator cannot continue: it is marked stopping (the reconcile
//     from the pool hook takes nothing), the pool stops it
func (a *MetricsAggregator) OnInvalidation(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
	handleAggregatorInvalidation(
		changeType, reason, a.config.ClusterName, logpkg.LogTypeMetrics, a.logger,
		a.invalidate,
		func() {
			a.lifecycle.mu.Lock()
			a.lifecycle.markStopping()
			a.lifecycle.mu.Unlock()
		},
		func() func(error) {
			a.subMutex.RLock()
			defer a.subMutex.RUnlock()
			onError := a.onMetricsError
			return onError
		},
		"Soft invalidation (METADATA) - error callback invoked, informers released, waiting for the source reconcile",
	)
}

// invalidate: INVALIDATING, handlers removed, informers released. A second
// invalidation before the first is reconciled releases what a reconcile
// published meanwhile. wasRunning reports the RUNNING → INVALIDATING edge.
func (a *MetricsAggregator) invalidate() (invalidated, wasRunning bool) {
	a.lifecycle.mu.Lock()
	defer a.lifecycle.mu.Unlock()
	state := a.GetState()
	if a.lifecycle.stopping || (state != AggregatorStateRunning && state != AggregatorStateInvalidating) {
		return false, false
	}
	a.setState(AggregatorStateInvalidating)
	if err := a.detachLocked(); err != nil {
		a.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{
			"cluster": a.config.ClusterName,
			"error":   err.Error(),
		}).Warn("Failed to remove an event handler during invalidation")
	}
	if state == AggregatorStateRunning {
		a.lifecycle.recoveryPending.Store(true) // the error callback is told now
	}
	a.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{
		"cluster": a.config.ClusterName,
	}).Info("Released Pod and Node informers after invalidation")
	return true, state == AggregatorStateRunning
}

// clusterInvalidated is the informer pool's invalidation hook.
func (a *MetricsAggregator) clusterInvalidated() {
	clusterInvalidatedHook(a.lifecycle, a.reconcileSource)
}

// reconcileSource gives the aggregator current informers when it has none
// (INVALIDATING) or the pool no longer serves the ones it holds: a second
// invalidation, one during Start. Idempotent; called by
// the informer pool's invalidation hook, the health check tick (which also
// retries a failed acquire) and poller recovery. Skipped while the cluster is
// paused or needs sign-in: no background requests then. Once the new
// caches listed, finishReconcile rebuilds the spec and the pod index and tells
// the recovery callback.
func (a *MetricsAggregator) reconcileSource() {
	if a.clusterManager != nil && a.clusterManager.IsBackgroundPaused(a.config.ClusterName) {
		return
	}
	needed := func() bool { // requires lifecycle.mu
		if a.lifecycle.stopping || !a.started.Load() {
			return false
		}
		switch a.GetState() {
		case AggregatorStateInvalidating:
			return true
		case AggregatorStateRunning:
			return !a.sourcesCurrentLocked()
		}
		return false
	}
	a.lifecycle.mu.Lock()
	need := needed()
	a.lifecycle.mu.Unlock()
	if !need {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), sourceAcquireTimeout)
	defer cancel()
	pods, releasePods, nodes, releaseNodes, err := a.acquireInformers(ctx)
	if err != nil {
		logReconcileFailure(a.lifecycle, a.logger, logpkg.LogTypeMetrics, a.config.ClusterName, err)
		return
	}
	a.lifecycle.reconcileFailing.Store(false)
	a.lifecycle.mu.Lock()
	if !needed() || !informerCurrent(a.informerPool, pods) || !informerCurrent(a.informerPool, nodes) {
		a.lifecycle.mu.Unlock()
		releasePods()
		releaseNodes()
		return
	}
	_ = a.detachLocked()
	if err := a.attachLocked(pods, releasePods, nodes, releaseNodes); err != nil {
		a.setState(AggregatorStateInvalidating)
		a.lifecycle.mu.Unlock()
		a.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{
			"cluster": a.config.ClusterName,
			"error":   err.Error(),
		}).Warn("Re-registering the event handlers failed; retried on the next health check")
		return
	}
	a.lifecycle.rebuildPending.Store(true)
	a.setState(AggregatorStateRunning)
	a.lifecycle.mu.Unlock()
	a.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{
		"cluster": a.config.ClusterName,
	}).Info("Re-acquired the informers and re-registered the event handlers")

	go awaitReconciledSync(a.lifecycle, a.publishedSources, a.sourcesSynced, a.rebuildSpec, a.notifyRecovery)
}

// finishReconcile is finishReconcile for the node aggregator; the health check
// calls it for a sync that outlasted the reconcile's wait.
func (a *MetricsAggregator) finishReconcile() {
	finishReconcile(a.lifecycle, a.sourcesSynced, a.rebuildSpec, a.notifyRecovery)
}

// publishedSources are the published informers, for the sync wait.
func (a *MetricsAggregator) publishedSources() []informer.Source {
	var out []informer.Source
	if pods, ok := a.pods.get(); ok {
		out = append(out, pods)
	}
	if nodes, ok := a.nodes.get(); ok {
		out = append(out, nodes)
	}
	return out
}

// sourcesSynced: both informers published and listed.
func (a *MetricsAggregator) sourcesSynced() bool { return a.pods.synced() && a.nodes.synced() }

// rebuildSpec is the full spec pass of the first poll: every node's spec,
// the pod index, and the nodes the node cache no longer has dropped.
func (a *MetricsAggregator) rebuildSpec() {
	a.recalculateAllNodesOptimized(a.getAllNodeNames())
}

func (a *MetricsAggregator) notifyRecovery() {
	if pollerInError(a.lifecycle, &a.pollerEntry) {
		return
	}
	a.subMutex.RLock()
	onRecovery := a.onMetricsRecovery
	a.subMutex.RUnlock()
	if onRecovery != nil {
		onRecovery()
	}
}
