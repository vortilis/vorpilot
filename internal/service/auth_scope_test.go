// auth_scope_test.go — AuthService.SetNamespaceScope /
// GetNamespaceScope — the Desktop scope over the API, request checks, the
// cluster check before any hint is kept, refresh, and FAILED_PRECONDITION
// where there is no access registry (every deployment but Desktop).
package service

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8sclient "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/access"
)

// scopeTestBackend: a kubeconfig user in team-a with pods readable in team-a
// and team-b, nothing in team-c, nothing cluster-wide; GET is allowed on its
// own namespace only. rulesReviews counts SelfSubjectRulesReviews.
type scopeTestBackend struct{ rulesReviews *atomic.Int32 }

func (scopeTestBackend) ContextNamespace(string) string              { return "team-a" }
func (scopeTestBackend) HasCluster(string) bool                      { return true }
func (scopeTestBackend) RegisterInvalidation(string, string, func()) {}
func (scopeTestBackend) UnregisterInvalidation(string, string)       {}
func (b scopeTestBackend) ClientFor(context.Context, string) (k8sclient.Interface, error) {
	client := fake.NewSimpleClientset()
	client.PrependReactor("create", "selfsubjectaccessreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
		return true, review, nil // nothing cluster-wide
	})
	client.PrependReactor("create", "selfsubjectrulesreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		b.rulesReviews.Add(1)
		review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectRulesReview)
		if review.Spec.Namespace == "team-a" || review.Spec.Namespace == "team-b" {
			review.Status.ResourceRules = []authorizationv1.ResourceRule{{
				Verbs: []string{"get", "list", "watch"}, APIGroups: []string{""}, Resources: []string{"pods"},
			}}
		}
		return true, review, nil
	})
	client.PrependReactor("get", "namespaces", func(action clienttesting.Action) (bool, runtime.Object, error) {
		name := action.(clienttesting.GetAction).GetName()
		if name != "team-a" {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "namespaces"}, name, nil)
		}
		return true, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}, nil
	})
	return client, nil
}

type scopeServiceFixture struct {
	svc          *AuthService
	registry     *access.Registry
	rulesReviews *atomic.Int32
}

// newScopeService is a Desktop AuthService over cm ("prod" unless the test
// passes another one) with an access registry on scopeTestBackend.
func newScopeService(t *testing.T, cm *kubernetes.ClusterManager) scopeServiceFixture {
	t.Helper()
	log := visLogger(t)
	lifecycle := config.DefaultLifecycleConfig()
	if cm == nil {
		cm = newVisCM(t, "prod")
	}
	counter := &atomic.Int32{}
	registry := access.NewRegistry(scopeTestBackend{rulesReviews: counter}, access.Config{}, log)
	t.Cleanup(registry.Stop)
	svc := NewAuthService(cm, log, &lifecycle.Auth)
	svc.SetAccessRegistry(registry)
	return scopeServiceFixture{svc: svc, registry: registry, rulesReviews: counter}
}

func stateOf(scope *pbv1.NamespaceScope, name string) (pbv1.NamespaceAccessState, *pbv1.NamespaceAccess) {
	for _, ns := range scope.GetNamespaces() {
		if ns.GetName() == name {
			return ns.GetState(), ns
		}
	}
	return pbv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_UNSPECIFIED, nil
}

func TestNamespaceScope_SetRegistersHintsAndReturnsTheScope(t *testing.T) {
	f := newScopeService(t, nil)
	scope, err := f.svc.SetNamespaceScope(context.Background(), &pbv1.SetNamespaceScopeRequest{
		ClusterId: "prod", Namespaces: []string{"team-c", "team-b", "team-b"},
	})
	require.NoError(t, err)
	assert.True(t, scope.GetLimited(), "the user may not list namespaces")
	assert.Equal(t, "team-a", scope.GetContextNamespace())
	assert.Equal(t, []string{"team-b", "team-c"}, f.registry.Hints("prod"), "hints are normalized: sorted, no duplicates")

	state, ns := stateOf(scope, "team-a")
	assert.Equal(t, pbv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_ACCESSIBLE, state)
	assert.True(t, ns.GetFromContext())
	state, ns = stateOf(scope, "team-b")
	assert.Equal(t, pbv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_ACCESSIBLE, state)
	assert.True(t, ns.GetHinted())
	state, _ = stateOf(scope, "team-c")
	assert.Equal(t, pbv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_NO_ACCESS, state)

	got, err := f.svc.GetNamespaceScope(context.Background(), &pbv1.GetNamespaceScopeRequest{ClusterId: "prod"})
	require.NoError(t, err)
	assert.Len(t, got.GetNamespaces(), 3)
}

