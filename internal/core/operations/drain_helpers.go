// Package operations - drain_helpers.go
//
// Small stateless helpers for DRAIN: progress-update streaming, pod
// predicates, and DrainOptions defaults/normalization.
//
//   - sendNodeUpdateWithProgress: emits a NodeStatusUpdate with pods_to_evict/
//     pods_evicted/pod_names progress (best-effort, ignores stream send error)
//   - isDaemonSetPod: owner-ref check for DaemonSet
//   - hasEmptyDirVolumes: spec.volumes scan for emptyDir
//   - extractPodNames: "namespace/name" formatter for a pod slice
//   - getDefaultDrainOptions: canonical defaults (grace 30s, timeout 300s, PDB-respect)
//   - normalizeDrainOptions: fixes invalid grace_period/timeout, preserves rest
package operations

import (
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// sendNodeUpdateWithProgress sends NodeStatusUpdate with detailed progress.
//
// Parameters:
//   - stream: Server stream for sending updates
//   - nodeName: Name of node
//   - status: Current status
//   - totalPods: Total number of pods to evict
//   - evictedPods: Number of pods already evicted
//   - remainingPodNames: Names of pods still to be evicted
//
// Helper function for detailed drain progress updates.
func (nh *NodeHandler) sendNodeUpdateWithProgress(
	stream pbv1.ActionService_ExecuteNodeActionServer,
	nodeName string,
	status pbv1.NodeStatusUpdate_Status,
	totalPods, evictedPods int,
	remainingPodNames []string,
) {
	update := &pbv1.NodeStatusUpdate{
		NodeName:    nodeName,
		Status:      status,
		PodsToEvict: int32(totalPods),
		PodsEvicted: int32(evictedPods),
		PodNames:    remainingPodNames,
		Timestamp:   timestamppb.Now(),
	}

	// Send update (ignore send errors, best effort)
	_ = stream.Send(&pbv1.NodeActionUpdate{
		Update: &pbv1.NodeActionUpdate_NodeStatus{
			NodeStatus: update,
		},
	})
}

// isDaemonSetPod checks if pod is managed by DaemonSet.
//
// Parameters:
//   - pod: Pod to check
//
// Returns:
//   - bool: true if pod is managed by DaemonSet
func isDaemonSetPod(pod *corev1.Pod) bool {
	for _, ownerRef := range pod.OwnerReferences {
		if ownerRef.Kind == "DaemonSet" {
			return true
		}
	}
	return false
}

// hasEmptyDirVolumes checks if pod has emptyDir volumes.
//
// Parameters:
//   - pod: Pod to check
//
// Returns:
//   - bool: true if pod has at least one emptyDir volume
//
// Note: emptyDir data is lost when pod is deleted
func hasEmptyDirVolumes(pod *corev1.Pod) bool {
	for _, vol := range pod.Spec.Volumes {
		if vol.EmptyDir != nil {
			return true
		}
	}
	return false
}

// extractPodNames extracts pod names from pods list.
//
// Parameters:
//   - pods: List of pods
//
// Returns:
//   - []string: List of pod names (namespace/name format)
//
// Helper function for progress updates.
func extractPodNames(pods []corev1.Pod) []string {
	names := make([]string, 0, len(pods))
	for _, pod := range pods {
		names = append(names, pod.Namespace+"/"+pod.Name)
	}
	return names
}

// getDefaultDrainOptions returns default DrainOptions.
//
// Returns:
//   - *pbv1.DrainOptions: Default options
//
// Defaults:
//   - ignore_daemonsets: true (skip DaemonSet pods)
//   - delete_emptydir_data: false (preserve emptyDir data)
//   - force: false (respect PDB)
//   - grace_period_seconds: 30 (standard grace period)
//   - timeout_seconds: 300 (5 minutes timeout)
//   - disable_eviction: false (use Eviction API)
func getDefaultDrainOptions() *pbv1.DrainOptions {
	return &pbv1.DrainOptions{
		IgnoreDaemonsets:   true,
		DeleteEmptydirData: false,
		Force:              false,
		GracePeriodSeconds: 30,
		TimeoutSeconds:     300,
		DisableEviction:    false,
	}
}

// normalizeDrainOptions normalizes DrainOptions by applying defaults for unset fields.
//
// Parameters:
//   - opts: Input DrainOptions (may have some fields unset)
//
// Returns:
//   - *pbv1.DrainOptions: Normalized options with defaults applied
//
// Normalization:
//   - If timeout_seconds <= 0 → use 300
//   - If grace_period_seconds < 0 → use 30
func normalizeDrainOptions(opts *pbv1.DrainOptions) *pbv1.DrainOptions {
	// Clone to avoid modifying original
	normalized := &pbv1.DrainOptions{
		IgnoreDaemonsets:   opts.IgnoreDaemonsets,
		DeleteEmptydirData: opts.DeleteEmptydirData,
		Force:              opts.Force,
		GracePeriodSeconds: opts.GracePeriodSeconds,
		TimeoutSeconds:     opts.TimeoutSeconds,
		DisableEviction:    opts.DisableEviction,
	}

	// Apply defaults for invalid values
	if normalized.TimeoutSeconds <= 0 {
		normalized.TimeoutSeconds = 300
	}
	if normalized.GracePeriodSeconds < 0 {
		normalized.GracePeriodSeconds = 30
	}

	return normalized
}
