// Package operations provides SCALE operation implementation.
//
// This file implements executeScale - scaling workload replicas.
//
// Features:
// - Bulk scale with selectors (label/field/names)
// - Streaming progress updates (PENDING → IN_PROGRESS → SUCCESS/FAILED)
// - Continue-on-error (one failure doesn't abort entire operation)
// - Current replicas tracking (from the update's response)
// - Support for Deployment, StatefulSet, ReplicaSet
//
// Requests:
//   - Scale to 0: the /scale subresource, GET then PUT
//     (/apis/apps/v1/namespaces/{ns}/deployments/{name}/scale)
//   - Scale up: one merge patch of the object that also drops the replica
//     count SUSPEND recorded (vortilis.com/original-replicas); refused by the
//     API (no permission to change the object, an admission policy) it goes
//     through the /scale subresource as before, the record left for RESUME
//     ("already running") or the next SUSPEND to replace
//
// DaemonSet limitation:
// DaemonSet does not support scale (managed by node selector).
// SCALE on DaemonSet will return InvalidArgument error.
//
// Concurrency and memory:
//   - Targets run through runBulk (bulk_runner.go): a few at a time on the
//     operation's own request rate, stopping when the caller cancels
//   - Streaming updates without buffering
//   - Client cleanup after operation
package operations

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	scoutk8s "vortilis.com/vorpilot/internal/kubernetes"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// executeScale performs SCALE operation on workloads.
//
// Parameters:
//   - req: WorkloadActionRequest with scale params
//   - stream: Server stream for sending progress updates
//
// Returns:
//   - error: gRPC error if operation setup fails
//
// Workflow:
//  1. Validate scale params (replicas >= 0)
//  2. Get target workloads (via selector; names are taken as given)
//  3. For each workload, a few at a time:
//     - Send PENDING update
//     - Send IN_PROGRESS update
//     - Scale it (to 0 through its Scale subresource, up in one merge patch)
//     - Send SUCCESS (with the replicas the update reports) or FAILED
//  4. Send final JobSummary (finishSimpleWorkloadMutation)
//
// Error handling:
// - InvalidArgument: Invalid params or DaemonSet scale attempt
// - NotFound: No workloads matched selector
// - Canceled: The caller cancelled the stream; no further workload starts
// - Continue-on-error: Individual failures don't abort operation
func (wh *WorkloadHandler) executeScale(
	req *pbv1.WorkloadActionRequest,
	stream pbv1.ActionService_ExecuteWorkloadActionServer,
) error {
	ctx := stream.Context()
	startTime := time.Now()

	targetReplicas, err := validateScaleRequest(req)
	if err != nil {
		return err
	}

	wh.logScaleStart(req, targetReplicas)

	// Get workload GVR
	gvr, err := wh.getWorkloadGVR(req.WorkloadType)
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "invalid workload type: %v", err)
	}

	dynamicClient, clientset, release, err := wh.bulkClients(ctx, req.ClusterId)
	if err != nil {
		return err
	}
	defer release()

	// Get target workloads
	workloadNames, err := wh.getTargetWorkloads(ctx, dynamicClient, req.Namespace, gvr, req)
	if err != nil {
		return targetWorkloadsError(err, req.ClusterId)
	}

	totalTargets := len(workloadNames)
	if totalTargets == 0 {
		return status.Error(codes.NotFound, "no workloads matched selector")
	}

	wh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"total_targets":   totalTargets,
		"target_replicas": targetReplicas,
	}).Info("Found target workloads for SCALE")

	metricsRecorder := wh.newMetricsRecorder(req, "scale")
	result := wh.runWorkloadMutations(ctx, stream, req.ClusterId, workloadNames, metricsRecorder, workloadMutation{
		apply: func(ctx context.Context, name string) (int32, error) {
			if targetReplicas > 0 {
				return wh.scaleUpClearingRecord(ctx, dynamicClient.Resource(gvr).Namespace(req.Namespace),
					clientset, req.Namespace, req.WorkloadType, name, targetReplicas)
			}
			// Scale to 0 records nothing: a later RESUME has nothing to bring back.
			return wh.scaleWorkload(ctx, clientset, req.Namespace, req.WorkloadType, name, targetReplicas)
		},
		targetReplicas: targetReplicas,
		failureMessage: "Failed to scale workload",
		failureMetric:  "scale_failed",
		successLog: func(name string, currentReplicas int32) {
			wh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"workload_name":    name,
				"current_replicas": currentReplicas,
				"target_replicas":  targetReplicas,
			}).Info("Workload scaled successfully")
		},
	})
	if err := bulkInterrupted(ctx, wh.logger, req.ClusterId, "scale", totalTargets,
		result.notStarted, result.stopped); err != nil {
		return err
	}

	return wh.finishSimpleWorkloadMutation(stream, startTime, totalTargets, result.successful, result.failed,
		result.failedTargets, metricsRecorder, "SCALE operation completed")
}

