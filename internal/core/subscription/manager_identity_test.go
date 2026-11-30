// manager_identity_test.go pins, in the subscription layer:
//   - the informer key of a WatchResources stream follows the impersonation
//     decision — a user without groups never gets the hash-less key that the
//     background (ServiceAccount) informers use;
//   - metrics and endpoint fan-out deliver an object only to subscriptions
//     whose own informer cache holds it, taking the object from that cache —
//     never a ServiceAccount-read object to a subscription that may not see it.
//
// Informer caches come from a real InformerPool over fake dynamic clients:
// cluster "c1" holds one object of each kind (the ServiceAccount's view),
// cluster "own" the same objects marked as the subscriber's own, and cluster
// "empty" none. A subscription on c1 whose cache is an "own" informer can
// tell where a delivered object came from; one whose cache is an "empty"
// informer stands in for a subscriber whose own LIST was refused.
package subscription

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"
	toolscache "k8s.io/client-go/tools/cache"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

var identityListKinds = map[schema.GroupVersionResource]string{
	{Version: "v1", Resource: "nodes"}:                      "NodeList",
	{Version: "v1", Resource: "namespaces"}:                 "NamespaceList",
	{Version: "v1", Resource: "pods"}:                       "PodList",
	{Version: "v1", Resource: "services"}:                   "ServiceList",
	{Group: "apps", Version: "v1", Resource: "deployments"}: "DeploymentList",
}

// sourceLabel marks which fake cluster an object was read from.
const sourceLabel = "test.scout/source"

func identityObject(apiVersion, kind, namespace, name string) *unstructured.Unstructured {
	object := &unstructured.Unstructured{}
	object.SetAPIVersion(apiVersion)
	object.SetKind(kind)
	object.SetNamespace(namespace)
	object.SetName(name)
	return object
}

// identityObjects is one object of each kind, labelled with its source.
func identityObjects(source string) []runtime.Object {
	objects := []*unstructured.Unstructured{
		identityObject("v1", "Node", "", "n1"),
		identityObject("v1", "Namespace", "", "ns1"),
		identityObject("v1", "Pod", "default", "p1"),
		identityObject("v1", "Service", "default", "s1"),
		identityObject("apps/v1", "Deployment", "default", "d1"),
	}
	result := make([]runtime.Object, 0, len(objects))
	for _, object := range objects {
		object.SetLabels(map[string]string{sourceLabel: source})
		result = append(result, object)
	}
	return result
}

func identityLogger(t *testing.T) *logpkg.Logger {
	t.Helper()
	logger, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	return logger
}

// newIdentityManager wires a SubscriptionManager to a pool over "c1" and
// "own" (one object of each kind, labelled "serviceaccount" and "own") and
// "empty". impersonating makes the ClusterManager impersonate callers with a
// user (entitled licence, server deployment).
func newIdentityManager(t *testing.T, impersonating bool) (*SubscriptionManager, *informer.InformerPool) {
	t.Helper()
	cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1"}, "c1")
	require.NoError(t, err)
	t.Cleanup(func() { _ = cm.Stop() })
	if impersonating {
		cm.SetCallerCredential(testCallerCredential{})
		cm.SetAppConfig(&config.Config{})
	}
	logger := identityLogger(t)
	pool := informer.NewInformerPool(nil, cm, logger)
	pool.SetDynamicClientForTesting("c1", dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		runtime.NewScheme(), identityListKinds, identityObjects("serviceaccount")...))
	pool.SetDynamicClientForTesting("own", dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		runtime.NewScheme(), identityListKinds, identityObjects("own")...))
	pool.SetDynamicClientForTesting("empty", dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), identityListKinds))
	manager := NewSubscriptionManager(pool, nil, nil, nil, nil, logger)
	t.Cleanup(func() {
		_ = manager.Stop()
		_ = pool.Stop(2 * time.Second)
	})
	return manager, pool
}

