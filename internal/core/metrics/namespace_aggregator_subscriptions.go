// Package metrics - namespace_aggregator_subscriptions.go
//
// Namespace-level debounce and callback broadcasting for NamespaceMetricsAggregator.
// Independent debounce timer (not shared with MetricsAggregator's node debounce).
//
// Contains:
// - scheduleNamespaceRecalculate: adds namespace to pending set, resets debounce timer
// - flushPendingNamespaceRecalculates: drains all pending namespaces for recalculation
// - broadcastNamespaceUpdate: notifies external consumer (NamespaceMetricsEnricher)
// - Callback setters: SetOnNamespaceMetricsChanged, SetOnMetricsError, SetOnMetricsRecovery
// - ClearCallbacks: nils all three callbacks under Lock
//
// Thread-safety: debounceMutex for debounce state, subMutex for callbacks.
package metrics

import (
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// scheduleNamespaceRecalculate adds a namespace to the pending set and resets the debounce timer.
// Uses sliding window debounce: events within config.DebounceInterval are grouped.
//
// Thread-safe: uses debounceMutex.
func (a *NamespaceMetricsAggregator) scheduleNamespaceRecalculate(namespace string) {
	a.debounceMutex.Lock()
	defer a.debounceMutex.Unlock()

	a.pendingNamespaces[namespace] = struct{}{}

	// Reset sliding window timer
	if a.namespaceDebounceTimer != nil {
		a.namespaceDebounceTimer.Stop()
	}

	a.namespaceDebounceTimer = time.AfterFunc(a.config.DebounceInterval, func() {
		a.flushPendingNamespaceRecalculates()
	})
}

// flushPendingNamespaceRecalculates drains all pending namespaces and recalculates each.
// Called when the debounce timer fires.
//
// Thread-safe: copies pending set under lock, recalculates without lock.
func (a *NamespaceMetricsAggregator) flushPendingNamespaceRecalculates() {
	// Copy pending namespaces under lock
	a.debounceMutex.Lock()
	namespaces := make([]string, 0, len(a.pendingNamespaces))
	for ns := range a.pendingNamespaces {
		namespaces = append(namespaces, ns)
	}
	a.pendingNamespaces = make(map[string]struct{})
	a.namespaceDebounceTimer = nil
	a.debounceMutex.Unlock()

	if len(namespaces) == 0 {
		return
	}

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":        a.config.ClusterName,
		"namespaceCount": len(namespaces),
	}).Debug("Flushing debounced namespace recalculates")

	// Recalculate each namespace without lock
	for _, ns := range namespaces {
		a.recalculateNamespace(ns)
	}
}

// broadcastNamespaceUpdate notifies the external consumer about a namespace metrics change.
//
// Flow:
//  1. Copy callback reference under subMutex.RLock
//  2. Call onChanged(namespace) after lock release
//
// Thread-safe: copies callback under read lock, invokes after release.
func (a *NamespaceMetricsAggregator) broadcastNamespaceUpdate(namespace string) {
	a.subMutex.RLock()
	onChanged := a.onNamespaceMetricsChanged
	a.subMutex.RUnlock()

	if onChanged != nil {
		onChanged(namespace)
	}
}

// ============================================================================
// EXTERNAL CALLBACKS (NamespaceMetricsEnricher)
// ============================================================================

// SetOnNamespaceMetricsChanged sets the callback invoked per-namespace after recalculation.
// Single-slot: only one enricher per aggregator, no collision possible.
// Protected by subMutex.Lock.
func (a *NamespaceMetricsAggregator) SetOnNamespaceMetricsChanged(fn func(string)) {
	a.subMutex.Lock()
	a.onNamespaceMetricsChanged = fn
	a.subMutex.Unlock()
}

// SetOnMetricsError sets the callback invoked on poller error or health check failure.
// Protected by subMutex.Lock.
func (a *NamespaceMetricsAggregator) SetOnMetricsError(fn func(error)) {
	a.subMutex.Lock()
	a.onMetricsError = fn
	a.subMutex.Unlock()
}

// SetOnMetricsRecovery sets the callback invoked on poller recovery or health check restore.
// Protected by subMutex.Lock.
func (a *NamespaceMetricsAggregator) SetOnMetricsRecovery(fn func()) {
	a.subMutex.Lock()
	a.onMetricsRecovery = fn
	a.subMutex.Unlock()
}

// ClearCallbacks nils all external callbacks. Called from Release path.
// Protected by subMutex.Lock.
func (a *NamespaceMetricsAggregator) ClearCallbacks() {
	a.subMutex.Lock()
	a.onNamespaceMetricsChanged = nil
	a.onMetricsError = nil
	a.onMetricsRecovery = nil
	a.subMutex.Unlock()
}
