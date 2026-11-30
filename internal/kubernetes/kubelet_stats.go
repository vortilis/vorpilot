// kubelet_stats.go implements KubeletStatsClient — stateless client for
// retrieving node statistics from kubelet via Kubernetes API Server proxy.
// Each call = real API Server → kubelet round-trip. No caching (RBAC isolation:
// caller credentials are proxied, caching would bypass per-user authorization).
package kubernetes

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"

	"google.golang.org/protobuf/types/known/timestamppb"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// Error types
// ============================================================================

// KubeletStatsErrorCode classifies kubelet stats errors for gRPC mapping.
type KubeletStatsErrorCode int

const (
	// ErrNodeNotFound indicates the node does not exist in the cluster.
	ErrNodeNotFound KubeletStatsErrorCode = iota
	// ErrPermissionDenied indicates the caller lacks nodes/proxy RBAC permission.
	ErrPermissionDenied
	// ErrKubeletUnavailable indicates the kubelet is not responding.
	ErrKubeletUnavailable
	// ErrTimeout indicates the request timed out.
	ErrTimeout
	// ErrInternal indicates an unexpected error. Cause keeps the transport,
	// tunnel or API error so the service can still classify it.
	ErrInternal
	// ErrUnauthorized indicates the API server rejected Scout's own
	// credentials (HTTP 401). It is not an RBAC denial: callers map it with
	// k8sstatus.UnauthorizedCode, never to PermissionDenied.
	ErrUnauthorized
)

// KubeletStatsError is a classified error from kubelet stats retrieval.
type KubeletStatsError struct {
	Code    KubeletStatsErrorCode
	Message string
	Cause   error
}

func (e *KubeletStatsError) Error() string { return e.Message }
func (e *KubeletStatsError) Unwrap() error { return e.Cause }

// ============================================================================
// Client
// ============================================================================

// KubeletStatsClient is a stateless client for retrieving node statistics
// from kubelet via Kubernetes API Server proxy. Thread-safe.
type KubeletStatsClient struct {
	logger *logpkg.Logger
	config *config.KubeletStatsConfig

	// Observability counters (atomic, for debug endpoint)
	totalRequests atomic.Int64
	totalErrors   atomic.Int64
	lastRequestAt atomic.Int64 // unix timestamp (seconds)
}

// KubeletStatsDebugInfo contains observability counters for the debug endpoint.
type KubeletStatsDebugInfo struct {
	TotalRequests int64
	TotalErrors   int64
	LastRequestAt time.Time
}

// NewKubeletStatsClient creates a new stateless KubeletStatsClient.
func NewKubeletStatsClient(logger *logpkg.Logger, cfg *config.KubeletStatsConfig) *KubeletStatsClient {
	return &KubeletStatsClient{
		logger: logger,
		config: cfg,
	}
}

// GetDebugInfo returns observability counters for the debug endpoint.
func (c *KubeletStatsClient) GetDebugInfo() KubeletStatsDebugInfo {
	ts := c.lastRequestAt.Load()
	var lastAt time.Time
	if ts > 0 {
		lastAt = time.Unix(ts, 0)
	}
	return KubeletStatsDebugInfo{
		TotalRequests: c.totalRequests.Load(),
		TotalErrors:   c.totalErrors.Load(),
		LastRequestAt: lastAt,
	}
}

