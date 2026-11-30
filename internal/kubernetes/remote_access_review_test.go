// Tests for a remote cluster's own identity: the cluster-wide list review.
package kubernetes

import (
	"context"
	"errors"
	"testing"

	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestReviewClusterWideList_AsksListAcrossTheCluster(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		api := fake.NewSimpleClientset()
		var asked *authorizationv1.ResourceAttributes
		api.PrependReactor("create", "selfsubjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
			review := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
			asked = review.Spec.ResourceAttributes
			review.Status.Allowed = allowed
			return true, review, nil
		})

		got, err := reviewClusterWideList(context.Background(), api, schema.GroupVersionResource{Version: "v1", Resource: "pods"})
		if err != nil || got != allowed {
			t.Fatalf("review = %v, %v, want %v", got, err, allowed)
		}
		if asked == nil || asked.Verb != "list" || asked.Resource != "pods" || asked.Group != "" || asked.Namespace != "" {
			t.Fatalf("asked %+v, want list pods in every namespace", asked)
		}
	}
}

func TestReviewClusterWideList_ErrorIsReturned(t *testing.T) {
	api := fake.NewSimpleClientset()
	api.PrependReactor("create", "selfsubjectaccessreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("tunnel down")
	})
	if allowed, err := reviewClusterWideList(context.Background(), api, schema.GroupVersionResource{Version: "v1", Resource: "pods"}); allowed || err == nil {
		t.Fatalf("review = %v, %v, want false with the error", allowed, err)
	}
}
