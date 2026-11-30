// kubelet_stats_test.go contains unit tests for KubeletStatsClient.
// Tests cover JSON parsing, proto conversion, error classification, and
// atomic observability counters. Full GetNodeStats flow is covered in
// integration tests against a real cluster.
package kubernetes

import (
	"context"
	"fmt"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// newTestClient returns a KubeletStatsClient configured for unit tests.
func newTestClient() *KubeletStatsClient {
	log, _ := logpkg.New(logpkg.DefaultConfig())
	cfg := &config.KubeletStatsConfig{
		RequestTimeout: 30 * time.Second,
		KubeletTimeout: 25 * time.Second,
	}
	return NewKubeletStatsClient(log, cfg)
}

// ============================================================================
// TestKubeletStatsClient_ToProto — proto conversion
// ============================================================================

func TestKubeletStatsClient_ToProto_NodeStats(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	usageNano := uint64(1000000)
	usageCore := uint64(5000000)
	availMem := uint64(8 * 1024 * 1024 * 1024)
	usageMem := uint64(2 * 1024 * 1024 * 1024)
	wsMem := uint64(1 * 1024 * 1024 * 1024)

	summary := &kubeletStatsSummary{
		Node: kubeletNodeStats{
			NodeName:  "test-node",
			StartTime: now,
			CPU: &kubeletCPUStats{
				Time:                 now,
				UsageNanoCores:       &usageNano,
				UsageCoreNanoSeconds: &usageCore,
			},
			Memory: &kubeletMemoryStats{
				Time:            now,
				AvailableBytes:  &availMem,
				UsageBytes:      &usageMem,
				WorkingSetBytes: &wsMem,
			},
		},
		Pods: nil,
	}

	resp := toProto(summary)

	if resp.Node == nil {
		t.Fatal("Expected Node to be set")
	}
	if resp.Node.Name != "test-node" {
		t.Errorf("Expected node name 'test-node', got %q", resp.Node.Name)
	}
	if resp.Node.Cpu == nil {
		t.Fatal("Expected CPU stats to be set")
	}
	if resp.Node.Cpu.UsageNanoCores == nil {
		t.Fatal("Expected UsageNanoCores to be set")
	}
	if *resp.Node.Cpu.UsageNanoCores != usageNano {
		t.Errorf("Expected UsageNanoCores=%d, got %d", usageNano, *resp.Node.Cpu.UsageNanoCores)
	}
	if resp.Node.Memory == nil {
		t.Fatal("Expected Memory stats to be set")
	}
	if resp.Node.Memory.WorkingSetBytes == nil {
		t.Fatal("Expected WorkingSetBytes to be set")
	}
	if *resp.Node.Memory.WorkingSetBytes != wsMem {
		t.Errorf("Expected WorkingSetBytes=%d, got %d", wsMem, *resp.Node.Memory.WorkingSetBytes)
	}
	// Empty pods slice (not nil)
	if resp.Pods == nil {
		t.Error("Expected Pods to be empty slice, not nil")
	}
	if len(resp.Pods) != 0 {
		t.Errorf("Expected 0 pods, got %d", len(resp.Pods))
	}
}

func TestKubeletStatsClient_ToProto_PodStats(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	cpuNano := uint64(500000)
	memWS := uint64(64 * 1024 * 1024)
	procCount := uint64(3)

	summary := &kubeletStatsSummary{
		Node: kubeletNodeStats{NodeName: "node"},
		Pods: []kubeletPodStats{
			{
				PodRef: kubeletPodReference{
					Name:      "test-pod",
					Namespace: "default",
					UID:       "abc-123",
				},
				StartTime: now,
				CPU:       &kubeletCPUStats{Time: now, UsageNanoCores: &cpuNano},
				Memory:    &kubeletMemoryStats{Time: now, WorkingSetBytes: &memWS},
				ProcessStats: &kubeletProcessStats{
					ProcessCount: &procCount,
				},
				Containers: []kubeletContainerStats{
					{
						Name:   "main",
						CPU:    &kubeletCPUStats{Time: now, UsageNanoCores: &cpuNano},
						Memory: &kubeletMemoryStats{Time: now, WorkingSetBytes: &memWS},
					},
				},
			},
		},
	}

	resp := toProto(summary)

	if len(resp.Pods) != 1 {
		t.Fatalf("Expected 1 pod, got %d", len(resp.Pods))
	}
	pod := resp.Pods[0]
	if pod.PodRef == nil {
		t.Fatal("Expected PodRef to be set")
	}
	if pod.PodRef.Name != "test-pod" {
		t.Errorf("Expected pod name 'test-pod', got %q", pod.PodRef.Name)
	}
	if pod.PodRef.Namespace != "default" {
		t.Errorf("Expected namespace 'default', got %q", pod.PodRef.Namespace)
	}
	if pod.PodRef.Uid != "abc-123" {
		t.Errorf("Expected uid 'abc-123', got %q", pod.PodRef.Uid)
	}
	if pod.ProcessStats == nil || pod.ProcessStats.ProcessCount == nil {
		t.Fatal("Expected ProcessStats.ProcessCount to be set")
	}
	if *pod.ProcessStats.ProcessCount != procCount {
		t.Errorf("Expected ProcessCount=%d, got %d", procCount, *pod.ProcessStats.ProcessCount)
	}
	if len(pod.Containers) != 1 {
		t.Fatalf("Expected 1 container, got %d", len(pod.Containers))
	}
	if pod.Containers[0].Name != "main" {
		t.Errorf("Expected container name 'main', got %q", pod.Containers[0].Name)
	}
}

func TestKubeletStatsClient_ToProto_NilFields(t *testing.T) {
	// Nil CPU/Memory/Network should produce nil proto fields (nil-safe conversion)
	summary := &kubeletStatsSummary{
		Node: kubeletNodeStats{
			NodeName: "sparse-node",
			CPU:      nil,
			Memory:   nil,
			Network:  nil,
			Runtime:  nil,
			Rlimit:   nil,
			Swap:     nil,
		},
		Pods: nil,
	}

	resp := toProto(summary)

	if resp.Node == nil {
		t.Fatal("Expected Node to be set even when fields are nil")
	}
	if resp.Node.Cpu != nil {
		t.Error("Expected Cpu to be nil when source is nil")
	}
	if resp.Node.Memory != nil {
		t.Error("Expected Memory to be nil when source is nil")
	}
	if resp.Node.Network != nil {
		t.Error("Expected Network to be nil when source is nil")
	}
}

func TestKubeletStatsClient_ToProto_VolumeStats(t *testing.T) {
	now := time.Now().UTC()
	cap := uint64(10 * 1024 * 1024 * 1024)
	used := uint64(1 * 1024 * 1024 * 1024)

	summary := &kubeletStatsSummary{
		Node: kubeletNodeStats{NodeName: "node"},
		Pods: []kubeletPodStats{
			{
				PodRef: kubeletPodReference{Name: "pod", Namespace: "ns"},
				Volume: []kubeletVolumeStats{
					{
						Name: "data-volume",
						PVCRef: &kubeletPVCReference{
							Name:      "my-pvc",
							Namespace: "ns",
						},
						Time:          now,
						CapacityBytes: &cap,
						UsedBytes:     &used,
					},
				},
			},
		},
	}

	resp := toProto(summary)
	if len(resp.Pods) != 1 {
		t.Fatalf("Expected 1 pod, got %d", len(resp.Pods))
	}
	pod := resp.Pods[0]
	if len(pod.Volume) != 1 {
		t.Fatalf("Expected 1 volume, got %d", len(pod.Volume))
	}
	vol := pod.Volume[0]
	if vol.Name != "data-volume" {
		t.Errorf("Expected volume name 'data-volume', got %q", vol.Name)
	}
	if vol.PvcRef == nil {
		t.Fatal("Expected PvcRef to be set")
	}
	if vol.PvcRef.Name != "my-pvc" {
		t.Errorf("Expected PVC name 'my-pvc', got %q", vol.PvcRef.Name)
	}
	if vol.Fs == nil {
		t.Fatal("Expected Fs to be set")
	}
	if vol.Fs.CapacityBytes == nil || *vol.Fs.CapacityBytes != cap {
		t.Errorf("Expected CapacityBytes=%d", cap)
	}
}

func TestKubeletStatsClient_ToProto_NetworkInterfaces(t *testing.T) {
	now := time.Now().UTC()
	rx := uint64(1000)
	tx := uint64(2000)

	summary := &kubeletStatsSummary{
		Node: kubeletNodeStats{
			NodeName: "node",
			Network: &kubeletNetworkStats{
				Time: now,
				Name: "eth0",
				Interfaces: []kubeletInterfaceStats{
					{Name: "eth0", RxBytes: &rx, TxBytes: &tx},
					{Name: "lo", RxBytes: &rx, TxBytes: &tx},
				},
			},
		},
	}

	resp := toProto(summary)
	if resp.Node.Network == nil {
		t.Fatal("Expected Network to be set")
	}
	if resp.Node.Network.Name != "eth0" {
		t.Errorf("Expected network name 'eth0', got %q", resp.Node.Network.Name)
	}
	if len(resp.Node.Network.Interfaces) != 2 {
		t.Errorf("Expected 2 interfaces, got %d", len(resp.Node.Network.Interfaces))
	}
}

// ============================================================================
// TestKubeletStatsClient_ErrorClassification
// ============================================================================

func TestKubeletStatsClient_ErrorClassification(t *testing.T) {
	client := newTestClient()
	ctx := context.Background()

	tests := []struct {
		name     string
		err      error
		wantCode KubeletStatsErrorCode
	}{
		{
			name:     "404 NotFound → ErrNodeNotFound",
			err:      apierrors.NewNotFound(schema.GroupResource{Resource: "nodes"}, "missing-node"),
			wantCode: ErrNodeNotFound,
		},
		{
			name:     "403 Forbidden → ErrPermissionDenied",
			err:      apierrors.NewForbidden(schema.GroupResource{Resource: "nodes"}, "node", fmt.Errorf("forbidden")),
			wantCode: ErrPermissionDenied,
		},
		{
			name:     "401 Unauthorized → ErrUnauthorized, not an RBAC denial",
			err:      apierrors.NewUnauthorized("unauthorized"),
			wantCode: ErrUnauthorized,
		},
		{
			name:     "503 ServiceUnavailable → ErrKubeletUnavailable",
			err:      apierrors.NewServiceUnavailable("kubelet unavailable"),
			wantCode: ErrKubeletUnavailable,
		},
		{
			name:     "unknown error → ErrInternal",
			err:      fmt.Errorf("unknown"),
			wantCode: ErrInternal,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := client.classifyError(ctx, tt.err, "test-node")
			if got.Code != tt.wantCode {
				t.Errorf("classifyError code = %v, want %v", got.Code, tt.wantCode)
			}
			if got.Cause != tt.err {
				t.Errorf("classifyError cause mismatch")
			}
		})
	}
}

