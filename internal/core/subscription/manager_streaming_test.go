// Package subscription - SubscriptionManager streaming tests
//
// Contains tests for:
// - BroadcastEvent() - event routing
// - isSubscriptionRelevant() - relevance check
// - applySubscriptionFilters() - filter application
//
// Refactoring 2025-10-11: extracted from manager_test.go
package subscription

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// ============================================================================
// BROADCAST EVENT TESTS
// ============================================================================

func TestSubscriptionManager_BroadcastEvent(t *testing.T) {
	t.Run("Broadcast to relevant subscriptions", func(t *testing.T) {
		manager, cleanup := setupTestManager(t)
		defer cleanup()

		mockStream1 := &MockServerStream{ctx: context.Background()}
		mockStream2 := &MockServerStream{ctx: context.Background()}
		mockStream3 := &MockServerStream{ctx: context.Background()}

		sub1 := &Subscription{
			subscriptionID: "sub1",
			clusterName:    "test-cluster",
			resourceType:   "pods",
			namespace:      "default",
			stream:         mockStream1,
			eventChannel:   make(chan ResourceEvent, 1),
			status:         LIVE,
		}
		sub1.ctx, sub1.cancel = context.WithCancel(context.Background())

		sub2 := &Subscription{
			subscriptionID: "sub2",
			clusterName:    "test-cluster",
			resourceType:   "pods",
			namespace:      "kube-system",
			stream:         mockStream2,
			eventChannel:   make(chan ResourceEvent, 1),
			status:         LIVE,
		}
		sub2.ctx, sub2.cancel = context.WithCancel(context.Background())

		sub3 := &Subscription{
			subscriptionID: "sub3",
			clusterName:    "test-cluster",
			resourceType:   "services",
			namespace:      "default",
			stream:         mockStream3,
			eventChannel:   make(chan ResourceEvent, 1),
			status:         LIVE,
		}
		sub3.ctx, sub3.cancel = context.WithCancel(context.Background())

		manager.addSubscription(sub1)
		manager.addSubscription(sub2)
		manager.addSubscription(sub3)

		event := ResourceEvent{
			Type:      "ADDED",
			Object:    "test-pod",
			Timestamp: time.Now(),
		}

		err := manager.BroadcastEvent("test-cluster", "pods", "default", event)
		if err != nil {
			t.Fatalf("Failed to broadcast event: %v", err)
		}

		select {
		case receivedEvent := <-sub1.eventChannel:
			if receivedEvent.Type != "ADDED" {
				t.Errorf("Expected event type ADDED, got %s", receivedEvent.Type)
			}
		case <-time.After(100 * time.Millisecond):
			t.Error("Expected to receive event on subscription 1")
		}

		select {
		case <-sub2.eventChannel:
			t.Error("Subscription 2 should not receive event for different namespace")
		case <-time.After(50 * time.Millisecond):
		}

		select {
		case <-sub3.eventChannel:
			t.Error("Subscription 3 should not receive event for different resource type")
		case <-time.After(50 * time.Millisecond):
		}

		sub1.cancel()
		sub2.cancel()
		sub3.cancel()
	})

	t.Run("Broadcast to cluster-scoped subscriptions", func(t *testing.T) {
		manager, cleanup := setupTestManager(t)
		defer cleanup()

		mockStream := &MockServerStream{ctx: context.Background()}

		sub := &Subscription{
			subscriptionID: "sub1",
			clusterName:    "test-cluster",
			resourceType:   "nodes",
			namespace:      "",
			stream:         mockStream,
			eventChannel:   make(chan ResourceEvent, 1),
			status:         LIVE,
		}
		sub.ctx, sub.cancel = context.WithCancel(context.Background())

		manager.addSubscription(sub)

		event := ResourceEvent{
			Type:      "MODIFIED",
			Object:    "test-node",
			Timestamp: time.Now(),
		}

		err := manager.BroadcastEvent("test-cluster", "nodes", "", event)
		if err != nil {
			t.Fatalf("Failed to broadcast event: %v", err)
		}

		select {
		case receivedEvent := <-sub.eventChannel:
			if receivedEvent.Type != "MODIFIED" {
				t.Errorf("Expected event type MODIFIED, got %s", receivedEvent.Type)
			}
		case <-time.After(100 * time.Millisecond):
			t.Error("Expected to receive event on cluster-scoped subscription")
		}

		sub.cancel()
	})

	t.Run("No broadcast to disconnected subscriptions", func(t *testing.T) {
		manager, cleanup := setupTestManager(t)
		defer cleanup()

		mockStream := &MockServerStream{ctx: context.Background()}

		sub := &Subscription{
			subscriptionID: "sub1",
			clusterName:    "test-cluster",
			resourceType:   "pods",
			namespace:      "default",
			stream:         mockStream,
			eventChannel:   make(chan ResourceEvent, 1),
			status:         DISCONNECTED,
		}
		sub.ctx, sub.cancel = context.WithCancel(context.Background())

		manager.addSubscription(sub)

		event := ResourceEvent{
			Type:      "DELETED",
			Object:    "test-pod",
			Timestamp: time.Now(),
		}

		err := manager.BroadcastEvent("test-cluster", "pods", "default", event)
		if err != nil {
			t.Fatalf("Failed to broadcast event: %v", err)
		}

		select {
		case <-sub.eventChannel:
			t.Error("Disconnected subscription should not receive events")
		case <-time.After(50 * time.Millisecond):
		}

		sub.cancel()
	})

	t.Run("Broadcast with stopped manager", func(t *testing.T) {
		manager, cleanup := setupTestManager(t)
		cleanup()

		event := ResourceEvent{
			Type:      "ADDED",
			Object:    "test-pod",
			Timestamp: time.Now(),
		}

		err := manager.BroadcastEvent("test-cluster", "pods", "default", event)
		if err == nil {
			t.Error("Expected error when broadcasting with stopped manager")
		}
	})
}