// syncedInformer opens and syncs an informer of cluster/resource/namespace,
// standing in for a subscription's cache: Scout's own when user is "",
// otherwise under the key of an identity reading as user.
func syncedInformer(t *testing.T, pool *informer.InformerPool, cluster, resource, namespace, user string) *informer.ManagedInformer {
	t.Helper()
	var mi *informer.ManagedInformer
	var err error
	if user == "" {
		mi, err = pool.GetOrCreate(context.Background(), cluster, resource, namespace)
	} else {
		mi, err = pool.GetOrCreateAs(context.Background(), cluster, resource, namespace,
			informer.Identity{Kind: informer.IdentityFull, User: user})
	}
	require.NoError(t, err)
	require.Eventually(t, mi.HasSynced, 5*time.Second, 10*time.Millisecond, "informer %s/%s never synced", cluster, resource)
	return mi
}

// ownPodCache is a subscription's own cache holding exactly the given
// "namespace/name" pods — a plain indexer, for tests that feed the pod
// METRICS_UPDATE paths (handleMetricsPolled, restoration).
func ownPodCache(t *testing.T, keys ...string) *cacheView {
	t.Helper()
	indexer := toolscache.NewIndexer(toolscache.MetaNamespaceKeyFunc, toolscache.Indexers{})
	for _, key := range keys {
		namespace, name, _ := strings.Cut(key, "/")
		require.NoError(t, indexer.Add(identityObject("v1", "Pod", namespace, name)))
	}
	return &cacheView{lookup: func(key string) (any, bool) {
		object, exists, err := indexer.GetByKey(key)
		return object, err == nil && exists
	}}
}

// ownCacheOfMetrics is a subscription's own cache holding every pod the
// metrics name — a subscriber that may see them all.
func ownCacheOfMetrics(t *testing.T, podMetrics []*metricsv1beta1.PodMetrics) *cacheView {
	t.Helper()
	keys := make([]string, 0, len(podMetrics))
	for _, podMetric := range podMetrics {
		keys = append(keys, podMetric.Namespace+"/"+podMetric.Name)
	}
	return ownPodCache(t, keys...)
}

// fanOutSubscription is a live subscription on c1 whose cache is `cache`; a
// nil cache leaves it unpublished, as between addSubscription and GetOrCreate.
func fanOutSubscription(t *testing.T, manager *SubscriptionManager, id, resourceType, namespace string, cache *informer.ManagedInformer) *Subscription {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	sub := &Subscription{
		subscriptionID: id,
		clusterName:    "c1",
		resourceType:   resourceType,
		namespace:      namespace,
		ctx:            ctx,
		cancel:         cancel,
		stream:         &MockServerStream{ctx: ctx},
		eventChannel:   make(chan ResourceEvent, 16),
		stats:          &SubscriptionStats{},
	}
	if cache != nil {
		sub.ownCache.Store(cacheViewOf(cache))
	}
	manager.addSubscription(sub)
	return sub
}

func drainedObjects(sub *Subscription) []*unstructured.Unstructured {
	var objects []*unstructured.Unstructured
	for {
		select {
		case event := <-sub.eventChannel:
			if object, ok := event.Object.(*unstructured.Unstructured); ok {
				objects = append(objects, object)
			}
		default:
			return objects
		}
	}
}

func drainedNames(sub *Subscription) []string {
	var names []string
	for _, object := range drainedObjects(sub) {
		names = append(names, object.GetName())
	}
	return names
}

// requireFromOwnCache asserts sub received exactly the object under key, read
// from its own cache (the "own" label, not the ServiceAccount's object) and as
// a copy — never the shared indexer's object itself.
func requireFromOwnCache(t *testing.T, sub *Subscription, cache *informer.ManagedInformer, key string) {
	t.Helper()
	objects := drainedObjects(sub)
	require.Len(t, objects, 1)
	assert.Equal(t, "own", objects[0].GetLabels()[sourceLabel], "the object was not taken from the subscriber's own cache")
	cached, exists := cache.StoredObjectForTest(key)
	require.True(t, exists)
	assert.NotSame(t, cached, objects[0], "the shared cache object itself was sent, not a copy")
}

