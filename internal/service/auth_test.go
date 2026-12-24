// auth_test.go — the permissions report (GetAllPermissions) and its short form
// (GetPermissionsSummary): the request rate, what is asked about the cluster as
// a whole, which namespaces are covered for a caller who may not list them, the
// namespaces that did not answer, a request for some of them. How the rules are
// resolved is in auth_rules_test.go; the integration suites cover a real
// cluster.
package service

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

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
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes/access"
)

// reportCluster answers like a cluster where everybody may get nodes
// cluster-wide, and has a role in "default" with everything, one in team-a on
// pods, and one in team-b on a single Secret.
type reportCluster struct {
	namespaces []string
	listError  error
	// fails are the namespaces whose review does not answer; "" is the
	// cluster-wide one, about a namespace that does not exist.
	fails map[string]bool
}

func (c reportCluster) client(context.Context, string) (k8sclient.Interface, error) {
	client := fake.NewSimpleClientset()
	client.PrependReactor("list", "namespaces", func(clienttesting.Action) (bool, runtime.Object, error) {
		if c.listError != nil {
			return true, nil, c.listError
		}
		list := &corev1.NamespaceList{}
		for _, name := range c.namespaces {
			list.Items = append(list.Items, corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})
		}
		return true, list, nil
	})
	client.PrependReactor("create", "selfsubjectrulesreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectRulesReview)
		rules := []authorizationv1.ResourceRule{{Verbs: []string{"get"}, APIGroups: []string{""}, Resources: []string{"nodes"}}}
		known := review.Spec.Namespace
		switch known {
		case "default":
			rules = append(rules, authorizationv1.ResourceRule{Verbs: []string{"*"}, APIGroups: []string{"*"}, Resources: []string{"*"}})
		case "team-a":
			rules = append(rules, authorizationv1.ResourceRule{Verbs: []string{"list"}, APIGroups: []string{""}, Resources: []string{"pods"}})
		case "team-b":
			rules = append(rules, authorizationv1.ResourceRule{
				Verbs: []string{"update"}, APIGroups: []string{""}, Resources: []string{"secrets"}, ResourceNames: []string{"db"}})
		case "team-c", "open-read":
		default:
			known = ""
		}
		if c.fails[known] {
			return true, nil, errors.New("the review timed out")
		}
		review.Status = authorizationv1.SubjectRulesReviewStatus{ResourceRules: rules, Incomplete: known == "team-c"}
		return true, review, nil
	})
	return client, nil
}

// slowScopeBackend: the scope's reviews wait for release.
type slowScopeBackend struct {
	serverScopeTestBackend
	release chan struct{}
}

func (b slowScopeBackend) ReviewClient(ctx context.Context, clusterID string, groups []string) (k8sclient.Interface, error) {
	<-b.release
	return b.serverScopeTestBackend.ReviewClient(ctx, clusterID, groups)
}

// goneScopeBackend: a Desktop user who may read namespaces, "gone" is none.
type goneScopeBackend struct{ scopeTestBackend }

func (b goneScopeBackend) ClientFor(ctx context.Context, clusterID string) (k8sclient.Interface, error) {
	client, err := b.scopeTestBackend.ClientFor(ctx, clusterID)
	client.(*fake.Clientset).PrependReactor("get", "namespaces", func(action clienttesting.Action) (bool, runtime.Object, error) {
		if name := action.(clienttesting.GetAction).GetName(); name == "gone" {
			return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, name)
		}
		return false, nil, nil
	})
	return client, err
}

func forbiddenList() error {
	return apierrors.NewForbidden(schema.GroupResource{Resource: "namespaces"}, "", errors.New("may not list"))
}

func reportService(t *testing.T, cluster reportCluster) *AuthService {
	t.Helper()
	lifecycle := config.DefaultLifecycleConfig()
	svc := NewAuthService(newVisCM(t, "prod"), visLogger(t), &lifecycle.Auth)
	svc.reviewClient = cluster.client
	return svc
}

// report is what the page shows of an answer: each namespace's entries.
func report(resp *pbv1.GetAllPermissionsResponse) map[string][]string {
	out := map[string][]string{}
	for name, perms := range resp.GetNamespaces() {
		for _, entry := range perms.GetResourceRules() {
			out[name] = append(out[name], ruleText(entry))
		}
	}
	return out
}

