// Package service - action_manifest.go
//
// Declarative manifest operations for ActionService:
// - GetManifest: retrieve YAML/JSON manifest of a Kubernetes resource
// - ApplyManifest: Server-Side Apply with dry-run/force support
//
// Error mapping helpers (mapGetManifestError, mapApplyManifestError) translate
// operation errors to appropriate gRPC status codes.
package service

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/operations"
	"vortilis.com/vorpilot/internal/k8sstatus"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// GetManifest retrieves YAML/JSON manifest of a Kubernetes resource.
//
// Parameters:
//   - ctx: Request context
//   - req: GetManifestRequest with resource identifier and format
//
// Returns:
//   - GetManifestResponse: Manifest string and resource version
//   - error: gRPC error with appropriate status code
//
// Features:
//   - YAML/JSON format support
//   - Export mode (remove runtime metadata)
//   - All resource types support
//   - Resource version tracking
//
// Error handling:
//   - InvalidArgument: Missing resource identifier
//   - NotFound: Resource not found in cluster
//   - PermissionDenied: Insufficient permissions
//   - Internal: Kubernetes API errors
func (s *ActionService) GetManifest(
	ctx context.Context,
	req *pbv1.GetManifestRequest,
) (*pbv1.GetManifestResponse, error) {
	// Validate request
	if req.Resource == nil {
		return nil, status.Error(codes.InvalidArgument, "resource identifier is required")
	}

	// Start timing for metrics
	startTime := time.Now()

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":    req.Resource.ClusterId,
		"namespace":     req.Resource.Namespace,
		"resource_type": req.Resource.ResourceType,
		"resource_name": req.Resource.Name,
		"format":        req.Format.String(),
		"export":        req.Export,
	}).Info("GetManifest request received")

	// Execute GetManifest operation
	resp, err := s.handler.GetManifest(ctx, req)
	duration := time.Since(startTime)

	format := manifestFormatLabel(req)
	exportStr := boolLabel(req.Export)

	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id":    req.Resource.ClusterId,
			"resource_type": req.Resource.ResourceType,
			"resource_name": req.Resource.Name,
			"error":         err.Error(),
		}).Error("GetManifest operation failed")

		s.recordGetManifestError(req, format, exportStr, err)

		// Map errors to appropriate gRPC status codes
		return nil, s.mapGetManifestError(err, req.Resource.ClusterId)
	}

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":       req.Resource.ClusterId,
		"resource_type":    req.Resource.ResourceType,
		"resource_name":    req.Resource.Name,
		"format":           req.Format.String(),
		"manifest_size":    len(resp.Manifest),
		"resource_version": resp.ResourceVersion,
	}).Info("GetManifest operation completed successfully")

	s.recordGetManifestSuccess(req, format, exportStr, duration)

	return resp, nil
}

func manifestFormatLabel(req *pbv1.GetManifestRequest) string {
	if req.Format == pbv1.GetManifestRequest_JSON {
		return "json"
	}
	return "yaml"
}