func TestKubeletStatsClient_ErrorClassification_Timeout(t *testing.T) {
	client := newTestClient()

	// Deadline exceeded context
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	err := client.classifyError(ctx, fmt.Errorf("deadline exceeded"), "node")
	if err.Code != ErrTimeout {
		t.Errorf("Expected ErrTimeout for DeadlineExceeded context, got %v", err.Code)
	}
}

func TestKubeletStatsClient_ErrorClassification_Canceled(t *testing.T) {
	client := newTestClient()

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	err := client.classifyError(ctx, fmt.Errorf("canceled"), "node")
	if err.Code != ErrTimeout {
		t.Errorf("Expected ErrTimeout for Canceled context, got %v", err.Code)
	}
}

// ============================================================================
// TestKubeletStatsClient_KubeletStatsError
// ============================================================================

func TestKubeletStatsClient_KubeletStatsError_Interface(t *testing.T) {
	cause := fmt.Errorf("root cause")
	err := &KubeletStatsError{
		Code:    ErrNodeNotFound,
		Message: "node not found: foo",
		Cause:   cause,
	}

	if err.Error() != "node not found: foo" {
		t.Errorf("Unexpected Error() = %q", err.Error())
	}
	if err.Unwrap() != cause {
		t.Error("Unwrap() should return the original cause")
	}
}

