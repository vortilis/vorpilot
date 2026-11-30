// Package operations provides workload-specific operations.
//
// This file implements WorkloadHandler - coordinator for workload operations:
//   - SCALE: Change replica count for workloads
//   - RESTART: Trigger rollout restart
//   - SET_IMAGE: Update container image
//   - SET_ENV: Manage environment variables
//   - SUSPEND / RESUME: Stop a workload recording how to bring it back, and
//     bring it back (workload_suspend.go, workload_suspend_daemonset.go)
//
// The handler routes requests to specialized operation implementations
// and provides common functionality for workload management.
//
// Supported workload types:
// - Deployment (apps/v1)
// - StatefulSet (apps/v1)
// - DaemonSet (apps/v1) - no SCALE; SUSPEND/RESUME through its node selector
// - ReplicaSet (apps/v1) - no RESTART; SUSPEND/RESUME only when no Deployment controls it
//
// All operations support bulk mode with selectors and streaming progress;
// their targets run through runBulk (bulk_runner.go).
package operations

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// WorkloadHandler coordinates operations on workload resources.
// It provides routing to specialized handlers and common workload utilities.
type WorkloadHandler struct {
	handler        *OperationHandler
	clusterManager *kubernetes.ClusterManager
	logger         *logpkg.Logger
	metrics        interface{} // Phase7Metrics interface (to avoid import cycle)
}

// workloadMutation is one bulk workload operation as runWorkloadMutations
// drives it: apply changes one workload and returns the replicas it reports
// (zero when the operation has none to tell), all toward targetReplicas.
// applyOutcome, when set, is used instead: SUSPEND and RESUME tell per
// workload their target, the kind of change and a note for the row.
type workloadMutation struct {
	apply          func(ctx context.Context, name string) (currentReplicas int32, err error)
	applyOutcome   func(ctx context.Context, name string) (workloadOutcome, error)
	targetReplicas int32
	failureMessage string
	failureMetric  string
	successLog     func(name string, currentReplicas int32)
}

// finishSimpleWorkloadMutation sends the summary of a workload operation
// (scale, restart, set image, set env, suspend, resume) and ends the stream OK,
// even when every target failed: the summary says so, as for delete and
// label. An error after the summary made one outcome read differently by the
// two transports (Wails resolved on the summary, gRPC-Web failed on the
// error). A summary that cannot be sent (the caller is gone) ends it Internal.
func (wh *WorkloadHandler) finishSimpleWorkloadMutation(
	stream pbv1.ActionService_ExecuteWorkloadActionServer,
	startTime time.Time,
	totalTargets, successful, failed int,
	failedTargets []string,
	metricsRecorder *workloadMetricsRecorder,
	completedMessage string,
) error {
	summary := &pbv1.JobSummary{
		TotalTargets: int32(totalTargets), Successful: int32(successful), Failed: int32(failed),
		StartedAt: timestamppb.New(startTime), CompletedAt: timestamppb.Now(), FailedTargets: failedTargets,
	}
	if err := stream.Send(&pbv1.WorkloadActionUpdate{
		Update: &pbv1.WorkloadActionUpdate_Summary{Summary: summary},
	}); err != nil {
		wh.logger.TypedErrorf(logpkg.LogTypeKubernetes, "Failed to send final JobSummary: %v", err)
		return status.Errorf(codes.Internal, "failed to send final summary: %v", err)
	}
	wh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"total": totalTargets, "successful": successful, "failed": failed,
		"duration_ms": time.Since(startTime).Milliseconds(),
	}).Info(completedMessage)
	metricsRecorder.recordOperationComplete(successful, failed)
	return nil
}

// workloadMutationResult counts one runWorkloadMutations; notStarted are the
// targets left untouched by a cancelled caller or by stopped, the cluster
// failure that ended the operation (clusterFailure).
type workloadMutationResult struct {
	successful, failed, notStarted int
	failedTargets                  []string
	stopped                        error
}

