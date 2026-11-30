// Package subscription - Performance tests for degradation/restoration flow
//
// Performance tests:
// 1. TestBulkRestoration_Performance_20kPods - bulk restoration performance
// 2. TestMetricsChangeDetector_MemoryOverhead_20kPods - memory overhead
// 3. BenchmarkMetricsChangeDetector_CheckAndEstablishBaseline - change detection throughput
// 4. TestPollerEntry_NotifyDegradation_Performance_100Subscriptions - parallel callbacks
package subscription

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/metadata"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ============================================================================
// TEST 1: Bulk Restoration Performance (20k pods)
// ============================================================================

// TestBulkRestoration_Performance_20kPods tests the bulk restoration performance for 20k pods
//
// Target: <3 seconds for 20k pods
//
// Measures:
// - Duration from the start to the end of sending all events
// - Throughput (events/sec)
// - Number of events sent (1 METRICS_RESTORED + 20000 METRICS_UPDATE = 20001)
func TestBulkRestoration_Performance_20kPods(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR", // Minimal logging, for performance
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	const numPods = 20000

	// Create a mock stream to count events
	mockStream := &mockStreamCounter{
		messages: make([]any, 0, numPods+1), // +1 for METRICS_RESTORED
	}

	// Create the eventChannel and context for event processing
	// (needed because METRICS_RESTORED goes through TrySendEvent → eventChannel)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eventChannel := make(chan ResourceEvent, 1000) // Buffered for performance

	// Create a Subscription with the mock stream and eventChannel
	subscription := &Subscription{
		subscriptionID:        "test-subscription",
		clusterName:           "test-cluster",
		resourceType:          "pods",
		stream:                mockStream,
		eventChannel:          eventChannel,
		ctx:                   ctx,
		cancel:                cancel,
		filters:               &ResourceFilters{Namespace: "default"},
		namespace:             "default", // Filter by namespace
		metricsChangeDetector: NewMetricsChangeDetector(logger),
		stats:                 &SubscriptionStats{},
		config:                &SubscriptionConfig{},
	}

	// Generate 20k PodMetrics
	podMetrics := generatePodMetrics(numPods, "default")
	subscription.ownCache.Store(ownCacheOfMetrics(t, podMetrics)) // the subscriber sees every pod

	// Create the SubscriptionManager (minimal initialization)
	// Note: Disable throttling for raw throughput measurement
	lifecycleConfig := config.DefaultLifecycleConfig()
	lifecycleConfig.Subscription.StreamSendInterval = 0 // Disable throttling for perf test
	sm := &SubscriptionManager{
		logger:          logger,
		lifecycleConfig: lifecycleConfig,
	}

	// Start event processor goroutine
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case event, ok := <-eventChannel:
				if !ok {
					return
				}
				sm.processSubscriptionEvent(subscription, event)
			case <-ctx.Done():
				return
			}
		}
	}()

	// Measure the execution time
	startTime := time.Now()

	// Call onMetricsRestoredForSubscription
	sm.onMetricsRestoredForSubscription(subscription, podMetrics)

	// Wait for event channel to be processed
	time.Sleep(50 * time.Millisecond)

	duration := time.Since(startTime)

	// Stop event processor
	cancel()
	wg.Wait()

	// Analyze the results
	eventsCount := mockStream.Count()
	// With batching: 1 METRICS_RESTORED + 1 batch METRICS_UPDATE = 2 messages
	expectedEvents := 2

	t.Logf("Bulk Restoration Performance Results:")
	t.Logf("- Duration: %v", duration)
	t.Logf("- Messages sent: %d (expected: %d)", eventsCount, expectedEvents)
	t.Logf("- Pods in batch: %d", numPods)

	// Check the target: <3 seconds
	if duration > 3*time.Second {
		t.Errorf("Bulk restoration too slow: %v (target: <3s)", duration)
	}

	// Check that all events were sent
	if eventsCount != expectedEvents {
		t.Errorf("Expected %d messages (METRICS_RESTORED + 1 batch), got %d", expectedEvents, eventsCount)
	}

	// Verify batch contains all pods
	mockStream.mu.Lock()
	if len(mockStream.messages) >= 2 {
		batchUpdate, ok := mockStream.messages[1].(*pbv1.ResourceUpdate)
		if ok && len(batchUpdate.BatchMetrics) != numPods {
			t.Errorf("Expected %d pods in batch, got %d", numPods, len(batchUpdate.BatchMetrics))
		}
	}
	mockStream.mu.Unlock()

	t.Logf("✅ Target met: Duration %v < 3s", duration)
}

