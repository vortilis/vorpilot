package kubernetes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd/api"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func TestStatus_String(t *testing.T) {
	tests := []struct {
		name     string
		status   pbv1.ClusterStatus
		expected string
	}{
		{
			name:     "Available status",
			status:   pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
			expected: "CLUSTER_STATUS_HEALTHY",
		},
		{
			name:     "Unavailable status",
			status:   pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY,
			expected: "CLUSTER_STATUS_UNHEALTHY",
		},
		{
			name:     "Unknown status",
			status:   pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN,
			expected: "CLUSTER_STATUS_UNKNOWN",
		},
		{
			name:     "Invalid status",
			status:   pbv1.ClusterStatus(999),
			expected: "999",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.status.String(); got != tt.expected {
				t.Errorf("Status.String() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestClusterManager_parseConfig(t *testing.T) {
	tests := []struct {
		name          string
		config        *api.Config
		expectedCount int
		expectedNames []string
		expectError   bool
	}{
		{
			name: "Valid config with multiple clusters",
			config: &api.Config{
				Clusters: map[string]*api.Cluster{
					"test-cluster": {
						Server: "https://test.example.com",
					},
					"prod-cluster": {
						Server: "https://prod.example.com",
					},
				},
				Contexts: map[string]*api.Context{
					"test-context": {
						Cluster:  "test-cluster",
						AuthInfo: "test-user",
					},
					"prod-context": {
						Cluster:  "prod-cluster",
						AuthInfo: "prod-user",
					},
				},
				AuthInfos: map[string]*api.AuthInfo{
					"test-user": {
						Username: "testuser",
					},
					"prod-user": {
						Username: "produser",
					},
				},
				CurrentContext: "test-context",
			},
			expectedCount: 2,
			expectedNames: []string{"test-context", "prod-context"},
			expectError:   false,
		},
		{
			name: "Context without corresponding cluster",
			config: &api.Config{
				Clusters: map[string]*api.Cluster{
					"existing-cluster": {
						Server: "https://existing.example.com",
					},
				},
				Contexts: map[string]*api.Context{
					"valid-context": {
						Cluster:  "existing-cluster",
						AuthInfo: "test-user",
					},
					"invalid-context": {
						Cluster:  "non-existent-cluster",
						AuthInfo: "test-user",
					},
				},
				AuthInfos: map[string]*api.AuthInfo{
					"test-user": {
						Username: "testuser",
					},
				},
				CurrentContext: "valid-context",
			},
			expectedCount: 1, // Only the valid context should be added
			expectedNames: []string{"valid-context"},
			expectError:   false,
		},
		{
			name: "Empty config",
			config: &api.Config{
				Clusters:       map[string]*api.Cluster{},
				Contexts:       map[string]*api.Context{},
				AuthInfos:      map[string]*api.AuthInfo{},
				CurrentContext: "",
			},
			expectedCount: 0,
			expectedNames: []string{},
			expectError:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cm := &ClusterManager{
				config:   tt.config,
				clusters: make(map[string]*Cluster),
				current:  tt.config.CurrentContext,
			}

			err := cm.parseConfig()

			if tt.expectError && err == nil {
				t.Error("Expected error but got none")
			}
			if !tt.expectError && err != nil {
				t.Errorf("Unexpected error: %v", err)
			}

			if len(cm.clusters) != tt.expectedCount {
				t.Errorf("Expected %d clusters, got %d", tt.expectedCount, len(cm.clusters))
			}

			// Check that all expected clusters are present
			for _, expectedName := range tt.expectedNames {
				if _, exists := cm.clusters[expectedName]; !exists {
					t.Errorf("Expected cluster %q not found", expectedName)
				}
			}
		})
	}
}

func TestClusterManager_GetCluster(t *testing.T) {
	cm := &ClusterManager{
		clusters: map[string]*Cluster{
			"test-cluster": {
				ID:       "test-cluster",
				Name:     "test",
				Server:   "https://test.example.com",
				Status:   pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
				Context:  "test-cluster",
				Username: "testuser",
			},
		},
	}

	tests := []struct {
		name        string
		clusterID   string
		expectError bool
	}{
		{
			name:        "Existing cluster",
			clusterID:   "test-cluster",
			expectError: false,
		},
		{
			name:        "Non-existing cluster",
			clusterID:   "non-existent",
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster, err := cm.GetCluster(tt.clusterID)

			if tt.expectError {
				if err == nil {
					t.Error("Expected error but got none")
				}
				if cluster != nil {
					t.Error("Expected nil cluster for non-existent ID")
				}
			} else {
				if err != nil {
					t.Errorf("Unexpected error: %v", err)
				}
				if cluster == nil {
					t.Error("Expected cluster but got nil")
				}
				if cluster != nil && cluster.ID != tt.clusterID {
					t.Errorf("Expected cluster ID %q, got %q", tt.clusterID, cluster.ID)
				}
			}
		})
	}
}

func TestClusterManager_SetCurrentContext(t *testing.T) {
	cm := &ClusterManager{
		clusters: map[string]*Cluster{
			"test-cluster": {
				ID: "test-cluster",
			},
		},
		config: &api.Config{},
	}

	tests := []struct {
		name        string
		contextName string
		expectError bool
	}{
		{
			name:        "Valid context",
			contextName: "test-cluster",
			expectError: false,
		},
		{
			name:        "Invalid context",
			contextName: "non-existent",
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := cm.SetCurrentContext(tt.contextName)

			if tt.expectError && err == nil {
				t.Error("Expected error but got none")
			}
			if !tt.expectError && err != nil {
				t.Errorf("Unexpected error: %v", err)
			}

			if !tt.expectError {
				if cm.current != tt.contextName {
					t.Errorf("Expected current context %q, got %q", tt.contextName, cm.current)
				}
				if cm.config.CurrentContext != tt.contextName {
					t.Errorf("Expected config current context %q, got %q", tt.contextName, cm.config.CurrentContext)
				}
			}
		})
	}
}

