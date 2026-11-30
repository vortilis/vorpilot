// auth_create_access_test.go covers reviewCreateAccess: the review
// asks for verb create on the requested group / resource / namespace, an allow
// and a denial pass through with their reason, and an authorizer that could not
// evaluate — or a failed review — is an error, never a denial.
package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
)

type fakeAccessReviewer struct {
	status authorizationv1.SubjectAccessReviewStatus
	err    error
	seen   *authorizationv1.ResourceAttributes
}

func (f *fakeAccessReviewer) Create(_ context.Context, review *authorizationv1.SelfSubjectAccessReview,
	_ metav1.CreateOptions) (*authorizationv1.SelfSubjectAccessReview, error) {
	f.seen = review.Spec.ResourceAttributes
	if f.err != nil {
		return nil, f.err
	}
	return &authorizationv1.SelfSubjectAccessReview{Status: f.status}, nil
}

var createAccessRequest = &pbv1.CheckCreateAccessRequest{
	ClusterId: "prod", Group: "apps", Resource: "deployments", Namespace: "team-a",
}

func TestReviewCreateAccess_AsksForCreateOnTheRequestedType(t *testing.T) {
	reviewer := &fakeAccessReviewer{status: authorizationv1.SubjectAccessReviewStatus{Allowed: true}}

	resp, err := reviewCreateAccess(context.Background(), reviewer, createAccessRequest)
	require.NoError(t, err)
	assert.True(t, resp.Allowed)
	require.NotNil(t, reviewer.seen)
	assert.Equal(t, authorizationv1.ResourceAttributes{
		Verb: "create", Group: "apps", Resource: "deployments", Namespace: "team-a",
	}, *reviewer.seen)
}

func TestReviewCreateAccess_DenialKeepsItsReason(t *testing.T) {
	reviewer := &fakeAccessReviewer{status: authorizationv1.SubjectAccessReviewStatus{
		Allowed: false, Reason: "no RBAC policy matched",
	}}

	resp, err := reviewCreateAccess(context.Background(), reviewer, createAccessRequest)
	require.NoError(t, err)
	assert.False(t, resp.Allowed)
	assert.Equal(t, "no RBAC policy matched", resp.Reason)
}

func TestReviewCreateAccess_UndecidedIsAnError(t *testing.T) {
	undecided := &fakeAccessReviewer{status: authorizationv1.SubjectAccessReviewStatus{
		Allowed: false, EvaluationError: "webhook authorizer timed out",
	}}
	_, err := reviewCreateAccess(context.Background(), undecided, createAccessRequest)
	require.Error(t, err, "an authorizer that could not evaluate is not a denial")

	failed := &fakeAccessReviewer{err: errors.New("connection refused")}
	_, err = reviewCreateAccess(context.Background(), failed, createAccessRequest)
	require.Error(t, err)
}

func TestCheckCreateAccess_RequiresClusterAndResource(t *testing.T) {
	s := &AuthService{}
	_, err := s.CheckCreateAccess(context.Background(), &pbv1.CheckCreateAccessRequest{Resource: "pods"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	_, err = s.CheckCreateAccess(context.Background(), &pbv1.CheckCreateAccessRequest{ClusterId: "prod"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}

// An unknown (or hidden) cluster answers InvalidArgument through
// authClientError, like the other AuthService methods.
func TestCheckCreateAccess_UnknownClusterIsInvalidArgument(t *testing.T) {
	cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{Host: "https://localhost:6443"}, "other")
	require.NoError(t, err)
	t.Cleanup(func() { _ = cm.Stop() })
	s := &AuthService{clusterManager: cm, config: &config.AuthConfig{SingleTimeout: time.Second}}

	_, err = s.CheckCreateAccess(context.Background(), &pbv1.CheckCreateAccessRequest{ClusterId: "prod", Resource: "pods"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}
