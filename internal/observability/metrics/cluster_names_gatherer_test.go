// cluster_names_gatherer_test.go pins the gather-time naming of target_cluster:
// ids become names, names and other labels stay, and a rename that would
// duplicate a series keeps the id.
package metrics

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"vortilis.com/vorpilot/internal/observability/ops"
)

func gatherClusters(t *testing.T, g prometheus.Gatherer, family string) map[string]float64 {
	t.Helper()
	families, err := g.Gather()
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]float64{}
	for _, f := range families {
		if f.GetName() != family {
			continue
		}
		for _, metric := range f.GetMetric() {
			key := ""
			for _, label := range metric.GetLabel() {
				key += label.GetName() + "=" + label.GetValue() + ";"
			}
			values[key] = metric.GetCounter().GetValue()
		}
	}
	return values
}

func TestWithClusterNames(t *testing.T) {
	t.Cleanup(func() { ops.SetClusterNamer(nil) })
	ops.SetClusterNamer(func(id string) string {
		switch id {
		case "id-edge":
			return "edge"
		case "id-twin":
			return "edge" // a second id with the same name: must not duplicate
		}
		return ""
	})
	registry := prometheus.NewRegistry()
	vec := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_actions_total"}, []string{ops.TargetClusterLabel, "action"})
	registry.MustRegister(vec)
	vec.WithLabelValues("id-edge", "drain").Add(2)
	vec.WithLabelValues("id-twin", "drain").Add(3)
	vec.WithLabelValues("prod", "drain").Add(5)  // a direct cluster: id is the name
	vec.WithLabelValues("named", "drain").Add(7) // already a name (ops metrics)

	got := gatherClusters(t, WithClusterNames(registry), "test_actions_total")
	want := map[string]float64{
		"action=drain;target_cluster=edge;":    2,
		"action=drain;target_cluster=id-twin;": 3,
		"action=drain;target_cluster=prod;":    5,
		"action=drain;target_cluster=named;":   7,
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s = %v, want %v (all: %v)", key, got[key], value, got)
		}
	}
	// The registry's own series keep the id: naming is only what is served.
	if raw := gatherClusters(t, registry, "test_actions_total"); raw["action=drain;target_cluster=id-edge;"] != 2 {
		t.Fatalf("the registry changed: %v", raw)
	}
	if WithClusterNames(nil) != nil {
		t.Fatal("nil gatherer")
	}
}
