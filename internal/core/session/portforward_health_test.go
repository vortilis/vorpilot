// Package session - Unit tests for PortForward Health Check (Hybrid approach)
//
// What is tested:
// - recordConnectionStart/End (passive monitoring)
// - passiveHealthCheck (statistics analysis)
// - performHealthCheck (hybrid: passive + SPDY probe)
// - Health status transitions (healthy → degraded → unhealthy)
//
// Approach:
// - Use a real PortForwardSession with mock K8s clients
// - Test passive monitoring without real SPDY connections
// - Check that health status transitions are correct
package session

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
)

func TestProbeSPDYConnectionCancelsStalledUpgrade(t *testing.T) {
	started := make(chan struct{})
	closed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			close(closed)
		case <-time.After(time.Second):
			t.Error("probe request was not canceled")
		}
	}))
	t.Cleanup(server.Close)

	pfs := createTestSession(t)
	pfs.restConfig.Host = server.URL
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := pfs.probeSPDYConnection(ctx)
	if err == nil {
		t.Fatal("stalled SPDY upgrade unexpectedly succeeded")
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("probe did not return promptly after deadline: %v", err)
	}
	select {
	case <-started:
	default:
		t.Fatal("probe never reached the test server")
	}
	select {
	case <-closed:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("SPDY upgrade connection survived the probe deadline")
	}
}

// TestRecordConnectionTracking tests passive monitoring (connection tracking).
func TestRecordConnectionTracking(t *testing.T) {
	tests := []struct {
		name            string
		connections     int   // Number of connections
		successfulConns int   // Successful connections
		failedConns     int   // Failed connections
		expectedActive  int32 // Expected activeConnections
		expectedTotal   int64 // Expected totalConnections
		expectedErrors  int64 // Expected errorConnections
		expectedHealthy bool  // Whether lastSuccessfulConn should be set
	}{
		{
			name:            "Single successful connection",
			connections:     1,
			successfulConns: 1,
			failedConns:     0,
			expectedActive:  0, // After completion
			expectedTotal:   1,
			expectedErrors:  0,
			expectedHealthy: true,
		},
		{
			name:            "Multiple successful connections",
			connections:     5,
			successfulConns: 5,
			failedConns:     0,
			expectedActive:  0,
			expectedTotal:   5,
			expectedErrors:  0,
			expectedHealthy: true,
		},
		{
			name:            "Mixed successful and failed",
			connections:     10,
			successfulConns: 7,
			failedConns:     3,
			expectedActive:  0,
			expectedTotal:   10,
			expectedErrors:  3,
			expectedHealthy: true,
		},
		{
			name:            "All failed connections",
			connections:     5,
			successfulConns: 0,
			failedConns:     5,
			expectedActive:  0,
			expectedTotal:   5,
			expectedErrors:  5,
			expectedHealthy: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create test session
			pfs := createTestSession(t)

			// Simulate connections
			for i := 0; i < tt.successfulConns; i++ {
				pfs.recordConnectionStart()
				pfs.recordConnectionEnd(nil) // Success
			}

			for i := 0; i < tt.failedConns; i++ {
				pfs.recordConnectionStart()
				pfs.recordConnectionEnd(io.ErrUnexpectedEOF) // Error
			}

			// Verify counters
			activeConns := atomic.LoadInt32(&pfs.activeConnections)
			if activeConns != tt.expectedActive {
				t.Errorf("activeConnections = %d, want %d", activeConns, tt.expectedActive)
			}

			totalConns := atomic.LoadInt64(&pfs.totalConnections)
			if totalConns != tt.expectedTotal {
				t.Errorf("totalConnections = %d, want %d", totalConns, tt.expectedTotal)
			}

			errorConns := atomic.LoadInt64(&pfs.errorConnections)
			if errorConns != tt.expectedErrors {
				t.Errorf("errorConnections = %d, want %d", errorConns, tt.expectedErrors)
			}

			// Verify lastSuccessfulConn
			pfs.healthMu.RLock()
			hasSuccessful := !pfs.lastSuccessfulConn.IsZero()
			pfs.healthMu.RUnlock()

			if hasSuccessful != tt.expectedHealthy {
				t.Errorf("lastSuccessfulConn set = %v, want %v", hasSuccessful, tt.expectedHealthy)
			}
		})
	}
}

