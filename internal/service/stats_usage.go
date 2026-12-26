// stats_usage.go implements StatsService.GetClusterUsage: the
// cluster's usage from its metrics store (internal/core/metricsstore), one
// result per cluster read with the cluster's base identity, cut down per
// caller here:
//
//  1. the cluster must exist and be visible to the caller — the
//     same check and errors as GetNodeStats, before any cached data is read;
//  2. node data and the store's name only to a caller who may list nodes
//     across the cluster;
//  3. PVCs only from namespaces where the caller may list PVCs. This filter
//     fails closed: a review that cannot answer now hides every PVC, because
//     the data was read with Scout's identity and nothing downstream would
//     refuse it (unlike a poller reading with the kubeconfig user, whose reads
//     the API server checks).
//
// "No scope applies to the caller" (no access registry, or no extension acting
// as the caller) means the caller reads clusters as Scout does, so it sees
// everything Scout read. A registry of Scout's own credential reviews with the
// kubeconfig user.
package service

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/runtime/schema"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/metricsstore"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

var (
	usageNodesGVR = schema.GroupVersionResource{Version: "v1", Resource: "nodes"}
	usagePVCsGVR  = schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumeclaims"}
)

// UsageStore is what GetClusterUsage, GetUsageHistory and the node groups read
// (*metricsstore.Store): one shared result per cluster, object histories, and
// the nodes by their labels.
type UsageStore interface {
	Get(ctx context.Context, clusterID string) *metricsstore.Result
	History(ctx context.Context, clusterID string, req metricsstore.HistoryRequest) (*metricsstore.History, error)
	NodeLabels(ctx context.Context, clusterID string, fallback metricsstore.NodeLabelReader) (*metricsstore.NodeLabels, error)
	NodeGroups(ctx context.Context, clusterID string, req metricsstore.NodeGroupsRequest) (*metricsstore.NodeGroups, error)
}

// SetMetricsStore wires the metrics-store source and the access registry
// that filters it. Call before serving. A nil store answers "disabled".
func (s *StatsService) SetMetricsStore(store UsageStore, registry *access.Registry) {
	s.metricsStore = store
	s.accessRegistry = registry
}

// SetHistoryReadTimeout bounds the caller's read of an object for its usage
// history (SCOUT_METRICS_STORE_HISTORY_READ_TIMEOUT). Call before serving.
func (s *StatsService) SetHistoryReadTimeout(timeout time.Duration) {
	s.historyReadTimeout = timeout
}

// GetClusterUsage returns what the caller may see of the cluster's usage.
func (s *StatsService) GetClusterUsage(ctx context.Context, req *pbv1.GetClusterUsageRequest) (*pbv1.GetClusterUsageResponse, error) {
	clusterID := req.GetClusterId()
	if clusterID == "" {
		return nil, status.Error(codes.InvalidArgument, "cluster_id is required")
	}
	// Visibility first: a hidden cluster is refused like an absent one,
	// before the shared result — read with no caller identity — is touched.
	// Then the order of GetNodeStats: not ready, then unknown.
	if err := s.clusterManager.CheckAccess(ctx, clusterID); err != nil {
		return nil, statsClientError(err, clusterID)
	}
	if err := requireClusterReady(ctx, s.clusterManager, clusterID); err != nil {
		return nil, err
	}
	if _, err := s.clusterManager.GetCallerRestConfig(ctx, clusterID); err != nil {
		return nil, statsClientError(err, clusterID)
	}
	if s.metricsStore == nil {
		return &pbv1.GetClusterUsageResponse{Source: pbv1.UsageSource_USAGE_SOURCE_NONE, Reason: metricsstore.ReasonDisabled}, nil
	}
	result := s.metricsStore.Get(ctx, clusterID)
	view := s.usageView(ctx, clusterID)
	response := usageResponse(result, view)
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": clusterID, "source": response.GetSource().String(), "reason": response.GetReason(),
		"nodes": len(response.GetNodes()), "pvcs": len(response.GetPvcs()), "nodes_hidden": response.GetNodesHidden(),
	}).Debug("GetClusterUsage")
	return response, nil
}

// usageView is what one caller may see of a cluster-wide result.
type usageView struct {
	nodes         bool
	pvcsHidden    bool
	pvcAll        bool
	pvcNamespaces map[string]bool
}