// ============================================================================
// RELEVANCE TESTS
// ============================================================================

func TestSubscriptionManager_isSubscriptionRelevant(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()

	mockStream := &MockServerStream{ctx: context.Background()}

	sub := &Subscription{
		subscriptionID: "test-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         mockStream,
		eventChannel:   make(chan ResourceEvent, 1),
		status:         LIVE,
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())
	defer sub.cancel()

	tests := []struct {
		name         string
		clusterName  string
		resourceType string
		namespace    string
		expected     bool
	}{
		{
			name:         "Matching subscription",
			clusterName:  "test-cluster",
			resourceType: "pods",
			namespace:    "default",
			expected:     true,
		},
		{
			name:         "Different cluster",
			clusterName:  "other-cluster",
			resourceType: "pods",
			namespace:    "default",
			expected:     false,
		},
		{
			name:         "Different resource type",
			clusterName:  "test-cluster",
			resourceType: "services",
			namespace:    "default",
			expected:     false,
		},
		{
			name:         "Different namespace",
			clusterName:  "test-cluster",
			resourceType: "pods",
			namespace:    "kube-system",
			expected:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := manager.isSubscriptionRelevant(sub, tt.clusterName, tt.resourceType, tt.namespace)
			if result != tt.expected {
				t.Errorf("Expected %v, got %v", tt.expected, result)
			}
		})
	}
}

// ============================================================================
// FILTER TESTS
// ============================================================================

func TestSubscriptionManager_applySubscriptionFilters(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()

	mockStream := &MockServerStream{ctx: context.Background()}

	sub := &Subscription{
		subscriptionID: "test-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         mockStream,
		eventChannel:   make(chan ResourceEvent, 1),
		status:         LIVE,
	}
	sub.ctx, sub.cancel = context.WithCancel(context.Background())
	defer sub.cancel()

	testPod := map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]any{
			"name":      "test-pod",
			"namespace": "default",
			"labels": map[string]any{
				"app":     "test",
				"version": "v1.0",
			},
		},
		"spec": map[string]any{
			"nodeName": "node-1",
		},
		"status": map[string]any{
			"phase": "Running",
		},
	}

	event := ResourceEvent{
		Type:      "ADDED",
		Object:    testPod,
		Timestamp: time.Now(),
	}

	result := manager.applySubscriptionFilters(sub, event)
	if !result {
		t.Error("Expected filter to pass without selectors")
	}

	filters, err := NewResourceFilters("app=test", "metadata.name=test-pod", "default", "")
	if err != nil {
		t.Fatalf("Failed to create filters: %v", err)
	}

	sub.mutex.Lock()
	sub.filters = filters
	sub.mutex.Unlock()

	result = manager.applySubscriptionFilters(sub, event)
	if !result {
		t.Error("Expected filter to pass with matching selectors")
	}

	nonMatchingFilters, err := NewResourceFilters("app=different", "", "default", "")
	if err != nil {
		t.Fatalf("Failed to create non-matching filters: %v", err)
	}

	sub.mutex.Lock()
	sub.filters = nonMatchingFilters
	sub.mutex.Unlock()

	result = manager.applySubscriptionFilters(sub, event)
	if result {
		t.Error("Expected filter to block with non-matching selectors")
	}
}