func boolLabel(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func (s *ActionService) recordGetManifestError(
	req *pbv1.GetManifestRequest,
	format, export string,
	err error,
) {
	if s.metrics == nil {
		return
	}
	s.metrics.GetManifestTotal.WithLabelValues(
		req.Resource.ClusterId, req.Resource.ResourceType, format, export, "error",
	).Inc()
	s.metrics.GetManifestErrorsTotal.WithLabelValues(
		req.Resource.ClusterId, req.Resource.ResourceType, s.classifyError(err),
	).Inc()
}

func (s *ActionService) recordGetManifestSuccess(
	req *pbv1.GetManifestRequest,
	format, export string,
	duration time.Duration,
) {
	if s.metrics == nil {
		return
	}
	s.metrics.GetManifestTotal.WithLabelValues(
		req.Resource.ClusterId, req.Resource.ResourceType, format, export, "success",
	).Inc()
	s.metrics.GetManifestDuration.WithLabelValues(
		req.Resource.ClusterId, req.Resource.ResourceType, format,
	).Observe(duration.Seconds())
}

// mapGetManifestError maps operation errors to gRPC status codes.
func (s *ActionService) mapGetManifestError(err error, clusterID string) error {
	errMsg := err.Error()

	// A cluster 401 rejects Scout's credentials, not the caller (k8sstatus).
	if apierrors.IsUnauthorized(err) {
		return status.Errorf(k8sstatus.UnauthorizedCode(clusterID), "cluster rejected credentials: %v", err)
	}
	// Typed API statuses, Scout sentinels and transport failures before the
	// text rules below, which only serve untyped handler errors.
	if code, ok := k8sstatus.Known(err, clusterID); ok {
		return status.Errorf(code, "get manifest failed: %v", err)
	}
	if contains(errMsg, "not found") {
		return status.Errorf(codes.NotFound, "resource not found: %v", err)
	}
	if contains(errMsg, "forbidden") || contains(errMsg, "unauthorized") {
		return status.Errorf(codes.PermissionDenied, "permission denied: %v", err)
	}
	if contains(errMsg, "unknown resource type") || contains(errMsg, "required") {
		return status.Errorf(codes.InvalidArgument, "invalid argument: %v", err)
	}
	return status.Errorf(codes.Internal, "operation failed: %v", err)
}

// ApplyManifest applies YAML/JSON manifest using Server-Side Apply.
//
// Parameters:
//   - ctx: Request context
//   - req: ApplyManifestRequest with manifest and options
//
// Returns:
//   - ApplyManifestResponse: Status, resulting object, resource version
//   - error: gRPC error with appropriate status code
//
// Features:
//   - SSA (Server-Side Apply) support
//   - Dry-run mode
//   - Force apply option
//   - Field manager management
//   - YAML or JSON, several documents, Lists and JSON arrays applied as their
//     items (operations/apply_parse.go)
//
// Error handling:
//   - InvalidArgument: Missing cluster_id or manifest, invalid manifest format
//   - AlreadyExists: Resource conflict (use force=true to override)
//   - PermissionDenied: Insufficient permissions
//   - Internal: Kubernetes API errors
//
// Response statuses:
//   - SUCCESS: Manifest applied successfully
//   - UNCHANGED: Resource already matches manifest (idempotent)
//   - FAILED: Operation failed (see error_message)
func (s *ActionService) ApplyManifest(
	ctx context.Context,
	req *pbv1.ApplyManifestRequest,
) (*pbv1.ApplyManifestResponse, error) {
	// Validate request
	if req.ClusterId == "" {
		return nil, status.Error(codes.InvalidArgument, "cluster_id is required")
	}
	if req.Manifest == "" {
		return nil, status.Error(codes.InvalidArgument, "manifest is required")
	}
	// A mode this build does not know is refused, never applied as SSA.
	if !operations.IsKnownApplyMode(req.Mode) {
		return nil, status.Errorf(codes.InvalidArgument, "unknown apply mode %d", req.Mode)
	}

	// Start timing for metrics
	startTime := time.Now()

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":    req.ClusterId,
		"manifest_size": len(req.Manifest),
		"dry_run":       req.DryRun,
		"force":         req.Force,
		"mode":          req.Mode.String(),
		"field_manager": req.FieldManager,
	}).Info("ApplyManifest request received")

	dryRunStr := boolLabel(req.DryRun)

	// Execute ApplyManifest operation
	resp, err := s.handler.ApplyManifest(ctx, req)
	duration := time.Since(startTime)

	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id": req.ClusterId,
			"dry_run":    req.DryRun,
			"error":      err.Error(),
		}).Error("ApplyManifest operation failed")

		s.recordApplyManifestError(req, dryRunStr, duration, err)

		// Map errors to appropriate gRPC status codes
		return nil, s.mapApplyManifestError(err, req.ClusterId)
	}

	// Determine status string for metrics
	var statusStr string
	switch resp.Status {
	case pbv1.ApplyManifestResponse_FAILED:
		statusStr = "failed"
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id":    req.ClusterId,
			"error_message": resp.ErrorMessage,
		}).Warn("ApplyManifest operation failed (FAILED status)")
	case pbv1.ApplyManifestResponse_UNCHANGED:
		statusStr = "unchanged"
	default:
		statusStr = "success"
	}

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":       req.ClusterId,
		"status":           resp.Status.String(),
		"resource_version": resp.ResourceVersion,
		"dry_run":          req.DryRun,
	}).Info("ApplyManifest operation completed")

	s.recordApplyManifestResult(req, dryRunStr, statusStr, duration)

	return resp, nil
}

