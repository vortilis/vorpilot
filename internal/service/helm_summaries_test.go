// helm_summaries_test.go checks the table's second step needs no cluster to
// refuse a request beyond its limit, and that an incomplete ref answers
// InvalidArgument.
package service

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/helm"
)

func TestGetHelmReleaseSummaries_RefusesMoreThanTheLimit(t *testing.T) {
	refs := make([]*pbv1.HelmRevisionRef, helm.MaxSummaries+1)
	for i := range refs {
		refs[i] = &pbv1.HelmRevisionRef{Namespace: "apps", Name: "web", Revision: 1}
	}
	_, err := NewHelmService(nil, nil, nil).GetHelmReleaseSummaries(context.Background(),
		&pbv1.GetHelmReleaseSummariesRequest{ClusterId: "c", Releases: refs})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("err = %v, want InvalidArgument", err)
	}
}

func TestHelmError_AnIncompleteRefIsInvalidArgument(t *testing.T) {
	_, _, err := (&helm.Reader{}).Summaries(context.Background(), []helm.RevisionRef{{Namespace: "apps", Name: "web"}})
	if got := status.Code(helmError(err, "c", "failed to read helm releases")); got != codes.InvalidArgument {
		t.Fatalf("code = %v, want InvalidArgument", got)
	}
}