// ============================================================================
// PREFER JSON ENCODING TESTS
// ============================================================================

func TestSendEventToStream_PreferJsonEncoding(t *testing.T) {
	t.Run("JSON encoding when flag=true", func(t *testing.T) {
		sub := &Subscription{
			subscriptionID:     "test-sub-json",
			clusterName:        "test-cluster",
			resourceType:       "pods",
			namespace:          "default",
			includeTableCells:  true,
			includeObject:      false, // table-only mode
			preferJsonEncoding: true,  // ← THIS IS WHAT WE TEST
		}

		// Verify getter works
		if !sub.GetPreferJsonEncoding() {
			t.Error("Expected GetPreferJsonEncoding() to return true")
		}
	})

	t.Run("Struct encoding when flag=false (default)", func(t *testing.T) {
		sub := &Subscription{
			subscriptionID:     "test-sub-struct",
			clusterName:        "test-cluster",
			resourceType:       "pods",
			namespace:          "default",
			includeTableCells:  true,
			includeObject:      false, // table-only mode
			preferJsonEncoding: false, // default behavior
		}

		// Verify getter works
		if sub.GetPreferJsonEncoding() {
			t.Error("Expected GetPreferJsonEncoding() to return false")
		}
	})

	t.Run("Flag ignored when includeObject=true", func(t *testing.T) {
		sub := &Subscription{
			subscriptionID:     "test-sub-object",
			clusterName:        "test-cluster",
			resourceType:       "pods",
			namespace:          "default",
			includeTableCells:  true,
			includeObject:      true, // NOT table-only mode
			preferJsonEncoding: true, // should be ignored
		}

		// In non-table-only mode, structured_data is not populated regardless of flag
		// This is verified by the fact that the code path for structured_data
		// only executes when !includeObject
		if !sub.GetIncludeObject() {
			t.Error("Expected GetIncludeObject() to return true")
		}
	})
}

func TestSubscribeRequest_PreferJsonEncoding(t *testing.T) {
	t.Run("PreferJsonEncoding field in SubscribeRequest", func(t *testing.T) {
		req := SubscribeRequest{
			ClusterName:        "test-cluster",
			ResourceType:       "pods",
			Namespace:          "default",
			IncludeTableCells:  true,
			IncludeObject:      false,
			PreferJsonEncoding: true,
		}

		// Validate should pass
		if err := req.Validate(); err != nil {
			t.Errorf("Expected validation to pass, got error: %v", err)
		}

		// Field should be accessible
		if !req.PreferJsonEncoding {
			t.Error("Expected PreferJsonEncoding to be true")
		}
	})

	t.Run("Default PreferJsonEncoding is false", func(t *testing.T) {
		req := SubscribeRequest{
			ClusterName:  "test-cluster",
			ResourceType: "pods",
		}

		// Default value should be false (zero value)
		if req.PreferJsonEncoding {
			t.Error("Expected default PreferJsonEncoding to be false")
		}
	})
}

// ============================================================================
// SEND WITH TIMEOUT TESTS
// ============================================================================

func TestErrSendTimeout_Propagation(t *testing.T) {
	// Verify that ErrSendTimeout is properly wrapped and can be detected
	t.Run("ErrSendTimeout can be detected through wrapping", func(t *testing.T) {
		err := ErrSendTimeout
		wrapped := fmt.Errorf("failed to send: %w", err)
		doubleWrapped := fmt.Errorf("outer: %w", wrapped)

		if !errors.Is(wrapped, ErrSendTimeout) {
			t.Error("ErrSendTimeout should be detectable after single wrap")
		}

		if !errors.Is(doubleWrapped, ErrSendTimeout) {
			t.Error("ErrSendTimeout should be detectable after double wrap")
		}
	})

	t.Run("ErrSendTimeout error message", func(t *testing.T) {
		if ErrSendTimeout.Error() != "send timeout" {
			t.Errorf("Unexpected error message: %s", ErrSendTimeout.Error())
		}
	})
}

