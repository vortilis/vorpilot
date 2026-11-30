// Package operations provides DRAIN operation for nodes.
//
// This file implements drain orchestration - safely evicting all pods from node:
// - DRAIN: Safely evict all pods from node before maintenance
//
// DRAIN operation process:
// 1. CORDON node first (prevent new pod placement)
// 2. List all pods running on the node
// 3. Filter pods (skip DaemonSets, mirror pods, system pods)
// 4. Evict pods one by one using Eviction API (respects PDB)
// 5. Wait for all pods to be deleted
//
// Eviction API vs Delete API:
// - Eviction API (preferred): Respects PodDisruptionBudgets, returns 429 on PDB violation
// - Delete API (fallback): Does NOT respect PDB, used when Eviction unavailable or force=true
//
// Safety features:
// - Respects PodDisruptionBudget (PDB) to maintain application availability
// - Graceful termination with configurable grace period
// - Timeout handling to prevent infinite waits
// - Detailed streaming progress (pods_to_evict, pods_evicted, pod_names)
//
// DrainOptions control behavior:
// - ignore_daemonsets: Skip DaemonSet pods (default: true)
// - delete_emptydir_data: Allow eviction of pods with emptyDir (default: false)
// - force: Ignore PDB violations, use delete API (default: false)
// - grace_period_seconds: Pod termination grace period (default: 30)
// - timeout_seconds: Total operation timeout (default: 300)
// - disable_eviction: Use delete API instead of evict (default: false)
//
// Files:
//   - drain.go          (this file): executeDrain + drainNode (orchestration)
//   - drain_eviction.go: filterPodsForEviction + evictPod + deletePod +
//     waitForPodsDeleted + countRemainingPods (mechanics)
//   - drain_helpers.go:  sendNodeUpdateWithProgress + pod predicates
//     (isDaemonSetPod, hasEmptyDirVolumes) + extractPodNames +
//     getDefaultDrainOptions + normalizeDrainOptions
package operations

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	k8sclient "k8s.io/client-go/kubernetes"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// executeDrain performs DRAIN operation on target nodes.
//
// Parameters:
//   - req: NodeActionRequest with target selector and drain options
//   - stream: Server stream for detailed progress updates
//
// Returns:
//   - error: gRPC error if operation fails completely
//
// Behavior:
//   - Resolves target selector to list of node names
//   - Drains each node sequentially:
//     1. CORDON node first
//     2. List all pods on node
//     3. Filter pods (DaemonSets, mirror pods, emptyDir)
//     4. Evict pods using Eviction API (respects PDB)
//     5. Wait for pods deletion
//   - Sends detailed progress for each node (pods_to_evict, pods_evicted)
//   - Continue-on-error: one node failure doesn't stop others
//   - Sends final JobSummary with statistics
//
// Error handling:
//   - NotFound: No nodes match selector → gRPC NotFound
//   - PDB violation without force → FAILED status, continue to next node
//   - Timeout → FAILED status (partial drain), continue to next node
//   - Node-specific errors: Sent as FAILED status, operation continues
func (nh *NodeHandler) executeDrain(
	req *pbv1.NodeActionRequest,
	stream pbv1.ActionService_ExecuteNodeActionServer,
) error {
	startTime := time.Now()
	// Caller identity without cancellation: impersonation and the visibility
	// gate apply, a cancelled stream does not stop a drain halfway
	// (nodeActionContext). Each node keeps its own timeout (drainNode).
	ctx := nodeActionContext(stream)

	// Get Kubernetes typed client
	clientset, cleanup, err := nh.handler.GetTypedClient(ctx, req.ClusterId)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to get clientset: %v", err)
	}
	defer cleanup()

	// Get drain options (use defaults if not provided)
	opts := req.GetDrainOptions()
	if opts == nil {
		opts = getDefaultDrainOptions()
	} else {
		opts = normalizeDrainOptions(opts)
	}

	// Resolve target selector to node names
	nodeNames, err := nh.getTargetNodes(ctx, clientset, req)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to resolve target nodes: %v", err)
	}

	total := len(nodeNames)
	if total == 0 {
		return status.Error(codes.NotFound, "no nodes matched selector")
	}

	nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": req.ClusterId,
		"action":     "DRAIN",
		"node_count": total,
		"timeout":    opts.TimeoutSeconds,
	}).Info("Starting DRAIN operation")

	successful, failed := nh.drainNodes(clientset, req.ClusterId, nodeNames, opts, stream)

	// Send final summary
	summary := &pbv1.JobSummary{
		TotalTargets: int32(total),
		Successful:   int32(successful),
		Failed:       int32(failed),
		StartedAt:    timestamppb.New(startTime),
		CompletedAt:  timestamppb.Now(),
	}

	if err := stream.Send(&pbv1.NodeActionUpdate{
		Update: &pbv1.NodeActionUpdate_Summary{Summary: summary},
	}); err != nil {
		return status.Errorf(codes.Internal, "failed to send summary: %v", err)
	}

	duration := time.Since(startTime)
	nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": req.ClusterId,
		"action":     "DRAIN",
		"total":      total,
		"successful": successful,
		"failed":     failed,
		"duration":   duration.String(),
	}).Info("DRAIN operation completed")

	return nil
}