func TestClusterManager_GetClusters(t *testing.T) {
	expectedClusters := map[string]*Cluster{
		"cluster1": {
			ID:   "cluster1",
			Name: "test1",
		},
		"cluster2": {
			ID:   "cluster2",
			Name: "test2",
		},
	}

	cm := &ClusterManager{
		clusters: expectedClusters,
	}

	clusters := cm.GetClusters()

	if len(clusters) != len(expectedClusters) {
		t.Errorf("Expected %d clusters, got %d", len(expectedClusters), len(clusters))
	}

	// Build a map for quick lookup
	clusterMap := make(map[string]*Cluster)
	for _, cluster := range clusters {
		clusterMap[cluster.ID] = cluster
	}

	// Check that all clusters are present
	for id, expectedCluster := range expectedClusters {
		if cluster, exists := clusterMap[id]; !exists {
			t.Errorf("Expected cluster %q not found in result", id)
		} else if cluster.Name != expectedCluster.Name {
			t.Errorf("Expected cluster name %q, got %q", expectedCluster.Name, cluster.Name)
		}
	}
}

func TestClusterManager_GetCurrentContext(t *testing.T) {
	expectedContext := "test-context"
	cm := &ClusterManager{
		current: expectedContext,
	}

	if got := cm.GetCurrentContext(); got != expectedContext {
		t.Errorf("Expected current context %q, got %q", expectedContext, got)
	}
}

// Mock implementations for testing

type mockClientPool struct{}

func (m *mockClientPool) InvalidateCluster(clusterID string) error {
	return nil
}

type mockInformerPool struct{}

func (m *mockInformerPool) InvalidateCluster(clusterID string) error {
	return nil
}

func (m *mockInformerPool) ResumeCluster(clusterID string) {}

// SuspendCluster and IsSuspended satisfy the widened InformerPoolInterface
// (see the interface docs).
func (m *mockInformerPool) SuspendCluster(clusterName string) error { return nil }
func (m *mockInformerPool) IsSuspended(clusterName string) bool     { return false }

type mockAggregatorPool struct{}

func (m *mockAggregatorPool) InvalidateCluster(clusterID string) error {
	return nil
}

// mockSessionManager records which close each cluster got.
type mockSessionManager struct {
	removed, changed []string
}

func (m *mockSessionManager) CloseSessionsForCluster(clusterID string) error {
	m.removed = append(m.removed, clusterID)
	return nil
}

func (m *mockSessionManager) CloseSessionsForChangedCluster(clusterID string) error {
	m.changed = append(m.changed, clusterID)
	return nil
}

func TestClusterManager_SetDependencies(t *testing.T) {
	cm := &ClusterManager{}

	clientPool := &mockClientPool{}
	informerPool := &mockInformerPool{}
	aggregatorPool := &mockAggregatorPool{}
	sessionManager := &mockSessionManager{}

	cm.SetDependencies(clientPool, informerPool, aggregatorPool, sessionManager)

	if cm.clientPool == nil {
		t.Error("Expected clientPool to be set")
	}
	if cm.informerPool == nil {
		t.Error("Expected informerPool to be set")
	}
	if cm.aggregatorPool == nil {
		t.Error("Expected aggregatorPool to be set")
	}
	if cm.sessionManager == nil {
		t.Error("Expected sessionManager to be set")
	}
}

func TestClusterManager_StartStop(t *testing.T) {
	// Use the helper from cluster_health_test.go
	cm := createTestClusterManager(t, make(map[string]*Cluster))

	// Check that Start does not fail
	err := cm.Start(cm.ctx)
	if err != nil {
		t.Errorf("Start() returned unexpected error: %v", err)
	}

	// Give the validator a little time to start
	time.Sleep(50 * time.Millisecond)

	// Check that Stop does not fail
	err = cm.Stop()
	if err != nil {
		t.Errorf("Stop() returned unexpected error: %v", err)
	}
}

func TestDiffClusters(t *testing.T) {
	old := map[string]*Cluster{
		"cluster1": {Context: "cluster1", Server: "https://old.com"},
		"cluster2": {Context: "cluster2", Server: "https://example.com"},
	}

	new := map[string]*Cluster{
		"cluster2": {Context: "cluster2", Server: "https://new.com"},   // MODIFIED
		"cluster3": {Context: "cluster3", Server: "https://added.com"}, // ADDED
		// cluster1 REMOVED
	}

	changes := diffClusters(old, new)

	// There should be 3 changes: 1 ADDED, 1 MODIFIED, 1 REMOVED
	if len(changes) != 3 {
		t.Errorf("Expected 3 changes, got %d", len(changes))
	}

	// Check the types
	actions := make(map[pbv1.ClusterUpdate_Action]int)
	for _, change := range changes {
		actions[change.Action]++
	}

	if actions[pbv1.ClusterUpdate_ADDED] != 1 {
		t.Errorf("Expected 1 ADDED, got %d", actions[pbv1.ClusterUpdate_ADDED])
	}
	if actions[pbv1.ClusterUpdate_MODIFIED] != 1 {
		t.Errorf("Expected 1 MODIFIED, got %d", actions[pbv1.ClusterUpdate_MODIFIED])
	}
	if actions[pbv1.ClusterUpdate_REMOVED] != 1 {
		t.Errorf("Expected 1 REMOVED, got %d", actions[pbv1.ClusterUpdate_REMOVED])
	}
}

