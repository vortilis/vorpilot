// cluster_client_discovery_test.go covers the populator-side discovery seam of
// ClusterManager: the lookup that never creates a cache, detached
// fetch, remote install and direct/remote ownership under a colliding key.
package kubernetes

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLookupDiscoveryCache_NeverCreates(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{})

	cache, ok := cm.LookupDiscoveryCache("remote-absent")
	assert.False(t, ok)
	assert.Nil(t, cache)
	_, ok = cm.LookupDiscoveryCache("remote-absent")
	assert.False(t, ok, "a lookup must not leave a cache behind")

	created := cm.GetOrCreateDiscoveryCache("remote-absent")
	require.NotNil(t, created, "data-plane contract: GetOrCreateDiscoveryCache is never nil")
	found, ok := cm.LookupDiscoveryCache("remote-absent")
	assert.True(t, ok)
	assert.Same(t, created, found)
}

func TestFetchDiscoverySnapshot_DoesNotTouchAnyCache(t *testing.T) {
	logger := createTestLogger(t)
	snapshot, err := FetchDiscoverySnapshot("remote-1", createMockDiscoveryClient(), logger)
	require.NoError(t, err)
	assert.Equal(t, 3, snapshot.ResourceCount())

	_, err = FetchDiscoverySnapshot("remote-1", &mockDiscoveryClient{partialError: errors.New("down")}, logger)
	assert.Error(t, err, "no data at all is an error")

	partial, err := FetchDiscoverySnapshot("remote-1", &mockDiscoveryClient{
		resources:    createMockDiscoveryClient().resources,
		partialError: errors.New("metrics.k8s.io unavailable"),
	}, logger)
	require.NoError(t, err, "a partial failure with data is accepted")
	assert.Equal(t, 3, partial.ResourceCount())
}

func TestInstallRemoteDiscovery_CreatesFillsAndNotifies(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{})
	cm.managerConfig.DiscoveryDebounceInterval = time.Millisecond

	snapshot, err := FetchDiscoverySnapshot("remote-1", createMockDiscoveryClient(), cm.logger)
	require.NoError(t, err)
	cache := cm.InstallRemoteDiscovery("remote-1", snapshot)
	require.NotNil(t, cache)
	found, ok := cm.LookupRemoteDiscoveryCache("remote-1")
	require.True(t, ok)
	assert.Same(t, cache, found)
	assert.Equal(t, 3, cache.ResourceCount())
	require.NotNil(t, cache.GetNotifier())

	updates := cache.GetNotifier().Subscribe("sub")
	require.NotNil(t, updates)
	second, err := FetchDiscoverySnapshot("remote-1", createMockDiscoveryClientWithResources([]string{"pods"}), cm.logger)
	require.NoError(t, err)
	assert.Same(t, cache, cm.InstallRemoteDiscovery("remote-1", second), "an install reuses the existing remote cache")
	select {
	case <-updates:
	case <-time.After(2 * time.Second):
		t.Fatal("install did not notify the subscribers of the cache")
	}
	assert.Equal(t, 1, cache.ResourceCount())

	cm.RemoveRemoteDiscoveryCache("remote-1")
	_, ok = cm.LookupRemoteDiscoveryCache("remote-1")
	assert.False(t, ok)
}

func TestInstallRemoteDiscovery_RestoresMissingNotifier(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{})
	cache := cm.getOrCreateDiscoveryCache("remote-1", true)
	cache.SetNotifier(nil)
	snapshot, err := FetchDiscoverySnapshot("remote-1", createMockDiscoveryClient(), cm.logger)
	require.NoError(t, err)
	cm.InstallRemoteDiscovery("remote-1", snapshot)
	assert.NotNil(t, cache.GetNotifier())
}

func TestDiscoveryCache_CollidingDirectAndRemoteOwners(t *testing.T) {
	const key = "remote-collision"
	cm := createTestClusterManager(t, map[string]*Cluster{})
	cm.SetRemoteRestConfigProvider(&fakeRemoteRestConfigProvider{handled: true})
	remoteSnapshot, err := FetchDiscoverySnapshot(key,
		createMockDiscoveryClientWithResources([]string{"remotewidgets"}), cm.logger)
	require.NoError(t, err)
	remote := cm.InstallRemoteDiscovery(key, remoteSnapshot)
	direct := cm.GetOrCreateDiscoveryCache(key)
	require.NotSame(t, remote, direct)
	require.NoError(t, direct.UpdateFromCluster(createMockDiscoveryClientWithResources([]string{"directwidgets"})))

	// With no direct kubeconfig context, the data plane uses remote discovery.
	assert.True(t, cm.IsRemoteCluster(key))
	_, err = cm.ParseGVR(key, "remotewidgets")
	require.NoError(t, err)

	cm.clustersMutex.Lock()
	cm.clusters[key] = &Cluster{}
	cm.clustersMutex.Unlock()
	assert.False(t, cm.IsRemoteCluster(key))
	_, err = cm.ParseGVR(key, "directwidgets")
	require.NoError(t, err)
	assert.Equal(t, "directwidgets", direct.GetSnapshot()[0].Name)
	assert.Equal(t, "remotewidgets", remote.GetSnapshot()[0].Name)

	// Removing the remote owner never stops or removes the direct cache.
	directUpdates := direct.GetNotifier().Subscribe("direct-stream")
	require.NotNil(t, directUpdates)
	cm.RemoveRemoteDiscoveryCache(key)
	assert.Same(t, direct, cm.GetOrCreateDiscoveryCache(key))
	assert.Equal(t, "directwidgets", direct.GetSnapshot()[0].Name)
	select {
	case _, ok := <-directUpdates:
		assert.True(t, ok, "remote removal must not close direct stream")
	default:
	}
	direct.GetNotifier().Unsubscribe("direct-stream")
	_, ok := cm.LookupRemoteDiscoveryCache(key)
	assert.False(t, ok)

	cm.clustersMutex.Lock()
	delete(cm.clusters, key)
	cm.clustersMutex.Unlock()
	newRemote := cm.InstallRemoteDiscovery(key, remoteSnapshot)
	assert.NotSame(t, remote, newRemote)
	assert.True(t, cm.IsRemoteCluster(key))
	_, err = cm.ParseGVR(key, "remotewidgets")
	require.NoError(t, err)
	cm.RemoveDiscoveryCache(key)
	found, ok := cm.LookupRemoteDiscoveryCache(key)
	require.True(t, ok)
	assert.Same(t, newRemote, found, "removing the direct owner must not affect remote discovery")
}

func TestNewDiscoveryClient_UnknownClusterFailsWithoutCreatingACache(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{})
	cm.managerConfig.DiscoveryTimeout = time.Second

	client, err := cm.NewDiscoveryClient(context.Background(), "remote-unknown")
	require.Error(t, err)
	assert.Nil(t, client)
	_, ok := cm.LookupRemoteDiscoveryCache("remote-unknown")
	assert.False(t, ok, "a failed build must not create a cache")

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = cm.NewDiscoveryClient(cancelled, "remote-unknown")
	assert.Error(t, err)
}