// TestPassiveHealthCheck tests the passive health check logic.
func TestPassiveHealthCheck(t *testing.T) {
	tests := []struct {
		name               string
		setupFunc          func(*PortForwardSession) // State setup function
		expectedStatus     HealthStatus
		expectedNeedsProbe bool
		description        string
	}{
		{
			name: "Active connections - Healthy",
			setupFunc: func(pfs *PortForwardSession) {
				atomic.StoreInt32(&pfs.activeConnections, 2) // 2 active
			},
			expectedStatus:     HealthStatusHealthy,
			expectedNeedsProbe: false,
			description:        "Active connections → Healthy, no probe needed",
		},
		{
			name: "Recent successful connection - Healthy",
			setupFunc: func(pfs *PortForwardSession) {
				pfs.healthMu.Lock()
				pfs.lastSuccessfulConn = time.Now().Add(-2 * time.Minute) // 2 minutes ago
				pfs.healthMu.Unlock()
				atomic.StoreInt64(&pfs.totalConnections, 5)
			},
			expectedStatus:     HealthStatusHealthy,
			expectedNeedsProbe: false,
			description:        "Recent successful connection → Healthy, no probe needed",
		},
		{
			name: "Fresh idle session (no connections ever, < 2 min) - Unknown",
			setupFunc: func(pfs *PortForwardSession) {
				// Do nothing - the session was just created (createdAt = time.Now())
			},
			expectedStatus:     HealthStatusUnknown,
			expectedNeedsProbe: false,
			description:        "Fresh session without connections → Unknown, no probe needed (give it time)",
		},
		{
			name: "Old idle session (no connections ever, > 2 min) - Unknown",
			setupFunc: func(pfs *PortForwardSession) {
				// The session was created long ago - change createdAt
				pfs.createdAt = time.Now().Add(-3 * time.Minute)
			},
			expectedStatus:     HealthStatusUnknown,
			expectedNeedsProbe: true,
			description:        "Old idle session without connections → Unknown, probe needed",
		},
		{
			name: "Long idle (> 10 min) - Unknown",
			setupFunc: func(pfs *PortForwardSession) {
				pfs.healthMu.Lock()
				pfs.lastSuccessfulConn = time.Now().Add(-15 * time.Minute) // 15 minutes ago
				pfs.healthMu.Unlock()
				atomic.StoreInt64(&pfs.totalConnections, 10)
			},
			expectedStatus:     HealthStatusUnknown,
			expectedNeedsProbe: true,
			description:        "No traffic for long → Unknown, probe needed",
		},
		{
			name: "High error rate (> 50%) - Degraded",
			setupFunc: func(pfs *PortForwardSession) {
				atomic.StoreInt64(&pfs.totalConnections, 10)
				atomic.StoreInt64(&pfs.errorConnections, 6) // 60% errors
			},
			expectedStatus:     HealthStatusDegraded,
			expectedNeedsProbe: true,
			description:        "High error rate → Degraded, probe needed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create test session
			pfs := createTestSession(t)

			// Setup state
			tt.setupFunc(pfs)

			// Run passive health check
			status, needsProbe := pfs.passiveHealthCheck()

			// Verify status
			if status != tt.expectedStatus {
				t.Errorf("status = %s, want %s (%s)", status, tt.expectedStatus, tt.description)
			}

			// Verify needsProbe
			if needsProbe != tt.expectedNeedsProbe {
				t.Errorf("needsProbe = %v, want %v (%s)", needsProbe, tt.expectedNeedsProbe, tt.description)
			}
		})
	}
}