func (wh *WorkloadHandler) logScaleStart(req *pbv1.WorkloadActionRequest, targetReplicas int32) {
	wh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": req.ClusterId, "namespace": req.Namespace,
		"workload_type": req.WorkloadType.String(), "target_replicas": targetReplicas,
	}).Info("Starting SCALE operation")
}

func validateScaleRequest(req *pbv1.WorkloadActionRequest) (int32, error) {
	params := req.GetScale()
	if params == nil {
		return 0, status.Error(codes.InvalidArgument, "scale params required for SCALE action")
	}
	if params.Replicas < 0 {
		return 0, status.Errorf(codes.InvalidArgument, "replicas must be >= 0, got: %d", params.Replicas)
	}
	if req.WorkloadType == pbv1.WorkloadType_DAEMONSET {
		return 0, status.Error(codes.InvalidArgument,
			"DaemonSet does not support SCALE operation (managed by node selector)")
	}
	return params.Replicas, nil
}

// bulkClients are one bulk operation's clients on its own request rate
// (bulk_runner.go): the dynamic client reads and patches objects and resolves
// a selector, the typed clientset — built from the same config and so on the
// same token bucket — reaches the scale subresource. Eager USER intent: a
// user-initiated action MAY open a browser on a LikelyInteractive cluster
// (acquireAllowed=true, no cooldown gate); impersonation is stamped from ctx
// inside GetExecRestConfig. release frees both; the error is a gRPC status.
func (wh *WorkloadHandler) bulkClients(
	ctx context.Context, clusterID string,
) (dynamic.Interface, kubernetes.Interface, func(), error) {
	config, err := wh.handler.bulkRestConfig(ctx, clusterID)
	if err != nil {
		return nil, nil, nil, status.Errorf(codes.Internal, "failed to get cluster config: %v", err)
	}
	dynamicClient, cleanup, err := scoutk8s.NewRequestDynamicClient(config)
	if err != nil {
		return nil, nil, nil, status.Errorf(codes.Internal, "failed to get Kubernetes client: %v", err)
	}
	clientset, releaseClientset, err := scoutk8s.NewRequestTypedClient(config)
	if err != nil {
		cleanup()
		return nil, nil, nil, status.Errorf(codes.Internal, "failed to create clientset: %v", err)
	}
	return dynamicClient, clientset, func() { releaseClientset(); cleanup() }, nil
}

// scaleWorkload scales a single workload using Scale subresource API.
//
// Parameters:
//   - ctx: Context for the operation
//   - clientset: Kubernetes clientset for Scale API access
//   - namespace: Namespace of the workload
//   - workloadType: Type of workload (for routing)
//   - name: Name of the workload
//   - replicas: Target replica count
//
// Returns:
//   - int32: The workload's current replicas as the update reports them
//     (status.replicas, still the count before this change takes effect)
//   - error: Error if scale fails; a workload that does not exist fails here
//     with the API's NotFound
//
// Uses Scale subresource API for atomic updates.
// Scale API is supported by: Deployment, StatefulSet, ReplicaSet, ReplicationController.
func (wh *WorkloadHandler) scaleWorkload(
	ctx context.Context,
	clientset kubernetes.Interface,
	namespace string,
	workloadType pbv1.WorkloadType,
	name string,
	replicas int32,
) (int32, error) {
	currentScale, err := getScale(ctx, clientset, namespace, workloadType, name)
	if err != nil {
		return 0, fmt.Errorf("failed to get scale: %w", err)
	}
	currentScale.Spec.Replicas = replicas
	updated, err := updateScale(ctx, clientset, namespace, workloadType, name, currentScale)
	if err != nil {
		return 0, fmt.Errorf("failed to update scale: %w", err)
	}
	return updated.Status.Replicas, nil
}