// U5: the stream's informer identity follows the impersonation decision —
// without a Server registry, every group of the token as the user (never
// the identity of whoever created a shared informer).
func TestSubscribe_KeyFollowsTheImpersonationDecision(t *testing.T) {
	cases := []struct {
		name          string
		impersonating bool
		ctx           context.Context
		want          informer.IdentityKind
	}{
		{"impersonated user without groups", true, identity.ContextWithIdentity(context.Background(), "nogroups@example.com", nil), informer.IdentityFull},
		{"impersonated user with groups", true, identity.ContextWithIdentity(context.Background(), "alice@example.com", []string{"dev"}), informer.IdentityFull},
		{"no identity (Desktop, CE)", true, context.Background(), informer.IdentityScout},
		{"user, but no entitled licence", false, identity.ContextWithIdentity(context.Background(), "alice@example.com", []string{"dev"}), informer.IdentityScout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, _ := newIdentityManager(t, tc.impersonating)
			sub, err := manager.Subscribe(SubscribeRequest{ClusterName: "c1", ResourceType: "pods", Namespace: "default"}, &MockServerStream{ctx: tc.ctx})
			require.NoError(t, err)
			// Unsubscribe only after the event loop registered its handler:
			// managedInformer is written on that goroutine without a lock, and
			// an immediate Unsubscribe races it (a pre-existing race,
			// unrelated to the key under test).
			require.Eventually(t, func() bool { return sub.GetStatus() == LIVE }, 5*time.Second, 10*time.Millisecond)
			t.Cleanup(func() { _ = manager.Unsubscribe(sub.GetSubscriptionID()) })
			current, _ := sub.identity.currentIdentity()
			assert.Equal(t, tc.want, current.Kind)
			assert.NotNil(t, sub.ownCache.Load(), "the subscription's own cache is published at Subscribe")
		})
	}
}

// An informer's refusal names the user its shared identity reads as, which
// the caller never heard of: the ERROR the caller gets says it through the
// access registry's grant source, in words about the caller's groups.
func TestSendErrorEvent_RefusalOfASharedIdentityReadsAsTheCallersGroups(t *testing.T) {
	sm := &SubscriptionManager{
		logger:          identityLogger(t),
		ctx:             context.Background(),
		lifecycleConfig: &config.LifecycleConfig{},
		accessRegistry:  access.NewGrantedRegistryForTesting(serverScopeBackend{}, nil, access.Config{}, nil),
	}
	stream := &mockStream{}
	subscription := &Subscription{
		subscriptionID: "sub-shared", clusterName: "c1", resourceType: "pods", namespace: "team-a",
		stream: stream, status: LIVE, ctx: context.Background(),
	}
	refusal := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "",
		fmt.Errorf("User %q cannot list resource \"pods\" in the namespace \"team-a\"", access.TestSharedUser))

	require.NoError(t, sm.sendErrorEvent(subscription, refusal))
	messages := stream.getMessages()
	require.Len(t, messages, 1)
	message := messages[0].(*pbv1.ResourceUpdate).GetErrorInfo().GetMessage()
	assert.NotContains(t, message, access.TestSharedUser)
	assert.Contains(t, message, "Your groups cannot list", "the refusal in words about the caller's groups")
}

// keyingOnlyCredential keys callers (CallerKey) but leaves every config as it
// is (ForCaller): an extension whose caller credential stopped acting between
// the stream's choice of identity and the informer's build.
type keyingOnlyCredential struct{}