// GetNodeStats retrieves node statistics from kubelet via API Server proxy.
// clientset must be obtained from ClusterManager.GetClientForContext() using caller credentials.
func (c *KubeletStatsClient) GetNodeStats(ctx context.Context, clientset kubernetes.Interface, nodeName string) (*pbv1.GetNodeStatsResponse, error) {
	c.totalRequests.Add(1)
	c.lastRequestAt.Store(time.Now().Unix())

	c.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"node": nodeName,
	}).Info("Fetching kubelet stats")

	// Apply kubelet-specific timeout (subset of RequestTimeout applied by caller)
	kubeletCtx, cancel := context.WithTimeout(ctx, c.config.KubeletTimeout)
	defer cancel()

	// Call kubelet /stats/summary via API Server node proxy
	// GET /api/v1/nodes/<name>/proxy/stats/summary
	result := clientset.CoreV1().RESTClient().Get().
		Resource("nodes").
		Name(nodeName).
		SubResource("proxy", "stats", "summary").
		Do(kubeletCtx)

	if err := result.Error(); err != nil {
		c.totalErrors.Add(1)
		classified := c.classifyError(ctx, err, nodeName)
		c.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"node":  nodeName,
			"error": classified.Error(),
		}).Error("Kubelet stats failed")
		return nil, classified
	}

	rawBytes, err := result.Raw()
	if err != nil {
		c.totalErrors.Add(1)
		c.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"node":  nodeName,
			"error": err.Error(),
		}).Error("Failed to read kubelet stats response")
		return nil, &KubeletStatsError{Code: ErrInternal, Message: "failed to read response: " + err.Error(), Cause: err}
	}

	c.logger.TypedDebugf(logpkg.LogTypeKubernetes, "Response: %d bytes", len(rawBytes))

	var summary kubeletStatsSummary
	if err := json.Unmarshal(rawBytes, &summary); err != nil {
		c.totalErrors.Add(1)
		c.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"node":  nodeName,
			"error": err.Error(),
		}).Error("Failed to parse kubelet stats JSON")
		return nil, &KubeletStatsError{Code: ErrInternal, Message: "failed to parse kubelet stats: " + err.Error(), Cause: err}
	}

	resp := toProto(&summary)

	c.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"node": nodeName,
		"pods": len(resp.GetPods()),
	}).Info("Kubelet stats fetched")

	return resp, nil
}

// classifyError maps kubernetes API errors to KubeletStatsError codes.
func (c *KubeletStatsClient) classifyError(ctx context.Context, err error, nodeName string) *KubeletStatsError {
	if ctx.Err() == context.DeadlineExceeded || ctx.Err() == context.Canceled {
		return &KubeletStatsError{Code: ErrTimeout, Message: "kubelet stats request timed out", Cause: err}
	}
	if apierrors.IsNotFound(err) {
		return &KubeletStatsError{Code: ErrNodeNotFound, Message: "node not found: " + nodeName, Cause: err}
	}
	if apierrors.IsForbidden(err) {
		return &KubeletStatsError{Code: ErrPermissionDenied, Message: "permission denied: nodes/proxy", Cause: err}
	}
	if apierrors.IsUnauthorized(err) {
		return &KubeletStatsError{Code: ErrUnauthorized, Message: "cluster rejected the credentials: " + err.Error(), Cause: err}
	}
	if apierrors.IsServiceUnavailable(err) {
		return &KubeletStatsError{Code: ErrKubeletUnavailable, Message: "kubelet unavailable on node: " + nodeName, Cause: err}
	}
	return &KubeletStatsError{Code: ErrInternal, Message: "internal error: " + err.Error(), Cause: err}
}

// ============================================================================
// Kubelet JSON structures (mirrors k8s.io/kubelet/pkg/apis/stats/v1alpha1)
// ============================================================================

type kubeletStatsSummary struct {
	Node kubeletNodeStats  `json:"node"`
	Pods []kubeletPodStats `json:"pods"`
}

type kubeletNodeStats struct {
	NodeName         string                  `json:"nodeName"`
	StartTime        time.Time               `json:"startTime"`
	CPU              *kubeletCPUStats        `json:"cpu"`
	Memory           *kubeletMemoryStats     `json:"memory"`
	Fs               *kubeletFsStats         `json:"fs"`
	Network          *kubeletNetworkStats    `json:"network"`
	Runtime          *kubeletRuntimeStats    `json:"runtime"`
	Rlimit           *kubeletRlimitStats     `json:"rlimit"`
	SystemContainers []kubeletContainerStats `json:"systemContainers"`
	Swap             *kubeletSwapStats       `json:"swap"`
}

