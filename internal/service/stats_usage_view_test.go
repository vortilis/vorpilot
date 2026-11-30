// stats_usage_view_test.go — usageView against a real access registry:
// the Desktop kubeconfig user's reviews decide the
// nodes view and the PVC namespaces; a review that cannot answer hides the
// PVCs (fail closed).
package service

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"vortilis.com/vorpilot/internal/kubernetes/access"
)

// reviewBackend answers the registry's reviews for one cluster "c1".
type reviewBackend struct {
	clusterWide map[string]bool                           // resource → may list across the cluster
	rules       map[string][]authorizationv1.ResourceRule // namespace → rules
	failReviews bool
}

func (b *reviewBackend) HasCluster(clusterID string) bool            { return clusterID == "c1" }
func (b *reviewBackend) ContextNamespace(string) string              { return "team-a" }
func (b *reviewBackend) RegisterInvalidation(string, string, func()) {}
func (b *reviewBackend) UnregisterInvalidation(string, string)       {}

func (b *reviewBackend) ClientFor(context.Context, string) (kubernetes.Interface, error) {
	client := fake.NewSimpleClientset(
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-b"}},
	)
	client.PrependReactor("create", "selfsubjectaccessreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		if b.failReviews {
			return true, nil, errors.New("authorizer timeout")
		}
		review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
		attributes := review.Spec.ResourceAttributes
		review.Status.Allowed = attributes != nil && attributes.Namespace == "" && b.clusterWide[attributes.Resource]
		return true, review, nil
	})
	client.PrependReactor("create", "selfsubjectrulesreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		if b.failReviews {
			return true, nil, errors.New("authorizer timeout")
		}
		review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectRulesReview)
		review.Status.ResourceRules = b.rules[review.Spec.Namespace]
		return true, review, nil
	})
	return client, nil
}

func pvcReadRule() authorizationv1.ResourceRule {
	return authorizationv1.ResourceRule{
		APIGroups: []string{""}, Resources: []string{"persistentvolumeclaims"}, Verbs: []string{"get", "list", "watch"},
	}
}

func viewWith(t *testing.T, backend *reviewBackend) usageView {
	t.Helper()
	registry := access.NewRegistry(backend, access.Config{}, visLogger(t))
	t.Cleanup(registry.Stop)
	registry.SetHints("c1", []string{"team-b"})
	svc := &StatsService{accessRegistry: registry}
	return svc.usageView(context.Background(), "c1")
}

func TestUsageView_DesktopLimitedUser(t *testing.T) {
	view := viewWith(t, &reviewBackend{
		clusterWide: map[string]bool{},
		rules:       map[string][]authorizationv1.ResourceRule{"team-a": {pvcReadRule()}},
	})
	if view.nodes || view.pvcAll || view.pvcsHidden || !view.pvcNamespaces["team-a"] || view.pvcNamespaces["team-b"] {
		t.Fatalf("a user without list nodes, with PVCs in team-a only: %+v", view)
	}
}

func TestUsageView_DesktopClusterWideUser(t *testing.T) {
	view := viewWith(t, &reviewBackend{
		clusterWide: map[string]bool{"nodes": true, "persistentvolumeclaims": true},
		rules:       map[string][]authorizationv1.ResourceRule{},
	})
	if !view.nodes || !view.pvcAll || view.pvcsHidden {
		t.Fatalf("a cluster-wide reader: %+v", view)
	}
}

// gateWith runs the cluster history's gate with a real registry.
func gateWith(t *testing.T, backend *reviewBackend) error {
	t.Helper()
	registry := access.NewRegistry(backend, access.Config{}, visLogger(t))
	t.Cleanup(registry.Stop)
	svc := &StatsService{accessRegistry: registry}
	return svc.clusterNodesGate(context.Background(), "c1")
}

func TestClusterNodesGate(t *testing.T) {
	if err := gateWith(t, &reviewBackend{clusterWide: map[string]bool{"nodes": true}}); err != nil {
		t.Fatalf("a caller who may list nodes passes: %v", err)
	}
	if err := gateWith(t, &reviewBackend{clusterWide: map[string]bool{}}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("a refusal is PermissionDenied: %v", err)
	}
	// A review that cannot answer (not known): the client asks again.
	if err := gateWith(t, &reviewBackend{failReviews: true}); status.Code(err) != codes.Unavailable {
		t.Fatalf("an unknown answer is Unavailable: %v", err)
	}
	if err := (&StatsService{}).clusterNodesGate(context.Background(), "c1"); err != nil {
		t.Fatalf("without a registry the caller reads as Scout: %v", err)
	}
}

func TestUsageView_ReviewFailureHidesPVCs(t *testing.T) {
	view := viewWith(t, &reviewBackend{failReviews: true})
	if view.nodes || view.pvcAll || !view.pvcsHidden {
		t.Fatalf("a review that cannot answer must hide PVCs and nodes: %+v", view)
	}
}
