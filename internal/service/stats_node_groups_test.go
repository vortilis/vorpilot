// stats_node_groups_test.go — who may call the node groups' RPCs (a hidden
// cluster: the visibility tests), their arguments, and the rendering of what
// the store answers.
package service

import (
	"context"
	"math"
	"net/http"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/metricsstore"
	"vortilis.com/vorpilot/internal/core/nodeprice"
	"vortilis.com/vorpilot/internal/kubernetes/access"
)

// groupsStore answers the node groups only, and counts the calls.
type groupsStore struct {
	refusingUsageStore
	calls int
}

func (s *groupsStore) NodeLabels(context.Context, string, metricsstore.NodeLabelReader) (*metricsstore.NodeLabels, error) {
	s.calls++
	return &metricsstore.NodeLabels{Status: metricsstore.StatusStore}, nil
}

func (s *groupsStore) NodeGroups(context.Context, string, metricsstore.NodeGroupsRequest) (*metricsstore.NodeGroups, error) {
	s.calls++
	return &metricsstore.NodeGroups{History: &metricsstore.History{Status: metricsstore.StatusStore}}, nil
}

func TestNodeGroups_NeedPermissionToListNodes(t *testing.T) {
	for name, allowed := range map[string]bool{"may list nodes": true, "may not": false} {
		t.Run(name, func(t *testing.T) {
			svc, _, cm, clusterID := newStatsServiceWithTransport(t, &fakeRoundTripper{statusCode: http.StatusOK})
			cm.RecordProbeResult(clusterID, nil)
			registry := access.NewRegistry(&reviewBackend{clusterWide: map[string]bool{"nodes": allowed}}, access.Config{}, visLogger(t))
			t.Cleanup(registry.Stop)
			store := &groupsStore{refusingUsageStore: refusingUsageStore{t}}
			svc.SetMetricsStore(store, registry)

			_, labelsErr := svc.ListNodeGroupLabels(context.Background(), &pbv1.ListNodeGroupLabelsRequest{ClusterId: clusterID})
			_, usageErr := svc.GetNodeGroupUsage(context.Background(), &pbv1.GetNodeGroupUsageRequest{ClusterId: clusterID, LabelKeys: []string{"pool"}})
			want, wantCalls := codes.PermissionDenied, 0
			if allowed {
				want, wantCalls = codes.OK, 2
			}
			if status.Code(labelsErr) != want || status.Code(usageErr) != want || store.calls != wantCalls {
				t.Fatalf("labels %v, usage %v, the store asked %d times", labelsErr, usageErr, store.calls)
			}
		})
	}
}

func TestValidateNodeGroupRequest(t *testing.T) {
	request := func(cluster string, window pbv1.UsageWindow, keys ...string) *pbv1.GetNodeGroupUsageRequest {
		return &pbv1.GetNodeGroupUsageRequest{ClusterId: cluster, LabelKeys: keys, Window: window}
	}
	hour := pbv1.UsageWindow_USAGE_WINDOW_HOUR
	window, err := validateNodeGroupRequest(request("c", pbv1.UsageWindow_USAGE_WINDOW_DAY, "cloud.google.com/gke-nodepool", "zone"))
	if err != nil || window != 24*time.Hour {
		t.Fatalf("got %s, %v", window, err)
	}
	for name, req := range map[string]*pbv1.GetNodeGroupUsageRequest{
		"no cluster":          request("", hour, "pool"),
		"no label":            request("c", hour),
		"too many labels":     request("c", hour, "a", "b", "c", "d"),
		"the same label":      request("c", hour, "pool", "pool"),
		"not a label key":     request("c", hour, `pool"}) or vector(1`),
		"a window of no kind": request("c", pbv1.UsageWindow(99), "pool"),
	} {
		if _, err := validateNodeGroupRequest(req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: got %v, want InvalidArgument", name, err)
		}
	}
}

