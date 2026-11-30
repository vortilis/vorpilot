// Package subscription - SubscriptionManager metrics tests
//
// Tests for:
// - sendBatchMetricsUpdateEvent() - batch send
// - handleMetricsPolled() - bulk sync skip, batch collection
//
// Batch METRICS_UPDATE into a single gRPC message
package subscription

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// SENDBATCHMETRICSUPDATEEVENT TESTS
// ============================================================================

// TestSendBatchMetricsUpdateEvent_SinglePod verifies batch with 1 pod
func TestSendBatchMetricsUpdateEvent_SinglePod(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mockStream := &MockServerStream{ctx: ctx}
	sub := &Subscription{
		subscriptionID: "test-sub-batch-1",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		ctx:            ctx,
		cancel:         cancel,
		stream:         mockStream,
		stats:          &SubscriptionStats{},
	}

	batch := []*pbv1.BatchPodMetrics{
		{
			ResourceUid:       "uid-1",
			ResourceName:      "pod-1",
			ResourceNamespace: "default",
			UsageMetrics: &pbv1.PodUsageMetrics{
				CpuTotal:    "500m",
				MemoryTotal: "512Mi",
			},
		},
	}

	err := manager.sendBatchMetricsUpdateEvent(sub, batch)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	// Verify single message sent
	if len(mockStream.sentMessages) != 1 {
		t.Fatalf("Expected 1 message, got %d", len(mockStream.sentMessages))
	}

	update, ok := mockStream.sentMessages[0].(*pbv1.ResourceUpdate)
	if !ok {
		t.Fatal("Expected *pbv1.ResourceUpdate")
	}

	if update.EventType != pbv1.ResourceUpdate_METRICS_UPDATE {
		t.Errorf("Expected METRICS_UPDATE, got %v", update.EventType)
	}

	if len(update.BatchMetrics) != 1 {
		t.Errorf("Expected 1 BatchMetrics entry, got %d", len(update.BatchMetrics))
	}

	if update.BatchMetrics[0].ResourceName != "pod-1" {
		t.Errorf("Expected pod-1, got %s", update.BatchMetrics[0].ResourceName)
	}

	// Verify stats incremented once
	if sub.stats.EventsSent != 1 {
		t.Errorf("Expected EventsSent=1, got %d", sub.stats.EventsSent)
	}
}

// TestSendBatchMetricsUpdateEvent_MultiplePods verifies batch with 5 pods
func TestSendBatchMetricsUpdateEvent_MultiplePods(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mockStream := &MockServerStream{ctx: ctx}
	sub := &Subscription{
		subscriptionID: "test-sub-batch-5",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		ctx:            ctx,
		cancel:         cancel,
		stream:         mockStream,
		stats:          &SubscriptionStats{},
	}

	batch := make([]*pbv1.BatchPodMetrics, 5)
	for i := 0; i < 5; i++ {
		batch[i] = &pbv1.BatchPodMetrics{
			ResourceUid:       fmt.Sprintf("uid-%d", i),
			ResourceName:      fmt.Sprintf("pod-%d", i),
			ResourceNamespace: "default",
			UsageMetrics: &pbv1.PodUsageMetrics{
				CpuTotal:    "100m",
				MemoryTotal: "128Mi",
			},
		}
	}

	err := manager.sendBatchMetricsUpdateEvent(sub, batch)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	// Verify single message with 5 entries
	if len(mockStream.sentMessages) != 1 {
		t.Fatalf("Expected 1 message, got %d", len(mockStream.sentMessages))
	}

	update := mockStream.sentMessages[0].(*pbv1.ResourceUpdate)
	if len(update.BatchMetrics) != 5 {
		t.Errorf("Expected 5 BatchMetrics entries, got %d", len(update.BatchMetrics))
	}

	// Stats incremented once for entire batch
	if sub.stats.EventsSent != 1 {
		t.Errorf("Expected EventsSent=1 (once per batch), got %d", sub.stats.EventsSent)
	}
}

