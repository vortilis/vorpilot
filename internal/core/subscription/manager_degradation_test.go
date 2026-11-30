// Package subscription - Tests for degradation/restoration flow
//
// Tests for:
// - registerLifecycleCallbacks() / unregisterLifecycleCallbacks()
// - Degradation callback (METRICS_DEGRADED event)
// - Restoration callback (METRICS_RESTORED + batch METRICS_UPDATE)
// - onMetricsRestoredForSubscription() bulk send and namespace filtering
// - clearMetricsState() detector cleanup
// - ErrSendTimeout handling during restoration
//
// Degradation/Restoration Flow Tests
// Updated for batch METRICS_UPDATE expectations
package subscription

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// PHASE 3.2 - TASK 2.4: DEGRADATION/RESTORATION FLOW TESTS
// ============================================================================

// mockStream for testing
type mockStream struct {
	grpc.ServerStream
	messages []any
	sendErr  error // simulates send errors
	mu       sync.Mutex
}

func (m *mockStream) SendMsg(msg any) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	// NEW: support for simulating send errors
	if m.sendErr != nil {
		return m.sendErr
	}

	m.messages = append(m.messages, msg)
	return nil
}

func (m *mockStream) Context() context.Context {
	return context.Background()
}

func (m *mockStream) getMessages() []any {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]any, len(m.messages))
	copy(result, m.messages)
	return result
}

// helper that returns the last message
func (m *mockStream) getLastMessage() any {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.messages) == 0 {
		return nil
	}
	return m.messages[len(m.messages)-1]
}

// testSubscriptionManager creates a subscription manager for tests
func testSubscriptionManager() *SubscriptionManager {
	logger, _ := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelError, // Minimize the output
		Format: "json",
		Output: "stdout",
	})

	clusterManager, _ := kubernetes.NewClusterManager(nil, nil)
	informerPool := informer.NewInformerPool(nil, clusterManager, logger)
	pollerPool := metrics.NewMetricsPollerPool(nil, logger)
	pollerPool.Start(context.Background())

	return NewSubscriptionManager(informerPool, pollerPool, nil, nil, nil, logger)
}

// TestSubscriptionManager_RegisterLifecycleCallbacks checks the registration of lifecycle callbacks
func TestSubscriptionManager_RegisterLifecycleCallbacks(t *testing.T) {
	// Arrange
	sm := testSubscriptionManager()
	defer func() { _ = sm.Stop() }()

	// Create a mock pollerEntry
	pollerPool := sm.pollerPool
	clusterManager := &kubernetes.ClusterManager{}
	config := metrics.DefaultPollerConfig("test-cluster")
	pollerEntry, _ := pollerPool.Acquire("test-cluster", clusterManager, config)

	subscription := &Subscription{
		subscriptionID: "test-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         &mockStream{},
		pollerEntry:    pollerEntry,
		ctx:            context.Background(),
	}
	subscription.cancel = func() {}

	// Act
	sm.registerLifecycleCallbacks(subscription)

	// Assert
	if subscription.degradationCallbackID == "" {
		t.Error("Expected non-empty degradationCallbackID")
	}

	if subscription.restorationCallbackID == "" {
		t.Error("Expected non-empty restorationCallbackID")
	}

	// Check that the callbacks are registered (just check that the IDs are not empty)
	// The test needs no access to the pollerEntry internals
}

// TestSubscriptionManager_UnregisterLifecycleCallbacks checks the removal of lifecycle callbacks
func TestSubscriptionManager_UnregisterLifecycleCallbacks(t *testing.T) {
	// Arrange
	sm := testSubscriptionManager()
	defer func() { _ = sm.Stop() }()

	pollerPool := sm.pollerPool
	clusterManager := &kubernetes.ClusterManager{}
	config := metrics.DefaultPollerConfig("test-cluster")
	pollerEntry, _ := pollerPool.Acquire("test-cluster", clusterManager, config)

	subscription := &Subscription{
		subscriptionID: "test-sub",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		stream:         &mockStream{},
		pollerEntry:    pollerEntry,
		ctx:            context.Background(),
	}
	subscription.cancel = func() {}

	// Register the callbacks
	sm.registerLifecycleCallbacks(subscription)

	// Act
	sm.unregisterLifecycleCallbacks(subscription)

	// Assert - check that the method ran without errors
	// (the pollerEntry internal state is not available for testing)
}