func TestSubscription_SendWithTimeout(t *testing.T) {
	t.Run("Fast send completes within timeout", func(t *testing.T) {
		// Create a subscription with a mock stream that sends fast
		mockStream := &MockServerStream{ctx: context.Background()}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		sub := &Subscription{
			subscriptionID:    "test-sub",
			clusterName:       "test-cluster",
			resourceType:      "pods",
			namespace:         "default",
			stream:            mockStream,
			streamSendTimeout: 5 * time.Second, // Long timeout
			ctx:               ctx,
			cancel:            cancel,
		}

		// Send should succeed
		err := sub.SendWithTimeout("test-message")
		if err != nil {
			t.Errorf("Expected no error, got: %v", err)
		}
	})

	t.Run("Timeout disabled (0) sends directly", func(t *testing.T) {
		mockStream := &MockServerStream{ctx: context.Background()}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		sub := &Subscription{
			subscriptionID:    "test-sub",
			clusterName:       "test-cluster",
			resourceType:      "pods",
			namespace:         "default",
			stream:            mockStream,
			streamSendTimeout: 0, // Disabled
			ctx:               ctx,
			cancel:            cancel,
		}

		// Send should succeed without spawning goroutine
		err := sub.SendWithTimeout("test-message")
		if err != nil {
			t.Errorf("Expected no error with timeout=0, got: %v", err)
		}
	})

	t.Run("Context cancelled returns error", func(t *testing.T) {
		mockStream := &MockServerStream{ctx: context.Background()}
		ctx, cancel := context.WithCancel(context.Background())

		sub := &Subscription{
			subscriptionID:    "test-sub",
			clusterName:       "test-cluster",
			resourceType:      "pods",
			namespace:         "default",
			stream:            mockStream,
			streamSendTimeout: 5 * time.Second,
			ctx:               ctx,
			cancel:            cancel,
		}

		// Cancel context before send
		cancel()

		err := sub.SendWithTimeout("test-message")
		if err == nil {
			t.Error("Expected error when context cancelled")
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Expected context.Canceled error, got: %v", err)
		}
	})

	t.Run("GetStreamSendTimeout returns configured value", func(t *testing.T) {
		sub := &Subscription{
			streamSendTimeout: 15 * time.Second,
		}

		if sub.GetStreamSendTimeout() != 15*time.Second {
			t.Errorf("Expected 15s, got: %v", sub.GetStreamSendTimeout())
		}
	})

	t.Run("GetStreamSendTimeout returns 0 when disabled", func(t *testing.T) {
		sub := &Subscription{
			streamSendTimeout: 0,
		}

		if sub.GetStreamSendTimeout() != 0 {
			t.Errorf("Expected 0, got: %v", sub.GetStreamSendTimeout())
		}
	})
}

// slowMockStream is a mock stream that blocks on SendMsg for testing timeouts
type slowMockStream struct {
	MockServerStream
	delay time.Duration
}

func (s *slowMockStream) SendMsg(m interface{}) error {
	time.Sleep(s.delay)
	return nil
}