// TestSendBatchMetricsUpdateEvent_StreamError verifies error propagation
func TestSendBatchMetricsUpdateEvent_StreamError(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Use mockStream from degradation_test that supports sendErr
	stream := &mockStream{sendErr: ErrSendTimeout}
	sub := &Subscription{
		subscriptionID: "test-sub-err",
		clusterName:    "test-cluster",
		resourceType:   "pods",
		namespace:      "default",
		ctx:            ctx,
		cancel:         cancel,
		stream:         stream,
		stats:          &SubscriptionStats{},
	}

	batch := []*pbv1.BatchPodMetrics{
		{ResourceName: "pod-1", ResourceNamespace: "default"},
	}

	err := manager.sendBatchMetricsUpdateEvent(sub, batch)
	if err == nil {
		t.Fatal("Expected error, got nil")
	}

	// Verify ErrSendTimeout is wrapped and detectable
	if !errors.Is(err, ErrSendTimeout) {
		t.Errorf("Expected ErrSendTimeout to be wrapped, got: %v", err)
	}

	// Stats should NOT be incremented on error
	if sub.stats.EventsSent != 0 {
		t.Errorf("Expected EventsSent=0 on error, got %d", sub.stats.EventsSent)
	}
}

// ============================================================================
// HANDLEMETRICSPOLLED TESTS - BATCH BEHAVIOR
// ============================================================================

// TestHandleMetricsPolled_SkipsDuringBulkSync verifies that METRICS_UPDATE events
// are NOT sent when subscription is in bulk sync phase.
// This prevents 607+ wasted events per subscription reconnect.
func TestHandleMetricsPolled_SkipsDuringBulkSync(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()

	logger, err := logpkg.New(&logpkg.Config{Level: "DEBUG", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	t.Run("bulkSyncPhase=true returns early without processing", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		detector := NewMetricsChangeDetector(logger)
		sub := &Subscription{
			subscriptionID:        "test-sub-1",
			clusterName:           "test-cluster",
			resourceType:          "pods",
			namespace:             "default",
			ctx:                   ctx,
			cancel:                cancel,
			metricsChangeDetector: detector,
		}
		sub.bulkSyncPhase.Store(true)
		// The pods are in the subscription's own cache: only the early return can skip them.
		sub.ownCache.Store(ownPodCache(t, "default/pod-1", "default/pod-2"))

		podMetrics := []*metricsv1beta1.PodMetrics{
			createTestPodMetricsForManager("default", "pod-1", 500, 512*1024*1024),
			createTestPodMetricsForManager("default", "pod-2", 600, 1024*1024*1024),
		}

		manager.handleMetricsPolled(sub, podMetrics)

		if detector.GetTrackedPodsCount() != 0 {
			t.Errorf("Expected 0 tracked pods during bulk sync, got %d", detector.GetTrackedPodsCount())
		}
	})

	t.Run("buffer processing phase (bulkSyncPhase=true, acceptingEvents=false) still skips", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		detector := NewMetricsChangeDetector(logger)
		sub := &Subscription{
			subscriptionID:        "test-sub-3",
			clusterName:           "test-cluster",
			resourceType:          "pods",
			namespace:             "default",
			ctx:                   ctx,
			cancel:                cancel,
			metricsChangeDetector: detector,
		}
		sub.bulkSyncPhase.Store(true)
		sub.acceptingEvents.Store(false)
		sub.ownCache.Store(ownPodCache(t, "default/pod-1"))

		podMetrics := []*metricsv1beta1.PodMetrics{
			createTestPodMetricsForManager("default", "pod-1", 500, 512*1024*1024),
		}

		manager.handleMetricsPolled(sub, podMetrics)

		if detector.GetTrackedPodsCount() != 0 {
			t.Errorf("Expected 0 tracked pods during buffer processing phase, got %d", detector.GetTrackedPodsCount())
		}
	})

	t.Run("cancelled context returns early", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // Cancel immediately

		detector := NewMetricsChangeDetector(logger)
		sub := &Subscription{
			subscriptionID:        "test-sub-4",
			clusterName:           "test-cluster",
			resourceType:          "pods",
			namespace:             "default",
			ctx:                   ctx,
			cancel:                cancel,
			metricsChangeDetector: detector,
		}
		sub.bulkSyncPhase.Store(false)
		sub.ownCache.Store(ownPodCache(t, "default/pod-1"))

		podMetrics := []*metricsv1beta1.PodMetrics{
			createTestPodMetricsForManager("default", "pod-1", 500, 512*1024*1024),
		}

		manager.handleMetricsPolled(sub, podMetrics)

		if detector.GetTrackedPodsCount() != 0 {
			t.Errorf("Expected 0 tracked pods with cancelled context, got %d", detector.GetTrackedPodsCount())
		}
	})

	t.Run("non-pods subscription type returns early", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		detector := NewMetricsChangeDetector(logger)
		sub := &Subscription{
			subscriptionID:        "test-sub-5",
			clusterName:           "test-cluster",
			resourceType:          "services", // NOT pods
			namespace:             "default",
			ctx:                   ctx,
			cancel:                cancel,
			metricsChangeDetector: detector,
		}
		sub.bulkSyncPhase.Store(false)
		sub.ownCache.Store(ownPodCache(t, "default/pod-1"))

		podMetrics := []*metricsv1beta1.PodMetrics{
			createTestPodMetricsForManager("default", "pod-1", 500, 512*1024*1024),
		}

		manager.handleMetricsPolled(sub, podMetrics)

		if detector.GetTrackedPodsCount() != 0 {
			t.Errorf("Expected 0 tracked pods for non-pods subscription, got %d", detector.GetTrackedPodsCount())
		}
	})
}