func (nh *NodeHandler) drainNodes(
	clientset k8sclient.Interface,
	clusterID string,
	nodeNames []string,
	opts *pbv1.DrainOptions,
	stream pbv1.ActionService_ExecuteNodeActionServer,
) (int, int) {
	var successful, failed int
	for _, nodeName := range nodeNames {
		// Send PENDING status
		nh.sendNodeUpdate(stream, nodeName, pbv1.NodeStatusUpdate_PENDING, nil)

		// Send IN_PROGRESS status
		nh.sendNodeUpdate(stream, nodeName, pbv1.NodeStatusUpdate_IN_PROGRESS, nil)

		// Execute drain
		if err := nh.drainNode(clientset, nodeName, opts, stream); err != nil {
			// Log error
			nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster_id": clusterID,
				"node_name":  nodeName,
				"error":      err.Error(),
			}).Error("Failed to drain node")

			// Send FAILED status
			nh.sendNodeUpdate(stream, nodeName, pbv1.NodeStatusUpdate_FAILED, err)
			failed++
			continue // Continue-on-error
		}

		// Log success
		nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID,
			"node_name":  nodeName,
		}).Info("Node drained successfully")

		// Send SUCCESS status
		nh.sendNodeUpdate(stream, nodeName, pbv1.NodeStatusUpdate_SUCCESS, nil)
		successful++
	}
	return successful, failed
}

