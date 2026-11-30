// Package operations provides DELETE operation implementation for bulk resource deletion.
//
// DELETE operation supports three types of selectors:
// - Label selector: "app=nginx,tier=backend"
// - Field selector: "status.phase=Failed"
// - Resource names: List of specific resource names
//
// Features:
// - Streaming progress updates (PENDING → IN_PROGRESS → SUCCESS/FAILED)
// - Grace period support for graceful shutdown
// - Force delete option for immediate deletion
// - Continue-on-error: Failed deletes don't abort the operation
// - Detailed error reporting per resource
//
// Memory efficiency:
// - Processes resources one by one without buffering all in memory
// - Releases Kubernetes client after operation
// - Suitable for bulk operations with 1000+ resources
package operations

import (
	"context"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

const (
	// DefaultGracePeriodSeconds is the default grace period for resource deletion.
	// This allows pods to gracefully shutdown before forced termination.
	DefaultGracePeriodSeconds = 30
)

// ExecuteBulkDelete performs bulk deletion of Kubernetes resources with streaming progress.
//
// Parameters:
//   - ctx: Context for the operation (supports cancellation)
//   - req: Delete request with cluster ID, namespace, resource type, and selector
//   - stream: gRPC stream for sending progress updates
//
// Returns:
//   - error: Error only if critical failure prevents operation start
//
// Selector types:
// - LabelSelector: Kubernetes label selector (e.g., "app=nginx,tier=backend")
// - FieldSelector: Kubernetes field selector (e.g., "status.phase=Failed")
// - Names: List of specific resource names
//
// Progress updates:
//   - PENDING: Resource identified and queued for deletion
//   - IN_PROGRESS: Delete request sent to Kubernetes API
//   - SUCCESS: Resource successfully deleted
//   - FAILED: Delete failed with error message
//
// Final summary includes:
//   - Total targets
//   - Successful deletions
//   - Failed deletions
//   - List of failed resource names
//   - Operation duration
//
// Error handling:
// - Continue-on-error: Failed deletes don't abort the operation
// - Each resource gets individual status update
// - Final summary shows overall success rate
//
// Memory efficiency:
// - Processes resources sequentially without buffering all in memory
// - Immediately sends progress updates (no accumulation)
// - Suitable for deleting 1000+ resources
func (h *OperationHandler) ExecuteBulkDelete(
	ctx context.Context,
	req *pbv1.BulkActionRequest,
	stream BulkActionStream,
) error {
	startTime := time.Now()

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":    req.ClusterId,
		"namespace":     req.Namespace,
		"resource_type": req.ResourceType,
	}).Info("Starting bulk delete operation")

	// Parse GVR using unified 3-tier ClusterManager.ParseGVR
	gvr, err := h.clusterManager.ParseGVRContext(ctx, req.ClusterId, req.ResourceType)
	if err != nil {
		return fmt.Errorf("failed to parse resource type %q: %w", req.ResourceType, err)
	}

	// The operation's own client and request rate (bulk_runner.go)
	client, cleanup, err := h.bulkDynamicClient(ctx, req.ClusterId)
	if err != nil {
		return fmt.Errorf("failed to get Kubernetes client: %w", err)
	}
	defer cleanup()

	// Get target resources based on selector
	resources, err := h.getTargetResources(ctx, client, gvr, req)
	if err != nil {
		return fmt.Errorf("failed to get target resources: %w", err)
	}

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":    req.ClusterId,
		"resource_type": req.ResourceType,
		"target_count":  len(resources),
	}).Info("Found target resources for deletion")

	// Create progress streamer
	ps := NewProgressStreamer(stream, h.logger)

	successful, failed, failedTargets, notStarted, stopped := h.deleteResources(ctx, client, gvr, req, ps, resources)
	if err := bulkInterrupted(ctx, h.logger, req.ClusterId, "delete", len(resources), notStarted, stopped); err != nil {
		return err
	}

	// Send final summary
	totalTargets := int32(len(resources))
	err = ps.SendJobSummary(totalTargets, successful, failed, startTime, failedTargets)
	if err != nil {
		h.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"error": err.Error(),
		}).Error("Failed to send job summary")
		return fmt.Errorf("failed to send job summary: %w", err)
	}

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":    req.ClusterId,
		"resource_type": req.ResourceType,
		"total":         totalTargets,
		"successful":    successful,
		"failed":        failed,
		"duration_ms":   time.Since(startTime).Milliseconds(),
	}).Info("Completed bulk delete operation")

	return nil
}