func (s *ActionService) recordApplyManifestError(
	req *pbv1.ApplyManifestRequest,
	dryRun string,
	duration time.Duration,
	err error,
) {
	if s.metrics == nil {
		return
	}
	s.metrics.ApplyManifestTotal.WithLabelValues(
		req.ClusterId, dryRun, fmt.Sprintf("%v", req.Force), "error",
	).Inc()
	s.metrics.ApplyManifestErrorsTotal.WithLabelValues(req.ClusterId, s.classifyError(err)).Inc()
	s.metrics.ApplyManifestDuration.WithLabelValues(req.ClusterId, dryRun).Observe(duration.Seconds())
}

func (s *ActionService) recordApplyManifestResult(
	req *pbv1.ApplyManifestRequest,
	dryRun, result string,
	duration time.Duration,
) {
	if s.metrics == nil {
		return
	}
	s.metrics.ApplyManifestTotal.WithLabelValues(
		req.ClusterId, dryRun, fmt.Sprintf("%v", req.Force), result,
	).Inc()
	s.metrics.ApplyManifestDuration.WithLabelValues(req.ClusterId, dryRun).Observe(duration.Seconds())
}

// mapApplyManifestError maps NON-conflict operation errors to gRPC status codes.
//
// Conflict detail: a force=false SSA conflict is NO LONGER mapped
// to a gRPC error here — it becomes a normal ApplyManifestResponse{FAILED} with
// conflicts[] populated at the per-document result-build site (apply.go
// applyResourceWithResult). This mapper is only reached on the handler
// `err != nil` early-return branch (a genuine operation failure). The
// apierrors.IsConflict branch below is a DEFENSIVE fallback (e.g. a conflict that
// surfaces as a handler error) preserving the legacy codes.AlreadyExists contract
// for old single-resource callers.
func (s *ActionService) mapApplyManifestError(err error, clusterID string) error {
	errMsg := err.Error()

	// A cluster 401 rejects Scout's credentials, not the caller (k8sstatus).
	if apierrors.IsUnauthorized(err) {
		return status.Errorf(k8sstatus.UnauthorizedCode(clusterID), "cluster rejected credentials: %v", err)
	}

	// S1 UPDATE optimistic-lock conflict → codes.Aborted (distinct from the SSA
	// defensive fallback below). The UPDATE branch wraps the typed *StatusError
	// with the "optimistic lock" signature (apply.go), so we route it to Aborted
	// BEFORE the generic IsConflict→AlreadyExists branch that old SSA single-
	// resource callers rely on.
	if contains(errMsg, "optimistic lock") {
		return status.Errorf(codes.Aborted, "optimistic lock conflict: %v", err)
	}

	if apierrors.IsConflict(err) {
		return status.Errorf(codes.AlreadyExists, "resource conflict: %v", err)
	}

	// Typed API statuses, Scout sentinels and transport failures before the
	// text rules below, which only serve untyped handler errors.
	if code, ok := k8sstatus.Known(err, clusterID); ok {
		return status.Errorf(code, "apply failed: %v", err)
	}
	if contains(errMsg, "already exists") {
		return status.Errorf(codes.AlreadyExists, "resource conflict: %v", err)
	}
	if contains(errMsg, "forbidden") || contains(errMsg, "unauthorized") {
		return status.Errorf(codes.PermissionDenied, "permission denied: %v", err)
	}
	if contains(errMsg, "required") || contains(errMsg, "invalid") || contains(errMsg, "exceeds maximum") {
		return status.Errorf(codes.InvalidArgument, "invalid argument: %v", err)
	}
	return status.Errorf(codes.Internal, "operation failed: %v", err)
}
