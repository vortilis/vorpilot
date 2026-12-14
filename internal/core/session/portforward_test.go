// portforward_test.go — port-forward session construction and validation, and
// the access each connection dials with: a resolved current config where the
// session has a resolver, in the remote and in the embedded mode.
package session

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"net/url"
	"testing"

	"go.uber.org/goleak"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	"k8s.io/streaming/pkg/httpstream"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestRemotePortForwardResolvesAccessForEachConnection(t *testing.T) {
	currentHost := "https://revision-1.test"
	resolves := 0
	var dialed []string
	pfs := &PortForwardSession{
		mode: ModeRemote, namespace: "default", resolvedPodName: "web",
		restConfig: &rest.Config{Host: "https://stale.test"},
		resolveRestConfig: func(context.Context) (*rest.Config, error) {
			resolves++
			return &rest.Config{Host: currentHost}, nil
		},
		remoteDialerOpener: func(cfg *rest.Config, target *url.URL) (httpstream.Dialer, error) {
			dialed = append(dialed, cfg.Host+target.Host)
			return nil, errors.New("stop before transport")
		},
	}
	for _, host := range []string{"https://revision-1.test", "https://revision-2.test"} {
		currentHost = host
		if _, err := pfs.openRemoteTunnel(context.Background(), uint64(resolves+1), 0); err == nil {
			t.Fatal("expected injected dialer error")
		}
	}
	if resolves != 2 || len(dialed) != 2 || dialed[0] != "https://revision-1.testrevision-1.test" || dialed[1] != "https://revision-2.testrevision-2.test" {
		t.Fatalf("fresh configs: resolves=%d dialed=%#v", resolves, dialed)
	}
	pfs.resolveRestConfig = func(context.Context) (*rest.Config, error) { return nil, errors.New("access unavailable") }
	if _, err := pfs.openRemoteTunnel(context.Background(), 3, 0); err == nil || len(dialed) != 2 {
		t.Fatalf("unavailable access must fail before dialing: err=%v dialed=%#v", err, dialed)
	}
}

// A Desktop session dials each local connection with its current access, as the
// remote path does: a direct cluster's client certificate renewed on disk reaches
// a session opened before the renewal. The held config points where nothing
// listens, so only the resolved one can connect.
func TestEmbeddedPortForwardDialsWithCurrentAccess(t *testing.T) {
	baseline := goleak.IgnoreCurrent()
	defer goleak.VerifyNone(t, baseline)

	spdyProtocol := scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY
	server := httptest.NewServer(productionPortForwardHandler(t, spdyProtocol, func(stream httpstream.Stream) {
		_, _ = io.Copy(io.Discard, stream)
	}, nil))
	defer server.Close()
	pfs := productionPortForwardSession(t, "http://127.0.0.1:1", spdyProtocol)
	resolves := 0
	pfs.resolveRestConfig = func(context.Context) (*rest.Config, error) {
		resolves++
		return &rest.Config{Host: server.URL}, nil
	}

	for connection := 1; connection <= 2; connection++ {
		conn, _, err := pfs.dialEmbeddedConnection()
		if err != nil {
			t.Fatalf("connection %d did not dial with the resolved access: %v", connection, err)
		}
		_ = conn.Close()
	}
	if resolves != 2 {
		t.Fatalf("resolves = %d, want one per connection", resolves)
	}

	pfs.resolveRestConfig = func(context.Context) (*rest.Config, error) { return nil, errors.New("access unavailable") }
	if _, _, err := pfs.dialEmbeddedConnection(); err == nil {
		t.Fatal("unavailable access must fail the connection before dialing")
	}
}

// TestNewPortForwardSession_ValidConfig checks session creation with a valid config
func TestNewPortForwardSession_ValidConfig(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	cfg := &PortForwardConfig{
		ClusterName: "test-cluster",
		Namespace:   "default",
		PodName:     "test-pod",
		PodPort:     80,
		LocalPort:   8080,
		Mode:        ModeEmbedded,
		Clientset:   fakeClient,
		RestConfig:  restConfig,
		Context:     ctx,
	}

	session, err := NewPortForwardSession(ctx, cfg)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if session == nil {
		t.Fatal("Expected session to be created, got nil")
	}

	if session.ID() == "" {
		t.Error("Expected session ID to be non-empty")
	}

	if session.ClusterName() != "test-cluster" {
		t.Errorf("Expected cluster name 'test-cluster', got: %s", session.ClusterName())
	}

	if session.Namespace() != "default" {
		t.Errorf("Expected namespace 'default', got: %s", session.Namespace())
	}

	if session.TargetType() != "pod" {
		t.Errorf("Expected target type 'pod', got: %s", session.TargetType())
	}

	if session.TargetName() != "test-pod" {
		t.Errorf("Expected target name 'test-pod', got: %s", session.TargetName())
	}

	if session.Mode() != ModeEmbedded {
		t.Errorf("Expected mode 'embedded', got: %s", session.Mode())
	}

	if session.Type() != SessionTypePortForward {
		t.Errorf("Expected session type 'portforward', got: %s", session.Type())
	}

	if session.IsActive() {
		t.Error("Expected session to be inactive initially")
	}
}

