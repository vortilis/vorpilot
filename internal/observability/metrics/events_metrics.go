// Package metrics - Prometheus metrics for Events API backpressure observability.
//
// Metric:
//   - scout_events_dropped_total{api_name, reason} — count of events not forwarded
//     to the gRPC consumer by ResilientWatcher (drop paths: ctx_cancelled only,
//     after removing time.After(100ms) silent drop).
package metrics

import "github.com/prometheus/client_golang/prometheus"

// EventsMetrics holds the metrics for Events API backpressure observability.
type EventsMetrics struct {
	DroppedTotal *prometheus.CounterVec
}

// NewEventsMetrics creates the Events API metrics with the given namespace.
func NewEventsMetrics(namespace string) *EventsMetrics {
	return &EventsMetrics{
		DroppedTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "events_dropped_total",
				Help:      "Total events not forwarded to consumer by ResilientWatcher, by API and reason.",
			},
			[]string{"api_name", "reason"},
		),
	}
}

// Register registers all metrics in the Prometheus registry
// (slice-of-collectors pattern — mirrors SubscriptionResilienceMetrics.Register).
func (m *EventsMetrics) Register(registry *prometheus.Registry) error {
	collectors := []prometheus.Collector{
		m.DroppedTotal,
	}
	for _, c := range collectors {
		if err := registry.Register(c); err != nil {
			return err
		}
	}
	return nil
}

// RecordDropped increments the dropped-events counter for (apiName, reason).
func (m *EventsMetrics) RecordDropped(apiName, reason string) {
	m.DroppedTotal.WithLabelValues(apiName, reason).Inc()
}