func TestDetectChangeType(t *testing.T) {
	tests := []struct {
		name     string
		old      *Cluster
		new      *Cluster
		expected pbv1.ClusterUpdate_ChangeType
	}{
		{
			name:     "Server changed (CONFIGURATION)",
			old:      &Cluster{Server: "https://old.com", Name: "test", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
			new:      &Cluster{Server: "https://new.com", Name: "test", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
			expected: pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION,
		},
		{
			name:     "Name changed (METADATA)",
			old:      &Cluster{Server: "https://test.com", Name: "old-name", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
			new:      &Cluster{Server: "https://test.com", Name: "new-name", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
			expected: pbv1.ClusterUpdate_CHANGE_TYPE_METADATA,
		},
		{
			name:     "Status changed (STATUS_ONLY)",
			old:      &Cluster{Server: "https://test.com", Name: "test", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
			new:      &Cluster{Server: "https://test.com", Name: "test", Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY},
			expected: pbv1.ClusterUpdate_CHANGE_TYPE_STATUS_ONLY,
		},
		{
			name:     "AuthFingerprint changed (METADATA)",
			old:      &Cluster{Server: "https://test.com", Name: "test", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, AuthFingerprint: "fp-old"},
			new:      &Cluster{Server: "https://test.com", Name: "test", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, AuthFingerprint: "fp-new"},
			expected: pbv1.ClusterUpdate_CHANGE_TYPE_METADATA,
		},
		{
			name:     "Same AuthFingerprint (UNSPECIFIED)",
			old:      &Cluster{Server: "https://test.com", Name: "test", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, AuthFingerprint: "fp-same"},
			new:      &Cluster{Server: "https://test.com", Name: "test", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, AuthFingerprint: "fp-same"},
			expected: pbv1.ClusterUpdate_CHANGE_TYPE_UNSPECIFIED,
		},
		{
			name:     "No changes (UNSPECIFIED)",
			old:      &Cluster{Server: "https://test.com", Name: "test", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
			new:      &Cluster{Server: "https://test.com", Name: "test", Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
			expected: pbv1.ClusterUpdate_CHANGE_TYPE_UNSPECIFIED,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			changeType := detectChangeType(tt.old, tt.new)
			if changeType != tt.expected {
				t.Errorf("Expected %v, got %v", tt.expected, changeType)
			}
		})
	}
}

func TestIsCriticalChange(t *testing.T) {
	tests := []struct {
		name       string
		changeType pbv1.ClusterUpdate_ChangeType
		expected   bool
		reason     string
	}{
		{
			name:       "CONFIGURATION is critical",
			changeType: pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION,
			expected:   true,
			reason:     "Server changes require cache invalidation",
		},
		{
			name:       "METADATA is critical",
			changeType: pbv1.ClusterUpdate_CHANGE_TYPE_METADATA,
			expected:   true,
			reason:     "Username changes may indicate credential rotation (e.g., ServiceAccount recreation with new token)",
		},
		{
			name:       "STATUS_ONLY is not critical",
			changeType: pbv1.ClusterUpdate_CHANGE_TYPE_STATUS_ONLY,
			expected:   false,
			reason:     "Status changes don't affect connection configuration",
		},
		{
			name:       "UNSPECIFIED is not critical",
			changeType: pbv1.ClusterUpdate_CHANGE_TYPE_UNSPECIFIED,
			expected:   false,
			reason:     "No changes detected",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isCriticalChange(tt.changeType)
			if result != tt.expected {
				t.Errorf("isCriticalChange(%v) = %v, want %v (reason: %s)",
					tt.changeType, result, tt.expected, tt.reason)
			}
		})
	}
}

func TestRetryBackoff(t *testing.T) {
	backoff := DefaultRetryBackoff()

	// Check MaxAttempts
	if backoff.MaxAttempts() != 3 {
		t.Errorf("Expected 3 attempts, got %d", backoff.MaxAttempts())
	}

	// Check Get for each attempt
	if backoff.Get(0) != 100*time.Millisecond {
		t.Errorf("Expected 100ms for attempt 0, got %v", backoff.Get(0))
	}
	if backoff.Get(1) != 500*time.Millisecond {
		t.Errorf("Expected 500ms for attempt 1, got %v", backoff.Get(1))
	}
	if backoff.Get(2) != 1*time.Second {
		t.Errorf("Expected 1s for attempt 2, got %v", backoff.Get(2))
	}

	// Check Get for out-of-bounds attempts
	if backoff.Get(10) != 1*time.Second {
		t.Errorf("Expected 1s for attempt 10, got %v", backoff.Get(10))
	}
	if backoff.Get(-1) != 100*time.Millisecond {
		t.Errorf("Expected 100ms for attempt -1, got %v", backoff.Get(-1))
	}
}

func TestCloneCluster(t *testing.T) {
	now := time.Now()
	versionUpdate := now.Add(-1 * time.Hour)
	lastCheck := now.Add(-5 * time.Minute)

	original := &Cluster{
		ID:                "test-id",
		Name:              "test-name",
		Server:            "https://test.com",
		Status:            pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
		Context:           "test-context",
		Username:          "test-user",
		AuthFingerprint:   "test-fingerprint",
		Namespace:         "test-ns",
		Version:           "v1.28.3",
		VersionLastUpdate: versionUpdate,
		LastCheck:         lastCheck,
		ErrorMessage:      "some error",
		Reason:            pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH,
	}

	cloned := cloneCluster(original)

	// Check that all fields were copied
	if cloned.ID != original.ID {
		t.Errorf("ID mismatch: %s != %s", cloned.ID, original.ID)
	}
	if cloned.Name != original.Name {
		t.Errorf("Name mismatch: %s != %s", cloned.Name, original.Name)
	}
	if cloned.Server != original.Server {
		t.Errorf("Server mismatch: %s != %s", cloned.Server, original.Server)
	}
	if cloned.Status != original.Status {
		t.Errorf("Status mismatch: %v != %v", cloned.Status, original.Status)
	}
	if cloned.Context != original.Context {
		t.Errorf("Context mismatch: %s != %s", cloned.Context, original.Context)
	}
	if cloned.Username != original.Username {
		t.Errorf("Username mismatch: %s != %s", cloned.Username, original.Username)
	}
	if cloned.AuthFingerprint != original.AuthFingerprint {
		t.Errorf("AuthFingerprint mismatch: %s != %s", cloned.AuthFingerprint, original.AuthFingerprint)
	}
	if cloned.Namespace != original.Namespace {
		t.Errorf("Namespace mismatch: %s != %s", cloned.Namespace, original.Namespace)
	}
	if cloned.Version != original.Version {
		t.Errorf("Version mismatch: %s != %s", cloned.Version, original.Version)
	}
	if !cloned.VersionLastUpdate.Equal(original.VersionLastUpdate) {
		t.Errorf("VersionLastUpdate mismatch: %v != %v", cloned.VersionLastUpdate, original.VersionLastUpdate)
	}
	if !cloned.LastCheck.Equal(original.LastCheck) {
		t.Errorf("LastCheck mismatch: %v != %v", cloned.LastCheck, original.LastCheck)
	}
	if cloned.ErrorMessage != original.ErrorMessage {
		t.Errorf("ErrorMessage mismatch: %s != %s", cloned.ErrorMessage, original.ErrorMessage)
	}
	if cloned.Reason != original.Reason {
		t.Errorf("Reason mismatch: %v != %v", cloned.Reason, original.Reason)
	}

	// Check that this is an independent copy
	cloned.Name = "modified"
	if original.Name == "modified" {
		t.Error("Clone is not independent from original")
	}

	// Check nil
	if cloneCluster(nil) != nil {
		t.Error("cloneCluster(nil) should return nil")
	}
}

func TestPreserveHealthData(t *testing.T) {
	now := time.Now()
	versionUpdate := now.Add(-1 * time.Hour)
	lastCheck := now.Add(-5 * time.Minute)

	oldCluster := &Cluster{
		ID:                "test-id",
		Name:              "old-name",
		Server:            "https://old.com",
		Status:            pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
		Context:           "old-context",
		Version:           "v1.28.3",
		VersionLastUpdate: versionUpdate,
		LastCheck:         lastCheck,
		ErrorMessage:      "previous error",
		Reason:            pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH,
	}

	newCluster := &Cluster{
		ID:      "test-id",
		Name:    "new-name",
		Server:  "https://new.com",
		Status:  pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN, // Default from parseConfig
		Context: "new-context",
		// Health fields are empty by default
	}

	preserveHealthData(newCluster, oldCluster)

	// Verify health data was copied
	if newCluster.Status != pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
		t.Errorf("Status not preserved: %v", newCluster.Status)
	}
	if newCluster.Version != "v1.28.3" {
		t.Errorf("Version not preserved: %s", newCluster.Version)
	}
	if !newCluster.VersionLastUpdate.Equal(versionUpdate) {
		t.Errorf("VersionLastUpdate not preserved: %v", newCluster.VersionLastUpdate)
	}
	if !newCluster.LastCheck.Equal(lastCheck) {
		t.Errorf("LastCheck not preserved: %v", newCluster.LastCheck)
	}
	if newCluster.ErrorMessage != "previous error" {
		t.Errorf("ErrorMessage not preserved: %s", newCluster.ErrorMessage)
	}
	if newCluster.Reason != pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH {
		t.Errorf("Reason not preserved: %v", newCluster.Reason)
	}

	// Verify non-health fields were NOT changed
	if newCluster.Name != "new-name" {
		t.Errorf("Name should not be changed: %s", newCluster.Name)
	}
	if newCluster.Server != "https://new.com" {
		t.Errorf("Server should not be changed: %s", newCluster.Server)
	}
	if newCluster.Context != "new-context" {
		t.Errorf("Context should not be changed: %s", newCluster.Context)
	}

	// Test nil handling
	preserveHealthData(nil, oldCluster) // Should not panic
	preserveHealthData(newCluster, nil) // Should not panic
}

func TestMapClusterToProto(t *testing.T) {
	cluster := &Cluster{
		ID:        "test-id",
		Name:      "test-name",
		Server:    "https://test.com",
		Status:    pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
		Context:   "test-context",
		Username:  "test-user",
		Namespace: "test-ns",
		Reason:    pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH,
	}

	proto := mapClusterToProto(cluster)

	if proto.Id != cluster.Context {
		t.Errorf("Id mismatch: %s != %s", proto.Id, cluster.Context)
	}
	if proto.Name != cluster.Name {
		t.Errorf("Name mismatch: %s != %s", proto.Name, cluster.Name)
	}
	if proto.Server != cluster.Server {
		t.Errorf("Server mismatch: %s != %s", proto.Server, cluster.Server)
	}
	if proto.Status != pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
		t.Errorf("Status mismatch: %v != AVAILABLE", proto.Status)
	}
	if proto.Reason != pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH {
		t.Errorf("Reason mismatch: %v != NEEDS_AUTH", proto.Reason)
	}

	// Check nil
	if mapClusterToProto(nil) != nil {
		t.Error("mapClusterToProto(nil) should return nil")
	}
}

// TestClusterManager_ParseGVR_DiscoverySuccess tests ParseGVR with a successful Discovery lookup.
func TestClusterManager_ParseGVR_DiscoverySuccess(t *testing.T) {
	// Create a ClusterManager with a config and logger
	lifecycleConfig := config.DefaultLifecycleConfig()
	logger, _ := logpkg.New(logpkg.DefaultConfig())
	manager := &ClusterManager{
		clusters:       make(map[string]*Cluster),
		discoveryCache: make(map[string]*DiscoveryCache),
		managerConfig:  &lifecycleConfig.ClusterManager,
		logger:         logger,
	}

	// Create cluster
	manager.clusters["test-cluster"] = &Cluster{
		ID:      "test-cluster",
		Name:    "test",
		Context: "test-cluster",
	}

	// Create a Discovery cache with data
	cache := NewDiscoveryCache("test-cluster", nil)
	cache.resourceTypeToGVR = map[string]schema.GroupVersionResource{
		"pods": {
			Group:    "",
			Version:  "v1",
			Resource: "pods",
		},
		"deployments": {
			Group:    "apps",
			Version:  "v1",
			Resource: "deployments",
		},
	}
	manager.discoveryCache["test-cluster"] = cache

	// Test: ParseGVR for "pods" (found in Discovery)
	gvr, err := manager.ParseGVR("test-cluster", "pods")
	if err != nil {
		t.Fatalf("ParseGVR failed: %v", err)
	}

	if gvr.Group != "" || gvr.Version != "v1" || gvr.Resource != "pods" {
		t.Errorf("Unexpected GVR: %v", gvr)
	}

	// Test: ParseGVR for "deployments" (found in Discovery)
	gvr, err = manager.ParseGVR("test-cluster", "deployments")
	if err != nil {
		t.Fatalf("ParseGVR failed: %v", err)
	}

	if gvr.Group != "apps" || gvr.Version != "v1" || gvr.Resource != "deployments" {
		t.Errorf("Unexpected GVR: %v", gvr)
	}
}

// TestClusterManager_ParseGVR_FallbackSuccess tests ParseGVR with the fallback.
func TestClusterManager_ParseGVR_FallbackSuccess(t *testing.T) {
	// Create a ClusterManager with a config and logger
	lifecycleConfig := config.DefaultLifecycleConfig()
	logger, _ := logpkg.New(logpkg.DefaultConfig())
	manager := &ClusterManager{
		clusters:       make(map[string]*Cluster),
		discoveryCache: make(map[string]*DiscoveryCache),
		managerConfig:  &lifecycleConfig.ClusterManager,
		logger:         logger,
	}

	// Create cluster
	manager.clusters["test-cluster"] = &Cluster{
		ID:      "test-cluster",
		Name:    "test",
		Context: "test-cluster",
	}

	// The Discovery cache is EMPTY (never updated)
	// ParseGVR should fall back to the static mapping

	// Test: ParseGVR for "pods" (not in Discovery, found in the fallback)
	gvr, err := manager.ParseGVR("test-cluster", "pods")
	if err != nil {
		t.Fatalf("ParseGVR failed: %v", err)
	}

	// Check that the GVR is right (from the fallback)
	if gvr.Group != "" || gvr.Version != "v1" || gvr.Resource != "pods" {
		t.Errorf("Unexpected GVR from fallback: %v", gvr)
	}

	// Test: ParseGVR for "services" (not in Discovery, found in the fallback)
	gvr, err = manager.ParseGVR("test-cluster", "services")
	if err != nil {
		t.Fatalf("ParseGVR failed: %v", err)
	}

	if gvr.Group != "" || gvr.Version != "v1" || gvr.Resource != "services" {
		t.Errorf("Unexpected GVR from fallback: %v", gvr)
	}
}

// TestClusterManager_ParseGVR_BothMiss tests ParseGVR when the resource is not found.
func TestClusterManager_ParseGVR_BothMiss(t *testing.T) {
	// Create a ClusterManager with a config and logger
	lifecycleConfig := config.DefaultLifecycleConfig()
	logger, _ := logpkg.New(logpkg.DefaultConfig())
	manager := &ClusterManager{
		clusters:       make(map[string]*Cluster),
		discoveryCache: make(map[string]*DiscoveryCache),
		managerConfig:  &lifecycleConfig.ClusterManager,
		logger:         logger,
	}

	// Create cluster
	manager.clusters["test-cluster"] = &Cluster{
		ID:      "test-cluster",
		Name:    "test",
		Context: "test-cluster",
	}

	// The Discovery cache is empty, the fallback does not contain "mycustomresource":
	// the replica's fill runs and fails, because there is no client.
	t.Cleanup(func() { _ = manager.Stop() })

	// Test: ParseGVR for a non-existent resource
	_, err := manager.ParseGVR("test-cluster", "mycustomresource")
	if err == nil {
		t.Fatal("ParseGVR should fail for unknown resource")
	}
	if !errors.Is(err, ErrDiscoveryUnavailable) {
		t.Errorf("a failed fill is unavailable, got: %v", err)
	}

	// The error names the type and the cluster.
	expectedSubstrings := []string{
		"mycustomresource",
		"test-cluster",
	}
	for _, substr := range expectedSubstrings {
		if !contains(err.Error(), substr) {
			t.Errorf("Error message should contain %q, got: %v", substr, err)
		}
	}
}

// contains reports whether a string contains a substring.
func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > len(substr) && containsSubstring(s, substr))
}

func containsSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// TestRefreshConfig_PreservesHealthData tests that RefreshConfig preserves
// health-related data for clusters that exist in both old and new config.
func TestRefreshConfig_PreservesHealthData(t *testing.T) {
	// Create a temporary kubeconfig file
	tmpDir := t.TempDir()
	kubeconfigPath := filepath.Join(tmpDir, "config")

	kubeconfigContent := `
apiVersion: v1
kind: Config
clusters:
- cluster:
    server: https://test-cluster.example.com
  name: test-cluster
contexts:
- context:
    cluster: test-cluster
    user: test-user
  name: test-context
current-context: test-context
users:
- name: test-user
  user:
    token: test-token
`
	if err := os.WriteFile(kubeconfigPath, []byte(kubeconfigContent), 0600); err != nil {
		t.Fatalf("Failed to write kubeconfig: %v", err)
	}

	// Set KUBECONFIG to our temp file
	oldKubeconfig := os.Getenv("KUBECONFIG")
	os.Setenv("KUBECONFIG", kubeconfigPath)
	defer os.Setenv("KUBECONFIG", oldKubeconfig)

	// Create ClusterManager
	lifecycleConfig := config.DefaultLifecycleConfig()
	logger, _ := logpkg.New(logpkg.DefaultConfig())
	cm := &ClusterManager{
		clusters:       make(map[string]*Cluster),
		managerConfig:  &lifecycleConfig.ClusterManager,
		logger:         logger,
		discoveryCache: make(map[string]*DiscoveryCache),
	}

	// Initial load
	if err := cm.RefreshConfig(); err != nil {
		t.Fatalf("Initial RefreshConfig failed: %v", err)
	}

	// Verify cluster was loaded
	if len(cm.clusters) != 1 {
		t.Fatalf("Expected 1 cluster, got %d", len(cm.clusters))
	}

	// Get the cluster and set health data
	var clusterID string
	for id := range cm.clusters {
		clusterID = id
		break
	}

	now := time.Now()
	cm.clusters[clusterID].Status = pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY
	cm.clusters[clusterID].Version = "v1.28.3"
	cm.clusters[clusterID].VersionLastUpdate = now.Add(-1 * time.Hour)
	cm.clusters[clusterID].LastCheck = now.Add(-5 * time.Minute)
	cm.clusters[clusterID].ErrorMessage = "previous check passed"

	// Refresh config again (simulates kubeconfig change detected)
	if err := cm.RefreshConfig(); err != nil {
		t.Fatalf("Second RefreshConfig failed: %v", err)
	}

	// Verify health data was preserved
	cluster := cm.clusters[clusterID]
	if cluster == nil {
		t.Fatal("Cluster not found after RefreshConfig")
	}

	if cluster.Status != pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
		t.Errorf("Status not preserved: got %v, want HEALTHY", cluster.Status)
	}
	if cluster.Version != "v1.28.3" {
		t.Errorf("Version not preserved: got %s, want v1.28.3", cluster.Version)
	}
	if cluster.ErrorMessage != "previous check passed" {
		t.Errorf("ErrorMessage not preserved: got %s", cluster.ErrorMessage)
	}
	// Note: time comparisons are tricky, just verify they're not zero
	if cluster.LastCheck.IsZero() {
		t.Error("LastCheck was reset to zero")
	}
	if cluster.VersionLastUpdate.IsZero() {
		t.Error("VersionLastUpdate was reset to zero")
	}
}