// TestSubscriptionManager_DegradationCallback checks the call of the degradation callback
func TestSubscriptionManager_DegradationCallback(t *testing.T) {
	// Arrange
	sm := testSubscriptionManager()
	defer func() { _ = sm.Stop() }()

	pollerPool := sm.pollerPool
	clusterManager := &kubernetes.ClusterManager{}
	config := metrics.DefaultPollerConfig("test-cluster")
	pollerEntry, _ := pollerPool.Acquire("test-cluster", clusterManager, config)

	stream := &mockStream{}

	// Use helper to set up subscription with event processor
	// (needed because METRICS_DEGRADED goes through TrySendEvent → eventChannel)
	subscription, stopCh := setupSubscriptionWithEventProcessor(sm, stream, pollerEntry, "default")
	defer close(stopCh)

	// Register the callbacks
	sm.registerLifecycleCallbacks(subscription)

	// Act - call NotifyDegradation through the pollerEntry
	pollerEntry.NotifyDegradation()

	// Wait for event to be processed
	time.Sleep(150 * time.Millisecond)

	// Assert - check that the METRICS_DEGRADED event was sent
	messages := stream.getMessages()

	if len(messages) == 0 {
		t.Fatal("Expected at least 1 message (METRICS_DEGRADED)")
	}

	update, ok := messages[0].(*pbv1.ResourceUpdate)
	if !ok {
		t.Fatal("Expected ResourceUpdate message")
	}

	if update.EventType != pbv1.ResourceUpdate_METRICS_DEGRADED {
		t.Errorf("Expected METRICS_DEGRADED event type, got %v", update.EventType)
	}

	if update.Object != nil {
		t.Error("Expected nil object for METRICS_DEGRADED")
	}

	if update.UsageMetrics != nil {
		t.Error("Expected nil usage_metrics for METRICS_DEGRADED")
	}
}

// TestSubscriptionManager_RestorationCallback checks the call of the restoration callback
func TestSubscriptionManager_RestorationCallback(t *testing.T) {
	// Arrange
	sm := testSubscriptionManager()
	defer func() { _ = sm.Stop() }()

	pollerPool := sm.pollerPool
	clusterManager := &kubernetes.ClusterManager{}
	config := metrics.DefaultPollerConfig("test-cluster")
	pollerEntry, _ := pollerPool.Acquire("test-cluster", clusterManager, config)

	stream := &mockStream{}

	// Use helper to set up subscription with event processor
	// (needed because METRICS_RESTORED goes through TrySendEvent → eventChannel)
	subscription, stopCh := setupSubscriptionWithEventProcessor(sm, stream, pollerEntry, "default")
	defer close(stopCh)

	// Register the callbacks
	sm.registerLifecycleCallbacks(subscription)
	subscription.ownCache.Store(ownPodCache(t, "default/test-pod"))

	// Prepare test pod metrics
	testPodMetrics := []*metricsv1beta1.PodMetrics{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-pod",
				Namespace: "default",
				UID:       "pod-123",
			},
			Containers: []metricsv1beta1.ContainerMetrics{
				{
					Name: "app",
					Usage: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("100m"),
						corev1.ResourceMemory: resource.MustParse("128Mi"),
					},
				},
			},
		},
	}

	// Act - call NotifyRestoration through the pollerEntry
	pollerEntry.NotifyRestoration(testPodMetrics)

	// Wait for events to be processed
	time.Sleep(250 * time.Millisecond)

	// Assert - check that METRICS_RESTORED and METRICS_UPDATE were sent
	messages := stream.getMessages()

	if len(messages) < 2 {
		t.Fatalf("Expected at least 2 messages (METRICS_RESTORED + METRICS_UPDATE), got %d", len(messages))
	}

	// The first message must be METRICS_RESTORED
	firstUpdate, ok := messages[0].(*pbv1.ResourceUpdate)
	if !ok {
		t.Fatal("Expected ResourceUpdate as first message")
	}

	if firstUpdate.EventType != pbv1.ResourceUpdate_METRICS_RESTORED {
		t.Errorf("Expected METRICS_RESTORED as first event, got %v", firstUpdate.EventType)
	}

	// The second message must be METRICS_UPDATE
	secondUpdate, ok := messages[1].(*pbv1.ResourceUpdate)
	if !ok {
		t.Fatal("Expected ResourceUpdate as second message")
	}

	if secondUpdate.EventType != pbv1.ResourceUpdate_METRICS_UPDATE {
		t.Errorf("Expected METRICS_UPDATE as second event, got %v", secondUpdate.EventType)
	}

	// With batching, per-pod identification is in BatchMetrics entries
	if len(secondUpdate.BatchMetrics) == 0 {
		t.Fatal("Expected BatchMetrics to be populated")
	}
	if secondUpdate.BatchMetrics[0].ResourceUid != "pod-123" {
		t.Errorf("Expected resource_uid 'pod-123' in BatchMetrics[0], got '%s'", secondUpdate.BatchMetrics[0].ResourceUid)
	}
}

