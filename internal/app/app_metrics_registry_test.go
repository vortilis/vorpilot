// app_metrics_registry_test.go — the process's one registry holds the metrics of
// the packages that keep their own, beside the application collector's: a metric
// registered elsewhere is on no page, and one of the same name in both would
// keep Scout from starting.
package app

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/subscription"
	observabilityMetrics "vortilis.com/vorpilot/internal/observability/metrics"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func TestNewMetricsRegistry_HasTheSubscriptionMetrics(t *testing.T) {
	log, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	collector := observabilityMetrics.NewMetricsCollector(nil, nil, nil, log, &observabilityMetrics.Config{Namespace: "scout", Enabled: true})
	registry, err := newMetricsRegistry(&config.Config{}, collector, &poolDeps{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, own := range subscription.Collectors() {
		if registry.Register(own) == nil {
			t.Errorf("%T was not in the registry", own)
		}
		if err := prometheus.DefaultRegisterer.Register(own); err != nil {
			t.Errorf("%T is in the global registry, which /metrics does not serve: %v", own, err)
		}
		prometheus.DefaultRegisterer.Unregister(own)
	}
}