// TestDiffClusters_NoFalseStatusChanges verifies that diffClusters doesn't
// report STATUS_ONLY changes when status is preserved (no actual change).
// This tests the fix for BUG #2: after RefreshConfig with preserveHealthData,
// unchanged clusters should not appear in the diff result.
func TestDiffClusters_NoFalseStatusChanges(t *testing.T) {
	now := time.Now()

	// Old clusters (as if from previous state with health data)
	oldClusters := map[string]*Cluster{
		"cluster1": {
			ID:        "cluster1",
			Name:      "Cluster 1",
			Server:    "https://cluster1.example.com",
			Status:    pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
			Context:   "cluster1",
			Username:  "user1",
			Namespace: "default",
			Version:   "v1.28.3",
			LastCheck: now,
		},
		"cluster2": {
			ID:        "cluster2",
			Name:      "Cluster 2",
			Server:    "https://cluster2.example.com",
			Status:    pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY,
			Context:   "cluster2",
			Username:  "user2",
			Namespace: "default",
		},
	}

	// New clusters (as if after RefreshConfig + preserveHealthData)
	// Same clusters with same status = no change expected
	newClusters := map[string]*Cluster{
		"cluster1": {
			ID:        "cluster1",
			Name:      "Cluster 1",
			Server:    "https://cluster1.example.com",
			Status:    pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, // Preserved!
			Context:   "cluster1",
			Username:  "user1",
			Namespace: "default",
			Version:   "v1.28.3",
			LastCheck: now,
		},
		"cluster2": {
			ID:        "cluster2",
			Name:      "Cluster 2",
			Server:    "https://cluster2.example.com",
			Status:    pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, // Preserved!
			Context:   "cluster2",
			Username:  "user2",
			Namespace: "default",
		},
	}

	// No changes expected because status is preserved
	changes := diffClusters(oldClusters, newClusters)

	if len(changes) != 0 {
		t.Errorf("Expected no changes when status is preserved, got %d changes:", len(changes))
		for _, c := range changes {
			t.Errorf("  - %s: %v (type: %v)", c.ClusterID, c.Action, c.ChangeType)
		}
	}
}