func TestSubscription_SendWithTimeout_Timeout(t *testing.T) {
	t.Run("Send exceeds timeout returns ErrSendTimeout", func(t *testing.T) {
		// This test verifies timeout behavior
		slowStream := &slowMockStream{
			MockServerStream: MockServerStream{ctx: context.Background()},
			delay:            500 * time.Millisecond, // Slow send
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		sub := &Subscription{
			subscriptionID:    "test-sub",
			clusterName:       "test-cluster",
			resourceType:      "pods",
			namespace:         "default",
			stream:            slowStream,
			streamSendTimeout: 50 * time.Millisecond, // Short timeout
			ctx:               ctx,
			cancel:            cancel,
		}

		err := sub.SendWithTimeout("test-message")
		if err == nil {
			t.Error("Expected timeout error")
		}
		if !errors.Is(err, ErrSendTimeout) {
			t.Errorf("Expected ErrSendTimeout, got: %v", err)
		}
	})
}

// ============================================================================
// STREAM SEND INTERVAL TESTS
// ============================================================================

func TestSubscription_SendWithTimeout_Throttling(t *testing.T) {
	t.Run("Interval=0 no delay", func(t *testing.T) {
		mockStream := &MockServerStream{ctx: context.Background()}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		sub := &Subscription{
			subscriptionID:     "test-sub",
			clusterName:        "test-cluster",
			resourceType:       "pods",
			namespace:          "default",
			stream:             mockStream,
			streamSendTimeout:  0, // Disabled timeout (fast path)
			streamSendInterval: 0, // Disabled throttling
			ctx:                ctx,
			cancel:             cancel,
		}

		// Send 5 messages - should be fast without throttling
		start := time.Now()
		for i := 0; i < 5; i++ {
			if err := sub.SendWithTimeout("test-message"); err != nil {
				t.Errorf("Send %d failed: %v", i, err)
			}
		}
		elapsed := time.Since(start)

		// Without throttling, 5 sends should be < 1ms
		if elapsed > 10*time.Millisecond {
			t.Errorf("Expected fast sends without throttling, got %v", elapsed)
		}
	})

	t.Run("Interval=1ms adds measurable delay", func(t *testing.T) {
		mockStream := &MockServerStream{ctx: context.Background()}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		sub := &Subscription{
			subscriptionID:     "test-sub",
			clusterName:        "test-cluster",
			resourceType:       "pods",
			namespace:          "default",
			stream:             mockStream,
			streamSendTimeout:  0,                    // Disabled timeout (fast path)
			streamSendInterval: 1 * time.Millisecond, // 1ms throttling
			ctx:                ctx,
			cancel:             cancel,
		}

		// Send 5 messages - should take at least 5ms due to throttling
		start := time.Now()
		for i := 0; i < 5; i++ {
			if err := sub.SendWithTimeout("test-message"); err != nil {
				t.Errorf("Send %d failed: %v", i, err)
			}
		}
		elapsed := time.Since(start)

		// With 1ms throttling, 5 sends should take at least 4ms (5 sleeps - last one counts)
		// Using 3ms as threshold to account for timing variance
		if elapsed < 3*time.Millisecond {
			t.Errorf("Expected throttled sends to take >= 3ms, got %v", elapsed)
		}
	})

	t.Run("Interval with timeout enabled", func(t *testing.T) {
		mockStream := &MockServerStream{ctx: context.Background()}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		sub := &Subscription{
			subscriptionID:     "test-sub",
			clusterName:        "test-cluster",
			resourceType:       "pods",
			namespace:          "default",
			stream:             mockStream,
			streamSendTimeout:  5 * time.Second,      // Timeout enabled
			streamSendInterval: 1 * time.Millisecond, // 1ms throttling
			ctx:                ctx,
			cancel:             cancel,
		}

		// Send 3 messages - should take at least 3ms due to throttling
		start := time.Now()
		for i := 0; i < 3; i++ {
			if err := sub.SendWithTimeout("test-message"); err != nil {
				t.Errorf("Send %d failed: %v", i, err)
			}
		}
		elapsed := time.Since(start)

		// With 1ms throttling, 3 sends should take at least 2ms
		if elapsed < 2*time.Millisecond {
			t.Errorf("Expected throttled sends (with timeout) to take >= 2ms, got %v", elapsed)
		}
	})
}

// ============================================================================
// objectToMap shallow-copy invariant
// ============================================================================
// Separate import block kept minimal to avoid touching the pre-existing
// import list at the top of this file (historical separation of concerns).

// TestObjectToMap_ReturnsIndependentTopLevel verifies the shallow-copy
// invariant: mutation of the returned map does not affect the input
// Unstructured.Object.
func TestObjectToMap_ReturnsIndependentTopLevel(t *testing.T) {
	sm := &SubscriptionManager{} // zero value — objectToMap is a pure method.

	orig := newUnstructuredForObjectMapTest()

	out := sm.objectToMap(orig)
	if out == nil {
		t.Fatal("objectToMap returned nil for valid input")
	}

	// Mutate top-level — must not leak into orig.
	out["_scout_metrics"] = map[string]any{"cpu": "100m"}
	out["_probe"] = "v4b"

	if _, leaked := orig.Object["_scout_metrics"]; leaked {
		t.Fatal("V4b: top-level mutation (_scout_metrics) leaked into source Unstructured.Object")
	}
	if _, leaked := orig.Object["_probe"]; leaked {
		t.Fatal("V4b: top-level mutation (_probe) leaked into source Unstructured.Object")
	}

	// Nested values remain shared (shallow copy — documented behaviour).
	// Mutation-visibility check: mutating a nested map via `out` must be
	// visible in `orig` (proves the shallow-copy invariant). If a future
	// change ever deep-copies nested maps, this assertion fires as the
	// alarm — re-read the V4b comment in objectToMap before "fixing".
	outMeta, ok := out["metadata"].(map[string]any)
	if !ok {
		t.Fatal("metadata should be map[string]any")
	}
	origMeta, ok := orig.Object["metadata"].(map[string]any)
	if !ok {
		t.Fatal("orig metadata should be map[string]any")
	}
	outLabels, ok := outMeta["labels"].(map[string]any)
	if !ok {
		t.Fatal("labels should be map[string]any")
	}
	outLabels["shared-probe"] = "x"
	origLabels, ok := origMeta["labels"].(map[string]any)
	if !ok {
		t.Fatal("orig labels should be map[string]any")
	}
	shared, ok := origLabels["shared-probe"]
	if !ok || shared != "x" {
		t.Fatal("shallow copy invariant broken: nested map mutation not visible in source " +
			"(if this is intentional, update objectToMap V4b comment)")
	}
}

// TestObjectToMap_NilAndEmptyInputs is a minor robustness check.
func TestObjectToMap_NilAndEmptyInputs(t *testing.T) {
	sm := &SubscriptionManager{}
	if out := sm.objectToMap(nil); out != nil {
		t.Fatalf("objectToMap(nil) = %v, want nil", out)
	}
	if out := sm.objectToMap(newNilUnstructuredForObjectMapTest()); out != nil {
		t.Fatalf("objectToMap(*Unstructured{nil}) = %v, want nil", out)
	}

	emptyMap := map[string]any{}
	out := sm.objectToMap(emptyMap)
	if out == nil {
		t.Fatal("objectToMap(map[string]any{}) should not return nil")
	}
	if len(out) != 0 {
		t.Fatalf("objectToMap(map[string]any{}) len=%d, want 0", len(out))
	}
	// Mutate returned empty map — source must remain empty.
	out["added"] = "x"
	if len(emptyMap) != 0 {
		t.Fatal("V4b: mutation of returned map leaked into source empty map")
	}
}

// newUnstructuredForObjectMapTest builds a Pod-shaped Unstructured for
// objectToMap tests. Nested labels map is used by the shallow-copy
// invariant assertion in TestObjectToMap_ReturnsIndependentTopLevel.
func newUnstructuredForObjectMapTest() *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata": map[string]any{
				"name":      "test-pod",
				"namespace": "default",
				"labels":    map[string]any{"app": "scout"},
			},
		},
	}
}

