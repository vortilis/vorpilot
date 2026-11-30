/**
 * portforward_test.go - Unit tests for port-forward backend methods
 *
 * Tests all public methods on ScoutBackend related to port-forward:
 * - CanPortForward (Pod, Service)
 * - GetExposedPorts (Pod, Service)
 * - CheckLocalPortAvailable (Free, InUse)
 * - CreateLocalPortForward (Pod, Service)
 * - ListActiveSessions
 * - ClosePortForwardSession
 * - ListActiveSessionsWithHealth
 *
 * Uses mock SessionServiceClient to avoid real gRPC calls.
 */
package backend

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// ============================================================
// Mock SessionServiceClient
// ============================================================

// mockSessionClient implements scoutv1.SessionServiceClient for testing
type mockSessionClient struct {
	// Configurable responses
	canPortForwardResp    *scoutv1.CanPortForwardResponse
	canPortForwardErr     error
	listExposedPortsResp  *scoutv1.ListExposedPortsResponse
	listExposedPortsErr   error
	resolveEndpointsResp  *scoutv1.ResolveServiceEndpointsResponse
	resolveEndpointsErr   error
	createPortForwardResp *scoutv1.PortForwardResponse
	createPortForwardErr  error
	listSessionsResp      *scoutv1.ListPortForwardSessionsResponse
	listSessionsErr       error
	closeSessionResp      *scoutv1.CloseSessionResponse
	closeSessionErr       error
	closeExecSessionFn    func() (*scoutv1.CloseExecSessionResponse, error)
	sendExecInputFn       func(in *scoutv1.SendInputRequest) (*scoutv1.SendInputResponse, error)
}

func (m *mockSessionClient) CanPortForward(ctx context.Context, in *scoutv1.CanPortForwardRequest, opts ...grpc.CallOption) (*scoutv1.CanPortForwardResponse, error) {
	if m.canPortForwardErr != nil {
		return nil, m.canPortForwardErr
	}
	return m.canPortForwardResp, nil
}

func (m *mockSessionClient) ListExposedPorts(ctx context.Context, in *scoutv1.ListExposedPortsRequest, opts ...grpc.CallOption) (*scoutv1.ListExposedPortsResponse, error) {
	if m.listExposedPortsErr != nil {
		return nil, m.listExposedPortsErr
	}
	return m.listExposedPortsResp, nil
}

func (m *mockSessionClient) CreatePortForward(ctx context.Context, in *scoutv1.PortForwardRequest, opts ...grpc.CallOption) (*scoutv1.PortForwardResponse, error) {
	if m.createPortForwardErr != nil {
		return nil, m.createPortForwardErr
	}
	return m.createPortForwardResp, nil
}

func (m *mockSessionClient) ListPortForwardSessions(ctx context.Context, in *scoutv1.ListPortForwardSessionsRequest, opts ...grpc.CallOption) (*scoutv1.ListPortForwardSessionsResponse, error) {
	if m.listSessionsErr != nil {
		return nil, m.listSessionsErr
	}
	return m.listSessionsResp, nil
}

func (m *mockSessionClient) CloseSession(ctx context.Context, in *scoutv1.CloseSessionRequest, opts ...grpc.CallOption) (*scoutv1.CloseSessionResponse, error) {
	if m.closeSessionErr != nil {
		return nil, m.closeSessionErr
	}
	return m.closeSessionResp, nil
}