// deleteResources deletes every resource through runBulk, streaming each
// one's PENDING and IN_PROGRESS as it starts and its SUCCESS or FAILED as it
// ends; notStarted are the resources left untouched by a cancelled caller or
// by stopped, the cluster failure that ended the operation (clusterFailure).
func (h *OperationHandler) deleteResources(
	ctx context.Context,
	client dynamic.Interface,
	gvr schema.GroupVersionResource,
	req *pbv1.BulkActionRequest,
	progress *ProgressStreamer,
	resources []string,
) (successful, failed int32, failedTargets []string, notStarted int, stopped error) {
	notStarted, stopped = runBulk(ctx, resources, h.bulk.workerCount(),
		func(ctx context.Context, resourceName string) (struct{}, error) {
			return struct{}{}, h.deleteResource(ctx, client, gvr, req.Namespace, resourceName, req.DeleteParams)
		},
		bulkHooks[struct{}]{
			stops: func(err error) bool { return clusterFailure(err, req.ClusterId) },
			begin: func(resourceName string) {
				_ = progress.SendTargetStatus(resourceName, pbv1.TargetStatusUpdate_PENDING, "")
				_ = progress.SendTargetStatus(resourceName, pbv1.TargetStatusUpdate_IN_PROGRESS, "")
			},
			end: func(resourceName string, _ struct{}, err error) {
				if err != nil {
					_ = progress.SendTargetStatus(resourceName, pbv1.TargetStatusUpdate_FAILED, err.Error())
					failed++
					failedTargets = append(failedTargets, resourceName)

					h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
						"cluster_id":    req.ClusterId,
						"resource_type": req.ResourceType,
						"resource_name": resourceName,
						"error":         err.Error(),
					}).Error("Failed to delete resource")
					return
				}
				_ = progress.SendTargetStatus(resourceName, pbv1.TargetStatusUpdate_SUCCESS, "")
				successful++

				h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
					"cluster_id":    req.ClusterId,
					"resource_type": req.ResourceType,
					"resource_name": resourceName,
				}).Info("Successfully deleted resource")
			},
		})
	return successful, failed, failedTargets, notStarted, stopped
}

// getTargetResources returns the list of resource names based on the selector.
// Supports label selector, field selector, or explicit names list.
func (h *OperationHandler) getTargetResources(
	ctx context.Context,
	client dynamic.Interface,
	gvr schema.GroupVersionResource,
	req *pbv1.BulkActionRequest,
) ([]string, error) {
	switch selector := req.TargetSelector.(type) {
	case *pbv1.BulkActionRequest_LabelSelector:
		// Use label selector
		resources, err := h.ListResources(ctx, client, gvr, req.Namespace, selector.LabelSelector, "")
		if err != nil {
			return nil, fmt.Errorf("failed to list resources by label selector: %w", err)
		}
		names := make([]string, len(resources))
		for i, res := range resources {
			names[i] = res.GetName()
		}
		return names, nil

	case *pbv1.BulkActionRequest_FieldSelector:
		// Use field selector
		resources, err := h.ListResources(ctx, client, gvr, req.Namespace, "", selector.FieldSelector)
		if err != nil {
			return nil, fmt.Errorf("failed to list resources by field selector: %w", err)
		}
		names := make([]string, len(resources))
		for i, res := range resources {
			names[i] = res.GetName()
		}
		return names, nil

	case *pbv1.BulkActionRequest_Names:
		// Use explicit names list
		return selector.Names.Names, nil

	default:
		return nil, fmt.Errorf("no target selector specified")
	}
}

// deleteResource deletes a single Kubernetes resource.
// Supports grace period and force delete options.
//
// TODO: Add propagation_policy field to DeleteParams proto for client control.
// Currently hardcoded to Background for cascade delete (Jobs → Pods).
// See: https://kubernetes.io/docs/concepts/architecture/garbage-collection/#cascading-deletion
func (h *OperationHandler) deleteResource(
	ctx context.Context,
	client dynamic.Interface,
	gvr schema.GroupVersionResource,
	namespace string,
	resourceName string,
	params *pbv1.DeleteParams,
) error {
	// Prepare delete options
	deleteOptions := metav1.DeleteOptions{}

	// Set propagation policy to Background for cascade delete
	// Without this, Jobs leave orphan Pods instead of deleting them
	// TODO: Make configurable via DeleteParams.propagation_policy proto field
	propagationPolicy := metav1.DeletePropagationBackground
	deleteOptions.PropagationPolicy = &propagationPolicy

	if params != nil {
		// Set grace period
		if params.GracePeriodSeconds > 0 {
			gracePeriod := params.GracePeriodSeconds
			deleteOptions.GracePeriodSeconds = &gracePeriod
		} else {
			// Use default grace period
			gracePeriod := int64(DefaultGracePeriodSeconds)
			deleteOptions.GracePeriodSeconds = &gracePeriod
		}

		// Set force delete (immediate termination)
		if params.Force {
			gracePeriod := int64(0)
			deleteOptions.GracePeriodSeconds = &gracePeriod
		}
	} else {
		// Use default grace period if params not specified
		gracePeriod := int64(DefaultGracePeriodSeconds)
		deleteOptions.GracePeriodSeconds = &gracePeriod
	}

	// Get resource interface
	var resourceInterface dynamic.ResourceInterface
	if namespace != "" {
		resourceInterface = client.Resource(gvr).Namespace(namespace)
	} else {
		resourceInterface = client.Resource(gvr)
	}

	// Delete resource
	err := resourceInterface.Delete(ctx, resourceName, deleteOptions)
	if err != nil {
		return fmt.Errorf("failed to delete resource %s: %w", resourceName, err)
	}

	return nil
}