func TestNodeGroupsResponse_Cost(t *testing.T) {
	response := nodeGroupsResponse(&metricsstore.NodeGroups{
		ClusterCost: &metricsstore.NodeCost{PerHour: 3, Priced: 2, Spot: 1, Unpriced: map[nodeprice.Gap]int{nodeprice.GapGPU: 1, nodeprice.GapWindows: 2}},
		Costs:       []*metricsstore.NodeCost{{Unpriced: map[nodeprice.Gap]int{nodeprice.GapWindows: 2}}, nil},
		PricesAsOf:  "2026-12-17",
		History: &metricsstore.History{Status: metricsstore.StatusStore, Groups: []metricsstore.NodeGroup{
			{Values: []string{"windows"}, CostIncomplete: []int{3}, CostGuessed: true, PastUnpriced: 4}, {Values: []string{"gone"}},
		}},
	})
	cluster, windows := response.GetClusterCost(), response.GetGroups()[0]
	if cluster.GetPerHour() != 3 || cluster.GetSpotNodes() != 1 || len(cluster.GetUnpriced()) != 2 || response.GetPricesAsOf() != "2026-12-17" ||
		cluster.GetUnpriced()[0].GetReason() != pbv1.NodePriceGap_NODE_PRICE_GAP_WINDOWS || cluster.GetUnpriced()[0].GetNodes() != 2 {
		t.Fatalf("cluster: %+v", cluster)
	}
	if windows.GetCost() == nil || windows.GetCost().PerHour != nil {
		t.Errorf("an unknown cost is not a zero one: %+v", windows.GetCost())
	}
	if windows.GetCostIncompletePoints()[0] != 3 || !windows.GetCostGuessed() || windows.GetPastNodesWithoutPrice() != 4 {
		t.Errorf("group: %+v", windows)
	}
	if response.GetGroups()[1].GetCost() != nil {
		t.Error("a group with no nodes now costs nothing to speak of")
	}
	for gap := nodeprice.GapUnknownType; gap <= nodeprice.GapGPU; gap++ {
		if priceGaps[gap] == pbv1.NodePriceGap_NODE_PRICE_GAP_UNSPECIFIED {
			t.Errorf("gap %d has no name in the API", gap)
		}
	}
}

func TestNodeGroupsResponse(t *testing.T) {
	response := nodeGroupsResponse(&metricsstore.NodeGroups{NodeStateMetrics: true, History: &metricsstore.History{
		Status: metricsstore.StatusStore, Start: time.Unix(1000, 0), Step: 30 * time.Second, Points: 2,
		GroupsTotal: 70, LabelsSince: time.Unix(1030, 0), RequestsSource: metricsstore.RequestsHistory,
		Groups: []metricsstore.NodeGroup{{Values: []string{"blue", ""}, Nodes: 3, Series: []metricsstore.Series{
			{Metric: metricsstore.MetricCPUAllocatable, Values: []float64{math.NaN(), 8}},
			{Metric: metricsstore.MetricMemoryAllocatable, Values: []float64{math.NaN(), 9}},
		}}},
	}})
	group := response.GetGroups()[0]
	series := group.GetSeries()
	if response.GetSource() != pbv1.UsageSource_USAGE_SOURCE_STORE || response.GetGroupsTotal() != 70 || response.GetStepSeconds() != 30 ||
		response.GetLabelsSince().AsTime().Unix() != 1030 || group.GetNodes() != 3 || len(group.GetValues()) != 2 ||
		response.GetRequestsSource() != pbv1.UsageRequestsSource_USAGE_REQUESTS_SOURCE_HISTORY {
		t.Fatalf("got %+v", response)
	}
	if series[0].GetMetric() != pbv1.UsageMetric_USAGE_METRIC_CPU_ALLOCATABLE || series[0].GetGaps()[0] != 0 || series[0].GetValues()[1] != 8 ||
		series[1].GetMetric() != pbv1.UsageMetric_USAGE_METRIC_MEMORY_ALLOCATABLE {
		t.Fatalf("series: %+v", series)
	}

	if response.GetClusterCost() != nil || group.GetCost() != nil {
		t.Fatalf("off a cloud nothing is said of the cost: %+v", response)
	}

	missing := nodeGroupsResponse(&metricsstore.NodeGroups{Missing: []string{"zone"}, History: &metricsstore.History{Status: metricsstore.StatusStore}})
	if missing.GetSource() != pbv1.UsageSource_USAGE_SOURCE_STORE || missing.GetMissingLabels()[0] != "zone" || missing.GetNodeStateMetrics() {
		t.Fatalf("missing: %+v", missing)
	}
	none := nodeGroupsResponse(&metricsstore.NodeGroups{History: &metricsstore.History{Status: metricsstore.StatusNone, Reason: "not_found"}})
	if none.GetSource() != pbv1.UsageSource_USAGE_SOURCE_NONE || none.GetReason() != "not_found" || none.GetStart() != nil {
		t.Fatalf("none: %+v", none)
	}
}
