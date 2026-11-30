package subscription

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Helper: create PodMetrics with the given values
func createTestPodMetrics(cpuMilliValue, memoryBytes int64) *metricsv1beta1.PodMetrics {
	return &metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "default",
			UID:       "test-uid-123",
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

// Helper: create PodMetrics with several containers
func createTestPodMetricsMultiContainer(containers []struct{ cpu, memory int64 }) *metricsv1beta1.PodMetrics {
	containerMetrics := make([]metricsv1beta1.ContainerMetrics, len(containers))
	for i, c := range containers {
		containerMetrics[i] = metricsv1beta1.ContainerMetrics{
			Name: "container-" + string(rune(i)),
			Usage: corev1.ResourceList{
				corev1.ResourceCPU:    *resource.NewMilliQuantity(c.cpu, resource.DecimalSI),
				corev1.ResourceMemory: *resource.NewQuantity(c.memory, resource.BinarySI),
			},
		}
	}

	return &metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "default",
			UID:       "test-uid-123",
		},
		Timestamp:  metav1.Time{Time: time.Now()},
		Containers: containerMetrics,
	}
}

func TestMetricsChangeDetector_CheckAndEstablishBaseline_NoLastSent(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelDebug, Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	detector := NewMetricsChangeDetector(logger)

	podUID := "test-pod-uid"
	metrics := createTestPodMetrics(500, 512*1024*1024) // 500m CPU, 512Mi

	// First call - no lastSent (the baseline is not established)
	// It must return true so a METRICS_UPDATE is sent
	// The baseline is established separately through RecordSent (from Enrich or handleMetricsPolled)
	shouldSend := detector.CheckAndEstablishBaseline(podUID, metrics)

	// Expect true (a METRICS_UPDATE must be sent)
	if !shouldSend {
		t.Errorf("Expected true for first call (no baseline), got false")
	}

	// Check that the baseline was NOT established automatically
	// (the baseline is established separately through RecordSent)
	detector.mu.RLock()
	_, exists := detector.lastSentMetrics[podUID]
	detector.mu.RUnlock()

	if exists {
		t.Errorf("Expected baseline to NOT be auto-established on first call")
	}
}

func TestMetricsChangeDetector_CheckAndEstablishBaseline_ChangeExceedsThreshold(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelDebug, Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	detector := NewMetricsChangeDetector(logger)

	// Set a short debounce for the test
	detector.debounceInterval = 50 * time.Millisecond

	podUID := "test-pod-uid"

	// Record the initial metrics
	initialMetrics := createTestPodMetrics(1000, 1024*1024*1024) // 1000m CPU, 1Gi
	detector.RecordSent(podUID, initialMetrics)

	// Wait so that debounce is not active
	time.Sleep(100 * time.Millisecond)

	// Change CPU by 15% (1000m -> 1150m)
	changedMetrics := createTestPodMetrics(1150, 1024*1024*1024)

	shouldSend := detector.CheckAndEstablishBaseline(podUID, changedMetrics)

	// Expect true (change >5%)
	if !shouldSend {
		t.Errorf("Expected true for CPU change >5%%, got false")
	}
}

func TestMetricsChangeDetector_CheckAndEstablishBaseline_ChangeBelowThreshold(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelDebug, Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	detector := NewMetricsChangeDetector(logger)

	podUID := "test-pod-uid"

	// Record the initial metrics
	initialMetrics := createTestPodMetrics(1000, 1024*1024*1024) // 1000m CPU, 1Gi
	detector.RecordSent(podUID, initialMetrics)

	time.Sleep(100 * time.Millisecond)

	// Change CPU by 3% (1000m -> 1030m) - below the threshold (5%)
	changedMetrics := createTestPodMetrics(1030, 1024*1024*1024)

	shouldSend := detector.CheckAndEstablishBaseline(podUID, changedMetrics)

	// Expect false (change <5%)
	if shouldSend {
		t.Errorf("Expected false for CPU change <5%%, got true")
	}
}

