// Package informer - pool_metrics.go
//
// Prometheus metrics for InformerPool: collectors, registration, and
// stats update. All metric definitions live here — if you add a metric,
// add it to the PoolMetrics struct, initialize it in NewPoolMetrics, and
// list it in Register so it ships to the registry atomically.
//
// PoolMetrics is wired into the pool via InformerPool.metrics. Accessors
// (RegisterMetrics, GetMetrics) live in pool.go.
package informer

import (
	"fmt"

	"github.com/prometheus/client_golang/prometheus"
)

// PoolMetrics holds the Prometheus metrics for InformerPool
type PoolMetrics struct {
	// ActiveInformers - number of active informers (gauge)
	ActiveInformers prometheus.Gauge

	// StaleInformers - number of informers in the STALE state (gauge)
	StaleInformers prometheus.Gauge

	// TotalCacheSize - total cache size of all informers (gauge)
	TotalCacheSize prometheus.Gauge

	// TTLExecutions - total number of TTL operations executed (counter)
	TTLExecutions prometheus.Counter

	// InformerLifetime - informer lifetime from creation to deletion (histogram)
	InformerLifetime prometheus.Histogram

	// RefCountDistribution - distribution of refCount among informers (histogram)
	RefCountDistribution prometheus.Histogram

	// InformerCacheSize - cache size of individual informers (histogram)
	InformerCacheSize prometheus.Histogram

	// GetOrCreateCalls - number of GetOrCreate calls (counter)
	GetOrCreateCalls prometheus.Counter

	// ReleaseCalls - number of Release calls (counter)
	ReleaseCalls prometheus.Counter
}

// NewPoolMetrics creates a new set of metrics for InformerPool
func NewPoolMetrics() *PoolMetrics {
	return &PoolMetrics{
		ActiveInformers: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "scout_informer_pool_active_informers",
			Help: "Number of active informers in the pool",
		}),
		StaleInformers: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "scout_informer_pool_stale_informers",
			Help: "Number of stale informers in the pool",
		}),
		TotalCacheSize: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "scout_informer_pool_total_cache_size",
			Help: "Total cache size across all informers",
		}),
		TTLExecutions: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "scout_informer_pool_ttl_executions_total",
			Help: "Total number of TTL executions",
		}),
		InformerLifetime: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "scout_informer_lifetime_seconds",
			Help:    "Lifetime of informers from creation to deletion",
			Buckets: []float64{1, 5, 10, 30, 60, 300, 600, 1800, 3600}, // 1s to 1h
		}),
		RefCountDistribution: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "scout_informer_refcount",
			Help:    "Distribution of reference counts among informers",
			Buckets: []float64{0, 1, 2, 5, 10, 20, 50, 100},
		}),
		InformerCacheSize: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "scout_informer_cache_size",
			Help:    "Size of individual informer caches",
			Buckets: []float64{0, 10, 50, 100, 500, 1000, 5000, 10000},
		}),
		GetOrCreateCalls: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "scout_informer_pool_get_or_create_total",
			Help: "Total number of GetOrCreate calls",
		}),
		ReleaseCalls: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "scout_informer_pool_release_total",
			Help: "Total number of Release calls",
		}),
	}
}

// Register registers all metrics in the Prometheus registry
func (m *PoolMetrics) Register(registry prometheus.Registerer) error {
	collectors := []prometheus.Collector{
		m.ActiveInformers,
		m.StaleInformers,
		m.TotalCacheSize,
		m.TTLExecutions,
		m.InformerLifetime,
		m.RefCountDistribution,
		m.InformerCacheSize,
		m.GetOrCreateCalls,
		m.ReleaseCalls,
	}

	for _, collector := range collectors {
		if err := registry.Register(collector); err != nil {
			return fmt.Errorf("failed to register metric: %w", err)
		}
	}

	return nil
}

// UpdateStats updates the metrics from the pool's current state
func (m *PoolMetrics) UpdateStats(stats PoolStats) {
	m.ActiveInformers.Set(float64(stats.ActiveInformers))
	m.StaleInformers.Set(float64(stats.StaleInformers))
	m.TotalCacheSize.Set(float64(stats.TotalCacheSize))
}
