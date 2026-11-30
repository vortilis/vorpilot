// Package metrics - poller_entry_callbacks_update.go
//
// Implements the main update callback flow of PollerEntry.
//
// MetricsUpdateCallback - hot path callbacks called after every
// successful poll with a full snapshot of PodMetrics/NodeMetrics.
//
// Public methods:
// - RegisterCallback: registers a callback with an optional immediate invocation
// - UnregisterCallback: removes a callback by ID
//
// Internal methods:
// - notifyCallbacks: calls all callbacks (from MetricsPoller.pollLoop)
//
// The PollerEntry and MetricsUpdateCallback types are defined in:
// - poller_entry.go (PollerEntry struct)
// - poller_pool.go (MetricsUpdateCallback type)
package metrics

import (
	"fmt"
	"sync/atomic"
	"time"

	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// RegisterCallback registers a callback for poll update notifications
//
// The callback is called after every successful poll with the full list of metrics.
// Each callback runs in a separate goroutine (non-blocking).
//
// Parameters:
// - cb: the callback function
//
// Returns:
// - string: callbackID for a later Unregister
//
// Thread-safe.
func (e *PollerEntry) RegisterCallback(cb MetricsUpdateCallback) string {
	// Generate a unique ID
	id := atomic.AddInt64(&e.nextCallbackID, 1)
	callbackID := fmt.Sprintf("cb-%d", id)

	// Snapshot callbacks count under the same lock that protects the map write.
	// Reading len(e.callbacks) outside the lock is a data race under concurrent
	// RegisterCallback / UnregisterCallback (exposed by parallel
	// WatchResources subscriptions — go test -race flagged it in an integration test).
	e.callbacksMutex.Lock()
	e.callbacks[callbackID] = cb
	callbacksCount := len(e.callbacks)
	e.callbacksMutex.Unlock()

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"callbackID":     callbackID,
		"callbacksCount": callbacksCount,
	}).Debug("Registered metrics update callback")

	// IMMEDIATE CALLBACK: Send cached data if available
	// This eliminates stale cache window when reusing PollerEntry via TTL
	e.cacheMutex.RLock()
	hasCachedData := len(e.podMetricsCache) > 0 || len(e.nodeMetricsCache) > 0
	if hasCachedData {
		// Copy cached data to avoid holding RLock during callback invocation
		podMetrics := make([]*metricsv1beta1.PodMetrics, 0, len(e.podMetricsCache))
		for _, pm := range e.podMetricsCache {
			podMetrics = append(podMetrics, pm)
		}
		nodeMetrics := make([]*metricsv1beta1.NodeMetrics, 0, len(e.nodeMetricsCache))
		for _, nm := range e.nodeMetricsCache {
			nodeMetrics = append(nodeMetrics, nm)
		}
		e.cacheMutex.RUnlock()

		e.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{
			"callbackID":       callbackID,
			"podMetricsCount":  len(podMetrics),
			"nodeMetricsCount": len(nodeMetrics),
		}).Info("Sending immediate callback with cached metrics")

		// Invoke callback ASYNCHRONOUSLY with small delay to avoid deadlock
		// The delay ensures that:
		// 1. RegisterCallback() returns immediately (no blocking Start())
		// 2. MetricsAggregator.Start() completes fully (all locks released)
		// 3. Snapshot streaming can begin (GetAllMetrics() called)
		// 4. Callback fills aggregator cache shortly after (50ms delay)
		// 5. Next GetAllMetrics() call will see populated cache
		//
		// Trade-off: Small 50ms window where snapshot might see empty cache,
		// but this is acceptable vs deadlock risk.
		go func() {
			defer func() {
				if r := recover(); r != nil {
					e.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{
						"callbackID": callbackID,
						"panic":      r,
					}).Error("Panic in immediate metrics callback")
				}
			}()

			// Small delay to ensure Start() completes and all locks are released
			// Immediate callback uses CompareAndSwap to detect first call and
			// executes full SPEC+USAGE recalculate (including PodCountCurrent)
			time.Sleep(50 * time.Millisecond)

			cb(podMetrics, nodeMetrics)

			e.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{
				"callbackID": callbackID,
			}).Debug("Immediate callback completed")
		}()
	} else {
		e.cacheMutex.RUnlock()
	}

	return callbackID
}

// UnregisterCallback removes a callback by ID
//
// Parameters:
// - callbackID: ID returned by RegisterCallback
//
// Thread-safe.
func (e *PollerEntry) UnregisterCallback(callbackID string) {
	e.callbacksMutex.Lock()
	delete(e.callbacks, callbackID)
	callbacksCount := len(e.callbacks)
	e.callbacksMutex.Unlock()

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"callbackID":     callbackID,
		"callbacksCount": callbacksCount,
	}).Debug("Unregistered metrics update callback")
}

// notifyCallbacks calls all registered callbacks
//
// Called from MetricsPoller.pollLoop() after the cache is updated.
// Each callback runs in a separate goroutine (non-blocking).
// Panic recovery isolates failures.
//
// Parameters:
// - podMetrics: full list of PodMetrics
// - nodeMetrics: full list of NodeMetrics
//
// Internal method, not thread-safe (called from the poller goroutine).
func (e *PollerEntry) notifyCallbacks(
	podMetrics []*metricsv1beta1.PodMetrics,
	nodeMetrics []*metricsv1beta1.NodeMetrics,
) {
	// Copy the callbacks map to avoid lock contention
	e.callbacksMutex.RLock()
	callbacks := make([]MetricsUpdateCallback, 0, len(e.callbacks))
	for _, cb := range e.callbacks {
		callbacks = append(callbacks, cb)
	}
	e.callbacksMutex.RUnlock()

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"callbacksCount": len(callbacks),
		"podMetrics":     len(podMetrics),
		"nodeMetrics":    len(nodeMetrics),
	}).Debug("Notifying callbacks about metrics update")

	// Call each callback in a separate goroutine
	for _, cb := range callbacks {
		go func(callback MetricsUpdateCallback) {
			defer func() {
				if r := recover(); r != nil {
					e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
						"panic": r,
					}).Error("Callback panic recovered")
				}
			}()

			callback(podMetrics, nodeMetrics)
		}(cb)
	}
}