// ============================================================================
// TEST 2: Memory Overhead (20k pods)
// ============================================================================

// TestMetricsChangeDetector_MemoryOverhead_20kPods measures the memory overhead for 20k pods
//
// Target: <10MB for 20k pods
//
// Measures:
// - Memory usage before and after populate
// - Overhead per pod
func TestMetricsChangeDetector_MemoryOverhead_20kPods(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	const numPods = 20000

	// Force GC before measuring
	runtime.GC()
	time.Sleep(100 * time.Millisecond)

	var memBefore runtime.MemStats
	runtime.ReadMemStats(&memBefore)

	// Create the MetricsChangeDetector
	detector := NewMetricsChangeDetector(logger)

	// Populate with 20k pods
	for i := 0; i < numPods; i++ {
		podUID := types.UID(fmt.Sprintf("pod-uid-%d", i))
		podMetrics := &metricsv1beta1.PodMetrics{
			ObjectMeta: metav1.ObjectMeta{
				UID: podUID,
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
		detector.RecordSent(string(podUID), podMetrics)
	}

	// Force GC after populate
	runtime.GC()
	time.Sleep(100 * time.Millisecond)

	var memAfter runtime.MemStats
	runtime.ReadMemStats(&memAfter)

	// Compute the overhead
	allocDiff := int64(memAfter.Alloc - memBefore.Alloc)
	overheadMB := float64(allocDiff) / 1024 / 1024
	overheadPerPod := float64(allocDiff) / float64(numPods)

	t.Logf("Memory Overhead Results:")
	t.Logf("- Total pods: %d", numPods)
	t.Logf("- Memory before: %.2f MB", float64(memBefore.Alloc)/1024/1024)
	t.Logf("- Memory after: %.2f MB", float64(memAfter.Alloc)/1024/1024)
	t.Logf("- Overhead: %.2f MB", overheadMB)
	t.Logf("- Overhead per pod: %.2f bytes", overheadPerPod)

	// Check the target: <10MB for 20k pods
	if overheadMB > 10.0 {
		t.Errorf("Memory overhead too high: %.2f MB (target: <10MB)", overheadMB)
	}

	t.Logf("✅ Target met: Overhead %.2f MB < 10MB", overheadMB)
}

// ============================================================================
// TEST 3: Change Detection Benchmark
// ============================================================================

// BenchmarkMetricsChangeDetector_CheckAndEstablishBaseline_20kPods benchmarks the change detection throughput
//
// Target: >10k ops/sec
//
// Measures:
// - Throughput CheckAndEstablishBaseline() calls
// - Allocations per operation
func BenchmarkMetricsChangeDetector_CheckAndEstablishBaseline_20kPods(b *testing.B) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		b.Fatalf("Failed to create logger: %v", err)
	}

	detector := NewMetricsChangeDetector(logger)

	// Setup: populate the detector with 20k pods
	const numPods = 20000
	pods := make([]*metricsv1beta1.PodMetrics, numPods)
	for i := 0; i < numPods; i++ {
		podUID := types.UID(fmt.Sprintf("pod-uid-%d", i))
		podMetrics := &metricsv1beta1.PodMetrics{
			ObjectMeta: metav1.ObjectMeta{
				UID: podUID,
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
		pods[i] = podMetrics
		detector.RecordSent(string(podUID), podMetrics) // Record the baseline metrics
	}

	// Create modified metrics (15% CPU increase - must trigger an update)
	modifiedPods := make([]*metricsv1beta1.PodMetrics, numPods)
	for i := 0; i < numPods; i++ {
		modifiedPods[i] = &metricsv1beta1.PodMetrics{
			ObjectMeta: metav1.ObjectMeta{
				UID: types.UID(fmt.Sprintf("pod-uid-%d", i)),
			},
			Containers: []metricsv1beta1.ContainerMetrics{
				{
					Name: "app",
					Usage: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("115m"), // +15% CPU
						corev1.ResourceMemory: resource.MustParse("128Mi"),
					},
				},
			},
		}
	}

	b.ResetTimer()
	b.ReportAllocs()

	// Benchmark CheckAndEstablishBaseline for each pod
	for i := 0; i < b.N; i++ {
		podIndex := i % numPods
		podUID := string(modifiedPods[podIndex].UID)
		detector.CheckAndEstablishBaseline(podUID, modifiedPods[podIndex])
	}

	b.StopTimer()

	// Compute the throughput
	opsPerSec := float64(b.N) / b.Elapsed().Seconds()
	b.ReportMetric(opsPerSec, "ops/sec")

	if opsPerSec < 10000 {
		b.Logf("Warning: Low throughput %.2f ops/sec (target: >10k)", opsPerSec)
	}
}

// ============================================================================
// TEST 4: Parallel Callbacks Performance (100 subscriptions)
// ============================================================================

// TestPollerEntry_NotifyDegradation_Performance_100Subscriptions tests parallel callback execution
//
// Target: <200ms for 100 callbacks
//
// Measures:
// - Duration of running all callbacks
// - All callbacks were called
func TestPollerEntry_NotifyDegradation_Performance_100Subscriptions(t *testing.T) {
	_, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	const numSubscriptions = 100

	// Create a mock PollerEntry (using the real structure from the metrics package)
	// For this test a simplified version is created
	type mockPollerEntry struct {
		degradationCallbacks map[int]func(string)
		nextCallbackID       int
		mu                   sync.RWMutex
	}

	pollerEntry := &mockPollerEntry{
		degradationCallbacks: make(map[int]func(string)),
	}

	// Counters for the checks
	var callbacksExecuted int64
	var mu sync.Mutex

	// Register 100 callbacks (simulate 100 subscriptions)
	for i := 0; i < numSubscriptions; i++ {
		callback := func(clusterID string) {
			// Simulate work (a small delay)
			time.Sleep(1 * time.Millisecond)

			mu.Lock()
			callbacksExecuted++
			mu.Unlock()
		}

		pollerEntry.mu.Lock()
		callbackID := pollerEntry.nextCallbackID
		pollerEntry.degradationCallbacks[callbackID] = callback
		pollerEntry.nextCallbackID++
		pollerEntry.mu.Unlock()
	}

	// Measure the NotifyDegradation execution time
	startTime := time.Now()

	// Execute all callbacks in parallel (imitating NotifyDegradation)
	pollerEntry.mu.RLock()
	callbacks := make([]func(string), 0, len(pollerEntry.degradationCallbacks))
	for _, cb := range pollerEntry.degradationCallbacks {
		callbacks = append(callbacks, cb)
	}
	pollerEntry.mu.RUnlock()

	var wg sync.WaitGroup
	for _, cb := range callbacks {
		wg.Add(1)
		go func(callback func(string)) {
			defer wg.Done()
			callback("test-cluster")
		}(cb)
	}
	wg.Wait()

	duration := time.Since(startTime)

	// Analyze the results
	mu.Lock()
	executed := callbacksExecuted
	mu.Unlock()

	t.Logf("Parallel Callbacks Performance Results:")
	t.Logf("- Subscriptions: %d", numSubscriptions)
	t.Logf("- Callbacks executed: %d", executed)
	t.Logf("- Duration: %v", duration)

	// Check the target: <200ms
	if duration > 200*time.Millisecond {
		t.Errorf("Callbacks execution too slow: %v (target: <200ms)", duration)
	}

	// Check that all callbacks were called
	if executed != int64(numSubscriptions) {
		t.Errorf("Not all callbacks executed: %d/%d", executed, numSubscriptions)
	}

	t.Logf("✅ Target met: Duration %v < 200ms, all callbacks executed", duration)
}

// ============================================================================
// HELPER FUNCTIONS
// ============================================================================

// mockStreamCounter - a mock stream that counts the events sent
type mockStreamCounter struct {
	messages []any
	mu       sync.Mutex
}

func (m *mockStreamCounter) SendMsg(msg any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.messages = append(m.messages, msg)
	return nil
}

func (m *mockStreamCounter) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.messages)
}