// ============================================================================
// TestKubeletStatsClient_AtomicCounters
// ============================================================================

func TestKubeletStatsClient_GetDebugInfo_Initial(t *testing.T) {
	client := newTestClient()
	info := client.GetDebugInfo()

	if info.TotalRequests != 0 {
		t.Errorf("Expected TotalRequests=0, got %d", info.TotalRequests)
	}
	if info.TotalErrors != 0 {
		t.Errorf("Expected TotalErrors=0, got %d", info.TotalErrors)
	}
	if !info.LastRequestAt.IsZero() {
		t.Errorf("Expected LastRequestAt to be zero, got %v", info.LastRequestAt)
	}
}

func TestKubeletStatsClient_AtomicCounters_Increment(t *testing.T) {
	client := newTestClient()

	// Directly increment counters (as GetNodeStats would)
	client.totalRequests.Add(3)
	client.totalErrors.Add(1)
	client.lastRequestAt.Store(time.Now().Unix())

	info := client.GetDebugInfo()
	if info.TotalRequests != 3 {
		t.Errorf("Expected TotalRequests=3, got %d", info.TotalRequests)
	}
	if info.TotalErrors != 1 {
		t.Errorf("Expected TotalErrors=1, got %d", info.TotalErrors)
	}
	if info.LastRequestAt.IsZero() {
		t.Error("Expected LastRequestAt to be non-zero after increment")
	}
}

// ============================================================================
// TestKubeletStatsClient_ToProto_SystemContainers
// ============================================================================

func TestKubeletStatsClient_ToProto_SystemContainers(t *testing.T) {
	now := time.Now().UTC()
	cpuNano := uint64(100000)

	summary := &kubeletStatsSummary{
		Node: kubeletNodeStats{
			NodeName: "node",
			SystemContainers: []kubeletContainerStats{
				{
					Name: "kubelet",
					CPU:  &kubeletCPUStats{Time: now, UsageNanoCores: &cpuNano},
				},
				{
					Name: "runtime",
					CPU:  &kubeletCPUStats{Time: now, UsageNanoCores: &cpuNano},
				},
			},
		},
	}

	resp := toProto(summary)
	if len(resp.Node.SystemContainers) != 2 {
		t.Fatalf("Expected 2 system containers, got %d", len(resp.Node.SystemContainers))
	}
	if resp.Node.SystemContainers[0].Name != "kubelet" {
		t.Errorf("Expected first system container 'kubelet', got %q", resp.Node.SystemContainers[0].Name)
	}
}
