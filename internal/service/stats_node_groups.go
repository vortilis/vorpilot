// stats_node_groups.go implements StatsService.ListNodeGroupLabels and
// GetNodeGroupUsage: the cluster's nodes over time by node labels, from the
// cluster's metrics store (internal/core/metricsstore), for the Node groups tab
// of Cluster Dashboard.
//
// Order and gate as the whole cluster's GetUsageHistory (stats_history.go):
// arguments, the cluster visible and ready, then the caller may list nodes
// across the cluster — the labels and usage of every node are read with the
// cluster's base identity. Where that may not list nodes, the caller's own
// credentials do: they passed the gate.
package service

import (
	"context"
	"maps"
	"slices"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/util/validation"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/metricsstore"
	"vortilis.com/vorpilot/internal/core/nodeprice"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ListNodeGroupLabels returns the labels the cluster's nodes can be grouped by.
func (s *StatsService) ListNodeGroupLabels(ctx context.Context, req *pbv1.ListNodeGroupLabelsRequest) (*pbv1.ListNodeGroupLabelsResponse, error) {
	clusterID := req.GetClusterId()
	if clusterID == "" {
		return nil, status.Error(codes.InvalidArgument, "cluster_id is required")
	}
	nodes, err := s.nodeGroupsReader(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	if s.metricsStore == nil {
		return &pbv1.ListNodeGroupLabelsResponse{Source: pbv1.UsageSource_USAGE_SOURCE_NONE, Reason: metricsstore.ReasonDisabled}, nil
	}
	labels, err := s.metricsStore.NodeLabels(ctx, clusterID, nodes)
	if err != nil {
		return nil, historyError(err)
	}
	response := &pbv1.ListNodeGroupLabelsResponse{NodeStateMetrics: labels.NodeStateMetrics, TooLarge: labels.TooLarge}
	response.Source, response.Reason = usageSource(labels.Status, labels.Reason)
	for _, label := range labels.Labels {
		response.Labels = append(response.Labels, &pbv1.NodeGroupLabel{
			Key: label.Key, Groups: uint32(label.Groups), InMetrics: label.StoreLabel != "",
		})
	}
	return response, nil
}

// GetNodeGroupUsage returns the nodes' usage by the values of node labels.
func (s *StatsService) GetNodeGroupUsage(ctx context.Context, req *pbv1.GetNodeGroupUsageRequest) (*pbv1.GetNodeGroupUsageResponse, error) {
	clusterID := req.GetClusterId()
	window, err := validateNodeGroupRequest(req)
	if err != nil {
		return nil, err
	}
	nodes, err := s.nodeGroupsReader(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	if s.metricsStore == nil {
		return &pbv1.GetNodeGroupUsageResponse{Source: pbv1.UsageSource_USAGE_SOURCE_NONE, Reason: metricsstore.ReasonDisabled}, nil
	}
	groups, err := s.metricsStore.NodeGroups(ctx, clusterID, metricsstore.NodeGroupsRequest{
		Labels: req.GetLabelKeys(), Window: window, Fallback: nodes,
	})
	if err != nil {
		return nil, historyError(err)
	}
	response := nodeGroupsResponse(groups)
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": clusterID, "labels": len(req.GetLabelKeys()), "window": window.String(),
		"source": response.GetSource().String(), "groups": response.GetGroupsTotal(), "missing_labels": len(response.GetMissingLabels()),
		"too_large": response.GetTooLarge(), "partial": response.GetPartial(),
	}).Debug("GetNodeGroupUsage")
	return response, nil
}

// nodeGroupsReader checks the caller (see the file comment) and returns a
// reader of the nodes with its credentials.
func (s *StatsService) nodeGroupsReader(ctx context.Context, clusterID string) (metricsstore.NodeLabelReader, error) {
	if err := s.clusterManager.CheckAccess(ctx, clusterID); err != nil {
		return nil, statsClientError(err, clusterID)
	}
	if err := requireClusterReady(ctx, s.clusterManager, clusterID); err != nil {
		return nil, err
	}
	client, _, err := s.clusterManager.GetCallerClientWithTimeoutAndRequestInfo(ctx, clusterID, s.historyReadTimeout)
	if err != nil {
		return nil, statsClientError(err, clusterID)
	}
	if err := s.clusterNodesGate(ctx, clusterID); err != nil {
		return nil, err
	}
	return metricsstore.NewNodeLabelReader(client), nil
}

// validateNodeGroupRequest checks the arguments before anything is read.
func validateNodeGroupRequest(req *pbv1.GetNodeGroupUsageRequest) (time.Duration, error) {
	keys := req.GetLabelKeys()
	window, known := historyWindows[req.GetWindow()]
	switch {
	case req.GetClusterId() == "":
		return 0, status.Error(codes.InvalidArgument, "cluster_id is required")
	case !known:
		return 0, status.Errorf(codes.InvalidArgument, "unknown window %d", req.GetWindow())
	case len(keys) == 0 || len(keys) > metricsstore.MaxNodeGroupLabels:
		return 0, status.Errorf(codes.InvalidArgument, "label_keys: 1 to %d labels", metricsstore.MaxNodeGroupLabels)
	}
	for i, key := range keys {
		if len(validation.IsQualifiedName(key)) > 0 {
			return 0, status.Errorf(codes.InvalidArgument, "label_keys: %q is not a label key", key)
		}
		if slices.Contains(keys[:i], key) {
			return 0, status.Errorf(codes.InvalidArgument, "label_keys: %q is there twice", key)
		}
	}
	return window, nil
}

// nodeGroupsResponse renders the groups.
func nodeGroupsResponse(groups *metricsstore.NodeGroups) *pbv1.GetNodeGroupUsageResponse {
	history := groups.History
	response := &pbv1.GetNodeGroupUsageResponse{
		MissingLabels: groups.Missing, NodeStateMetrics: groups.NodeStateMetrics,
		GroupsTotal: uint32(history.GroupsTotal), Partial: history.Partial, TooLarge: history.TooLarge, LabelsPending: history.LabelsPending,
	}
	response.Source, response.Reason = usageSource(history.Status, history.Reason)
	if history.Status != metricsstore.StatusStore {
		return response
	}
	response.ClusterCost, response.PricesAsOf = nodeCost(groups.ClusterCost), groups.PricesAsOf
	response.Start = timestamppb.New(history.Start)
	response.StepSeconds = int64(history.Step / time.Second)
	response.Points = uint32(history.Points)
	if history.RequestsSource == metricsstore.RequestsHistory {
		response.RequestsSource = pbv1.UsageRequestsSource_USAGE_REQUESTS_SOURCE_HISTORY
	}
	if !history.LabelsSince.IsZero() {
		response.LabelsSince = timestamppb.New(history.LabelsSince)
	}
	for i, group := range history.Groups {
		out := &pbv1.NodeGroupUsage{
			Values: group.Values, Nodes: uint32(group.Nodes), NodesWithoutUsage: uint32(group.WithoutUsage),
			CostGuessed: group.CostGuessed, PastNodesWithoutPrice: uint32(group.PastUnpriced),
		}
		if i < len(groups.Costs) {
			out.Cost = nodeCost(groups.Costs[i])
		}
		for _, point := range group.CostIncomplete {
			out.CostIncompletePoints = append(out.CostIncompletePoints, uint32(point))
		}
		for _, series := range group.Series {
			out.Series = append(out.Series, usageSeries(series))
		}
		response.Groups = append(response.Groups, out)
	}
	return response
}

// nodeCost renders what nodes cost now; nil when none of them is a cloud's.
func nodeCost(cost *metricsstore.NodeCost) *pbv1.NodeCost {
	if cost == nil {
		return nil
	}
	out := &pbv1.NodeCost{SpotNodes: uint32(cost.Spot)}
	if cost.Priced > 0 {
		out.PerHour = &cost.PerHour
	}
	for _, gap := range slices.Sorted(maps.Keys(cost.Unpriced)) {
		out.Unpriced = append(out.Unpriced, &pbv1.UnpricedNodes{Reason: priceGaps[gap], Nodes: uint32(cost.Unpriced[gap])})
	}
	return out
}

var priceGaps = map[nodeprice.Gap]pbv1.NodePriceGap{
	nodeprice.GapUnknownType: pbv1.NodePriceGap_NODE_PRICE_GAP_UNKNOWN_TYPE,
	nodeprice.GapWindows:     pbv1.NodePriceGap_NODE_PRICE_GAP_WINDOWS,
	nodeprice.GapBilledByPod: pbv1.NodePriceGap_NODE_PRICE_GAP_BILLED_BY_POD,
	nodeprice.GapLocalZone:   pbv1.NodePriceGap_NODE_PRICE_GAP_LOCAL_ZONE,
	nodeprice.GapSpot:        pbv1.NodePriceGap_NODE_PRICE_GAP_SPOT,
	nodeprice.GapGPU:         pbv1.NodePriceGap_NODE_PRICE_GAP_GPU,
}

// usageSource renders a store's status; the reason is a missing store's.
func usageSource(state metricsstore.Status, reason string) (pbv1.UsageSource, string) {
	switch state {
	case metricsstore.StatusNone:
		return pbv1.UsageSource_USAGE_SOURCE_NONE, reason
	case metricsstore.StatusDetecting:
		return pbv1.UsageSource_USAGE_SOURCE_DETECTING, ""
	}
	return pbv1.UsageSource_USAGE_SOURCE_STORE, ""
}
