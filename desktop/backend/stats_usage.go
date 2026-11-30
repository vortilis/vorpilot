// stats_usage.go provides the Wails binding of StatsService.GetClusterUsage:
// the cluster's node CPU / memory / disk and PVC fill from a
// metrics store Scout finds in the cluster. Flattened for JS like stats.go;
// each optional pair is omitted when the store does not cover it, so the
// frontend reads that node from kubelet. Shapes match
// frontend/src/services/adapters/types-stats.ts (ClusterUsageResponse).
package backend

import (
	"fmt"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// ClusterUsageResponse to frontend.
type ClusterUsageResponse struct {
	Source           string             `json:"source"` // none | store | detecting
	Reason           string             `json:"reason"`
	Store            *MetricsStoreRef   `json:"store,omitempty"`
	NodesHidden      bool               `json:"nodesHidden"`
	CPUMemoryFamily  string             `json:"cpuMemoryFamily"` // cadvisor | node_exporter | ""
	Nodes            []ClusterNodeUsage `json:"nodes"`
	PvcFamilyPresent bool               `json:"pvcFamilyPresent"`
	PvcsHidden       bool               `json:"pvcsHidden"`
	Pvcs             []ClusterPvcUsage  `json:"pvcs"`
}

// MetricsStoreRef names the store a response came from.
type MetricsStoreRef struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Service   string `json:"service"`
}

// ClusterNodeUsage is one node; pairs are omitted when not covered.
type ClusterNodeUsage struct {
	Name            string  `json:"name"`
	CPUNanoCores    *uint64 `json:"cpuNanoCores,omitempty"`
	MemoryBytes     *uint64 `json:"memoryBytes,omitempty"`
	FsUsedBytes     *uint64 `json:"fsUsedBytes,omitempty"`
	FsCapacityBytes *uint64 `json:"fsCapacityBytes,omitempty"`
}

// ClusterPvcUsage is one PersistentVolumeClaim's fill.
type ClusterPvcUsage struct {
	Namespace     string `json:"namespace"`
	Name          string `json:"name"`
	UsedBytes     uint64 `json:"usedBytes"`
	CapacityBytes uint64 `json:"capacityBytes"`
}

// GetClusterUsage fetches the cluster's usage from its metrics store via Scout.
func (b *ScoutBackend) GetClusterUsage(clusterID string) (*ClusterUsageResponse, error) {
	resp, err := b.statsClient.GetClusterUsage(b.serverCtx, &scoutv1.GetClusterUsageRequest{ClusterId: clusterID})
	if err != nil {
		return nil, fmt.Errorf("GetClusterUsage error: %w", err)
	}
	return convertClusterUsageResponse(resp), nil
}

func convertClusterUsageResponse(resp *scoutv1.GetClusterUsageResponse) *ClusterUsageResponse {
	result := &ClusterUsageResponse{
		Source:           usageSourceName(resp.GetSource()),
		Reason:           resp.GetReason(),
		NodesHidden:      resp.GetNodesHidden(),
		CPUMemoryFamily:  usageFamilyName(resp.GetCpuMemoryFamily()),
		Nodes:            make([]ClusterNodeUsage, 0, len(resp.GetNodes())),
		PvcFamilyPresent: resp.GetPvcFamilyPresent(),
		PvcsHidden:       resp.GetPvcsHidden(),
		Pvcs:             make([]ClusterPvcUsage, 0, len(resp.GetPvcs())),
	}
	if store := resp.GetStore(); store != nil {
		result.Store = &MetricsStoreRef{Kind: store.GetKind(), Namespace: store.GetNamespace(), Service: store.GetService()}
	}
	for _, node := range resp.GetNodes() {
		result.Nodes = append(result.Nodes, ClusterNodeUsage{
			Name:            node.GetName(),
			CPUNanoCores:    node.CpuUsageNanoCores,
			MemoryBytes:     node.MemoryUsageBytes,
			FsUsedBytes:     node.FsUsedBytes,
			FsCapacityBytes: node.FsCapacityBytes,
		})
	}
	for _, pvc := range resp.GetPvcs() {
		result.Pvcs = append(result.Pvcs, ClusterPvcUsage{
			Namespace: pvc.GetNamespace(), Name: pvc.GetName(),
			UsedBytes: pvc.GetUsedBytes(), CapacityBytes: pvc.GetCapacityBytes(),
		})
	}
	return result
}

func usageSourceName(source scoutv1.UsageSource) string {
	switch source {
	case scoutv1.UsageSource_USAGE_SOURCE_STORE:
		return "store"
	case scoutv1.UsageSource_USAGE_SOURCE_DETECTING:
		return "detecting"
	default:
		return "none"
	}
}

func usageFamilyName(family scoutv1.UsageFamily) string {
	switch family {
	case scoutv1.UsageFamily_USAGE_FAMILY_CADVISOR:
		return "cadvisor"
	case scoutv1.UsageFamily_USAGE_FAMILY_NODE_EXPORTER:
		return "node_exporter"
	default:
		return ""
	}
}