// TestDiffClusters_DetectsRealChanges verifies that diffClusters correctly
// detects ADDED, MODIFIED, and REMOVED clusters.
func TestDiffClusters_DetectsRealChanges(t *testing.T) {
	oldClusters := map[string]*Cluster{
		"unchanged": {
			ID:     "unchanged",
			Server: "https://unchanged.example.com",
			Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
		},
		"modified-config": {
			ID:     "modified-config",
			Server: "https://old-server.example.com",
			Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
		},
		"removed": {
			ID:     "removed",
			Server: "https://removed.example.com",
			Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
		},
	}

	newClusters := map[string]*Cluster{
		"unchanged": {
			ID:     "unchanged",
			Server: "https://unchanged.example.com",
			Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, // Same
		},
		"modified-config": {
			ID:     "modified-config",
			Server: "https://new-server.example.com", // Changed!
			Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
		},
		"added": {
			ID:     "added",
			Server: "https://added.example.com",
			Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN,
		},
	}

	changes := diffClusters(oldClusters, newClusters)

	// Expect: 1 ADDED, 1 MODIFIED, 1 REMOVED = 3 changes
	// unchanged cluster should NOT appear
	if len(changes) != 3 {
		t.Errorf("Expected 3 changes, got %d", len(changes))
	}

	// Verify each change type
	found := map[string]bool{}
	for _, c := range changes {
		found[c.ClusterID] = true
		switch c.ClusterID {
		case "added":
			if c.Action != pbv1.ClusterUpdate_ADDED {
				t.Errorf("Expected ADDED for 'added', got %v", c.Action)
			}
		case "modified-config":
			if c.Action != pbv1.ClusterUpdate_MODIFIED {
				t.Errorf("Expected MODIFIED for 'modified-config', got %v", c.Action)
			}
			if c.ChangeType != pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION {
				t.Errorf("Expected CONFIGURATION change type, got %v", c.ChangeType)
			}
		case "removed":
			if c.Action != pbv1.ClusterUpdate_REMOVED {
				t.Errorf("Expected REMOVED for 'removed', got %v", c.Action)
			}
		case "unchanged":
			t.Error("unchanged cluster should not appear in changes")
		}
	}

	if !found["added"] {
		t.Error("Missing ADDED change")
	}
	if !found["modified-config"] {
		t.Error("Missing MODIFIED change")
	}
	if !found["removed"] {
		t.Error("Missing REMOVED change")
	}
}

