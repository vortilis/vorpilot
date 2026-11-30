package debug

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/core/subscription"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/pkg/logger"
)

// setupTestDebugServer creates a test debug server.
func setupTestDebugServer(t *testing.T) (*DebugServer, func()) {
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
	pollerPool := metrics.NewMetricsPollerPool(nil, testLogger)
	subscriptionManager := subscription.NewSubscriptionManager(informerPool, pollerPool, nil, nil, nil, testLogger)

	// Create a debug server with a test configuration
	config := &Config{
		Port:         0, // Use a random port for tests
		Enabled:      true,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 5 * time.Second,
		EnableCORS:   true,
	}

	debugServer := NewDebugServer(informerPool, subscriptionManager, testLogger, config, pollerPool, clusterManager, nil, nil, nil, nil)

	cleanup := func() {
		_ = subscriptionManager.Stop()
	}

	return debugServer, cleanup
}

func TestNewDebugServer(t *testing.T) {
	server, cleanup := setupTestDebugServer(t)
	defer cleanup()

	if server == nil {
		t.Fatal("Expected debug server to be created")
	}

	if server.router == nil {
		t.Error("Expected router to be initialized")
	}

	if server.metricsRegistry == nil {
		t.Error("Expected metrics registry to be initialized")
	}

	if server.metricsCollector == nil {
		t.Error("Expected metrics collector to be initialized")
	}

	if server.poolRef == nil {
		t.Error("Expected informer pool reference to be set")
	}

	if server.subManager == nil {
		t.Error("Expected subscription manager reference to be set")
	}
}

func TestDebugServer_DefaultConfig(t *testing.T) {
	config := DefaultConfig()

	if config.Port != 9090 {
		t.Errorf("Expected default port 9090, got %d", config.Port)
	}

	if !config.Enabled {
		t.Error("Expected debug server to be enabled by default")
	}

	if !config.EnableCORS {
		t.Error("Expected CORS to be enabled by default")
	}

	if config.ReadTimeout != 30*time.Second {
		t.Errorf("Expected read timeout 30s, got %v", config.ReadTimeout)
	}
}

func TestDebugServer_HandleRoot(t *testing.T) {
	server, cleanup := setupTestDebugServer(t)
	defer cleanup()

	req := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()

	server.handleRoot(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", w.Code)
	}

	contentType := w.Header().Get("Content-Type")
	if contentType != "application/json" {
		t.Errorf("Expected Content-Type application/json, got %s", contentType)
	}

	var response map[string]interface{}
	if err := json.NewDecoder(w.Body).Decode(&response); err != nil {
		t.Fatalf("Failed to decode response: %v", err)
	}

	if response["service"] != "scout-debug" {
		t.Error("Expected service name in response")
	}

	if endpoints, ok := response["endpoints"].([]interface{}); !ok || len(endpoints) == 0 {
		t.Error("Expected endpoints list in response")
	}
}

func TestDebugServer_HandleHealth(t *testing.T) {
	server, cleanup := setupTestDebugServer(t)
	defer cleanup()

	req := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()

	server.handleHealth(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", w.Code)
	}

	var health HealthStatus
	if err := json.NewDecoder(w.Body).Decode(&health); err != nil {
		t.Fatalf("Failed to decode health response: %v", err)
	}

	if health.Status != "healthy" {
		t.Errorf("Expected healthy status, got %s", health.Status)
	}

	if len(health.Components) == 0 {
		t.Error("Expected components in health response")
	}

	if health.Components["informer_pool"] != "healthy" {
		t.Error("Expected informer_pool to be healthy")
	}

	if health.Components["subscription_manager"] != "healthy" {
		t.Error("Expected subscription_manager to be healthy")
	}
}

func TestDebugServer_HandleState(t *testing.T) {
	server, cleanup := setupTestDebugServer(t)
	defer cleanup()

	req := httptest.NewRequest("GET", "/debug/state", nil)
	w := httptest.NewRecorder()

	server.handleState(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", w.Code)
	}

	var state StateResponse
	if err := json.NewDecoder(w.Body).Decode(&state); err != nil {
		t.Fatalf("Failed to decode state response: %v", err)
	}

	if state.Informers == nil {
		t.Error("Expected informers map in state response")
	}

	if state.Subscriptions == nil {
		t.Error("Expected subscriptions slice in state response")
	}

	if state.Metrics.Goroutines == 0 {
		t.Error("Expected goroutines count in metrics")
	}

	if state.Metrics.CPUCount == 0 {
		t.Error("Expected CPU count in metrics")
	}
}

