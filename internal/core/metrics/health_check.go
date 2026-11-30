// Package metrics - health_check.go
//
// Implements the Graceful Restore mechanism for MetricsAggregator.
// Periodically checks the metrics-server API availability and automatically
// restores the informers when the API appears.
//
// Key methods:
// - startHealthCheckLoop: starts the health check goroutine
// - stopHealthCheck: stops the health check
// - tryRestoreMetricsServer: tries to restore the metrics informers
package metrics

import (
	"context"
	"time"

	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// startHealthCheckLoop starts a goroutine that periodically checks metrics-server
//
// Called only if metrics-server was unavailable when the aggregator started.
// Checks the metrics.k8s.io API availability every healthCheckInterval seconds.
// When the API is found, it creates the informers and stops the health check.
//
// Thread-safe: runs in a separate goroutine
func (a *MetricsAggregator) startHealthCheckLoop() {
	go func() {
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":  a.config.ClusterName,
			"interval": a.healthCheckInterval.String(),
		}).Info("Starting metrics-server health check loop")

		ticker := time.NewTicker(a.healthCheckInterval)
		defer ticker.Stop()

		for {
			select {
			case <-a.healthCheckStop:
				a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
					"cluster": a.config.ClusterName,
				}).Info("Health check loop stopped")
				return

			case <-a.ctx.Done():
				a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
					"cluster": a.config.ClusterName,
				}).Debug("Health check loop stopped - context cancelled")
				return

			case <-ticker.C:
				// Skip-tick: a NeedsAuth/Cooldown cluster fires no
				// metrics-server restore / Discovery probe. The loop SURVIVES
				// (continue). The aggregator already holds clusterManager
				// (aggregator.go) and core/metrics already imports internal/kubernetes
				// — DIRECT consult, no injected predicate. nil-safe.
				if a.clusterManager != nil && a.clusterManager.IsBackgroundPaused(a.config.ClusterName) {
					continue
				}
				// The source reconcile's retry: a failed re-acquire, an
				// invalidation no hook reported, a sync that outlasted the
				// reconcile's wait.
				a.reconcileSource()
				a.finishReconcile()
				// Check the current status (under the read lock)
				a.metricsServerMutex.RLock()
				available := a.metricsServerAvailable
				a.metricsServerMutex.RUnlock()

				if !available {
					// metrics-server is unavailable, try to restore it
					a.tryRestoreMetricsServer()
				} else {
					// metrics-server is available, check that it is still alive
					a.checkMetricsServerHealth()
				}
			}
		}
	}()
}

// stopHealthCheck stops the health check goroutine
//
// Thread-safe: can be called several times
func (a *MetricsAggregator) stopHealthCheck() {
	select {
	case <-a.healthCheckStop:
		// Already closed
	default:
		close(a.healthCheckStop)
	}
}

// tryRestoreMetricsServer tries to restore the metrics poller
//
// It does the following:
// 1. Checks the metrics.k8s.io API availability through Discovery
// 2. If available, creates and starts a MetricsPoller
// 3. Sets metricsServerAvailable = true
//
// Thread-safe: uses a mutex to guard metricsServerAvailable
func (a *MetricsAggregator) tryRestoreMetricsServer() {
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
	}).Debug("Checking metrics-server API availability for restore")

	// Check the API availability
	available, err := a.checkMetricsServerAPI(ctx)
	if err != nil {
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": a.config.ClusterName,
			"error":   err.Error(),
		}).Warn("Failed to check metrics-server API for restore")
		return
	}

	if !available {
		// The API is still unavailable
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": a.config.ClusterName,
		}).Debug("Metrics-server API still not available")
		return
	}

	// The API became available! Start the MetricsPoller under the lifecycle lock: Stop
	// releases the poller under it too, so no poller appears after Stop.
	a.lifecycle.mu.Lock()
	defer a.lifecycle.mu.Unlock()
	if a.lifecycle.stopping {
		return
	}
	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
	}).Info("Metrics-server API became available - starting metrics poller")

	// Start the poller
	if err := a.startMetricsPoller(ctx); err != nil {
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": a.config.ClusterName,
			"error":   err.Error(),
		}).Error("Failed to start metrics poller")
		return
	}

	// Update the flag (under the write lock)
	a.setMetricsAvailability(true)

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": a.config.ClusterName,
	}).Info("Metrics poller started successfully - usage data will now be available")

	// Register a one-time callback to report the restoration
	// The callback fires on the first successful poll with current pod metrics
	// After it fires, the callback removes itself
	if a.pollerEntry != nil {
		a.registerRestorationCallback()
	}

	// Do NOT stop the health check - keep monitoring
	// The health check now runs always to detect loss of the API
}