// TestProcessClusterChangesParallel verifies parallel processing of cluster changes.
func TestProcessClusterChangesParallel(t *testing.T) {
	t.Run("processes empty changes", func(t *testing.T) {
		manager, err := NewClusterManagerWithConfig(&rest.Config{Host: "https://test"}, "test")
		if err != nil {
			t.Fatalf("Failed to create manager: %v", err)
		}
		defer manager.Stop()

		// Should not panic with empty changes
		manager.processClusterChangesParallel(context.Background(), nil)
		manager.processClusterChangesParallel(context.Background(), []ClusterChange{})
	})

	t.Run("processes changes in parallel", func(t *testing.T) {
		manager, err := NewClusterManagerWithConfig(&rest.Config{Host: "https://test"}, "test")
		if err != nil {
			t.Fatalf("Failed to create manager: %v", err)
		}
		defer manager.Stop()

		// Add test clusters
		manager.clustersMutex.Lock()
		manager.clusters["cluster-1"] = &Cluster{ID: "cluster-1", Name: "cluster-1", Server: "https://test1"}
		manager.clusters["cluster-2"] = &Cluster{ID: "cluster-2", Name: "cluster-2", Server: "https://test2"}
		manager.clustersMutex.Unlock()

		// Create changes for multiple clusters
		changes := []ClusterChange{
			{ClusterID: "cluster-1", Action: pbv1.ClusterUpdate_MODIFIED, ChangeType: pbv1.ClusterUpdate_CHANGE_TYPE_STATUS_ONLY},
			{ClusterID: "cluster-2", Action: pbv1.ClusterUpdate_MODIFIED, ChangeType: pbv1.ClusterUpdate_CHANGE_TYPE_STATUS_ONLY},
		}

		// Process in parallel - should complete without errors
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		manager.processClusterChangesParallel(ctx, changes)
	})

	t.Run("respects context cancellation", func(t *testing.T) {
		manager, err := NewClusterManagerWithConfig(&rest.Config{Host: "https://test"}, "test")
		if err != nil {
			t.Fatalf("Failed to create manager: %v", err)
		}
		defer manager.Stop()

		// Create a cancelled context
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // Cancel immediately

		// Should return quickly without processing
		changes := []ClusterChange{
			{ClusterID: "test", Action: pbv1.ClusterUpdate_ADDED},
		}
		manager.processClusterChangesParallel(ctx, changes)
	})
}

