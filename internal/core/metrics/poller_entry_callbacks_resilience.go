// Package metrics - poller_entry_callbacks_resilience.go
//
// Implements the resilience callbacks of PollerEntry - two independent groups:
//
// 1. Degradation/Restoration (long-term lifecycle):
//   - Called from the health check goroutine
//   - Degradation: when the metrics-server API is lost (no timeout)
//   - Restoration: on the first successful poll after restoration
//
// 2. Error/Recovery (Hybrid Resilience Pattern - short-term):
//   - Called from the MetricsPoller polling loop
//   - Error: on the FIRST poll error (2min timeout)
//   - Recovery: on the first successful poll after an error
//
// Difference between the two groups:
// - Degradation/Restoration: long-term (health check detects a prolonged outage)
// - Error/Recovery: short-term (the polling loop detects transient errors)
//
// The callback types are defined in poller_pool.go:
// - MetricsDegradationCallback, MetricsRestorationCallback
// - MetricsErrorCallback, MetricsRecoveryCallback
package metrics

import (
	"fmt"
	"sync/atomic"

	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// DEGRADATION/RESTORATION CALLBACKS
// ============================================================================

// RegisterDegradationCallback registers a callback for metrics degradation notifications
//
// The callback is called when the metrics-server API becomes unavailable.
// Called from the health check goroutine in a separate goroutine (non-blocking).
//
// Parameters:
// - cb: the callback function
//
// Returns:
// - string: callbackID for a later Unregister
//
// Thread-safe.
//
// Degradation/Restoration Flow
func (e *PollerEntry) RegisterDegradationCallback(cb MetricsDegradationCallback) string {
	// Generate a unique ID
	id := atomic.AddInt64(&e.nextCallbackID, 1)
	callbackID := fmt.Sprintf("degradation-cb-%d", id)

	e.lifecycleCallbacksMutex.Lock()
	e.degradationCallbacks[callbackID] = cb
	callbacksCount := len(e.degradationCallbacks)
	e.lifecycleCallbacksMutex.Unlock()

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"callbackID":     callbackID,
		"callbacksCount": callbacksCount,
		"cluster":        e.clusterID,
	}).Debug("Registered degradation callback")

	return callbackID
}

// RegisterRestorationCallback registers a callback for metrics restoration notifications
//
// The callback is called when the metrics-server API is restored after degradation.
// Called from the health check goroutine in a separate goroutine (non-blocking).
//
// Parameters:
// - cb: the callback function
//
// Returns:
// - string: callbackID for a later Unregister
//
// Thread-safe.
//
// Degradation/Restoration Flow
func (e *PollerEntry) RegisterRestorationCallback(cb MetricsRestorationCallback) string {
	// Generate a unique ID
	id := atomic.AddInt64(&e.nextCallbackID, 1)
	callbackID := fmt.Sprintf("restoration-cb-%d", id)

	e.lifecycleCallbacksMutex.Lock()
	e.restorationCallbacks[callbackID] = cb
	callbacksCount := len(e.restorationCallbacks)
	e.lifecycleCallbacksMutex.Unlock()

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"callbackID":     callbackID,
		"callbacksCount": callbacksCount,
		"cluster":        e.clusterID,
	}).Debug("Registered restoration callback")

	return callbackID
}

// UnregisterDegradationCallback removes a degradation callback by ID
//
// Parameters:
// - callbackID: ID returned by RegisterDegradationCallback
//
// Thread-safe.
//
// Degradation/Restoration Flow
func (e *PollerEntry) UnregisterDegradationCallback(callbackID string) {
	e.lifecycleCallbacksMutex.Lock()
	delete(e.degradationCallbacks, callbackID)
	callbacksCount := len(e.degradationCallbacks)
	e.lifecycleCallbacksMutex.Unlock()

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"callbackID":     callbackID,
		"callbacksCount": callbacksCount,
		"cluster":        e.clusterID,
	}).Debug("Unregistered degradation callback")
}

// UnregisterRestorationCallback removes a restoration callback by ID
//
// Parameters:
// - callbackID: ID returned by RegisterRestorationCallback
//
// Thread-safe.
//
// Degradation/Restoration Flow
func (e *PollerEntry) UnregisterRestorationCallback(callbackID string) {
	e.lifecycleCallbacksMutex.Lock()
	delete(e.restorationCallbacks, callbackID)
	callbacksCount := len(e.restorationCallbacks)
	e.lifecycleCallbacksMutex.Unlock()

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"callbackID":     callbackID,
		"callbacksCount": callbacksCount,
		"cluster":        e.clusterID,
	}).Debug("Unregistered restoration callback")
}