func TestGetAllPermissions(t *testing.T) {
	svc := reportService(t, reportCluster{namespaces: []string{"default", "team-a", "team-b", "team-c"}})
	resp, err := svc.GetAllPermissions(visUserCtx(), &pbv1.GetAllPermissionsRequest{ClusterId: "prod"})
	require.NoError(t, err)

	require.Len(t, resp.GetClusterScope().GetResourceRules(), 1, "the role in default is not a cluster-wide one")
	assert.Equal(t, "/nodes get", ruleText(resp.GetClusterScope().GetResourceRules()[0]))
	assert.Equal(t, map[string][]string{
		"default": {"/nodes *", "*/* *"},
		"team-a":  {"/nodes get", "/pods list"},
		"team-b":  {"/nodes get", "/secrets[db] update"},
		"team-c":  {"/nodes get"},
	}, report(resp))
	assert.EqualValues(t, 4, resp.GetNamespaceCount())
	assert.Empty(t, resp.GetUncheckedNamespaces())
	assert.True(t, resp.GetNamespaces()["team-c"].GetIncomplete(), "the authorizer's word that rules are missing")
	assert.False(t, resp.GetNamespaces()["team-a"].GetIncomplete())
	assert.False(t, resp.GetNamespacesLimited())
	assert.Empty(t, resp.GetNamespacesProblem())
}

// At client-go's default of 5 requests a second a report over some hundred
// namespaces ran out of its time.
func TestReviewClient_RateFollowsTheConcurrency(t *testing.T) {
	lifecycle := config.DefaultLifecycleConfig()
	svc := NewAuthService(newVisCM(t, "prod"), visLogger(t), &lifecycle.Auth)
	client, err := svc.reviewClient(visUserCtx(), "prod")
	require.NoError(t, err)
	assert.EqualValues(t, 10*lifecycle.Auth.ConcurrencyLimit, client.AuthorizationV1().RESTClient().GetRateLimiter().QPS())
}

func TestGetAllPermissions_NamesWhatDidNotAnswer(t *testing.T) {
	cluster := reportCluster{
		namespaces: []string{"team-c", "team-a", "team-b"},
		fails:      map[string]bool{"team-c": true, "team-b": true},
	}
	resp, err := reportService(t, cluster).GetAllPermissions(visUserCtx(), &pbv1.GetAllPermissionsRequest{ClusterId: "prod"})
	require.NoError(t, err)
	assert.Equal(t, []string{"team-b", "team-c"}, resp.GetUncheckedNamespaces())
	assert.EqualValues(t, 3, resp.GetNamespaceCount())
	assert.Len(t, resp.GetNamespaces(), 1)

	// Asked again for those alone: nothing else is listed or reviewed, the
	// cluster-wide permissions come with them.
	cluster = reportCluster{listError: errors.New("not to be called")}
	resp, err = reportService(t, cluster).GetAllPermissions(visUserCtx(),
		&pbv1.GetAllPermissionsRequest{ClusterId: "prod", Namespaces: resp.GetUncheckedNamespaces()})
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"team-b": {"/nodes get", "/secrets[db] update"}, "team-c": {"/nodes get"}}, report(resp))
	assert.NotNil(t, resp.GetClusterScope())
	assert.Empty(t, resp.GetNamespacesProblem())
}

func TestGetAllPermissions_AnswersInTime(t *testing.T) {
	cluster := reportCluster{namespaces: []string{"team-a", "team-b", "team-c"}}
	svc := reportService(t, cluster)
	svc.config = &config.AuthConfig{ConcurrencyLimit: 1, RequestTimeout: 200 * time.Millisecond, SingleTimeout: time.Second}
	svc.reviewClient = func(ctx context.Context, id string) (k8sclient.Interface, error) {
		client, err := cluster.client(ctx, id)
		// The second namespace never answers: its time and the report's end together.
		client.(*fake.Clientset).PrependReactor("create", "selfsubjectrulesreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
			review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectRulesReview)
			if review.Spec.Namespace != "team-a" && (review.Spec.Namespace == "team-b" || review.Spec.Namespace == "team-c") {
				<-ctx.Done()
				return true, nil, ctx.Err()
			}
			return false, nil, nil
		})
		return client, err
	}
	resp, err := svc.GetAllPermissions(visUserCtx(), &pbv1.GetAllPermissionsRequest{ClusterId: "prod"})
	require.NoError(t, err)
	assert.Contains(t, resp.GetNamespaces(), "team-a")
	assert.Equal(t, []string{"team-b", "team-c"}, resp.GetUncheckedNamespaces())
}

