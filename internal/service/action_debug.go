// Package service - action_debug.go
//
// AddDebugContainer gRPC handler for ActionService: an ephemeral debug
// container in a running pod.
//
// The handler validates the request, delegates to
// operations.AddDebugContainer, logs who gets which image where, and maps
// errors to gRPC status codes. A pod or cluster that cannot take a debug
// container is FailedPrecondition with a text for the user; the API server's
// own refusals keep their text and k8sstatus code, so the client can tell a
// missing permission from a Pod Security refusal (both PermissionDenied).
package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/operations"
	"vortilis.com/vorpilot/internal/k8sstatus"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// AddDebugContainer adds an ephemeral debug container to a running pod and
// returns its name; the kubelet starts it afterwards.
//
// Error codes:
//   - InvalidArgument: a missing field, an unknown profile, a lifetime out of
//     bounds, or a container the API server found invalid (the image)
//   - FailedPrecondition: this pod or cluster cannot take a debug container
//   - NotFound: the pod is gone
//   - PermissionDenied: no permission to patch pods/ephemeralcontainers, or an
//     admission policy refused the container
//   - Internal: any other failure
func (s *ActionService) AddDebugContainer(
	ctx context.Context,
	req *pbv1.AddDebugContainerRequest,
) (*pbv1.AddDebugContainerResponse, error) {
	if err := validateAddDebugContainer(req); err != nil {
		return nil, err
	}
	log := s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": req.ClusterId,
		"namespace":  req.Namespace,
		"pod":        req.PodName,
		"image":      req.Image,
		"target":     req.TargetContainer,
		"profile":    req.Profile.String(),
		"lifetime":   (time.Duration(req.LifetimeSeconds) * time.Second).String(),
	})
	log.Info("AddDebugContainer request received")

	resp, err := s.handler.AddDebugContainer(ctx, req)
	if err != nil {
		log.WithField("error", err.Error()).Error("AddDebugContainer failed")
		var refused *operations.DebugRefusedError
		if errors.As(err, &refused) {
			return nil, status.Error(codes.FailedPrecondition, refused.Reason)
		}
		return nil, k8sstatus.Errorf(err, req.ClusterId, "%v", err)
	}
	log.WithField("container", resp.ContainerName).WithField("applied_profile", resp.AppliedProfile.String()).
		Info("AddDebugContainer completed")
	return resp, nil
}

// validateAddDebugContainer checks what needs no cluster.
func validateAddDebugContainer(req *pbv1.AddDebugContainerRequest) error {
	lifetime := time.Duration(req.LifetimeSeconds) * time.Second
	_, known := pbv1.DebugProfile_name[int32(req.Profile)]
	switch {
	case req.ClusterId == "":
		return status.Error(codes.InvalidArgument, "cluster_id is required")
	case req.Namespace == "":
		return status.Error(codes.InvalidArgument, "namespace is required")
	case req.PodName == "":
		return status.Error(codes.InvalidArgument, "pod_name is required")
	case strings.TrimSpace(req.Image) == "":
		return status.Error(codes.InvalidArgument, "image is required")
	case !known:
		return status.Errorf(codes.InvalidArgument, "unknown profile %d", req.Profile)
	case lifetime < operations.MinDebugLifetime || lifetime > operations.MaxDebugLifetime:
		return status.Errorf(codes.InvalidArgument, "lifetime_seconds must be between %d and %d",
			int(operations.MinDebugLifetime.Seconds()), int(operations.MaxDebugLifetime.Seconds()))
	}
	return nil
}
