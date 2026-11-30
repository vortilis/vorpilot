// manager_subscribe_scope_server_test.go — source modes on Server: the groups
// set's cluster-wide permission first, then the caller's own; an unknown answer for the set ends the stream with a retryable error,
// an unknown answer for the caller reads the set's namespaces; enrichment
// stays Scout's own; no identity keeps the single informer.
package subscription

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/identity"
	scoutk8s "vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/pkg/logger"
)

// serverScopeBackend: the "dev" set reads pods and services in team-a and
// team-b; groupWide and personal grant cluster-wide list/watch per
// "<first group or user>:<resource>"; groupErr / callerErr make those reviews fail.
type serverScopeBackend struct {
	groupWide map[string]bool
	personal  map[string]bool
	groupErr  bool
	callerErr bool
	// reviewRefused: the cluster refuses Scout impersonating the review user.
	reviewRefused bool
	// absent: the registry does not serve the cluster (HasCluster answers no).
	absent bool
	// personalNS: "<user>:<namespace>" a caller's own RoleBinding grants
	personalNS map[string]bool
}

func reviewUserRefusal() error {
	return apierrors.NewForbidden(schema.GroupResource{Resource: "users"}, "test:review",
		errors.New(`User "system:serviceaccount:vorp:scout" cannot impersonate resource "users" in API group "" at the cluster scope`))
}

// ReviewProblem: the refusal above is the fake's configuration problem, as an
// extension's review backend reports it.
func (serverScopeBackend) ReviewProblem(err error) string {
	if err != nil && strings.Contains(err.Error(), "cannot impersonate") {
		return "the review identity is refused on this cluster"
	}
	return ""
}

// Synthetic: the fake's review identity names no person.
func (serverScopeBackend) Synthetic(user string) bool { return user == "test:review" }

func (b serverScopeBackend) HasCluster(string) bool                    { return !b.absent }
func (serverScopeBackend) IsRemoteCluster(string) bool                 { return false }
func (serverScopeBackend) ContextNamespace(string) string              { return "" }
func (serverScopeBackend) RegisterInvalidation(string, string, func()) {}
func (serverScopeBackend) UnregisterInvalidation(string, string)       {}

func (b serverScopeBackend) CallerIdentity(ctx context.Context) (string, []string, string, bool) {
	user := identity.UserFromContext(ctx)
	if user == "" {
		return "", nil, "", false
	}
	groups := append([]string(nil), identity.GroupsFromContext(ctx)...)
	sorted := append([]string(nil), groups...)
	sort.Strings(sorted)
	return "set:" + strings.Join(sorted, ","), groups, user, true
}

func (serverScopeBackend) SubjectGroups(groups []string) []string {
	out := make([]string, 0, len(groups))
	for _, group := range groups {
		out = append(out, "vorpilot:"+group)
	}
	return out
}

func accessReviewClient(allowed func(resource string) bool, fail bool) *fake.Clientset {
	client := fake.NewSimpleClientset()
	client.PrependReactor("create", "selfsubjectaccessreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		if fail {
			return true, nil, errors.New("authorizer unavailable")
		}
		review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
		attrs := review.Spec.ResourceAttributes
		review.Status.Allowed = attrs.Namespace == "" && allowed(attrs.Resource)
		return true, review, nil
	})
	return client
}

func (b serverScopeBackend) ClientFor(ctx context.Context, _ string) (kubernetes.Interface, error) {
	user := identity.UserFromContext(ctx)
	return accessReviewClient(func(resource string) bool { return b.personal[user+":"+resource] }, b.callerErr), nil
}

// CallerClient: the caller's own client, as ClientFor; its rules
// review grants pods and services in the namespaces personalNS names
// ("<user>:<namespace>").
func (b serverScopeBackend) CallerClient(_ context.Context, _, user string, _ []string) (kubernetes.Interface, error) {
	client := accessReviewClient(func(resource string) bool { return b.personal[user+":"+resource] }, b.callerErr)
	client.PrependReactor("create", "selfsubjectrulesreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectRulesReview)
		if b.personalNS[user+":"+review.Spec.Namespace] {
			review.Status.ResourceRules = []authorizationv1.ResourceRule{{
				Verbs: []string{"get", "list", "watch"}, APIGroups: []string{""}, Resources: []string{"pods", "services"},
			}}
		}
		return true, review, nil
	})
	client.PrependReactor("get", "namespaces", func(action clienttesting.Action) (bool, runtime.Object, error) {
		return true, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: action.(clienttesting.GetAction).GetName()}}, nil
	})
	return client, nil
}

