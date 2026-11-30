package subscription

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/structpb"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// mockPollerEntry - a mock PollerEntry for tests
type mockPollerEntry struct {
	podMetrics     map[string]*metricsv1beta1.PodMetrics
	lastUpdateTime time.Time
	stale          bool
}

func (m *mockPollerEntry) GetPodMetrics(namespace, name string) (*metricsv1beta1.PodMetrics, bool) {
	key := namespace + "/" + name
	pm, found := m.podMetrics[key]
	return pm, found
}

func (m *mockPollerEntry) GetLastUpdateTime() time.Time {
	return m.lastUpdateTime
}

func (m *mockPollerEntry) IsStale() bool {
	return m.stale
}

// Helper that creates a test logger
func testLogger() *logpkg.Logger {
	logger, _ := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelError, // Minimize the output in tests
		Format: "json",
		Output: "stdout",
	})
	return logger
}

// Helper that creates a ResourceUpdate with pod metadata
func createPodResourceUpdate(namespace, name string) *pbv1.ResourceUpdate {
	// Create the pod object as a structpb.Struct
	podObject, _ := structpb.NewStruct(map[string]any{
		"metadata": map[string]any{
			"name":      name,
			"namespace": namespace,
		},
		"spec": map[string]any{
			"containers": []any{
				map[string]any{
					"name":  "test-container",
					"image": "nginx:latest",
				},
			},
		},
	})

	return &pbv1.ResourceUpdate{
		EventType: pbv1.ResourceUpdate_ADDED,
		Object:    podObject,
		Metadata: &pbv1.SubscriptionMetadata{
			ResourceType: "pods",
			Namespace:    namespace,
		},
	}
}

// TestPodEnricher_EnrichPods checks a successful enrichment of pods
func TestPodEnricher_EnrichPods(t *testing.T) {
	// Arrange
	namespace := "default"
	podName := "test-pod"

	// Create mock PodMetrics
	podMetrics := &metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{
			Name:      podName,
			Namespace: namespace,
		},
		Timestamp: metav1.Time{Time: time.Now()},
		Containers: []metricsv1beta1.ContainerMetrics{
			{
				Name: "container1",
				Usage: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("500m"),
					corev1.ResourceMemory: resource.MustParse("512Mi"),
				},
			},
		},
	}

	mockEntry := &mockPollerEntry{
		podMetrics: map[string]*metricsv1beta1.PodMetrics{
			namespace + "/" + podName: podMetrics,
		},
		lastUpdateTime: time.Now(),
		stale:          false,
	}

	enricher := NewPodEnricher(mockEntry, nil, testLogger())
	update := createPodResourceUpdate(namespace, podName)

	// Act
	enricher.Enrich(update)

	// Assert
	if update.UsageMetrics == nil {
		t.Fatal("Expected UsageMetrics to be set, got nil")
	}

	if update.UsageMetrics.CpuTotal != "500m" {
		t.Errorf("Expected CPU usage '500m', got '%s'", update.UsageMetrics.CpuTotal)
	}

	if update.UsageMetrics.MemoryTotal != "512Mi" {
		t.Errorf("Expected Memory usage '512Mi', got '%s'", update.UsageMetrics.MemoryTotal)
	}

	if update.UsageMetrics.MeasuredAt == nil {
		t.Error("Expected MeasuredAt to be set, got nil")
	}
}

// TestPodEnricher_EnrichNonPods checks that enrichment is skipped for non-pods
func TestPodEnricher_EnrichNonPods(t *testing.T) {
	// Arrange
	mockEntry := &mockPollerEntry{
		podMetrics:     make(map[string]*metricsv1beta1.PodMetrics),
		lastUpdateTime: time.Now(),
		stale:          false,
	}

	enricher := NewPodEnricher(mockEntry, nil, testLogger())

	update := &pbv1.ResourceUpdate{
		EventType: pbv1.ResourceUpdate_ADDED,
		Metadata: &pbv1.SubscriptionMetadata{
			ResourceType: "services", // NOT pods
			Namespace:    "default",
		},
	}

	// Act
	enricher.Enrich(update)

	// Assert
	if update.UsageMetrics != nil {
		t.Errorf("Expected UsageMetrics to be nil for non-pods, got %+v", update.UsageMetrics)
	}
}

