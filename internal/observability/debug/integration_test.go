package debug

import (
	"encoding/json"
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

// TestDebugServer_StateEndpoint_WithRealData tests the /debug/state endpoint with real data.
func TestDebugServer_StateEndpoint_WithRealData(t *testing.T) {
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

	// Create the debug server
	debugServer := NewDebugServer(informerPool, subscriptionManager, testLogger, nil, pollerPool, clusterManager, nil, nil, nil, nil)

	defer func() {
		_ = subscriptionManager.Stop()
	}()

	// No real subscription is created, since there is no real cluster
	// Just test that the debug server can collect state without errors

	// Test the /debug/state endpoint
	request := httptest.NewRequest("GET", "/debug/state", nil)
	w := httptest.NewRecorder()

	debugServer.handleState(w, request)

	if w.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", w.Code)
	}

	var state StateResponse
	if err := json.NewDecoder(w.Body).Decode(&state); err != nil {
		t.Fatalf("Failed to decode state response: %v", err)
	}

	// Check that the data structure is valid (it may be empty)
	if state.Subscriptions == nil {
		t.Error("Expected subscriptions slice to be initialized")
	}

	if state.Informers == nil {
		t.Error("Expected informers map to be initialized")
	}

	// Check the runtime metrics
	if state.Metrics.Goroutines <= 0 {
		t.Error("Expected positive goroutines count in metrics")
	}

	if state.Metrics.CPUCount <= 0 {
		t.Error("Expected positive CPU count in metrics")
	}

	// Check the timestamp
	if time.Since(state.Timestamp) > time.Minute {
		t.Error("State timestamp seems too old")
	}
}

// TestDebugServer_HealthEndpoint_ComponentCheck tests the health check with real components.
func TestDebugServer_HealthEndpoint_ComponentCheck(t *testing.T) {
	testLogger, err := logger.New(&logger.Config{
		Level:  "DEBUG",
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
	pollerPool := metrics.NewMetricsPollerPool(nil, testLogger)
	subscriptionManager := subscription.NewSubscriptionManager(informerPool, pollerPool, nil, nil, nil, testLogger)

	debugServer := NewDebugServer(informerPool, subscriptionManager, testLogger, nil, pollerPool, clusterManager, nil, nil, nil, nil)

	defer func() {
		_ = subscriptionManager.Stop()
	}()

	req := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()

	debugServer.handleHealth(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", w.Code)
	}

	var health HealthStatus
	if err := json.NewDecoder(w.Body).Decode(&health); err != nil {
		t.Fatalf("Failed to decode health response: %v", err)
	}

	// Check the overall status
	if health.Status != "healthy" {
		t.Errorf("Expected healthy status, got %s", health.Status)
	}

	// Check the components
	expectedComponents := []string{"informer_pool", "subscription_manager", "runtime"}
	for _, component := range expectedComponents {
		status, exists := health.Components[component]
		if !exists {
			t.Errorf("Expected component %s in health response", component)
		}
		if status != "healthy" && status != "degraded" {
			t.Errorf("Expected component %s to be healthy or degraded, got %s", component, status)
		}
	}
}

// TestDebugServer_TTLCountdown tests the TTL countdown display for STALE informers.
func TestDebugServer_TTLCountdown(t *testing.T) {
	// This test needs a more complex setup to simulate the STALE state
	// For now just check that the code does not fail while handling TTL
	testLogger, err := logger.New(&logger.Config{
		Level:  "DEBUG",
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
	pollerPool := metrics.NewMetricsPollerPool(nil, testLogger)
	subscriptionManager := subscription.NewSubscriptionManager(informerPool, pollerPool, nil, nil, nil, testLogger)

	debugServer := NewDebugServer(informerPool, subscriptionManager, testLogger, nil, pollerPool, clusterManager, nil, nil, nil, nil)

	defer func() {
		_ = subscriptionManager.Stop()
	}()

	// Collect the state - must work without errors
	state := debugServer.collectState()

	if state == nil {
		t.Error("Expected state to be collected")
		return
	}

	if state.Informers == nil {
		t.Error("Expected informers map to be initialized")
	}

	if state.Subscriptions == nil {
		t.Error("Expected subscriptions slice to be initialized")
	}
}