type kubeletCPUStats struct {
	Time                 time.Time `json:"time"`
	UsageNanoCores       *uint64   `json:"usageNanoCores"`
	UsageCoreNanoSeconds *uint64   `json:"usageCoreNanoSeconds"`
}

type kubeletMemoryStats struct {
	Time            time.Time `json:"time"`
	AvailableBytes  *uint64   `json:"availableBytes"`
	UsageBytes      *uint64   `json:"usageBytes"`
	WorkingSetBytes *uint64   `json:"workingSetBytes"`
	RSSBytes        *uint64   `json:"rssBytes"`
	PageFaults      *uint64   `json:"pageFaults"`
	MajorPageFaults *uint64   `json:"majorPageFaults"`
}

type kubeletFsStats struct {
	Time           time.Time `json:"time"`
	CapacityBytes  *uint64   `json:"capacityBytes"`
	UsedBytes      *uint64   `json:"usedBytes"`
	AvailableBytes *uint64   `json:"availableBytes"`
	Inodes         *uint64   `json:"inodes"`
	InodesUsed     *uint64   `json:"inodesUsed"`
	InodesFree     *uint64   `json:"inodesFree"`
}

type kubeletNetworkStats struct {
	Time       time.Time               `json:"time"`
	Name       string                  `json:"name"`
	RxBytes    *uint64                 `json:"rxBytes"`
	RxErrors   *uint64                 `json:"rxErrors"`
	TxBytes    *uint64                 `json:"txBytes"`
	TxErrors   *uint64                 `json:"txErrors"`
	Interfaces []kubeletInterfaceStats `json:"interfaces"`
}

type kubeletInterfaceStats struct {
	Name     string  `json:"name"`
	RxBytes  *uint64 `json:"rxBytes"`
	RxErrors *uint64 `json:"rxErrors"`
	TxBytes  *uint64 `json:"txBytes"`
	TxErrors *uint64 `json:"txErrors"`
}

type kubeletRuntimeStats struct {
	ImageFs     *kubeletFsStats `json:"imageFs"`
	ContainerFs *kubeletFsStats `json:"containerFs"`
}

type kubeletRlimitStats struct {
	MaxPID                *uint64 `json:"maxpid"`
	NumOfRunningProcesses *uint64 `json:"curproc"`
}

type kubeletSwapStats struct {
	Time               time.Time `json:"time"`
	SwapAvailableBytes *uint64   `json:"swapAvailableBytes"`
	SwapUsageBytes     *uint64   `json:"swapUsageBytes"`
}

type kubeletPodStats struct {
	PodRef           kubeletPodReference     `json:"podRef"`
	StartTime        time.Time               `json:"startTime"`
	Containers       []kubeletContainerStats `json:"containers"`
	CPU              *kubeletCPUStats        `json:"cpu"`
	Memory           *kubeletMemoryStats     `json:"memory"`
	Network          *kubeletNetworkStats    `json:"network"`
	Volume           []kubeletVolumeStats    `json:"volume"`
	EphemeralStorage *kubeletFsStats         `json:"ephemeral-storage"`
	ProcessStats     *kubeletProcessStats    `json:"process_stats"`
	Swap             *kubeletSwapStats       `json:"swap"`
}

type kubeletPodReference struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	UID       string `json:"uid"`
}

type kubeletContainerStats struct {
	Name      string              `json:"name"`
	StartTime time.Time           `json:"startTime"`
	CPU       *kubeletCPUStats    `json:"cpu"`
	Memory    *kubeletMemoryStats `json:"memory"`
	Rootfs    *kubeletFsStats     `json:"rootfs"`
	Logs      *kubeletFsStats     `json:"logs"`
	Swap      *kubeletSwapStats   `json:"swap"`
}

