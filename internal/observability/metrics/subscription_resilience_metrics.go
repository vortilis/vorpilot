// Package metrics - Prometheus metrics for subscription resilience
//
// Metrics for monitoring:
// - Zombie subscription cleanup (failed SendMsg → cleanup)
// - Informer recovery wait (wait before BULK_SYNC)
// - Recovery timeout events
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
)

// SubscriptionResilienceMetrics holds the metrics for subscription resilience.
type SubscriptionResilienceMetrics struct {
	// Zombie subscription cleanup
	ZombieSubscriptionCleanedTotal prometheus.Counter

	// Informer recovery wait
	RecoveryWaitTotal    prometheus.Counter
	RecoveryTimeoutTotal prometheus.Counter
	RecoveryWaitDuration prometheus.Histogram
}

// NewSubscriptionResilienceMetrics creates the subscription resilience metrics.
func NewSubscriptionResilienceMetrics(namespace string) *SubscriptionResilienceMetrics {
	return &SubscriptionResilienceMetrics{
		// Zombie subscription cleanup
		ZombieSubscriptionCleanedTotal: prometheus.NewCounter(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "subscription_zombie_cleaned_total",
				Help:      "Total number of zombie subscriptions cleaned up after SendMsg failure",
			},
		),

		// Informer recovery wait
		RecoveryWaitTotal: prometheus.NewCounter(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "subscription_recovery_wait_total",
				Help:      "Total number of subscriptions that waited for informer recovery",
			},
		),

		RecoveryTimeoutTotal: prometheus.NewCounter(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "subscription_recovery_timeout_total",
				Help:      "Total number of subscriptions that timed out waiting for informer recovery",
			},
		),

		RecoveryWaitDuration: prometheus.NewHistogram(
			prometheus.HistogramOpts{
				Namespace: namespace,
				Name:      "subscription_recovery_wait_seconds",
				Help:      "Time spent waiting for informer recovery before BULK_SYNC",
				Buckets:   []float64{0.1, 0.5, 1, 2, 5, 10},
			},
		),
	}
}

// Register registers all metrics in the Prometheus registry.
func (m *SubscriptionResilienceMetrics) Register(registry *prometheus.Registry) error {
	collectors := []prometheus.Collector{
		m.ZombieSubscriptionCleanedTotal,
		m.RecoveryWaitTotal,
		m.RecoveryTimeoutTotal,
		m.RecoveryWaitDuration,
	}

	for _, collector := range collectors {
		if err := registry.Register(collector); err != nil {
			return err
		}
	}

	return nil
}

// RecordZombieCleanup records a zombie subscription cleanup.
func (m *SubscriptionResilienceMetrics) RecordZombieCleanup() {
	m.ZombieSubscriptionCleanedTotal.Inc()
}

// RecordRecoveryWaitStart records the start of a recovery wait.
func (m *SubscriptionResilienceMetrics) RecordRecoveryWaitStart() {
	m.RecoveryWaitTotal.Inc()
}

// RecordRecoveryTimeout records a timeout while waiting for recovery.
func (m *SubscriptionResilienceMetrics) RecordRecoveryTimeout() {
	m.RecoveryTimeoutTotal.Inc()
}

// RecordRecoveryWaitDuration records the recovery wait time.
func (m *SubscriptionResilienceMetrics) RecordRecoveryWaitDuration(seconds float64) {
	m.RecoveryWaitDuration.Observe(seconds)
}
