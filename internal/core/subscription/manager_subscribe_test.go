// Package subscription - SubscriptionManager subscribe/unsubscribe tests
//
// Contains tests for:
// - MockServerStream helper
// - SubscribeRequest validation
// - Subscribe() operation
// - Unsubscribe() operation
// - UnsubscribeByStream() operation
// - Prepopulate batch from Subscribe flow
//
// Refactoring 2025-10-11: extracted from manager_test.go
package subscription

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc/metadata"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/types"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// MOCK HELPERS
// ============================================================================

type MockServerStream struct {
	ctx          context.Context
	sentMessages []interface{}
	// OnSend is an optional callback invoked after each successful SendMsg.
	// Tests that need to observe send events deterministically (e.g. waiting
	// for N heartbeats) wire a non-blocking channel send here. Nil by default,
	// so existing callers are unaffected. Set once before Start; no mutation
	// after (stable-reference pattern).
	OnSend func(msg interface{})
}

func (m *MockServerStream) SetHeader(metadata.MD) error  { return nil }
func (m *MockServerStream) SendHeader(metadata.MD) error { return nil }
func (m *MockServerStream) SetTrailer(metadata.MD)       {}
func (m *MockServerStream) Context() context.Context     { return m.ctx }
func (m *MockServerStream) SendMsg(msg interface{}) error {
	m.sentMessages = append(m.sentMessages, msg)
	if m.OnSend != nil {
		m.OnSend(msg)
	}
	return nil
}
func (m *MockServerStream) RecvMsg(interface{}) error { return nil }

// ============================================================================
// VALIDATION TESTS
// ============================================================================