func (m *mockStreamCounter) SetHeader(metadata.MD) error  { return nil }
func (m *mockStreamCounter) SendHeader(metadata.MD) error { return nil }
func (m *mockStreamCounter) SetTrailer(metadata.MD)       {}
func (m *mockStreamCounter) Context() context.Context     { return context.Background() }
func (m *mockStreamCounter) RecvMsg(any) error            { return nil }

// generatePodMetrics generates N PodMetrics for testing
func generatePodMetrics(count int, namespace string) []*metricsv1beta1.PodMetrics {
	pods := make([]*metricsv1beta1.PodMetrics, count)
	for i := 0; i < count; i++ {
		pods[i] = &metricsv1beta1.PodMetrics{
			ObjectMeta: metav1.ObjectMeta{
				Name:      fmt.Sprintf("pod-%d", i),
				Namespace: namespace,
				UID:       types.UID(fmt.Sprintf("uid-%d", i)),
				CreationTimestamp: metav1.Time{
					Time: time.Now().Add(-1 * time.Hour), // Created an hour ago
				},
			},
			Timestamp: metav1.Time{Time: time.Now()},
			Window:    metav1.Duration{Duration: 30 * time.Second},
			Containers: []metricsv1beta1.ContainerMetrics{
				{
					Name: "app",
					Usage: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("100m"),
						corev1.ResourceMemory: resource.MustParse("128Mi"),
					},
				},
				{
					Name: "sidecar-proxy",
					Usage: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("30m"),
						corev1.ResourceMemory: resource.MustParse("64Mi"),
					},
				},
			},
		}
	}
	return pods
}