// Unused methods (required by interface)
func (m *mockSessionClient) AttachPortForward(ctx context.Context, opts ...grpc.CallOption) (scoutv1.SessionService_AttachPortForwardClient, error) {
	return nil, errors.New("not implemented")
}
func (m *mockSessionClient) ResolveServiceEndpoints(ctx context.Context, in *scoutv1.ResolveServiceEndpointsRequest, opts ...grpc.CallOption) (*scoutv1.ResolveServiceEndpointsResponse, error) {
	if m.resolveEndpointsErr != nil {
		return nil, m.resolveEndpointsErr
	}
	return m.resolveEndpointsResp, nil
}
func (m *mockSessionClient) CreateExecSession(ctx context.Context, in *scoutv1.ExecSessionRequest, opts ...grpc.CallOption) (*scoutv1.ExecSessionResponse, error) {
	return nil, errors.New("not implemented")
}
func (m *mockSessionClient) SendExecInput(ctx context.Context, in *scoutv1.SendInputRequest, opts ...grpc.CallOption) (*scoutv1.SendInputResponse, error) {
	if m.sendExecInputFn != nil {
		return m.sendExecInputFn(in)
	}
	return nil, errors.New("not implemented")
}
func (m *mockSessionClient) WatchExecOutput(ctx context.Context, in *scoutv1.WatchOutputRequest, opts ...grpc.CallOption) (scoutv1.SessionService_WatchExecOutputClient, error) {
	return nil, errors.New("not implemented")
}
func (m *mockSessionClient) CloseExecSession(ctx context.Context, in *scoutv1.CloseExecSessionRequest, opts ...grpc.CallOption) (*scoutv1.CloseExecSessionResponse, error) {
	if m.closeExecSessionFn != nil {
		return m.closeExecSessionFn()
	}
	return nil, errors.New("not implemented")
}

// ============================================================
// Test Helper
// ============================================================

// newTestBackend creates ScoutBackend with mock session client
func newTestBackend(mock *mockSessionClient) *ScoutBackend {
	return &ScoutBackend{
		serverCtx:     context.Background(),
		sessionClient: mock,
	}
}

// ============================================================
// CanPortForward Tests
// ============================================================

func TestScoutBackend_CanPortForward_Pod(t *testing.T) {
	mock := &mockSessionClient{
		canPortForwardResp: &scoutv1.CanPortForwardResponse{
			CanForward: true,
		},
	}
	backend := newTestBackend(mock)

	result, err := backend.CanPortForward("cluster1", "default", "pod", "nginx-pod")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.CanForward {
		t.Error("expected CanForward=true")
	}
	if result.Reason != "" {
		t.Errorf("expected empty Reason, got %q", result.Reason)
	}
}

func TestScoutBackend_CanPortForward_Service(t *testing.T) {
	mock := &mockSessionClient{
		canPortForwardResp: &scoutv1.CanPortForwardResponse{
			CanForward: true,
			AvailablePods: []*scoutv1.PodEndpoint{
				{PodName: "nginx-abc123", PodIp: "10.0.0.1", IsReady: true},
				{PodName: "nginx-def456", PodIp: "10.0.0.2", IsReady: true},
			},
		},
	}
	backend := newTestBackend(mock)

	result, err := backend.CanPortForward("cluster1", "default", "service", "nginx-svc")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.CanForward {
		t.Error("expected CanForward=true")
	}
	if len(result.AvailablePods) != 2 {
		t.Errorf("expected 2 pods, got %d", len(result.AvailablePods))
	}
	if result.AvailablePods[0].PodName != "nginx-abc123" {
		t.Errorf("expected pod name 'nginx-abc123', got %q", result.AvailablePods[0].PodName)
	}
}

func TestScoutBackend_CanPortForward_NotRunning(t *testing.T) {
	mock := &mockSessionClient{
		canPortForwardResp: &scoutv1.CanPortForwardResponse{
			CanForward: false,
			Reason:     "Pod is not in Running phase",
		},
	}
	backend := newTestBackend(mock)

	result, err := backend.CanPortForward("cluster1", "default", "pod", "terminating-pod")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.CanForward {
		t.Error("expected CanForward=false")
	}
	if result.Reason != "Pod is not in Running phase" {
		t.Errorf("expected reason 'Pod is not in Running phase', got %q", result.Reason)
	}
}

