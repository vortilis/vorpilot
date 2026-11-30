// Package service implements gRPC services for Scout API.
//
// This file contains the core ActionService type, constructor, and shared
// helpers used across all action handler files.
//
// ActionService - gRPC service for imperative and declarative Kubernetes
// operations (DELETE, LABEL, GET_MANIFEST, APPLY, SCALE, RESTART, SET_IMAGE,
// SET_ENV, CORDON, UNCORDON, DRAIN, SUSPEND, RESUME, TRIGGER, RETRIGGER,
// DOWNLOAD).
//
// Endpoint implementations are split across sibling files by category:
// - action_manifest.go: GetManifest + ApplyManifest (declarative ops)
// - action_bulk.go: ExecuteBulkAction (bulk DELETE/LABEL with streaming)
// - action_workload_node.go: ExecuteWorkloadAction + ExecuteNodeAction
// - action_batch_file.go: ExecuteCronJobAction + ExecuteJobAction + DownloadFile
//
// The service acts as a thin layer between gRPC transport and core business
// logic in internal/core/operations. It handles:
// - Request validation
// - gRPC error handling and status codes
// - Logging with proper log types
// - Routing to appropriate operation handlers
//
// Memory efficiency:
// - Minimal buffering of request data
// - Streaming responses for bulk operations
// - Proper cleanup of resources
package service

import (
	"strings"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/operations"
	"vortilis.com/vorpilot/internal/observability/metrics"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ActionService implements gRPC ActionService for Kubernetes operations.
// This service provides imperative (DELETE, LABEL) and declarative
// (GET_MANIFEST, APPLY) operations on Kubernetes resources.
// It also covers workload-specific operations (SCALE, RESTART, SET_IMAGE, SET_ENV),
// node-specific operations (CORDON, UNCORDON, DRAIN),
// CronJob operations (SUSPEND, RESUME, TRIGGER) and file copy (DOWNLOAD, UPLOAD),
// and Job operations (RETRIGGER).
type ActionService struct {
	pbv1.UnimplementedActionServiceServer

	handler              *operations.OperationHandler
	workloadHandler      *operations.WorkloadHandler
	nodeHandler          *operations.NodeHandler
	cronJobHandler       *operations.CronJobHandler
	jobHandler           *operations.JobHandler
	fileCopyHandler      *operations.FileCopyHandler
	uploadSessionManager *operations.UploadSessionManager
	metrics              *metrics.Phase7Metrics
	logger               *logpkg.Logger
}

// NewActionService creates a new ActionService instance.
//
// Parameters:
//   - handler: Operation handler for executing Kubernetes operations
//   - workloadHandler: Workload handler for workload-specific operations (can be nil)
//   - nodeHandler: Node handler for node-specific operations (can be nil)
//   - cronJobHandler: CronJob handler for CronJob-specific operations (can be nil)
//   - jobHandler: Job handler for Job-specific operations (can be nil)
//   - fileCopyHandler: File copy handler for file copy operations (can be nil)
//   - uploadSessionManager: Upload session manager for chunked file uploads (can be nil)
//   - metrics: Prometheus metrics for action operations (can be nil)
//   - logger: Structured logger for service logging
//
// The service delegates actual operation execution to the handlers,
// focusing on gRPC-specific concerns (validation, error mapping, logging).
// Metrics, workloadHandler, nodeHandler, cronJobHandler, jobHandler, fileCopyHandler,
// and uploadSessionManager parameters are optional - if nil, corresponding features will be disabled.
func NewActionService(
	handler *operations.OperationHandler,
	workloadHandler *operations.WorkloadHandler,
	nodeHandler *operations.NodeHandler,
	cronJobHandler *operations.CronJobHandler,
	jobHandler *operations.JobHandler,
	fileCopyHandler *operations.FileCopyHandler,
	uploadSessionManager *operations.UploadSessionManager,
	metrics *metrics.Phase7Metrics,
	logger *logpkg.Logger,
) *ActionService {
	return &ActionService{
		handler:              handler,
		workloadHandler:      workloadHandler,
		nodeHandler:          nodeHandler,
		cronJobHandler:       cronJobHandler,
		jobHandler:           jobHandler,
		fileCopyHandler:      fileCopyHandler,
		uploadSessionManager: uploadSessionManager,
		metrics:              metrics,
		logger:               logger,
	}
}

// contains checks if a string contains a substring (case-insensitive).
func contains(s, substr string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(substr))
}

// classifyError classifies error for metrics labeling
func (s *ActionService) classifyError(err error) string {
	errMsg := err.Error()

	if contains(errMsg, "not found") {
		return "not_found"
	}
	if contains(errMsg, "forbidden") || contains(errMsg, "unauthorized") {
		return "permission_denied"
	}
	if contains(errMsg, "invalid") || contains(errMsg, "required") {
		return "invalid_argument"
	}
	if contains(errMsg, "conflict") || contains(errMsg, "already exists") {
		return "conflict"
	}

	return "internal"
}

// getSelectorType returns the selector type string for metrics
func (s *ActionService) getSelectorType(req *pbv1.BulkActionRequest) string {
	switch req.TargetSelector.(type) {
	case *pbv1.BulkActionRequest_LabelSelector:
		return "label"
	case *pbv1.BulkActionRequest_FieldSelector:
		return "field"
	case *pbv1.BulkActionRequest_Names:
		return "names"
	default:
		return "unknown"
	}
}

// bulkLabelStreamWrapper wraps stream to track success/failure counts
type bulkLabelStreamWrapper struct {
	stream       pbv1.ActionService_ExecuteBulkActionServer
	totalTargets int32
	successful   int32
	failed       int32
}

// Send intercepts stream sends to track results
func (w *bulkLabelStreamWrapper) Send(update *pbv1.BulkActionUpdate) error {
	// Track results from updates
	if targetStatus := update.GetTargetStatus(); targetStatus != nil {
		switch targetStatus.Status {
		case pbv1.TargetStatusUpdate_SUCCESS:
			w.successful++
		case pbv1.TargetStatusUpdate_FAILED:
			w.failed++
		}
	} else if summary := update.GetSummary(); summary != nil {
		w.totalTargets = summary.TotalTargets
		// Update final counts from summary
		if summary.Successful > w.successful {
			w.successful = summary.Successful
		}
		if summary.Failed > w.failed {
			w.failed = summary.Failed
		}
	}

	// Forward to actual stream
	return w.stream.Send(update)
}
