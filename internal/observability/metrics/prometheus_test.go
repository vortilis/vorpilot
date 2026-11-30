package metrics

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	coremetrics "vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/core/subscription"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/pkg/logger"
)

// setupTestMetricsCollector creates a test metrics collector.
func setupTestMetricsCollector(t *testing.T) (*MetricsCollector, func()) {
	// Create a test logger
	testLogger, err := logger.New(&logger.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	// Create test components
	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	informerPool := informer.NewInformerPool(nil, clusterManager, testLogger)
	pollerPool := coremetrics.NewMetricsPollerPool(nil, testLogger)
	subscriptionManager := subscription.NewSubscriptionManager(informerPool, pollerPool, nil, nil, nil, testLogger)

	// Create a metrics collector with a test configuration
	config := &Config{
		Namespace:      "scout_test",
		UpdateInterval: 100 * time.Millisecond, // Fast updates for tests
		Enabled:        true,
	}

	metricsCollector := NewMetricsCollector(informerPool, subscriptionManager, nil, testLogger, config)

	cleanup := func() {
		_ = metricsCollector.Stop()
		_ = subscriptionManager.Stop()
	}

	return metricsCollector, cleanup
}

func TestNewMetricsCollector(t *testing.T) {
	collector, cleanup := setupTestMetricsCollector(t)
	defer cleanup()

	if collector == nil {
		t.Fatal("Expected metrics collector to be created")
	}

	if collector.informersActive == nil {
		t.Error("Expected informers active metric to be initialized")
	}

	if collector.subscriptionsTotal == nil {
		t.Error("Expected subscriptions total metric to be initialized")
	}

	if collector.goroutineCount == nil {
		t.Error("Expected goroutine count metric to be initialized")
	}

	if collector.informerPool == nil {
		t.Error("Expected informer pool reference to be set")
	}

	if collector.subscriptionManager == nil {
		t.Error("Expected subscription manager reference to be set")
	}
}

func TestMetricsCollector_DefaultConfig(t *testing.T) {
	config := DefaultConfig()

	if config.Namespace != "scout" {
		t.Errorf("Expected default namespace 'scout', got %s", config.Namespace)
	}

	if config.UpdateInterval != 30*time.Second {
		t.Errorf("Expected default update interval 30s, got %v", config.UpdateInterval)
	}

	if !config.Enabled {
		t.Error("Expected metrics to be enabled by default")
	}
}

func TestMetricsCollector_Register(t *testing.T) {
	collector, cleanup := setupTestMetricsCollector(t)
	defer cleanup()

	registry := prometheus.NewRegistry()

	err := collector.Register(registry)
	if err != nil {
		t.Fatalf("Failed to register metrics: %v", err)
	}

	// Update the metrics so the runtime metrics have values
	collector.updateRuntimeMetrics()

	// Check that the metrics are registered
	metricFamilies, err := registry.Gather()
	if err != nil {
		t.Fatalf("Failed to gather metrics: %v", err)
	}

	if len(metricFamilies) == 0 {
		t.Error("Expected at least one metric family to be registered")
	}

	// Check that the runtime metrics are present (they always have values)
	expectedMetrics := []string{
		"scout_test_goroutines_total",
		"scout_test_memory_usage_bytes",
		"scout_test_gc_count_total",
	}

	foundMetrics := make(map[string]bool)
	for _, family := range metricFamilies {
		foundMetrics[family.GetName()] = true
	}

	for _, expected := range expectedMetrics {
		if !foundMetrics[expected] {
			t.Errorf("Expected metric %s to be registered", expected)
		}
	}

	// Check that at least some metrics are present
	if len(metricFamilies) < 3 {
		t.Errorf("Expected at least 3 metric families, got %d", len(metricFamilies))
	}
}

func TestMetricsCollector_StartStop(t *testing.T) {
	collector, cleanup := setupTestMetricsCollector(t)
	defer cleanup()

	// Check the initial state
	if collector.running {
		t.Error("Expected collector to not be running initially")
	}

	// Start the collector
	err := collector.Start()
	if err != nil {
		t.Fatalf("Failed to start metrics collector: %v", err)
	}

	if !collector.running {
		t.Error("Expected collector to be running after Start()")
	}

	// A second start must not return an error
	err = collector.Start()
	if err != nil {
		t.Error("Expected second Start() to not return error")
	}

	// Stop the collector
	err = collector.Stop()
	if err != nil {
		t.Fatalf("Failed to stop metrics collector: %v", err)
	}

	if collector.running {
		t.Error("Expected collector to not be running after Stop()")
	}

	// A second stop must not return an error
	err = collector.Stop()
	if err != nil {
		t.Error("Expected second Stop() to not return error")
	}
}

func TestMetricsCollector_UpdateAllMetrics(t *testing.T) {
	collector, cleanup := setupTestMetricsCollector(t)
	defer cleanup()

	// Register the metrics
	registry := prometheus.NewRegistry()
	err := collector.Register(registry)
	if err != nil {
		t.Fatalf("Failed to register metrics: %v", err)
	}

	// Update the metrics
	collector.updateAllMetrics()

	// Check that the metrics were updated
	metricFamilies, err := registry.Gather()
	if err != nil {
		t.Fatalf("Failed to gather metrics: %v", err)
	}

	// The runtime metrics must be there
	goroutineMetricFound := false
	memoryMetricFound := false

	for _, family := range metricFamilies {
		switch family.GetName() {
		case "scout_test_goroutines_total":
			goroutineMetricFound = true
			if len(family.GetMetric()) > 0 {
				value := family.GetMetric()[0].GetGauge().GetValue()
				if value <= 0 {
					t.Error("Expected positive goroutine count")
				}
			}
		case "scout_test_memory_usage_bytes":
			memoryMetricFound = true
			if len(family.GetMetric()) > 0 {
				value := family.GetMetric()[0].GetGauge().GetValue()
				if value <= 0 {
					t.Error("Expected positive memory usage")
				}
			}
		}
	}

	if !goroutineMetricFound {
		t.Error("Expected to find goroutine metric")
	}

	if !memoryMetricFound {
		t.Error("Expected to find memory metric")
	}
}

func TestMetricsCollector_RecordAPIRequest(t *testing.T) {
	collector, cleanup := setupTestMetricsCollector(t)
	defer cleanup()

	registry := prometheus.NewRegistry()
	err := collector.Register(registry)
	if err != nil {
		t.Fatalf("Failed to register metrics: %v", err)
	}

	// Record an API request
	duration := 100 * time.Millisecond
	collector.RecordAPIRequest("GET", "/debug/state", "200", duration)

	// Check that the metrics were recorded
	metricFamilies, err := registry.Gather()
	if err != nil {
		t.Fatalf("Failed to gather metrics: %v", err)
	}

	apiRequestsFound := false
	requestDurationFound := false

	for _, family := range metricFamilies {
		switch family.GetName() {
		case "scout_test_api_requests_total":
			apiRequestsFound = true
			if len(family.GetMetric()) > 0 {
				value := family.GetMetric()[0].GetCounter().GetValue()
				if value != 1 {
					t.Errorf("Expected API request count to be 1, got %f", value)
				}
			}
		case "scout_test_request_duration_seconds":
			requestDurationFound = true
			if len(family.GetMetric()) > 0 {
				count := family.GetMetric()[0].GetHistogram().GetSampleCount()
				if count != 1 {
					t.Errorf("Expected request duration sample count to be 1, got %d", count)
				}
			}
		}
	}

	if !apiRequestsFound {
		t.Error("Expected to find API requests metric")
	}

	if !requestDurationFound {
		t.Error("Expected to find request duration metric")
	}
}

func TestMetricsCollector_RecordError(t *testing.T) {
	collector, cleanup := setupTestMetricsCollector(t)
	defer cleanup()

	registry := prometheus.NewRegistry()
	err := collector.Register(registry)
	if err != nil {
		t.Fatalf("Failed to register metrics: %v", err)
	}

	// Record an error
	collector.RecordError("subscription_manager", "connection_failed")

	// Check that the metric was recorded
	metricFamilies, err := registry.Gather()
	if err != nil {
		t.Fatalf("Failed to gather metrics: %v", err)
	}

	errorMetricFound := false

	for _, family := range metricFamilies {
		if family.GetName() == "scout_test_errors_total" {
			errorMetricFound = true
			if len(family.GetMetric()) > 0 {
				value := family.GetMetric()[0].GetCounter().GetValue()
				if value != 1 {
					t.Errorf("Expected error count to be 1, got %f", value)
				}
			}
			break
		}
	}

	if !errorMetricFound {
		t.Error("Expected to find error metric")
	}
}

func TestMetricsCollector_GetMetrics(t *testing.T) {
	collector, cleanup := setupTestMetricsCollector(t)
	defer cleanup()

	metrics := collector.GetMetrics()

	if metrics == nil {
		t.Fatal("Expected metrics map to be returned")
	}

	// Check that the key metrics are present
	expectedKeys := []string{"informers_count", "subscriptions_count", "goroutines", "memory_bytes", "gc_count"}

	for _, key := range expectedKeys {
		if _, exists := metrics[key]; !exists {
			t.Errorf("Expected metric key %s to exist", key)
		}
	}

	// Check the value types
	if goroutines, ok := metrics["goroutines"].(int); !ok || goroutines <= 0 {
		t.Error("Expected positive goroutines count")
	}

	if memoryBytes, ok := metrics["memory_bytes"].(uint64); !ok || memoryBytes == 0 {
		t.Error("Expected non-zero memory usage")
	}
}

func TestMetricsCollector_RuntimeStats(t *testing.T) {
	collector, cleanup := setupTestMetricsCollector(t)
	defer cleanup()

	// Test getGoroutineCount
	count := collector.getGoroutineCount()
	if count <= 0 {
		t.Error("Expected positive goroutine count")
	}

	// Test getMemoryStats
	stats := collector.getMemoryStats()
	if stats.alloc == 0 {
		t.Error("Expected non-zero memory allocation")
	}
}
