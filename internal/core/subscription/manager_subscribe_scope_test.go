// manager_subscribe_scope_test.go — the source mode of an
// all-namespaces subscription on Desktop (namespace set, denied, single), the
// scope metadata, following the access scope, and the releases at Unsubscribe.
package subscription

import (
	"context"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/metadata"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/pkg/logger"
)

const scopeTestCluster = "test-cluster"

// lockedStream is a grpc.ServerStream that records messages from any goroutine.
type lockedStream struct {
	ctx  context.Context
	mu   sync.Mutex
	sent []interface{}
}

func (s *lockedStream) SetHeader(metadata.MD) error  { return nil }
func (s *lockedStream) SendHeader(metadata.MD) error { return nil }
func (s *lockedStream) SetTrailer(metadata.MD)       {}
func (s *lockedStream) Context() context.Context     { return s.ctx }
func (s *lockedStream) RecvMsg(interface{}) error    { return nil }
func (s *lockedStream) SendMsg(msg interface{}) error {
	s.mu.Lock()
	s.sent = append(s.sent, msg)
	s.mu.Unlock()
	return nil
}

func (s *lockedStream) find(match func(*pbv1.ResourceUpdate) bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, msg := range s.sent {
		if update, ok := msg.(*pbv1.ResourceUpdate); ok && match(update) {
			return true
		}
	}
	return false
}

// scopeRBAC: pods readable in team-a and team-b, nothing in team-c; nothing
// cluster-wide except configmaps.
type scopeBackend struct{ contextNS string }

