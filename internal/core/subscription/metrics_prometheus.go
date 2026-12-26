// Package subscription - Prometheus metrics for subscription resilience
//
// Package-level metrics for zombie subscription cleanup and bulk sync cycles,
// used directly from this package. The process that runs subscriptions puts
// Collectors into its registry; nothing goes to Prometheus' global one, which
// /metrics does not serve.
package subscription

import (
	"github.com/prometheus/client_golang/prometheus"
)

// Package-level metrics for subscription resilience
var (
	// Zombie subscription cleanup
	subscriptionZombieCleanedTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Namespace: "scout",
		Name:      "subscription_zombie_cleaned_total",
		Help:      "Total number of zombie subscriptions cleaned up after SendMsg failure",
	})

	// Unified bulk sync cycle metrics
	bulkSyncCycleTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "scout",
		Name:      "bulk_sync_cycle_total",
		Help:      "Total number of bulk sync cycles by trigger type",
	}, []string{"trigger", "status"}) // trigger: initial, recovery; status: success, failed

	bulkSyncCycleDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "scout",
		Name:      "bulk_sync_cycle_duration_seconds",
		Help:      "Duration of bulk sync cycles",
		Buckets:   []float64{0.1, 0.5, 1, 2, 5, 10, 30, 60},
	}, []string{"trigger", "status"})
)

// Collectors returns this package's metrics for the process's registry.
func Collectors() []prometheus.Collector {
	return []prometheus.Collector{subscriptionZombieCleanedTotal, bulkSyncCycleTotal, bulkSyncCycleDuration}
}
