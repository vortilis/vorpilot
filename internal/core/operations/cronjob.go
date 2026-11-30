// Package operations provides CronJob operations.
//
// This file contains the CronJobHandler core: struct, constructor, the
// Execute dispatcher, and request validation.
//
// Action implementations live in sibling files:
//   - cronjob_suspend.go: SUSPEND + RESUME (spec.suspend toggle via JSON Patch)
//   - cronjob_trigger.go: TRIGGER (manual Job creation from CronJob template)
//   - cronjob_helpers.go: shared helpers (sendCronJobUpdate, getTargetCronJobs,
//     getCronJobGVR)
//
// All operations support:
// - Bulk operations with label/field selectors
// - Continue-on-error (don't stop on single CronJob failure)
// - Streaming progress updates
// - Idempotency (safe to repeat)
package operations

import (
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// CronJobHandler coordinates operations on CronJob resources.
// It provides routing to specialized handlers and common CronJob utilities.
type CronJobHandler struct {
	handler *OperationHandler
	logger  *logpkg.Logger
	metrics interface{} // Phase10Metrics interface (to avoid import cycle)
}

// NewCronJobHandler creates a new handler for CronJob operations.
//
// Parameters:
//   - handler: Base operation handler for Kubernetes client access
//   - logger: Structured logger for operation logging
//   - metrics: Prometheus metrics (optional, can be nil)
//
// The handler delegates to the base handler for client management
// and provides CronJob-specific operation routing.
func NewCronJobHandler(handler *OperationHandler, logger *logpkg.Logger, metrics interface{}) *CronJobHandler {
	return &CronJobHandler{
		handler: handler,
		logger:  logger,
		metrics: metrics,
	}
}

// Execute performs a CronJob operation based on the request action type.
//
// Parameters:
//   - req: CronJobActionRequest with operation details
//   - stream: Server stream for sending progress updates
//
// Returns:
//   - error: gRPC error if operation fails
//
// Routing:
//   - SUSPEND → executeSuspend (Week 1)
//   - RESUME → executeResume (Week 1)
//   - TRIGGER → executeTrigger (Week 2, not yet implemented)
//
// Error handling:
//   - InvalidArgument: Missing or invalid required fields
//   - NotFound: No CronJobs matched selector
//   - Internal: Kubernetes API errors
func (ch *CronJobHandler) Execute(
	req *pbv1.CronJobActionRequest,
	stream pbv1.ActionService_ExecuteCronJobActionServer,
) error {
	// Get context from stream for proper cancellation support
	ctx := stream.Context()

	// Log request
	ch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": req.ClusterId,
		"namespace":  req.Namespace,
		"action":     req.Action.String(),
	}).Info("Executing CronJob operation")

	// Validate basic parameters
	if err := ch.validateRequest(req); err != nil {
		return err
	}

	// Route to specific operation
	switch req.Action {
	case pbv1.CronJobActionRequest_SUSPEND:
		return ch.executeSuspend(ctx, req, stream)
	case pbv1.CronJobActionRequest_RESUME:
		return ch.executeResume(ctx, req, stream)
	case pbv1.CronJobActionRequest_TRIGGER:
		return ch.executeTrigger(ctx, req, stream)
	default:
		return status.Errorf(codes.InvalidArgument, "unknown action: %v", req.Action)
	}
}

// validateRequest validates CronJobActionRequest basic parameters.
//
// Parameters:
//   - req: CronJobActionRequest to validate
//
// Returns:
//   - error: gRPC error if validation fails, nil if valid
//
// Validates:
//   - cluster_id is not empty
//   - namespace is not empty
//   - target_selector is provided (one of: label_selector, field_selector, names)
//
// Returns gRPC InvalidArgument error with detailed message if validation fails.
func (ch *CronJobHandler) validateRequest(req *pbv1.CronJobActionRequest) error {
	if req.ClusterId == "" {
		return status.Error(codes.InvalidArgument, "cluster_id is required")
	}

	if req.Namespace == "" {
		return status.Error(codes.InvalidArgument, "namespace is required")
	}

	// Check that at least one selector is provided
	hasSelector := req.GetLabelSelector() != "" ||
		req.GetFieldSelector() != "" ||
		req.GetNames() != nil

	if !hasSelector {
		return status.Error(codes.InvalidArgument,
			"target selector required (label_selector, field_selector, or names)")
	}

	return nil
}
