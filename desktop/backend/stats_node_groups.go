// stats_node_groups.go provides the Wails bindings of StatsService's node
// groups: the labels the cluster's nodes can be grouped by, and their usage
// over a window by those labels, for the Node groups tab of Cluster Dashboard.
// Flattened for JS like stats_history.go. Shapes match
// frontend/src/services/adapters/types-stats.ts (NodeGroupLabelsResponse,
// NodeGroupUsageResponse).
package backend

import (
	"fmt"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// NodeGroupLabelsResponse to frontend.
type NodeGroupLabelsResponse struct {
	Source           string           `json:"source"` // none | store | detecting
	Reason           string           `json:"reason"`
	NodeStateMetrics bool             `json:"nodeStateMetrics"`
	Labels           []NodeGroupLabel `json:"labels"`
	TooLarge         bool             `json:"tooLarge"`
}

// NodeGroupLabel is one label of the cluster's nodes.
type NodeGroupLabel struct {
	Key       string `json:"key"`
	Groups    uint32 `json:"groups"`
	InMetrics bool   `json:"inMetrics"`
}

// NodeGroupUsageRequest from frontend. Window is "1h" | "6h" | "24h" | "7d".
type NodeGroupUsageRequest struct {
	ClusterID string   `json:"clusterId"`
	LabelKeys []string `json:"labelKeys"`
	Window    string   `json:"window"`
}

// NodeGroupUsageResponse to frontend.
type NodeGroupUsageResponse struct {
	Source           string           `json:"source"` // none | store | detecting
	Reason           string           `json:"reason"`
	MissingLabels    []string         `json:"missingLabels"`
	NodeStateMetrics bool             `json:"nodeStateMetrics"`
	StartMs          int64            `json:"startMs"`
	StepSeconds      int64            `json:"stepSeconds"`
	Points           uint32           `json:"points"`
	Groups           []NodeGroupUsage `json:"groups"`
	GroupsTotal      uint32           `json:"groupsTotal"`
	LabelsSinceMs    *int64           `json:"labelsSinceMs,omitempty"`
	RequestsSource   string           `json:"requestsSource"` // history | ""
	Partial          bool             `json:"partial"`
	TooLarge         bool             `json:"tooLarge"`
	LabelsPending    bool             `json:"labelsPending"`
	ClusterCost      *NodeCost        `json:"clusterCost,omitempty"`
	PricesAsOf       string           `json:"pricesAsOf"` // "2026-12-17"; "" for no prices
}

// NodeGroupUsage is the nodes that share the values of the labels.
type NodeGroupUsage struct {
	Values                []string      `json:"values"`
	Nodes                 uint32        `json:"nodes"`
	NodesWithoutUsage     uint32        `json:"nodesWithoutUsage"`
	Series                []UsageSeries `json:"series"`
	Cost                  *NodeCost     `json:"cost,omitempty"`
	CostIncompletePoints  []uint32      `json:"costIncompletePoints"`
	CostGuessed           bool          `json:"costGuessed"`
	PastNodesWithoutPrice uint32        `json:"pastNodesWithoutPrice"`
}

// NodeCost is what nodes are estimated to cost now, USD per hour; PerHour is
// left out when no node has a price.
type NodeCost struct {
	PerHour   *float64        `json:"perHour,omitempty"`
	SpotNodes uint32          `json:"spotNodes"`
	Unpriced  []UnpricedNodes `json:"unpriced"`
}

// UnpricedNodes counts nodes without a price. Reason is unknown_type | windows
// | billed_by_pod | local_zone | spot | gpu.
type UnpricedNodes struct {
	Reason string `json:"reason"`
	Nodes  uint32 `json:"nodes"`
}

var nodePriceGapNames = map[scoutv1.NodePriceGap]string{
	scoutv1.NodePriceGap_NODE_PRICE_GAP_UNKNOWN_TYPE:  "unknown_type",
	scoutv1.NodePriceGap_NODE_PRICE_GAP_WINDOWS:       "windows",
	scoutv1.NodePriceGap_NODE_PRICE_GAP_BILLED_BY_POD: "billed_by_pod",
	scoutv1.NodePriceGap_NODE_PRICE_GAP_LOCAL_ZONE:    "local_zone",
	scoutv1.NodePriceGap_NODE_PRICE_GAP_SPOT:          "spot",
	scoutv1.NodePriceGap_NODE_PRICE_GAP_GPU:           "gpu",
}

func convertNodeCost(cost *scoutv1.NodeCost) *NodeCost {
	if cost == nil {
		return nil
	}
	out := &NodeCost{PerHour: cost.PerHour, SpotNodes: cost.GetSpotNodes(), Unpriced: make([]UnpricedNodes, 0, len(cost.GetUnpriced()))}
	for _, nodes := range cost.GetUnpriced() {
		out.Unpriced = append(out.Unpriced, UnpricedNodes{Reason: nodePriceGapNames[nodes.GetReason()], Nodes: nodes.GetNodes()})
	}
	return out
}

// ListNodeGroupLabels fetches the labels of the cluster's nodes via Scout.
func (b *ScoutBackend) ListNodeGroupLabels(clusterID string) (*NodeGroupLabelsResponse, error) {
	resp, err := b.statsClient.ListNodeGroupLabels(b.serverCtx, &scoutv1.ListNodeGroupLabelsRequest{ClusterId: clusterID})
	if err != nil {
		return nil, fmt.Errorf("ListNodeGroupLabels error: %w", err)
	}
	result := &NodeGroupLabelsResponse{
		Source: usageSourceName(resp.GetSource()), Reason: resp.GetReason(), NodeStateMetrics: resp.GetNodeStateMetrics(),
		Labels: make([]NodeGroupLabel, 0, len(resp.GetLabels())), TooLarge: resp.GetTooLarge(),
	}
	for _, label := range resp.GetLabels() {
		result.Labels = append(result.Labels, NodeGroupLabel{Key: label.GetKey(), Groups: label.GetGroups(), InMetrics: label.GetInMetrics()})
	}
	return result, nil
}

// GetNodeGroupUsage fetches the nodes' usage by label via Scout.
func (b *ScoutBackend) GetNodeGroupUsage(req NodeGroupUsageRequest) (*NodeGroupUsageResponse, error) {
	window, ok := usageWindows[req.Window]
	if !ok {
		return nil, fmt.Errorf("GetNodeGroupUsage error: window %q is not supported", req.Window)
	}
	resp, err := b.statsClient.GetNodeGroupUsage(b.serverCtx, &scoutv1.GetNodeGroupUsageRequest{
		ClusterId: req.ClusterID, LabelKeys: req.LabelKeys, Window: window,
	})
	if err != nil {
		return nil, fmt.Errorf("GetNodeGroupUsage error: %w", err)
	}
	return convertNodeGroupUsageResponse(resp), nil
}

func convertNodeGroupUsageResponse(resp *scoutv1.GetNodeGroupUsageResponse) *NodeGroupUsageResponse {
	result := &NodeGroupUsageResponse{
		Source:           usageSourceName(resp.GetSource()),
		Reason:           resp.GetReason(),
		MissingLabels:    append([]string{}, resp.GetMissingLabels()...),
		NodeStateMetrics: resp.GetNodeStateMetrics(),
		StepSeconds:      resp.GetStepSeconds(),
		Points:           resp.GetPoints(),
		Groups:           make([]NodeGroupUsage, 0, len(resp.GetGroups())),
		GroupsTotal:      resp.GetGroupsTotal(),
		RequestsSource:   usageRequestsSourceName(resp.GetRequestsSource()),
		Partial:          resp.GetPartial(),
		TooLarge:         resp.GetTooLarge(),
		LabelsPending:    resp.GetLabelsPending(),
		ClusterCost:      convertNodeCost(resp.GetClusterCost()),
		PricesAsOf:       resp.GetPricesAsOf(),
	}
	if start := resp.GetStart(); start != nil {
		result.StartMs = start.AsTime().UnixMilli()
	}
	if since := resp.GetLabelsSince(); since != nil {
		ms := since.AsTime().UnixMilli()
		result.LabelsSinceMs = &ms
	}
	for _, group := range resp.GetGroups() {
		result.Groups = append(result.Groups, NodeGroupUsage{
			Values: append([]string{}, group.GetValues()...), Nodes: group.GetNodes(), NodesWithoutUsage: group.GetNodesWithoutUsage(),
			Series: convertUsageSeries(group.GetSeries()),
			Cost:   convertNodeCost(group.GetCost()), CostIncompletePoints: append([]uint32{}, group.GetCostIncompletePoints()...),
			CostGuessed: group.GetCostGuessed(), PastNodesWithoutPrice: group.GetPastNodesWithoutPrice(),
		})
	}
	return result
}