func (b scopeBackend) ContextNamespace(string) string            { return b.contextNS }
func (scopeBackend) HasCluster(string) bool                      { return true }
func (scopeBackend) RegisterInvalidation(string, string, func()) {}
func (scopeBackend) UnregisterInvalidation(string, string)       {}
func (scopeBackend) ClientFor(context.Context, string) (kubernetes.Interface, error) {
	client := fake.NewSimpleClientset()
	client.PrependReactor("create", "selfsubjectaccessreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
		review.Status.Allowed = review.Spec.ResourceAttributes.Namespace == "" &&
			review.Spec.ResourceAttributes.Resource == "configmaps"
		return true, review, nil
	})
	client.PrependReactor("create", "selfsubjectrulesreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectRulesReview)
		if review.Spec.Namespace == "team-a" || review.Spec.Namespace == "team-b" {
			review.Status.ResourceRules = []authorizationv1.ResourceRule{{
				Verbs: []string{"get", "list", "watch"}, APIGroups: []string{""}, Resources: []string{"pods", "services"},
			}}
		}
		if review.Spec.Namespace == "team-a" { // endpoints and quotas readable in team-a only
			review.Status.ResourceRules = append(review.Status.ResourceRules, authorizationv1.ResourceRule{
				Verbs: []string{"list", "watch"}, APIGroups: []string{"", "discovery.k8s.io"},
				Resources: []string{"endpoints", "endpointslices", "resourcequotas"},
			})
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

type scopeFixture struct {
	sm       *SubscriptionManager
	pool     *informer.InformerPool
	registry *access.Registry
}

func newScopeFixture(t *testing.T, desktop bool) *scopeFixture {
	t.Helper()
	sm, _ := newUnsubscribeTestManager(t)
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := discoveryv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	dyn := dynamicfake.NewSimpleDynamicClient(scheme)
	for _, pod := range []struct{ ns, name string }{{"team-a", "a1"}, {"team-b", "b1"}, {"team-c", "c1"}} {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "v1", "kind": "Pod",
			"metadata": map[string]interface{}{"name": pod.name, "namespace": pod.ns, "uid": pod.ns + "-" + pod.name},
		}}
		if _, err := dyn.Resource(schema.GroupVersionResource{Version: "v1", Resource: "pods"}).Namespace(pod.ns).
			Create(context.Background(), obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	sm.informerPool.SetDynamicClientForTesting(scopeTestCluster, dyn)
	fixture := &scopeFixture{sm: sm, pool: sm.informerPool}
	if desktop {
		log, err := logger.New(&logger.Config{Level: "ERROR", Format: "text", Output: "stdout"})
		if err != nil {
			t.Fatal(err)
		}
		fixture.registry = access.NewRegistry(scopeBackend{contextNS: "team-a"}, access.Config{}, log)
		fixture.registry.SetHints(scopeTestCluster, []string{"team-b", "team-c"})
		sm.SetAccessRegistry(fixture.registry)
		t.Cleanup(fixture.registry.Stop)
	}
	return fixture
}

func (f *scopeFixture) subscribe(t *testing.T, resourceType, namespace string) (*Subscription, *lockedStream) {
	t.Helper()
	stream := &lockedStream{ctx: context.Background()}
	subscription, err := f.sm.Subscribe(SubscribeRequest{
		ClusterName: scopeTestCluster, ResourceType: resourceType, Namespace: namespace,
	}, stream)
	if err != nil {
		t.Fatalf("Subscribe(%s, %q): %v", resourceType, namespace, err)
	}
	return subscription, stream
}

func boundSourceOf(t *testing.T, subscription *Subscription) informer.Source {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if binding := subscription.boundSource(); binding != nil {
			return binding.source
		}
		if time.Now().After(deadline) {
			t.Fatal("the event loop never registered on its source")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func scopeOf(subscription *Subscription) *pbv1.SubscriptionMetadata {
	md := &pbv1.SubscriptionMetadata{}
	subscription.FillScope(md)
	return md
}

func TestScopeMode_DesktopLimitedPodsUseANamespaceSet(t *testing.T) {
	f := newScopeFixture(t, true)
	subscription, _ := f.subscribe(t, "pods", "")
	set, ok := boundSourceOf(t, subscription).(*informer.NamespaceSetInformer)
	if !ok {
		t.Fatalf("source = %T, want a namespace set", boundSourceOf(t, subscription))
	}
	md := scopeOf(subscription)
	if md.Scope != pbv1.SubscriptionScope_SUBSCRIPTION_SCOPE_NAMESPACES || len(md.ScopeNamespaces) != 2 {
		t.Fatalf("scope metadata = %v %v, want NAMESPACES [team-a team-b]", md.Scope, md.ScopeNamespaces)
	}
	if !waitCond(func() bool { return len(set.ListCachedObjects()) == 2 }) {
		t.Fatalf("set holds %d pods, want team-a's and team-b's", len(set.ListCachedObjects()))
	}
	if _, found := subscription.cachedValue("team-c/c1"); found {
		t.Fatal("the subscription's own cache exposes a namespace the user may not read")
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

func TestScopeMode_NamespaceSetTakesNoClusterWideEnrichment(t *testing.T) {
	f := newScopeFixture(t, true)
	subscription, _ := f.subscribe(t, "services", "")
	if _, ok := boundSourceOf(t, subscription).(*informer.NamespaceSetInformer); !ok {
		t.Fatal("services should be served by a namespace set")
	}
	if subscription.hasEndpointEnricher {
		t.Fatal("a namespace-set subscription must not acquire the cluster-wide endpoint enricher")
	}
	if mi := f.pool.Peek(scopeTestCluster, "endpoints", "", ""); mi != nil {
		t.Fatal("a cluster-wide endpoints informer was created for a limited user")
	}
}

// Endpoint enrichment follows the members: attempted only where endpoints are
// readable. (Without discovery the test cluster cannot resolve endpointslices,
// so the attempt is seen through the endpoints informer it creates first; the
// full acquire/release round trip is covered by the live check.)
func TestScopeMode_EndpointsOnlyWhereReadable(t *testing.T) {
	f := newScopeFixture(t, true)
	stream := &lockedStream{ctx: context.Background()}
	subscription, err := f.sm.Subscribe(SubscribeRequest{
		ClusterName: scopeTestCluster, ResourceType: "services", IncludeTableCells: true, IncludeObject: false,
	}, stream)
	if err != nil {
		t.Fatal(err)
	}
	if !waitCond(func() bool { return f.pool.Peek(scopeTestCluster, "endpoints", "team-a", "") != nil }) {
		t.Fatal("no endpoint enrichment was attempted for team-a, where endpoints are readable")
	}
	// Only once team-b is a member — its attach hook has run — does its absence
	// say anything.
	set := boundSourceOf(t, subscription).(*informer.NamespaceSetInformer)
	if !waitCond(func() bool { ns := set.Namespaces(); return len(ns) == 2 }) {
		t.Fatalf("members = %v, want team-a and team-b", set.Namespaces())
	}
	if f.pool.Peek(scopeTestCluster, "endpoints", "team-b", "") != nil {
		t.Fatal("team-b grants no endpoints: no enrichment may be attempted there")
	}
	if !subscription.usesEndpointEnrichment || subscription.hasEndpointEnricher {
		t.Fatal("a limited services subscription enriches per namespace, not through the cluster-wide enricher")
	}
}

func TestScopeMode_ClusterWideAllowedStaysSingle(t *testing.T) {
	f := newScopeFixture(t, true)
	subscription, _ := f.subscribe(t, "configmaps", "")
	if _, ok := boundSourceOf(t, subscription).(*informer.ManagedInformer); !ok {
		t.Fatal("a resource the user may list cluster-wide keeps one informer")
	}
	if md := scopeOf(subscription); md.Scope != pbv1.SubscriptionScope_SUBSCRIPTION_SCOPE_CLUSTER {
		t.Fatalf("scope = %v, want CLUSTER", md.Scope)
	}
}

func TestScopeMode_NamespacedRequestAndServerStayAsBefore(t *testing.T) {
	desktop := newScopeFixture(t, true)
	subscription, _ := desktop.subscribe(t, "pods", "team-a")
	if _, ok := boundSourceOf(t, subscription).(*informer.ManagedInformer); !ok {
		t.Fatal("a namespaced request keeps its single informer")
	}
	if md := scopeOf(subscription); md.Scope != pbv1.SubscriptionScope_SUBSCRIPTION_SCOPE_UNSPECIFIED {
		t.Fatalf("a namespaced request reports scope %v, want none", md.Scope)
	}

	server := newScopeFixture(t, false)
	subscription, _ = server.subscribe(t, "pods", "")
	if _, ok := boundSourceOf(t, subscription).(*informer.ManagedInformer); !ok {
		t.Fatal("without an access registry (Server) the cluster-wide informer stays")
	}
}

func TestScopeMode_ClusterScopedRefusalArrivesInStream(t *testing.T) {
	f := newScopeFixture(t, true)
	subscription, stream := f.subscribe(t, "nodes", "")
	if _, ok := boundSourceOf(t, subscription).(*informer.ManagedInformer); ok {
		t.Fatal("a refused cluster-scoped resource must not build an informer")
	}
	denied := waitCond(func() bool {
		return stream.find(func(u *pbv1.ResourceUpdate) bool {
			return u.EventType == pbv1.ResourceUpdate_ERROR && u.ErrorInfo != nil &&
				u.ErrorInfo.Code == pbv1.ErrorInfo_PERMISSION_DENIED && !u.ErrorInfo.IsRetryable
		})
	})
	if !denied {
		t.Fatal("the refusal never reached the stream as a non-retryable PERMISSION_DENIED")
	}
}

func TestScopeMode_NamespacesStreamServesTheScope(t *testing.T) {
	f := newScopeFixture(t, true)
	subscription, _ := f.subscribe(t, "namespaces", "")
	list, ok := boundSourceOf(t, subscription).(*access.NamespaceListSource)
	if !ok {
		t.Fatalf("source = %T, want the scope's namespace list", boundSourceOf(t, subscription))
	}
	if names := list.Names(); len(names) != 2 || names[0] != "team-a" || names[1] != "team-b" {
		t.Fatalf("namespaces = %v, want the accessible team-a and team-b", names)
	}
	if md := scopeOf(subscription); md.Scope != pbv1.SubscriptionScope_SUBSCRIPTION_SCOPE_NAMESPACES {
		t.Fatalf("scope = %v, want NAMESPACES", md.Scope)
	}
}

// The namespaces stream tells the client its new set too, or the
// "N accessible" footer keeps the count the subscription opened with.
func TestScopeMode_NamespacesStreamTellsScopeChanges(t *testing.T) {
	f := newScopeFixture(t, true)
	subscription, stream := f.subscribe(t, "namespaces", "")
	list := boundSourceOf(t, subscription).(*access.NamespaceListSource)

	f.registry.SetHints(scopeTestCluster, nil) // only the kubeconfig namespace remains
	if !waitCond(func() bool { ns := list.Names(); return len(ns) == 1 && ns[0] == "team-a" }) {
		t.Fatalf("the list did not follow the scope: %v", list.Names())
	}
	updated := waitCond(func() bool {
		return stream.find(func(u *pbv1.ResourceUpdate) bool {
			return u.EventType == pbv1.ResourceUpdate_STATE_UPDATE && u.Metadata != nil &&
				u.Metadata.Scope == pbv1.SubscriptionScope_SUBSCRIPTION_SCOPE_NAMESPACES &&
				len(u.Metadata.ScopeNamespaces) == 1 && u.Metadata.ScopeNamespaces[0] == "team-a"
		})
	})
	if !updated {
		t.Fatal("the client was not told the namespace list changed")
	}
	if md := scopeOf(subscription); len(md.ScopeNamespaces) != 1 {
		t.Fatalf("subscription scope = %v, want [team-a] for a later replay", md.ScopeNamespaces)
	}
}

func TestScopeMode_FollowsScopeChanges(t *testing.T) {
	f := newScopeFixture(t, true)
	subscription, stream := f.subscribe(t, "pods", "")
	set := boundSourceOf(t, subscription).(*informer.NamespaceSetInformer)
	if !waitCond(func() bool { return len(set.Namespaces()) == 2 }) {
		t.Fatalf("namespaces = %v", set.Namespaces())
	}

	f.registry.SetHints(scopeTestCluster, nil) // only the kubeconfig namespace remains
	if !waitCond(func() bool { ns := set.Namespaces(); return len(ns) == 1 && ns[0] == "team-a" }) {
		t.Fatalf("the set did not follow the scope: %v", set.Namespaces())
	}
	updated := waitCond(func() bool {
		return stream.find(func(u *pbv1.ResourceUpdate) bool {
			return u.EventType == pbv1.ResourceUpdate_STATE_UPDATE && u.Metadata != nil &&
				u.Metadata.Scope == pbv1.SubscriptionScope_SUBSCRIPTION_SCOPE_NAMESPACES &&
				len(u.Metadata.ScopeNamespaces) == 1
		})
	})
	if !updated {
		t.Fatal("the client was not told the scope changed")
	}
}

// Opening a limited subscription decodes each object once — to
// send it — and none for the set's replay; a namespace leaving the scope
// deletes its rows.
func TestScopeMode_NamespaceSetDecodesOnlyToSendAndRetractsRows(t *testing.T) {
	f := newScopeFixture(t, true)
	decodes := informer.DecodesForTest()
	subscription, stream := f.subscribe(t, "pods", "")
	set := boundSourceOf(t, subscription).(*informer.NamespaceSetInformer)
	sent := func(name string, deleted bool) func() bool {
		return func() bool {
			return stream.find(func(u *pbv1.ResourceUpdate) bool {
				return u.GetResourceName() == name && (u.EventType == pbv1.ResourceUpdate_DELETED) == deleted
			})
		}
	}
	if !waitCond(sent("a1", false)) || !waitCond(sent("b1", false)) {
		t.Fatal("the initial send never carried team-a's and team-b's pods")
	}
	if got := informer.DecodesForTest() - decodes; got > 2 {
		t.Fatalf("opening the subscription decoded %d objects, want at most one per pod sent (2)", got)
	}

	f.registry.SetHints(scopeTestCluster, nil) // team-b leaves the scope
	if !waitCond(func() bool { ns := set.Namespaces(); return len(ns) == 1 && ns[0] == "team-a" }) {
		t.Fatalf("the set did not follow the scope: %v", set.Namespaces())
	}
	if !waitCond(sent("b1", true)) {
		t.Fatal("team-b's row was not deleted when it left the scope")
	}
	if waitCondFor(200*time.Millisecond, sent("a1", true)) {
		t.Fatal("team-a's row was deleted although it stays in the scope")
	}
}

func waitCondFor(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
	return true
}

func waitCond(cond func() bool) bool { return waitCondFor(5*time.Second, cond) }
