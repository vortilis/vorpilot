// Package metrics - prometheus_update.go
//
// Periodic metric-update functions invoked from collectLoop (via
// updateAllMetrics) — they pull current state from informer/subscription/
// aggregator pools and runtime, then Set the corresponding prometheus
// gauges/counters.
//
// - updateInformerMetrics: reads InformerPool.ListAllInformers → informers_active + cache_size_total
// - updateSubscriptionMetrics: reads SubscriptionManager.GetAllSubscriptions → subscriptions_total
// - updateAggregatorMetrics: reads AggregatorPool.ListAggregators → aggregators_active + nodes_tracked + last_update + subscribers
// - updateRuntimeMetrics: Go runtime (goroutines, memory, GC)
//
// Plus local runtime helpers (runtimeStats, getGoroutineCount, getMemoryStats).
package metrics

import (
	"runtime"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// updateInformerMetrics updates the informer metrics.
func (mc *MetricsCollector) updateInformerMetrics() {
	if mc.informerPool == nil {
		return
	}

	// Reset the previous values
	mc.informersActive.Reset()
	mc.cacheSizeTotal.Reset()

	// Get information about all informers
	informers := mc.informerPool.ListAllInformers()

	for _, info := range informers {
		// Pick the namespace label for the metric (empty becomes "cluster-scoped")
		namespace := info.Namespace
		if namespace == "" {
			namespace = "cluster-scoped"
		}

		// Entries can share these labels — per groups hash, projections, one-object
		// entries of a detail page — so values add up; both gauges
		// were reset above.
		mc.informersActive.WithLabelValues(
			info.ClusterName,
			info.ResourceType,
			namespace,
			info.Status.String(),
		).Add(1)

		mc.cacheSizeTotal.WithLabelValues(
			info.ClusterName,
			info.ResourceType,
			namespace,
		).Add(float64(info.CacheSize))
	}

	mc.logger.WithField("informer_count", len(informers)).Debug("Updated informer metrics")
}

// updateSubscriptionMetrics updates the subscription metrics.
func (mc *MetricsCollector) updateSubscriptionMetrics() {
	if mc.subscriptionManager == nil {
		return
	}

	// Reset the previous values
	mc.subscriptionsTotal.Reset()

	// Get information about all subscriptions
	subscriptions := mc.subscriptionManager.GetAllSubscriptions()

	for _, sub := range subscriptions {
		// Pick the namespace label for the metric
		namespace := sub.GetNamespace()
		if namespace == "" {
			namespace = "cluster-scoped"
		}

		// Metric for the total number of subscriptions
		mc.subscriptionsTotal.WithLabelValues(
			sub.GetClusterName(),
			sub.GetResourceType(),
			namespace,
			sub.GetStatus().String(),
		).Inc()
	}

	mc.logger.WithField("subscription_count", len(subscriptions)).Debug("Updated subscription metrics")
}

// updateAggregatorMetrics updates the aggregator metrics.
func (mc *MetricsCollector) updateAggregatorMetrics() {
	if mc.aggregatorPool == nil {
		return
	}

	// Reset the previous values
	mc.aggregatorsActive.Reset()
	mc.aggregatorNodesTracked.Reset()
	mc.aggregatorLastUpdate.Reset()
	mc.aggregatorSubscribers.Reset()

	// Get the list of all aggregators
	clusterNames := mc.aggregatorPool.ListAggregators()

	for _, clusterName := range clusterNames {
		aggregator, exists := mc.aggregatorPool.GetAggregator(clusterName)
		if !exists {
			continue
		}

		// Determine the aggregator status
		status := "stopped"
		if aggregator.IsStarted() {
			status = "running"
		}

		// Metric for active aggregators
		mc.aggregatorsActive.WithLabelValues(
			clusterName,
			status,
		).Set(1)

		// Metric for subscribers (legacy subscriptions removed, always 0)
		mc.aggregatorSubscribers.WithLabelValues(
			clusterName,
		).Set(0)

		// Get the metrics of all nodes for this aggregator
		allMetrics := aggregator.GetAllMetrics()

		// Metric for the number of tracked nodes
		mc.aggregatorNodesTracked.WithLabelValues(
			clusterName,
		).Set(float64(len(allMetrics)))

		// Metric for the last update time of each node
		for nodeName, nodeMetrics := range allMetrics {
			mc.aggregatorLastUpdate.WithLabelValues(
				clusterName,
				nodeName,
			).Set(float64(nodeMetrics.LastUpdated.Unix()))
		}
	}

	mc.logger.WithField("aggregator_count", len(clusterNames)).Debug("Updated aggregator metrics")
}

// updateRuntimeMetrics updates the runtime metrics.
func (mc *MetricsCollector) updateRuntimeMetrics() {
	// Goroutine metrics
	mc.goroutineCount.Set(float64(mc.getGoroutineCount()))

	// Memory metrics
	memStats := mc.getMemoryStats()
	mc.memoryUsageBytes.Set(float64(memStats.alloc))
	mc.gcCount.Set(float64(memStats.numGC))

	mc.logger.TypedDebug(logpkg.LogTypeMetrics, "Updated runtime metrics")
}

// runtimeStats holds runtime statistics.
type runtimeStats struct {
	alloc uint64
	numGC uint32
}

// getGoroutineCount returns the number of goroutines.
func (mc *MetricsCollector) getGoroutineCount() int {
	return runtime.NumGoroutine()
}

// getMemoryStats returns memory statistics.
func (mc *MetricsCollector) getMemoryStats() runtimeStats {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return runtimeStats{
		alloc: m.Alloc,
		numGC: m.NumGC,
	}
}