func (keyingOnlyCredential) ForCaller(context.Context, *rest.Config) string { return "" }
func (keyingOnlyCredential) CallerKey(ctx context.Context) string {
	return testCallerCredential{}.CallerKey(ctx)
}

// An informer the cluster credential would not read as the chosen identity is
// refused: the stream fails retryably with the refusal's own words — not the
// pool's wrapping — and opens no informer.
func TestSubscribe_IdentityNotActedFailsTheStreamRetryably(t *testing.T) {
	cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1"}, "real")
	require.NoError(t, err)
	t.Cleanup(func() { _ = cm.Stop() })
	cm.SetCallerCredential(keyingOnlyCredential{})
	cm.SetAppConfig(&config.Config{})
	logger := identityLogger(t)
	pool := informer.NewInformerPool(nil, cm, logger)
	manager := NewSubscriptionManager(pool, nil, nil, nil, nil, logger)
	t.Cleanup(func() {
		_ = manager.Stop()
		_ = pool.Stop(2 * time.Second)
	})

	stream := &lockedStream{ctx: identity.ContextWithIdentity(context.Background(), "alice@example.com", []string{"dev"})}
	sub, err := manager.Subscribe(SubscribeRequest{ClusterName: "real", ResourceType: "pods", Namespace: "default"}, stream)
	require.NoError(t, err, "a retryable refusal is the stream's, not Subscribe's")
	t.Cleanup(func() { _ = manager.Unsubscribe(sub.GetSubscriptionID()) })
	require.Eventually(t, func() bool {
		return stream.find(func(update *pbv1.ResourceUpdate) bool {
			info := update.GetErrorInfo()
			return update.GetEventType() == pbv1.ResourceUpdate_ERROR && info.GetIsRetryable() &&
				info.GetMessage() == "cluster real cannot be read as you right now; retry later"
		})
	}, 5*time.Second, 10*time.Millisecond, "a retryable ERROR with the refusal's message")
	assert.Empty(t, pool.EntriesByIdentity(), "no informer was opened")
}

// On Server the informer is keyed by the caller's groups the
// bindings of the scope name — callers differing only in other groups share
// it; a caller a binding names gets an informer of their own.
func TestSubscribe_ServerKeysByRBACNamedGroups(t *testing.T) {
	subscribeAs := func(t *testing.T, manager *SubscriptionManager, user string, groups ...string) *informer.ManagedInformer {
		t.Helper()
		ctx := identity.ContextWithIdentity(context.Background(), user, groups)
		sub, err := manager.Subscribe(SubscribeRequest{ClusterName: "c1", ResourceType: "pods", Namespace: "default"}, &MockServerStream{ctx: ctx})
		require.NoError(t, err)
		require.Eventually(t, func() bool { return sub.GetStatus() == LIVE }, 5*time.Second, 10*time.Millisecond)
		t.Cleanup(func() { _ = manager.Unsubscribe(sub.GetSubscriptionID()) })
		source, ok := sub.boundSource().source.(*informer.ManagedInformer)
		require.True(t, ok)
		return source
	}
	newManager := func(t *testing.T, bindings map[string][]string) *SubscriptionManager {
		t.Helper()
		manager, _ := newIdentityManager(t, true)
		registry := access.NewGrantedRegistryForTesting(serverScopeBackend{}, bindings, access.Config{}, identityLogger(t))
		t.Cleanup(registry.Stop)
		manager.SetAccessRegistry(registry)
		return manager
	}

	manager := newManager(t, map[string][]string{"default": {"vorpilot:dev"}})
	alice := subscribeAs(t, manager, "alice@example.com", "dev", "mail-list")
	bob := subscribeAs(t, manager, "bob@example.com", "dev")
	assert.Same(t, alice, bob, "only dev is named in default: one informer")
	assert.Contains(t, alice.GetKey(), "/c:", "a shared identity's key")
	carol := subscribeAs(t, manager, "carol@example.com", "mail-list")
	assert.NotSame(t, alice, carol, "no named group: another set")

	personal := newManager(t, map[string][]string{"default": {"vorpilot:dev", "user:alice@example.com"}})
	aliceOwn := subscribeAs(t, personal, "alice@example.com", "dev")
	bobShared := subscribeAs(t, personal, "bob@example.com", "dev")
	assert.NotSame(t, aliceOwn, bobShared, "Alice's own binding never serves Bob")
	assert.Contains(t, aliceOwn.GetKey(), "/p:")
}