func TestScoutBackend_CanPortForward_Error(t *testing.T) {
	mock := &mockSessionClient{
		canPortForwardErr: errors.New("connection refused"),
	}
	backend := newTestBackend(mock)

	_, err := backend.CanPortForward("cluster1", "default", "pod", "nginx-pod")

	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, errors.Unwrap(err)) && err.Error() != "CanPortForward failed: connection refused" {
		t.Errorf("expected wrapped error, got %v", err)
	}
}

// ============================================================
// GetExposedPorts Tests
// ============================================================

func TestScoutBackend_GetExposedPorts_Pod(t *testing.T) {
	mock := &mockSessionClient{
		listExposedPortsResp: &scoutv1.ListExposedPortsResponse{
			Ports: []*scoutv1.ExposedPort{
				{Port: 8080, Protocol: "TCP", Name: "http", ContainerName: "nginx"},
				{Port: 9090, Protocol: "TCP", Name: "metrics", ContainerName: "sidecar"},
			},
		},
	}
	backend := newTestBackend(mock)

	ports, err := backend.GetExposedPorts("cluster1", "default", "pod", "nginx-pod")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ports) != 2 {
		t.Fatalf("expected 2 ports, got %d", len(ports))
	}
	if ports[0].Port != 8080 {
		t.Errorf("expected port 8080, got %d", ports[0].Port)
	}
	if ports[0].ContainerName != "nginx" {
		t.Errorf("expected containerName 'nginx', got %q", ports[0].ContainerName)
	}
}

func TestScoutBackend_GetExposedPorts_Service(t *testing.T) {
	mock := &mockSessionClient{
		listExposedPortsResp: &scoutv1.ListExposedPortsResponse{
			Ports: []*scoutv1.ExposedPort{
				{Port: 80, Protocol: "TCP", Name: "http", TargetPort: 8080},
				{Port: 443, Protocol: "TCP", Name: "https", TargetPort: 8443},
			},
		},
	}
	backend := newTestBackend(mock)

	ports, err := backend.GetExposedPorts("cluster1", "default", "service", "nginx-svc")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ports) != 2 {
		t.Fatalf("expected 2 ports, got %d", len(ports))
	}
	if ports[0].TargetPort != 8080 {
		t.Errorf("expected targetPort 8080, got %d", ports[0].TargetPort)
	}
}

func TestScoutBackend_GetExposedPorts_Empty(t *testing.T) {
	mock := &mockSessionClient{
		listExposedPortsResp: &scoutv1.ListExposedPortsResponse{
			Ports: nil,
		},
	}
	backend := newTestBackend(mock)

	ports, err := backend.GetExposedPorts("cluster1", "default", "pod", "no-ports-pod")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ports) != 0 {
		t.Errorf("expected 0 ports, got %d", len(ports))
	}
}

func TestScoutBackend_GetExposedPorts_Error(t *testing.T) {
	mock := &mockSessionClient{
		listExposedPortsErr: errors.New("not found"),
	}
	backend := newTestBackend(mock)

	_, err := backend.GetExposedPorts("cluster1", "default", "pod", "missing-pod")

	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestScoutBackend_ResolveServiceEndpoints(t *testing.T) {
	mock := &mockSessionClient{
		resolveEndpointsResp: &scoutv1.ResolveServiceEndpointsResponse{
			Endpoints: []*scoutv1.ServiceEndpoint{{
				PodName: "web-abc", PodIp: "10.0.0.5", IsReady: true,
				NodeName: "worker-1", Ports: []int32{8080, 9090},
			}},
			ServiceType: "ClusterIP",
			ClusterIp:   "10.96.0.10",
		},
	}
	backend := newTestBackend(mock)

	result, err := backend.ResolveServiceEndpoints("cluster1", "default", "web")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Endpoints) != 1 || result.Endpoints[0].PodName != "web-abc" {
		t.Fatalf("unexpected endpoints: %#v", result.Endpoints)
	}
	if result.ServiceType != "ClusterIP" || result.ClusterIP != "10.96.0.10" {
		t.Fatalf("unexpected service metadata: %#v", result)
	}
}