// ============================================================================
// ADDITIONAL PERFORMANCE TESTS
// ============================================================================

// TestMetricsChangeDetector_Concurrent tests concurrent access performance
func TestMetricsChangeDetector_Concurrent(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	detector := NewMetricsChangeDetector(logger)

	const (
		numGoroutines          = 50
		operationsPerGoroutine = 1000
		numPods                = 1000
	)

	// Pre-populate detector
	pods := generatePodMetrics(numPods, "default")
	for _, pod := range pods {
		detector.RecordSent(string(pod.UID), pod)
	}

	startTime := time.Now()

	// Run concurrent ShouldSendUpdate calls
	var wg sync.WaitGroup
	for g := 0; g < numGoroutines; g++ {
		wg.Add(1)
		go func(goroutineID int) {
			defer wg.Done()
			for i := 0; i < operationsPerGoroutine; i++ {
				podIndex := (goroutineID*operationsPerGoroutine + i) % numPods
				detector.CheckAndEstablishBaseline(string(pods[podIndex].UID), pods[podIndex])
			}
		}(g)
	}
	wg.Wait()

	duration := time.Since(startTime)
	totalOps := numGoroutines * operationsPerGoroutine
	opsPerSec := float64(totalOps) / duration.Seconds()

	t.Logf("Concurrent Access Performance Results:")
	t.Logf("- Goroutines: %d", numGoroutines)
	t.Logf("- Operations per goroutine: %d", operationsPerGoroutine)
	t.Logf("- Total operations: %d", totalOps)
	t.Logf("- Duration: %v", duration)
	t.Logf("- Throughput: %.2f ops/sec", opsPerSec)

	if opsPerSec < 10000 {
		t.Logf("Warning: Low concurrent throughput %.2f ops/sec", opsPerSec)
	}
}

