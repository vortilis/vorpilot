// Package metrics - prometheus_init.go initializes and registers MetricsCollector metrics.
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// initMetrics initializes all Prometheus metrics.
func (mc *MetricsCollector) initMetrics(namespace string) {
	mc.informersActive = metricGaugeVec(namespace, "informers_active", "Number of active informers by cluster and resource type", []string{"target_cluster", "resource_type", "namespace", "status"})
	mc.subscriptionsTotal = metricGaugeVec(namespace, "subscriptions_total", "Total number of active subscriptions", []string{"target_cluster", "resource_type", "namespace", "status"})
	mc.cacheSizeTotal = metricGaugeVec(namespace, "cache_size_total", "Total number of objects in informer caches", []string{"target_cluster", "resource_type", "namespace"})
	mc.apiRequestsTotal = metricCounterVec(namespace, "api_requests_total", "Total number of API requests", []string{"method", "endpoint", "status"})
	mc.requestDurationHist = metricHistogramVec(namespace, "request_duration_seconds", "Request duration in seconds", prometheus.DefBuckets, []string{"method", "endpoint"})
	mc.errorCount = metricCounterVec(namespace, "errors_total", "Total number of errors", []string{"component", "error_type"})
	mc.goroutineCount = metricGauge(namespace, "goroutines_total", "Number of goroutines")
	mc.memoryUsageBytes = metricGauge(namespace, "memory_usage_bytes", "Memory usage in bytes")
	mc.gcCount = metricGauge(namespace, "gc_count_total", "Total number of GC cycles")
	mc.compressionBytesTotal = metricCounterVec(namespace, "grpc_compression_bytes_total", "Total bytes processed by compression", []string{"type"})
	mc.compressionRatio = metricGauge(namespace, "grpc_compression_ratio", "Current compression ratio (compressed/uncompressed)")
	mc.compressionRequestsTotal = metricCounter(namespace, "grpc_compression_requests_total", "Total number of requests with compression")
	mc.aggregatorsActive = metricGaugeVec(namespace, "aggregators_active", "Number of active metrics aggregators by cluster", []string{"target_cluster", "status"})
	mc.aggregatorNodesTracked = metricGaugeVec(namespace, "aggregator_nodes_tracked", "Number of nodes tracked by metrics aggregator", []string{"target_cluster"})
	mc.aggregatorLastUpdate = metricGaugeVec(namespace, "aggregator_last_update_timestamp_seconds", "Timestamp of last metrics aggregation update", []string{"target_cluster", "node"})
	mc.aggregatorSubscribers = metricGaugeVec(namespace, "aggregator_subscribers_total", "Number of active subscribers to metrics aggregator", []string{"target_cluster"})
	mc.pollerPollsTotal = metricCounterVec(namespace, "metrics_poller_polls_total", "Total number of metrics poll operations", []string{"target_cluster", "status"})
	mc.pollerPollDuration = metricHistogramVec(namespace, "metrics_poller_poll_duration_seconds", "Duration of metrics poll operations", []float64{0.1, 0.5, 1.0, 2.0, 5.0, 10.0}, []string{"target_cluster"})
	mc.pollerErrorsTotal = metricCounterVec(namespace, "metrics_poller_errors_total", "Total number of metrics poller errors", []string{"target_cluster", "type"})
	mc.pollerIntervalSeconds = metricGaugeVec(namespace, "metrics_poller_interval_seconds", "Current polling interval in seconds", []string{"target_cluster"})
	mc.pollerStatus = metricGaugeVec(namespace, "metrics_poller_status", "Status of metrics poller (0=stopped, 1=running, 2=degraded)", []string{"target_cluster"})
	mc.initMetricGroups(namespace)
}

func (mc *MetricsCollector) initMetricGroups(namespace string) {
	mc.phase32Metrics = NewPhase3_2Metrics(namespace)
	mc.phase7Metrics = NewPhase7Metrics(namespace)
	mc.phase9Metrics = NewPhase9Metrics(namespace)
	mc.subscriptionResilienceMetrics = NewSubscriptionResilienceMetrics(namespace)
	mc.eventsMetrics = NewEventsMetrics(namespace)
	mc.sessionMetrics = NewSessionMetrics(namespace)
}

func metricGaugeVec(namespace, name, help string, labels []string) *prometheus.GaugeVec {
	return prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: namespace, Name: name, Help: help}, labels)
}

func metricCounterVec(namespace, name, help string, labels []string) *prometheus.CounterVec {
	return prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: namespace, Name: name, Help: help}, labels)
}

func metricHistogramVec(namespace, name, help string, buckets []float64, labels []string) *prometheus.HistogramVec {
	return prometheus.NewHistogramVec(
		prometheus.HistogramOpts{Namespace: namespace, Name: name, Help: help, Buckets: buckets}, labels,
	)
}

func metricGauge(namespace, name, help string) prometheus.Gauge {
	return prometheus.NewGauge(prometheus.GaugeOpts{Namespace: namespace, Name: name, Help: help})
}

func metricCounter(namespace, name, help string) prometheus.Counter {
	return prometheus.NewCounter(prometheus.CounterOpts{Namespace: namespace, Name: name, Help: help})
}

// Register registers all metrics in the Prometheus registry.
func (mc *MetricsCollector) Register(registry *prometheus.Registry) error {
	metrics := []prometheus.Collector{
		mc.informersActive, mc.subscriptionsTotal, mc.cacheSizeTotal,
		mc.apiRequestsTotal, mc.requestDurationHist, mc.errorCount,
		mc.goroutineCount, mc.memoryUsageBytes, mc.gcCount,
		mc.compressionBytesTotal, mc.compressionRatio, mc.compressionRequestsTotal,
		mc.aggregatorsActive, mc.aggregatorNodesTracked, mc.aggregatorLastUpdate, mc.aggregatorSubscribers,
		mc.pollerPollsTotal, mc.pollerPollDuration, mc.pollerErrorsTotal,
		mc.pollerIntervalSeconds, mc.pollerStatus,
	}
	for _, metric := range metrics {
		if err := registry.Register(metric); err != nil {
			return err
		}
	}
	groups := []interface {
		Register(*prometheus.Registry) error
	}{
		mc.phase32Metrics, mc.phase7Metrics, mc.phase9Metrics,
		mc.subscriptionResilienceMetrics, mc.eventsMetrics, mc.sessionMetrics,
	}
	for _, group := range groups {
		if err := group.Register(registry); err != nil {
			return err
		}
	}
	mc.logger.TypedInfo(logpkg.LogTypeMetrics, "Prometheus metrics registered successfully")
	return nil
}
