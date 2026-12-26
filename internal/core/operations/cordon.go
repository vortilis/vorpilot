// Package operations provides CORDON/UNCORDON operations.
//
// This file implements cordon and uncordon operations for nodes:
// - CORDON: Mark node as unschedulable (prevents new pod placement)
// - UNCORDON: Remove unschedulable from node (return to scheduling)
//
// Both operations support:
// - Bulk operations with label/field selectors
// - Continue-on-error (don't stop on single node failure)
// - Streaming progress updates
// - Idempotency (safe to repeat)
//
// Implementation details:
// - CORDON: Sets node.spec.unschedulable = true
// - UNCORDON: Sets node.spec.unschedulable = false
// - Does not affect running pods (only scheduling)
// - Uses Kubernetes Update API for node modifications
package operations

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sclient "k8s.io/client-go/kubernetes"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// executeCordon performs CORDON operation on target nodes.
//
// Parameters:
//   - req: NodeActionRequest with target selector
//   - stream: Server stream for progress updates
//
// Returns:
//   - error: gRPC error if operation fails completely
//
// Behavior:
//   - Resolves target selector to list of node names
//   - Cordons each node sequentially
//   - Sends PENDING → IN_PROGRESS → SUCCESS/FAILED updates for each node
//   - Continue-on-error: one node failure doesn't stop others
//   - Idempotent: cordoning already cordoned node = success (no-op)
//   - Sends final JobSummary with statistics
//
// Error handling:
//   - NotFound: No nodes match selector → gRPC NotFound
//   - Node-specific errors: Sent as FAILED status, operation continues
func (nh *NodeHandler) executeCordon(
	req *pbv1.NodeActionRequest,
	stream pbv1.ActionService_ExecuteNodeActionServer,
) error {
	return nh.executeSchedulabilityChange(req, stream, nodeSchedulabilityOperation{
		action:         "CORDON",
		failureMessage: "Failed to cordon node",
		successMessage: "Node cordoned successfully",
		apply:          nh.cordonNode,
	})
}

type nodeSchedulabilityOperation struct {
	action         string
	failureMessage string
	successMessage string
	apply          func(k8sclient.Interface, string) error
}

func (nh *NodeHandler) executeSchedulabilityChange(
	req *pbv1.NodeActionRequest,
	stream pbv1.ActionService_ExecuteNodeActionServer,
	operation nodeSchedulabilityOperation,
) error {
	startTime := time.Now()
	// Caller identity without cancellation: impersonation and the visibility
	// gate apply, a cancelled stream does not stop the action (nodeActionContext).
	ctx := nodeActionContext(stream)

	// Get Kubernetes typed client
	clientset, cleanup, err := nh.handler.GetTypedClient(ctx, req.ClusterId)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to get clientset: %v", err)
	}
	defer cleanup()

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
		"action":     operation.action,
		"node_count": total,
	}).Info("Starting " + operation.action + " operation")

	successful, failed := nh.applySchedulabilityChange(clientset, req.ClusterId, nodeNames, stream, operation)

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
		"action":     operation.action,
		"total":      total,
		"successful": successful,
		"failed":     failed,
		"duration":   duration.String(),
	}).Info(operation.action + " operation completed")

	return nil
}

func (nh *NodeHandler) applySchedulabilityChange(
	clientset k8sclient.Interface,
	clusterID string,
	nodeNames []string,
	stream pbv1.ActionService_ExecuteNodeActionServer,
	operation nodeSchedulabilityOperation,
) (int, int) {
	var successful, failed int
	for _, nodeName := range nodeNames {
		// Send PENDING status
		nh.sendNodeUpdate(stream, nodeName, pbv1.NodeStatusUpdate_PENDING, nil)

		// Send IN_PROGRESS status
		nh.sendNodeUpdate(stream, nodeName, pbv1.NodeStatusUpdate_IN_PROGRESS, nil)

		if err := operation.apply(clientset, nodeName); err != nil {
			// Log error
			nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster_id": clusterID,
				"node_name":  nodeName,
				"error":      err.Error(),
			}).Error(operation.failureMessage)

			// Send FAILED status
			nh.sendNodeUpdate(stream, nodeName, pbv1.NodeStatusUpdate_FAILED, err)
			failed++
			continue // Continue-on-error
		}

		// Log success
		nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID,
			"node_name":  nodeName,
		}).Info(operation.successMessage)

		// Send SUCCESS status
		nh.sendNodeUpdate(stream, nodeName, pbv1.NodeStatusUpdate_SUCCESS, nil)
		successful++
	}
	return successful, failed
}