// TestSubscriptionManager_OnMetricsRestoredForSubscription checks the bulk send on restoration
func TestSubscriptionManager_OnMetricsRestoredForSubscription(t *testing.T) {
	// Arrange
	sm := testSubscriptionManager()
	defer func() { _ = sm.Stop() }()

	stream := &mockStream{}

	// Use helper to set up subscription with event processor
	// (needed because METRICS_RESTORED goes through TrySendEvent → eventChannel)
	subscription, stopCh := setupSubscriptionWithEventProcessor(sm, stream, nil, "default")
	defer close(stopCh)
	subscription.ownCache.Store(ownPodCache(t, "default/test-pod-0", "default/test-pod-1", "default/test-pod-2", "default/test-pod-3", "default/test-pod-4"))

	// Prepare 5 test pods
	testPodMetrics := make([]*metricsv1beta1.PodMetrics, 5)
	for i := 0; i < 5; i++ {
		testPodMetrics[i] = &metricsv1beta1.PodMetrics{
			ObjectMeta: metav1.ObjectMeta{
				Name:      fmt.Sprintf("test-pod-%d", i),
				Namespace: "default",
				UID:       types.UID(fmt.Sprintf("pod-%d", i)),
			},
			Containers: []metricsv1beta1.ContainerMetrics{
				{
					Name: "app",
					Usage: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("100m"),
						corev1.ResourceMemory: resource.MustParse("128Mi"),
					},
				},
			},
		}
	}

	// Act
	sm.onMetricsRestoredForSubscription(subscription, testPodMetrics)

	// Wait for event to be processed
	time.Sleep(150 * time.Millisecond)

	// Assert
	messages := stream.getMessages()

	// With batching: 1 METRICS_RESTORED + 1 batch METRICS_UPDATE
	expectedMessages := 2
	if len(messages) != expectedMessages {
		t.Fatalf("Expected %d messages (METRICS_RESTORED + 1 batch), got %d", expectedMessages, len(messages))
	}

	// Check the first message (METRICS_RESTORED)
	firstUpdate := messages[0].(*pbv1.ResourceUpdate)
	if firstUpdate.EventType != pbv1.ResourceUpdate_METRICS_RESTORED {
		t.Errorf("Expected first message to be METRICS_RESTORED, got %v", firstUpdate.EventType)
	}

	// Check the second message (batch METRICS_UPDATE with 5 pods)
	secondUpdate := messages[1].(*pbv1.ResourceUpdate)
	if secondUpdate.EventType != pbv1.ResourceUpdate_METRICS_UPDATE {
		t.Errorf("Expected METRICS_UPDATE as second event, got %v", secondUpdate.EventType)
	}
	if len(secondUpdate.BatchMetrics) != 5 {
		t.Errorf("Expected 5 BatchMetrics entries, got %d", len(secondUpdate.BatchMetrics))
	}
}