// TestHandleMetricsPolled_FirstPollAfterBulkSync verifies correct behavior
// after bulk sync ends.
func TestHandleMetricsPolled_FirstPollAfterBulkSync(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()

	logger, err := logpkg.New(&logpkg.Config{Level: "DEBUG", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	t.Run("first poll after bulk sync with baseline sends no duplicate", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		detector := NewMetricsChangeDetector(logger)

		// Simulate: bulk sync established baseline via PodEnricher.Enrich()
		baselineMetrics := createTestPodMetricsForManager("default", "pod-1", 500, 512*1024*1024)
		detector.RecordSent("default/pod-1", baselineMetrics)

		mockStream := &MockServerStream{ctx: ctx}
		sub := &Subscription{
			subscriptionID:        "test-sub-baseline",
			clusterName:           "test-cluster",
			resourceType:          "pods",
			namespace:             "default",
			ctx:                   ctx,
			cancel:                cancel,
			stream:                mockStream,
			metricsChangeDetector: detector,
			stats:                 &SubscriptionStats{},
		}
		sub.bulkSyncPhase.Store(false)
		sub.ownCache.Store(ownPodCache(t, "default/pod-1"))

		podMetrics := []*metricsv1beta1.PodMetrics{
			createTestPodMetricsForManager("default", "pod-1", 505, 520*1024*1024), // < 5% change
		}

		manager.handleMetricsPolled(sub, podMetrics)

		if len(mockStream.sentMessages) > 0 {
			t.Errorf("Expected no METRICS_UPDATE for small change, got %d messages", len(mockStream.sentMessages))
		}
	})

	t.Run("first poll after bulk sync without baseline sends METRICS_UPDATE", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		detector := NewMetricsChangeDetector(logger)
		// NO baseline set - simulates bulk sync without metrics

		mockStream := &MockServerStream{ctx: ctx}
		sub := &Subscription{
			subscriptionID:        "test-sub-no-baseline",
			clusterName:           "test-cluster",
			resourceType:          "pods",
			namespace:             "default",
			ctx:                   ctx,
			cancel:                cancel,
			stream:                mockStream,
			metricsChangeDetector: detector,
			stats:                 &SubscriptionStats{},
		}
		sub.bulkSyncPhase.Store(false)
		sub.ownCache.Store(ownPodCache(t, "default/pod-1"))

		podMetrics := []*metricsv1beta1.PodMetrics{
			createTestPodMetricsForManager("default", "pod-1", 500, 512*1024*1024),
		}

		manager.handleMetricsPolled(sub, podMetrics)

		// Verify: single batched METRICS_UPDATE was sent
		if len(mockStream.sentMessages) != 1 {
			t.Fatalf("Expected 1 METRICS_UPDATE message, got %d", len(mockStream.sentMessages))
		}

		// Verify BatchMetrics field content (not just message count)
		update, ok := mockStream.sentMessages[0].(*pbv1.ResourceUpdate)
		if !ok {
			t.Fatal("Expected *pbv1.ResourceUpdate")
		}
		if len(update.BatchMetrics) != 1 {
			t.Errorf("Expected 1 BatchMetrics entry, got %d", len(update.BatchMetrics))
		}
		if update.BatchMetrics[0].ResourceName != "pod-1" {
			t.Errorf("Expected pod-1, got %s", update.BatchMetrics[0].ResourceName)
		}
		// Top-level UsageMetrics should be nil (batch mode)
		if update.UsageMetrics != nil {
			t.Error("Expected nil UsageMetrics (batch mode uses BatchMetrics)")
		}

		if detector.GetTrackedPodsCount() != 1 {
			t.Errorf("Expected 1 tracked pod (baseline set), got %d", detector.GetTrackedPodsCount())
		}
	})
}

