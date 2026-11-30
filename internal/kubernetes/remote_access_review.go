// remote_access_review.go — may a remote cluster's own access identity read a
// resource across the cluster? The background enrichers (metrics
// aggregators, pod-metrics poller, endpoint enricher) read a cluster with its
// base credential and no impersonation; on a remote cluster that credential is
// the connection's own access identity, which reads only what the remote side
// grants it. The subscription manager asks this before it starts them, so a
// cluster whose identity may not read is served without enrichment at once
// instead of every acquire waiting on informers the cluster refuses.
//
// One SelfSubjectAccessReview over the remote connection, with a private transport
// closed afterwards and its dials bound to the review (dial_scope.go): the
// answer is cached by the caller, so no connection is worth keeping.
package kubernetes

import (
	"context"
	"fmt"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientset "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// RemoteIdentityCanList reports whether the own access identity of remote
// cluster clusterID may list gvr in every namespace. The review is built from
// context.Background(), never from a caller's context: a context carrying the
// caller's identity would make GetExecRestConfig act as them, and the question
// is about the connection's own identity. timeout bounds the whole review.
func (cm *ClusterManager) RemoteIdentityCanList(clusterID string, gvr schema.GroupVersionResource, timeout time.Duration) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	restConfig, release, err := cm.BackgroundRestConfig(ctx, clusterID)
	if err != nil {
		return false, fmt.Errorf("build access review client for %s: %w", clusterID, err)
	}
	if restConfig == nil {
		return false, fmt.Errorf("build access review client for %s: no rest config", clusterID)
	}
	// cancel first: it ends any dial still in flight, whose connection
	// ScopedDial then closes instead of pooling; release closes the rest.
	defer func() {
		cancel()
		release()
	}()
	if restConfig.Dial != nil {
		restConfig.Dial = ScopedDial(restConfig.Dial)
	}
	ctx = WithDialScope(ctx)
	httpClient, err := rest.HTTPClientFor(restConfig)
	if err != nil {
		return false, fmt.Errorf("create access review client for %s: %w", clusterID, err)
	}
	api, err := clientset.NewForConfigAndClient(restConfig, httpClient)
	if err != nil {
		return false, fmt.Errorf("create access review client for %s: %w", clusterID, err)
	}
	return reviewClusterWideList(ctx, api, gvr)
}

// reviewClusterWideList asks whether the client's identity may list gvr with
// no namespace — across the cluster.
func reviewClusterWideList(ctx context.Context, api clientset.Interface, gvr schema.GroupVersionResource) (bool, error) {
	review := &authorizationv1.SelfSubjectAccessReview{
		Spec: authorizationv1.SelfSubjectAccessReviewSpec{
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Verb: "list", Group: gvr.Group, Version: gvr.Version, Resource: gvr.Resource,
			},
		},
	}
	answer, err := api.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, review, metav1.CreateOptions{})
	if err != nil {
		return false, err
	}
	return answer.Status.Allowed, nil
}