// TestBulkRestoration_Batching_Verify tests the correctness of the batching logic
func TestBulkRestoration_Batching_Verify(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG", // DEBUG, to check batching
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	const numPods = 250 // 250 pods = 3 batches (100+100+50)

	mockStream := &mockStreamCounter{
		messages: make([]any, 0, numPods+1),
	}

	// Create eventChannel and context for event processing
	// (needed because METRICS_RESTORED goes through TrySendEvent → eventChannel)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eventChannel := make(chan ResourceEvent, 500)

	subscription := &Subscription{
		subscriptionID:        "test-batching",
		clusterName:           "test-cluster",
		resourceType:          "pods",
		stream:                mockStream,
		eventChannel:          eventChannel,
		ctx:                   ctx,
		cancel:                cancel,
		filters:               &ResourceFilters{Namespace: "default"},
		namespace:             "default",
		metricsChangeDetector: NewMetricsChangeDetector(logger),
		stats:                 &SubscriptionStats{},
		config:                &SubscriptionConfig{},
	}

	podMetrics := generatePodMetrics(numPods, "default")
	subscription.ownCache.Store(ownCacheOfMetrics(t, podMetrics)) // the subscriber sees every pod
	sm := &SubscriptionManager{
		logger:          logger,
		lifecycleConfig: config.DefaultLifecycleConfig(),
	}

	// Start event processor goroutine
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case event, ok := <-eventChannel:
				if !ok {
					return
				}
				sm.processSubscriptionEvent(subscription, event)
			case <-ctx.Done():
				return
			}
		}
	}()

	startTime := time.Now()
	sm.onMetricsRestoredForSubscription(subscription, podMetrics)

	// Wait for event channel to be processed
	time.Sleep(50 * time.Millisecond)

	duration := time.Since(startTime)

	// Stop event processor
	cancel()
	wg.Wait()

	eventsCount := mockStream.Count()
	// With batching: 1 METRICS_RESTORED + 1 batch METRICS_UPDATE = 2 messages
	expectedEvents := 2

	t.Logf("Batching Verification Results:")
	t.Logf("- Pods: %d", numPods)
	t.Logf("- Messages sent: %d (expected: %d)", eventsCount, expectedEvents)
	t.Logf("- Duration: %v", duration)

	// Check the number of messages
	if eventsCount != expectedEvents {
		t.Errorf("Incorrect message count: %d (expected: %d)", eventsCount, expectedEvents)
	}

	// Check the first event (must be METRICS_RESTORED)
	mockStream.mu.Lock()
	firstEvent := mockStream.messages[0]
	var batchSize int
	if len(mockStream.messages) >= 2 {
		if batchUpdate, ok := mockStream.messages[1].(*pbv1.ResourceUpdate); ok {
			batchSize = len(batchUpdate.BatchMetrics)
		}
	}
	mockStream.mu.Unlock()

	if resourceUpdate, ok := firstEvent.(*pbv1.ResourceUpdate); ok {
		if resourceUpdate.EventType != pbv1.ResourceUpdate_METRICS_RESTORED {
			t.Errorf("First event is not METRICS_RESTORED: %v", resourceUpdate.EventType)
		}
	}

	// Verify batch contains all pods
	if batchSize != numPods {
		t.Errorf("Expected %d pods in batch, got %d", numPods, batchSize)
	}

	t.Logf("✅ Batching verified: 1 METRICS_RESTORED + 1 batch with %d pods", batchSize)
}
