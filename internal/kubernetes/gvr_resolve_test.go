// gvr_resolve_test.go covers resource-type resolution per routed owner:
// a remote cluster on a replica without the catalog cache resolves grouped
// types through this replica's snapshot, one with it answers from the cache,
// static types need no fetch, failures are typed, lookups never create a
// cache, and Stop/InvalidateRemoteDiscovery reach the resolvers. Both resource
// type formats are checked on snapshots and caches. The direct tiers are
// gvr_resolve_direct_test.go.
package kubernetes

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// newRemoteTestManager is a ClusterManager whose testRemoteClusterID routes to the
// remote owner, with its resolver on fetch.
func newRemoteTestManager(t *testing.T, fetch *fakeRemoteFetch) *ClusterManager {
	t.Helper()
	cm := createTestClusterManager(t, map[string]*Cluster{})
	cm.SetRemoteRestConfigProvider(&fakeRemoteRestConfigProvider{handled: true})
	cm.remoteDiscoveryResolver = newReplicaDiscoveryResolver(remoteDiscoveryKind, fetch.fetch,
		resolverTiming(time.Minute, time.Hour, time.Hour), cm.logger)
	t.Cleanup(cm.stopReplicaDiscovery)
	require.True(t, cm.IsRemoteCluster(testRemoteClusterID))
	return cm
}

func TestParseGVR_RemoteFollowerResolvesGroupedTypesThroughItsSnapshot(t *testing.T) {
	fetch := newFakeRemoteFetch()
	cm := newRemoteTestManager(t, fetch)

	gvr, err := cm.ParseGVRContext(context.Background(), testRemoteClusterID, "discovery.k8s.io.endpointslices")
	require.NoError(t, err)
	assert.Equal(t, schema.GroupVersionResource{Group: "discovery.k8s.io", Version: "v1", Resource: "endpointslices"}, gvr)

	gvr, err = cm.ParseGVR(testRemoteClusterID, "events.k8s.io.events")
	require.NoError(t, err)
	assert.Equal(t, "events.k8s.io", gvr.Group)
	gvr, err = cm.ParseGVR(testRemoteClusterID, "events")
	require.NoError(t, err)
	assert.Empty(t, gvr.Group, "a plain name keeps the core-wins preference")

	namespaced, err := cm.IsNamespacedContext(context.Background(), testRemoteClusterID, "discovery.k8s.io.endpointslices")
	require.NoError(t, err)
	assert.True(t, namespaced)
	namespaced, err = cm.IsNamespaced(testRemoteClusterID, "nodes")
	require.NoError(t, err)
	assert.False(t, namespaced)

	assert.Equal(t, 1, fetch.callCount(), "one fill serves every later lookup")
	_, ok := cm.LookupRemoteDiscoveryCache(testRemoteClusterID)
	assert.False(t, ok, "resolution never creates the catalog's cache")
	_, ok = cm.LookupDiscoveryCache(testRemoteClusterID)
	assert.False(t, ok, "nor a direct one")
}

func TestParseGVR_RemoteWithTheInstalledCacheAnswersFromIt(t *testing.T) {
	fetch := newFakeRemoteFetch()
	cm := newRemoteTestManager(t, fetch)
	cm.InstallRemoteDiscovery(testRemoteClusterID, remoteTestSnapshot("widgets"))

	gvr, err := cm.ParseGVR(testRemoteClusterID, "example.com.widgets")
	require.NoError(t, err)
	assert.Equal(t, "example.com", gvr.Group)
	namespaced, err := cm.IsNamespaced(testRemoteClusterID, "widgets")
	require.NoError(t, err)
	assert.False(t, namespaced)
	assert.Zero(t, fetch.callCount(), "a filled catalog cache needs no replica snapshot")
	assert.False(t, cm.remoteDiscoveryResolver.hasEntry(testRemoteClusterID))
}