// TestPodEnricher_MetricsNotFound checks graceful degradation when there are no metrics
func TestPodEnricher_MetricsNotFound(t *testing.T) {
	// Arrange
	mockEntry := &mockPollerEntry{
		podMetrics:     make(map[string]*metricsv1beta1.PodMetrics), // Empty cache
		lastUpdateTime: time.Now(),
		stale:          false,
	}

	enricher := NewPodEnricher(mockEntry, nil, testLogger())
	update := createPodResourceUpdate("default", "missing-pod")

	// Act
	enricher.Enrich(update)

	// Assert
	if update.UsageMetrics != nil {
		t.Errorf("Expected UsageMetrics to be nil when metrics not found, got %+v", update.UsageMetrics)
	}
}

// TestPodEnricher_StaleMetrics checks that enrichment is skipped for stale metrics
func TestPodEnricher_StaleMetrics(t *testing.T) {
	// Arrange
	namespace := "default"
	podName := "test-pod"

	podMetrics := &metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{
			Name:      podName,
			Namespace: namespace,
		},
		Timestamp: metav1.Time{Time: time.Now().Add(-10 * time.Minute)}, // Old timestamp
		Containers: []metricsv1beta1.ContainerMetrics{
			{
				Name: "container1",
				Usage: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("500m"),
					corev1.ResourceMemory: resource.MustParse("512Mi"),
				},
			},
		},
	}

	mockEntry := &mockPollerEntry{
		podMetrics: map[string]*metricsv1beta1.PodMetrics{
			namespace + "/" + podName: podMetrics,
		},
		lastUpdateTime: time.Now().Add(-10 * time.Minute), // Stale
		stale:          true,                              // Mark as stale
	}

	enricher := NewPodEnricher(mockEntry, nil, testLogger())
	update := createPodResourceUpdate(namespace, podName)

	// Act
	enricher.Enrich(update)

	// Assert
	if update.UsageMetrics != nil {
		t.Errorf("Expected UsageMetrics to be nil for stale metrics, got %+v", update.UsageMetrics)
	}
}

// TestPodEnricher_MultiContainer checks the aggregation of metrics over containers
func TestPodEnricher_MultiContainer(t *testing.T) {
	// Arrange
	namespace := "default"
	podName := "multi-container-pod"

	podMetrics := &metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{
			Name:      podName,
			Namespace: namespace,
		},
		Timestamp: metav1.Time{Time: time.Now()},
		Containers: []metricsv1beta1.ContainerMetrics{
			{
				Name: "container1",
				Usage: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("300m"),
					corev1.ResourceMemory: resource.MustParse("256Mi"),
				},
			},
			{
				Name: "container2",
				Usage: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("200m"),
					corev1.ResourceMemory: resource.MustParse("256Mi"),
				},
			},
			{
				Name: "container3",
				Usage: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("500m"),
					corev1.ResourceMemory: resource.MustParse("512Mi"),
				},
			},
		},
	}

	mockEntry := &mockPollerEntry{
		podMetrics: map[string]*metricsv1beta1.PodMetrics{
			namespace + "/" + podName: podMetrics,
		},
		lastUpdateTime: time.Now(),
		stale:          false,
	}

	enricher := NewPodEnricher(mockEntry, nil, testLogger())
	update := createPodResourceUpdate(namespace, podName)

	// Act
	enricher.Enrich(update)

	// Assert
	if update.UsageMetrics == nil {
		t.Fatal("Expected UsageMetrics to be set, got nil")
	}

	// Total CPU: 300m + 200m + 500m = 1000m = 1
	expectedCPU := "1"
	if update.UsageMetrics.CpuTotal != expectedCPU {
		t.Errorf("Expected aggregated CPU usage '%s', got '%s'", expectedCPU, update.UsageMetrics.CpuTotal)
	}

	// Total Memory: 256Mi + 256Mi + 512Mi = 1024Mi
	expectedMemory := "1024Mi"
	if update.UsageMetrics.MemoryTotal != expectedMemory {
		t.Errorf("Expected aggregated Memory usage '%s', got '%s'", expectedMemory, update.UsageMetrics.MemoryTotal)
	}
}

