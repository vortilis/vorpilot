// Package service - action_bulk.go
//
// Bulk action operations for ActionService:
//   - ExecuteBulkAction: streaming DELETE/LABEL over multiple resources
//     selected via label/field/names selectors with continue-on-error semantics
//   - validateBulkActionRequest: request field validation
//
// The continue-on-error pattern means failed resources don't abort the entire
// operation. Final JobSummary carries success/failure statistics.
package service

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/k8sstatus"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ExecuteBulkAction executes bulk operations (DELETE or LABEL) with streaming progress.
// Supports both DELETE and LABEL operations with real-time progress updates.
//
// Parameters:
//   - req: BulkActionRequest with action type, selector, and parameters
//   - stream: Server stream for sending progress updates
//
// Returns:
//   - error: gRPC error with appropriate status code
//
// Request validation:
//   - cluster_id: Required, non-empty
//   - resource_type: Required, non-empty
//   - action: Required (DELETE or LABEL)
//   - target_selector: Required (one of label_selector, field_selector, names)
//
// Streaming updates:
//   - TargetStatusUpdate: Progress for each resource (PENDING → IN_PROGRESS → SUCCESS/FAILED)
//   - JobSummary: Final summary with statistics and failed targets
//
// Error handling:
//   - InvalidArgument: Missing or invalid required fields
//   - NotFound: Unknown resource type
//   - Internal: Kubernetes API errors or handler failures
//
// The operation uses continue-on-error approach:
// Failed resources don't abort the entire operation.
// Final JobSummary shows success/failure statistics.
func (s *ActionService) ExecuteBulkAction(
	req *pbv1.BulkActionRequest,
	stream pbv1.ActionService_ExecuteBulkActionServer,
) error {
	// Log request
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":    req.ClusterId,
		"namespace":     req.Namespace,
		"resource_type": req.ResourceType,
		"action":        req.Action.String(),
	}).Info("ExecuteBulkAction request received")

	// Validate required fields
	if err := s.validateBulkActionRequest(req); err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"error": err.Error(),
		}).Error("Invalid bulk action request")
		return status.Errorf(codes.InvalidArgument, "invalid request: %v", err)
	}

	// Route to appropriate handler based on action type
	ctx := stream.Context()

	switch req.Action {
	case pbv1.BulkActionRequest_DELETE:
		return s.executeBulkDelete(ctx, req, stream)

	case pbv1.BulkActionRequest_LABEL:
		return s.executeBulkLabel(ctx, req, stream)

	default:
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"action": req.Action.String(),
		}).Error("Unknown action type")
		return status.Errorf(codes.InvalidArgument, "unknown action type: %v", req.Action)
	}
}

func (s *ActionService) executeBulkDelete(
	ctx context.Context,
	req *pbv1.BulkActionRequest,
	stream pbv1.ActionService_ExecuteBulkActionServer,
) error {
	if err := s.handler.ExecuteBulkDelete(ctx, req, stream); err != nil {
		s.logActionEnd("Bulk delete", map[string]any{
			"cluster_id": req.ClusterId, "resource_type": req.ResourceType,
		}, err)
		return k8sstatus.Errorf(err, req.ClusterId, "bulk delete failed: %v", err)
	}
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": req.ClusterId, "resource_type": req.ResourceType,
	}).Info("Bulk delete operation completed successfully")
	return nil
}

// logActionEnd logs a bulk or workload operation that ended with err: as
// Info when the caller cancelled it (Canceled is the caller's own choice, no
// failure), as Error otherwise.
func (s *ActionService) logActionEnd(operation string, fields map[string]any, err error) {
	fields["error"] = err.Error()
	entry := s.logger.TypedWithFields(logpkg.LogTypeGRPC, fields)
	if status.Code(err) == codes.Canceled {
		entry.Info(operation + " operation cancelled by the caller")
		return
	}
	entry.Error(operation + " operation failed")
}

func (s *ActionService) executeBulkLabel(
	ctx context.Context,
	req *pbv1.BulkActionRequest,
	stream pbv1.ActionService_ExecuteBulkActionServer,
) error {
	startTime := time.Now()
	selectorType := s.getSelectorType(req)
	streamWrapper := &bulkLabelStreamWrapper{stream: stream}
	err := s.handler.ExecuteBulkLabel(ctx, req, streamWrapper)
	duration := time.Since(startTime)
	if err != nil {
		s.logActionEnd("Bulk label", map[string]any{
			"cluster_id": req.ClusterId, "resource_type": req.ResourceType,
		}, err)
		if status.Code(err) != codes.Canceled {
			s.recordBulkLabelError(req, selectorType, err)
		}
		return k8sstatus.Errorf(err, req.ClusterId, "bulk label failed: %v", err)
	}

	result := "success"
	if streamWrapper.failed > 0 {
		result = "partial"
	}
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": req.ClusterId, "resource_type": req.ResourceType,
		"total": streamWrapper.totalTargets, "successful": streamWrapper.successful,
		"failed": streamWrapper.failed, "duration_ms": duration.Milliseconds(),
	}).Info("Bulk label operation completed successfully")
	s.recordBulkLabelResult(req, selectorType, result, duration, streamWrapper)
	return nil
}

