// stats_usage_test.go — the per-caller cut of a shared metrics-store result:
// nodes and the store's name only with the nodes view, PVCs by
// readable namespace, hidden PVCs on an unknown review, the statuses.
package service

import (
	"context"
	"testing"
	"time"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/metricsstore"
)

func storeResult() *metricsstore.Result {
	return &metricsstore.Result{
		Status:          metricsstore.StatusStore,
		Endpoint:        metricsstore.Endpoint{Kind: metricsstore.KindPrometheus, Namespace: "monitoring", Service: "prometheus-operated"},
		CPUMemoryFamily: metricsstore.FamilyNodeExporter,
		Nodes: map[string]metricsstore.NodeUsage{
			"node-a": {CPUNanoCores: 1, MemoryBytes: 2, HasCPUMemory: true, FSUsedBytes: 3, FSCapacityBytes: 4, HasFS: true},
			"node-b": {FSUsedBytes: 5, FSCapacityBytes: 6, HasFS: true},
		},
		PVCFamily: true,
		PVCs: []metricsstore.PVCUsage{
			{Namespace: "team-a", Name: "db", UsedBytes: 1, CapacityBytes: 2},
			{Namespace: "team-b", Name: "cache", UsedBytes: 3, CapacityBytes: 4},
		},
		CollectedAt: time.Unix(1_800_000_000, 0),
	}
}

func TestUsageResponse_FullView(t *testing.T) {
	response := usageResponse(storeResult(), usageView{nodes: true, pvcAll: true})
	if response.GetSource() != pbv1.UsageSource_USAGE_SOURCE_STORE || response.GetStore().GetService() != "prometheus-operated" ||
		response.GetCpuMemoryFamily() != pbv1.UsageFamily_USAGE_FAMILY_NODE_EXPORTER || len(response.GetPvcs()) != 2 {
		t.Fatalf("got %+v", response)
	}
	nodes := map[string]*pbv1.ClusterNodeUsage{}
	for _, node := range response.GetNodes() {
		nodes[node.GetName()] = node
	}
	if nodes["node-a"].CpuUsageNanoCores == nil || nodes["node-b"].CpuUsageNanoCores != nil || nodes["node-b"].FsUsedBytes == nil {
		t.Fatalf("pairs must be set only where covered: %+v", nodes)
	}
}

func TestUsageResponse_NodesHiddenKeepsStoreDetailsBack(t *testing.T) {
	response := usageResponse(storeResult(), usageView{pvcNamespaces: map[string]bool{"team-a": true}})
	if !response.GetNodesHidden() || len(response.GetNodes()) != 0 || response.GetStore() != nil {
		t.Fatalf("a caller without the nodes view gets no node data and no store name: %+v", response)
	}
	if len(response.GetPvcs()) != 1 || response.GetPvcs()[0].GetNamespace() != "team-a" || !response.GetPvcFamilyPresent() {
		t.Fatalf("PVCs of readable namespaces only: %+v", response.GetPvcs())
	}
}

func TestUsageResponse_PVCsHiddenFailsClosed(t *testing.T) {
	response := usageResponse(storeResult(), usageView{nodes: true, pvcsHidden: true})
	if !response.GetPvcsHidden() || len(response.GetPvcs()) != 0 {
		t.Fatalf("an unknown review must hide every PVC: %+v", response)
	}
}

func TestUsageResponse_Statuses(t *testing.T) {
	none := usageResponse(&metricsstore.Result{Status: metricsstore.StatusNone, Reason: metricsstore.ReasonNotFound}, usageView{nodes: true})
	if none.GetSource() != pbv1.UsageSource_USAGE_SOURCE_NONE || none.GetReason() != metricsstore.ReasonNotFound || len(none.GetNodes()) != 0 {
		t.Fatalf("none: %+v", none)
	}
	detecting := usageResponse(&metricsstore.Result{Status: metricsstore.StatusDetecting}, usageView{nodes: true})
	if detecting.GetSource() != pbv1.UsageSource_USAGE_SOURCE_DETECTING {
		t.Fatalf("detecting: %+v", detecting)
	}
}

// TestUsageView_WithoutRegistryReadsAsScout: no access registry (Server CE,
// an unlicensed Server) — the caller reads clusters as Scout does.
func TestUsageView_WithoutRegistryReadsAsScout(t *testing.T) {
	svc := &StatsService{}
	view := svc.usageView(context.Background(), "prod")
	if !view.nodes || !view.pvcAll || view.pvcsHidden {
		t.Fatalf("got %+v", view)
	}
}

func TestGetClusterUsage_RequiresClusterID(t *testing.T) {
	if _, err := (&StatsService{}).GetClusterUsage(context.Background(), &pbv1.GetClusterUsageRequest{}); err == nil {
		t.Fatal("an empty cluster_id must be refused")
	}
}
