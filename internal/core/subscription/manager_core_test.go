// Package subscription - SubscriptionManager core tests
//
// Contains tests for:
// - setupTestManager helper
// - SubscriptionStatus types
// - NewSubscriptionManager constructor
// - generateSubscriptionID
// - CRUD operations (add/get/remove)
// - Subscription getters/setters
// - Stop() lifecycle
//
// Refactoring 2025-10-11: extracted from manager_test.go
package subscription

import (
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// TEST HELPERS
// ============================================================================

// setupTestManager creates a test SubscriptionManager and a cleanup function.
func setupTestManager(t *testing.T) (*SubscriptionManager, func()) {
	// Create a test logger
	testLogger, err := logger.New(&logger.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	// Create a test InformerPool
	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	informerPool := informer.NewInformerPool(nil, clusterManager, testLogger)

	// Create the SubscriptionManager
	manager := NewSubscriptionManager(informerPool, nil, nil, nil, nil, testLogger)

	cleanup := func() {
		_ = manager.Stop()
	}

	return manager, cleanup
}

// ============================================================================
// TYPE TESTS
// ============================================================================

func TestSubscriptionStatus_String(t *testing.T) {
	tests := []struct {
		name   string
		status SubscriptionStatus
		want   string
	}{
		{
			name:   "INITIALIZING status",
			status: INITIALIZING,
			want:   "INITIALIZING",
		},
		{
			name:   "SYNCHRONIZING status",
			status: SYNCHRONIZING,
			want:   "SYNCHRONIZING",
		},
		{
			name:   "LIVE status",
			status: LIVE,
			want:   "LIVE",
		},
		{
			name:   "DISCONNECTED status",
			status: DISCONNECTED,
			want:   "DISCONNECTED",
		},
		{
			name:   "Unknown status",
			status: SubscriptionStatus(999),
			want:   "UNKNOWN",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.status.String(); got != tt.want {
				t.Errorf("SubscriptionStatus.String() = %v, want %v", got, tt.want)
			}
		})
	}
}

// ============================================================================
// CONSTRUCTOR TESTS
// ============================================================================

func TestNewSubscriptionManager(t *testing.T) {
	// Create a test logger
	testLogger, err := logger.New(&logger.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	// Create a test InformerPool
	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	informerPool := informer.NewInformerPool(nil, clusterManager, testLogger)

	// Create the SubscriptionManager
	manager := NewSubscriptionManager(informerPool, nil, nil, nil, nil, testLogger)
	defer func() { _ = manager.Stop() }()

	// Check the basic initialization
	if manager == nil {
		t.Fatal("NewSubscriptionManager() returned nil")
	}

	if manager.informerPool == nil {
		t.Error("SubscriptionManager.informerPool is nil")
	}

	if manager.logger == nil {
		t.Error("SubscriptionManager.logger is nil")
	}

	if manager.subscriptions == nil {
		t.Error("SubscriptionManager.subscriptions is nil")
	}

	// Check that the context is not cancelled
	select {
	case <-manager.ctx.Done():
		t.Error("SubscriptionManager context is already cancelled")
	default:
		// Expected behavior
	}

	// Check the initial state
	if count := manager.GetSubscriptionCount(); count != 0 {
		t.Errorf("Expected 0 subscriptions, got %d", count)
	}
}

// ============================================================================
// CRUD TESTS
// ============================================================================

func TestSubscriptionManager_generateSubscriptionID(t *testing.T) {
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

	informerPool := informer.NewInformerPool(nil, clusterManager, testLogger)
	manager := NewSubscriptionManager(informerPool, nil, nil, nil, nil, testLogger)
	defer func() { _ = manager.Stop() }()

	// Generate several IDs
	ids := make(map[string]bool)
	for i := 0; i < 100; i++ {
		id := manager.generateSubscriptionID()

		// Check that the ID is not empty
		if id == "" {
			t.Error("generateSubscriptionID() returned empty string")
		}

		// Check uniqueness
		if ids[id] {
			t.Errorf("generateSubscriptionID() returned duplicate ID: %s", id)
		}
		ids[id] = true

		// Check the UUID format (36 characters)
		if len(id) != 36 {
			t.Errorf("generateSubscriptionID() returned invalid UUID format: %s", id)
		}
	}
}

func TestSubscriptionManager_SubscriptionOperations(t *testing.T) {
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

	informerPool := informer.NewInformerPool(nil, clusterManager, testLogger)
	manager := NewSubscriptionManager(informerPool, nil, nil, nil, nil, testLogger)
	defer func() { _ = manager.Stop() }()

	// Create a test subscription
	subscription := &Subscription{
		subscriptionID: manager.generateSubscriptionID(),
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		status:         INITIALIZING,
		createdAt:      time.Now(),
		lastActivity:   time.Now(),
	}

	t.Run("Add subscription", func(t *testing.T) {
		manager.addSubscription(subscription)

		if count := manager.GetSubscriptionCount(); count != 1 {
			t.Errorf("Expected 1 subscription, got %d", count)
		}

		// Check that the subscription is found
		retrieved, exists := manager.getSubscription(subscription.subscriptionID)
		if !exists {
			t.Error("Subscription not found after adding")
		}
		if retrieved.subscriptionID != subscription.subscriptionID {
			t.Error("Retrieved subscription has different ID")
		}
	})

	t.Run("Get all subscriptions", func(t *testing.T) {
		allSubs := manager.GetAllSubscriptions()
		if len(allSubs) != 1 {
			t.Errorf("Expected 1 subscription in GetAllSubscriptions(), got %d", len(allSubs))
		}

		sub, exists := allSubs[subscription.subscriptionID]
		if !exists {
			t.Error("Subscription not found in GetAllSubscriptions()")
		}
		if sub.subscriptionID != subscription.subscriptionID {
			t.Error("Subscription ID mismatch in GetAllSubscriptions()")
		}
	})

	t.Run("Remove subscription", func(t *testing.T) {
		manager.removeSubscription(subscription.subscriptionID)

		if count := manager.GetSubscriptionCount(); count != 0 {
			t.Errorf("Expected 0 subscriptions after removal, got %d", count)
		}

		// Check that the subscription is removed
		_, exists := manager.getSubscription(subscription.subscriptionID)
		if exists {
			t.Error("Subscription still exists after removal")
		}
	})
}

// ============================================================================
// SUBSCRIPTION GETTERS/SETTERS TESTS
// ============================================================================

func TestSubscription_GettersSetters(t *testing.T) {
	subscription := &Subscription{
		subscriptionID: "test-id",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		status:         INITIALIZING,
		createdAt:      time.Now(),
		lastActivity:   time.Now(),
	}

	// Create filters for testing
	filters, err := NewResourceFilters("app=test", "status.phase=Running", "default", "")
	if err != nil {
		t.Fatalf("Failed to create filters: %v", err)
	}
	subscription.filters = filters

	// Test the getters
	if got := subscription.GetSubscriptionID(); got != "test-id" {
		t.Errorf("GetSubscriptionID() = %v, want %v", got, "test-id")
	}

	if got := subscription.GetClusterName(); got != "test-cluster" {
		t.Errorf("GetClusterName() = %v, want %v", got, "test-cluster")
	}

	if got := subscription.GetResourceType(); got != "pods" {
		t.Errorf("GetResourceType() = %v, want %v", got, "pods")
	}

	if got := subscription.GetNamespace(); got != "default" {
		t.Errorf("GetNamespace() = %v, want %v", got, "default")
	}

	if got := subscription.GetLabelSelector(); got != "app=test" {
		t.Errorf("GetLabelSelector() = %v, want %v", got, "app=test")
	}

	if got := subscription.GetFieldSelector(); got != "status.phase=Running" {
		t.Errorf("GetFieldSelector() = %v, want %v", got, "status.phase=Running")
	}

	if got := subscription.GetStatus(); got != INITIALIZING {
		t.Errorf("GetStatus() = %v, want %v", got, INITIALIZING)
	}

	// Test the status setter
	oldActivity := subscription.GetLastActivity()
	time.Sleep(1 * time.Millisecond) // A short pause so the time changes

	subscription.SetStatus(LIVE)
	if got := subscription.GetStatus(); got != LIVE {
		t.Errorf("After SetStatus(LIVE), GetStatus() = %v, want %v", got, LIVE)
	}

	// Check that lastActivity was updated
	newActivity := subscription.GetLastActivity()
	if !newActivity.After(oldActivity) {
		t.Error("LastActivity should be updated after SetStatus()")
	}
}

func TestSubscription_GetSubscriptionInfo(t *testing.T) {
	now := time.Now()
	subscription := &Subscription{
		subscriptionID: "test-id",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		status:         LIVE,
		createdAt:      now,
		lastActivity:   now,
	}

	// Create filters for testing
	filters, err := NewResourceFilters("app=test", "status.phase=Running", "default", "")
	if err != nil {
		t.Fatalf("Failed to create filters: %v", err)
	}
	subscription.filters = filters

	info := subscription.GetSubscriptionInfo()

	if info.SubscriptionID != "test-id" {
		t.Errorf("SubscriptionInfo.SubscriptionID = %v, want %v", info.SubscriptionID, "test-id")
	}

	if info.ClusterName != "test-cluster" {
		t.Errorf("SubscriptionInfo.ClusterName = %v, want %v", info.ClusterName, "test-cluster")
	}

	if info.ResourceType != "pods" {
		t.Errorf("SubscriptionInfo.ResourceType = %v, want %v", info.ResourceType, "pods")
	}

	if info.Namespace != "default" {
		t.Errorf("SubscriptionInfo.Namespace = %v, want %v", info.Namespace, "default")
	}

	if info.LabelSelector != "app=test" {
		t.Errorf("SubscriptionInfo.LabelSelector = %v, want %v", info.LabelSelector, "app=test")
	}

	if info.FieldSelector != "status.phase=Running" {
		t.Errorf("SubscriptionInfo.FieldSelector = %v, want %v", info.FieldSelector, "status.phase=Running")
	}

	if info.Status != LIVE {
		t.Errorf("SubscriptionInfo.Status = %v, want %v", info.Status, "LIVE")
	}
}

// ============================================================================
// LIFECYCLE TESTS
// ============================================================================

func TestSubscriptionManager_Stop(t *testing.T) {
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

	informerPool := informer.NewInformerPool(nil, clusterManager, testLogger)
	manager := NewSubscriptionManager(informerPool, nil, nil, nil, nil, testLogger)

	// Add several test subscriptions
	for i := 0; i < 3; i++ {
		subscription := &Subscription{
			subscriptionID: manager.generateSubscriptionID(),
			clusterName:    "test-cluster",
			resourceType:   "pods",
			namespace:      "default",
			status:         LIVE,
			createdAt:      time.Now(),
			lastActivity:   time.Now(),
			ctx:            manager.ctx,
			cancel:         func() {}, // Dummy cancel
		}
		manager.addSubscription(subscription)
	}

	// Check the initial state
	if count := manager.GetSubscriptionCount(); count != 3 {
		t.Errorf("Expected 3 subscriptions before Stop(), got %d", count)
	}

	// Stop the manager
	err = manager.Stop()
	if err != nil {
		t.Errorf("Stop() returned error: %v", err)
	}

	// Check that the context is cancelled
	select {
	case <-manager.ctx.Done():
		// Expected behavior
	default:
		t.Error("SubscriptionManager context is not cancelled after Stop()")
	}

	// Check that all subscriptions are removed
	if count := manager.GetSubscriptionCount(); count != 0 {
		t.Errorf("Expected 0 subscriptions after Stop(), got %d", count)
	}
}