// TestConvertPodMetricsToProto checks the correct conversion to protobuf
func TestConvertPodMetricsToProto(t *testing.T) {
	// Arrange
	now := time.Now()
	podMetrics := &metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "default",
		},
		Timestamp: metav1.Time{Time: now},
		Containers: []metricsv1beta1.ContainerMetrics{
			{
				Name: "container1",
				Usage: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("1500m"),
					corev1.ResourceMemory: resource.MustParse("2Gi"),
				},
			},
		},
	}

	// Act
	protoMetrics := convertPodMetricsToProto(podMetrics)

	// Assert
	if protoMetrics == nil {
		t.Fatal("Expected non-nil PodUsageMetrics")
	}

	if protoMetrics.CpuTotal != "1500m" {
		t.Errorf("Expected CPU usage '1500m', got '%s'", protoMetrics.CpuTotal)
	}

	if protoMetrics.MemoryTotal != "2048Mi" {
		t.Errorf("Expected Memory usage '2048Mi', got '%s'", protoMetrics.MemoryTotal)
	}

	if protoMetrics.MeasuredAt == nil {
		t.Fatal("Expected MeasuredAt to be set")
	}

	// Check the timestamp (with a 1 second tolerance)
	measuredTime := protoMetrics.MeasuredAt.AsTime()
	if measuredTime.Sub(now).Abs() > time.Second {
		t.Errorf("Expected timestamp ~%v, got %v", now, measuredTime)
	}
}

// TestFormatCPU checks the CPU formatting
func TestFormatCPU(t *testing.T) {
	tests := []struct {
		name     string
		milliCPU int64
		expected string
	}{
		{
			name:     "Zero CPU",
			milliCPU: 0,
			expected: "0",
		},
		{
			name:     "MilliCPU format",
			milliCPU: 500,
			expected: "500m",
		},
		{
			name:     "Whole number cores",
			milliCPU: 1000,
			expected: "1",
		},
		{
			name:     "Multiple cores",
			milliCPU: 2000,
			expected: "2",
		},
		{
			name:     "Mixed milliCPU",
			milliCPU: 1500,
			expected: "1500m",
		},
		{
			name:     "Small value",
			milliCPU: 1,
			expected: "1m",
		},
		{
			name:     "Large value",
			milliCPU: 16000,
			expected: "16",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := formatCPU(tt.milliCPU)
			if result != tt.expected {
				t.Errorf("formatCPU(%d) = %s, expected %s", tt.milliCPU, result, tt.expected)
			}
		})
	}
}

// TestFormatMemory checks the Memory formatting (always Mi, rounded up)
func TestFormatMemory(t *testing.T) {
	tests := []struct {
		name     string
		bytes    int64
		expected string
	}{
		{
			name:     "Zero memory",
			bytes:    0,
			expected: "0",
		},
		{
			name:     "Sub-Mi bytes round up",
			bytes:    500,
			expected: "1Mi", // < 1Mi rounds up to 1Mi
		},
		{
			name:     "1 KiB rounds up",
			bytes:    1024,
			expected: "1Mi", // 1Ki < 1Mi rounds up to 1Mi
		},
		{
			name:     "1 MiB exact",
			bytes:    1024 * 1024,
			expected: "1Mi",
		},
		{
			name:     "512 MiB",
			bytes:    512 * 1024 * 1024,
			expected: "512Mi",
		},
		{
			name:     "1 GiB = 1024 Mi",
			bytes:    1024 * 1024 * 1024,
			expected: "1024Mi",
		},
		{
			name:     "2 GiB = 2048 Mi",
			bytes:    2 * 1024 * 1024 * 1024,
			expected: "2048Mi",
		},
		{
			name:     "1 TiB = 1048576 Mi",
			bytes:    1024 * 1024 * 1024 * 1024,
			expected: "1048576Mi",
		},
		{
			name:     "Non-aligned sub-Mi rounds up",
			bytes:    1536, // 1.5 KiB
			expected: "1Mi",
		},
		{
			name:     "Non-aligned MiB rounds up",
			bytes:    1024*1024 + 512, // 1 MiB + 512 bytes
			expected: "2Mi",           // Rounds up to 2Mi
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := formatMemory(tt.bytes)
			if result != tt.expected {
				t.Errorf("formatMemory(%d) = %s, expected %s", tt.bytes, result, tt.expected)
			}
		})
	}
}