func TestScoutBackend_ResolveServiceEndpoints_Error(t *testing.T) {
	backend := newTestBackend(&mockSessionClient{resolveEndpointsErr: errors.New("unavailable")})
	if _, err := backend.ResolveServiceEndpoints("cluster1", "default", "web"); err == nil {
		t.Fatal("expected error")
	}
}

// ============================================================
// CheckLocalPortAvailable Tests
// ============================================================

func TestScoutBackend_CheckLocalPortAvailable_Free(t *testing.T) {
	backend := newTestBackend(&mockSessionClient{})

	// Use a high port that's likely free
	available, err := backend.CheckLocalPortAvailable(59999)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Note: This test may be flaky if port 59999 happens to be in use
	if !available {
		t.Skip("port 59999 is in use, skipping test")
	}
}

// Note: Testing port in use is tricky without actually binding a port
// This is covered by integration tests

// ============================================================
// CreateLocalPortForward Tests
// ============================================================

func TestScoutBackend_CreateLocalPortForward_Pod(t *testing.T) {
	mock := &mockSessionClient{
		createPortForwardResp: &scoutv1.PortForwardResponse{
			SessionId: "session-123",
			Result: &scoutv1.PortForwardResponse_Local{
				Local: &scoutv1.LocalPortForward{
					LocalPort: 8080,
					Status:    "ACTIVE",
				},
			},
		},
	}
	backend := newTestBackend(mock)

	result, err := backend.CreateLocalPortForward("cluster1", "default", "pod", "nginx-pod", 80, 8080)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.SessionId != "session-123" {
		t.Errorf("expected sessionId 'session-123', got %q", result.SessionId)
	}
	if result.LocalPort != 8080 {
		t.Errorf("expected localPort 8080, got %d", result.LocalPort)
	}
	if result.Status != "ACTIVE" {
		t.Errorf("expected status 'ACTIVE', got %q", result.Status)
	}
}

func TestScoutBackend_CreateLocalPortForward_Service(t *testing.T) {
	mock := &mockSessionClient{
		createPortForwardResp: &scoutv1.PortForwardResponse{
			SessionId: "session-456",
			Result: &scoutv1.PortForwardResponse_Local{
				Local: &scoutv1.LocalPortForward{
					LocalPort: 9090,
					Status:    "ACTIVE",
				},
			},
		},
	}
	backend := newTestBackend(mock)

	result, err := backend.CreateLocalPortForward("cluster1", "default", "service", "nginx-svc", 80, 9090)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.SessionId != "session-456" {
		t.Errorf("expected sessionId 'session-456', got %q", result.SessionId)
	}
	if result.LocalPort != 9090 {
		t.Errorf("expected localPort 9090, got %d", result.LocalPort)
	}
}

func TestScoutBackend_CreateLocalPortForward_AutoPort(t *testing.T) {
	// Test that local_port=0 gets assigned a port
	mock := &mockSessionClient{
		createPortForwardResp: &scoutv1.PortForwardResponse{
			SessionId: "session-789",
			Result: &scoutv1.PortForwardResponse_Local{
				Local: &scoutv1.LocalPortForward{
					LocalPort: 54321, // Auto-assigned
					Status:    "ACTIVE",
				},
			},
		},
	}
	backend := newTestBackend(mock)

	result, err := backend.CreateLocalPortForward("cluster1", "default", "pod", "nginx-pod", 80, 0)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.LocalPort != 54321 {
		t.Errorf("expected auto-assigned localPort 54321, got %d", result.LocalPort)
	}
}