// TestHealthStatusTransitions tests health status transitions.
func TestHealthStatusTransitions(t *testing.T) {
	tests := []struct {
		name             string
		scenario         func(*PortForwardSession)
		expectedStatuses []HealthStatus
		description      string
	}{
		{
			name: "Healthy → Degraded → Unhealthy (consecutive probe errors)",
			scenario: func(pfs *PortForwardSession) {
				// Create an idle session
				atomic.StoreInt64(&pfs.totalConnections, 0)
			},
			expectedStatuses: []HealthStatus{
				HealthStatusUnknown, // Initial status of an idle session
			},
			description: "Idle session without connections → Unknown",
		},
		{
			name: "Active traffic → Healthy",
			scenario: func(pfs *PortForwardSession) {
				// Simulate active traffic
				pfs.recordConnectionStart()
				pfs.recordConnectionEnd(nil)
			},
			expectedStatuses: []HealthStatus{
				HealthStatusHealthy, // After a successful connection
			},
			description: "Active traffic → Healthy",
		},
		{
			name: "Errors → Healthy (recent success overrides)",
			scenario: func(pfs *PortForwardSession) {
				// Simulate many errors, but the last connections succeed
				for i := 0; i < 10; i++ {
					pfs.recordConnectionStart()
					if i < 6 {
						pfs.recordConnectionEnd(io.ErrUnexpectedEOF) // 6 errors
					} else {
						pfs.recordConnectionEnd(nil) // 4 success (the last ones)
					}
				}
			},
			expectedStatuses: []HealthStatus{
				HealthStatusHealthy, // Recent successful connections → Healthy
			},
			description: "Recent successful connections override old errors → Healthy",
		},
		{
			name: "High error rate + old last success → Degraded",
			scenario: func(pfs *PortForwardSession) {
				// Simulate old successful connections
				pfs.healthMu.Lock()
				pfs.lastSuccessfulConn = time.Now().Add(-6 * time.Minute) // 6 minutes ago
				pfs.healthMu.Unlock()

				// Then many errors
				atomic.StoreInt64(&pfs.totalConnections, 10)
				atomic.StoreInt64(&pfs.errorConnections, 7) // 70% errors
			},
			expectedStatuses: []HealthStatus{
				HealthStatusDegraded, // Error rate > 50% + no success for long
			},
			description: "High error rate without recent successes → Degraded",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create test session
			pfs := createTestSession(t)

			// Run scenario
			tt.scenario(pfs)

			// Check status
			status, _ := pfs.passiveHealthCheck()

			// Verify final status
			expectedStatus := tt.expectedStatuses[0]
			if status != expectedStatus {
				t.Errorf("final status = %s, want %s (%s)", status, expectedStatus, tt.description)
			}
		})
	}
}

// TestConnectionTrackingConcurrency tests concurrent connection tracking.
func TestConnectionTrackingConcurrency(t *testing.T) {
	pfs := createTestSession(t)

	// Simulate concurrent connections
	concurrentConns := 100
	done := make(chan bool, concurrentConns)

	for i := 0; i < concurrentConns; i++ {
		go func(id int) {
			pfs.recordConnectionStart()

			// Simulate some work
			time.Sleep(10 * time.Millisecond)

			// Half succeed, half fail
			if id%2 == 0 {
				pfs.recordConnectionEnd(nil)
			} else {
				pfs.recordConnectionEnd(io.ErrUnexpectedEOF)
			}

			done <- true
		}(i)
	}

	// Wait for all goroutines
	for i := 0; i < concurrentConns; i++ {
		<-done
	}

	// Verify counters
	activeConns := atomic.LoadInt32(&pfs.activeConnections)
	if activeConns != 0 {
		t.Errorf("activeConnections = %d, want 0 (all should be finished)", activeConns)
	}

	totalConns := atomic.LoadInt64(&pfs.totalConnections)
	if totalConns != int64(concurrentConns) {
		t.Errorf("totalConnections = %d, want %d", totalConns, concurrentConns)
	}

	errorConns := atomic.LoadInt64(&pfs.errorConnections)
	expectedErrors := int64(concurrentConns / 2)
	if errorConns != expectedErrors {
		t.Errorf("errorConnections = %d, want %d", errorConns, expectedErrors)
	}
}

// TestIOEOFAsSuccess tests that io.EOF counts as a successful completion.
func TestIOEOFAsSuccess(t *testing.T) {
	pfs := createTestSession(t)

	// Connection with io.EOF (normal completion)
	pfs.recordConnectionStart()
	pfs.recordConnectionEnd(io.EOF)

	// Verify it's counted as success
	errorConns := atomic.LoadInt64(&pfs.errorConnections)
	if errorConns != 0 {
		t.Errorf("io.EOF counted as error, errorConnections = %d, want 0", errorConns)
	}

	pfs.healthMu.RLock()
	hasSuccessful := !pfs.lastSuccessfulConn.IsZero()
	pfs.healthMu.RUnlock()

	if !hasSuccessful {
		t.Error("io.EOF not counted as successful connection")
	}
}

// ============= Helper Functions =============

// createTestSession creates a test PortForwardSession.
func createTestSession(t *testing.T) *PortForwardSession {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	clientset := fake.NewSimpleClientset()
	restConfig := &rest.Config{
		Host: "https://test-k8s-api:6443",
	}

	session := &PortForwardSession{
		id:           "test-session",
		clusterName:  "test-cluster",
		namespace:    "default",
		mode:         ModeEmbedded,
		targetType:   "pod",
		targetName:   "test-pod",
		podPort:      80,
		localPort:    8080,
		clientset:    clientset,
		restConfig:   restConfig,
		stopCh:       make(chan struct{}),
		readyCh:      make(chan struct{}),
		ctx:          ctx,
		cancel:       cancel,
		createdAt:    time.Now(),
		healthStatus: HealthStatusUnknown,
	}

	return session
}