// TestGetExecRestConfig_NoOpReturnsDistinctClone is the focused regression
// guard. In embedded mode rawRestConfigForContext hands back the
// SHARED cm.embeddedRestConfig pointer; the non-exec no-op short-circuit MUST
// return a shallow CLONE, not that shared pointer — otherwise
// background callers that mutate restConfig.Timeout externally (ValidateClusterHealth
// / runProbeAttempt / NewDiscoveryClient) race two concurrent validators
// on the cached config (the cached-pointer footgun, surfaced by -race on
// TestProcessClusterChangesParallel). Locks: distinct pointer + caller-mutation
// isolation + concurrent-consumer race-freedom (run under `go test -race`).
func TestGetExecRestConfig_NoOpReturnsDistinctClone(t *testing.T) {
	shared := &rest.Config{Host: "https://embedded", Timeout: 7 * time.Second}
	manager, err := NewClusterManagerWithConfig(shared, "embedded-ctx")
	if err != nil {
		t.Fatalf("Failed to create manager: %v", err)
	}
	defer manager.Stop()

	manager.clustersMutex.Lock()
	manager.clusters["embedded-ctx"] = &Cluster{ID: "embedded-ctx", Name: "embedded-ctx", Server: "https://embedded"}
	manager.clustersMutex.Unlock()

	// (a) The no-op path returns a pointer DISTINCT from the shared cached config.
	got, err := manager.GetExecRestConfig(context.Background(), "embedded-ctx", ExecIntentBackground)
	if err != nil {
		t.Fatalf("GetExecRestConfig no-op path errored: %v", err)
	}
	if got == nil {
		t.Fatal("no-op path returned nil config")
	}
	if got == manager.embeddedRestConfig {
		t.Fatal("the no-op MUST return a clone, NOT the shared embeddedRestConfig pointer")
	}

	// (b) A caller mutating the returned config's Timeout does NOT touch the cached
	//     pointer — the 'never mutate the cached config' invariant.
	got.Timeout = 99 * time.Second
	if manager.embeddedRestConfig.Timeout != 7*time.Second {
		t.Fatalf("caller mutation leaked into the shared cached config: got %v, want 7s",
			manager.embeddedRestConfig.Timeout)
	}

	// (c) Concurrent migrated consumers each build + mutate their own clone; under
	//     -race this must be clean (each .Timeout= writes a distinct struct).
	const workers = 16
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(d int) {
			defer wg.Done()
			rc, e := manager.GetExecRestConfig(context.Background(), "embedded-ctx", ExecIntentBackground)
			if e != nil || rc == nil {
				t.Errorf("concurrent no-op build failed: %v", e)
				return
			}
			rc.Timeout = time.Duration(d+1) * time.Second // external mutation, as background callers do
		}(i)
	}
	wg.Wait()

	// Cached config still pristine after all concurrent mutations.
	if manager.embeddedRestConfig.Timeout != 7*time.Second {
		t.Fatalf("concurrent consumer mutation leaked into cached config: got %v, want 7s",
			manager.embeddedRestConfig.Timeout)
	}
}