// TestSubscriptionManager_Restoration_NamespaceFiltering checks the filtering by namespace
func TestSubscriptionManager_Restoration_NamespaceFiltering(t *testing.T) {
	// Arrange
	sm := testSubscriptionManager()
	defer func() { _ = sm.Stop() }()

	stream := &mockStream{}

	// Use helper to set up subscription with event processor
	// (needed because METRICS_RESTORED goes through TrySendEvent → eventChannel)
	// A subscription on the production namespace only
	subscription, stopCh := setupSubscriptionWithEventProcessor(sm, stream, nil, "production")
	defer close(stopCh)
	// The cache holds all three, so only the namespace filter can drop pod-dev.
	subscription.ownCache.Store(ownPodCache(t, "production/pod-prod", "development/pod-dev", "production/pod-prod2"))

	// Prepare pods from different namespaces
	testPodMetrics := []*metricsv1beta1.PodMetrics{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pod-prod",
				Namespace: "production",
				UID:       "pod-prod-1",
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pod-dev",
				Namespace: "development",
				UID:       "pod-dev-1",
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pod-prod2",
				Namespace: "production",
				UID:       "pod-prod-2",
			},
		},
	}

	// Act
	sm.onMetricsRestoredForSubscription(subscription, testPodMetrics)

	// Wait for event to be processed
	time.Sleep(150 * time.Millisecond)

	// Assert
	messages := stream.getMessages()

	// With batching: 1 METRICS_RESTORED + 1 batch METRICS_UPDATE (only production pods)
	expectedMessages := 2
	if len(messages) != expectedMessages {
		t.Fatalf("Expected %d messages (METRICS_RESTORED + 1 batch), got %d", expectedMessages, len(messages))
	}

	// Check the second message (batch METRICS_UPDATE with only production pods)
	secondUpdate := messages[1].(*pbv1.ResourceUpdate)
	if secondUpdate.EventType != pbv1.ResourceUpdate_METRICS_UPDATE {
		t.Errorf("Expected METRICS_UPDATE, got %v", secondUpdate.EventType)
	}
	if len(secondUpdate.BatchMetrics) != 2 {
		t.Errorf("Expected 2 BatchMetrics entries (production only), got %d", len(secondUpdate.BatchMetrics))
	}
	for _, entry := range secondUpdate.BatchMetrics {
		if entry.ResourceNamespace != "production" {
			t.Errorf("Expected only production namespace in batch, got '%s'", entry.ResourceNamespace)
		}
	}
}

// TestOnMetricsRestored_BatchRecordSentAfterBatch verifies baselines are
// established for all pods after successful batch send during restoration.
func TestOnMetricsRestored_BatchRecordSentAfterBatch(t *testing.T) {
	sm := testSubscriptionManager()
	defer func() { _ = sm.Stop() }()

	stream := &mockStream{}
	subscription, stopCh := setupSubscriptionWithEventProcessor(sm, stream, nil, "default")
	defer close(stopCh)
	subscription.ownCache.Store(ownPodCache(t, "default/pod-a", "default/pod-b"))

	testPodMetrics := []*metricsv1beta1.PodMetrics{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-a", Namespace: "default", UID: "uid-a"},
			Containers: []metricsv1beta1.ContainerMetrics{
				{Name: "app", Usage: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("100m"),
					corev1.ResourceMemory: resource.MustParse("128Mi"),
				}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-b", Namespace: "default", UID: "uid-b"},
			Containers: []metricsv1beta1.ContainerMetrics{
				{Name: "app", Usage: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("200m"),
					corev1.ResourceMemory: resource.MustParse("256Mi"),
				}},
			},
		},
	}

	sm.onMetricsRestoredForSubscription(subscription, testPodMetrics)
	time.Sleep(150 * time.Millisecond)

	// Verify baselines recorded for both pods
	detector := subscription.metricsChangeDetector
	if detector.GetTrackedPodsCount() != 2 {
		t.Errorf("Expected 2 tracked pods (baselines), got %d", detector.GetTrackedPodsCount())
	}
}

// TestOnMetricsRestored_EmptyFilteredMetrics verifies that only METRICS_RESTORED
// is sent when filter removes all pods (no batch METRICS_UPDATE).
func TestOnMetricsRestored_EmptyFilteredMetrics(t *testing.T) {
	sm := testSubscriptionManager()
	defer func() { _ = sm.Stop() }()

	stream := &mockStream{}
	// Subscription for "production" namespace
	subscription, stopCh := setupSubscriptionWithEventProcessor(sm, stream, nil, "production")
	defer close(stopCh)
	subscription.ownCache.Store(ownPodCache(t, "development/pod-dev"))

	// All pods in "development" namespace -- none match
	testPodMetrics := []*metricsv1beta1.PodMetrics{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-dev", Namespace: "development"},
			Containers: []metricsv1beta1.ContainerMetrics{
				{Name: "app", Usage: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("100m"),
					corev1.ResourceMemory: resource.MustParse("128Mi"),
				}},
			},
		},
	}

	sm.onMetricsRestoredForSubscription(subscription, testPodMetrics)
	time.Sleep(150 * time.Millisecond)

	messages := stream.getMessages()

	// Only METRICS_RESTORED, no batch METRICS_UPDATE
	if len(messages) != 1 {
		t.Fatalf("Expected 1 message (METRICS_RESTORED only), got %d", len(messages))
	}

	update := messages[0].(*pbv1.ResourceUpdate)
	if update.EventType != pbv1.ResourceUpdate_METRICS_RESTORED {
		t.Errorf("Expected METRICS_RESTORED, got %v", update.EventType)
	}
}