// TestPodEnricher_EmptyContainers checks the handling of pods without containers
func TestPodEnricher_EmptyContainers(t *testing.T) {
	// Arrange
	namespace := "default"
	podName := "empty-pod"

	podMetrics := &metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{
			Name:      podName,
			Namespace: namespace,
		},
		Timestamp:  metav1.Time{Time: time.Now()},
		Containers: []metricsv1beta1.ContainerMetrics{}, // Empty containers
	}

	mockEntry := &mockPollerEntry{
		podMetrics: map[string]*metricsv1beta1.PodMetrics{
			namespace + "/" + podName: podMetrics,
		},
		lastUpdateTime: time.Now(),
		stale:          false,
	}

	enricher := NewPodEnricher(mockEntry, nil, testLogger())
	update := createPodResourceUpdate(namespace, podName)

	// Act
	enricher.Enrich(update)

	// Assert
	if update.UsageMetrics == nil {
		t.Fatal("Expected UsageMetrics to be set, got nil")
	}

	// Empty containers should result in "0" for both CPU and Memory
	if update.UsageMetrics.CpuTotal != "0" {
		t.Errorf("Expected CPU usage '0', got '%s'", update.UsageMetrics.CpuTotal)
	}

	if update.UsageMetrics.MemoryTotal != "0" {
		t.Errorf("Expected Memory usage '0', got '%s'", update.UsageMetrics.MemoryTotal)
	}
}

// TestPodEnricher_MissingMetadata checks the handling of an update without metadata
func TestPodEnricher_MissingMetadata(t *testing.T) {
	// Arrange
	mockEntry := &mockPollerEntry{
		podMetrics:     make(map[string]*metricsv1beta1.PodMetrics),
		lastUpdateTime: time.Now(),
		stale:          false,
	}

	enricher := NewPodEnricher(mockEntry, nil, testLogger())

	update := &pbv1.ResourceUpdate{
		EventType: pbv1.ResourceUpdate_ADDED,
		Metadata:  nil, // Missing metadata
	}

	// Act
	enricher.Enrich(update)

	// Assert - should not panic, just skip enrichment
	if update.UsageMetrics != nil {
		t.Errorf("Expected UsageMetrics to be nil for missing metadata, got %+v", update.UsageMetrics)
	}
}

// TestPodEnricher_MissingPodName checks the handling of an update without a pod name
func TestPodEnricher_MissingPodName(t *testing.T) {
	// Arrange
	mockEntry := &mockPollerEntry{
		podMetrics:     make(map[string]*metricsv1beta1.PodMetrics),
		lastUpdateTime: time.Now(),
		stale:          false,
	}

	enricher := NewPodEnricher(mockEntry, nil, testLogger())

	// Create update without pod name in object
	update := &pbv1.ResourceUpdate{
		EventType: pbv1.ResourceUpdate_ADDED,
		Object:    &structpb.Struct{Fields: map[string]*structpb.Value{}}, // Empty object
		Metadata: &pbv1.SubscriptionMetadata{
			ResourceType: "pods",
			Namespace:    "default",
		},
	}

	// Act
	enricher.Enrich(update)

	// Assert - should not panic, just skip enrichment
	if update.UsageMetrics != nil {
		t.Errorf("Expected UsageMetrics to be nil for missing pod name, got %+v", update.UsageMetrics)
	}
}