// scaleUpClearingRecord scales a workload to replicas > 0 in one merge patch
// that also drops the replica count SUSPEND recorded: scaled up by hand, the
// workload is no longer suspended, and a later RESUME must not bring back the
// stale count. Removing an absent key changes nothing. A patch the API refuses
// for any reason but a missing workload — no permission to change the object,
// an admission policy on it — scales through the scale subresource as before
// (the record stays): Scale did that before it dropped records, and a refusal
// of the object is no refusal of its scale.
func (wh *WorkloadHandler) scaleUpClearingRecord(
	ctx context.Context,
	target dynamic.ResourceInterface,
	clientset kubernetes.Interface,
	namespace string,
	workloadType pbv1.WorkloadType,
	name string,
	replicas int32,
) (int32, error) {
	patch := fmt.Sprintf(`{"metadata":{"annotations":{%q:null}},"spec":{"replicas":%d}}`,
		AnnotationOriginalReplicas, replicas)
	updated, err := target.Patch(ctx, name, types.MergePatchType, []byte(patch), metav1.PatchOptions{FieldManager: ActionFieldManager})
	var refused apierrors.APIStatus
	if err != nil && errors.As(err, &refused) && !apierrors.IsNotFound(err) {
		return wh.scaleWorkload(ctx, clientset, namespace, workloadType, name, replicas)
	}
	if err != nil {
		return 0, fmt.Errorf("failed to scale workload: %w", err)
	}
	current, _, _ := unstructured.NestedInt64(updated.Object, "status", "replicas")
	return int32(current), nil
}

// getScale reads a workload's scale subresource.
func getScale(
	ctx context.Context, clientset kubernetes.Interface, namespace string, workloadType pbv1.WorkloadType, name string,
) (*autoscalingv1.Scale, error) {
	switch workloadType {
	case pbv1.WorkloadType_DEPLOYMENT:
		return clientset.AppsV1().Deployments(namespace).GetScale(ctx, name, metav1.GetOptions{})
	case pbv1.WorkloadType_STATEFULSET:
		return clientset.AppsV1().StatefulSets(namespace).GetScale(ctx, name, metav1.GetOptions{})
	case pbv1.WorkloadType_REPLICASET:
		return clientset.AppsV1().ReplicaSets(namespace).GetScale(ctx, name, metav1.GetOptions{})
	default:
		return nil, fmt.Errorf("unsupported workload type for scale: %v", workloadType)
	}
}

// updateScale writes a workload's scale subresource.
func updateScale(
	ctx context.Context, clientset kubernetes.Interface, namespace string, workloadType pbv1.WorkloadType, name string,
	scale *autoscalingv1.Scale,
) (*autoscalingv1.Scale, error) {
	options := metav1.UpdateOptions{FieldManager: ActionFieldManager}
	switch workloadType {
	case pbv1.WorkloadType_DEPLOYMENT:
		return clientset.AppsV1().Deployments(namespace).UpdateScale(ctx, name, scale, options)
	case pbv1.WorkloadType_STATEFULSET:
		return clientset.AppsV1().StatefulSets(namespace).UpdateScale(ctx, name, scale, options)
	case pbv1.WorkloadType_REPLICASET:
		return clientset.AppsV1().ReplicaSets(namespace).UpdateScale(ctx, name, scale, options)
	default:
		return nil, fmt.Errorf("unsupported workload type for scale: %v", workloadType)
	}
}

// sendWorkloadUpdate sends a WorkloadStatusUpdate to the stream.
//
// Parameters:
//   - stream: Server stream for sending updates
//   - name: Workload name
//   - status: Current status (PENDING/IN_PROGRESS/SUCCESS/FAILED)
//   - currentReplicas: Current replica count (0 if not applicable)
//   - targetReplicas: Target replica count
//   - errorMsg: Error message (empty if no error)
//
// Returns:
//   - error: Error if stream send fails
//
// Constructs WorkloadStatusUpdate and sends it via stream.
// Timestamp is set to current time.
func (wh *WorkloadHandler) sendWorkloadUpdate(
	stream pbv1.ActionService_ExecuteWorkloadActionServer,
	name string,
	status pbv1.WorkloadStatusUpdate_Status,
	currentReplicas, targetReplicas int32,
	errorMsg string,
) error {
	update := &pbv1.WorkloadStatusUpdate{
		WorkloadName:    name,
		Status:          status,
		CurrentReplicas: currentReplicas,
		TargetReplicas:  targetReplicas,
		ErrorMessage:    errorMsg,
		Timestamp:       timestamppb.Now(),
	}

	return stream.Send(&pbv1.WorkloadActionUpdate{
		Update: &pbv1.WorkloadActionUpdate_WorkloadStatus{
			WorkloadStatus: update,
		},
	})
}