// runWorkloadMutations applies mutation to every workload through runBulk,
// streaming each one's PENDING and IN_PROGRESS as it starts and its SUCCESS or
// FAILED as it ends. A workload that does not exist fails on its own (the
// API's NotFound), so the first update goes out before any request.
func (wh *WorkloadHandler) runWorkloadMutations(
	ctx context.Context,
	stream pbv1.ActionService_ExecuteWorkloadActionServer,
	clusterID string,
	workloadNames []string,
	metricsRecorder *workloadMetricsRecorder,
	mutation workloadMutation,
) workloadMutationResult {
	var result workloadMutationResult
	target := mutation.targetReplicas
	apply := mutation.applyOutcome
	if apply == nil {
		apply = func(ctx context.Context, name string) (workloadOutcome, error) {
			replicas, err := mutation.apply(ctx, name)
			return workloadOutcome{replicas: replicas, target: target}, err
		}
	}
	result.notStarted, result.stopped = runBulk(ctx, workloadNames, wh.handler.bulk.workerCount(), apply,
		bulkHooks[workloadOutcome]{
			stops: func(err error) bool { return clusterFailure(err, clusterID) },
			begin: func(name string) {
				wh.sendWorkloadStatus(stream, name, pbv1.WorkloadStatusUpdate_PENDING, 0, target, "")
				wh.sendWorkloadStatus(stream, name, pbv1.WorkloadStatusUpdate_IN_PROGRESS, 0, target, "")
			},
			end: func(name string, outcome workloadOutcome, err error) {
				if err != nil {
					wh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
						"workload": name, "error": err.Error(),
					}).Error(mutation.failureMessage)
					wh.sendWorkloadStatus(stream, name, pbv1.WorkloadStatusUpdate_FAILED, 0, target, err.Error())
					result.failedTargets = append(result.failedTargets, name)
					result.failed++
					metricsRecorder.recordTargetFailure(mutation.failureMetric)
					return
				}
				wh.sendWorkloadResult(stream, name, outcome)
				mutation.successLog(name, outcome.replicas)
				result.successful++
				metricsRecorder.recordTargetSuccess()
			},
		})
	return result
}

// sendWorkloadStatus is sendWorkloadUpdate that logs a failed send: a dropped
// progress update must not fail the workload it reports.
func (wh *WorkloadHandler) sendWorkloadStatus(
	stream pbv1.ActionService_ExecuteWorkloadActionServer,
	name string,
	st pbv1.WorkloadStatusUpdate_Status,
	currentReplicas, targetReplicas int32,
	errorMsg string,
) {
	if err := wh.sendWorkloadUpdate(stream, name, st, currentReplicas, targetReplicas, errorMsg); err != nil {
		wh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"workload_name": name, "status": st.String(), "error": err.Error(),
		}).Warn("Failed to send workload status update")
	}
}

// sendWorkloadResult sends a workload's SUCCESS with its outcome (replicas,
// target, change, note), logging a failed send as sendWorkloadStatus does.
func (wh *WorkloadHandler) sendWorkloadResult(
	stream pbv1.ActionService_ExecuteWorkloadActionServer,
	name string,
	outcome workloadOutcome,
) {
	err := stream.Send(&pbv1.WorkloadActionUpdate{
		Update: &pbv1.WorkloadActionUpdate_WorkloadStatus{WorkloadStatus: &pbv1.WorkloadStatusUpdate{
			WorkloadName:    name,
			Status:          pbv1.WorkloadStatusUpdate_SUCCESS,
			CurrentReplicas: outcome.replicas,
			TargetReplicas:  outcome.target,
			Note:            outcome.note,
			Change:          outcome.change,
			Timestamp:       timestamppb.Now(),
		}},
	})
	if err != nil {
		wh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"workload_name": name, "status": "SUCCESS", "error": err.Error(),
		}).Warn("Failed to send workload status update")
	}
}

// NewWorkloadHandler creates a new handler for workload operations.
//
// Parameters:
//   - handler: Base operation handler for Kubernetes client access
//   - logger: Structured logger for operation logging
//   - metrics: Prometheus metrics (optional, can be nil)
//
// The handler delegates to the base handler for client management
// and provides workload-specific operation routing.
func NewWorkloadHandler(handler *OperationHandler, logger *logpkg.Logger, metrics interface{}) *WorkloadHandler {
	return &WorkloadHandler{
		handler:        handler,
		clusterManager: handler.clusterManager,
		logger:         logger,
		metrics:        metrics,
	}
}

