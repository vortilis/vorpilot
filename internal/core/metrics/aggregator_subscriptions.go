// Package metrics - aggregator_subscriptions.go
//
// External callback wiring and debounce logic for MetricsAggregator:
// - broadcastUpdate/broadcastNodeDeletion: notify external consumers (NodeMetricsEnricher)
// - scheduleRecalculate/flushPendingRecalculates: debouncing pod event recalculations
// - SetOnNodeMetricsChanged/SetOnMetricsError/SetOnMetricsRecovery: callback setters
//
// Thread-safety: all methods are thread-safe
package metrics

import (
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// broadcastUpdate notifies external consumer about a node metrics change.
//
// Flow:
//  1. Copy callback reference under subMutex.RLock
//  2. Call onChanged(nodeName) after lock release
//
// Thread-safe: copies callback under read lock, invokes after release.
func (a *MetricsAggregator) broadcastUpdate(nodeName string) {
	a.subMutex.RLock()
	onChanged := a.onNodeMetricsChanged
	a.subMutex.RUnlock()

	if onChanged != nil {
		onChanged(nodeName)
	}
}

// broadcastNodeDeletion notifies external consumer about a node removal.
//
// Thread-safe: copies callback under read lock, invokes after release.
func (a *MetricsAggregator) broadcastNodeDeletion(nodeName string) {
	a.subMutex.RLock()
	onChanged := a.onNodeMetricsChanged
	a.subMutex.RUnlock()

	if onChanged != nil {
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": a.config.ClusterName,
			"node":    nodeName,
		}).Debug("Broadcasting node deletion to external consumer")
		onChanged(nodeName)
	}
}

// scheduleRecalculate adds a node to the pending list for debounced recalculation
//
// Parameters:
// - nodeName: name of the node to recalculate
//
// Uses debouncing: groups events within DebounceInterval
// instead of an immediate recalculateNode() for every Pod event
//
// Thread-safe: uses debounceMutex
func (a *MetricsAggregator) scheduleRecalculate(nodeName string) {
	a.debounceMutex.Lock()
	defer a.debounceMutex.Unlock()

	// Add to pending
	a.pendingNodes[nodeName] = struct{}{}

	// Restart the timer
	if a.debounceTimer != nil {
		a.debounceTimer.Stop()
	}

	a.debounceTimer = time.AfterFunc(a.config.DebounceInterval, func() {
		a.flushPendingRecalculates()
	})
}

// flushPendingRecalculates does a batch recalculation for all pending nodes
//
// # Called by the timer after DebounceInterval
//
// Thread-safe: uses debounceMutex
func (a *MetricsAggregator) flushPendingRecalculates() {
	// Copy pending nodes under the lock
	a.debounceMutex.Lock()
	nodes := make([]string, 0, len(a.pendingNodes))
	for nodeName := range a.pendingNodes {
		nodes = append(nodes, nodeName)
	}
	// Clear pending
	a.pendingNodes = make(map[string]struct{})
	a.debounceTimer = nil
	a.debounceMutex.Unlock()

	if len(nodes) == 0 {
		return
	}

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":   a.config.ClusterName,
		"nodeCount": len(nodes),
	}).Debug("Flushing debounced recalculates")

	// Recalculate the batch without the lock
	for _, nodeName := range nodes {
		a.recalculateNode(nodeName)
	}
}

// ============================================================================
// EXTERNAL CALLBACKS (NodeMetricsEnricher)
// ============================================================================

// SetOnNodeMetricsChanged sets the callback invoked per-node after broadcastUpdate.
// Protected by subMutex.Lock. Safe to call from any goroutine.
func (a *MetricsAggregator) SetOnNodeMetricsChanged(fn func(string)) {
	a.subMutex.Lock()
	a.onNodeMetricsChanged = fn
	a.subMutex.Unlock()
}

// SetOnMetricsError sets the callback invoked on poller error / health check failure.
// Protected by subMutex.Lock. Safe to call from any goroutine.
func (a *MetricsAggregator) SetOnMetricsError(fn func(error)) {
	a.subMutex.Lock()
	a.onMetricsError = fn
	a.subMutex.Unlock()
}

// SetOnMetricsRecovery sets the callback invoked on poller recovery / health check restore.
// Protected by subMutex.Lock. Safe to call from any goroutine.
func (a *MetricsAggregator) SetOnMetricsRecovery(fn func()) {
	a.subMutex.Lock()
	a.onMetricsRecovery = fn
	a.subMutex.Unlock()
}

// ClearCallbacks nils all external callbacks. Called from Release path.
// Protected by subMutex.Lock. Safe to call from any goroutine.
func (a *MetricsAggregator) ClearCallbacks() {
	a.subMutex.Lock()
	a.onNodeMetricsChanged = nil
	a.onMetricsError = nil
	a.onMetricsRecovery = nil
	a.subMutex.Unlock()
}