// usageView decides the caller's view (see the file comment).
func (s *StatsService) usageView(ctx context.Context, clusterID string) usageView {
	registry := s.accessRegistry
	if registry == nil || !registry.CallerScoped(ctx) {
		return usageView{nodes: true, pvcAll: true}
	}
	scope, release := registry.Acquire(ctx, clusterID)
	defer release()
	if scope == nil {
		// The caller reads under its own identity but no scope could be had
		// (shutting down, cluster just removed): show nothing rather than all.
		return usageView{pvcsHidden: true}
	}
	// A short bound: a caller whose scope is not evaluated yet
	// gets no PVCs this time rather than a request held for a minute; the
	// evaluation goes on and serves the next poll.
	ctx, cancel := context.WithTimeout(ctx, registry.Config().SingleTimeout)
	defer cancel()
	var view usageView
	if allowed, known := scope.ClusterWideList(ctx, usageNodesGVR); allowed && known {
		view.nodes = true
	}
	allowed, known := scope.ClusterWideList(ctx, usagePVCsGVR)
	switch {
	case !known:
		view.pvcsHidden = true
	case allowed:
		view.pvcAll = true
	default:
		namespaces, err := scope.ReadableNamespaces(ctx, usagePVCsGVR)
		if err != nil {
			view.pvcsHidden = true
			break
		}
		view.pvcNamespaces = make(map[string]bool, len(namespaces))
		for _, namespace := range namespaces {
			view.pvcNamespaces[namespace] = true
		}
	}
	return view
}

// usageResponse renders a result for one view.
func usageResponse(result *metricsstore.Result, view usageView) *pbv1.GetClusterUsageResponse {
	response := &pbv1.GetClusterUsageResponse{NodesHidden: !view.nodes, PvcsHidden: view.pvcsHidden}
	if !result.CollectedAt.IsZero() {
		response.CollectedAt = timestamppb.New(result.CollectedAt)
	}
	switch result.Status {
	case metricsstore.StatusDetecting:
		response.Source = pbv1.UsageSource_USAGE_SOURCE_DETECTING
		return response
	case metricsstore.StatusNone:
		response.Source = pbv1.UsageSource_USAGE_SOURCE_NONE
		response.Reason = result.Reason
		return response
	}
	response.Source = pbv1.UsageSource_USAGE_SOURCE_STORE
	if view.nodes {
		response.Store = &pbv1.MetricsStoreRef{
			Kind: string(result.Endpoint.Kind), Namespace: result.Endpoint.Namespace, Service: result.Endpoint.Service,
		}
		response.CpuMemoryFamily = usageFamily(result.CPUMemoryFamily)
		response.Nodes = make([]*pbv1.ClusterNodeUsage, 0, len(result.Nodes))
		for name, usage := range result.Nodes {
			node := &pbv1.ClusterNodeUsage{Name: name}
			if usage.HasCPUMemory {
				node.CpuUsageNanoCores, node.MemoryUsageBytes = &usage.CPUNanoCores, &usage.MemoryBytes
			}
			if usage.HasFS {
				node.FsUsedBytes, node.FsCapacityBytes = &usage.FSUsedBytes, &usage.FSCapacityBytes
			}
			response.Nodes = append(response.Nodes, node)
		}
	}
	response.PvcFamilyPresent = result.PVCFamily
	if view.pvcsHidden {
		return response
	}
	for _, claim := range result.PVCs {
		if !view.pvcAll && !view.pvcNamespaces[claim.Namespace] {
			continue
		}
		response.Pvcs = append(response.Pvcs, &pbv1.ClusterPvcUsage{
			Namespace: claim.Namespace, Name: claim.Name, UsedBytes: claim.UsedBytes, CapacityBytes: claim.CapacityBytes,
		})
	}
	return response
}

func usageFamily(family metricsstore.Family) pbv1.UsageFamily {
	switch family {
	case metricsstore.FamilyCAdvisor:
		return pbv1.UsageFamily_USAGE_FAMILY_CADVISOR
	case metricsstore.FamilyNodeExporter:
		return pbv1.UsageFamily_USAGE_FAMILY_NODE_EXPORTER
	default:
		return pbv1.UsageFamily_USAGE_FAMILY_UNSPECIFIED
	}
}
