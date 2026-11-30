// auth_scope_server_test.go — GetNamespaceScope on
// Server: the caller's groups set's namespaces, the filter of namespaces bound
// only to every authenticated user, limited and unlisted_no_access,
// problem, the bound on manual refreshes — and SetNamespaceScope refused.
package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	authorizationv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8sclient "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes/access"
)

// serverScopeTestBackend: the "dev" set reads pods in team-a and open-read,
// nothing in team-b or public; nobody may list namespaces cluster-wide.
// refuseReviewUser answers every review with the impersonation refusal.
type serverScopeTestBackend struct {
	rulesReviews     *atomic.Int32
	refuseReviewUser bool
}

func (serverScopeTestBackend) ContextNamespace(string) string              { return "" }
func (serverScopeTestBackend) HasCluster(string) bool                      { return true }
func (serverScopeTestBackend) IsRemoteCluster(string) bool                 { return false }
func (serverScopeTestBackend) RegisterInvalidation(string, string, func()) {}
func (serverScopeTestBackend) UnregisterInvalidation(string, string)       {}

func (serverScopeTestBackend) CallerIdentity(ctx context.Context) (string, []string, string, bool) {
	user := identity.UserFromContext(ctx)
	if user == "" {
		return "", nil, "", false
	}
	groups := append([]string(nil), identity.GroupsFromContext(ctx)...)
	sorted := append([]string(nil), groups...)
	sort.Strings(sorted)
	return "set:" + strings.Join(sorted, ","), groups, user, true
}

func (serverScopeTestBackend) SubjectGroups(groups []string) []string {
	out := make([]string, 0, len(groups))
	for _, group := range groups {
		out = append(out, "vorpilot:"+group)
	}
	return out
}

func (serverScopeTestBackend) ClientFor(context.Context, string) (k8sclient.Interface, error) {
	client := fake.NewSimpleClientset()
	client.PrependReactor("create", "selfsubjectaccessreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		return true, action.(clienttesting.CreateAction).GetObject(), nil // nothing cluster-wide
	})
	return client, nil
}

// ReviewProblem: a refused impersonation is the fake's configuration problem,
// as an extension's review backend reports it.
func (serverScopeTestBackend) ReviewProblem(err error) string {
	if err != nil && strings.Contains(err.Error(), "cannot impersonate") {
		return "the review identity test:review is refused on this cluster"
	}
	return ""
}

// Synthetic: the fake's review identity names no person.
func (serverScopeTestBackend) Synthetic(user string) bool { return user == "test:review" }

// CallerClient: a caller's own client, as ClientFor.
func (b serverScopeTestBackend) CallerClient(ctx context.Context, clusterID, _ string, _ []string) (k8sclient.Interface, error) {
	return b.ClientFor(ctx, clusterID)
}

func (b serverScopeTestBackend) ReviewClient(context.Context, string, []string) (k8sclient.Interface, error) {
	client := fake.NewSimpleClientset()
	client.PrependReactor("create", "selfsubjectaccessreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		return true, action.(clienttesting.CreateAction).GetObject(), nil
	})
	client.PrependReactor("create", "selfsubjectrulesreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		b.rulesReviews.Add(1)
		if b.refuseReviewUser {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "users"}, "test:review",
				fmt.Errorf(`User "system:serviceaccount:vorp:scout" cannot impersonate resource "users" in API group "" at the cluster scope`))
		}
		review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectRulesReview)
		if review.Spec.Namespace == "team-a" || review.Spec.Namespace == "open-read" {
			review.Status.ResourceRules = []authorizationv1.ResourceRule{{
				Verbs: []string{"get", "list", "watch"}, APIGroups: []string{""}, Resources: []string{"pods"},
			}}
		}
		return true, review, nil
	})
	client.PrependReactor("get", "namespaces", func(action clienttesting.Action) (bool, runtime.Object, error) {
		name := action.(clienttesting.GetAction).GetName()
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "namespaces"}, name, nil)
	})
	return client, nil
}