func TestParseGVR_RemoteStaticTypeNeedsNoFetch(t *testing.T) {
	fetch := newFakeRemoteFetch()
	cm := newRemoteTestManager(t, fetch)

	gvr, err := cm.ParseGVR(testRemoteClusterID, "apps.deployments")
	require.NoError(t, err)
	assert.Equal(t, "apps", gvr.Group)
	namespaced, err := cm.IsNamespacedContext(context.Background(), testRemoteClusterID, "pods")
	require.NoError(t, err)
	assert.True(t, namespaced)
	namespaced, err = cm.IsNamespaced(testRemoteClusterID, "nodes")
	require.NoError(t, err)
	assert.False(t, namespaced)
	assert.Zero(t, fetch.callCount(), "the first watch of a static type never waits for discovery")
}

func TestParseGVR_RemotePartialDiscoveryIsUnavailableForItsFailedGroups(t *testing.T) {
	fetch := newFakeRemoteFetch()
	fetch.failed = []string{"metrics.k8s.io"}
	cm := newRemoteTestManager(t, fetch)

	_, err := cm.ParseGVR(testRemoteClusterID, "discovery.k8s.io.endpointslices")
	require.NoError(t, err, "a partial answer still serves the groups it has")
	_, err = cm.ParseGVR(testRemoteClusterID, "metrics.k8s.io.pods")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable, "a type of a failed group is not known to be absent")
	require.NotErrorIs(t, err, ErrResourceTypeNotFound)
	_, err = cm.ParseGVR(testRemoteClusterID, "example.com.gadgets")
	require.ErrorIs(t, err, ErrResourceTypeNotFound, "a group that answered covers its misses")
	_, err = cm.ParseGVR(testRemoteClusterID, "gadgets")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable, "a plain name's group is unknown")
	assert.Equal(t, 1, fetch.callCount())
}

func TestParseGVR_RemoteTypedFailures(t *testing.T) {
	fetch := newFakeRemoteFetch()
	cm := newRemoteTestManager(t, fetch)

	_, err := cm.ParseGVR(testRemoteClusterID, "example.com.widgets")
	require.ErrorIs(t, err, ErrResourceTypeNotFound)
	_, err = cm.IsNamespaced(testRemoteClusterID, "widgets")
	require.ErrorIs(t, err, ErrResourceTypeNotFound)
	assert.Equal(t, 1, fetch.callCount(), "an unknown type within the interval does not refetch")

	cause := errors.New("tunnel dial timeout")
	fetch.set(func(f *fakeRemoteFetch) { f.err = cause })
	cm.InvalidateRemoteDiscovery(testRemoteClusterID)
	_, err = cm.ParseGVR(testRemoteClusterID, "discovery.k8s.io.endpointslices")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable)
	require.ErrorIs(t, err, cause)
	assert.NotErrorIs(t, err, ErrResourceTypeNotFound, "an unanswered discovery is not an unknown type")
	assert.Equal(t, 2, fetch.callCount(), "invalidation makes the next lookup fetch again")
}

func TestParseGVR_RemoteWaitIsBoundedByTheCallersContext(t *testing.T) {
	fetch := newFakeRemoteFetch()
	fetch.gate = make(chan struct{})
	cm := newRemoteTestManager(t, fetch)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := cm.ParseGVRContext(ctx, testRemoteClusterID, "discovery.k8s.io.endpointslices")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	close(fetch.gate)
}

func TestClusterManagerStop_StopsReplicaDiscovery(t *testing.T) {
	fetch := newFakeRemoteFetch()
	cm := newRemoteTestManager(t, fetch)
	_, err := cm.ParseGVR(testRemoteClusterID, "discovery.k8s.io.endpointslices")
	require.NoError(t, err)
	direct := cm.directDiscovery()
	require.NotNil(t, direct)

	require.NoError(t, cm.Stop())
	_, err = cm.ParseGVR(testRemoteClusterID, "discovery.k8s.io.endpointslices")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable, "a stopped manager serves no replica snapshot")
	assert.Same(t, cm.remoteDiscoveryResolver, cm.remoteDiscovery(), "Stop never rebuilds the resolver")
	assert.Same(t, direct, cm.directDiscovery())
	direct.mu.Lock()
	assert.True(t, direct.stopped, "Stop stops the direct resolver too")
	direct.mu.Unlock()

	never := createTestClusterManager(t, map[string]*Cluster{})
	require.NoError(t, never.Stop())
	assert.Nil(t, never.remoteDiscovery(), "a manager stopped before first use builds none")
	assert.Nil(t, never.directDiscovery())
}

