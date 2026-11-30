// no_cluster_label_test.go pins that no metric of the process registry
// carries a label named "cluster": monitoring keeps that name for the source
// cluster of a scrape (an external label a Prometheus would not overwrite), so
// Scout names the cluster a series is about target_cluster. The package-level
// collectors are described; the application collector's vectors, whose
// series exist only once recorded, are read in this package's sources.
package metrics

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"vortilis.com/vorpilot/internal/observability/ops"
	"vortilis.com/vorpilot/internal/observability/perf"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

var variableLabels = regexp.MustCompile(`variableLabels: \{([^}]*)\}`)

func TestNoMetricHasAClusterLabel(t *testing.T) {
	perf.SetDetail(true)
	t.Cleanup(func() { perf.SetDetail(false) })
	logger, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	collector := NewMetricsCollector(nil, nil, nil, logger, &Config{Namespace: "scout", Enabled: true})
	collectors := append(append(perf.Collectors(), ops.Collectors()...),
		ops.NewClusterCollector(ops.ClusterSources{}))
	registry := prometheus.NewRegistry()
	if err := collector.Register(registry); err != nil {
		t.Fatal(err)
	}
	descs := make(chan *prometheus.Desc, 4096)
	for _, c := range collectors {
		c.Describe(descs)
	}
	// The application collector's metrics, through the registry's own describe.
	families, err := registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	close(descs)
	for desc := range descs {
		if labels := variableLabels.FindStringSubmatch(desc.String()); labels != nil {
			for _, label := range strings.Split(labels[1], ",") {
				if strings.TrimSpace(label) == "cluster" {
					t.Errorf("%s has a cluster label", desc)
				}
			}
		}
	}
	for _, family := range families {
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "cluster" {
					t.Errorf("%s has a cluster label", family.GetName())
				}
			}
		}
	}
	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range sources {
		if strings.HasSuffix(source, "_test.go") {
			continue
		}
		content, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(content), `"cluster"`) {
			t.Errorf("%s names a \"cluster\" label", source)
		}
	}
}
