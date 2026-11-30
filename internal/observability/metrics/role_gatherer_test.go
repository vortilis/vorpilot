// role_gatherer_test.go pins that WithRole labels every metric of the
// registry with the process role and keeps a role a metric already has.
package metrics

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

func TestWithRole(t *testing.T) {
	registry := prometheus.NewRegistry()
	plain := prometheus.NewCounter(prometheus.CounterOpts{Name: "test_plain_total", Help: "h"})
	own := prometheus.NewCounter(prometheus.CounterOpts{Name: "test_own_total", Help: "h", ConstLabels: prometheus.Labels{"role": "own"}})
	registry.MustRegister(plain, own)
	plain.Inc()
	own.Inc()

	families, err := WithRole(registry, "worker").Gather()
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]string{}
	for _, family := range families {
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == RoleLabel {
					roles[family.GetName()] = label.GetValue()
				}
			}
		}
	}
	if roles["test_plain_total"] != "worker" || roles["test_own_total"] != "own" {
		t.Fatalf("roles = %v", roles)
	}
	if WithRole(registry, "") != prometheus.Gatherer(registry) {
		t.Fatal("an empty role must leave the registry as it is")
	}
}
