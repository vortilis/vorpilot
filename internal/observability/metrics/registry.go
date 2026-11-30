// registry.go — the process's one Prometheus registry. The debug
// server and the metrics server both serve it; before, the debug server built
// its own collector and registry, so the application's collector (actions,
// events) and the informer pool metrics were registered nowhere.
package metrics

import (
	"fmt"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/observability/ops"
	"vortilis.com/vorpilot/internal/observability/perf"
)

// NewRegistry builds the registry: Go runtime and process metrics, the
// application collector (nil when metrics are disabled), the informer pool
// metrics, the cache object gauge, the perf counters (level B only when
// perf.SetDetail(true) ran before), the operational metrics (package ops) and
// extra, the process's own collectors. Serve it through WithRole.
func NewRegistry(collector *MetricsCollector, pool *informer.InformerPool, extra ...prometheus.Collector) (*prometheus.Registry, error) {
	registry := prometheus.NewRegistry()
	for _, c := range []prometheus.Collector{
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	} {
		if err := registry.Register(c); err != nil {
			return nil, fmt.Errorf("register runtime metrics: %w", err)
		}
	}
	if collector != nil {
		if err := collector.Register(registry); err != nil {
			return nil, fmt.Errorf("register scout metrics: %w", err)
		}
	}
	if pool != nil {
		if err := pool.RegisterMetrics(registry); err != nil {
			return nil, fmt.Errorf("register informer pool metrics: %w", err)
		}
		if err := registry.Register(&cacheObjectsCollector{pool: pool}); err != nil {
			return nil, fmt.Errorf("register cache object metrics: %w", err)
		}
	}
	for _, c := range perf.Collectors() {
		if err := registry.Register(c); err != nil {
			return nil, fmt.Errorf("register perf metrics: %w", err)
		}
	}
	for _, c := range append(ops.Collectors(), extra...) {
		if err := registry.Register(c); err != nil {
			return nil, fmt.Errorf("register operational metrics: %w", err)
		}
	}
	return registry, nil
}

var cacheObjectsDesc = prometheus.NewDesc(
	"scout_informer_cache_objects",
	"Objects held by informer caches, by resource type (counted when scraped).",
	[]string{"resource"}, nil,
)

var cacheBytesDesc = prometheus.NewDesc(
	"scout_informer_cache_bytes",
	"Wire bytes of the compact objects held by informer caches, by resource type and format (counted when scraped).",
	[]string{"resource", "format"}, nil,
)

var informerEntriesDesc = prometheus.NewDesc(
	"scout_informer_entries",
	"Informer pool entries by identity kind: scout (Scout's own credential), shared (a set of groups, no person), personal, full (every group of the caller), other (an unknown kind); counted when scraped.",
	[]string{"kind"}, nil,
)

var informerHandlersDesc = prometheus.NewDesc(
	"scout_informer_handlers",
	"Event handlers registered on informer caches, by resource type (counted when scraped): growth while subscriptions and aggregators do not grow is a handler left behind.",
	[]string{"resource"}, nil,
)

var podSummariesDesc = prometheus.NewDesc(
	"scout_pod_summaries",
	"Cached compact pods holding a summary for the metrics aggregators (counted when scraped).",
	nil, nil,
)

// cacheObjectsCollector reports the live object count and compact bytes of
// the informer caches, their registered handlers, the pod summaries they hold,
// and the pool's entries per identity kind.
type cacheObjectsCollector struct{ pool *informer.InformerPool }

func (c *cacheObjectsCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- cacheObjectsDesc
	ch <- cacheBytesDesc
	ch <- informerEntriesDesc
	ch <- informerHandlersDesc
	ch <- podSummariesDesc
}

func (c *cacheObjectsCollector) Collect(ch chan<- prometheus.Metric) {
	for kind, n := range c.pool.EntriesByIdentity() {
		ch <- prometheus.MustNewConstMetric(informerEntriesDesc, prometheus.GaugeValue, float64(n), kind)
	}
	for resource, n := range c.pool.HandlersByResource() {
		ch <- prometheus.MustNewConstMetric(informerHandlersDesc, prometheus.GaugeValue, float64(n), resource)
	}
	for resource, n := range c.pool.CacheObjectsByResource() {
		ch <- prometheus.MustNewConstMetric(cacheObjectsDesc, prometheus.GaugeValue, float64(n), resource)
	}
	for key, n := range c.pool.CacheBytesByResource() {
		ch <- prometheus.MustNewConstMetric(cacheBytesDesc, prometheus.GaugeValue, float64(n), key.Resource, key.Format)
	}
	ch <- prometheus.MustNewConstMetric(podSummariesDesc, prometheus.GaugeValue, float64(c.pool.PodSummaryCount()))
}