func TestMetricsChangeDetector_CheckAndEstablishBaseline_MemoryChange(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelDebug, Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	detector := NewMetricsChangeDetector(logger)

	// Set a short debounce for the test
	detector.debounceInterval = 50 * time.Millisecond

	podUID := "test-pod-uid"

	// Record the initial metrics
	initialMetrics := createTestPodMetrics(1000, 1024*1024*1024) // 1000m CPU, 1Gi
	detector.RecordSent(podUID, initialMetrics)

	time.Sleep(100 * time.Millisecond)

	// Change Memory by 20% (1Gi -> 1.2Gi), CPU unchanged
	changedMetrics := createTestPodMetrics(1000, 1228*1024*1024) // 1.2Gi

	shouldSend := detector.CheckAndEstablishBaseline(podUID, changedMetrics)

	// Expect true (Memory change >5%)
	if !shouldSend {
		t.Errorf("Expected true for Memory change >5%%, got false")
	}
}

func TestMetricsChangeDetector_CheckAndEstablishBaseline_Debouncing(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelDebug, Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	detector := NewMetricsChangeDetector(logger)

	// Set a short debounce for the test
	detector.debounceInterval = 200 * time.Millisecond

	podUID := "test-pod-uid"

	// Record the initial metrics
	initialMetrics := createTestPodMetrics(1000, 1024*1024*1024)
	detector.RecordSent(podUID, initialMetrics)

	// Check right after the record (debounce is active)
	changedMetrics := createTestPodMetrics(1200, 1024*1024*1024) // +20% CPU

	shouldSend := detector.CheckAndEstablishBaseline(podUID, changedMetrics)

	// Expect false (debounce is active)
	if shouldSend {
		t.Errorf("Expected false due to debounce, got true")
	}

	// Wait for debounce to expire
	time.Sleep(250 * time.Millisecond)

	shouldSend = detector.CheckAndEstablishBaseline(podUID, changedMetrics)

	// Now expect true (debounce expired)
	if !shouldSend {
		t.Errorf("Expected true after debounce expired, got false")
	}
}

func TestMetricsChangeDetector_RecordSent(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelDebug, Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	detector := NewMetricsChangeDetector(logger)

	podUID := "test-pod-uid"
	metrics := createTestPodMetrics(500, 512*1024*1024)

	// Record sent
	detector.RecordSent(podUID, metrics)

	// Check that the snapshot is saved
	detector.mu.RLock()
	snapshot, exists := detector.lastSentMetrics[podUID]
	detector.mu.RUnlock()

	if !exists {
		t.Fatalf("Expected snapshot to be saved")
	}

	if snapshot.CPUMilliValue != 500 {
		t.Errorf("Expected CPU 500m, got %d", snapshot.CPUMilliValue)
	}

	if snapshot.MemoryBytes != 512*1024*1024 {
		t.Errorf("Expected Memory 512Mi, got %d", snapshot.MemoryBytes)
	}
}

func TestMetricsChangeDetector_MultiContainer_Aggregation(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelDebug, Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	detector := NewMetricsChangeDetector(logger)

	podUID := "test-pod-uid"

	// Create metrics with 3 containers: 100m+200m+300m = 600m CPU
	initialMetrics := createTestPodMetricsMultiContainer([]struct{ cpu, memory int64 }{
		{cpu: 100, memory: 100 * 1024 * 1024},
		{cpu: 200, memory: 200 * 1024 * 1024},
		{cpu: 300, memory: 300 * 1024 * 1024},
	})

	detector.RecordSent(podUID, initialMetrics)

	// Check the aggregated value
	detector.mu.RLock()
	snapshot := detector.lastSentMetrics[podUID]
	detector.mu.RUnlock()

	expectedCPU := int64(600)
	if snapshot.CPUMilliValue != expectedCPU {
		t.Errorf("Expected aggregated CPU %dm, got %d", expectedCPU, snapshot.CPUMilliValue)
	}

	expectedMemory := int64(600 * 1024 * 1024)
	if snapshot.MemoryBytes != expectedMemory {
		t.Errorf("Expected aggregated Memory %d, got %d", expectedMemory, snapshot.MemoryBytes)
	}
}