// executeUncordon performs UNCORDON operation on target nodes.
//
// Parameters:
//   - req: NodeActionRequest with target selector
//   - stream: Server stream for progress updates
//
// Returns:
//   - error: gRPC error if operation fails completely
//
// Behavior:
//   - Same as executeCordon but sets spec.unschedulable = false
//   - Idempotent: uncordoning already uncordoned node = success (no-op)
func (nh *NodeHandler) executeUncordon(
	req *pbv1.NodeActionRequest,
	stream pbv1.ActionService_ExecuteNodeActionServer,
) error {
	return nh.executeSchedulabilityChange(req, stream, nodeSchedulabilityOperation{
		action:         "UNCORDON",
		failureMessage: "Failed to uncordon node",
		successMessage: "Node uncordoned successfully",
		apply:          nh.uncordonNode,
	})
}

// cordonNode marks a single node as unschedulable.
//
// Parameters:
//   - clientset: Kubernetes typed clientset
//   - nodeName: Name of node to cordon
//
// Returns:
//   - error: Error if cordon fails
//
// Behavior:
//   - Gets current node state
//   - Checks if already cordoned (idempotency)
//   - Sets spec.unschedulable = true
//   - Updates node via Kubernetes API
//
// Idempotency:
//   - If node.spec.unschedulable == true → returns nil (no-op)
func (nh *NodeHandler) cordonNode(
	clientset k8sclient.Interface,
	nodeName string,
) error {
	// Detached on purpose (see nodeActionContext): a cancelled stream
	// must not leave the node half-processed; the caller's identity is already
	// in clientset (impersonation is stamped when the client is built).
	ctx := context.Background()

	// Get current node state
	node, err := clientset.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("failed to get node: %w", err)
	}

	// Check if already cordoned (idempotency)
	if node.Spec.Unschedulable {
		nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"node_name": nodeName,
		}).Debug("Node already cordoned, skipping")
		return nil // Already cordoned, success
	}

	// Set unschedulable
	node.Spec.Unschedulable = true

	// Update node
	_, err = clientset.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{FieldManager: ActionFieldManager})
	if err != nil {
		return fmt.Errorf("failed to update node: %w", err)
	}

	return nil
}

// uncordonNode removes unschedulable from a single node.
//
// Parameters:
//   - clientset: Kubernetes typed clientset
//   - nodeName: Name of node to uncordon
//
// Returns:
//   - error: Error if uncordon fails
//
// Behavior:
//   - Gets current node state
//   - Checks if already uncordoned (idempotency)
//   - Sets spec.unschedulable = false
//   - Updates node via Kubernetes API
//
// Idempotency:
//   - If node.spec.unschedulable == false → returns nil (no-op)
func (nh *NodeHandler) uncordonNode(
	clientset k8sclient.Interface,
	nodeName string,
) error {
	// Detached on purpose, as in cordonNode (see nodeActionContext).
	ctx := context.Background()

	// Get current node state
	node, err := clientset.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("failed to get node: %w", err)
	}

	// Check if already uncordoned (idempotency)
	if !node.Spec.Unschedulable {
		nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"node_name": nodeName,
		}).Debug("Node already uncordoned, skipping")
		return nil // Already uncordoned, success
	}

	// Remove unschedulable
	node.Spec.Unschedulable = false

	// Update node
	_, err = clientset.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{FieldManager: ActionFieldManager})
	if err != nil {
		return fmt.Errorf("failed to update node: %w", err)
	}

	return nil
}

// sendNodeUpdate sends a NodeStatusUpdate to the stream.
//
// Parameters:
//   - stream: Server stream for sending updates
//   - nodeName: Name of node
//   - status: Current status (PENDING, IN_PROGRESS, SUCCESS, FAILED)
//   - err: Error if status is FAILED (can be nil)
//
// Helper function to reduce code duplication in executeCordon/executeUncordon.
func (nh *NodeHandler) sendNodeUpdate(
	stream pbv1.ActionService_ExecuteNodeActionServer,
	nodeName string,
	status pbv1.NodeStatusUpdate_Status,
	err error,
) {
	update := &pbv1.NodeStatusUpdate{
		NodeName:  nodeName,
		Status:    status,
		Timestamp: timestamppb.Now(),
	}

	// Add error message if present
	if err != nil {
		update.ErrorMessage = err.Error()
	}

	// Send update (ignore send errors, best effort)
	_ = stream.Send(&pbv1.NodeActionUpdate{
		Update: &pbv1.NodeActionUpdate_NodeStatus{
			NodeStatus: update,
		},
	})
}