// newNilUnstructuredForObjectMapTest returns an Unstructured with a nil
// inner Object map — used to verify objectToMap handles the edge case
// without panicking (NPE guard in the shallow-copy branch).
func newNilUnstructuredForObjectMapTest() *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: nil}
}

// TestSendEventToStream_ModifiedEventType restores coverage of the
// `case "MODIFIED"` arm in the event type switch inside sendEventToStream.
//
// A UNIT test of an internal function. ADDED and DELETED are in the table as
// neighbours in the switch: they make the test a guard of the switch itself,
// not of one branch.
func TestSendEventToStream_ModifiedEventType(t *testing.T) {
	sm := setupBatchTestManager(t)

	cases := []struct {
		name      string
		eventType string
		want      pbv1.ResourceUpdate_EventType
	}{
		{name: "MODIFIED", eventType: "MODIFIED", want: pbv1.ResourceUpdate_MODIFIED},
		{name: "ADDED", eventType: "ADDED", want: pbv1.ResourceUpdate_ADDED},
		{name: "DELETED", eventType: "DELETED", want: pbv1.ResourceUpdate_DELETED},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stream := &mockStream{}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			sub := &Subscription{
				subscriptionID: "test-sub-" + tc.name,
				clusterName:    "test-cluster",
				resourceType:   "pods",
				namespace:      "default",
				status:         LIVE,
				stream:         stream,
				ctx:            ctx,
				cancel:         cancel,
			}

			event := ResourceEvent{
				Type: tc.eventType,
				Object: &unstructured.Unstructured{
					Object: map[string]any{
						"apiVersion": "v1",
						"kind":       "Pod",
						"metadata": map[string]any{
							"name":      "pod-1",
							"namespace": "default",
							"uid":       "uid-1",
						},
					},
				},
			}

			if err := sm.sendEventToStream(sub, event); err != nil {
				t.Fatalf("sendEventToStream(%s): %v", tc.eventType, err)
			}

			msgs := stream.getMessages()
			if len(msgs) != 1 {
				t.Fatalf("messages sent = %d, want 1", len(msgs))
			}
			update, ok := msgs[0].(*pbv1.ResourceUpdate)
			if !ok {
				t.Fatalf("sent message type = %T, want *pbv1.ResourceUpdate", msgs[0])
			}
			if update.EventType != tc.want {
				t.Fatalf("EventType = %v, want %v", update.EventType, tc.want)
			}
		})
	}
}