func TestMetricsChangeDetector_RemovePod(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelDebug, Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	detector := NewMetricsChangeDetector(logger)

	podUID := "test-pod-uid"
	metrics := createTestPodMetrics(500, 512*1024*1024)

	// Record sent
	detector.RecordSent(podUID, metrics)

	// Remove pod
	detector.RemovePod(podUID)

	// Check that the pod is removed
	detector.mu.RLock()
	_, exists := detector.lastSentMetrics[podUID]
	detector.mu.RUnlock()

	if exists {
		t.Errorf("Expected pod to be removed from tracking")
	}
}

func TestMetricsChangeDetector_Clear(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelDebug, Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	detector := NewMetricsChangeDetector(logger)

	// Add several pods
	for i := 0; i < 5; i++ {
		podUID := "test-pod-uid-" + string(rune(i))
		metrics := createTestPodMetrics(500, 512*1024*1024)
		detector.RecordSent(podUID, metrics)
	}

	// Verify tracked count
	if detector.GetTrackedPodsCount() != 5 {
		t.Errorf("Expected 5 tracked pods, got %d", detector.GetTrackedPodsCount())
	}

	// Clear all
	detector.Clear()

	// Verify empty
	if detector.GetTrackedPodsCount() != 0 {
		t.Errorf("Expected 0 tracked pods after clear, got %d", detector.GetTrackedPodsCount())
	}
}

func TestCalculateDeltaPercent(t *testing.T) {
	tests := []struct {
		name     string
		current  int64
		last     int64
		expected float64
	}{
		{
			name:     "No change",
			current:  1000,
			last:     1000,
			expected: 0.0,
		},
		{
			name:     "10% increase",
			current:  1100,
			last:     1000,
			expected: 0.10,
		},
		{
			name:     "15% increase",
			current:  1150,
			last:     1000,
			expected: 0.15,
		},
		{
			name:     "10% decrease",
			current:  900,
			last:     1000,
			expected: 0.10,
		},
		{
			name:     "50% decrease",
			current:  500,
			last:     1000,
			expected: 0.50,
		},
		{
			name:     "From zero to non-zero",
			current:  100,
			last:     0,
			expected: 1.0, // 100% change
		},
		{
			name:     "From non-zero to zero",
			current:  0,
			last:     100,
			expected: 1.0, // 100% change
		},
		{
			name:     "Both zero",
			current:  0,
			last:     0,
			expected: 0.0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := calculateDeltaPercent(tt.current, tt.last)

			// Compare with small epsilon for float comparison
			epsilon := 0.001
			if result < tt.expected-epsilon || result > tt.expected+epsilon {
				t.Errorf("calculateDeltaPercent(%d, %d) = %f, want %f",
					tt.current, tt.last, result, tt.expected)
			}
		})
	}
}

func TestMetricsChangeDetector_ConcurrentAccess(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelDebug, Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	detector := NewMetricsChangeDetector(logger)

	// Concurrent writes
	done := make(chan bool)

	for i := 0; i < 10; i++ {
		go func(id int) {
			podUID := "test-pod-" + string(rune(id))
			metrics := createTestPodMetrics(500, 512*1024*1024)
			detector.RecordSent(podUID, metrics)
			done <- true
		}(i)
	}

	// Wait for all goroutines
	for i := 0; i < 10; i++ {
		<-done
	}

	// Verify count
	if detector.GetTrackedPodsCount() != 10 {
		t.Errorf("Expected 10 tracked pods, got %d", detector.GetTrackedPodsCount())
	}

	// Concurrent reads
	for i := 0; i < 10; i++ {
		go func(id int) {
			podUID := "test-pod-" + string(rune(id))
			metrics := createTestPodMetrics(600, 512*1024*1024)
			_ = detector.CheckAndEstablishBaseline(podUID, metrics)
			done <- true
		}(i)
	}

	// Wait for all reads
	for i := 0; i < 10; i++ {
		<-done
	}
}