func newServerScopeService(t *testing.T, backend serverScopeTestBackend) (*AuthService, *atomic.Int32) {
	t.Helper()
	if backend.rulesReviews == nil {
		backend.rulesReviews = &atomic.Int32{}
	}
	log := visLogger(t)
	registry := access.NewGrantedRegistryForTesting(backend, map[string][]string{
		"team-a":    {"vorpilot:dev"},
		"team-b":    {"vorpilot:dev"},
		"team-c":    {"vorpilot:other"},
		"public":    {"system:authenticated"},
		"open-read": {"system:authenticated"},
	}, access.Config{}, log)
	t.Cleanup(registry.Stop)
	lifecycle := config.DefaultLifecycleConfig()
	svc := NewAuthService(newVisCM(t, "prod"), log, &lifecycle.Auth)
	svc.SetAccessRegistry(registry)
	return svc, backend.rulesReviews
}

func names(scope *pbv1.NamespaceScope) []string {
	var out []string
	for _, ns := range scope.GetNamespaces() {
		out = append(out, ns.GetName())
	}
	sort.Strings(out)
	return out
}

func TestServerNamespaceScope_TheGroupsSetsNamespaces(t *testing.T) {
	svc, _ := newServerScopeService(t, serverScopeTestBackend{})
	scope, err := svc.GetNamespaceScope(visUserCtx(), &pbv1.GetNamespaceScopeRequest{ClusterId: "prod"})
	require.NoError(t, err)
	// public binds every authenticated user but grants nothing readable: its
	// name is not the caller's to learn (N12). open-read does grant: kept.
	assert.Equal(t, []string{"open-read", "team-a", "team-b"}, names(scope))
	state, _ := stateOf(scope, "team-a")
	assert.Equal(t, pbv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_ACCESSIBLE, state)
	state, _ = stateOf(scope, "team-b")
	assert.Equal(t, pbv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_NO_ACCESS, state)
	assert.True(t, scope.GetLimited(), "the caller may not list namespaces")
	assert.True(t, scope.GetUnlistedNoAccess(), "no cluster-wide workload rules")
	assert.Empty(t, scope.GetContextNamespace())
	assert.Empty(t, scope.GetProblem())
}

func TestServerNamespaceScope_SetIsRefused(t *testing.T) {
	svc, _ := newServerScopeService(t, serverScopeTestBackend{})
	_, err := svc.SetNamespaceScope(visUserCtx(), &pbv1.SetNamespaceScopeRequest{ClusterId: "prod", Namespaces: []string{"team-x"}})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err), "Server finds the namespaces itself: no hints")
}

func TestServerNamespaceScope_NoIdentityIsUnavailable(t *testing.T) {
	svc, _ := newServerScopeService(t, serverScopeTestBackend{})
	_, err := svc.GetNamespaceScope(context.Background(), &pbv1.GetNamespaceScopeRequest{ClusterId: "prod"})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err), "a caller Scout does not impersonate has no scope")
}

func TestServerNamespaceScope_RefusedReviewUserIsAProblem(t *testing.T) {
	svc, _ := newServerScopeService(t, serverScopeTestBackend{refuseReviewUser: true})
	scope, err := svc.GetNamespaceScope(visUserCtx(), &pbv1.GetNamespaceScopeRequest{ClusterId: "prod"})
	require.NoError(t, err)
	assert.Equal(t, "the review identity test:review is refused on this cluster", scope.GetProblem())
	assert.Empty(t, scope.GetNamespaces())
}

// Manual refreshes of one groups set are bounded: callers share it.
func TestServerNamespaceScope_ManualRefreshIsBounded(t *testing.T) {
	svc, reviews := newServerScopeService(t, serverScopeTestBackend{})
	_, err := svc.GetNamespaceScope(visUserCtx(), &pbv1.GetNamespaceScopeRequest{ClusterId: "prod", Refresh: true})
	require.NoError(t, err)
	first := reviews.Load()
	require.Positive(t, first)
	bob := identity.ContextWithIdentity(context.Background(), "bob@example.com", []string{"dev"})
	_, err = svc.GetNamespaceScope(bob, &pbv1.GetNamespaceScopeRequest{ClusterId: "prod", Refresh: true})
	require.NoError(t, err)
	assert.Equal(t, first, reviews.Load(), "a second refresh within the bound must not re-evaluate")
}