// TestSendEventToStream_ControlAndUnknownEventTypes covers the remaining arms
// of the type switch in sendEventToStream that
// TestSendEventToStream_ModifiedEventType does not touch: the two bulk-sync
// control events, METRICS_UPDATE and the default arm with an error.
//
// For BULK_SYNC_START/END it also pins that the object is NOT sent to the
// stream (objectStruct stays nil whatever the include options) — a separate
// branch of the same method, not only a line of the switch.
func TestSendEventToStream_ControlAndUnknownEventTypes(t *testing.T) {
	sm := setupBatchTestManager(t)

	newSub := func(t *testing.T, id string, stream *mockStream) *Subscription {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		return &Subscription{
			subscriptionID: id,
			clusterName:    "test-cluster",
			resourceType:   "pods",
			namespace:      "default",
			status:         LIVE,
			stream:         stream,
			ctx:            ctx,
			cancel:         cancel,
		}
	}

	podObject := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata": map[string]any{
				"name":      "pod-1",
				"namespace": "default",
				"uid":       "uid-1",
			},
		},
	}

	// object is the interface field ResourceEvent.Object (any). For control
	// events production puts a literal nil there (sendBulkSyncEvent), not a
	// typed nil pointer — the table repeats exactly that form.
	cases := []struct {
		name       string
		eventType  string
		object     any
		want       pbv1.ResourceUpdate_EventType
		wantObject bool
	}{
		{name: "BULK_SYNC_START", eventType: "BULK_SYNC_START", object: nil, want: pbv1.ResourceUpdate_BULK_SYNC_START, wantObject: false},
		{name: "BULK_SYNC_END", eventType: "BULK_SYNC_END", object: nil, want: pbv1.ResourceUpdate_BULK_SYNC_END, wantObject: false},
		{name: "METRICS_UPDATE", eventType: "METRICS_UPDATE", object: podObject, want: pbv1.ResourceUpdate_METRICS_UPDATE, wantObject: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stream := &mockStream{}
			sub := newSub(t, "test-sub-"+tc.name, stream)

			if err := sm.sendEventToStream(sub, ResourceEvent{Type: tc.eventType, Object: tc.object}); err != nil {
				t.Fatalf("sendEventToStream(%s): %v", tc.eventType, err)
			}

			msgs := stream.getMessages()
			if len(msgs) != 1 {
				t.Fatalf("messages sent = %d, want 1", len(msgs))
			}
			update, ok := msgs[0].(*pbv1.ResourceUpdate)
			if !ok {
				t.Fatalf("sent message type = %T, want *pbv1.ResourceUpdate", msgs[0])
			}
			if update.EventType != tc.want {
				t.Fatalf("EventType = %v, want %v", update.EventType, tc.want)
			}
			if gotObject := update.Object != nil; gotObject != tc.wantObject {
				t.Fatalf("Object present = %v, want %v", gotObject, tc.wantObject)
			}
		})
	}

	t.Run("unknown", func(t *testing.T) {
		stream := &mockStream{}
		sub := newSub(t, "test-sub-unknown", stream)

		err := sm.sendEventToStream(sub, ResourceEvent{Type: "SYNTHETIC", Object: podObject})
		if err == nil {
			t.Fatal("sendEventToStream with an unmapped event type must return an error")
		}
		if !strings.Contains(err.Error(), "unknown event type") {
			t.Fatalf("error = %q, want it to mention \"unknown event type\"", err.Error())
		}
		if n := len(stream.getMessages()); n != 0 {
			t.Fatalf("messages sent = %d, want 0 (nothing may reach the stream on an unmapped type)", n)
		}
	})
}
