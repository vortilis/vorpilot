package kubernetes

import (
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// mockDiscoveryClient implements ServerPreferredResourcesInterface for tests
type mockDiscoveryClient struct {
	resources    []*metav1.APIResourceList
	partialError error
}

func (m *mockDiscoveryClient) ServerPreferredResources() ([]*metav1.APIResourceList, error) {
	if m.partialError != nil && m.resources != nil {
		return m.resources, m.partialError
	}
	if m.partialError != nil {
		return nil, m.partialError
	}
	return m.resources, nil
}

// Test helpers

func createMockDiscoveryClient() *mockDiscoveryClient {
	return &mockDiscoveryClient{
		resources: []*metav1.APIResourceList{
			{
				GroupVersion: "v1",
				APIResources: []metav1.APIResource{
					{Name: "pods", Kind: "Pod", Namespaced: true, Verbs: []string{"get", "list", "watch"}},
					{Name: "services", Kind: "Service", Namespaced: true, Verbs: []string{"get", "list", "watch"}},
				},
			},
			{
				GroupVersion: "apps/v1",
				APIResources: []metav1.APIResource{
					{Name: "deployments", Kind: "Deployment", Namespaced: true, Verbs: []string{"get", "list", "watch", "create", "update", "delete"}},
				},
			},
		},
	}
}

func createMockDiscoveryClientWithResources(resourceNames []string) *mockDiscoveryClient {
	resources := make([]metav1.APIResource, 0, len(resourceNames))
	for _, name := range resourceNames {
		resources = append(resources, metav1.APIResource{
			Name:       name,
			Kind:       capitalize(name),
			Namespaced: true,
			Verbs:      []string{"get", "list"},
		})
	}

	return &mockDiscoveryClient{
		resources: []*metav1.APIResourceList{
			{
				GroupVersion: "v1",
				APIResources: resources,
			},
		},
	}
}

func capitalize(s string) string {
	if len(s) == 0 {
		return s
	}
	return string(s[0]-32) + s[1:]
}

func setupCacheWithMockData(t *testing.T) *DiscoveryCache {
	t.Helper()

	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	cache := NewDiscoveryCache("test-cluster", logger)

	mockClient := createMockDiscoveryClient()
	err = cache.UpdateFromCluster(mockClient)
	require.NoError(t, err)

	return cache
}

// Tests

func TestNewDiscoveryCache(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	cache := NewDiscoveryCache("test-cluster", logger)

	assert.NotNil(t, cache)
	assert.Equal(t, "test-cluster", cache.clusterID)
	assert.NotNil(t, cache.resourceTypeToGVR)
	assert.NotNil(t, cache.apiResources)
	assert.True(t, cache.IsEmpty())
	assert.Equal(t, 0, cache.ResourceCount())
}

func TestDiscoveryCache_UpdateFromCluster(t *testing.T) {
	// Mock Discovery API response
	mockDiscoveryClient := &mockDiscoveryClient{
		resources: []*metav1.APIResourceList{
			{
				GroupVersion: "v1",
				APIResources: []metav1.APIResource{
					{Name: "pods", Kind: "Pod", Namespaced: true, Verbs: []string{"get", "list"}},
					{Name: "services", Kind: "Service", Namespaced: true, Verbs: []string{"get", "list"}},
				},
			},
			{
				GroupVersion: "apps/v1",
				APIResources: []metav1.APIResource{
					{Name: "deployments", Kind: "Deployment", Namespaced: true, Verbs: []string{"get", "list"}},
				},
			},
		},
	}

	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	cache := NewDiscoveryCache("test-cluster", logger)

	err = cache.UpdateFromCluster(mockDiscoveryClient)
	require.NoError(t, err)

	// Verify resource count
	assert.Equal(t, 3, cache.ResourceCount())
	assert.False(t, cache.IsEmpty())

	// Verify map
	gvr, err := cache.ParseGVR("pods")
	require.NoError(t, err)
	assert.Equal(t, "", gvr.Group)
	assert.Equal(t, "v1", gvr.Version)
	assert.Equal(t, "pods", gvr.Resource)

	// Verify snapshot
	snapshot := cache.GetSnapshot()
	assert.Equal(t, 3, len(snapshot))
}

func TestDiscoveryCache_ParseGVR(t *testing.T) {
	tests := []struct {
		name         string
		resourceType string
		expectError  bool
	}{
		{"pods found", "pods", false},
		{"deployments found", "deployments", false},
		{"nonexistent not found", "nonexistent", true},
		{"empty string not found", "", true},
	}

	// Set up the cache with mock data
	cache := setupCacheWithMockData(t)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := cache.ParseGVR(tt.resourceType)
			if tt.expectError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestDiscoveryCache_GetSnapshot(t *testing.T) {
	cache := setupCacheWithMockData(t)

	snapshot := cache.GetSnapshot()
	assert.NotNil(t, snapshot)
	assert.Greater(t, len(snapshot), 0)

	// Verify the deep copy (a mutation does not affect the cache)
	originalLen := len(snapshot)
	snapshot[0].Name = "mutated"
	snapshot2 := cache.GetSnapshot()
	assert.Equal(t, originalLen, len(snapshot2))
	assert.NotEqual(t, "mutated", snapshot2[0].Name)
}

func TestDiscoveryCache_ThreadSafety(t *testing.T) {
	cache := setupCacheWithMockData(t)

	var wg sync.WaitGroup
	numReaders := 10
	numWriters := 2

	// Concurrent readers (ParseGVR, GetSnapshot)
	for i := 0; i < numReaders; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_, _ = cache.ParseGVR("pods")
				cache.GetSnapshot()
				cache.ResourceCount()
			}
		}()
	}

	// Concurrent writers (UpdateFromCluster)
	for i := 0; i < numWriters; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			mockClient := createMockDiscoveryClient()
			for j := 0; j < 10; j++ {
				_ = cache.UpdateFromCluster(mockClient)
			}
		}()
	}

	wg.Wait()
	// No panics = success
}

