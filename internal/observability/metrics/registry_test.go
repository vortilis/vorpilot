// registry_test.go — the process registry holds runtime, application,
// pool and perf metrics without name clashes, and level B only when enabled.
package metrics

import (
	"errors"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/observability/perf"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func gatheredNames(t *testing.T, registry *prometheus.Registry) map[string]bool {
	t.Helper()
	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	names := make(map[string]bool, len(families))
	for _, f := range families {
		names[f.GetName()] = true
	}
	return names
}

func TestNewRegistry_RuntimeApplicationAndPerfMetrics(t *testing.T) {
	perf.SetDetail(false)
	logger, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	pool := informer.NewInformerPool(nil, nil, logger)
	collector := NewMetricsCollector(pool, nil, nil, logger, nil)
	registry, err := NewRegistry(collector, pool)
	if err != nil {
		t.Fatalf("NewRegistry (no name clashes between collector, pool and perf metrics): %v", err)
	}
	perf.CacheReads.WithLabelValues("pods", perf.ReadPodSummaries).Inc()

	names := gatheredNames(t, registry)
	for _, want := range []string{
		"go_goroutines", "go_memstats_heap_inuse_bytes", "scout_cache_reads_total",
		"scout_informer_pool_active_informers", "scout_informer_pool_get_or_create_total",
	} {
		if !names[want] {
			t.Errorf("registry lacks %s", want)
		}
	}
}

func TestNewRegistry_LevelBOnlyWhenDetailIsOn(t *testing.T) {
	t.Cleanup(func() { perf.SetDetail(false) })

	perf.SetDetail(false)
	off, err := NewRegistry(nil, nil)
	if err != nil {
		t.Fatalf("NewRegistry (detail off): %v", err)
	}
	if err := off.Register(perf.InformerListDuration); err != nil {
		t.Fatalf("level B must not be registered with detail off: %v", err)
	}

	perf.SetDetail(true)
	on, err := NewRegistry(nil, nil)
	if err != nil {
		t.Fatalf("NewRegistry (detail on): %v", err)
	}
	var already prometheus.AlreadyRegisteredError
	if err := on.Register(perf.InformerListDuration); !errors.As(err, &already) {
		t.Fatalf("level B must be registered with detail on, Register returned %v", err)
	}
}