func (s *ActionService) recordBulkLabelError(req *pbv1.BulkActionRequest, selectorType string, err error) {
	if s.metrics == nil {
		return
	}
	s.metrics.BulkLabelTotal.WithLabelValues(req.ClusterId, req.ResourceType, selectorType, "error").Inc()
	s.metrics.BulkLabelErrorsTotal.WithLabelValues(
		req.ClusterId, req.ResourceType, s.classifyError(err),
	).Inc()
}

func (s *ActionService) recordBulkLabelResult(
	req *pbv1.BulkActionRequest,
	selectorType, result string,
	duration time.Duration,
	stream *bulkLabelStreamWrapper,
) {
	if s.metrics == nil {
		return
	}
	s.metrics.BulkLabelTotal.WithLabelValues(req.ClusterId, req.ResourceType, selectorType, result).Inc()
	s.metrics.BulkLabelDuration.WithLabelValues(
		req.ClusterId, req.ResourceType, selectorType,
	).Observe(duration.Seconds())
	s.recordBulkLabelTargetMetrics(req, stream)
}

func (s *ActionService) recordBulkLabelTargetMetrics(
	req *pbv1.BulkActionRequest,
	stream *bulkLabelStreamWrapper,
) {
	if stream.successful > 0 {
		s.metrics.BulkLabelTargetsTotal.WithLabelValues(
			req.ClusterId, req.ResourceType, "successful",
		).Add(float64(stream.successful))
	}
	if stream.failed > 0 {
		s.metrics.BulkLabelTargetsTotal.WithLabelValues(
			req.ClusterId, req.ResourceType, "failed",
		).Add(float64(stream.failed))
	}
	if req.LabelParams == nil {
		return
	}
	s.recordBulkLabelOperation(req, "add", len(req.LabelParams.Labels), stream.successful)
	s.recordBulkLabelOperation(req, "remove", len(req.LabelParams.RemoveLabels), stream.successful)
}

func (s *ActionService) recordBulkLabelOperation(
	req *pbv1.BulkActionRequest,
	operation string,
	labelCount int,
	successCount int32,
) {
	if labelCount == 0 {
		return
	}
	s.metrics.BulkLabelOperationsTotal.WithLabelValues(
		req.ClusterId, req.ResourceType, operation,
	).Add(float64(labelCount * int(successCount)))
}

// validateBulkActionRequest validates BulkActionRequest required fields.
// Returns error if validation fails.
func (s *ActionService) validateBulkActionRequest(req *pbv1.BulkActionRequest) error {
	// Validate cluster_id
	if req.ClusterId == "" {
		return fmt.Errorf("cluster_id is required")
	}

	// Validate resource_type
	if req.ResourceType == "" {
		return fmt.Errorf("resource_type is required")
	}

	// Validate target_selector (at least one selector must be specified)
	if req.TargetSelector == nil {
		return fmt.Errorf("target_selector is required (label_selector, field_selector, or names)")
	}

	// Validate names list if specified
	if names, ok := req.TargetSelector.(*pbv1.BulkActionRequest_Names); ok {
		if names.Names == nil || len(names.Names.Names) == 0 {
			return fmt.Errorf("names list cannot be empty")
		}
	}

	// Validate action-specific parameters
	switch req.Action {
	case pbv1.BulkActionRequest_DELETE:
		// DELETE-specific validation can be added here if needed
		// Currently no additional validation required
	case pbv1.BulkActionRequest_LABEL:
		// Validate label params are provided
		if req.LabelParams == nil {
			return fmt.Errorf("label_params is required for LABEL action")
		}
		// Validate at least one label operation (add or remove)
		if len(req.LabelParams.Labels) == 0 && len(req.LabelParams.RemoveLabels) == 0 {
			return fmt.Errorf("at least one label operation required (add or remove)")
		}
	default:
		return fmt.Errorf("unknown action type: %v", req.Action)
	}

	return nil
}