func TestDiscoveryCache_PartialFailure(t *testing.T) {
	// Mock Discovery API with a partial failure
	mockClient := &mockDiscoveryClient{
		resources: []*metav1.APIResourceList{
			{GroupVersion: "v1", APIResources: []metav1.APIResource{{Name: "pods", Kind: "Pod", Namespaced: true, Verbs: []string{"get", "list"}}}},
		},
		partialError: errors.New("some API groups unavailable"),
	}

	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	cache := NewDiscoveryCache("test-cluster", logger)
	err = cache.UpdateFromCluster(mockClient)

	// Should continue with partial data
	assert.NoError(t, err)
	assert.Equal(t, 1, cache.ResourceCount())
}

func TestDiscoveryCache_AtomicUpdate(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	cache := NewDiscoveryCache("test-cluster", logger)

	// First update
	mockClient1 := createMockDiscoveryClientWithResources([]string{"pods", "services"})
	err = cache.UpdateFromCluster(mockClient1)
	require.NoError(t, err)

	assert.Equal(t, 2, cache.ResourceCount())
	snapshot1 := cache.GetSnapshot()
	assert.Equal(t, 2, len(snapshot1))

	// Second update (different resources)
	mockClient2 := createMockDiscoveryClientWithResources([]string{"pods", "deployments", "jobs"})
	err = cache.UpdateFromCluster(mockClient2)
	require.NoError(t, err)

	// Verify the atomic update (the map and the list are updated together)
	assert.Equal(t, 3, cache.ResourceCount())
	snapshot2 := cache.GetSnapshot()
	assert.Equal(t, 3, len(snapshot2))

	// Verify new resources
	_, err = cache.ParseGVR("deployments")
	assert.NoError(t, err)
}

