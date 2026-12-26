// Package operations provides RESTART operation implementation.
//
// This file implements executeRestart - restarting workloads using
// Kubernetes rollout restart mechanism via annotation patch.
//
// Features:
// - Bulk restart with selectors (label/field/names)
// - Streaming progress updates (PENDING → IN_PROGRESS → SUCCESS/FAILED)
// - Continue-on-error (one failure doesn't abort entire operation)
// - Support for Deployment, StatefulSet, DaemonSet
//
// Rollout restart mechanism:
// Uses annotation patch to trigger rolling update:
// - Annotation: kubectl.kubernetes.io/restartedAt
// - Location: spec.template.metadata.annotations
// - Effect: Kubernetes detects template change → initiates rolling update
// - Result: Pods gradually recreated (RollingUpdate strategy)
//
// ReplicaSet limitation:
// ReplicaSet does not support restart (managed by Deployment).
// RESTART on ReplicaSet will return InvalidArgument error.
//
// Memory efficiency:
// - A few workloads at a time through runBulk (bulk_runner.go), no accumulation in memory
// - Streaming updates without buffering
// - Client cleanup after operation
package operations

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// executeRestart performs RESTART operation on workloads.
//
// Parameters:
//   - req: WorkloadActionRequest with restart parameters
//   - stream: Server stream for sending progress updates
//
// Returns:
//   - error: gRPC error if operation setup fails
//
// Workflow:
//  1. Validate workload type (ReplicaSet not supported)
//  2. Get target workloads (via selector)
//  3. For each workload:
//     - Send PENDING update
//     - Send IN_PROGRESS update
//     - Execute restart (patch annotation)
//     - Send SUCCESS/FAILED update
//  4. Send final JobSummary
//
// Error handling:
// - InvalidArgument: ReplicaSet restart attempt
// - NotFound: No workloads matched selector
// - Continue-on-error: Individual failures don't abort operation
//
// Rollout restart:
// - Patches spec.template.metadata.annotations with restartedAt timestamp
// - Kubernetes controller detects template change
// - Initiates rolling update (creates new ReplicaSet for Deployment)
// - Old pods gracefully terminated, new pods created
func (wh *WorkloadHandler) executeRestart(
	req *pbv1.WorkloadActionRequest,
	stream pbv1.ActionService_ExecuteWorkloadActionServer,
) error {
	ctx := stream.Context()
	startTime := time.Now()

	// ReplicaSet does not support restart
	if req.WorkloadType == pbv1.WorkloadType_REPLICASET {
		return status.Error(codes.InvalidArgument,
			"ReplicaSet does not support RESTART operation (use Deployment instead)")
	}

	wh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":    req.ClusterId,
		"namespace":     req.Namespace,
		"workload_type": req.WorkloadType.String(),
	}).Info("Starting RESTART operation")

	// Get GVR for workload type
	gvr, err := wh.getWorkloadGVR(req.WorkloadType)
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "invalid workload type: %v", err)
	}

	// The operation's own client and request rate (bulk_runner.go)
	dynamicClient, cleanup, err := wh.handler.bulkDynamicClient(ctx, req.ClusterId)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to get kubernetes client: %v", err)
	}
	defer cleanup()

	// Get list of target workloads
	workloadNames, err := wh.getTargetWorkloads(ctx, dynamicClient, req.Namespace, gvr, req)
	if err != nil {
		return targetWorkloadsError(err, req.ClusterId)
	}

	totalTargets := len(workloadNames)
	if totalTargets == 0 {
		return status.Error(codes.NotFound, "no workloads matched selector")
	}

	wh.logger.TypedInfof(logpkg.LogTypeKubernetes,
		"Found %d workload(s) to restart", totalTargets)

	metricsRecorder := wh.newMetricsRecorder(req, "restart")
	result := wh.runWorkloadMutations(
		ctx, stream, req.ClusterId, workloadNames, metricsRecorder, workloadMutation{
			apply: func(ctx context.Context, name string) (int32, error) {
				return 0, wh.restartWorkload(ctx, dynamicClient, req.Namespace, gvr, name)
			},
			failureMessage: "Failed to restart workload",
			failureMetric:  "restart_failed",
			successLog: func(name string, _ int32) {
				wh.logger.TypedInfof(logpkg.LogTypeKubernetes,
					"Successfully restarted workload: %s/%s", req.Namespace, name)
			},
		})
	if err := bulkInterrupted(ctx, wh.logger, req.ClusterId, "restart", totalTargets,
		result.notStarted, result.stopped); err != nil {
		return err
	}

	return wh.finishRestart(stream, startTime, totalTargets, result.successful, result.failed,
		result.failedTargets, metricsRecorder)
}

func (wh *WorkloadHandler) finishRestart(
	stream pbv1.ActionService_ExecuteWorkloadActionServer,
	startTime time.Time,
	totalTargets, successful, failed int,
	failedTargets []string,
	metricsRecorder *workloadMetricsRecorder,
) error {
	return wh.finishSimpleWorkloadMutation(stream, startTime, totalTargets, successful, failed,
		failedTargets, metricsRecorder, "RESTART operation completed")
}

// restartWorkload executes rollout restart for a single workload.
//
// Parameters:
//   - ctx: Context for the operation
//   - client: Dynamic Kubernetes client
//   - namespace: Namespace of the workload
//   - gvr: GroupVersionResource for the workload
//   - name: Name of the workload
//
// Returns:
//   - error: Error if restart fails
//
// Implementation:
// - Creates strategic merge patch with restartedAt annotation
// - Annotation location: spec.template.metadata.annotations
// - Annotation key: kubectl.kubernetes.io/restartedAt
// - Annotation value: RFC3339 timestamp (e.g., "2025-10-21T12:00:00Z")
// - Patch type: StrategicMergePatchType
//
// Effect:
// - Kubernetes controller detects template change
// - Initiates rolling update (for Deployment: creates new ReplicaSet)
// - Pods gradually recreated according to RollingUpdate strategy
// - Old pods gracefully terminated (preStop hooks executed)
//
// Supported workload types:
// - Deployment: standard rolling update
// - StatefulSet: ordered rolling update (from last to first)
// - DaemonSet: one pod per node, gradual update
func (wh *WorkloadHandler) restartWorkload(
	ctx context.Context,
	client dynamic.Interface,
	namespace string,
	gvr schema.GroupVersionResource,
	name string,
) error {
	// Generate RFC3339 timestamp for annotation
	timestamp := time.Now().UTC().Format(time.RFC3339)

	// Prepare strategic merge patch
	// Path: spec.template.metadata.annotations["kubectl.kubernetes.io/restartedAt"]
	patch := map[string]interface{}{
		"spec": map[string]interface{}{
			"template": map[string]interface{}{
				"metadata": map[string]interface{}{
					"annotations": map[string]interface{}{
						"kubectl.kubernetes.io/restartedAt": timestamp,
					},
				},
			},
		},
	}

	patchBytes, err := json.Marshal(patch)
	if err != nil {
		return fmt.Errorf("failed to marshal patch: %w", err)
	}

	// Apply patch
	_, err = client.Resource(gvr).
		Namespace(namespace).
		Patch(ctx, name, types.StrategicMergePatchType, patchBytes, metav1.PatchOptions{FieldManager: ActionFieldManager})
	if err != nil {
		return fmt.Errorf("failed to patch workload: %w", err)
	}

	wh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"namespace": namespace,
		"name":      name,
		"timestamp": timestamp,
	}).Info("Workload restart triggered (rollout restart)")

	return nil
}