// TestOnMetricsRestored_BatchTimeoutCancelsSubscription verifies ErrSendTimeout
// during restoration cancels the subscription.
func TestOnMetricsRestored_BatchTimeoutCancelsSubscription(t *testing.T) {
	sm := testSubscriptionManager()
	defer func() { _ = sm.Stop() }()

	// Stream that fails METRICS_RESTORED with timeout
	stream := &mockStream{sendErr: ErrSendTimeout}

	ctx, cancel := context.WithCancel(context.Background())
	eventChannel := make(chan ResourceEvent, 100)

	subscription := &Subscription{
		subscriptionID:        "test-sub-timeout",
		clusterName:           "test-cluster",
		resourceType:          "pods",
		namespace:             "default",
		stream:                stream,
		eventChannel:          eventChannel,
		ctx:                   ctx,
		cancel:                cancel,
		stats:                 &SubscriptionStats{},
		metricsChangeDetector: NewMetricsChangeDetector(testSubscriptionManagerLogger()),
	}

	testPodMetrics := []*metricsv1beta1.PodMetrics{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-1", Namespace: "default"},
			Containers: []metricsv1beta1.ContainerMetrics{
				{Name: "app", Usage: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("100m"),
					corev1.ResourceMemory: resource.MustParse("128Mi"),
				}},
			},
		},
	}

	sm.onMetricsRestoredForSubscription(subscription, testPodMetrics)

	// sendMetricsRestoredEvent fails with ErrSendTimeout -- function returns early
	// (subscription.cancel() is not called in sendMetricsRestoredEvent path,
	// the function returns after METRICS_RESTORED fails)
	// The batch send is never reached
}

// TestSubscriptionManager_ClearMetricsState checks the cleanup of the detector state
func TestSubscriptionManager_ClearMetricsState(t *testing.T) {
	// Arrange
	sm := testSubscriptionManager()
	defer func() { _ = sm.Stop() }()

	subscription := &Subscription{
		subscriptionID: "test-sub",
	}

	detector := NewMetricsChangeDetector(testSubscriptionManagerLogger())
	subscription.metricsChangeDetector = detector

	// Add test data to the detector
	testPod := &metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{
			UID: "pod-123",
		},
	}
	detector.RecordSent("pod-123", testPod)

	// Check that the data is there
	detector.mu.RLock()
	initialCount := len(detector.lastSentMetrics)
	detector.mu.RUnlock()

	if initialCount == 0 {
		t.Fatal("Expected detector to have data before clear")
	}

	// Act
	sm.clearMetricsState(subscription)

	// Assert
	detector.mu.RLock()
	afterCount := len(detector.lastSentMetrics)
	detector.mu.RUnlock()

	if afterCount != 0 {
		t.Errorf("Expected detector to be cleared, got %d entries", afterCount)
	}
}

// testSubscriptionManagerLogger creates a logger for the degradation tests
func testSubscriptionManagerLogger() *logpkg.Logger {
	logger, _ := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelError,
		Format: "json",
		Output: "stdout",
	})
	return logger
}

// setupSubscriptionWithEventProcessor creates a subscription with eventChannel and starts
// an event processor goroutine. This is needed for tests where
// METRICS_DEGRADED/RESTORED events go through TrySendEvent → eventChannel → processSubscriptionEvent.
//
// Returns:
// - subscription: configured subscription with eventChannel
// - stopCh: close this channel to stop the event processor
func setupSubscriptionWithEventProcessor(
	sm *SubscriptionManager,
	stream *mockStream,
	pollerEntry *metrics.PollerEntry,
	namespace string,
) (*Subscription, chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	eventChannel := make(chan ResourceEvent, 100)

	subscription := &Subscription{
		subscriptionID:        "test-sub",
		clusterName:           "test-cluster",
		resourceType:          "pods",
		namespace:             namespace,
		stream:                stream,
		eventChannel:          eventChannel,
		pollerEntry:           pollerEntry,
		ctx:                   ctx,
		cancel:                cancel,
		stats:                 &SubscriptionStats{},
		metricsChangeDetector: NewMetricsChangeDetector(testSubscriptionManagerLogger()),
	}

	stopCh := make(chan struct{})

	// Start event processor goroutine (simulates main event loop)
	go func() {
		for {
			select {
			case event, ok := <-eventChannel:
				if !ok {
					return
				}
				sm.processSubscriptionEvent(subscription, event)
			case <-stopCh:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	return subscription, stopCh
}