// kubeletVolumeStats mirrors VolumeStats from k8s.io/kubelet/pkg/apis/stats/v1alpha1.
// FsStats fields are embedded at the same JSON level as name/pvcRef.
type kubeletVolumeStats struct {
	Name   string               `json:"name"`
	PVCRef *kubeletPVCReference `json:"pvcRef"`
	// Embedded FsStats fields (kubelet embeds FsStats at top level)
	Time           time.Time `json:"time"`
	CapacityBytes  *uint64   `json:"capacityBytes"`
	UsedBytes      *uint64   `json:"usedBytes"`
	AvailableBytes *uint64   `json:"availableBytes"`
	Inodes         *uint64   `json:"inodes"`
	InodesUsed     *uint64   `json:"inodesUsed"`
	InodesFree     *uint64   `json:"inodesFree"`
}

type kubeletPVCReference struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

type kubeletProcessStats struct {
	ProcessCount *uint64 `json:"process_count"`
}

// ============================================================================
// Proto conversion
// ============================================================================

func toProto(s *kubeletStatsSummary) *pbv1.GetNodeStatsResponse {
	resp := &pbv1.GetNodeStatsResponse{
		Node: nodeToProto(&s.Node),
		Pods: make([]*pbv1.PodStats, 0, len(s.Pods)),
	}
	for i := range s.Pods {
		resp.Pods = append(resp.Pods, podToProto(&s.Pods[i]))
	}
	return resp
}

func nodeToProto(n *kubeletNodeStats) *pbv1.NodeStats {
	node := &pbv1.NodeStats{
		Name:      n.NodeName,
		StartTime: timestamppb.New(n.StartTime),
		Cpu:       cpuToProto(n.CPU),
		Memory:    memoryToProto(n.Memory),
		Fs:        fsToProto(n.Fs),
		Network:   networkToProto(n.Network),
		Runtime:   runtimeToProto(n.Runtime),
		Rlimit:    rlimitToProto(n.Rlimit),
		Swap:      swapToProto(n.Swap),
	}
	for i := range n.SystemContainers {
		node.SystemContainers = append(node.SystemContainers, systemContainerToProto(&n.SystemContainers[i]))
	}
	return node
}

func cpuToProto(c *kubeletCPUStats) *pbv1.CPUStats {
	if c == nil {
		return nil
	}
	return &pbv1.CPUStats{
		Time:                 timestamppb.New(c.Time),
		UsageNanoCores:       c.UsageNanoCores,
		UsageCoreNanoSeconds: c.UsageCoreNanoSeconds,
	}
}

func memoryToProto(m *kubeletMemoryStats) *pbv1.MemoryStats {
	if m == nil {
		return nil
	}
	return &pbv1.MemoryStats{
		Time:            timestamppb.New(m.Time),
		AvailableBytes:  m.AvailableBytes,
		UsageBytes:      m.UsageBytes,
		WorkingSetBytes: m.WorkingSetBytes,
		RssBytes:        m.RSSBytes,
		PageFaults:      m.PageFaults,
		MajorPageFaults: m.MajorPageFaults,
	}
}

func fsToProto(f *kubeletFsStats) *pbv1.FsStats {
	if f == nil {
		return nil
	}
	return &pbv1.FsStats{
		Time:           timestamppb.New(f.Time),
		CapacityBytes:  f.CapacityBytes,
		UsedBytes:      f.UsedBytes,
		AvailableBytes: f.AvailableBytes,
		Inodes:         f.Inodes,
		InodesUsed:     f.InodesUsed,
		InodesFree:     f.InodesFree,
	}
}

func networkToProto(n *kubeletNetworkStats) *pbv1.NetworkStats {
	if n == nil {
		return nil
	}
	net := &pbv1.NetworkStats{
		Time:     timestamppb.New(n.Time),
		Name:     n.Name,
		RxBytes:  n.RxBytes,
		RxErrors: n.RxErrors,
		TxBytes:  n.TxBytes,
		TxErrors: n.TxErrors,
	}
	for i := range n.Interfaces {
		iface := &n.Interfaces[i]
		net.Interfaces = append(net.Interfaces, &pbv1.InterfaceStats{
			Name:     iface.Name,
			RxBytes:  iface.RxBytes,
			RxErrors: iface.RxErrors,
			TxBytes:  iface.TxBytes,
			TxErrors: iface.TxErrors,
		})
	}
	return net
}