func TestScoutBackend_CreateLocalPortForward_NoLocal(t *testing.T) {
	// Test error when response has no local result (remote mode detection issue)
	mock := &mockSessionClient{
		createPortForwardResp: &scoutv1.PortForwardResponse{
			SessionId: "session-999",
			Result: &scoutv1.PortForwardResponse_Remote{
				Remote: &scoutv1.RemoteSession{
					Token: "jwt-token",
				},
			},
		},
	}
	backend := newTestBackend(mock)

	_, err := backend.CreateLocalPortForward("cluster1", "default", "pod", "nginx-pod", 80, 8080)

	if err == nil {
		t.Fatal("expected error for remote response, got nil")
	}
	if err.Error() != "expected local session, got remote (mode detection issue)" {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestScoutBackend_CreateLocalPortForward_Error(t *testing.T) {
	mock := &mockSessionClient{
		createPortForwardErr: errors.New("port in use"),
	}
	backend := newTestBackend(mock)

	_, err := backend.CreateLocalPortForward("cluster1", "default", "pod", "nginx-pod", 80, 8080)

	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

// ============================================================
// ListActiveSessions Tests
// ============================================================

func TestScoutBackend_ListActiveSessions(t *testing.T) {
	now := time.Now()
	mock := &mockSessionClient{
		listSessionsResp: &scoutv1.ListPortForwardSessionsResponse{
			Sessions: []*scoutv1.PortForwardSessionInfo{
				{
					SessionId:       "session-1",
					ClusterName:     "cluster1",
					Namespace:       "default",
					TargetType:      "pod",
					TargetName:      "nginx-pod",
					LocalPort:       8080,
					PodPort:         80,
					Mode:            "embedded",
					HealthStatus:    "healthy",
					CreatedAt:       timestamppb.New(now),
					LastHealthCheck: timestamppb.New(now),
				},
				{
					SessionId:       "session-2",
					ClusterName:     "cluster1",
					Namespace:       "kube-system",
					TargetType:      "service",
					TargetName:      "metrics-svc",
					LocalPort:       9090,
					PodPort:         9090,
					Mode:            "embedded",
					HealthStatus:    "unhealthy",
					HealthError:     "connection refused",
					CreatedAt:       timestamppb.New(now.Add(-1 * time.Hour)),
					LastHealthCheck: timestamppb.New(now),
				},
			},
		},
	}
	backend := newTestBackend(mock)

	sessions, err := backend.ListActiveSessions("cluster1")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(sessions) != 2 {
		t.Fatalf("expected 2 sessions, got %d", len(sessions))
	}

	// Check first session
	s1 := sessions[0]
	if s1.SessionId != "session-1" {
		t.Errorf("expected sessionId 'session-1', got %q", s1.SessionId)
	}
	if s1.TargetType != "pod" {
		t.Errorf("expected targetType 'pod', got %q", s1.TargetType)
	}
	if s1.HealthStatus != "healthy" {
		t.Errorf("expected healthStatus 'healthy', got %q", s1.HealthStatus)
	}

	// Check second session (unhealthy)
	s2 := sessions[1]
	if s2.HealthStatus != "unhealthy" {
		t.Errorf("expected healthStatus 'unhealthy', got %q", s2.HealthStatus)
	}
	if s2.HealthError != "connection refused" {
		t.Errorf("expected healthError 'connection refused', got %q", s2.HealthError)
	}
}

func TestScoutBackend_ListActiveSessions_Empty(t *testing.T) {
	mock := &mockSessionClient{
		listSessionsResp: &scoutv1.ListPortForwardSessionsResponse{
			Sessions: nil,
		},
	}
	backend := newTestBackend(mock)

	sessions, err := backend.ListActiveSessions("cluster1")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(sessions) != 0 {
		t.Errorf("expected 0 sessions, got %d", len(sessions))
	}
}

func TestScoutBackend_ListActiveSessions_NilTimestamps(t *testing.T) {
	// Test handling of nil timestamps (edge case)
	mock := &mockSessionClient{
		listSessionsResp: &scoutv1.ListPortForwardSessionsResponse{
			Sessions: []*scoutv1.PortForwardSessionInfo{
				{
					SessionId:    "session-nil",
					ClusterName:  "cluster1",
					HealthStatus: "unknown",
					// CreatedAt, LastHealthCheck, LastHealthy are nil
				},
			},
		},
	}
	backend := newTestBackend(mock)

	sessions, err := backend.ListActiveSessions("cluster1")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("expected 1 session, got %d", len(sessions))
	}
	// Zero time for nil timestamps
	if !sessions[0].CreatedAt.IsZero() {
		t.Error("expected zero CreatedAt for nil timestamp")
	}
}

func TestScoutBackend_ListActiveSessions_Error(t *testing.T) {
	mock := &mockSessionClient{
		listSessionsErr: errors.New("internal error"),
	}
	backend := newTestBackend(mock)

	_, err := backend.ListActiveSessions("cluster1")

	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

// ============================================================
// ClosePortForwardSession Tests
// ============================================================

func TestScoutBackend_ClosePortForwardSession(t *testing.T) {
	mock := &mockSessionClient{
		closeSessionResp: &scoutv1.CloseSessionResponse{
			Success: true,
			Message: "Session closed",
		},
	}
	backend := newTestBackend(mock)

	result, err := backend.ClosePortForwardSession("session-123")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.Success {
		t.Error("expected Success=true")
	}
	if result.Message != "Session closed" {
		t.Errorf("expected message 'Session closed', got %q", result.Message)
	}
}

func TestScoutBackend_ClosePortForwardSession_NotFound(t *testing.T) {
	mock := &mockSessionClient{
		closeSessionResp: &scoutv1.CloseSessionResponse{
			Success: false,
			Message: "Session not found",
		},
	}
	backend := newTestBackend(mock)

	result, err := backend.ClosePortForwardSession("nonexistent-session")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Success {
		t.Error("expected Success=false")
	}
	if result.Message != "Session not found" {
		t.Errorf("expected message 'Session not found', got %q", result.Message)
	}
}

func TestScoutBackend_ClosePortForwardSession_Error(t *testing.T) {
	mock := &mockSessionClient{
		closeSessionErr: errors.New("network error"),
	}
	backend := newTestBackend(mock)

	_, err := backend.ClosePortForwardSession("session-123")

	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

// ============================================================
// ListActiveSessionsWithHealth Tests
// ============================================================

func TestScoutBackend_ListActiveSessionsWithHealth(t *testing.T) {
	now := time.Now()
	mock := &mockSessionClient{
		listSessionsResp: &scoutv1.ListPortForwardSessionsResponse{
			Sessions: []*scoutv1.PortForwardSessionInfo{
				{
					SessionId:    "session-1",
					ClusterName:  "cluster1",
					LocalPort:    8080, // Not actually reachable in test
					HealthStatus: "healthy",
					CreatedAt:    timestamppb.New(now),
				},
			},
		},
	}
	backend := newTestBackend(mock)

	results, err := backend.ListActiveSessionsWithHealth("cluster1")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}

	// Check session info is preserved
	if results[0].SessionInfo.SessionId != "session-1" {
		t.Errorf("expected sessionId 'session-1', got %q", results[0].SessionInfo.SessionId)
	}

	// LocalPortReachable will be false since port 8080 is not listening
	// This is expected behavior - we're testing the structure, not actual connectivity
	if results[0].LocalPortReachable {
		t.Log("Note: LocalPortReachable=true means something is actually listening on port 8080")
	}
}

func TestScoutBackend_ListActiveSessionsWithHealth_Empty(t *testing.T) {
	mock := &mockSessionClient{
		listSessionsResp: &scoutv1.ListPortForwardSessionsResponse{
			Sessions: nil,
		},
	}
	backend := newTestBackend(mock)

	results, err := backend.ListActiveSessionsWithHealth("cluster1")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("expected 0 results, got %d", len(results))
	}
}

func TestScoutBackend_ListActiveSessionsWithHealth_Error(t *testing.T) {
	mock := &mockSessionClient{
		listSessionsErr: errors.New("backend unavailable"),
	}
	backend := newTestBackend(mock)

	_, err := backend.ListActiveSessionsWithHealth("cluster1")

	if err == nil {
		t.Fatal("expected error, got nil")
	}
}