// TestClusterManager_ChangeCh_Created verifies that changeCh channel is created
// with correct buffer size (1) in both constructors.
func TestClusterManager_ChangeCh_Created(t *testing.T) {
	t.Run("NewClusterManagerWithConfig creates changeCh", func(t *testing.T) {
		// Use embedded mode constructor (doesn't require kubeconfig)
		manager, err := NewClusterManagerWithConfig(&rest.Config{Host: "https://test"}, "test")
		if err != nil {
			t.Fatalf("Failed to create manager: %v", err)
		}
		defer manager.Stop()

		// Verify changeCh is not nil
		if manager.changeCh == nil {
			t.Fatal("changeCh should not be nil")
		}

		// Verify buffer size = 1 (can send without blocking)
		select {
		case manager.changeCh <- struct{}{}:
			// Expected: buffered channel accepts one item
		default:
			t.Fatal("changeCh should accept one item (buffer size 1)")
		}

		// Verify buffer is full (second send blocks)
		select {
		case manager.changeCh <- struct{}{}:
			t.Fatal("changeCh should be full after one item")
		default:
			// Expected: channel is full
		}

		// Drain for cleanup
		<-manager.changeCh
	})
}

func TestRemoveDiscoveryCache_StopsNotifier(t *testing.T) {
	lifecycleConfig := config.DefaultLifecycleConfig()
	logger, _ := logpkg.New(logpkg.DefaultConfig())
	manager := &ClusterManager{
		clusters:       make(map[string]*Cluster),
		discoveryCache: make(map[string]*DiscoveryCache),
		managerConfig:  &lifecycleConfig.ClusterManager,
		logger:         logger,
	}

	// Create cache with notifier
	cache := NewDiscoveryCache("test-cluster", logger)
	notifier := NewDiscoveryNotifier("test-cluster", 100*time.Millisecond, logger)
	cache.SetNotifier(notifier)
	manager.discoveryCache["test-cluster"] = cache

	// Subscribe to notifier
	ch := notifier.Subscribe("test-subscriber")
	if ch == nil {
		t.Fatal("Expected non-nil channel from Subscribe")
	}

	if notifier.SubscriberCount() != 1 {
		t.Fatalf("Expected 1 subscriber, got: %d", notifier.SubscriberCount())
	}

	// RemoveDiscoveryCache should call notifier.Stop()
	manager.RemoveDiscoveryCache("test-cluster")

	// The channel should be closed
	select {
	case _, ok := <-ch:
		if ok {
			t.Error("Expected channel to be closed after RemoveDiscoveryCache")
		}
	case <-time.After(1 * time.Second):
		t.Error("Timeout waiting for channel close")
	}

	// The subscriber count should be 0
	if notifier.SubscriberCount() != 0 {
		t.Errorf("Expected 0 subscribers after RemoveDiscoveryCache, got: %d", notifier.SubscriberCount())
	}

	// The cache should be removed from the map
	manager.discoveryCacheMutex.Lock()
	_, exists := manager.discoveryCache["test-cluster"]
	manager.discoveryCacheMutex.Unlock()
	if exists {
		t.Error("Expected cache to be removed from map")
	}
}