// TestNewPortForwardSession_ServiceTarget checks session creation with a service target
func TestNewPortForwardSession_ServiceTarget(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	cfg := &PortForwardConfig{
		ClusterName:     "test-cluster",
		Namespace:       "default",
		ServiceName:     "test-service",
		ServicePort:     80,
		LocalPort:       8080,
		ServiceStrategy: ServiceStrategyFirstAvailable,
		Mode:            ModeEmbedded,
		Clientset:       fakeClient,
		RestConfig:      restConfig,
		Context:         ctx,
	}

	session, err := NewPortForwardSession(ctx, cfg)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if session.TargetType() != "service" {
		t.Errorf("Expected target type 'service', got: %s", session.TargetType())
	}

	if session.TargetName() != "test-service" {
		t.Errorf("Expected target name 'test-service', got: %s", session.TargetName())
	}
}

// TestNewPortForwardSession_InvalidConfig checks handling of an invalid config
func TestNewPortForwardSession_InvalidConfig(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name   string
		config *PortForwardConfig
		errMsg string
	}{
		{
			name:   "nil config",
			config: nil,
			errMsg: "config cannot be nil",
		},
		{
			name: "missing cluster name",
			config: &PortForwardConfig{
				Namespace:  "default",
				PodName:    "test-pod",
				PodPort:    80,
				Clientset:  fake.NewSimpleClientset(),
				RestConfig: &rest.Config{Host: "https://localhost:6443"},
			},
			errMsg: "cluster_name is required",
		},
		{
			name: "missing namespace",
			config: &PortForwardConfig{
				ClusterName: "test",
				PodName:     "test-pod",
				PodPort:     80,
				Clientset:   fake.NewSimpleClientset(),
				RestConfig:  &rest.Config{Host: "https://localhost:6443"},
			},
			errMsg: "namespace is required",
		},
		{
			name: "no pod or service specified",
			config: &PortForwardConfig{
				ClusterName: "test",
				Namespace:   "default",
				Clientset:   fake.NewSimpleClientset(),
				RestConfig:  &rest.Config{Host: "https://localhost:6443"},
			},
			errMsg: "either pod_name or service_name must be specified",
		},
		{
			name: "both pod and service specified",
			config: &PortForwardConfig{
				ClusterName: "test",
				Namespace:   "default",
				PodName:     "test-pod",
				ServiceName: "test-service",
				PodPort:     80,
				Clientset:   fake.NewSimpleClientset(),
				RestConfig:  &rest.Config{Host: "https://localhost:6443"},
			},
			errMsg: "cannot specify both pod_name and service_name",
		},
		{
			name: "missing clientset",
			config: &PortForwardConfig{
				ClusterName: "test",
				Namespace:   "default",
				PodName:     "test-pod",
				PodPort:     80,
				Mode:        ModeEmbedded,
				RestConfig:  &rest.Config{Host: "https://localhost:6443"},
			},
			errMsg: "clientset is required",
		},
		{
			name: "missing rest config",
			config: &PortForwardConfig{
				ClusterName: "test",
				Namespace:   "default",
				PodName:     "test-pod",
				PodPort:     80,
				Mode:        ModeEmbedded,
				Clientset:   fake.NewSimpleClientset(),
			},
			errMsg: "rest_config is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewPortForwardSession(ctx, tt.config)
			if err == nil {
				t.Error("Expected error, got nil")
				return
			}

			// Check if error message contains expected text
			if tt.errMsg != "" {
				errStr := err.Error()
				// Simple substring check
				found := false
				for i := 0; i <= len(errStr)-len(tt.errMsg); i++ {
					if errStr[i:i+len(tt.errMsg)] == tt.errMsg {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("Expected error containing '%s', got: %v", tt.errMsg, err)
				}
			}
		})
	}
}

// TestPortForwardSession_Stop checks the session shuts down cleanly
func TestPortForwardSession_Stop(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	cfg := &PortForwardConfig{
		ClusterName: "test-cluster",
		Namespace:   "default",
		PodName:     "test-pod",
		PodPort:     80,
		LocalPort:   8080,
		Mode:        ModeEmbedded,
		Clientset:   fakeClient,
		RestConfig:  restConfig,
		Context:     ctx,
	}

	session, err := NewPortForwardSession(ctx, cfg)
	if err != nil {
		t.Fatalf("Failed to create session: %v", err)
	}

	// Stop should succeed even if session not started
	err = session.Stop()
	if err != nil {
		t.Errorf("Expected Stop() to succeed, got error: %v", err)
	}

	// Session should not be active
	if session.IsActive() {
		t.Error("Expected session to be inactive after Stop()")
	}
}

