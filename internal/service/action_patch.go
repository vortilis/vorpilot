// Package service - action_patch.go
//
// PatchResource gRPC handler for ActionService:
// - PatchResource: apply a MERGE or JSON partial patch to a single resource.
//
// The handler validates the request, delegates to operations.PatchResource,
// records PatchResource* metrics + typed LogTypeGRPC logs, and maps handler
// errors to gRPC status codes (mapPatchResourceError). PatchResource is a unary
// RPC (gRPC-Web compatible) — no streaming.
package service

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/k8sstatus"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// PatchResource applies a MERGE or JSON patch to a single resource.
//
// Parameters:
//   - ctx: Request context
//   - req: PatchResourceRequest with resource identifier, patch type, and raw patch bytes
//
// Returns:
//   - PatchResourceResponse: patched object + resource version
//   - error: gRPC error with appropriate status code
//
// Error handling:
//   - InvalidArgument: missing cluster_id/resource fields, oversize patch, bad patch_type
//   - NotFound: resource not found in cluster
//   - PermissionDenied: insufficient permissions
//   - Aborted: patch conflict
//   - Internal: Kubernetes API errors
func (s *ActionService) PatchResource(
	ctx context.Context,
	req *pbv1.PatchResourceRequest,
) (*pbv1.PatchResourceResponse, error) {
	if req.Resource == nil || req.Resource.ClusterId == "" {
		return nil, status.Error(codes.InvalidArgument, "cluster_id is required")
	}

	startTime := time.Now()
	patchTypeStr := req.PatchType.String()

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": req.Resource.ClusterId,
		"name":       req.Resource.Name,
		"patch_type": patchTypeStr,
		"patch_size": len(req.Patch),
		"dry_run":    req.DryRun,
	}).Info("PatchResource request received")

	resp, err := s.handler.PatchResource(ctx, req)
	duration := time.Since(startTime)

	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id": req.Resource.ClusterId,
			"name":       req.Resource.Name,
			"error":      err.Error(),
		}).Error("PatchResource operation failed")

		if s.metrics != nil {
			s.metrics.PatchResourceTotal.WithLabelValues(req.Resource.ClusterId, patchTypeStr, fmt.Sprintf("%v", req.DryRun), "error").Inc()
			s.metrics.PatchResourceErrorsTotal.WithLabelValues(req.Resource.ClusterId, s.classifyError(err)).Inc()
			s.metrics.PatchResourceDuration.WithLabelValues(req.Resource.ClusterId, patchTypeStr).Observe(duration.Seconds())
		}
		return nil, s.mapPatchResourceError(err, req.Resource.ClusterId)
	}

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":       req.Resource.ClusterId,
		"name":             req.Resource.Name,
		"resource_version": resp.ResourceVersion,
		"dry_run":          req.DryRun,
	}).Info("PatchResource operation completed")

	if s.metrics != nil {
		s.metrics.PatchResourceTotal.WithLabelValues(req.Resource.ClusterId, patchTypeStr, fmt.Sprintf("%v", req.DryRun), "success").Inc()
		s.metrics.PatchResourceDuration.WithLabelValues(req.Resource.ClusterId, patchTypeStr).Observe(duration.Seconds())
	}
	return resp, nil
}

// mapPatchResourceError maps handler errors to gRPC status codes.
func (s *ActionService) mapPatchResourceError(err error, clusterID string) error {
	errMsg := err.Error()
	// A cluster 401 rejects Scout's credentials, not the caller (k8sstatus).
	if apierrors.IsUnauthorized(err) {
		return status.Errorf(k8sstatus.UnauthorizedCode(clusterID), "cluster rejected credentials: %v", err)
	}
	// Typed API statuses, Scout sentinels and transport failures before the
	// text rules below, which only serve untyped handler errors.
	if code, ok := k8sstatus.Known(err, clusterID); ok {
		return status.Errorf(code, "patch failed: %v", err)
	}
	if contains(errMsg, "not found") {
		return status.Errorf(codes.NotFound, "resource not found: %v", err)
	}
	if contains(errMsg, "forbidden") || contains(errMsg, "unauthorized") {
		return status.Errorf(codes.PermissionDenied, "permission denied: %v", err)
	}
	if contains(errMsg, "conflict") {
		return status.Errorf(codes.Aborted, "patch conflict: %v", err)
	}
	if contains(errMsg, "required") || contains(errMsg, "invalid") || contains(errMsg, "exceeds maximum") {
		return status.Errorf(codes.InvalidArgument, "invalid argument: %v", err)
	}
	return status.Errorf(codes.Internal, "operation failed: %v", err)
}