func TestGetAllPermissions_Refused(t *testing.T) {
	for name, tc := range map[string]struct {
		cluster reportCluster
		asked   []string
		want    codes.Code
	}{
		"no cluster-wide answer": {reportCluster{fails: map[string]bool{"": true}}, nil, codes.Unavailable},
		"a name that is none":    {reportCluster{}, []string{"team-a", "Not_A_Name"}, codes.InvalidArgument},
	} {
		_, err := reportService(t, tc.cluster).GetAllPermissions(visUserCtx(),
			&pbv1.GetAllPermissionsRequest{ClusterId: "prod", Namespaces: tc.asked})
		assert.Equal(t, tc.want, status.Code(err), name)
	}
}

// Whatever keeps the namespaces from being known, the cluster-wide permissions
// are shown, with the reason.
func TestGetAllPermissions_WithoutTheListOfNamespaces(t *testing.T) {
	t.Run("the list failed", func(t *testing.T) {
		svc := reportService(t, reportCluster{listError: errors.New("connection refused")})
		resp, err := svc.GetAllPermissions(visUserCtx(), &pbv1.GetAllPermissionsRequest{ClusterId: "prod"})
		require.NoError(t, err)
		assert.Len(t, resp.GetClusterScope().GetResourceRules(), 1)
		assert.Equal(t, problemListFailed, resp.GetNamespacesProblem())
		assert.False(t, resp.GetNamespacesLimited())
	})

	t.Run("not allowed, no scope in this deployment", func(t *testing.T) {
		svc := reportService(t, reportCluster{listError: forbiddenList()})
		resp, err := svc.GetAllPermissions(visUserCtx(), &pbv1.GetAllPermissionsRequest{ClusterId: "prod"})
		require.NoError(t, err)
		assert.True(t, resp.GetNamespacesLimited())
		assert.Equal(t, problemNoScope, resp.GetNamespacesProblem())
	})

	t.Run("not allowed: the caller's scope", func(t *testing.T) {
		svc, _ := newServerScopeService(t, serverScopeTestBackend{})
		svc.reviewClient = reportCluster{listError: forbiddenList()}.client
		resp, err := svc.GetAllPermissions(visUserCtx(), &pbv1.GetAllPermissionsRequest{ClusterId: "prod"})
		require.NoError(t, err)
		// team-b reads nothing, but the role on one Secret is a permission.
		// "public", bound to every authenticated user, is not the caller's to learn.
		assert.Equal(t, map[string][]string{
			"open-read": {"/nodes get"},
			"team-a":    {"/nodes get", "/pods list"},
			"team-b":    {"/nodes get", "/secrets[db] update"},
		}, report(resp))
		assert.True(t, resp.GetNamespacesLimited())
		assert.Empty(t, resp.GetNamespacesProblem())
	})

	t.Run("not allowed, Scout does not act as the caller", func(t *testing.T) {
		svc, _ := newServerScopeService(t, serverScopeTestBackend{})
		svc.reviewClient = reportCluster{listError: forbiddenList()}.client
		resp, err := svc.GetAllPermissions(context.Background(), &pbv1.GetAllPermissionsRequest{ClusterId: "prod"})
		require.NoError(t, err)
		assert.Equal(t, problemNoScope, resp.GetNamespacesProblem())
	})

	t.Run("not allowed, the scope has a problem", func(t *testing.T) {
		svc, _ := newServerScopeService(t, serverScopeTestBackend{refuseReviewUser: true})
		svc.reviewClient = reportCluster{listError: forbiddenList()}.client
		resp, err := svc.GetAllPermissions(visUserCtx(), &pbv1.GetAllPermissionsRequest{ClusterId: "prod"})
		require.NoError(t, err)
		assert.Contains(t, resp.GetNamespacesProblem(), "test:review")
	})

	// The first evaluation of a scope may be slow: the report does not wait for
	// it beyond its share of the time, and the next one has it.
	t.Run("not allowed, the scope is not ready", func(t *testing.T) {
		backend := slowScopeBackend{serverScopeTestBackend{rulesReviews: &atomic.Int32{}}, make(chan struct{})}
		log := visLogger(t)
		registry := access.NewGrantedRegistryForTesting(backend, map[string][]string{"team-a": {"vorpilot:dev"}}, access.Config{}, log)
		t.Cleanup(registry.Stop)
		svc := NewAuthService(newVisCM(t, "prod"), log,
			&config.AuthConfig{ConcurrencyLimit: 10, RequestTimeout: 500 * time.Millisecond, SingleTimeout: time.Second})
		svc.SetAccessRegistry(registry)
		svc.reviewClient = reportCluster{listError: forbiddenList()}.client

		resp, err := svc.GetAllPermissions(visUserCtx(), &pbv1.GetAllPermissionsRequest{ClusterId: "prod"})
		close(backend.release)
		require.NoError(t, err)
		assert.Len(t, resp.GetClusterScope().GetResourceRules(), 1)
		assert.Equal(t, problemScopePending, resp.GetNamespacesProblem())

		require.Eventually(t, func() bool {
			resp, err = svc.GetAllPermissions(visUserCtx(), &pbv1.GetAllPermissionsRequest{ClusterId: "prod"})
			return err == nil && resp.GetNamespacesProblem() == ""
		}, 5*time.Second, 20*time.Millisecond)
		assert.Contains(t, resp.GetNamespaces(), "team-a")
	})

	t.Run("Desktop: a hint that names no namespace is left out", func(t *testing.T) {
		log := visLogger(t)
		registry := access.NewRegistry(goneScopeBackend{scopeTestBackend{rulesReviews: &atomic.Int32{}}}, access.Config{}, log)
		t.Cleanup(registry.Stop)
		svc := reportService(t, reportCluster{listError: forbiddenList()})
		svc.SetAccessRegistry(registry)
		scope, err := svc.SetNamespaceScope(context.Background(), &pbv1.SetNamespaceScopeRequest{ClusterId: "prod", Namespaces: []string{"gone"}})
		require.NoError(t, err)
		state, _ := stateOf(scope, "gone")
		require.Equal(t, pbv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_NOT_FOUND, state)
		resp, err := svc.GetAllPermissions(context.Background(), &pbv1.GetAllPermissionsRequest{ClusterId: "prod"})
		require.NoError(t, err)
		assert.Contains(t, resp.GetNamespaces(), "team-a")
		assert.NotContains(t, resp.GetNamespaces(), "gone")
	})

	t.Run("Desktop: the context's namespace and the hints", func(t *testing.T) {
		svc := newScopeService(t, nil).svc
		_, err := svc.SetNamespaceScope(context.Background(), &pbv1.SetNamespaceScopeRequest{ClusterId: "prod", Namespaces: []string{"team-c"}})
		require.NoError(t, err)
		svc.reviewClient = reportCluster{listError: forbiddenList()}.client
		resp, err := svc.GetAllPermissions(context.Background(), &pbv1.GetAllPermissionsRequest{ClusterId: "prod"})
		require.NoError(t, err)
		assert.Equal(t, map[string][]string{"team-a": {"/nodes get", "/pods list"}, "team-c": {"/nodes get"}}, report(resp))
		assert.True(t, resp.GetNamespacesLimited())
	})
}

// The cluster page takes "everything" here for a cluster admin: a role in
// "default" must not read as one.
func TestGetPermissionsSummary_ClusterWideOnly(t *testing.T) {
	resp, err := reportService(t, reportCluster{}).GetPermissionsSummary(visUserCtx(), &pbv1.GetPermissionsSummaryRequest{ClusterId: "prod"})
	require.NoError(t, err)
	require.Len(t, resp.GetClusterScope().GetResourceRules(), 1)
	assert.Equal(t, "/nodes get", ruleText(resp.GetClusterScope().GetResourceRules()[0]))

	_, err = reportService(t, reportCluster{fails: map[string]bool{"": true}}).GetPermissionsSummary(visUserCtx(),
		&pbv1.GetPermissionsSummaryRequest{ClusterId: "prod"})
	assert.Equal(t, codes.Unavailable, status.Code(err))
}