func runtimeToProto(r *kubeletRuntimeStats) *pbv1.RuntimeStats {
	if r == nil {
		return nil
	}
	return &pbv1.RuntimeStats{
		ImageFs:     fsToProto(r.ImageFs),
		ContainerFs: fsToProto(r.ContainerFs),
	}
}

func rlimitToProto(r *kubeletRlimitStats) *pbv1.RlimitStats {
	if r == nil {
		return nil
	}
	return &pbv1.RlimitStats{
		MaxPid:                r.MaxPID,
		NumOfRunningProcesses: r.NumOfRunningProcesses,
	}
}

func swapToProto(s *kubeletSwapStats) *pbv1.SwapStats {
	if s == nil {
		return nil
	}
	return &pbv1.SwapStats{
		Time:               timestamppb.New(s.Time),
		SwapAvailableBytes: s.SwapAvailableBytes,
		SwapUsageBytes:     s.SwapUsageBytes,
	}
}

func systemContainerToProto(c *kubeletContainerStats) *pbv1.SystemContainerStats {
	return &pbv1.SystemContainerStats{
		Name:   c.Name,
		Cpu:    cpuToProto(c.CPU),
		Memory: memoryToProto(c.Memory),
	}
}

func podToProto(p *kubeletPodStats) *pbv1.PodStats {
	pod := &pbv1.PodStats{
		PodRef: &pbv1.PodReference{
			Name:      p.PodRef.Name,
			Namespace: p.PodRef.Namespace,
			Uid:       p.PodRef.UID,
		},
		StartTime:        timestamppb.New(p.StartTime),
		Cpu:              cpuToProto(p.CPU),
		Memory:           memoryToProto(p.Memory),
		Network:          networkToProto(p.Network),
		EphemeralStorage: fsToProto(p.EphemeralStorage),
		Swap:             swapToProto(p.Swap),
		Containers:       make([]*pbv1.ContainerStats, 0, len(p.Containers)),
		Volume:           make([]*pbv1.VolumeStats, 0, len(p.Volume)),
	}
	if p.ProcessStats != nil {
		pod.ProcessStats = &pbv1.ProcessStats{
			ProcessCount: p.ProcessStats.ProcessCount,
		}
	}
	for i := range p.Containers {
		pod.Containers = append(pod.Containers, containerToProto(&p.Containers[i]))
	}
	for i := range p.Volume {
		pod.Volume = append(pod.Volume, volumeToProto(&p.Volume[i]))
	}
	return pod
}

func containerToProto(c *kubeletContainerStats) *pbv1.ContainerStats {
	return &pbv1.ContainerStats{
		Name:      c.Name,
		StartTime: timestamppb.New(c.StartTime),
		Cpu:       cpuToProto(c.CPU),
		Memory:    memoryToProto(c.Memory),
		Rootfs:    fsToProto(c.Rootfs),
		Logs:      fsToProto(c.Logs),
		Swap:      swapToProto(c.Swap),
	}
}

func volumeToProto(v *kubeletVolumeStats) *pbv1.VolumeStats {
	fs := &kubeletFsStats{
		Time:           v.Time,
		CapacityBytes:  v.CapacityBytes,
		UsedBytes:      v.UsedBytes,
		AvailableBytes: v.AvailableBytes,
		Inodes:         v.Inodes,
		InodesUsed:     v.InodesUsed,
		InodesFree:     v.InodesFree,
	}
	vol := &pbv1.VolumeStats{
		Name: v.Name,
		Fs:   fsToProto(fs),
	}
	if v.PVCRef != nil {
		vol.PvcRef = &pbv1.PVCReference{
			Name:      v.PVCRef.Name,
			Namespace: v.PVCRef.Namespace,
		}
	}
	return vol
}
