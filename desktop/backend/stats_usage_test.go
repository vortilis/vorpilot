// stats_usage_test.go — the JS shape of GetClusterUsage: enums as
// strings, uncovered pairs omitted, empty lists as [] not null.
package backend

import (
	"encoding/json"
	"strings"
	"testing"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestConvertClusterUsageResponse(t *testing.T) {
	cpu, mem := uint64(450_000_000), uint64(4_000_000_000)
	resp := &scoutv1.GetClusterUsageResponse{
		Source:          scoutv1.UsageSource_USAGE_SOURCE_STORE,
		Store:           &scoutv1.MetricsStoreRef{Kind: "prometheus", Namespace: "monitoring", Service: "prometheus-operated"},
		CpuMemoryFamily: scoutv1.UsageFamily_USAGE_FAMILY_NODE_EXPORTER,
		Nodes: []*scoutv1.ClusterNodeUsage{
			{Name: "node-a", CpuUsageNanoCores: &cpu, MemoryUsageBytes: &mem},
		},
		PvcFamilyPresent: true,
		Pvcs:             []*scoutv1.ClusterPvcUsage{{Namespace: "team-a", Name: "db", UsedBytes: 1, CapacityBytes: 2}},
	}
	raw, err := json.Marshal(convertClusterUsageResponse(resp))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{`"source":"store"`, `"cpuMemoryFamily":"node_exporter"`, `"cpuNanoCores":450000000`, `"kind":"prometheus"`, `"namespace":"team-a"`} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %s in %s", want, text)
		}
	}
	if strings.Contains(text, "fsUsedBytes") {
		t.Errorf("an uncovered pair must be omitted: %s", text)
	}

	empty, _ := json.Marshal(convertClusterUsageResponse(&scoutv1.GetClusterUsageResponse{Source: scoutv1.UsageSource_USAGE_SOURCE_NONE, Reason: "not_found"}))
	if !strings.Contains(string(empty), `"nodes":[]`) || !strings.Contains(string(empty), `"pvcs":[]`) || !strings.Contains(string(empty), `"source":"none"`) {
		t.Fatalf("empty lists must be [] and source none: %s", empty)
	}
}