// U6: node metrics fan-out — the subscription whose own cache lacks the node
// gets nothing, even though a ServiceAccount (hash-less) informer holds it;
// the one whose cache holds it gets a copy of its own cache's object.
func TestFanOut_NodeMetricsOnlyToSubscriptionsWhoseCacheHoldsTheNode(t *testing.T) {
	manager, pool := newIdentityManager(t, true)
	syncedInformer(t, pool, "c1", "nodes", "", "") // the background ServiceAccount informer
	ownCache := syncedInformer(t, pool, "own", "nodes", "", "user-a")
	allowed := fanOutSubscription(t, manager, "allowed", "nodes", "", ownCache)
	allowed.usesNodeMetricsEnrichment = true
	refused := fanOutSubscription(t, manager, "refused", "nodes", "", syncedInformer(t, pool, "empty", "nodes", "", "user-b"))
	refused.usesNodeMetricsEnrichment = true

	manager.onNodeMetricsChanged("c1", []string{"n1"})

	requireFromOwnCache(t, allowed, ownCache, "n1")
	assert.Empty(t, drainedNames(refused), "a ServiceAccount-read node reached a subscription that may not see it")
}

// U6: a subscription listed before its own cache is published (Subscribe
// wires enrichers, then GetOrCreate) gets nothing — not the ServiceAccount's
// object.
func TestFanOut_NothingBeforeTheOwnCacheIsPublished(t *testing.T) {
	manager, pool := newIdentityManager(t, true)
	syncedInformer(t, pool, "c1", "nodes", "", "") // the background ServiceAccount informer
	pending := fanOutSubscription(t, manager, "pending", "nodes", "", nil)
	pending.usesNodeMetricsEnrichment = true

	manager.onNodeMetricsChanged("c1", []string{"n1"})

	assert.Empty(t, drainedNames(pending))
}

// U6: namespaces — the update comes from the subscriber's own cache (a
// deployment that tells users apart usually has no hash-less namespaces
// informer at all), never from a
// ServiceAccount informer that holds the namespace.
func TestFanOut_NamespaceMetricsFromTheSubscribersCache(t *testing.T) {
	manager, pool := newIdentityManager(t, true)
	syncedInformer(t, pool, "c1", "namespaces", "", "") // a ServiceAccount informer that holds ns1
	ownCache := syncedInformer(t, pool, "own", "namespaces", "", "user-a")
	allowed := fanOutSubscription(t, manager, "allowed", "namespaces", "", ownCache)
	allowed.usesNamespaceMetricsEnrichment = true
	refused := fanOutSubscription(t, manager, "refused", "namespaces", "", syncedInformer(t, pool, "empty", "namespaces", "", "user-b"))
	refused.usesNamespaceMetricsEnrichment = true

	manager.onNamespaceMetricsChanged("c1", []string{"ns1"})

	requireFromOwnCache(t, allowed, ownCache, "ns1")
	assert.Empty(t, drainedNames(refused))
}