// TestPortForwardSession_SessionID checks session IDs are unique
func TestPortForwardSession_SessionID(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	cfg := &PortForwardConfig{
		ClusterName: "test-cluster",
		Namespace:   "default",
		PodName:     "test-pod",
		PodPort:     80,
		LocalPort:   8080,
		Mode:        ModeEmbedded,
		Clientset:   fakeClient,
		RestConfig:  restConfig,
		Context:     ctx,
	}

	// Create multiple sessions
	sessions := make([]*PortForwardSession, 10)
	for i := 0; i < 10; i++ {
		session, err := NewPortForwardSession(ctx, cfg)
		if err != nil {
			t.Fatalf("Failed to create session %d: %v", i, err)
		}
		sessions[i] = session
	}

	// Check that all IDs are unique
	ids := make(map[string]bool)
	for i, session := range sessions {
		id := session.ID()
		if id == "" {
			t.Errorf("Session %d has empty ID", i)
		}
		if ids[id] {
			t.Errorf("Session %d has duplicate ID: %s", i, id)
		}
		ids[id] = true
	}
}

// ===================================================================
// Protocol Mode Tests (KEP-4006)
// ===================================================================

// TestGetProtocols checks the protocols returned for each mode
func TestGetProtocols(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	tests := []struct {
		name              string
		protocol          scoutv1.PortForwardProtocol
		expectedProtocols []string
	}{
		{
			name:     "AUTO mode returns WebSocket v2 and SPDY v1",
			protocol: scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_AUTO,
			expectedProtocols: []string{
				"v2.portforward.k8s.io",
				"portforward.k8s.io", // PortForwardProtocolV1Name
			},
		},
		{
			name:     "WEBSOCKET mode returns only v2",
			protocol: scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_WEBSOCKET,
			expectedProtocols: []string{
				"v2.portforward.k8s.io",
			},
		},
		{
			name:     "SPDY mode returns only v1",
			protocol: scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY,
			expectedProtocols: []string{
				"portforward.k8s.io",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &PortForwardConfig{
				ClusterName: "test-cluster",
				Namespace:   "default",
				PodName:     "test-pod",
				PodPort:     80,
				LocalPort:   8080,
				Mode:        ModeEmbedded,
				Protocol:    tt.protocol,
				Clientset:   fakeClient,
				RestConfig:  restConfig,
				Context:     ctx,
			}

			session, err := NewPortForwardSession(ctx, cfg)
			if err != nil {
				t.Fatalf("Failed to create session: %v", err)
			}

			protocols := session.getProtocols()

			// Check length
			if len(protocols) != len(tt.expectedProtocols) {
				t.Errorf("Expected %d protocols, got %d: %v",
					len(tt.expectedProtocols), len(protocols), protocols)
				return
			}

			// Check each protocol
			for i, expected := range tt.expectedProtocols {
				if protocols[i] != expected {
					t.Errorf("Protocol[%d]: expected %q, got %q",
						i, expected, protocols[i])
				}
			}
		})
	}
}

// TestNewPortForwardSession_ProtocolModes checks the protocol mode is set
func TestNewPortForwardSession_ProtocolModes(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	tests := []struct {
		name             string
		protocol         scoutv1.PortForwardProtocol
		expectedProtocol scoutv1.PortForwardProtocol
	}{
		{
			name:             "AUTO mode (default)",
			protocol:         scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_AUTO,
			expectedProtocol: scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_AUTO,
		},
		{
			name:             "WEBSOCKET mode",
			protocol:         scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_WEBSOCKET,
			expectedProtocol: scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_WEBSOCKET,
		},
		{
			name:             "SPDY mode",
			protocol:         scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY,
			expectedProtocol: scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &PortForwardConfig{
				ClusterName: "test-cluster",
				Namespace:   "default",
				PodName:     "test-pod",
				PodPort:     80,
				LocalPort:   8080,
				Mode:        ModeEmbedded,
				Protocol:    tt.protocol,
				Clientset:   fakeClient,
				RestConfig:  restConfig,
				Context:     ctx,
			}

			session, err := NewPortForwardSession(ctx, cfg)
			if err != nil {
				t.Fatalf("Failed to create session: %v", err)
			}

			if session.protocol != tt.expectedProtocol {
				t.Errorf("Expected protocol %v, got %v",
					tt.expectedProtocol, session.protocol)
			}
		})
	}
}

// TestNewPortForwardSession_DefaultProtocol checks the default protocol value
func TestNewPortForwardSession_DefaultProtocol(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	cfg := &PortForwardConfig{
		ClusterName: "test-cluster",
		Namespace:   "default",
		PodName:     "test-pod",
		PodPort:     80,
		LocalPort:   8080,
		Mode:        ModeEmbedded,
		// Protocol not set (should default to AUTO = 0)
		Clientset:  fakeClient,
		RestConfig: restConfig,
		Context:    ctx,
	}

	session, err := NewPortForwardSession(ctx, cfg)
	if err != nil {
		t.Fatalf("Failed to create session: %v", err)
	}

	// Protocol should default to PORTFORWARD_PROTOCOL_AUTO
	if session.protocol != scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_AUTO {
		t.Errorf("Expected default protocol AUTO, got %v", session.protocol)
	}
}