// Benchmark: CheckAndEstablishBaseline (hot path)
func BenchmarkMetricsChangeDetector_CheckAndEstablishBaseline(b *testing.B) {
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelInfo, Format: "json", Output: "stdout"})
	if err != nil {
		b.Fatalf("Failed to create logger: %v", err)
	}
	detector := NewMetricsChangeDetector(logger)

	podUID := "benchmark-pod"
	initialMetrics := createTestPodMetrics(1000, 1024*1024*1024)
	detector.RecordSent(podUID, initialMetrics)

	// Wait for debounce
	time.Sleep(50 * time.Millisecond)

	changedMetrics := createTestPodMetrics(1150, 1024*1024*1024)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = detector.CheckAndEstablishBaseline(podUID, changedMetrics)
	}
}

// Benchmark: RecordSent
func BenchmarkMetricsChangeDetector_RecordSent(b *testing.B) {
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelInfo, Format: "json", Output: "stdout"})
	if err != nil {
		b.Fatalf("Failed to create logger: %v", err)
	}
	detector := NewMetricsChangeDetector(logger)

	metrics := createTestPodMetrics(1000, 1024*1024*1024)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		podUID := "benchmark-pod-" + string(rune(i%100))
		detector.RecordSent(podUID, metrics)
	}
}

// TestMetricsChangeDetector_BaselineFromEnricher checks the scenario:
// - The enricher established the baseline through RecordSent (on a bulk sync with metrics)
// - CheckAndEstablishBaseline must return false (there is a baseline, no changes)
//
// This is critical to prevent duplicate METRICS_UPDATE:
// - Bulk sync WITH metrics → the enricher calls RecordSent → the baseline is established
// - Poll callback → CheckAndEstablishBaseline → false (no duplicate)
func TestMetricsChangeDetector_BaselineFromEnricher(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelDebug, Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	detector := NewMetricsChangeDetector(logger)

	podUID := "test-pod-uid"
	metrics := createTestPodMetrics(500, 512*1024*1024) // 500m CPU, 512Mi

	// Simulation: the enricher established the baseline through RecordSent
	detector.RecordSent(podUID, metrics)

	// Check that the baseline is established
	if detector.GetTrackedPodsCount() != 1 {
		t.Fatalf("Expected 1 tracked pod, got %d", detector.GetTrackedPodsCount())
	}

	// CheckAndEstablishBaseline must return false (there is a baseline, no changes)
	shouldSend := detector.CheckAndEstablishBaseline(podUID, metrics)
	if shouldSend {
		t.Errorf("Expected false (baseline exists from enricher, no changes), got true")
	}
}

// TestMetricsChangeDetector_BulkWithoutMetrics checks the problem scenario:
// - Bulk sync WITHOUT metrics → RecordSent is NOT called → NO baseline
// - The poll gets metrics → CheckAndEstablishBaseline must return true
// - METRICS_UPDATE is sent → RecordSent establishes the baseline
//
// This is the main fix for the "bulk without metrics" problem.
func TestMetricsChangeDetector_BulkWithoutMetrics(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelDebug, Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	detector := NewMetricsChangeDetector(logger)

	podUID := "test-pod-uid"
	metrics := createTestPodMetrics(500, 512*1024*1024) // 500m CPU, 512Mi

	// Step 1: Bulk sync WITHOUT metrics
	// RecordSent is NOT called (the enricher found no metrics in the poller cache)
	// NO baseline
	if detector.GetTrackedPodsCount() != 0 {
		t.Fatalf("Expected 0 tracked pods initially, got %d", detector.GetTrackedPodsCount())
	}

	// Step 2: The poll gets metrics
	// CheckAndEstablishBaseline must return true (there is no baseline)
	shouldSend := detector.CheckAndEstablishBaseline(podUID, metrics)
	if !shouldSend {
		t.Errorf("Expected true (no baseline, need to send METRICS_UPDATE), got false")
	}

	// Step 3: METRICS_UPDATE is sent, handleMetricsPolled calls RecordSent
	detector.RecordSent(podUID, metrics)

	// Step 4: The next poll must not send a duplicate
	shouldSend = detector.CheckAndEstablishBaseline(podUID, metrics)
	if shouldSend {
		t.Errorf("Expected false after RecordSent (baseline established), got true")
	}
}