func TestNamespaceScope_RefreshReevaluates(t *testing.T) {
	f := newScopeService(t, nil)
	_, err := f.svc.GetNamespaceScope(context.Background(), &pbv1.GetNamespaceScopeRequest{ClusterId: "prod"})
	require.NoError(t, err)
	evaluated := f.rulesReviews.Load()
	require.Positive(t, evaluated)

	_, err = f.svc.GetNamespaceScope(context.Background(), &pbv1.GetNamespaceScopeRequest{ClusterId: "prod"})
	require.NoError(t, err)
	assert.Equal(t, evaluated, f.rulesReviews.Load(), "a plain Get serves the cached evaluation")

	_, err = f.svc.GetNamespaceScope(context.Background(), &pbv1.GetNamespaceScopeRequest{ClusterId: "prod", Refresh: true})
	require.NoError(t, err)
	assert.Greater(t, f.rulesReviews.Load(), evaluated, "refresh must re-evaluate at once")
}

func TestNamespaceScope_RequestChecks(t *testing.T) {
	f := newScopeService(t, nil)
	_, err := f.svc.SetNamespaceScope(context.Background(), &pbv1.SetNamespaceScopeRequest{
		ClusterId: "prod", Namespaces: []string{"Team_A"},
	})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "an invalid name")

	tooMany := make([]string, 0, access.DefaultConfig().MaxHints+1)
	for i := 0; i <= access.DefaultConfig().MaxHints; i++ {
		tooMany = append(tooMany, fmt.Sprintf("ns-%d", i))
	}
	_, err = f.svc.SetNamespaceScope(context.Background(), &pbv1.SetNamespaceScopeRequest{ClusterId: "prod", Namespaces: tooMany})
	assert.Equal(t, codes.ResourceExhausted, status.Code(err), "more hints than the limit")
	assert.Empty(t, f.registry.Hints("prod"), "a refused request keeps no hints")
}

func TestNamespaceScope_UnknownClusterKeepsNoHints(t *testing.T) {
	f := newScopeService(t, nil)
	_, err := f.svc.SetNamespaceScope(context.Background(), &pbv1.SetNamespaceScopeRequest{
		ClusterId: "ghost", Namespaces: []string{"team-b"},
	})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	assert.Empty(t, f.registry.Hints("ghost"), "hints were kept for a cluster that does not exist")

	_, err = f.svc.GetNamespaceScope(context.Background(), &pbv1.GetNamespaceScopeRequest{ClusterId: "ghost"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}

// A cluster hidden by the visibility gate answers exactly like an absent one.
func TestNamespaceScope_HiddenClusterAnswersAsAbsent(t *testing.T) {
	hidden, _ := newHiddenCM(t, clusteraccess.OutcomeInvisible)
	absent := newVisCM(t, "other")
	for _, call := range []func(*AuthService) error{
		func(svc *AuthService) error {
			_, err := svc.SetNamespaceScope(visUserCtx(), &pbv1.SetNamespaceScopeRequest{ClusterId: "prod", Namespaces: []string{"team-b"}})
			return err
		},
		func(svc *AuthService) error {
			_, err := svc.GetNamespaceScope(visUserCtx(), &pbv1.GetNamespaceScopeRequest{ClusterId: "prod"})
			return err
		},
	} {
		hiddenFixture := newScopeService(t, hidden)
		want := call(newScopeService(t, absent).svc)
		got := call(hiddenFixture.svc)
		require.Error(t, got)
		assert.Equal(t, status.Code(want), status.Code(got))
		assert.Equal(t, status.Convert(want).Message(), status.Convert(got).Message())
		assert.Empty(t, hiddenFixture.registry.Hints("prod"))
	}
}

func TestNamespaceScope_UnavailableWithoutRegistry(t *testing.T) {
	lifecycle := config.DefaultLifecycleConfig()
	svc := NewAuthService(newVisCM(t, "prod"), visLogger(t), &lifecycle.Auth)
	_, err := svc.SetNamespaceScope(context.Background(), &pbv1.SetNamespaceScopeRequest{ClusterId: "prod"})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	_, err = svc.GetNamespaceScope(context.Background(), &pbv1.GetNamespaceScopeRequest{ClusterId: "prod"})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
}