// BenchmarkPodEnricher_Enrich measures the latency of the enrichment operation
func BenchmarkPodEnricher_Enrich(b *testing.B) {
	// Arrange
	namespace := "default"
	podName := "test-pod"

	podMetrics := &metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{
			Name:      podName,
			Namespace: namespace,
		},
		Timestamp: metav1.Time{Time: time.Now()},
		Containers: []metricsv1beta1.ContainerMetrics{
			{
				Name: "container1",
				Usage: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("500m"),
					corev1.ResourceMemory: resource.MustParse("512Mi"),
				},
			},
		},
	}

	mockEntry := &mockPollerEntry{
		podMetrics: map[string]*metricsv1beta1.PodMetrics{
			namespace + "/" + podName: podMetrics,
		},
		lastUpdateTime: time.Now(),
		stale:          false,
	}

	enricher := NewPodEnricher(mockEntry, nil, testLogger())
	update := createPodResourceUpdate(namespace, podName)

	// Act
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		// Reset UsageMetrics to keep the measurement clean
		update.UsageMetrics = nil
		enricher.Enrich(update)
	}
}

// BenchmarkFormatCPU measures the overhead of CPU formatting
func BenchmarkFormatCPU(b *testing.B) {
	for i := 0; i < b.N; i++ {
		formatCPU(1500) // 1.5 cores
	}
}

// BenchmarkFormatMemory measures the overhead of Memory formatting
func BenchmarkFormatMemory(b *testing.B) {
	for i := 0; i < b.N; i++ {
		formatMemory(2 * 1024 * 1024 * 1024) // 2 GiB
	}
}

// TestPodEnricher_TableOnlyMode checks enrichment when Object==nil
// (table-only mode - ResourceName/ResourceNamespace are used)
func TestPodEnricher_TableOnlyMode(t *testing.T) {
	// Arrange
	namespace := "default"
	podName := "test-pod"

	podMetrics := &metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{
			Name:      podName,
			Namespace: namespace,
		},
		Timestamp: metav1.Time{Time: time.Now()},
		Containers: []metricsv1beta1.ContainerMetrics{
			{
				Name: "container1",
				Usage: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("500m"),
					corev1.ResourceMemory: resource.MustParse("512Mi"),
				},
			},
		},
	}

	mockEntry := &mockPollerEntry{
		podMetrics: map[string]*metricsv1beta1.PodMetrics{
			namespace + "/" + podName: podMetrics,
		},
		lastUpdateTime: time.Now(),
		stale:          false,
	}

	enricher := NewPodEnricher(mockEntry, nil, testLogger())

	// Create an update WITHOUT Object (table-only mode),
	// but WITH ResourceName/ResourceNamespace
	update := &pbv1.ResourceUpdate{
		EventType:         pbv1.ResourceUpdate_ADDED,
		Object:            nil, // table-only mode
		ResourceName:      podName,
		ResourceNamespace: namespace,
		Metadata: &pbv1.SubscriptionMetadata{
			ResourceType: "pods",
			Namespace:    namespace,
		},
	}

	// Act
	enricher.Enrich(update)

	// Assert - the metrics must be filled through the fallback
	if update.UsageMetrics == nil {
		t.Fatal("UsageMetrics should not be nil in table-only mode")
	}
	if update.UsageMetrics.CpuTotal != "500m" {
		t.Errorf("CpuTotal = %s, want 500m", update.UsageMetrics.CpuTotal)
	}
	if update.UsageMetrics.MemoryTotal != "512Mi" {
		t.Errorf("MemoryTotal = %s, want 512Mi", update.UsageMetrics.MemoryTotal)
	}
}

