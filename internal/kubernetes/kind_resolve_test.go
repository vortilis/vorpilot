// kind_resolve_test.go covers ResolveKindContext: a manifest's Kind
// resolves to its plural within its group — a CRD reusing a built-in Kind stays
// in its own group, an irregular plural comes from discovery, never a guess —
// through the same tiers as ParseGVRContext (direct: validated cache, static,
// the absent answer; remote: cache, snapshot, static, fill; the direct snapshot
// is gvr_resolve_direct_test.go), with the visibility gate keeping a refused
// caller on the static tier and misses classified by the Kind's group.
package kubernetes

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/kubernetes/resources"
)

// kindTestLists: a core Service, Knative's Service in its own group (same Kind,
// same plural) and a CRD with an irregular plural.
func kindTestLists() []*metav1.APIResourceList {
	return []*metav1.APIResourceList{
		{GroupVersion: "v1", APIResources: []metav1.APIResource{
			{Name: "services", Kind: "Service", Namespaced: true},
			{Name: "pods", Kind: "Pod", Namespaced: true},
		}},
		{GroupVersion: "serving.knative.dev/v1", APIResources: []metav1.APIResource{
			{Name: "services", Kind: "Service", Namespaced: true},
		}},
		{GroupVersion: "zoo.example.com/v1", APIResources: []metav1.APIResource{
			{Name: "mice", Kind: "Mouse", Namespaced: true},
		}},
	}
}

func kindTestSnapshot(t *testing.T) *DiscoverySnapshot {
	t.Helper()
	snapshot, err := FetchDiscoverySnapshot("kinds", &mockDiscoveryClient{resources: kindTestLists()}, testDiscoveryLogger)
	require.NoError(t, err)
	return snapshot
}

func TestLookupKind_MatchesTheKindWithinItsGroup(t *testing.T) {
	snapshot := kindTestSnapshot(t)
	cache := NewDiscoveryCache("kinds", testDiscoveryLogger)
	cache.ApplySnapshot(kindTestSnapshot(t))

	for _, tt := range []struct {
		group, kind, want string
		found             bool
	}{
		{"", "Service", "services", true},
		{"serving.knative.dev", "Service", "services", true},
		{"zoo.example.com", "Mouse", "mice", true},
		{"zoo.example.com", "Service", "", false},
		{"", "Mouse", "", false},
	} {
		got, ok := snapshot.LookupKind(tt.group, tt.kind)
		assert.Equal(t, tt.found, ok, "%s/%s snapshot", tt.group, tt.kind)
		assert.Equal(t, tt.want, got, "%s/%s snapshot", tt.group, tt.kind)
		got, ok = cache.LookupKind(tt.group, tt.kind)
		assert.Equal(t, tt.found, ok, "%s/%s cache", tt.group, tt.kind)
		assert.Equal(t, tt.want, got, "%s/%s cache", tt.group, tt.kind)
	}
}

func TestFallbackResourceForKind_KeyedByGroup(t *testing.T) {
	got, ok := resources.FallbackResourceForKind("apps", "Deployment")
	require.True(t, ok)
	assert.Equal(t, "deployments", got)
	got, ok = resources.FallbackResourceForKind("networking.k8s.io", "Ingress")
	require.True(t, ok)
	assert.Equal(t, "ingresses", got)
	_, ok = resources.FallbackResourceForKind("example.com", "Deployment")
	assert.False(t, ok, "a built-in Kind in another group is not the built-in")
	_, ok = resources.FallbackResourceForKind("", "Deployment")
	assert.False(t, ok, "nor in core")
}

func TestResolveKind_DirectCacheStaticAndAbsent(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{})
	cm.managerConfig.DiscoveryTimeout = time.Second
	cache := cm.GetOrCreateDiscoveryCache("prod")
	cache.ApplySnapshot(kindTestSnapshot(t))
	cache.markValidated(time.Now())
	ctx := context.Background()

	got, err := cm.ResolveKindContext(ctx, "prod", "zoo.example.com", "Mouse")
	require.NoError(t, err)
	assert.Equal(t, "mice", got, "the irregular plural comes from discovery")

	got, err = cm.ResolveKindContext(ctx, "prod", "serving.knative.dev", "Service")
	require.NoError(t, err)
	assert.Equal(t, "services", got)

	got, err = cm.ResolveKindContext(ctx, "ghost", "apps", "Deployment")
	require.NoError(t, err, "the static tier needs no cluster")
	assert.Equal(t, "deployments", got)

	_, err = cm.ResolveKindContext(ctx, "ghost", "zoo.example.com", "Mouse")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable, "no tier holds it and there is no cluster to fetch")
	require.ErrorIs(t, err, ErrClusterContextNotFound)
	_, ok := cm.LookupDiscoveryCache("ghost")
	assert.False(t, ok, "a miss for an unknown cluster leaves no cache behind")
}

