// Package service - action_batch_file.go
//
// Batch-workload and file-transfer operations for ActionService:
// - ExecuteCronJobAction: SUSPEND, RESUME, TRIGGER on CronJobs
// - ExecuteJobAction: RETRIGGER on standalone Jobs
// - DownloadFile: streaming file download from a pod container
//
// All three endpoints stream progress/chunks and delegate execution to
// dedicated core handlers (CronJobHandler, JobHandler, FileCopyHandler).
package service

import (
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ExecuteCronJobAction executes CronJob-specific operations (SUSPEND, RESUME, TRIGGER).
//
// Parameters:
//   - req: CronJobActionRequest with operation details
//   - stream: Server stream for sending progress updates
//
// Returns:
//   - error: gRPC error with appropriate status code
//
// Request validation:
//   - cluster_id: Required, non-empty
//   - namespace: Required, non-empty
//   - action: Required (SUSPEND, RESUME, TRIGGER)
//   - target_selector: Required (one of label_selector, field_selector, names)
//
// Streaming updates:
//   - CronJobStatusUpdate: Progress for each CronJob (PENDING → IN_PROGRESS → SUCCESS/FAILED)
//   - JobSummary: Final summary with statistics and failed targets
//
// Error handling:
//   - InvalidArgument: Missing or invalid required fields
//   - NotFound: No CronJobs matched selector
//   - Internal: Kubernetes API errors or handler failures
//   - Unimplemented: TRIGGER action (Week 2 implementation)
//
// The operation uses continue-on-error approach:
// Failed CronJobs don't abort the entire operation.
// Final JobSummary shows success/failure statistics.
func (s *ActionService) ExecuteCronJobAction(
	req *pbv1.CronJobActionRequest,
	stream pbv1.ActionService_ExecuteCronJobActionServer,
) error {
	fields := map[string]any{
		"cluster_id": req.ClusterId,
		"namespace":  req.Namespace,
		"action":     req.Action.String(),
	}
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, fields).Info("ExecuteCronJobAction request received")

	return s.executeBatchAction(
		s.cronJobHandler != nil,
		fields,
		batchActionMessages{
			handlerName: "CronJob", unavailable: "cronjob operations not available",
			invalid: "Invalid CronJob action request", failed: "CronJob action failed",
			succeeded: "ExecuteCronJobAction completed successfully",
		},
		func() error { return s.validateCronJobActionRequest(req) },
		func() error { return s.cronJobHandler.Execute(req, stream) },
	)
}

// validateCronJobActionRequest validates CronJobActionRequest required fields.
// Returns gRPC error if validation fails.
func (s *ActionService) validateCronJobActionRequest(req *pbv1.CronJobActionRequest) error {
	// Validate cluster_id
	if req.ClusterId == "" {
		return status.Error(codes.InvalidArgument, "cluster_id is required")
	}

	// Validate namespace
	if req.Namespace == "" {
		return status.Error(codes.InvalidArgument, "namespace is required")
	}

	// Validate target_selector (at least one selector must be specified)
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

	// Action-specific validation
	switch req.Action {
	case pbv1.CronJobActionRequest_SUSPEND:
		// SUSPEND doesn't require additional params
		// No additional validation needed

	case pbv1.CronJobActionRequest_RESUME:
		// RESUME doesn't require additional params
		// No additional validation needed

	case pbv1.CronJobActionRequest_TRIGGER:
		// TRIGGER requires trigger_options (Week 2 implementation)
		// For now, just log a warning if options are missing
		if req.TriggerOptions == nil {
			s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
				"cluster_id": req.ClusterId,
				"namespace":  req.Namespace,
			}).Warn("TRIGGER action without trigger_options - using defaults")
		}

	default:
		return status.Errorf(codes.InvalidArgument, "unknown action type: %v", req.Action)
	}

	return nil
}

// ExecuteJobAction performs operations on standalone Jobs (RETRIGGER).
//
// Currently supports RETRIGGER action to recreate Jobs from existing specs.
func (s *ActionService) ExecuteJobAction(
	req *pbv1.JobActionRequest,
	stream pbv1.ActionService_ExecuteJobActionServer,
) error {
	fields := map[string]any{
		"cluster_id": req.ClusterId,
		"namespace":  req.Namespace,
		"action":     req.Action.String(),
	}
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, fields).Info("ExecuteJobAction request received")

	return s.executeBatchAction(
		s.jobHandler != nil,
		fields,
		batchActionMessages{
			handlerName: "Job", unavailable: "job operations not available",
			invalid: "Invalid Job action request", failed: "Job action failed",
			succeeded: "ExecuteJobAction completed successfully",
		},
		func() error { return s.validateJobActionRequest(req) },
		func() error { return s.jobHandler.Execute(req, stream) },
	)
}

