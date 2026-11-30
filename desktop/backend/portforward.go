/**
 * portforward.go - Port Forward operations via embedded Scout
 *
 * All methods are part of ScoutBackend (sessionClient already available).
 * Provides Wails bindings for:
 * - CanPortForward: check if port-forward is possible
 * - GetExposedPorts: list available ports for pod/service
 * - CheckLocalPortAvailable: check if local port is free
 * - CreateLocalPortForward: create port-forward session (EMBEDDED mode)
 * - ListActiveSessions: get list of active sessions
 * - ClosePortForwardSession: close a session
 */
package backend

import (
	"fmt"
	"net"
	"sync"
	"time"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// ============================================================
// Types for Wails bindings (JSON-friendly)
// ============================================================

// CanPortForwardResult contains the result of CanPortForward check
type CanPortForwardResult struct {
	CanForward    bool          `json:"canForward"`
	Reason        string        `json:"reason,omitempty"`
	AvailablePods []PodEndpoint `json:"availablePods,omitempty"`
}

// PodEndpoint represents a pod backing a service
type PodEndpoint struct {
	PodName string `json:"podName"`
	PodIP   string `json:"podIP"`
	IsReady bool   `json:"isReady"`
}

// ExposedPort represents a discovered port from Pod or Service
type ExposedPort struct {
	Port          int32  `json:"port"`
	Protocol      string `json:"protocol"`                // "TCP" or "UDP"
	Name          string `json:"name,omitempty"`          // e.g., "http", "grpc"
	ContainerName string `json:"containerName,omitempty"` // For Pods (display only)
	TargetPort    int32  `json:"targetPort,omitempty"`    // For Services (port on pod)
}

// ServiceEndpoint represents one Pod selected by a Service.
type ServiceEndpoint struct {
	PodName  string  `json:"podName"`
	PodIP    string  `json:"podIP"`
	IsReady  bool    `json:"isReady"`
	NodeName string  `json:"nodeName,omitempty"`
	Ports    []int32 `json:"ports"`
}

// ResolvedServiceEndpoints contains Service endpoints and routing metadata.
type ResolvedServiceEndpoints struct {
	Endpoints   []ServiceEndpoint `json:"endpoints"`
	ServiceType string            `json:"serviceType"`
	ClusterIP   string            `json:"clusterIP,omitempty"`
	ExternalIP  string            `json:"externalIP,omitempty"`
}

// LocalPortForwardResult contains result of CreateLocalPortForward
type LocalPortForwardResult struct {
	SessionId string `json:"sessionId"`
	LocalPort int32  `json:"localPort"`
	Status    string `json:"status"` // "ACTIVE" or "ERROR"
	Message   string `json:"message,omitempty"`
}

// PortForwardSessionInfo represents session info from Scout.
// Health status from Scout API: "healthy", "unhealthy", "degraded", "unknown".
// Desktop's Scout runs embedded sessions only (its own listener), so the
// session carries no mode.
type PortForwardSessionInfo struct {
	SessionId       string    `json:"sessionId"`
	ClusterName     string    `json:"clusterName"`
	Namespace       string    `json:"namespace"`
	TargetType      string    `json:"targetType"` // "pod" or "service"
	TargetName      string    `json:"targetName"`
	LocalPort       int32     `json:"localPort"`
	PodPort         int32     `json:"podPort"`
	CreatedAt       time.Time `json:"createdAt"`
	HealthStatus    string    `json:"healthStatus"` // Scout status: healthy/unhealthy/degraded/unknown
	LastHealthCheck time.Time `json:"lastHealthCheck,omitempty"`
	LastHealthy     time.Time `json:"lastHealthy,omitempty"`
	HealthError     string    `json:"healthError,omitempty"`
}

// PortForwardSessionHealth combines Scout health + local port check
type PortForwardSessionHealth struct {
	SessionInfo        PortForwardSessionInfo `json:"sessionInfo"`
	LocalPortReachable bool                   `json:"localPortReachable"`
}

// CloseSessionResult contains result of CloseSession
type CloseSessionResult struct {
	Success bool   `json:"success"`
	Message string `json:"message,omitempty"`
}

// ============================================================
// CanPortForward
// ============================================================

// CanPortForward checks if port-forward is possible for the target.
// Returns canForward=false with reason if PF not possible.
// For Services, also returns list of available pods.
func (b *ScoutBackend) CanPortForward(
	clusterId, namespace, targetType, targetName string,
) (*CanPortForwardResult, error) {
	ctx := b.serverCtx

	req := &scoutv1.CanPortForwardRequest{
		ClusterName: clusterId,
		Namespace:   namespace,
	}

	// Set target based on type
	if targetType == "pod" {
		req.Target = &scoutv1.CanPortForwardRequest_PodName{PodName: targetName}
	} else {
		req.Target = &scoutv1.CanPortForwardRequest_ServiceName{ServiceName: targetName}
	}

	resp, err := b.sessionClient.CanPortForward(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("CanPortForward failed: %w", err)
	}

	// Convert available pods
	var pods []PodEndpoint
	for _, p := range resp.AvailablePods {
		pods = append(pods, PodEndpoint{
			PodName: p.PodName,
			PodIP:   p.PodIp,
			IsReady: p.IsReady,
		})
	}
	// Ensure AvailablePods is never nil (JSON null vs [] distinction)
	if pods == nil {
		pods = []PodEndpoint{}
	}

	return &CanPortForwardResult{
		CanForward:    resp.CanForward,
		Reason:        resp.Reason,
		AvailablePods: pods,
	}, nil
}

// ============================================================
// GetExposedPorts
// ============================================================

// GetExposedPorts returns list of exposed ports for target.
// For Pods: returns container ports with containerName.
// For Services: returns service ports with targetPort.
func (b *ScoutBackend) GetExposedPorts(
	clusterId, namespace, targetType, targetName string,
) ([]ExposedPort, error) {
	ctx := b.serverCtx

	req := &scoutv1.ListExposedPortsRequest{
		ClusterName: clusterId,
		Namespace:   namespace,
	}

	if targetType == "pod" {
		req.Target = &scoutv1.ListExposedPortsRequest_PodName{PodName: targetName}
	} else {
		req.Target = &scoutv1.ListExposedPortsRequest_ServiceName{ServiceName: targetName}
	}

	resp, err := b.sessionClient.ListExposedPorts(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("ListExposedPorts failed: %w", err)
	}

	var ports []ExposedPort
	for _, p := range resp.Ports {
		ports = append(ports, ExposedPort{
			Port:          p.Port,
			Protocol:      p.Protocol,
			Name:          p.Name,
			ContainerName: p.ContainerName,
			TargetPort:    p.TargetPort,
		})
	}
	// Ensure non-nil return (JSON null vs [] distinction)
	if ports == nil {
		ports = []ExposedPort{}
	}

	return ports, nil
}

// ResolveServiceEndpoints returns the Pods currently backing a Service.
func (b *ScoutBackend) ResolveServiceEndpoints(
	clusterId, namespace, serviceName string,
) (*ResolvedServiceEndpoints, error) {
	resp, err := b.sessionClient.ResolveServiceEndpoints(b.serverCtx, &scoutv1.ResolveServiceEndpointsRequest{
		ClusterName: clusterId,
		Namespace:   namespace,
		ServiceName: serviceName,
	})
	if err != nil {
		return nil, fmt.Errorf("ResolveServiceEndpoints failed: %w", err)
	}
	endpoints := make([]ServiceEndpoint, 0, len(resp.Endpoints))
	for _, endpoint := range resp.Endpoints {
		endpoints = append(endpoints, ServiceEndpoint{
			PodName: endpoint.PodName, PodIP: endpoint.PodIp, IsReady: endpoint.IsReady,
			NodeName: endpoint.NodeName, Ports: endpoint.Ports,
		})
	}
	return &ResolvedServiceEndpoints{
		Endpoints: endpoints, ServiceType: resp.ServiceType,
		ClusterIP: resp.ClusterIp, ExternalIP: resp.ExternalIp,
	}, nil
}

// ============================================================
// CheckLocalPortAvailable
// ============================================================

// CheckLocalPortAvailable checks if local port is available.
// Returns true if port is free, false if in use.
// Used for real-time validation in UI (debounce 300ms on frontend).
func (b *ScoutBackend) CheckLocalPortAvailable(port int) (bool, error) {
	listener, err := net.Listen("tcp", fmt.Sprintf("localhost:%d", port))
	if err != nil {
		return false, nil // Port in use, not an error
	}
	_ = listener.Close() // only a probe: the port was free
	return true, nil
}

// ============================================================
// CreateLocalPortForward
// ============================================================

// CreateLocalPortForward creates port-forward session in EMBEDDED mode.
// Scout opens TCP listener locally and returns assigned port.
// Protocol not specified = AUTO (WebSocket v2 → SPDY v1 negotiation, KEP-4006).
func (b *ScoutBackend) CreateLocalPortForward(
	clusterId, namespace, targetType, targetName string,
	targetPort, localPort int,
) (*LocalPortForwardResult, error) {
	ctx := b.serverCtx

	req := b.buildPortForwardRequest(clusterId, namespace, targetType, targetName,
		targetPort, localPort, scoutv1.PortForwardMode_EMBEDDED)

	resp, err := b.sessionClient.CreatePortForward(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("CreatePortForward failed: %w", err)
	}

	local := resp.GetLocal()
	if local == nil {
		return nil, fmt.Errorf("expected local session, got remote (mode detection issue)")
	}

	return &LocalPortForwardResult{
		SessionId: resp.SessionId,
		LocalPort: local.LocalPort,
		Status:    local.Status,
		Message:   local.Message,
	}, nil
}

// buildPortForwardRequest creates protobuf request for Pod or Service.
// For Services: uses FIRST_AVAILABLE strategy (hardcoded).
func (b *ScoutBackend) buildPortForwardRequest(
	clusterId, namespace, targetType, targetName string,
	port, localPort int,
	mode scoutv1.PortForwardMode,
) *scoutv1.PortForwardRequest {
	req := &scoutv1.PortForwardRequest{
		ClusterName: clusterId,
		Namespace:   namespace,
		Port:        int32(port),
		LocalPort:   int32(localPort),
		ForceMode:   mode,
		// Protocol: AUTO (default) - WebSocket v2 → SPDY v1 negotiation
	}

	if targetType == "pod" {
		req.Target = &scoutv1.PortForwardRequest_PodName{
			PodName: targetName,
		}
	} else {
		// Service: Scout resolves to Pod via endpoints
		req.Target = &scoutv1.PortForwardRequest_Service{
			Service: &scoutv1.ServiceTarget{
				ServiceName: targetName,
				Strategy:    scoutv1.ServiceTarget_FIRST_AVAILABLE,
			},
		}
	}
	return req
}

// ============================================================
// ListActiveSessions
// ============================================================

// ListActiveSessions returns list of active port-forward sessions.
// Filters by cluster, all namespaces (namespace="" = all).
func (b *ScoutBackend) ListActiveSessions(clusterId string) ([]PortForwardSessionInfo, error) {
	ctx := b.serverCtx

	resp, err := b.sessionClient.ListPortForwardSessions(ctx, &scoutv1.ListPortForwardSessionsRequest{
		ClusterName: clusterId,
		Namespace:   "", // All namespaces
	})
	if err != nil {
		return nil, fmt.Errorf("ListPortForwardSessions failed: %w", err)
	}

	var sessions []PortForwardSessionInfo
	for _, s := range resp.Sessions {
		info := PortForwardSessionInfo{
			SessionId:    s.SessionId,
			ClusterName:  s.ClusterName,
			Namespace:    s.Namespace,
			TargetType:   s.TargetType,
			TargetName:   s.TargetName,
			LocalPort:    s.LocalPort,
			PodPort:      s.PodPort,
			HealthStatus: s.HealthStatus,
			HealthError:  s.HealthError,
		}
		// Safe timestamp conversion (nil check)
		if s.CreatedAt != nil {
			info.CreatedAt = s.CreatedAt.AsTime()
		}
		if s.LastHealthCheck != nil {
			info.LastHealthCheck = s.LastHealthCheck.AsTime()
		}
		if s.LastHealthy != nil {
			info.LastHealthy = s.LastHealthy.AsTime()
		}
		sessions = append(sessions, info)
	}

	return sessions, nil
}

// ============================================================
// ClosePortForwardSession
// ============================================================

// ClosePortForwardSession closes a port-forward session.
// Returns success=false if session not found.
func (b *ScoutBackend) ClosePortForwardSession(sessionId string) (*CloseSessionResult, error) {
	ctx := b.serverCtx

	resp, err := b.sessionClient.CloseSession(ctx, &scoutv1.CloseSessionRequest{
		SessionId: sessionId,
	})
	if err != nil {
		return nil, fmt.Errorf("CloseSession failed: %w", err)
	}

	return &CloseSessionResult{
		Success: resp.Success,
		Message: resp.Message,
	}, nil
}

// ============================================================
// ListAllActiveSessions - All clusters variant
// ============================================================

// ListAllActiveSessions returns list of active port-forward sessions from ALL clusters.
// Calls Scout API with empty cluster_name filter.
func (b *ScoutBackend) ListAllActiveSessions() ([]PortForwardSessionInfo, error) {
	return b.ListActiveSessions("") // Empty string = all clusters
}

// ListAllActiveSessionsWithHealth returns sessions from ALL clusters with health check.
func (b *ScoutBackend) ListAllActiveSessionsWithHealth() ([]PortForwardSessionHealth, error) {
	return b.listActiveSessionsWithHealthInternal("")
}

// ============================================================
// ListActiveSessionsWithHealth
// ============================================================

// ListActiveSessionsWithHealth returns sessions with two-level health check:
// 1. Scout API health_status (gRPC stream, Pod reachable)
// 2. Local port reachable (net.DialTimeout)
func (b *ScoutBackend) ListActiveSessionsWithHealth(clusterId string) ([]PortForwardSessionHealth, error) {
	return b.listActiveSessionsWithHealthInternal(clusterId)
}

// listActiveSessionsWithHealthInternal - shared implementation
func (b *ScoutBackend) listActiveSessionsWithHealthInternal(clusterId string) ([]PortForwardSessionHealth, error) {
	// 1. Get sessions from Scout API
	sessions, err := b.ListActiveSessions(clusterId)
	if err != nil {
		return nil, err
	}

	// 2. Check local ports in parallel (non-blocking)
	results := make([]PortForwardSessionHealth, len(sessions))
	var wg sync.WaitGroup

	for i, session := range sessions {
		wg.Add(1)
		go func(idx int, s PortForwardSessionInfo) {
			defer wg.Done()
			results[idx] = PortForwardSessionHealth{
				SessionInfo:        s,
				LocalPortReachable: b.checkLocalPort(s.LocalPort),
			}
		}(i, session)
	}

	wg.Wait()
	return results, nil
}

// checkLocalPort checks if port responds (non-blocking, 2s timeout)
func (b *ScoutBackend) checkLocalPort(port int32) bool {
	conn, err := net.DialTimeout("tcp",
		fmt.Sprintf("localhost:%d", port),
		2*time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close() // only a probe: something is listening
	return true
}