// registerRestorationCallback registers a one-time callback to report the restoration
//
// Called after the poller starts in tryRestoreMetricsServer().
// The callback fires on the first successful poll and notifies SubscriptionManager.
// After it fires, the callback is removed automatically (one-time).
//
// Degradation/Restoration Flow
func (a *MetricsAggregator) registerRestorationCallback() {
	// Create the one-time callback
	var callbackID string
	callback := func(podMetrics []*metricsv1beta1.PodMetrics, nodeMetrics []*metricsv1beta1.NodeMetrics) {
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":         a.config.ClusterName,
			"podMetricsCount": len(podMetrics),
		}).Info("First successful poll after restoration - notifying restoration callbacks")

		// Report the restoration through PollerEntry
		// SubscriptionManager sends METRICS_RESTORED + bulk METRICS_UPDATE
		if a.pollerEntry != nil {
			a.pollerEntry.NotifyRestoration(podMetrics)
		}

		// Remove the callback (one-time)
		if a.pollerEntry != nil && callbackID != "" {
			a.pollerEntry.UnregisterCallback(callbackID)

			a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster":    a.config.ClusterName,
				"callbackID": callbackID,
			}).Debug("Unregistered one-time restoration callback")
		}
	}

	// Register the callback in PollerEntry
	callbackID = a.pollerEntry.RegisterCallback(callback)

	a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":    a.config.ClusterName,
		"callbackID": callbackID,
	}).Debug("Registered one-time restoration callback")
}

// checkMetricsServerHealth checks the health of the metrics-server informers
//
// Called when metrics-server is considered available.
// Checks that the API is still available through Discovery.
// If the API is lost → sets metricsServerAvailable = false
//
// Thread-safe: uses a mutex to guard the flag
func (a *MetricsAggregator) checkMetricsServerHealth() {
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()

	// Check the API availability
	available, err := a.checkMetricsServerAPI(ctx)
	if err != nil {
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": a.config.ClusterName,
			"error":   err.Error(),
		}).Warn("Failed to check metrics-server health")
		return
	}

	if !available {
		// The API is lost! Degrade
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": a.config.ClusterName,
		}).Warn("Metrics-server API lost - degrading to requests/limits only")

		// Update the flag (under the write lock)
		a.metricsServerMutex.Lock()
		a.metricsServerAvailable = false
		a.metricsServerMutex.Unlock()

		// Stop the metrics poller
		if a.metricsPoller != nil {
			a.metricsPoller.Stop()
			a.metricsPoller = nil

			a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster": a.config.ClusterName,
			}).Info("Metrics poller stopped - will retry restoration on next health check")
		}

		// Notify SubscriptionManager about the degradation
		// Call the degradation callbacks through PollerEntry
		// SubscriptionManager sends METRICS_DEGRADED to all pod subscriptions
		if a.pollerEntry != nil {
			a.pollerEntry.NotifyDegradation()
		}

		// CRITICAL: clear the usage cache and notify subscribers
		// Clients get updates with zero usage metrics
		// so that stale data does not mislead them
		a.invalidateUsageCache()
	} else {
		// The API is still available
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": a.config.ClusterName,
		}).Debug("Metrics-server health check passed")
	}
}