// TestDiscoveryCache_ParseGVR_ExtendedFormat tests extended format support
// for explicit group.resource specification (e.g., "events.k8s.io.events")
func TestDiscoveryCache_ParseGVR_ExtendedFormat(t *testing.T) {
	// Mock Discovery API with collision: events in core and events.k8s.io
	mockClient := &mockDiscoveryClient{
		resources: []*metav1.APIResourceList{
			{
				GroupVersion: "v1",
				APIResources: []metav1.APIResource{
					{Name: "pods", Kind: "Pod", Namespaced: true, Verbs: []string{"get", "list"}},
					{Name: "events", Kind: "Event", Namespaced: true, Verbs: []string{"get", "list"}},
				},
			},
			{
				GroupVersion: "events.k8s.io/v1",
				APIResources: []metav1.APIResource{
					{Name: "events", Kind: "Event", Namespaced: true, Verbs: []string{"get", "list"}},
				},
			},
			{
				GroupVersion: "apps/v1",
				APIResources: []metav1.APIResource{
					{Name: "deployments", Kind: "Deployment", Namespaced: true, Verbs: []string{"get", "list"}},
				},
			},
		},
	}

	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	cache := NewDiscoveryCache("test-cluster", logger)
	err = cache.UpdateFromCluster(mockClient)
	require.NoError(t, err)

	tests := []struct {
		name          string
		resourceType  string
		expectGroup   string
		expectVersion string
		expectError   bool
	}{
		{
			name:          "simple format - pods",
			resourceType:  "pods",
			expectGroup:   "",
			expectVersion: "v1",
			expectError:   false,
		},
		{
			name:          "simple format - events (core wins)",
			resourceType:  "events",
			expectGroup:   "",
			expectVersion: "v1",
			expectError:   false,
		},
		{
			name:          "extended format - events.k8s.io.events",
			resourceType:  "events.k8s.io.events",
			expectGroup:   "events.k8s.io",
			expectVersion: "v1",
			expectError:   false,
		},
		{
			name:          "extended format - apps.deployments",
			resourceType:  "apps.deployments",
			expectGroup:   "apps",
			expectVersion: "v1",
			expectError:   false,
		},
		{
			name:         "extended format - unknown group",
			resourceType: "unknown.group.resources",
			expectError:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gvr, err := cache.ParseGVR(tt.resourceType)
			if tt.expectError {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.expectGroup, gvr.Group)
				assert.Equal(t, tt.expectVersion, gvr.Version)
			}
		})
	}
}

// TestDiscoveryCache_GroupResourceKey tests buildGroupResourceKey helper
func TestDiscoveryCache_GroupResourceKey(t *testing.T) {
	tests := []struct {
		group    string
		resource string
		expected string
	}{
		{"", "pods", "pods"},
		{"apps", "deployments", "apps.deployments"},
		{"events.k8s.io", "events", "events.k8s.io.events"},
		{"networking.k8s.io", "ingresses", "networking.k8s.io.ingresses"},
	}

	for _, tt := range tests {
		t.Run(tt.expected, func(t *testing.T) {
			result := buildGroupResourceKey(tt.group, tt.resource)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestClusterManager_GetOrCreateDiscoveryCache(t *testing.T) {
	// Create minimal ClusterManager for testing
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	lifecycleConfig := config.DefaultLifecycleConfig()
	cm := &ClusterManager{
		logger:         logger,
		discoveryCache: make(map[string]*DiscoveryCache),
		managerConfig:  &lifecycleConfig.ClusterManager,
	}

	// First call creates cache
	cache1 := cm.GetOrCreateDiscoveryCache("cluster-1")
	assert.NotNil(t, cache1)

	// Second call returns same cache
	cache2 := cm.GetOrCreateDiscoveryCache("cluster-1")
	assert.Equal(t, cache1, cache2)

	// Different cluster creates different cache
	cache3 := cm.GetOrCreateDiscoveryCache("cluster-2")
	assert.NotNil(t, cache3)
	assert.NotEqual(t, cache1, cache3)
}
