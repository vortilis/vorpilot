// Package metrics - Prometheus metrics for the degradation/restoration flow
//
// Metrics for monitoring:
// - Degradation events (metrics-server unavailable)
// - Restoration events (metrics-server restored)
// - Bulk restoration performance
// - METRICS_UPDATE events throughput
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
)

// Phase3_2Metrics holds the metrics for the degradation/restoration flow.
type Phase3_2Metrics struct {
	// Degradation/Restoration events
	MetricsDegradationTotal *prometheus.CounterVec
	MetricsRestorationTotal *prometheus.CounterVec

	// Restoration performance
	RestorationDurationSeconds *prometheus.HistogramVec
	RestorationPodsTotal       *prometheus.CounterVec

	// METRICS_UPDATE events
	MetricsUpdateEventsTotal    *prometheus.CounterVec
	MetricsUpdateLatencySeconds *prometheus.HistogramVec

	// Change detection stats
	ChangeDetectionChecksTotal   *prometheus.CounterVec
	ChangeDetectionTriggersTotal *prometheus.CounterVec

	// Current status
	MetricsServerHealthStatus *prometheus.GaugeVec
}

// NewPhase3_2Metrics creates the degradation/restoration metrics.
func NewPhase3_2Metrics(namespace string) *Phase3_2Metrics {
	return &Phase3_2Metrics{
		// Degradation/Restoration events
		MetricsDegradationTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "metrics_degradation_total",
				Help:      "Total number of metrics degradation events (metrics-server unavailable)",
			},
			[]string{"target_cluster"},
		),

		MetricsRestorationTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "metrics_restoration_total",
				Help:      "Total number of metrics restoration events (metrics-server restored)",
			},
			[]string{"target_cluster"},
		),

		// Restoration performance
		RestorationDurationSeconds: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: namespace,
				Name:      "metrics_restoration_duration_seconds",
				Help:      "Duration of bulk metrics restoration (METRICS_RESTORED + METRICS_UPDATE batch)",
				Buckets:   []float64{0.1, 0.5, 1.0, 2.0, 3.0, 5.0, 10.0}, // Up to 10 seconds
			},
			[]string{"target_cluster"},
		),

		RestorationPodsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "metrics_restoration_pods_total",
				Help:      "Total number of pods restored during metrics restoration",
			},
			[]string{"target_cluster"},
		),

		// METRICS_UPDATE events
		MetricsUpdateEventsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "metrics_update_events_total",
				Help:      "Total number of METRICS_UPDATE events sent",
			},
			[]string{"target_cluster", "namespace"},
		),

		MetricsUpdateLatencySeconds: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: namespace,
				Name:      "metrics_update_latency_seconds",
				Help:      "Latency from metrics poll to METRICS_UPDATE event sent",
				Buckets:   []float64{0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1.0}, // Up to 1 second
			},
			[]string{"target_cluster"},
		),

		// Change detection stats
		ChangeDetectionChecksTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "change_detection_checks_total",
				Help:      "Total number of change detection checks performed",
			},
			[]string{"target_cluster", "result"}, // result: triggered, skipped_threshold, skipped_debounce
		),

		ChangeDetectionTriggersTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "change_detection_triggers_total",
				Help:      "Total number of change detection triggers (>10% change)",
			},
			[]string{"target_cluster", "resource_type"}, // resource_type: cpu, memory
		),

		// Current status
		MetricsServerHealthStatus: prometheus.NewGaugeVec(
			prometheus.GaugeOpts{
				Namespace: namespace,
				Name:      "metrics_server_health_status",
				Help:      "Current metrics-server health status (1=healthy, 0=degraded)",
			},
			[]string{"target_cluster"},
		),
	}
}

// Register registers all metrics in the Prometheus registry.
func (m *Phase3_2Metrics) Register(registry *prometheus.Registry) error {
	collectors := []prometheus.Collector{
		m.MetricsDegradationTotal,
		m.MetricsRestorationTotal,
		m.RestorationDurationSeconds,
		m.RestorationPodsTotal,
		m.MetricsUpdateEventsTotal,
		m.MetricsUpdateLatencySeconds,
		m.ChangeDetectionChecksTotal,
		m.ChangeDetectionTriggersTotal,
		m.MetricsServerHealthStatus,
	}

	for _, collector := range collectors {
		if err := registry.Register(collector); err != nil {
			return err
		}
	}

	return nil
}

// RecordDegradation records a degradation event.
func (m *Phase3_2Metrics) RecordDegradation(cluster string) {
	m.MetricsDegradationTotal.WithLabelValues(cluster).Inc()
	m.MetricsServerHealthStatus.WithLabelValues(cluster).Set(0)
}

// RecordRestoration records a restoration event with its performance metrics.
func (m *Phase3_2Metrics) RecordRestoration(cluster string, durationSeconds float64, podsCount int) {
	m.MetricsRestorationTotal.WithLabelValues(cluster).Inc()
	m.RestorationDurationSeconds.WithLabelValues(cluster).Observe(durationSeconds)
	m.RestorationPodsTotal.WithLabelValues(cluster).Add(float64(podsCount))
	m.MetricsServerHealthStatus.WithLabelValues(cluster).Set(1)
}

// RecordMetricsUpdate records a METRICS_UPDATE event.
func (m *Phase3_2Metrics) RecordMetricsUpdate(cluster, namespace string, latencySeconds float64) {
	m.MetricsUpdateEventsTotal.WithLabelValues(cluster, namespace).Inc()
	m.MetricsUpdateLatencySeconds.WithLabelValues(cluster).Observe(latencySeconds)
}

// RecordChangeDetectionCheck records a change detection check.
func (m *Phase3_2Metrics) RecordChangeDetectionCheck(cluster, result string) {
	m.ChangeDetectionChecksTotal.WithLabelValues(cluster, result).Inc()
}

// RecordChangeDetectionTrigger records a change detection trigger.
func (m *Phase3_2Metrics) RecordChangeDetectionTrigger(cluster, resourceType string) {
	m.ChangeDetectionTriggersTotal.WithLabelValues(cluster, resourceType).Inc()
}