// Execute performs a workload operation based on the request action type.
//
// Parameters:
//   - req: WorkloadActionRequest with operation details
//   - stream: Server stream for sending progress updates
//
// Returns:
//   - error: gRPC error if operation fails
//
// Routing:
//   - SCALE → executeScale
//   - RESTART → executeRestart
//   - SET_IMAGE → executeSetImage
//   - SET_ENV → executeSetEnv
//   - SUSPEND, RESUME → executeSuspendResume (workload_suspend.go)
//
// Error handling:
//   - InvalidArgument: Missing or invalid required fields
//   - NotFound: Resource not found
//   - Internal: Kubernetes API errors
func (wh *WorkloadHandler) Execute(
	req *pbv1.WorkloadActionRequest,
	stream pbv1.ActionService_ExecuteWorkloadActionServer,
) error {
	// Log request
	wh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":    req.ClusterId,
		"namespace":     req.Namespace,
		"workload_type": req.WorkloadType.String(),
		"action":        req.Action.String(),
	}).Info("Executing workload operation")

	// Validate basic parameters
	if err := wh.validateRequest(req); err != nil {
		return err
	}

	// Action-specific validation
	if err := wh.validateActionParams(req); err != nil {
		return err
	}

	// Route to appropriate handler based on action type
	switch req.Action {
	case pbv1.WorkloadActionType_SCALE:
		return wh.executeScale(req, stream)

	case pbv1.WorkloadActionType_RESTART:
		return wh.executeRestart(req, stream)

	case pbv1.WorkloadActionType_SET_IMAGE:
		return wh.executeSetImage(req, stream)

	case pbv1.WorkloadActionType_SET_ENV:
		return wh.executeSetEnv(req, stream)

	case pbv1.WorkloadActionType_SUSPEND, pbv1.WorkloadActionType_RESUME:
		return wh.executeSuspendResume(req, stream)

	default:
		return status.Errorf(codes.InvalidArgument, "unknown action type: %v", req.Action)
	}
}

// validateRequest validates common WorkloadActionRequest fields.
func (wh *WorkloadHandler) validateRequest(req *pbv1.WorkloadActionRequest) error {
	if req.ClusterId == "" {
		return status.Error(codes.InvalidArgument, "cluster_id is required")
	}

	if req.Namespace == "" {
		return status.Error(codes.InvalidArgument, "namespace is required")
	}

	// Validate target selector (at least one selector must be specified)
	if req.TargetSelector == nil {
		return status.Error(codes.InvalidArgument,
			"target selector required (label_selector, field_selector, or names)")
	}

	// Validate names list if specified
	if names := req.GetNames(); names != nil {
		if len(names.Names) == 0 {
			return status.Error(codes.InvalidArgument, "names list cannot be empty")
		}
	}

	return nil
}

// getWorkloadGVR returns GroupVersionResource for a workload type.
//
// Parameters:
//   - workloadType: Type of workload resource
//
// Returns:
//   - schema.GroupVersionResource: GVR for the workload
//   - error: Error if workload type is unknown
//
// Mappings:
//   - DEPLOYMENT → apps/v1/deployments
//   - STATEFULSET → apps/v1/statefulsets
//   - DAEMONSET → apps/v1/daemonsets
//   - REPLICASET → apps/v1/replicasets
func (wh *WorkloadHandler) getWorkloadGVR(workloadType pbv1.WorkloadType) (schema.GroupVersionResource, error) {
	switch workloadType {
	case pbv1.WorkloadType_DEPLOYMENT:
		return schema.GroupVersionResource{
			Group:    "apps",
			Version:  "v1",
			Resource: "deployments",
		}, nil

	case pbv1.WorkloadType_STATEFULSET:
		return schema.GroupVersionResource{
			Group:    "apps",
			Version:  "v1",
			Resource: "statefulsets",
		}, nil

	case pbv1.WorkloadType_DAEMONSET:
		return schema.GroupVersionResource{
			Group:    "apps",
			Version:  "v1",
			Resource: "daemonsets",
		}, nil

	case pbv1.WorkloadType_REPLICASET:
		return schema.GroupVersionResource{
			Group:    "apps",
			Version:  "v1",
			Resource: "replicasets",
		}, nil

	default:
		return schema.GroupVersionResource{}, fmt.Errorf("unknown workload type: %v", workloadType)
	}
}