// TestHandleMetricsPolled_BatchCollectsMultiplePods verifies that multiple
// changed pods are collected into a single batch message.
func TestHandleMetricsPolled_BatchCollectsMultiplePods(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()

	logger, err := logpkg.New(&logpkg.Config{Level: "DEBUG", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	detector := NewMetricsChangeDetector(logger)
	mockStream := &MockServerStream{ctx: ctx}
	sub := &Subscription{
		subscriptionID:        "test-sub-batch-multi",
		clusterName:           "test-cluster",
		resourceType:          "pods",
		namespace:             "default",
		ctx:                   ctx,
		cancel:                cancel,
		stream:                mockStream,
		metricsChangeDetector: detector,
		stats:                 &SubscriptionStats{},
	}
	sub.bulkSyncPhase.Store(false)
	sub.ownCache.Store(ownPodCache(t, "default/pod-0", "default/pod-1", "default/pod-2", "default/pod-3", "default/pod-4"))

	// Create 5 pods - all without baseline (first poll)
	podMetrics := make([]*metricsv1beta1.PodMetrics, 5)
	for i := 0; i < 5; i++ {
		podMetrics[i] = createTestPodMetricsForManager("default", fmt.Sprintf("pod-%d", i), int64(100+i*50), int64((128+i*64)*1024*1024))
	}

	manager.handleMetricsPolled(sub, podMetrics)

	// Verify: 1 message with 5 BatchMetrics entries
	if len(mockStream.sentMessages) != 1 {
		t.Fatalf("Expected 1 batch message, got %d", len(mockStream.sentMessages))
	}

	update := mockStream.sentMessages[0].(*pbv1.ResourceUpdate)
	if len(update.BatchMetrics) != 5 {
		t.Errorf("Expected 5 BatchMetrics entries, got %d", len(update.BatchMetrics))
	}

	// Verify each entry has the right name
	for i := 0; i < 5; i++ {
		expected := fmt.Sprintf("pod-%d", i)
		if update.BatchMetrics[i].ResourceName != expected {
			t.Errorf("Entry %d: expected %s, got %s", i, expected, update.BatchMetrics[i].ResourceName)
		}
	}
}

// TestHandleMetricsPolled_BatchRecordSentAfterSuccess verifies that RecordSent
// is called for each pod after a successful batch send.
func TestHandleMetricsPolled_BatchRecordSentAfterSuccess(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()

	logger, err := logpkg.New(&logpkg.Config{Level: "DEBUG", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	detector := NewMetricsChangeDetector(logger)
	mockStream := &MockServerStream{ctx: ctx}
	sub := &Subscription{
		subscriptionID:        "test-sub-record-sent",
		clusterName:           "test-cluster",
		resourceType:          "pods",
		namespace:             "default",
		ctx:                   ctx,
		cancel:                cancel,
		stream:                mockStream,
		metricsChangeDetector: detector,
		stats:                 &SubscriptionStats{},
	}
	sub.bulkSyncPhase.Store(false)
	sub.ownCache.Store(ownPodCache(t, "default/pod-a", "default/pod-b", "default/pod-c"))

	podMetrics := []*metricsv1beta1.PodMetrics{
		createTestPodMetricsForManager("default", "pod-a", 500, 512*1024*1024),
		createTestPodMetricsForManager("default", "pod-b", 600, 1024*1024*1024),
		createTestPodMetricsForManager("default", "pod-c", 700, 2048*1024*1024),
	}

	manager.handleMetricsPolled(sub, podMetrics)

	// Verify all 3 pods have baselines recorded
	if detector.GetTrackedPodsCount() != 3 {
		t.Errorf("Expected 3 tracked pods (baselines), got %d", detector.GetTrackedPodsCount())
	}
}

// TestHandleMetricsPolled_BatchTimeoutCancelsSubscription verifies that
// ErrSendTimeout causes subscription cancellation.
func TestHandleMetricsPolled_BatchTimeoutCancelsSubscription(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()

	logger, err := logpkg.New(&logpkg.Config{Level: "DEBUG", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	// Don't defer cancel - we expect it to be called by handleMetricsPolled

	detector := NewMetricsChangeDetector(logger)
	stream := &mockStream{sendErr: ErrSendTimeout} // Will cause timeout error
	sub := &Subscription{
		subscriptionID:        "test-sub-timeout",
		clusterName:           "test-cluster",
		resourceType:          "pods",
		namespace:             "default",
		ctx:                   ctx,
		cancel:                cancel,
		stream:                stream,
		metricsChangeDetector: detector,
		stats:                 &SubscriptionStats{},
	}
	sub.bulkSyncPhase.Store(false)
	sub.ownCache.Store(ownPodCache(t, "default/pod-1"))

	podMetrics := []*metricsv1beta1.PodMetrics{
		createTestPodMetricsForManager("default", "pod-1", 500, 512*1024*1024),
	}

	manager.handleMetricsPolled(sub, podMetrics)

	// Verify context was cancelled (subscription.cancel() called)
	select {
	case <-ctx.Done():
		// Expected - subscription was cancelled
	default:
		t.Error("Expected subscription context to be cancelled after ErrSendTimeout")
	}

	// Verify baselines were NOT recorded (send failed)
	if detector.GetTrackedPodsCount() != 0 {
		t.Errorf("Expected 0 tracked pods after failed send, got %d", detector.GetTrackedPodsCount())
	}
}

// TestHandleMetricsPolled_NamespaceFilterStillApplied verifies that pods
// from wrong namespace are excluded from the batch.
func TestHandleMetricsPolled_NamespaceFilterStillApplied(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()

	logger, err := logpkg.New(&logpkg.Config{Level: "DEBUG", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	detector := NewMetricsChangeDetector(logger)
	mockStream := &MockServerStream{ctx: ctx}
	sub := &Subscription{
		subscriptionID:        "test-sub-ns-filter",
		clusterName:           "test-cluster",
		resourceType:          "pods",
		namespace:             "production", // Only production namespace
		ctx:                   ctx,
		cancel:                cancel,
		stream:                mockStream,
		metricsChangeDetector: detector,
		stats:                 &SubscriptionStats{},
	}
	sub.bulkSyncPhase.Store(false)
	// The cache holds all three, so only the namespace filter can drop pod-dev.
	sub.ownCache.Store(ownPodCache(t, "production/pod-prod", "development/pod-dev", "production/pod-prod-2"))

	podMetrics := []*metricsv1beta1.PodMetrics{
		createTestPodMetricsForManager("production", "pod-prod", 500, 512*1024*1024),
		createTestPodMetricsForManager("development", "pod-dev", 600, 1024*1024*1024), // wrong ns
		createTestPodMetricsForManager("production", "pod-prod-2", 700, 2048*1024*1024),
	}

	manager.handleMetricsPolled(sub, podMetrics)

	// Verify: 1 message with only 2 production pods
	if len(mockStream.sentMessages) != 1 {
		t.Fatalf("Expected 1 batch message, got %d", len(mockStream.sentMessages))
	}

	update := mockStream.sentMessages[0].(*pbv1.ResourceUpdate)
	if len(update.BatchMetrics) != 2 {
		t.Errorf("Expected 2 BatchMetrics entries (production only), got %d", len(update.BatchMetrics))
	}

	for _, entry := range update.BatchMetrics {
		if entry.ResourceNamespace != "production" {
			t.Errorf("Expected production namespace, got %s", entry.ResourceNamespace)
		}
	}
}

// ============================================================================
// TEST HELPERS
// ============================================================================

// createTestPodMetricsForManager creates PodMetrics for handleMetricsPolled tests.
// Uses namespace/name for identification (not UID, as metrics-server doesn't fill UID).
func createTestPodMetricsForManager(namespace, name string, cpuMilliValue, memoryBytes int64) *metricsv1beta1.PodMetrics {
	return &metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			// UID intentionally empty - metrics-server API doesn't fill it
		},
		Timestamp: metav1.Time{Time: time.Now()},
		Containers: []metricsv1beta1.ContainerMetrics{
			{
				Name: "app",
				Usage: corev1.ResourceList{
					corev1.ResourceCPU:    *resource.NewMilliQuantity(cpuMilliValue, resource.DecimalSI),
					corev1.ResourceMemory: *resource.NewQuantity(memoryBytes, resource.BinarySI),
				},
			},
		},
	}
}