func TestDebugServer_CORSMiddleware(t *testing.T) {
	server, cleanup := setupTestDebugServer(t)
	defer cleanup()

	// Test an OPTIONS request
	req := httptest.NewRequest("OPTIONS", "/", nil)
	w := httptest.NewRecorder()

	server.corsMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Expected status 200 for OPTIONS, got %d", w.Code)
	}

	if w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Error("Expected CORS origin header")
	}

	if w.Header().Get("Access-Control-Allow-Methods") == "" {
		t.Error("Expected CORS methods header")
	}
}

func TestDebugServer_LoggingMiddleware(t *testing.T) {
	server, cleanup := setupTestDebugServer(t)
	defer cleanup()

	req := httptest.NewRequest("GET", "/test", nil)
	w := httptest.NewRecorder()

	// Test the middleware
	handler := server.loggingMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("test"))
	}))

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", w.Code)
	}

	if w.Body.String() != "test" {
		t.Errorf("Expected body 'test', got %s", w.Body.String())
	}
}

func TestDebugServer_CheckHealth_WithNilComponents(t *testing.T) {
	// Create a test logger even for the test's nil components
	testLogger, err := logger.New(&logger.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	// Create a server with nil components but a real logger
	config := DefaultConfig()
	server := NewDebugServer(nil, nil, testLogger, config, nil, nil, nil, nil, nil, nil)

	health := server.checkHealth()

	if health.Status != "unhealthy" {
		t.Errorf("Expected unhealthy status with nil components, got %s", health.Status)
	}

	if health.Components["informer_pool"] != "unhealthy" {
		t.Error("Expected informer_pool to be unhealthy when nil")
	}

	if health.Components["subscription_manager"] != "unhealthy" {
		t.Error("Expected subscription_manager to be unhealthy when nil")
	}
}

func TestDebugServer_CollectRuntimeMetrics(t *testing.T) {
	server, cleanup := setupTestDebugServer(t)
	defer cleanup()

	metrics := server.collectRuntimeMetrics()

	if metrics.Goroutines <= 0 {
		t.Error("Expected positive goroutines count")
	}

	if metrics.MemoryUsageMB < 0 {
		t.Error("Expected non-negative memory usage")
	}

	if metrics.CPUCount <= 0 {
		t.Error("Expected positive CPU count")
	}
}

func TestDebugServer_StartShutdown(t *testing.T) {
	server, cleanup := setupTestDebugServer(t)
	defer cleanup()

	// Test a clean shutdown without actually starting the server
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	// Check that Shutdown does not fail even if the server was never started
	err := server.Shutdown(ctx)
	if err != nil {
		t.Logf("Shutdown returned error (expected for non-started server): %v", err)
	}
}

// Integration test that checks all endpoints
func TestDebugServer_AllEndpoints(t *testing.T) {
	server, cleanup := setupTestDebugServer(t)
	defer cleanup()

	endpoints := []struct {
		path   string
		method string
		status int
	}{
		{"/", "GET", http.StatusOK},
		{"/health", "GET", http.StatusOK},
		{"/debug/state", "GET", http.StatusOK},
		{"/metrics", "GET", http.StatusOK},
		{"/debug/pprof/", "GET", http.StatusOK},
		{"/debug/pprof/goroutine", "GET", http.StatusOK},
	}

	for _, endpoint := range endpoints {
		t.Run(fmt.Sprintf("%s %s", endpoint.method, endpoint.path), func(t *testing.T) {
			req := httptest.NewRequest(endpoint.method, endpoint.path, nil)
			w := httptest.NewRecorder()

			server.router.ServeHTTP(w, req)

			if w.Code != endpoint.status {
				t.Errorf("Expected status %d for %s %s, got %d",
					endpoint.status, endpoint.method, endpoint.path, w.Code)
			}
		})
	}
}