// getTargetWorkloads returns list of workload names matching the selector.
//
// Parameters:
//   - ctx: Context for the operation
//   - client: Dynamic Kubernetes client
//   - namespace: Namespace to search in
//   - gvr: GroupVersionResource for the workload type
//   - req: Request with selector configuration
//
// Returns:
//   - []string: List of matching workload names
//   - error: Error if listing fails
//
// Selector types:
//   - label_selector: Kubernetes label selector (e.g., "tier=backend")
//   - field_selector: Kubernetes field selector
//   - names: Explicit list of resource names, unchecked (see below)
func (wh *WorkloadHandler) getTargetWorkloads(
	ctx context.Context,
	client dynamic.Interface,
	namespace string,
	gvr schema.GroupVersionResource,
	req *pbv1.WorkloadActionRequest,
) ([]string, error) {
	var workloadNames []string

	switch selector := req.TargetSelector.(type) {
	case *pbv1.WorkloadActionRequest_LabelSelector:
		// List workloads using label selector
		list, err := client.Resource(gvr).Namespace(namespace).List(ctx, metav1.ListOptions{
			LabelSelector: selector.LabelSelector,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to list workloads: %w", err)
		}

		// Extract names
		for _, item := range list.Items {
			workloadNames = append(workloadNames, item.GetName())
		}

	case *pbv1.WorkloadActionRequest_FieldSelector:
		// List workloads using field selector
		list, err := client.Resource(gvr).Namespace(namespace).List(ctx, metav1.ListOptions{
			FieldSelector: selector.FieldSelector,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to list workloads: %w", err)
		}

		// Extract names
		for _, item := range list.Items {
			workloadNames = append(workloadNames, item.GetName())
		}

	case *pbv1.WorkloadActionRequest_Names:
		// Taken as given, with no request of their own: checking each name
		// first held back the first progress update by one request per name
		// at the client's rate. A name that no longer exists fails on its own,
		// with the API's NotFound, when the operation reaches it.
		workloadNames = selector.Names.Names

	default:
		return nil, fmt.Errorf("unknown selector type: %T", selector)
	}

	return workloadNames, nil
}

// targetWorkloadsError maps a getTargetWorkloads failure to a gRPC status so
// callers can tell an unreachable cluster from a denied request (k8sstatus).
func targetWorkloadsError(err error, clusterID string) error {
	return k8sstatus.Errorf(err, clusterID, "failed to get target workloads: %v", err)
}

// validateActionParams validates action-specific parameters.
//
// Parameters:
//   - req: WorkloadActionRequest to validate
//
// Returns:
//   - error: Validation error or nil if valid
//
// Validation rules:
//   - SCALE: scale params required
//   - RESTART: no params required (but ReplicaSet not allowed)
//   - SET_IMAGE: image params required (Week 3)
//   - SET_ENV: env params required (Week 4)
//   - SUSPEND: params optional; RESUME: params optional, default_replicas >= 0
func (wh *WorkloadHandler) validateActionParams(req *pbv1.WorkloadActionRequest) error {
	switch req.Action {
	case pbv1.WorkloadActionType_SCALE:
		// SCALE params validation is in executeScale
		// Just check params present
		if req.GetScale() == nil {
			return status.Error(codes.InvalidArgument, "scale params required for SCALE action")
		}

	case pbv1.WorkloadActionType_RESTART:
		// RESTART does not require params
		// But ReplicaSet is not supported for RESTART
		if req.WorkloadType == pbv1.WorkloadType_REPLICASET {
			return status.Error(codes.InvalidArgument,
				"ReplicaSet does not support RESTART operation (use Deployment instead)")
		}

	case pbv1.WorkloadActionType_SET_IMAGE:
		// Week 3: SET_IMAGE validation
		if req.GetImage() == nil {
			return status.Error(codes.InvalidArgument, "image params required for SET_IMAGE action")
		}

	case pbv1.WorkloadActionType_SET_ENV:
		// Week 4: SET_ENV validation
		if req.GetEnv() == nil {
			return status.Error(codes.InvalidArgument, "env params required for SET_ENV action")
		}

	case pbv1.WorkloadActionType_RESUME:
		if p := req.GetResume(); p != nil && p.DefaultReplicas != nil && p.GetDefaultReplicas() < 0 {
			return status.Errorf(codes.InvalidArgument, "default_replicas must be >= 0, got: %d", p.GetDefaultReplicas())
		}
	}

	return nil
}