// TestPodEnricher_RecordSentOnEnrich checks that on successful enrichment
// detector.RecordSent() is called to establish the baseline.
// This is critical for METRICS_UPDATE events to work correctly.
func TestPodEnricher_RecordSentOnEnrich(t *testing.T) {
	// Arrange
	namespace := "default"
	podName := "test-pod"
	// IMPORTANT: podKey = namespace/name (not the UID!)
	// The Metrics-server API does not fill UID in PodMetrics
	podKey := namespace + "/" + podName

	podMetrics := &metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{
			Name:      podName,
			Namespace: namespace,
			UID:       "test-pod-uid-123", // the UID is not used for the key
		},
		Timestamp: metav1.Time{Time: time.Now()},
		Containers: []metricsv1beta1.ContainerMetrics{
			{
				Name: "container1",
				Usage: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("500m"),
					corev1.ResourceMemory: resource.MustParse("512Mi"),
				},
			},
		},
	}

	mockEntry := &mockPollerEntry{
		podMetrics: map[string]*metricsv1beta1.PodMetrics{
			namespace + "/" + podName: podMetrics,
		},
		lastUpdateTime: time.Now(),
		stale:          false,
	}

	// Create a real detector to check RecordSent
	detector := NewMetricsChangeDetector(testLogger())

	// The enricher with the detector
	enricher := NewPodEnricher(mockEntry, detector, testLogger())
	update := createPodResourceUpdate(namespace, podName)

	// Act
	enricher.Enrich(update)

	// Assert - the detector must hold a baseline for podKey
	if detector.GetTrackedPodsCount() != 1 {
		t.Errorf("Expected 1 tracked pod, got %d", detector.GetTrackedPodsCount())
	}

	// Check that the baseline is established through CheckAndEstablishBaseline
	// (it must return false because the baseline exists and nothing changed)
	shouldSend := detector.CheckAndEstablishBaseline(podKey, podMetrics)
	if shouldSend {
		t.Error("Expected false (baseline exists, no changes), got true")
	}
}

// TestPodEnricher_NoRecordSentWithoutMetrics checks that if the metrics
// are not found in the poller cache, RecordSent is NOT called.
// This is critical for the "bulk without metrics" scenario.
func TestPodEnricher_NoRecordSentWithoutMetrics(t *testing.T) {
	// Arrange
	mockEntry := &mockPollerEntry{
		podMetrics:     make(map[string]*metricsv1beta1.PodMetrics), // Empty cache
		lastUpdateTime: time.Now(),
		stale:          false,
	}

	// Create a real detector to check
	detector := NewMetricsChangeDetector(testLogger())

	// The enricher with the detector
	enricher := NewPodEnricher(mockEntry, detector, testLogger())
	update := createPodResourceUpdate("default", "missing-pod")

	// Act
	enricher.Enrich(update)

	// Assert - the detector must be empty (NO baseline established)
	if detector.GetTrackedPodsCount() != 0 {
		t.Errorf("Expected 0 tracked pods, got %d", detector.GetTrackedPodsCount())
	}
}

// TestPodEnricher_NoRecordSentWithStaleMetrics checks that if the metrics
// are stale, RecordSent is NOT called.
func TestPodEnricher_NoRecordSentWithStaleMetrics(t *testing.T) {
	// Arrange
	namespace := "default"
	podName := "test-pod"

	podMetrics := &metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{
			Name:      podName,
			Namespace: namespace,
			UID:       "test-pod-uid-456",
		},
		Timestamp: metav1.Time{Time: time.Now().Add(-10 * time.Minute)},
		Containers: []metricsv1beta1.ContainerMetrics{
			{
				Name: "container1",
				Usage: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("500m"),
					corev1.ResourceMemory: resource.MustParse("512Mi"),
				},
			},
		},
	}

	mockEntry := &mockPollerEntry{
		podMetrics: map[string]*metricsv1beta1.PodMetrics{
			namespace + "/" + podName: podMetrics,
		},
		lastUpdateTime: time.Now().Add(-10 * time.Minute),
		stale:          true, // Mark as stale
	}

	// Create a real detector to check
	detector := NewMetricsChangeDetector(testLogger())

	// The enricher with the detector
	enricher := NewPodEnricher(mockEntry, detector, testLogger())
	update := createPodResourceUpdate(namespace, podName)

	// Act
	enricher.Enrich(update)

	// Assert - the detector must be empty (NO baseline established)
	if detector.GetTrackedPodsCount() != 0 {
		t.Errorf("Expected 0 tracked pods for stale metrics, got %d", detector.GetTrackedPodsCount())
	}
}