// drainNode drains a single node - safely evicts all pods.
//
// Parameters:
//   - clientset: Kubernetes typed clientset
//   - nodeName: Name of node to drain
//   - opts: DrainOptions controlling behavior
//   - stream: Server stream for detailed progress updates
//
// Returns:
//   - error: Error if drain fails
//
// Process:
//  1. CORDON node first
//  2. List all pods on node
//  3. Filter pods (skip DaemonSets, mirror pods, emptyDir if configured)
//  4. Send initial progress (pods_to_evict, 0 evicted)
//  5. Evict each pod using Eviction API (respects PDB)
//  6. Send progress update after each pod
//  7. Wait for all pods to be deleted
//
// Timeout:
//   - Operation times out after opts.TimeoutSeconds (default: 300s)
//   - Returns error if timeout exceeded
func (nh *NodeHandler) drainNode(
	clientset k8sclient.Interface,
	nodeName string,
	opts *pbv1.DrainOptions,
	stream pbv1.ActionService_ExecuteNodeActionServer,
) error {
	// Per-node timeout on a detached context (see nodeActionContext):
	// only the timeout ends a node's drain, never a cancelled stream — a drain
	// cut halfway leaves the node cordoned with part of its pods evicted. The
	// caller's identity is already in clientset (stamped at client build).
	ctx, cancel := context.WithTimeout(
		context.Background(),
		time.Duration(opts.TimeoutSeconds)*time.Second,
	)
	defer cancel()

	podsToEvict, listedPods, err := nh.prepareNodeDrain(ctx, clientset, nodeName, opts)
	if err != nil {
		return err
	}
	totalPods := len(podsToEvict)
	if totalPods == 0 {
		// No pods to evict, success
		nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"node_name": nodeName,
		}).Info("No pods to evict, drain complete")
		return nil
	}

	// Send initial progress
	nh.sendNodeUpdateWithProgress(stream, nodeName, pbv1.NodeStatusUpdate_IN_PROGRESS,
		totalPods, 0, extractPodNames(podsToEvict))

	nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"node_name":      nodeName,
		"pods_to_evict":  totalPods,
		"pods_remaining": listedPods - totalPods,
	}).Info("Starting pod eviction")

	evictedCount, err := nh.evictPodsForDrain(ctx, clientset, nodeName, podsToEvict, opts, stream)
	if err != nil {
		return err
	}

	// Step 5: Wait for all pods to be deleted
	nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"node_name":    nodeName,
		"pods_evicted": evictedCount,
	}).Info("Waiting for pods deletion")

	if err := nh.waitForPodsDeleted(ctx, clientset, nodeName, podsToEvict); err != nil {
		return fmt.Errorf("timeout waiting for pods deletion: %w", err)
	}

	nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"node_name":    nodeName,
		"pods_evicted": evictedCount,
	}).Info("All pods deleted successfully")

	return nil
}

func (nh *NodeHandler) prepareNodeDrain(
	ctx context.Context,
	clientset k8sclient.Interface,
	nodeName string,
	opts *pbv1.DrainOptions,
) ([]corev1.Pod, int, error) {
	if err := nh.cordonNode(clientset, nodeName); err != nil {
		return nil, 0, fmt.Errorf("failed to cordon node: %w", err)
	}
	nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"node_name": nodeName,
	}).Debug("Node cordoned successfully")
	fieldSelector := fields.SelectorFromSet(fields.Set{"spec.nodeName": nodeName})
	podList, err := clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{
		FieldSelector: fieldSelector.String(),
	})
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list pods: %w", err)
	}
	nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"node_name": nodeName,
		"pod_count": len(podList.Items),
	}).Debug("Listed pods on node")
	return nh.filterPodsForEviction(podList.Items, opts), len(podList.Items), nil
}

func (nh *NodeHandler) evictPodsForDrain(
	ctx context.Context,
	clientset k8sclient.Interface,
	nodeName string,
	pods []corev1.Pod,
	opts *pbv1.DrainOptions,
	stream pbv1.ActionService_ExecuteNodeActionServer,
) (int, error) {
	evictedCount := 0
	for _, pod := range pods {
		if ctx.Err() != nil {
			return 0, fmt.Errorf("timeout draining node: %w", ctx.Err())
		}
		if err := nh.evictPod(ctx, clientset, &pod, opts); err != nil {
			nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"node_name": nodeName,
				"pod":       pod.Name,
				"namespace": pod.Namespace,
				"error":     err.Error(),
			}).Warn("Failed to evict pod")
			if !opts.Force {
				return 0, fmt.Errorf("failed to evict pod %s/%s: %w", pod.Namespace, pod.Name, err)
			}
			continue
		}
		evictedCount++
		nh.sendNodeUpdateWithProgress(stream, nodeName, pbv1.NodeStatusUpdate_IN_PROGRESS,
			len(pods), evictedCount, extractPodNames(pods[evictedCount:]))
		nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"node_name": nodeName,
			"pod":       pod.Name,
			"namespace": pod.Namespace,
			"progress":  fmt.Sprintf("%d/%d", evictedCount, len(pods)),
		}).Debug("Pod evicted successfully")
	}
	return evictedCount, nil
}
