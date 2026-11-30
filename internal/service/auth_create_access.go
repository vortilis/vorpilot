// Package service — auth_create_access.go implements AuthService.CheckCreateAccess
// may the caller create one resource type in one namespace?
//
// One SelfSubjectAccessReview with the caller's identity (the impersonated
// client, so a licensed server answers for the user; Server CE without
// impersonation and Desktop answer for the credentials Scout acts with — the
// same identity the create itself will use). It replaces a GetAllPermissions
// lookup for this question: that method is a licence feature, runs on one
// replica only and reviews every namespace, while this is one request on any
// replica. The client treats "unknown" (UNAVAILABLE) as "let the server-side
// dry-run decide", so an authorizer that could not evaluate never blocks a user.
package service

import (
	"context"
	"fmt"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// accessReviewer abstracts SelfSubjectAccessReviews().Create for tests.
type accessReviewer interface {
	Create(ctx context.Context, review *authorizationv1.SelfSubjectAccessReview,
		opts metav1.CreateOptions) (*authorizationv1.SelfSubjectAccessReview, error)
}

// CheckCreateAccess answers whether the caller may create req.Resource of
// req.Group in req.Namespace ("" = cluster-scoped or cluster-wide). A hidden or
// unknown cluster → INVALID_ARGUMENT (authClientError, like the other
// AuthService methods); a review that failed or could not be evaluated →
// UNAVAILABLE.
func (s *AuthService) CheckCreateAccess(
	ctx context.Context,
	req *pbv1.CheckCreateAccessRequest,
) (*pbv1.CheckCreateAccessResponse, error) {
	if req.ClusterId == "" {
		return nil, status.Error(codes.InvalidArgument, "cluster_id is required")
	}
	if req.Resource == "" {
		return nil, status.Error(codes.InvalidArgument, "resource is required")
	}

	ctx, cancel := context.WithTimeout(ctx, s.config.SingleTimeout)
	defer cancel()

	// Visibility is enforced inside: GetCallerClient → exec rest
	// config → CheckAccess; remote clusters go through their connection the same way.
	client, err := s.clusterManager.GetCallerClient(ctx, req.ClusterId)
	if err != nil {
		return nil, authClientError(err, req.ClusterId)
	}
	resp, err := reviewCreateAccess(ctx, client.AuthorizationV1().SelfSubjectAccessReviews(), req)
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id": req.ClusterId,
			"group":      req.Group,
			"resource":   req.Resource,
			"namespace":  req.Namespace,
			"error":      err.Error(),
		}).Warn("CheckCreateAccess could not decide")
		return nil, status.Errorf(codes.Unavailable, "access review failed: %v", err)
	}
	return resp, nil
}

// reviewCreateAccess runs the review. An answer the authorizer could not
// evaluate (allowed=false with an evaluationError) is an error, not a denial:
// a denial would disable the user's button on a guess.
func reviewCreateAccess(
	ctx context.Context,
	reviewer accessReviewer,
	req *pbv1.CheckCreateAccessRequest,
) (*pbv1.CheckCreateAccessResponse, error) {
	review := &authorizationv1.SelfSubjectAccessReview{
		Spec: authorizationv1.SelfSubjectAccessReviewSpec{
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Verb:      "create",
				Group:     req.Group,
				Resource:  req.Resource,
				Namespace: req.Namespace,
			},
		},
	}
	result, err := reviewer.Create(ctx, review, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("SelfSubjectAccessReview failed: %w", err)
	}
	if !result.Status.Allowed && result.Status.EvaluationError != "" {
		return nil, fmt.Errorf("authorizer could not evaluate: %s", result.Status.EvaluationError)
	}
	return &pbv1.CheckCreateAccessResponse{
		Allowed: result.Status.Allowed,
		Reason:  result.Status.Reason,
	}, nil
}