// NotifyDegradation calls all registered degradation callbacks
//
// Called from the health check goroutine when the metrics-server API is lost.
// Each callback runs in a separate goroutine (non-blocking).
// Panic recovery isolates failures.
//
// Thread-safe.
//
// Degradation/Restoration Flow
func (e *PollerEntry) NotifyDegradation() {
	// Copy the callbacks map to avoid lock contention
	e.lifecycleCallbacksMutex.RLock()
	callbacks := make([]MetricsDegradationCallback, 0, len(e.degradationCallbacks))
	for _, cb := range e.degradationCallbacks {
		callbacks = append(callbacks, cb)
	}
	e.lifecycleCallbacksMutex.RUnlock()

	if len(callbacks) == 0 {
		e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": e.clusterID,
		}).Debug("No degradation callbacks to notify")
		return
	}

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"callbacksCount": len(callbacks),
		"cluster":        e.clusterID,
	}).Info("Notifying degradation callbacks")

	// Call each callback in a separate goroutine
	for _, cb := range callbacks {
		go func(callback MetricsDegradationCallback) {
			defer func() {
				if r := recover(); r != nil {
					e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
						"panic":   r,
						"cluster": e.clusterID,
					}).Error("Degradation callback panic recovered")
				}
			}()

			callback(e.clusterID)
		}(cb)
	}
}

// NotifyRestoration calls all registered restoration callbacks
//
// Called from the health check goroutine when the metrics-server API is restored.
// Each callback runs in a separate goroutine (non-blocking).
// Panic recovery isolates failures.
//
// Parameters:
// - podMetrics: first successful poll after restoration (may be empty)
//
// Thread-safe.
//
// Degradation/Restoration Flow
func (e *PollerEntry) NotifyRestoration(podMetrics []*metricsv1beta1.PodMetrics) {
	// Copy the callbacks map to avoid lock contention
	e.lifecycleCallbacksMutex.RLock()
	callbacks := make([]MetricsRestorationCallback, 0, len(e.restorationCallbacks))
	for _, cb := range e.restorationCallbacks {
		callbacks = append(callbacks, cb)
	}
	e.lifecycleCallbacksMutex.RUnlock()

	if len(callbacks) == 0 {
		e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":         e.clusterID,
			"podMetricsCount": len(podMetrics),
		}).Debug("No restoration callbacks to notify")
		return
	}

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"callbacksCount":  len(callbacks),
		"cluster":         e.clusterID,
		"podMetricsCount": len(podMetrics),
	}).Info("Notifying restoration callbacks")

	// Call each callback in a separate goroutine
	for _, cb := range callbacks {
		go func(callback MetricsRestorationCallback) {
			defer func() {
				if r := recover(); r != nil {
					e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
						"panic":   r,
						"cluster": e.clusterID,
					}).Error("Restoration callback panic recovered")
				}
			}()

			callback(e.clusterID, podMetrics)
		}(cb)
	}
}

// ============================================================================
// Hybrid Resilience Pattern: ERROR/RECOVERY CALLBACKS
// ============================================================================

// RegisterErrorCallback registers a callback for metrics polling error notifications
//
// The callback is called on the FIRST poll error (Hybrid Resilience Pattern).
// Called from the MetricsPoller polling loop in a separate goroutine (non-blocking).
//
// Difference from RegisterDegradationCallback:
// - RegisterErrorCallback: called IMMEDIATELY on the first error (short-term, 2min timeout)
// - RegisterDegradationCallback: called on prolonged degradation (long-term, no timeout)
//
// Parameters:
// - cb: the callback function
//
// Returns:
// - string: callbackID for a later Unregister
//
// Thread-safe.
//
// Resilience - WatchAggregatedNodeMetrics Error Handling
func (e *PollerEntry) RegisterErrorCallback(cb MetricsErrorCallback) string {
	// Generate a unique ID
	id := atomic.AddInt64(&e.nextCallbackID, 1)
	callbackID := fmt.Sprintf("error-cb-%d", id)

	e.errorCallbacksMutex.Lock()
	e.errorCallbacks[callbackID] = cb
	callbacksCount := len(e.errorCallbacks)
	e.errorCallbacksMutex.Unlock()

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"callbackID":     callbackID,
		"callbacksCount": callbacksCount,
		"cluster":        e.clusterID,
	}).Debug("Registered error callback")

	return callbackID
}

// RegisterRecoveryCallback registers a callback for metrics recovery notifications
//
// The callback is called on recovery after an error (Hybrid Resilience Pattern).
// Called from the MetricsPoller polling loop in a separate goroutine (non-blocking).
//
// Difference from RegisterRestorationCallback:
// - RegisterRecoveryCallback: called after a short-term error (part of the ERROR → RECONNECTED flow)
// - RegisterRestorationCallback: called after long-term degradation
//
// Parameters:
// - cb: the callback function
//
// Returns:
// - string: callbackID for a later Unregister
//
// Thread-safe.
//
// Resilience - WatchAggregatedNodeMetrics Error Handling
func (e *PollerEntry) RegisterRecoveryCallback(cb MetricsRecoveryCallback) string {
	// Generate a unique ID
	id := atomic.AddInt64(&e.nextCallbackID, 1)
	callbackID := fmt.Sprintf("recovery-cb-%d", id)

	e.errorCallbacksMutex.Lock()
	e.recoveryCallbacks[callbackID] = cb
	callbacksCount := len(e.recoveryCallbacks)
	e.errorCallbacksMutex.Unlock()

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"callbackID":     callbackID,
		"callbacksCount": callbacksCount,
		"cluster":        e.clusterID,
	}).Debug("Registered recovery callback")

	return callbackID
}

