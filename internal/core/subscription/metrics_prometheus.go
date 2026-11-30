// Package subscription - Prometheus metrics for subscription resilience
//
// Package-level metrics for:
// - Zombie subscription cleanup
//
// These metrics are used directly from the subscription package, without
// passing a MetricsCollector through dependency injection.
//
// Stale Cache Fix
package subscription

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Package-level metrics for subscription resilience
var (
	// Zombie subscription cleanup
	subscriptionZombieCleanedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Namespace: "scout",
		Name:      "subscription_zombie_cleaned_total",
		Help:      "Total number of zombie subscriptions cleaned up after SendMsg failure",
	})

	// Unified bulk sync cycle metrics
	bulkSyncCycleTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: "scout",
		Name:      "bulk_sync_cycle_total",
		Help:      "Total number of bulk sync cycles by trigger type",
	}, []string{"trigger", "status"}) // trigger: initial, recovery; status: success, failed

	bulkSyncCycleDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "scout",
		Name:      "bulk_sync_cycle_duration_seconds",
		Help:      "Duration of bulk sync cycles",
		Buckets:   []float64{0.1, 0.5, 1, 2, 5, 10, 30, 60},
	}, []string{"trigger", "status"})
)