func TestSubscribeRequest_Validate(t *testing.T) {
	tests := []struct {
		name    string
		request SubscribeRequest
		wantErr bool
	}{
		{
			name: "Valid request",
			request: SubscribeRequest{
				ClusterName:  "test-cluster",
				ResourceType: "pods",
				Namespace:    "default",
			},
			wantErr: false,
		},
		{
			name: "Valid cluster-scoped request",
			request: SubscribeRequest{
				ClusterName:  "test-cluster",
				ResourceType: "nodes",
				Namespace:    "",
			},
			wantErr: false,
		},
		{
			name: "Missing cluster name",
			request: SubscribeRequest{
				ResourceType: "pods",
				Namespace:    "default",
			},
			wantErr: true,
		},
		{
			name: "Missing resource type",
			request: SubscribeRequest{
				ClusterName: "test-cluster",
				Namespace:   "default",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.request.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("SubscribeRequest.Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// ============================================================================
// SUBSCRIBE TESTS
// ============================================================================

func TestSubscriptionManager_Subscribe(t *testing.T) {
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

	streamCtx := context.Background()
	mockStream := &MockServerStream{ctx: streamCtx}

	t.Run("Valid subscription", func(t *testing.T) {
		request := SubscribeRequest{
			ClusterName:   "test-cluster",
			ResourceType:  "pods",
			Namespace:     "default",
			LabelSelector: "app=test",
			FieldSelector: "status.phase=Running",
		}

		subscription, err := manager.Subscribe(request, mockStream)

		if err == nil {
			t.Error("Expected error from Subscribe when no real cluster available")
		}

		if subscription != nil {
			_ = manager.Unsubscribe(subscription.subscriptionID)
		}
	})

	t.Run("Invalid request", func(t *testing.T) {
		invalidRequest := SubscribeRequest{
			ResourceType: "pods",
			Namespace:    "default",
		}

		subscription, err := manager.Subscribe(invalidRequest, mockStream)
		if err == nil {
			t.Error("Expected error for invalid subscribe request")
		}
		if subscription != nil {
			t.Error("Expected nil subscription for invalid request")
		}
	})
}

// ============================================================================
// UNSUBSCRIBE TESTS
// ============================================================================

func TestSubscriptionManager_Unsubscribe(t *testing.T) {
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

	t.Run("Unsubscribe non-existent subscription", func(t *testing.T) {
		// Unsubscribe is idempotent - returns nil for non-existent subscription
		err := manager.Unsubscribe("non-existent-id")
		if err != nil {
			t.Errorf("Expected nil (idempotent) when unsubscribing non-existent subscription, got: %v", err)
		}
	})

	t.Run("Unsubscribe existing subscription", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		subscription := &Subscription{
			subscriptionID: manager.generateSubscriptionID(),
			clusterName:    "test-cluster",
			resourceType:   "pods",
			namespace:      "default",
			status:         LIVE,
			createdAt:      time.Now(),
			lastActivity:   time.Now(),
			ctx:            ctx,
			cancel:         cancel,
			eventChannel:   make(chan ResourceEvent, 10),
		}

		manager.addSubscription(subscription)

		if count := manager.GetSubscriptionCount(); count != 1 {
			t.Errorf("Expected 1 subscription, got %d", count)
		}

		err := manager.Unsubscribe(subscription.subscriptionID)
		if err != nil {
			t.Errorf("Unsubscribe failed: %v", err)
		}

		if count := manager.GetSubscriptionCount(); count != 0 {
			t.Errorf("Expected 0 subscriptions after unsubscribe, got %d", count)
		}

		select {
		case <-subscription.ctx.Done():
		default:
			t.Error("Subscription context should be cancelled after unsubscribe")
		}
	})
}

func TestSubscriptionManager_UnsubscribeByStream(t *testing.T) {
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

	streamCtx1 := context.Background()
	mockStream1 := &MockServerStream{ctx: streamCtx1}

	streamCtx2 := context.Background()
	mockStream2 := &MockServerStream{ctx: streamCtx2}

	t.Run("Unsubscribe by non-existent stream", func(t *testing.T) {
		err := manager.UnsubscribeByStream(mockStream1)
		if err == nil {
			t.Error("Expected error when unsubscribing by non-existent stream")
		}
	})

	t.Run("Unsubscribe by existing stream", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		subscription := &Subscription{
			subscriptionID: manager.generateSubscriptionID(),
			clusterName:    "test-cluster",
			resourceType:   "pods",
			namespace:      "default",
			stream:         mockStream1,
			status:         LIVE,
			createdAt:      time.Now(),
			lastActivity:   time.Now(),
			ctx:            ctx,
			cancel:         cancel,
			eventChannel:   make(chan ResourceEvent, 10),
		}

		manager.addSubscription(subscription)

		if count := manager.GetSubscriptionCount(); count != 1 {
			t.Errorf("Expected 1 subscription, got %d", count)
		}

		err := manager.UnsubscribeByStream(mockStream1)
		if err != nil {
			t.Errorf("UnsubscribeByStream failed: %v", err)
		}

		if count := manager.GetSubscriptionCount(); count != 0 {
			t.Errorf("Expected 0 subscriptions after unsubscribe by stream, got %d", count)
		}

		err = manager.UnsubscribeByStream(mockStream2)
		if err == nil {
			t.Error("Expected error when unsubscribing by different stream")
		}
	})
}

// ============================================================================
// PREPOPULATE BATCH TESTS
// ============================================================================

// TestPrepopulateSentObjectsBatchFromSubscribe verifies that
// prepopulateSentObjectsBatch is called correctly from Subscribe flow.
func TestPrepopulateSentObjectsBatchFromSubscribe(t *testing.T) {
	t.Run("prepopulateSentObjectsBatch populates sentObjects", func(t *testing.T) {
		testLogger, err := logger.New(&logger.Config{
			Level:  "ERROR",
			Format: "text",
			Output: "stdout",
		})
		if err != nil {
			t.Fatalf("Failed to create logger: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		lc := config.LoadLifecycleConfigFromEnv()

		sm := &SubscriptionManager{
			subscriptions:   make(map[string]*Subscription),
			ctx:             ctx,
			cancel:          cancel,
			lifecycleConfig: lc,
			bulkSyncConfig:  &lc.BulkSync,
			logger:          testLogger,
		}

		sub := &Subscription{
			subscriptionID:  "test-batch-1",
			sentObjects:     make(map[string]sentRecord),
			bulkSyncMetrics: types.BulkSyncPhaseMetrics{},
		}

		objects := []interface{}{
			createTestUnstructured("uid-1", "100", "pod-1"),
		}
		mi := informer.NewTestManagedInformer(objects)

		sm.prepopulateSentObjectsBatch(sub, informer.TakeSnapshot(mi))

		sub.sentMutex.RLock()
		count := len(sub.sentObjects)
		sub.sentMutex.RUnlock()

		if count != 1 {
			t.Errorf("Expected 1 sentObject from batch prepopulate, got %d", count)
		}
	})
}

// ============================================================================
// RESOLVE REPAIR INTERVAL TESTS
// ============================================================================

func TestResolveRepairInterval(t *testing.T) {
	lc := config.LoadLifecycleConfigFromEnv()
	// Ensure known default for deterministic tests
	lc.SubscriptionRepair.Interval = 5 * time.Minute

	sm := &SubscriptionManager{
		lifecycleConfig: lc,
	}

	tests := []struct {
		name     string
		input    int32
		expected time.Duration
	}{
		{
			name:     "zero uses server default",
			input:    0,
			expected: 5 * time.Minute,
		},
		{
			name:     "negative leaves repair after drops only",
			input:    -1,
			expected: 0,
		},
		{
			name:     "any negative leaves repair after drops only",
			input:    -100,
			expected: 0,
		},
		{
			name:     "positive uses client value",
			input:    5,
			expected: 5 * time.Minute,
		},
		{
			name:     "one minute explicit",
			input:    1,
			expected: 1 * time.Minute,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sm.resolveRepairInterval(tt.input)
			if got != tt.expected {
				t.Errorf("resolveRepairInterval(%d) = %v, want %v", tt.input, got, tt.expected)
			}
		})
	}
}
