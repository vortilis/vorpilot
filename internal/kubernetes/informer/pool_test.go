package informer

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/cache"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/pkg/logger"
)

func TestInformerStatus_String(t *testing.T) {
	tests := []struct {
		name   string
		status InformerStatus
		want   string
	}{
		{
			name:   "ACTIVE status",
			status: ACTIVE,
			want:   "ACTIVE",
		},
		{
			name:   "STALE status",
			status: STALE,
			want:   "STALE",
		},
		{
			name:   "Unknown status",
			status: InformerStatus(999),
			want:   "UNKNOWN",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.status.String(); got != tt.want {
				t.Errorf("InformerStatus.String() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestInformerKey_String(t *testing.T) {
	tests := []struct {
		name string
		key  InformerKey
		want string
	}{
		{
			name: "cluster-scoped resource",
			key: InformerKey{
				ClusterName:  "minikube",
				ResourceType: "nodes",
				Namespace:    "",
			},
			want: "minikube/nodes",
		},
		{
			name: "namespaced resource",
			key: InformerKey{
				ClusterName:  "production",
				ResourceType: "pods",
				Namespace:    "default",
			},
			want: "production/default/pods",
		},
		{
			name: "complex cluster name",
			key: InformerKey{
				ClusterName:  "jane.doe-ab-staging",
				ResourceType: "deployments",
				Namespace:    "kube-system",
			},
			want: "jane.doe-ab-staging/kube-system/deployments",
		},
		{
			name: "namespaced resource with identityKey",
			key: InformerKey{
				ClusterName:  "production",
				ResourceType: "pods",
				Namespace:    "default",
				IdentityKey:  "abc123",
			},
			want: "production/default/pods/abc123",
		},
		{
			name: "cluster-scoped resource with identityKey",
			key: InformerKey{
				ClusterName:  "minikube",
				ResourceType: "nodes",
				Namespace:    "",
				IdentityKey:  "def456",
			},
			want: "minikube/nodes/def456",
		},
		{
			name: "empty identityKey backward compatible (namespaced)",
			key: InformerKey{
				ClusterName:  "production",
				ResourceType: "pods",
				Namespace:    "default",
				IdentityKey:  "",
			},
			want: "production/default/pods",
		},
		{
			name: "empty identityKey backward compatible (cluster-scoped)",
			key: InformerKey{
				ClusterName:  "minikube",
				ResourceType: "nodes",
				Namespace:    "",
				IdentityKey:  "",
			},
			want: "minikube/nodes",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.key.String(); got != tt.want {
				t.Errorf("InformerKey.String() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestInformerKey_GroupsHash_DifferentKeys verifies that different identityKey
// values produce different informer keys, ensuring per-RBAC-group isolation.
func TestInformerKey_GroupsHash_DifferentKeys(t *testing.T) {
	key1 := InformerKey{
		ClusterName:  "production",
		ResourceType: "pods",
		Namespace:    "default",
		IdentityKey:  "hash-group-a",
	}
	key2 := InformerKey{
		ClusterName:  "production",
		ResourceType: "pods",
		Namespace:    "default",
		IdentityKey:  "hash-group-b",
	}
	keyEmpty := InformerKey{
		ClusterName:  "production",
		ResourceType: "pods",
		Namespace:    "default",
		IdentityKey:  "",
	}

	if key1.String() == key2.String() {
		t.Errorf("Different identityKey must produce different keys: %s == %s", key1.String(), key2.String())
	}
	if key1.String() == keyEmpty.String() {
		t.Errorf("Non-empty identityKey must differ from empty: %s == %s", key1.String(), keyEmpty.String())
	}

	// Verify field ordering is preserved: cluster/namespace/resourceType/hash
	if key1.String() != "production/default/pods/hash-group-a" {
		t.Errorf("Unexpected key format: %s (expected production/default/pods/hash-group-a)", key1.String())
	}
}

// TestInformerPool_GenerateKey_WithGroupsHash verifies that GenerateKey (public method)
// correctly handles the 4th identityKey parameter.
func TestInformerPool_GenerateKey_WithGroupsHash(t *testing.T) {
	testLogger, err := logger.New(&logger.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	pool := NewInformerPool(nil, clusterManager, testLogger)
	defer pool.cancel()

	tests := []struct {
		name        string
		cluster     string
		resource    string
		namespace   string
		identityKey string
		want        string
	}{
		{
			name:        "empty hash backward compatible",
			cluster:     "prod",
			resource:    "pods",
			namespace:   "default",
			identityKey: "",
			want:        "prod/default/pods",
		},
		{
			name:        "with hash",
			cluster:     "prod",
			resource:    "pods",
			namespace:   "default",
			identityKey: "abc123",
			want:        "prod/default/pods/abc123",
		},
		{
			name:        "cluster-scoped with hash",
			cluster:     "prod",
			resource:    "nodes",
			namespace:   "",
			identityKey: "xyz789",
			want:        "prod/nodes/xyz789",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := pool.GenerateKey(tt.cluster, tt.resource, tt.namespace, tt.identityKey)
			if got != tt.want {
				t.Errorf("GenerateKey() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNewInformerPool(t *testing.T) {
	// Create a test logger
	testLogger, err := logger.New(&logger.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	// Create a mock ClusterManager for tests
	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	pool := NewInformerPool(nil, clusterManager, testLogger)

	// Check the basic initialization
	if pool == nil {
		t.Fatal("NewInformerPool() returned nil")
	}

	if pool.logger == nil {
		t.Error("InformerPool.logger is nil")
	}

	if pool.ttlDuration != 5*time.Minute {
		t.Errorf("InformerPool.ttlDuration = %v, want %v", pool.ttlDuration, 5*time.Minute)
	}

	if pool.ctx == nil {
		t.Error("InformerPool.ctx is nil")
	}

	if pool.cancel == nil {
		t.Error("InformerPool.cancel is nil")
	}

	// Check that the context is not cancelled
	select {
	case <-pool.ctx.Done():
		t.Error("InformerPool context is already cancelled")
	default:
		// Expected behavior
	}

	// Cleanup
	pool.cancel()
}

func TestInformerPool_generateKey(t *testing.T) {
	testLogger, err := logger.New(&logger.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	// Create a mock ClusterManager for tests
	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	pool := NewInformerPool(nil, clusterManager, testLogger)
	defer pool.cancel()

	tests := []struct {
		name         string
		clusterName  string
		resourceType string
		namespace    string
		identityKey  string
		want         string
	}{
		{
			name:         "cluster-scoped resource",
			clusterName:  "minikube",
			resourceType: "nodes",
			namespace:    "",
			identityKey:  "",
			want:         "minikube/nodes",
		},
		{
			name:         "namespaced resource",
			clusterName:  "production",
			resourceType: "pods",
			namespace:    "default",
			identityKey:  "",
			want:         "production/default/pods",
		},
		{
			name:         "empty cluster name",
			clusterName:  "",
			resourceType: "services",
			namespace:    "kube-system",
			identityKey:  "",
			want:         "/kube-system/services",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := pool.generateKey(tt.clusterName, tt.resourceType, tt.namespace, tt.identityKey)
			if got != tt.want {
				t.Errorf("InformerPool.generateKey() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestManagedInformer_GettersSetters(t *testing.T) {
	// Create a test ManagedInformer
	mi := &ManagedInformer{
		key:          "test/pods/default",
		createdAt:    time.Now(),
		status:       ACTIVE,
		resourceType: "pods",
		namespace:    "default",
		clusterName:  "test",
	}

	// Test GetKey
	if got := mi.GetKey(); got != "test/pods/default" {
		t.Errorf("ManagedInformer.GetKey() = %v, want %v", got, "test/pods/default")
	}

	// Test GetStatus
	if got := mi.GetStatus(); got != ACTIVE {
		t.Errorf("ManagedInformer.GetStatus() = %v, want %v", got, ACTIVE)
	}

	// Test setStatus
	mi.setStatus(STALE)
	if got := mi.GetStatus(); got != STALE {
		t.Errorf("After setStatus(STALE), GetStatus() = %v, want %v", got, STALE)
	}

	// Test GetRefCount (initial value 0)
	if got := mi.GetRefCount(); got != 0 {
		t.Errorf("ManagedInformer.GetRefCount() = %v, want %v", got, 0)
	}

	// Test GetCacheSize (initial value 0)
	if got := mi.GetCacheSize(); got != 0 {
		t.Errorf("ManagedInformer.GetCacheSize() = %v, want %v", got, 0)
	}

	// Test GetCreatedAt
	if mi.GetCreatedAt().IsZero() {
		t.Error("ManagedInformer.GetCreatedAt() returned zero time")
	}

	// Test GetTTLRemaining for the ACTIVE status (must be 0)
	mi.setStatus(ACTIVE)
	if got := mi.GetTTLRemaining(); got != 0 {
		t.Errorf("ManagedInformer.GetTTLRemaining() for ACTIVE = %v, want %v", got, 0)
	}
}

func TestManagedInformer_ConcurrentAccess(t *testing.T) {
	mi := &ManagedInformer{
		key:       "test/concurrent",
		createdAt: time.Now(),
		status:    ACTIVE,
	}

	// Concurrent access to the methods
	done := make(chan bool, 100)

	// Start goroutines for reading and writing
	for i := 0; i < 50; i++ {
		go func() {
			defer func() { done <- true }()

			// Read various fields
			_ = mi.GetKey()
			_ = mi.GetStatus()
			_ = mi.GetRefCount()
			_ = mi.GetCacheSize()
			_ = mi.GetCreatedAt()
			_ = mi.GetTTLRemaining()
		}()

		go func() {
			defer func() { done <- true }()

			// Change the status
			mi.setStatus(STALE)
			mi.setStatus(ACTIVE)
		}()
	}

	// Wait for all goroutines to finish
	for i := 0; i < 100; i++ {
		<-done
	}

	// Check that the structure is not corrupted
	if mi.GetKey() != "test/concurrent" {
		t.Error("Concurrent access corrupted the key field")
	}
}

// TestInformerPool_parseResourceType removed.
// The parseResourceType method was removed from InformerPool
// Its job is centralized in ClusterManager.ParseGVR (3-tier architecture)
// The ParseGVR tests are in cluster_test.go

// Create a mock test for GetOrCreate (without a real Kubernetes)
func TestInformerPool_GetOrCreate_KeyGeneration(t *testing.T) {
	testLogger, err := logger.New(&logger.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	pool := NewInformerPool(nil, clusterManager, testLogger)
	defer pool.cancel()

	// Test key generation
	tests := []struct {
		name         string
		clusterName  string
		resourceType string
		namespace    string
		expectedKey  string
	}{
		{
			name:         "namespaced resource",
			clusterName:  "test-cluster",
			resourceType: "pods",
			namespace:    "default",
			expectedKey:  "test-cluster/default/pods",
		},
		{
			name:         "cluster-scoped resource",
			clusterName:  "test-cluster",
			resourceType: "nodes",
			namespace:    "",
			expectedKey:  "test-cluster/nodes",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key := pool.generateKey(tt.clusterName, tt.resourceType, tt.namespace, "")
			if key != tt.expectedKey {
				t.Errorf("Expected key %s, got %s", tt.expectedKey, key)
			}
		})
	}
}

func TestInformerPool_Release_TTL_Logic(t *testing.T) {
	testLogger, err := logger.New(&logger.Config{
		Level:  "ERROR", // Reduce logging for tests
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	pool := NewInformerPool(nil, clusterManager, testLogger)
	defer pool.cancel()

	// Create a test informer in the pool by hand
	key := "test-cluster/default/pods"
	testInformer := &ManagedInformer{
		refCount:     2, // Start with refCount = 2
		status:       ACTIVE,
		stopCh:       make(chan struct{}),
		key:          key,
		createdAt:    time.Now(),
		resourceType: "pods",
		namespace:    "default",
		clusterName:  "test-cluster",
	}

	// Store in the pool
	pool.informers.Store(key, testInformer)

	t.Run("Release decrements refCount", func(t *testing.T) {
		err := pool.ReleaseByKey(key)
		if err != nil {
			t.Fatalf("Release failed: %v", err)
		}

		if testInformer.GetRefCount() != 1 {
			t.Errorf("Expected refCount 1, got %d", testInformer.GetRefCount())
		}

		if testInformer.GetStatus() != ACTIVE {
			t.Errorf("Expected status ACTIVE, got %s", testInformer.GetStatus())
		}
	})

	t.Run("Release to zero triggers TTL", func(t *testing.T) {
		err := pool.ReleaseByKey(key)
		if err != nil {
			t.Fatalf("Release failed: %v", err)
		}

		if testInformer.GetRefCount() != 0 {
			t.Errorf("Expected refCount 0, got %d", testInformer.GetRefCount())
		}

		if testInformer.GetStatus() != STALE {
			t.Errorf("Expected status STALE, got %s", testInformer.GetStatus())
		}

		// Check that the TTL timer is running
		testInformer.mutex.RLock()
		hasTimer := testInformer.ttlTimer != nil
		testInformer.mutex.RUnlock()

		if !hasTimer {
			t.Error("Expected TTL timer to be started")
		}
	})

	t.Run("Double release protection", func(t *testing.T) {
		err := pool.ReleaseByKey(key)
		if err == nil {
			t.Error("Expected error for double release")
		}

		// refCount must stay 0
		if testInformer.GetRefCount() != 0 {
			t.Errorf("Expected refCount 0 after double release, got %d", testInformer.GetRefCount())
		}
	})

	t.Run("Release non-existent informer", func(t *testing.T) {
		err := pool.ReleaseByKey("non-existent-key")
		if err == nil {
			t.Error("Expected error for non-existent informer")
		}
	})
}

func TestInformerPool_TTL_Execution(t *testing.T) {
	testLogger, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	pool := NewInformerPool(nil, clusterManager, testLogger)
	defer pool.cancel()

	// Set a short TTL for tests
	pool.ttlDuration = 100 * time.Millisecond

	key := "test-cluster/default/services"
	testInformer := &ManagedInformer{
		refCount:     0, // No references right away
		status:       ACTIVE,
		stopCh:       make(chan struct{}),
		key:          key,
		createdAt:    time.Now(),
		resourceType: "services",
		namespace:    "default",
		clusterName:  "test-cluster",
	}

	pool.informers.Store(key, testInformer)

	t.Run("TTL removes informer after timeout", func(t *testing.T) {
		// Start the TTL
		pool.startTTL(testInformer, key)

		// Check that the status changed to STALE
		if testInformer.GetStatus() != STALE {
			t.Errorf("Expected status STALE, got %s", testInformer.GetStatus())
		}

		// Wait for the TTL to run
		time.Sleep(200 * time.Millisecond)

		// Check that the informer was removed from the pool
		_, exists := pool.informers.Load(key)
		if exists {
			t.Error("Expected informer to be removed after TTL")
		}

		// Check that stopCh is closed
		select {
		case <-testInformer.stopCh:
			// The channel is closed - expected behavior
		default:
			t.Error("Expected stopCh to be closed after TTL")
		}
	})
}

func TestInformerPool_TTL_Cancellation(t *testing.T) {
	testLogger, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	pool := NewInformerPool(nil, clusterManager, testLogger)
	defer pool.cancel()

	// Set a long TTL for this test
	pool.ttlDuration = 1 * time.Second

	key := "test-cluster/default/configmaps"
	testInformer := &ManagedInformer{
		refCount:     1,
		status:       ACTIVE,
		stopCh:       make(chan struct{}),
		key:          key,
		createdAt:    time.Now(),
		resourceType: "configmaps",
		namespace:    "default",
		clusterName:  "test-cluster",
	}

	pool.informers.Store(key, testInformer)

	t.Run("New subscription cancels TTL", func(t *testing.T) {
		// Decrement refCount to 0 and start the TTL
		atomic.StoreInt32(&testInformer.refCount, 0)
		pool.startTTL(testInformer, key)

		// Check that the TTL is running
		if testInformer.GetStatus() != STALE {
			t.Errorf("Expected status STALE, got %s", testInformer.GetStatus())
		}

		// Simulate a new subscription through the GetOrCreate logic
		// (in reality this happens in GetOrCreate)
		atomic.AddInt32(&testInformer.refCount, 1)

		testInformer.mutex.Lock()
		if testInformer.ttlTimer != nil {
			testInformer.ttlTimer.Stop()
			testInformer.ttlTimer = nil
		}
		testInformer.status = ACTIVE
		testInformer.mutex.Unlock()

		// Wait a little to make sure the TTL did not fire
		time.Sleep(200 * time.Millisecond)

		// Check that the informer stayed in the pool
		_, exists := pool.informers.Load(key)
		if !exists {
			t.Error("Expected informer to remain in pool after TTL cancellation")
		}

		if testInformer.GetStatus() != ACTIVE {
			t.Errorf("Expected status ACTIVE after cancellation, got %s", testInformer.GetStatus())
		}

		if testInformer.GetRefCount() != 1 {
			t.Errorf("Expected refCount 1 after cancellation, got %d", testInformer.GetRefCount())
		}
	})
}

func TestInformerPool_Stats_And_Info(t *testing.T) {
	testLogger, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	pool := NewInformerPool(nil, clusterManager, testLogger)
	defer pool.cancel()

	// Create several test informers
	activeInformer := &ManagedInformer{
		refCount:     2,
		status:       ACTIVE,
		cacheSize:    10,
		key:          "cluster1/default/pods",
		resourceType: "pods",
		namespace:    "default",
		clusterName:  "cluster1",
		createdAt:    time.Now(),
	}

	staleInformer := &ManagedInformer{
		refCount:     0,
		status:       STALE,
		cacheSize:    5,
		key:          "cluster1/default/services",
		resourceType: "services",
		namespace:    "default",
		clusterName:  "cluster1",
		createdAt:    time.Now(),
	}

	pool.informers.Store("cluster1/default/pods", activeInformer)
	pool.informers.Store("cluster1/default/services", staleInformer)

	t.Run("GetStats returns correct statistics", func(t *testing.T) {
		stats := pool.GetStats()

		if stats.ActiveInformers != 1 {
			t.Errorf("Expected 1 active informer, got %d", stats.ActiveInformers)
		}

		if stats.StaleInformers != 1 {
			t.Errorf("Expected 1 stale informer, got %d", stats.StaleInformers)
		}

		if stats.TotalCacheSize != 15 {
			t.Errorf("Expected total cache size 15, got %d", stats.TotalCacheSize)
		}

		if stats.TTLDuration != 5*time.Minute {
			t.Errorf("Expected TTL duration 5m, got %v", stats.TTLDuration)
		}
	})

	t.Run("GetInformerInfo returns correct information", func(t *testing.T) {
		info, exists := pool.GetInformerInfo("cluster1/default/pods")
		if !exists {
			t.Fatal("Expected informer info to exist")
		}

		if info.Key != "cluster1/default/pods" {
			t.Errorf("Expected key 'cluster1/default/pods', got %s", info.Key)
		}

		if info.RefCount != 2 {
			t.Errorf("Expected refCount 2, got %d", info.RefCount)
		}

		if info.Status != ACTIVE {
			t.Errorf("Expected status ACTIVE, got %s", info.Status)
		}

		if info.ResourceType != "pods" {
			t.Errorf("Expected resourceType 'pods', got %s", info.ResourceType)
		}
	})

	t.Run("ListAllInformers returns all informers", func(t *testing.T) {
		infos := pool.ListAllInformers()

		if len(infos) != 2 {
			t.Errorf("Expected 2 informers, got %d", len(infos))
		}

		// Check that there are both an active and a STALE informer
		var activeFound, staleFound bool
		for _, info := range infos {
			if info.Status == ACTIVE {
				activeFound = true
			}
			if info.Status == STALE {
				staleFound = true
			}
		}

		if !activeFound {
			t.Error("Expected to find ACTIVE informer")
		}

		if !staleFound {
			t.Error("Expected to find STALE informer")
		}
	})
}

func TestInformerPool_Stop_GracefulShutdown(t *testing.T) {
	testLogger, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	pool := NewInformerPool(nil, clusterManager, testLogger)

	// Create several test informers
	informer1 := &ManagedInformer{
		refCount:     1,
		status:       ACTIVE,
		stopCh:       make(chan struct{}),
		key:          "cluster1/default/pods",
		resourceType: "pods",
		namespace:    "default",
		clusterName:  "cluster1",
		createdAt:    time.Now(),
	}

	informer2 := &ManagedInformer{
		refCount:     0,
		status:       STALE,
		stopCh:       make(chan struct{}),
		key:          "cluster1/kube-system/services",
		resourceType: "services",
		namespace:    "kube-system",
		clusterName:  "cluster1",
		createdAt:    time.Now(),
		ttlTimer:     time.NewTimer(5 * time.Minute), // Simulate a running TTL
	}

	pool.informers.Store("cluster1/default/pods", informer1)
	pool.informers.Store("cluster1/kube-system/services", informer2)

	t.Run("Stop with sufficient timeout", func(t *testing.T) {
		err := pool.Stop(2 * time.Second)
		if err != nil {
			t.Errorf("Stop() returned error: %v", err)
		}

		// Check that all stopCh are closed
		select {
		case <-informer1.stopCh:
			// Expected behavior
		default:
			t.Error("informer1.stopCh was not closed")
		}

		select {
		case <-informer2.stopCh:
			// Expected behavior
		default:
			t.Error("informer2.stopCh was not closed")
		}

		// Check that the TTL timer was cancelled
		informer2.mutex.RLock()
		hasTimer := informer2.ttlTimer != nil
		informer2.mutex.RUnlock()

		if hasTimer {
			t.Error("TTL timer was not cancelled during shutdown")
		}

		// Check that the pool is cleared
		count := 0
		pool.informers.Range(func(key, value interface{}) bool {
			count++
			return true
		})

		if count != 0 {
			t.Errorf("Expected pool to be empty after stop, found %d informers", count)
		}

		// Check that the main context is cancelled
		select {
		case <-pool.ctx.Done():
			// Expected behavior
		default:
			t.Error("Pool context was not cancelled")
		}
	})
}

func TestInformerPool_Stop_Multiple_Calls(t *testing.T) {
	testLogger, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	pool := NewInformerPool(nil, clusterManager, testLogger)

	// Create a test informer
	informer := &ManagedInformer{
		refCount:     1,
		status:       ACTIVE,
		stopCh:       make(chan struct{}),
		key:          "test/default/pods",
		resourceType: "pods",
		namespace:    "default",
		clusterName:  "test",
		createdAt:    time.Now(),
	}

	pool.informers.Store("test/default/pods", informer)

	t.Run("Multiple Stop calls are safe", func(t *testing.T) {
		// Call Stop several times in parallel
		var wg sync.WaitGroup
		errors := make(chan error, 3)

		for i := 0; i < 3; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				err := pool.Stop(1 * time.Second)
				errors <- err
			}()
		}

		wg.Wait()
		close(errors)

		// The first call must succeed, and so must the rest (sync.Once)
		var receivedErrors []error
		for err := range errors {
			if err != nil {
				receivedErrors = append(receivedErrors, err)
			}
		}

		if len(receivedErrors) > 0 {
			t.Errorf("Multiple Stop calls returned errors: %v", receivedErrors)
		}

		// Check that stopCh is closed
		select {
		case <-informer.stopCh:
			// Expected behavior
		default:
			t.Error("informer.stopCh was not closed")
		}
	})
}

func TestInformerPool_Metrics(t *testing.T) {
	testLogger, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	pool := NewInformerPool(nil, clusterManager, testLogger)
	defer pool.cancel()

	// Create a registry to test the metrics
	registry := prometheus.NewRegistry()
	err = pool.RegisterMetrics(registry)
	if err != nil {
		t.Fatalf("Failed to register metrics: %v", err)
	}

	t.Run("Metrics registration", func(t *testing.T) {
		metrics := pool.GetMetrics()
		if metrics == nil {
			t.Fatal("GetMetrics() returned nil")
		}

		// Check that all metrics are initialized
		if metrics.ActiveInformers == nil {
			t.Error("ActiveInformers metric is nil")
		}
		if metrics.GetOrCreateCalls == nil {
			t.Error("GetOrCreateCalls metric is nil")
		}
		if metrics.TTLExecutions == nil {
			t.Error("TTLExecutions metric is nil")
		}
	})

	t.Run("Metrics updates on operations", func(t *testing.T) {
		// Create test informers
		informer1 := &ManagedInformer{
			refCount:     1,
			status:       ACTIVE,
			cacheSize:    10,
			key:          "test/default/pods",
			resourceType: "pods",
			namespace:    "default",
			clusterName:  "test",
			createdAt:    time.Now(),
		}

		informer2 := &ManagedInformer{
			refCount:     0,
			status:       STALE,
			cacheSize:    5,
			key:          "test/default/services",
			resourceType: "services",
			namespace:    "default",
			clusterName:  "test",
			createdAt:    time.Now(),
		}

		pool.informers.Store("test/default/pods", informer1)
		pool.informers.Store("test/default/services", informer2)

		// Simulate method calls
		pool.metrics.GetOrCreateCalls.Inc()
		pool.metrics.ReleaseCalls.Inc()
		pool.metrics.TTLExecutions.Inc()

		// Update the statistics
		stats := pool.GetStats()

		// Check that the statistics are correct
		if stats.ActiveInformers != 1 {
			t.Errorf("Expected 1 active informer, got %d", stats.ActiveInformers)
		}

		if stats.StaleInformers != 1 {
			t.Errorf("Expected 1 stale informer, got %d", stats.StaleInformers)
		}

		if stats.TotalCacheSize != 15 {
			t.Errorf("Expected total cache size 15, got %d", stats.TotalCacheSize)
		}

		// Check the metrics
		checkCounterValue := func(counter prometheus.Counter, expected float64, name string) {
			metric := &dto.Metric{}
			err := counter.Write(metric)
			if err != nil {
				t.Errorf("Failed to write %s metric: %v", name, err)
				return
			}
			if metric.GetCounter().GetValue() != expected {
				t.Errorf("Expected %s = %v, got %v", name, expected, metric.GetCounter().GetValue())
			}
		}

		checkGaugeValue := func(gauge prometheus.Gauge, expected float64, name string) {
			metric := &dto.Metric{}
			err := gauge.Write(metric)
			if err != nil {
				t.Errorf("Failed to write %s metric: %v", name, err)
				return
			}
			if metric.GetGauge().GetValue() != expected {
				t.Errorf("Expected %s = %v, got %v", name, expected, metric.GetGauge().GetValue())
			}
		}

		checkCounterValue(pool.metrics.GetOrCreateCalls, 1, "GetOrCreateCalls")
		checkCounterValue(pool.metrics.ReleaseCalls, 1, "ReleaseCalls")
		checkCounterValue(pool.metrics.TTLExecutions, 1, "TTLExecutions")

		checkGaugeValue(pool.metrics.ActiveInformers, 1, "ActiveInformers")
		checkGaugeValue(pool.metrics.StaleInformers, 1, "StaleInformers")
		checkGaugeValue(pool.metrics.TotalCacheSize, 15, "TotalCacheSize")
	})

	t.Run("Histogram metrics", func(t *testing.T) {
		// Simulate some operations for the histogram metrics
		pool.metrics.InformerLifetime.Observe(10.5) // 10.5 seconds
		pool.metrics.RefCountDistribution.Observe(3)
		pool.metrics.InformerCacheSize.Observe(100)

		// Check that the histogram metrics got values
		checkHistogramCount := func(hist prometheus.Histogram, name string) {
			metric := &dto.Metric{}
			err := hist.Write(metric)
			if err != nil {
				t.Errorf("Failed to write %s metric: %v", name, err)
				return
			}
			if metric.GetHistogram().GetSampleCount() == 0 {
				t.Errorf("Expected %s to have samples", name)
			}
		}

		checkHistogramCount(pool.metrics.InformerLifetime, "InformerLifetime")
		checkHistogramCount(pool.metrics.RefCountDistribution, "RefCountDistribution")
		checkHistogramCount(pool.metrics.InformerCacheSize, "InformerCacheSize")
	})
}

func TestInformerPool_Stop_Empty_Pool(t *testing.T) {
	testLogger, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	pool := NewInformerPool(nil, clusterManager, testLogger)

	t.Run("Stop empty pool", func(t *testing.T) {
		err := pool.Stop(1 * time.Second)
		if err != nil {
			t.Errorf("Stop() on empty pool returned error: %v", err)
		}

		// Check that the context is cancelled
		select {
		case <-pool.ctx.Done():
			// Expected behavior
		default:
			t.Error("Pool context was not cancelled")
		}
	})
}

// TestDeepCopyObject checks every branch of the deepCopyObject helper.
// Covers: nil, *unstructured.Unstructured, DeletedFinalStateUnknown,
// the non-K8s fallback, and mutating a copy without affecting the original.
func TestDeepCopyObject(t *testing.T) {
	t.Run("nil input returns nil", func(t *testing.T) {
		result := deepCopyObject(nil)
		if result != nil {
			t.Errorf("expected nil, got %v", result)
		}
	})

	t.Run("unstructured deep copy", func(t *testing.T) {
		orig := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "Pod",
				"metadata": map[string]interface{}{
					"name":      "test-pod",
					"namespace": "default",
				},
			},
		}

		result := deepCopyObject(orig)

		copied, ok := result.(*unstructured.Unstructured)
		if !ok {
			t.Fatalf("expected *unstructured.Unstructured, got %T", result)
		}

		// The pointers must differ
		if copied == orig {
			t.Error("DeepCopy returned same pointer")
		}

		// The data must match
		if copied.GetName() != "test-pod" {
			t.Errorf("expected name 'test-pod', got '%s'", copied.GetName())
		}
		if copied.GetNamespace() != "default" {
			t.Errorf("expected namespace 'default', got '%s'", copied.GetNamespace())
		}
	})

	t.Run("mutation of copy does not affect original", func(t *testing.T) {
		orig := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "ConfigMap",
				"metadata": map[string]interface{}{
					"name":      "original",
					"namespace": "ns1",
				},
				"data": map[string]interface{}{
					"key1": "value1",
				},
			},
		}

		result := deepCopyObject(orig)
		copied := result.(*unstructured.Unstructured)

		// Mutate the copy
		copied.SetName("mutated")
		meta := copied.Object["data"].(map[string]interface{})
		meta["key2"] = "value2"

		// The original must not change
		if orig.GetName() != "original" {
			t.Errorf("original name mutated: got '%s'", orig.GetName())
		}
		origData := orig.Object["data"].(map[string]interface{})
		if _, exists := origData["key2"]; exists {
			t.Error("original data mutated: key2 should not exist")
		}
	})

	t.Run("DeletedFinalStateUnknown with unstructured", func(t *testing.T) {
		inner := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "Pod",
				"metadata": map[string]interface{}{
					"name": "deleted-pod",
				},
			},
		}

		tombstone := cache.DeletedFinalStateUnknown{
			Key: "default/deleted-pod",
			Obj: inner,
		}

		result := deepCopyObject(tombstone)

		ts, ok := result.(cache.DeletedFinalStateUnknown)
		if !ok {
			t.Fatalf("expected cache.DeletedFinalStateUnknown, got %T", result)
		}

		// The key is preserved
		if ts.Key != "default/deleted-pod" {
			t.Errorf("expected key 'default/deleted-pod', got '%s'", ts.Key)
		}

		// Inner object — deep copy
		copiedInner, ok := ts.Obj.(*unstructured.Unstructured)
		if !ok {
			t.Fatalf("expected inner *unstructured.Unstructured, got %T", ts.Obj)
		}
		if copiedInner == inner {
			t.Error("inner object is same pointer, expected deep copy")
		}
		if copiedInner.GetName() != "deleted-pod" {
			t.Errorf("expected inner name 'deleted-pod', got '%s'", copiedInner.GetName())
		}
	})

	t.Run("DeletedFinalStateUnknown with nil Obj", func(t *testing.T) {
		tombstone := cache.DeletedFinalStateUnknown{
			Key: "default/gone-pod",
			Obj: nil,
		}

		result := deepCopyObject(tombstone)

		ts, ok := result.(cache.DeletedFinalStateUnknown)
		if !ok {
			t.Fatalf("expected cache.DeletedFinalStateUnknown, got %T", result)
		}
		if ts.Obj != nil {
			t.Errorf("expected nil Obj, got %v", ts.Obj)
		}
	})

	t.Run("non-K8s object returned as-is", func(t *testing.T) {
		obj := "plain string"
		result := deepCopyObject(obj)
		if result != obj {
			t.Errorf("expected same object back, got %v", result)
		}
	})
}

// TestDeepCopyObject_ConcurrentAccess checks that deepCopyObject
// removes the race condition under concurrent access from several handlers.
// Run: go test -race ./internal/kubernetes/informer/ -run TestDeepCopyObject_ConcurrentAccess
func TestDeepCopyObject_ConcurrentAccess(t *testing.T) {
	// Create a shared object (as in the informer cache)
	shared := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata": map[string]interface{}{
				"name":      "shared-pod",
				"namespace": "default",
				"labels": map[string]interface{}{
					"app": "test",
				},
			},
			"spec": map[string]interface{}{
				"containers": []interface{}{
					map[string]interface{}{
						"name":  "main",
						"image": "nginx:latest",
					},
				},
			},
		},
	}

	const numHandlers = 10
	var wg sync.WaitGroup
	wg.Add(numHandlers)

	// Simulate concurrent dispatch — every handler gets a deep copy
	for i := 0; i < numHandlers; i++ {
		go func() {
			defer wg.Done()

			// Deep copy as in AddEventHandler
			obj := deepCopyObject(shared)
			u := obj.(*unstructured.Unstructured)

			// Read the data (what real handlers do)
			_ = u.GetName()
			_ = u.GetNamespace()
			_ = u.GetLabels()

			// Iterate over the map (as sanitizeMapForProtobuf does)
			for k, v := range u.Object {
				_ = k
				_ = v
			}

			// Write into the copy (must not race with the others)
			u.SetAnnotations(map[string]string{"handler": "processed"})
		}()
	}

	wg.Wait()

	// The original must not be changed
	if shared.GetAnnotations() != nil {
		t.Error("original object was mutated by handlers")
	}
}
