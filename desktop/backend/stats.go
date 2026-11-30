// stats.go provides Wails binding for Scout StatsService.
// GetNodeStats fetches node-level kubelet statistics via Scout embedded server.
package backend

import (
	"fmt"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// NodeStatsRequest from frontend
type NodeStatsRequest struct {
	ClusterID string `json:"clusterId"`
	NodeName  string `json:"nodeName"`
}

// NodeStatsResponse to frontend — flattened for easy JS consumption
type NodeStatsResponse struct {
	NodeName string         `json:"nodeName"`
	CPU      NodeCPUStats   `json:"cpu"`
	Memory   NodeMemStats   `json:"memory"`
	Fs       NodeFsStats    `json:"fs"`
	Pods     []PodStatsInfo `json:"pods"`
}

type NodeCPUStats struct {
	UsageNanoCores uint64 `json:"usageNanoCores"`
}

type NodeMemStats struct {
	WorkingSetBytes uint64 `json:"workingSetBytes"`
	AvailableBytes  uint64 `json:"availableBytes"`
}

type NodeFsStats struct {
	UsedBytes      uint64 `json:"usedBytes"`
	CapacityBytes  uint64 `json:"capacityBytes"`
	AvailableBytes uint64 `json:"availableBytes"`
}

type PodStatsInfo struct {
	Name      string            `json:"name"`
	Namespace string            `json:"namespace"`
	Uid       string            `json:"uid"`
	CPU       NodeCPUStats      `json:"cpu"`
	Memory    NodeMemStats      `json:"memory"`
	Volumes   []VolumeStatsInfo `json:"volumes"`
}

type VolumeStatsInfo struct {
	Name         string      `json:"name"`
	PvcName      string      `json:"pvcName,omitempty"`
	PvcNamespace string      `json:"pvcNamespace,omitempty"`
	Fs           NodeFsStats `json:"fs"`
}

// GetNodeStats fetches node kubelet stats via Scout StatsService.
func (b *ScoutBackend) GetNodeStats(req NodeStatsRequest) (*NodeStatsResponse, error) {
	fmt.Printf("[Backend] GetNodeStats: cluster=%s node=%s\n", req.ClusterID, req.NodeName)

	resp, err := b.statsClient.GetNodeStats(b.serverCtx, &scoutv1.GetNodeStatsRequest{
		ClusterId: req.ClusterID,
		NodeName:  req.NodeName,
	})
	if err != nil {
		return nil, fmt.Errorf("GetNodeStats error: %w", err)
	}

	return convertNodeStatsResponse(resp), nil
}

func convertNodeStatsResponse(resp *scoutv1.GetNodeStatsResponse) *NodeStatsResponse {
	result := &NodeStatsResponse{
		Pods: make([]PodStatsInfo, 0, len(resp.GetPods())),
	}

	if node := resp.GetNode(); node != nil {
		result.NodeName = node.GetName()
		if cpu := node.GetCpu(); cpu != nil {
			result.CPU.UsageNanoCores = cpu.GetUsageNanoCores()
		}
		if mem := node.GetMemory(); mem != nil {
			result.Memory.WorkingSetBytes = mem.GetWorkingSetBytes()
			result.Memory.AvailableBytes = mem.GetAvailableBytes()
		}
		if fs := node.GetFs(); fs != nil {
			result.Fs.UsedBytes = fs.GetUsedBytes()
			result.Fs.CapacityBytes = fs.GetCapacityBytes()
			result.Fs.AvailableBytes = fs.GetAvailableBytes()
		}
	}

	for _, pod := range resp.GetPods() {
		podInfo := PodStatsInfo{
			Name:      pod.GetPodRef().GetName(),
			Namespace: pod.GetPodRef().GetNamespace(),
			Uid:       pod.GetPodRef().GetUid(),
		}
		if cpu := pod.GetCpu(); cpu != nil {
			podInfo.CPU.UsageNanoCores = cpu.GetUsageNanoCores()
		}
		if mem := pod.GetMemory(); mem != nil {
			podInfo.Memory.WorkingSetBytes = mem.GetWorkingSetBytes()
			podInfo.Memory.AvailableBytes = mem.GetAvailableBytes()
		}
		for _, vol := range pod.GetVolume() {
			v := VolumeStatsInfo{Name: vol.GetName()}
			if ref := vol.GetPvcRef(); ref != nil {
				v.PvcName = ref.GetName()
				v.PvcNamespace = ref.GetNamespace()
			}
			if fs := vol.GetFs(); fs != nil {
				v.Fs = NodeFsStats{
					UsedBytes:      fs.GetUsedBytes(),
					CapacityBytes:  fs.GetCapacityBytes(),
					AvailableBytes: fs.GetAvailableBytes(),
				}
			}
			podInfo.Volumes = append(podInfo.Volumes, v)
		}
		result.Pods = append(result.Pods, podInfo)
	}

	return result
}