func (b serverScopeBackend) ReviewClient(_ context.Context, _ string, groups []string) (kubernetes.Interface, error) {
	first := ""
	if len(groups) > 0 {
		first = groups[0]
	}
	client := accessReviewClient(func(resource string) bool { return b.groupWide[first+":"+resource] }, b.groupErr)
	if b.reviewRefused {
		refuse := func(clienttesting.Action) (bool, runtime.Object, error) { return true, nil, reviewUserRefusal() }
		client.PrependReactor("create", "selfsubjectaccessreviews", refuse)
		client.PrependReactor("create", "selfsubjectrulesreviews", refuse)
		client.PrependReactor("get", "namespaces", refuse)
		return client, nil
	}
	client.PrependReactor("create", "selfsubjectrulesreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectRulesReview)
		if first == "dev" && (review.Spec.Namespace == "team-a" || review.Spec.Namespace == "team-b") {
			review.Status.ResourceRules = []authorizationv1.ResourceRule{{
				Verbs: []string{"get", "list", "watch"}, APIGroups: []string{""}, Resources: []string{"pods", "services"},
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

func newServerScopeFixture(t *testing.T, backend serverScopeBackend) *scopeFixture {
	t.Helper()
	return newServerScopeFixtureWith(t, backend, nil)
}

// newServerScopeFixtureWith adds bindings (namespace → subjects, as
// NewGrantedRegistryForTesting reads them) to the fixture's.
func newServerScopeFixtureWith(t *testing.T, backend serverScopeBackend, extra map[string][]string) *scopeFixture {
	t.Helper()
	f := newScopeFixture(t, false)
	log, err := logger.New(&logger.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	bindings := map[string][]string{
		"team-a": {"vorpilot:dev"}, "team-b": {"vorpilot:dev"}, "team-c": {"vorpilot:other"},
	}
	for namespace, subjects := range extra {
		bindings[namespace] = subjects
	}
	f.registry = access.NewGrantedRegistryForTesting(backend, bindings, access.Config{}, log)
	f.sm.SetAccessRegistry(f.registry)
	t.Cleanup(f.registry.Stop)
	return f
}

func (f *scopeFixture) subscribeAs(t *testing.T, user string, groups []string, resourceType string, cells bool) (*Subscription, *lockedStream) {
	t.Helper()
	stream := &lockedStream{ctx: identity.ContextWithIdentity(context.Background(), user, groups)}
	subscription, err := f.sm.Subscribe(SubscribeRequest{
		ClusterName: scopeTestCluster, ResourceType: resourceType, IncludeTableCells: cells,
	}, stream)
	if err != nil {
		t.Fatalf("Subscribe(%s as %s): %v", resourceType, user, err)
	}
	return subscription, stream
}

func TestServerScopeMode_LimitedGroupsUseANamespaceSetWithScoutEnrichment(t *testing.T) {
	f := newServerScopeFixture(t, serverScopeBackend{})
	subscription, _ := f.subscribeAs(t, "dev@example.com", []string{"dev"}, "services", true)
	set, ok := boundSourceOf(t, subscription).(*informer.NamespaceSetInformer)
	if !ok {
		t.Fatalf("source = %T, want a namespace set", boundSourceOf(t, subscription))
	}
	if !waitCond(func() bool { return len(set.Namespaces()) == 2 }) {
		t.Fatalf("members = %v, want team-a and team-b", set.Namespaces())
	}
	if md := scopeOf(subscription); md.Scope != pbv1.SubscriptionScope_SUBSCRIPTION_SCOPE_NAMESPACES {
		t.Fatalf("scope = %v, want NAMESPACES", md.Scope)
	}
	if subscription.usesEndpointEnrichment {
		t.Fatal("on Server no per-namespace endpoint hooks: enrichment stays Scout's own")
	}
}

// A caller's own namespace stays in its "All namespaces" set after a scope
// notification: the set re-reads as the caller, not as the subscription's
// own identity-less context.
func TestServerScopeMode_PersonalNamespaceStaysAfterANotification(t *testing.T) {
	f := newServerScopeFixtureWith(t, serverScopeBackend{personalNS: map[string]bool{"alice@example.com:team-p": true}},
		map[string][]string{"team-p": {"user:alice@example.com"}})
	subscription, _ := f.subscribeAs(t, "alice@example.com", []string{"dev"}, "pods", false)
	set, ok := boundSourceOf(t, subscription).(*informer.NamespaceSetInformer)
	if !ok {
		t.Fatalf("source = %T, want a namespace set", boundSourceOf(t, subscription))
	}
	if !waitCond(func() bool { return slices.Contains(set.Namespaces(), "team-p") }) {
		t.Fatalf("members = %v, want alice's team-p among them", set.Namespaces())
	}
	scope, release := f.registry.Acquire(identity.ContextWithIdentity(context.Background(), "bob@example.com", []string{"dev"}), scopeTestCluster)
	defer release()
	scope.ReportForbidden("team-b", schema.GroupVersionResource{Version: "v1", Resource: "pods"})
	if !waitCond(func() bool { return !slices.Contains(set.Namespaces(), "team-b") }) {
		t.Fatalf("members = %v; the set did not follow the notification", set.Namespaces())
	}
	if !slices.Contains(set.Namespaces(), "team-p") {
		t.Fatalf("members = %v; alice's own namespace left her set after a notification", set.Namespaces())
	}
}

func TestServerScopeMode_GroupsSetRightKeepsTheSingleInformer(t *testing.T) {
	f := newServerScopeFixture(t, serverScopeBackend{groupWide: map[string]bool{"admins:pods": true}})
	subscription, _ := f.subscribeAs(t, "root@example.com", []string{"admins"}, "pods", false)
	if _, ok := boundSourceOf(t, subscription).(*informer.ManagedInformer); !ok {
		t.Fatal("a groups set allowed across the cluster keeps one informer")
	}
	if md := scopeOf(subscription); md.Scope != pbv1.SubscriptionScope_SUBSCRIPTION_SCOPE_CLUSTER {
		t.Fatalf("scope = %v, want CLUSTER", md.Scope)
	}
}

func TestServerScopeMode_PersonalRightKeepsTheSingleInformer(t *testing.T) {
	f := newServerScopeFixture(t, serverScopeBackend{personal: map[string]bool{"lead@example.com:pods": true}})
	lead, _ := f.subscribeAs(t, "lead@example.com", []string{"dev"}, "pods", false)
	if _, ok := boundSourceOf(t, lead).(*informer.ManagedInformer); !ok {
		t.Fatal("a caller with a personal cluster-wide right keeps one informer")
	}
	// The same groups set without that right never joins it.
	dev, _ := f.subscribeAs(t, "dev@example.com", []string{"dev"}, "pods", false)
	if _, ok := boundSourceOf(t, dev).(*informer.NamespaceSetInformer); !ok {
		t.Fatal("a caller without the right reads the set's namespaces")
	}
}

// Unknown for the caller (its review failed) reads the set's namespaces —
// never the cluster-wide informer (review 1, R3).
func TestServerScopeMode_UnknownCallerReadsTheSetsNamespaces(t *testing.T) {
	f := newServerScopeFixture(t, serverScopeBackend{callerErr: true})
	subscription, _ := f.subscribeAs(t, "dev@example.com", []string{"dev"}, "pods", false)
	if _, ok := boundSourceOf(t, subscription).(*informer.NamespaceSetInformer); !ok {
		t.Fatalf("source = %T, want a namespace set", boundSourceOf(t, subscription))
	}
}

// Unknown for the groups set ends the stream with a retryable error (review
// 2, N1, N6), whatever the resource kind.
func TestServerScopeMode_UnknownGroupsSetEndsTheStream(t *testing.T) {
	for _, resourceType := range []string{"pods", "nodes", "namespaces"} {
		t.Run(resourceType, func(t *testing.T) {
			f := newServerScopeFixture(t, serverScopeBackend{groupErr: true})
			subscription, stream := f.subscribeAs(t, "root@example.com", []string{"admins"}, resourceType, false)
			if _, ok := boundSourceOf(t, subscription).(*informer.ManagedInformer); ok {
				t.Fatal("an unknown answer must not open the cluster-wide informer")
			}
			retryable := waitCond(func() bool {
				return stream.find(func(u *pbv1.ResourceUpdate) bool {
					return u.EventType == pbv1.ResourceUpdate_ERROR && u.ErrorInfo != nil && u.ErrorInfo.IsRetryable
				})
			})
			if !retryable {
				t.Fatal("no retryable ERROR in the stream")
			}
			if !waitCond(func() bool { return subscription.ctx.Err() != nil }) {
				t.Fatal("the stream was not ended for the client to reconnect")
			}
		})
	}
}

// The cluster refuses the review user (impersonate narrowed): no retry loop for
// everyone. The caller's own right decides — the cluster-wide list for a caller
// who may read it, an empty namespace set (its scope reports the problem) for
// the others.
func TestServerScopeMode_RefusedReviewUserFallsBackToTheCallersRight(t *testing.T) {
	f := newServerScopeFixture(t, serverScopeBackend{
		reviewRefused: true, personal: map[string]bool{"root@example.com:pods": true},
	})
	root, _ := f.subscribeAs(t, "root@example.com", []string{"admins"}, "pods", false)
	if _, ok := boundSourceOf(t, root).(*informer.ManagedInformer); !ok {
		t.Fatalf("source = %T, want the single informer for a caller who may list pods", boundSourceOf(t, root))
	}
	dev, _ := f.subscribeAs(t, "dev@example.com", []string{"dev"}, "pods", false)
	if _, ok := boundSourceOf(t, dev).(*informer.NamespaceSetInformer); !ok {
		t.Fatalf("source = %T, want a namespace set", boundSourceOf(t, dev))
	}
	md := scopeOf(dev)
	if md.Scope != pbv1.SubscriptionScope_SUBSCRIPTION_SCOPE_NAMESPACES || len(md.ScopeNamespaces) != 0 {
		t.Fatalf("scope = %v %v, want NAMESPACES with none", md.Scope, md.ScopeNamespaces)
	}
	if dev.ctx.Err() != nil {
		t.Fatal("the subscription must stay open (no retry loop)")
	}
}

func TestServerScopeMode_ClusterScopedRefusalAndNamespacesStream(t *testing.T) {
	f := newServerScopeFixture(t, serverScopeBackend{})
	nodes, stream := f.subscribeAs(t, "dev@example.com", []string{"dev"}, "nodes", false)
	if _, ok := boundSourceOf(t, nodes).(*informer.ManagedInformer); ok {
		t.Fatal("a refused cluster-scoped resource must not build an informer")
	}
	denied := waitCond(func() bool {
		return stream.find(func(u *pbv1.ResourceUpdate) bool {
			return u.EventType == pbv1.ResourceUpdate_ERROR && u.ErrorInfo != nil &&
				u.ErrorInfo.Code == pbv1.ErrorInfo_PERMISSION_DENIED && !u.ErrorInfo.IsRetryable
		})
	})
	if !denied {
		t.Fatal("the refusal never reached the stream")
	}

	namespaces, _ := f.subscribeAs(t, "dev@example.com", []string{"dev"}, "namespaces", false)
	list, ok := boundSourceOf(t, namespaces).(*access.NamespaceListSource)
	if !ok {
		t.Fatalf("source = %T, want the scope's namespace list", boundSourceOf(t, namespaces))
	}
	if names := list.Names(); len(names) != 2 || names[0] != "team-a" || names[1] != "team-b" {
		t.Fatalf("namespaces = %v, want team-a and team-b (team-c binds another group)", names)
	}
}

// A type discovery cannot resolve now ends the stream retryably on Server, as
// the caller's right cannot be checked — never the cluster-wide informer.
func TestServerScopeMode_UnresolvableTypeEndsTheStream(t *testing.T) {
	f := newServerScopeFixture(t, serverScopeBackend{})
	subscription, stream := f.subscribeAs(t, "dev@example.com", []string{"dev"}, "widgets.example.com", false)
	if _, ok := boundSourceOf(t, subscription).(*informer.ManagedInformer); ok {
		t.Fatal("an unresolvable type must not open an informer")
	}
	retryable := waitCond(func() bool {
		return stream.find(func(u *pbv1.ResourceUpdate) bool {
			return u.EventType == pbv1.ResourceUpdate_ERROR && u.ErrorInfo != nil && u.ErrorInfo.IsRetryable
		})
	})
	if !retryable {
		t.Fatal("no retryable ERROR in the stream")
	}
}

// Only discovery not answering fails a Server subscription retryably; a type
// that does not exist, and Desktop, take the single path as before.
func TestUnresolvedTypeMode(t *testing.T) {
	single := sourceMode{kind: sourceSingle, clusterWide: true, releaseScope: func() {}}
	notFound := fmt.Errorf("%w: %q", scoutk8s.ErrResourceTypeNotFound, "widgets")
	unavailable := fmt.Errorf("%w: timeout", scoutk8s.ErrDiscoveryUnavailable)
	for _, tc := range []struct {
		name       string
		forCallers bool
		err        error
		failed     bool
	}{
		{"for callers, discovery unavailable", true, unavailable, true},
		{"for callers, no such type", true, notFound, false},
		{"own credential, discovery unavailable", false, unavailable, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := unresolvedTypeMode(tc.forCallers, "widgets", tc.err, single)
			if failed := got.kind == sourceFailed; failed != tc.failed {
				t.Fatalf("kind = %v, want failed=%v", got.kind, tc.failed)
			}
			if tc.failed && !apierrors.IsServiceUnavailable(got.failure) {
				t.Fatalf("failure = %v, want ServiceUnavailable (retryable)", got.failure)
			}
		})
	}
}

// A cluster the registry does not serve gets no scope: its subscriptions stay
// as before. (Remote clusters are served —
// AccessBackend.HasCluster, pinned in the kubernetes package.)
func TestServerScopeMode_UnservedClusterKeepsTheSingleInformer(t *testing.T) {
	f := newServerScopeFixture(t, serverScopeBackend{absent: true})
	subscription, _ := f.subscribeAs(t, "dev@example.com", []string{"dev"}, "pods", false)
	if _, ok := boundSourceOf(t, subscription).(*informer.ManagedInformer); !ok {
		t.Fatalf("source = %T, want the single informer on an unserved cluster", boundSourceOf(t, subscription))
	}
}

// Closing a Server namespace-set subscription releases its members (leak
// invariant 1; the scope and index side is covered in access).
func TestServerScopeMode_UnsubscribeReleasesTheMembers(t *testing.T) {
	f := newServerScopeFixture(t, serverScopeBackend{})
	subscription, _ := f.subscribeAs(t, "dev@example.com", []string{"dev"}, "pods", false)
	set := boundSourceOf(t, subscription).(*informer.NamespaceSetInformer)
	if !waitCond(func() bool { return len(set.Namespaces()) == 2 }) {
		t.Fatalf("members = %v", set.Namespaces())
	}
	if err := f.sm.Unsubscribe(subscription.GetSubscriptionID()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-set.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Unsubscribe did not close the namespace set")
	}
	for _, ns := range []string{"team-a", "team-b"} {
		if mi := f.pool.Peek(scopeTestCluster, "pods", ns, ""); mi != nil && mi.GetRefCount() != 0 {
			t.Fatalf("member %s still holds %d references", ns, mi.GetRefCount())
		}
	}
}

func TestServerScopeMode_NoIdentityKeepsTheSingleInformer(t *testing.T) {
	f := newServerScopeFixture(t, serverScopeBackend{})
	subscription, _ := f.subscribe(t, "pods", "")
	if _, ok := boundSourceOf(t, subscription).(*informer.ManagedInformer); !ok {
		t.Fatal("a call Scout does not impersonate keeps the single informer")
	}
}