// UnregisterErrorCallback removes an error callback by ID
//
// Parameters:
// - callbackID: ID returned by RegisterErrorCallback
//
// Thread-safe.
//
// Resilience - WatchAggregatedNodeMetrics Error Handling
func (e *PollerEntry) UnregisterErrorCallback(callbackID string) {
	e.errorCallbacksMutex.Lock()
	delete(e.errorCallbacks, callbackID)
	callbacksCount := len(e.errorCallbacks)
	e.errorCallbacksMutex.Unlock()

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"callbackID":     callbackID,
		"callbacksCount": callbacksCount,
		"cluster":        e.clusterID,
	}).Debug("Unregistered error callback")
}

// UnregisterRecoveryCallback removes a recovery callback by ID
//
// Parameters:
// - callbackID: ID returned by RegisterRecoveryCallback
//
// Thread-safe.
//
// Resilience - WatchAggregatedNodeMetrics Error Handling
func (e *PollerEntry) UnregisterRecoveryCallback(callbackID string) {
	e.errorCallbacksMutex.Lock()
	delete(e.recoveryCallbacks, callbackID)
	callbacksCount := len(e.recoveryCallbacks)
	e.errorCallbacksMutex.Unlock()

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"callbackID":     callbackID,
		"callbacksCount": callbacksCount,
		"cluster":        e.clusterID,
	}).Debug("Unregistered recovery callback")
}

// notifyError calls all registered error callbacks
//
// Called from the MetricsPoller polling loop on the FIRST error.
// Each callback runs in a separate goroutine (non-blocking).
// Panic recovery isolates failures.
//
// Parameters:
// - err: the error that happened while polling
//
// Thread-safe.
//
// Resilience - WatchAggregatedNodeMetrics Error Handling
func (e *PollerEntry) notifyError(err error) {
	// Copy the callbacks map to avoid lock contention
	e.errorCallbacksMutex.RLock()
	callbacks := make([]MetricsErrorCallback, 0, len(e.errorCallbacks))
	for _, cb := range e.errorCallbacks {
		callbacks = append(callbacks, cb)
	}
	e.errorCallbacksMutex.RUnlock()

	if len(callbacks) == 0 {
		e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": e.clusterID,
			"error":   err.Error(),
		}).Debug("No error callbacks to notify")
		return
	}

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"callbacksCount": len(callbacks),
		"cluster":        e.clusterID,
		"error":          err.Error(),
	}).Info("Notifying error callbacks")

	// Call each callback in a separate goroutine
	for _, cb := range callbacks {
		go func(callback MetricsErrorCallback) {
			defer func() {
				if r := recover(); r != nil {
					e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
						"panic":   r,
						"cluster": e.clusterID,
					}).Error("Error callback panic recovered")
				}
			}()

			callback(err)
		}(cb)
	}
}

// notifyRecovery calls all registered recovery callbacks
//
// Called from the MetricsPoller polling loop on the first successful poll after an error.
// Each callback runs in a separate goroutine (non-blocking).
// Panic recovery isolates failures.
//
// Parameters:
// - podMetrics: first successful poll after recovery
// - nodeMetrics: first successful poll after recovery
//
// Thread-safe.
//
// Resilience - WatchAggregatedNodeMetrics Error Handling
func (e *PollerEntry) notifyRecovery(podMetrics []*metricsv1beta1.PodMetrics, nodeMetrics []*metricsv1beta1.NodeMetrics) {
	// Copy the callbacks map to avoid lock contention
	e.errorCallbacksMutex.RLock()
	callbacks := make([]MetricsRecoveryCallback, 0, len(e.recoveryCallbacks))
	for _, cb := range e.recoveryCallbacks {
		callbacks = append(callbacks, cb)
	}
	e.errorCallbacksMutex.RUnlock()

	if len(callbacks) == 0 {
		e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":          e.clusterID,
			"podMetricsCount":  len(podMetrics),
			"nodeMetricsCount": len(nodeMetrics),
		}).Debug("No recovery callbacks to notify")
		return
	}

	e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"callbacksCount":   len(callbacks),
		"cluster":          e.clusterID,
		"podMetricsCount":  len(podMetrics),
		"nodeMetricsCount": len(nodeMetrics),
	}).Info("Notifying recovery callbacks")

	// Call each callback in a separate goroutine
	for _, cb := range callbacks {
		go func(callback MetricsRecoveryCallback) {
			defer func() {
				if r := recover(); r != nil {
					e.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
						"panic":   r,
						"cluster": e.clusterID,
					}).Error("Recovery callback panic recovered")
				}
			}()

			callback(podMetrics, nodeMetrics)
		}(cb)
	}
}