func TestResolveKind_RemoteTiers(t *testing.T) {
	fetch := newFakeRemoteFetch()
	fetch.extra = []string{"widgets"}
	cm := newRemoteTestManager(t, fetch)
	ctx := context.Background()

	got, err := cm.ResolveKindContext(ctx, testRemoteClusterID, "apps", "Deployment")
	require.NoError(t, err)
	assert.Equal(t, "deployments", got)
	assert.Zero(t, fetch.callCount(), "a static Kind needs no fetch")

	got, err = cm.ResolveKindContext(ctx, testRemoteClusterID, "example.com", capitalize("widgets"))
	require.NoError(t, err)
	assert.Equal(t, "widgets", got)
	got, err = cm.ResolveKindContext(ctx, testRemoteClusterID, "events.k8s.io", "Event")
	require.NoError(t, err)
	assert.Equal(t, "events", got)
	assert.Equal(t, 1, fetch.callCount(), "one fill serves later lookups")

	_, err = cm.ResolveKindContext(ctx, testRemoteClusterID, "example.com", "Gadget")
	require.ErrorIs(t, err, ErrResourceTypeNotFound)
}

func TestResolveKind_RemotePartialDiscoveryJudgedByTheKindsGroup(t *testing.T) {
	fetch := newFakeRemoteFetch()
	fetch.failed = []string{"metrics.k8s.io"}
	cm := newRemoteTestManager(t, fetch)
	ctx := context.Background()

	_, err := cm.ResolveKindContext(ctx, testRemoteClusterID, "metrics.k8s.io", "PodMetrics")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable, "a Kind of a failed group is not known to be absent")
	require.NotErrorIs(t, err, ErrResourceTypeNotFound)
	_, err = cm.ResolveKindContext(ctx, testRemoteClusterID, "example.com", "Gadget")
	require.ErrorIs(t, err, ErrResourceTypeNotFound, "a group that answered covers its misses")
	_, err = cm.ResolveKindContext(ctx, testRemoteClusterID, "", "Gadget")
	require.ErrorIs(t, err, ErrResourceTypeNotFound, "core answered: its group is known, unlike a plain resource name")
}

func TestResolveKind_HiddenClusterGetsTheStaticTierOnly(t *testing.T) {
	server, hits := countingDiscoveryServer(t)
	cm := newGateTestManager(t, server.URL, "prod")
	cm.GetOrCreateDiscoveryCache("prod").ApplySnapshot(kindTestSnapshot(t))
	cm.SetAccessGate(newFakeAccessGate(map[string]clusteraccess.Outcome{"prod": clusteraccess.OutcomeInvisible}))
	before := hits.Load()

	_, err := cm.ResolveKindContext(userCtx(), "prod", "zoo.example.com", "Mouse")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable, "the cached Kind of a hidden cluster is not served")
	assert.Equal(t, before, hits.Load(), "a refused caller never reaches discovery")

	got, err := cm.ResolveKindContext(userCtx(), "prod", "", "Pod")
	require.NoError(t, err, "the static tier still answers")
	assert.Equal(t, "pods", got)

	got, err = cm.ResolveKindContext(adminCtx(), "prod", "zoo.example.com", "Mouse")
	require.NoError(t, err)
	assert.Equal(t, "mice", got)
}

func TestResolveKind_WaitIsBoundedByTheCallersContext(t *testing.T) {
	fetch := newFakeRemoteFetch()
	fetch.gate = make(chan struct{})
	cm := newRemoteTestManager(t, fetch)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := cm.ResolveKindContext(ctx, testRemoteClusterID, "example.com", "Gadget")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	close(fetch.gate)
}