func TestConfigureRemoteDiscovery_BeforeFirstUseOnly(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{})
	configured := cm.managerConfig.RemoteDiscoveryMaxAge
	timing := RemoteDiscoveryTiming{MissRefreshInterval: 7 * time.Second, MaxAge: 8 * time.Minute, IdleTTL: 9 * time.Minute}

	require.Error(t, cm.ConfigureRemoteDiscovery(RemoteDiscoveryTiming{MissRefreshInterval: time.Second, MaxAge: time.Second}),
		"a zero value is refused")
	require.NoError(t, cm.ConfigureRemoteDiscovery(timing))
	resolver := cm.remoteDiscovery()
	require.NotNil(t, resolver)
	assert.Equal(t, timing, RemoteDiscoveryTiming{MissRefreshInterval: resolver.missRefresh, MaxAge: resolver.maxAge, IdleTTL: resolver.idleTTL})
	assert.Equal(t, configured, cm.managerConfig.RemoteDiscoveryMaxAge, "the manager config is not touched")
	require.Error(t, cm.ConfigureRemoteDiscovery(timing), "refused once the resolver runs")

	stopped := createTestClusterManager(t, map[string]*Cluster{})
	require.NoError(t, stopped.Stop())
	require.Error(t, stopped.ConfigureRemoteDiscovery(timing), "refused after Stop")
}

func TestParseGVR_UnknownDirectClusterLeavesNoCache(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{})
	cm.managerConfig.DiscoveryTimeout = time.Second

	_, err := cm.ParseGVR("ghost", "example.com.widgets")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable)
	_, err = cm.IsNamespaced("ghost", "example.com.widgets")
	require.ErrorIs(t, err, ErrDiscoveryUnavailable)
	namespaced, err := cm.IsNamespaced("ghost", "pods")
	require.NoError(t, err, "the static tier answers the scope of a fallback type")
	assert.True(t, namespaced)
	_, ok := cm.LookupDiscoveryCache("ghost")
	assert.False(t, ok, "a lookup for an unknown cluster leaves no cache and notifier behind")
	assert.False(t, cm.directDiscovery().hasEntry("ghost"), "nor a resolver entry: an absent context is never fetched")

	gvr, err := cm.ParseGVR("ghost", "pods")
	require.NoError(t, err, "the static tier needs no cluster")
	assert.Equal(t, "pods", gvr.Resource)
}

func TestDiscoverySnapshotAndCache_ResolveBothTypeFormats(t *testing.T) {
	snapshot := remoteTestSnapshot("widgets")
	cache := NewDiscoveryCache(testRemoteClusterID, testDiscoveryLogger)
	cache.ApplySnapshot(remoteTestSnapshot("widgets"))

	for _, tt := range []struct {
		resourceType string
		group        string
		namespaced   bool
	}{
		{"pods", "", true},
		{"nodes", "", false},
		{"events", "", true},
		{"events.k8s.io.events", "events.k8s.io", true},
		{"discovery.k8s.io.endpointslices", "discovery.k8s.io", true},
		{"endpointslices", "discovery.k8s.io", true},
		{"example.com.widgets", "example.com", false},
		{"widgets", "example.com", false},
	} {
		t.Run(tt.resourceType, func(t *testing.T) {
			gvr, ok := snapshot.LookupGVR(tt.resourceType)
			require.True(t, ok)
			assert.Equal(t, tt.group, gvr.Group)
			namespaced, ok := snapshot.LookupNamespaced(tt.resourceType)
			require.True(t, ok)
			assert.Equal(t, tt.namespaced, namespaced)

			cached, err := cache.ParseGVR(tt.resourceType)
			require.NoError(t, err)
			assert.Equal(t, gvr, cached)
			cachedScope, err := cache.IsNamespaced(tt.resourceType)
			require.NoError(t, err)
			assert.Equal(t, tt.namespaced, cachedScope)
		})
	}
	_, ok := snapshot.LookupGVR("apps.widgets")
	assert.False(t, ok)
	_, err := cache.IsNamespaced("example.com.gadgets")
	assert.Error(t, err)
}