// U6: workloads.
func TestFanOut_WorkloadMetricsOnlyFromTheSubscribersCache(t *testing.T) {
	manager, pool := newIdentityManager(t, true)
	syncedInformer(t, pool, "c1", "deployments", "default", "") // a ServiceAccount informer that holds d1
	ownCache := syncedInformer(t, pool, "own", "deployments", "default", "user-a")
	allowed := fanOutSubscription(t, manager, "allowed", "deployments", "default", ownCache)
	allowed.usesWorkloadMetricsEnrichment = true
	refused := fanOutSubscription(t, manager, "refused", "deployments", "default", syncedInformer(t, pool, "empty", "deployments", "default", "user-b"))
	refused.usesWorkloadMetricsEnrichment = true

	manager.onWorkloadMetricsChanged("c1", []WorkloadRef{{Kind: "Deployment", Namespace: "default", Name: "d1"}})

	requireFromOwnCache(t, allowed, ownCache, "default/d1")
	assert.Empty(t, drainedNames(refused))
}

// U6: endpoints → services.
func TestFanOut_EndpointChangeOnlyFromTheSubscribersCache(t *testing.T) {
	manager, pool := newIdentityManager(t, true)
	syncedInformer(t, pool, "c1", "services", "default", "") // a ServiceAccount informer that holds s1
	ownCache := syncedInformer(t, pool, "own", "services", "default", "user-a")
	allowed := fanOutSubscription(t, manager, "allowed", "services", "default", ownCache)
	allowed.usesEndpointEnrichment = true
	refused := fanOutSubscription(t, manager, "refused", "services", "default", syncedInformer(t, pool, "empty", "services", "default", "user-b"))
	refused.usesEndpointEnrichment = true

	manager.onEndpointChanged("c1", "default", "s1")

	requireFromOwnCache(t, allowed, ownCache, "default/s1")
	assert.Empty(t, drainedNames(refused))
}

// U6: METRICS_UPDATE of pods carries only pods the subscription's cache holds.
func TestMetricsPolled_OnlyPodsInTheSubscribersCache(t *testing.T) {
	manager, pool := newIdentityManager(t, true)
	sub := fanOutSubscription(t, manager, "pods", "pods", "", syncedInformer(t, pool, "c1", "pods", "", "user-a"))
	sub.metricsChangeDetector = NewMetricsChangeDetector(identityLogger(t))

	manager.handleMetricsPolled(sub, []*metricsv1beta1.PodMetrics{
		createTestPodMetricsForManager("default", "p1", 100, 64*1024*1024),
		createTestPodMetricsForManager("kube-system", "invisible", 100, 64*1024*1024),
	})

	stream := sub.stream.(*MockServerStream)
	require.Len(t, stream.sentMessages, 1)
	assert.Equal(t, []string{"default/p1"}, batchPodNames(stream.sentMessages[0]), "metrics of a pod outside the subscriber's cache were sent")
}

// U6: the same for the METRICS_UPDATE that follows a metrics-server
// restoration (that path used to filter by namespace only).
func TestMetricsRestored_OnlyPodsInTheSubscribersCache(t *testing.T) {
	sm := testSubscriptionManager()
	defer func() { _ = sm.Stop() }()
	stream := &mockStream{}
	subscription, stopCh := setupSubscriptionWithEventProcessor(sm, stream, nil, "")
	defer close(stopCh)
	subscription.ownCache.Store(ownPodCache(t, "default/p1"))

	sm.onMetricsRestoredForSubscription(subscription, []*metricsv1beta1.PodMetrics{
		createTestPodMetricsForManager("default", "p1", 100, 64*1024*1024),
		createTestPodMetricsForManager("kube-system", "invisible", 100, 64*1024*1024),
	})

	require.Eventually(t, func() bool { return len(stream.getMessages()) >= 2 }, 2*time.Second, 10*time.Millisecond,
		"METRICS_RESTORED and the METRICS_UPDATE batch expected")
	assert.Equal(t, []string{"default/p1"}, batchPodNames(stream.getMessages()[1]))
}

func batchPodNames(message any) []string {
	var names []string
	for _, entry := range message.(*pbv1.ResourceUpdate).BatchMetrics {
		names = append(names, entry.ResourceNamespace+"/"+entry.ResourceName)
	}
	return names
}
