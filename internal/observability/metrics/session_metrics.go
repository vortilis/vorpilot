// Package metrics — session_metrics.go
//
// Prometheus metrics for session lifecycle observability.
// Mirrors the SubscriptionResilienceMetrics pattern.
//
// Three metrics under the scout namespace:
//   - scout_session_count{type}            — Gauge, live registered sessions.
//   - scout_session_age_seconds{type}      — Histogram, lifetime at unregister.
//   - scout_session_reaped_total{reason}   — Counter, reap events by reason.
//
// Observed at SessionManager.Register / Unregister / reapOnce boundaries via
// package-level hooks in internal/core/session — see WireSessionHooks below.
//
// Histogram bucket choice — covers the default session TTLs:
//
//	exec default 30m = 1800s (bucket boundary).
//	PF   default 8h  = 28800s (bucket boundary).
//
// Prometheus histograms use `le` semantics, so a session reaped at exactly
// 1800s lands in the le=1800 bucket correctly. Wider edges (1s, 86400s =
// 24h) give headroom for both fast churn (proxy reconnects) and long-running
// leaks without over-partitioning.
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"

	"vortilis.com/vorpilot/internal/core/session"
)

// SessionMetrics bundles the session-lifecycle metrics.
type SessionMetrics struct {
	Count       *prometheus.GaugeVec
	AgeSeconds  *prometheus.HistogramVec
	ReapedTotal *prometheus.CounterVec
}

// NewSessionMetrics constructs the metrics with the supplied namespace
// (typically "scout"). Final names are scout_session_<suffix>.
func NewSessionMetrics(namespace string) *SessionMetrics {
	return &SessionMetrics{
		Count: prometheus.NewGaugeVec(
			prometheus.GaugeOpts{
				Namespace: namespace,
				Name:      "session_count",
				Help:      "Number of currently-registered sessions in SessionManager, by type.",
			},
			[]string{"type"},
		),
		AgeSeconds: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: namespace,
				Name:      "session_age_seconds",
				Help:      "Lifetime of sessions at unregister time, in seconds.",
				Buckets:   []float64{1, 10, 60, 300, 900, 1800, 3600, 10800, 28800, 86400},
			},
			[]string{"type"},
		),
		ReapedTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "session_reaped_total",
				Help:      "Total sessions reaped by the TTL reaper, by reason.",
			},
			[]string{"reason"},
		),
	}
}

// Register attaches collectors to the supplied registry.
func (m *SessionMetrics) Register(registry *prometheus.Registry) error {
	for _, c := range []prometheus.Collector{m.Count, m.AgeSeconds, m.ReapedTotal} {
		if err := registry.Register(c); err != nil {
			return err
		}
	}
	return nil
}

// WireSessionHooks wires SessionManager's package-level hooks to this metrics
// bundle. Called by NewDebugServer (the owner of the MetricsCollector instance
// whose collectors are actually registered to ds.metricsRegistry and served by
// /metrics — this is the ONLY correct wiring point, because only that
// instance's collectors are served) once before any session-lifecycle event fires.
//
// Observed at: Register (Inc count), Unregister (Dec count + Observe age),
// reapOnce (Add to ReapedTotal, count argument precomputed per-reason).
//
// The three session closures below satisfy the non-blocking/bounded-allocation
// invariant documented on session.SetMetricHooks: each call is a hashmap
// lookup in prometheus's internal label cache (first call per label tuple
// allocates a curry pair, then caches; subsequent calls return the cached
// labelled metric and Inc()/Observe()/Add() become atomic counter updates).
// Label cardinality is tiny (type: 2 values, reason: 2 values) so warmup
// completes after ≤ 4 events and steady-state is pure atomic work.
//
// Pre-warming the known label combinations during wiring is intentionally
// NOT done here: the 4 first-call allocations happen under sm.mu.Lock() and
// are O(μs); adding pre-warm complexity to save a 4-event warmup is not
// worth the extra code path. If this ever becomes measurable, pre-warm at
// the top of WireSessionHooks before calling session.SetMetricHooks.
func (m *SessionMetrics) WireSessionHooks() {
	session.SetMetricHooks(
		func(t string) {
			m.Count.WithLabelValues(t).Inc()
		},
		func(t string, ageSeconds float64) {
			m.Count.WithLabelValues(t).Dec()
			m.AgeSeconds.WithLabelValues(t).Observe(ageSeconds)
		},
		func(reason string, n int) {
			m.ReapedTotal.WithLabelValues(reason).Add(float64(n))
		},
	)
}
