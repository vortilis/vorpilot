// stats_node_groups_test.go — the JS shape of GetNodeGroupUsage: as
// GetUsageHistory's, with empty lists as [].
package backend

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestConvertNodeGroupUsageResponse(t *testing.T) {
	raw, err := json.Marshal(convertNodeGroupUsageResponse(&scoutv1.GetNodeGroupUsageResponse{
		Source: scoutv1.UsageSource_USAGE_SOURCE_STORE, Start: timestamppb.New(time.Unix(1000, 0)), LabelsSince: timestamppb.New(time.Unix(1030, 0)),
		StepSeconds: 30, Points: 2, GroupsTotal: 1, NodeStateMetrics: true,
		RequestsSource: scoutv1.UsageRequestsSource_USAGE_REQUESTS_SOURCE_HISTORY,
		Groups: []*scoutv1.NodeGroupUsage{{Values: []string{"blue", ""}, Nodes: 2, Series: []*scoutv1.UsageSeries{
			{Metric: scoutv1.UsageMetric_USAGE_METRIC_CPU_ALLOCATABLE, Values: []float64{0, 8}, Gaps: []uint32{0}},
		}}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"source":"store"`, `"startMs":1000000`, `"labelsSinceMs":1030000`, `"values":["blue",""]`, `"nodes":2`,
		`"metric":"cpu_allocatable","values":[null,8]`, `"requestsSource":"history"`, `"missingLabels":[]`, `"nodeStateMetrics":true`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("missing %s in %s", want, raw)
		}
	}
	missing, _ := json.Marshal(convertNodeGroupUsageResponse(&scoutv1.GetNodeGroupUsageResponse{MissingLabels: []string{"zone"}}))
	if !strings.Contains(string(missing), `"missingLabels":["zone"]`) || !strings.Contains(string(missing), `"groups":[]`) ||
		strings.Contains(string(missing), "labelsSinceMs") {
		t.Errorf("got %s", missing)
	}
}

func TestConvertNodeGroupUsageResponse_Cost(t *testing.T) {
	perHour := 1.5
	raw, _ := json.Marshal(convertNodeGroupUsageResponse(&scoutv1.GetNodeGroupUsageResponse{
		PricesAsOf: "2026-12-17", ClusterCost: &scoutv1.NodeCost{PerHour: &perHour, SpotNodes: 2, Unpriced: []*scoutv1.UnpricedNodes{
			{Reason: scoutv1.NodePriceGap_NODE_PRICE_GAP_BILLED_BY_POD, Nodes: 3},
		}},
		Groups: []*scoutv1.NodeGroupUsage{
			{Cost: &scoutv1.NodeCost{}, CostIncompletePoints: []uint32{4}, CostGuessed: true, PastNodesWithoutPrice: 1,
				Series: []*scoutv1.UsageSeries{{Metric: scoutv1.UsageMetric_USAGE_METRIC_COST, Values: []float64{1.5}}}},
			{},
		},
	}))
	for _, want := range []string{
		`"pricesAsOf":"2026-12-17"`, `"clusterCost":{"perHour":1.5,"spotNodes":2,"unpriced":[{"reason":"billed_by_pod","nodes":3}]}`,
		`"cost":{"spotNodes":0,"unpriced":[]},"costIncompletePoints":[4],"costGuessed":true,"pastNodesWithoutPrice":1`,
		`"metric":"cost","values":[1.5]`, `"series":[],"costIncompletePoints":[]`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("missing %s in %s", want, raw)
		}
	}
	for number, name := range scoutv1.NodePriceGap_name {
		if number != 0 && nodePriceGapNames[scoutv1.NodePriceGap(number)] == "" {
			t.Errorf("%s has no name for JS", name)
		}
	}
}

func TestGetNodeGroupUsage_RefusesUnknownWindow(t *testing.T) {
	if _, err := (&ScoutBackend{}).GetNodeGroupUsage(NodeGroupUsageRequest{ClusterID: "c", LabelKeys: []string{"pool"}, Window: "30d"}); err == nil {
		t.Error("an unknown window must be refused before calling Scout")
	}
}