type batchActionMessages struct {
	handlerName string
	unavailable string
	invalid     string
	failed      string
	succeeded   string
}

func (s *ActionService) executeBatchAction(
	handlerAvailable bool,
	fields map[string]any,
	messages batchActionMessages,
	validate func() error,
	execute func() error,
) error {
	if !handlerAvailable {
		s.logger.TypedError(logpkg.LogTypeGRPC, messages.handlerName+" handler not initialized")
		return status.Error(codes.Internal, messages.unavailable)
	}

	if err := validate(); err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{"error": err.Error()}).Error(messages.invalid)
		return err
	}

	if err := execute(); err != nil {
		failureFields := make(map[string]any, len(fields)+1)
		for key, value := range fields {
			failureFields[key] = value
		}
		failureFields["error"] = err.Error()
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, failureFields).Error(messages.failed)
		return err
	}

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, fields).Info(messages.succeeded)
	return nil
}

// validateJobActionRequest validates JobActionRequest required fields.
func (s *ActionService) validateJobActionRequest(req *pbv1.JobActionRequest) error {
	if req.ClusterId == "" {
		return status.Error(codes.InvalidArgument, "cluster_id is required")
	}

	if req.Namespace == "" {
		return status.Error(codes.InvalidArgument, "namespace is required")
	}

	if req.TargetSelector == nil {
		return status.Error(codes.InvalidArgument,
			"target selector required (label_selector, field_selector, or names)")
	}

	if names := req.GetNames(); names != nil {
		if len(names.Names) == 0 {
			return status.Error(codes.InvalidArgument, "names list cannot be empty")
		}
	}

	if req.Action == pbv1.JobActionRequest_ACTION_TYPE_UNSPECIFIED {
		return status.Error(codes.InvalidArgument, "action type is required (cannot be UNSPECIFIED)")
	}

	return nil
}

// DownloadFile downloads a file from a pod to the client.
// Week 3 implementation.
//
// Parameters:
//   - req: DownloadFileRequest with pod and file details
//   - stream: Server stream for sending file chunks
//
// Returns:
//   - error: gRPC error with appropriate status code
//
// Request validation:
//   - cluster_id: Required, non-empty
//   - namespace: Required, non-empty
//   - pod_name: Required, non-empty
//   - source_path: Required, non-empty
//   - chunk_size: Optional (default: 32KB, range: 4KB - 1MB)
//
// Streaming:
//   - First chunk contains metadata (file name, size, mod time)
//   - Subsequent chunks contain file data
//   - Last chunk has is_last=true flag
//
// Error handling:
//   - InvalidArgument: Missing required fields or invalid chunk_size
//   - NotFound: Pod, container, or file not found
//   - PermissionDenied: No permission to read file
//   - Internal: Kubernetes API errors or exec failures
func (s *ActionService) DownloadFile(
	req *pbv1.DownloadFileRequest,
	stream pbv1.ActionService_DownloadFileServer,
) error {
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":  req.ClusterId,
		"namespace":   req.Namespace,
		"pod_name":    req.PodName,
		"container":   req.Container,
		"source_path": req.SourcePath,
		"chunk_size":  req.ChunkSize,
	}).Info("DownloadFile request received")

	// Check if file copy handler is available
	if s.fileCopyHandler == nil {
		s.logger.TypedError(logpkg.LogTypeGRPC, "File copy handler not initialized")
		return status.Error(codes.Internal, "file copy operations not available")
	}

	// Delegate to file copy handler
	err := s.fileCopyHandler.ExecuteDownload(req, stream)
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id":  req.ClusterId,
			"namespace":   req.Namespace,
			"pod_name":    req.PodName,
			"source_path": req.SourcePath,
			"error":       err.Error(),
		}).Error("DownloadFile failed")
		return err
	}

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":  req.ClusterId,
		"namespace":   req.Namespace,
		"pod_name":    req.PodName,
		"source_path": req.SourcePath,
	}).Info("DownloadFile completed successfully")

	return nil
}
