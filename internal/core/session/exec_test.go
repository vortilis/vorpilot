package session

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// TestNewExecSession_ValidConfig checks session creation with a valid config
func TestNewExecSession_ValidConfig(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	cfg := &ExecConfig{
		ClusterName:       "test-cluster",
		Namespace:         "default",
		PodName:           "test-pod",
		Container:         "nginx",
		Command:           []string{"/bin/sh"},
		TTY:               true,
		InitialSize:       &remotecommand.TerminalSize{Width: 80, Height: 24},
		Clientset:         fakeClient,
		RestConfig:        restConfig,
		Context:           ctx,
		SkipExecutorSetup: true, // Skip SPDY setup for unit tests
	}

	session, err := NewExecSession(ctx, cfg)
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

	if session.PodName() != "test-pod" {
		t.Errorf("Expected pod name 'test-pod', got: %s", session.PodName())
	}

	if session.Container() != "nginx" {
		t.Errorf("Expected container 'nginx', got: %s", session.Container())
	}

	if session.Type() != SessionTypeExec {
		t.Errorf("Expected session type 'exec', got: %s", session.Type())
	}

	if session.IsActive() {
		t.Error("Expected session to be inactive initially")
	}

	if session.OutputChan() == nil {
		t.Error("Expected output channel to be initialized")
	}
}

// TestNewExecSession_MissingRequired checks validation of required fields
func TestNewExecSession_MissingRequired(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	tests := []struct {
		name        string
		cfg         *ExecConfig
		expectedErr string
	}{
		{
			name:        "nil config",
			cfg:         nil,
			expectedErr: "config cannot be nil",
		},
		{
			name: "missing cluster name",
			cfg: &ExecConfig{
				Namespace:         "default",
				PodName:           "test-pod",
				Command:           []string{"/bin/sh"},
				Clientset:         fakeClient,
				RestConfig:        restConfig,
				SkipExecutorSetup: true,
			},
			expectedErr: "cluster name is required",
		},
		{
			name: "missing namespace",
			cfg: &ExecConfig{
				ClusterName:       "test-cluster",
				PodName:           "test-pod",
				Command:           []string{"/bin/sh"},
				Clientset:         fakeClient,
				RestConfig:        restConfig,
				SkipExecutorSetup: true,
			},
			expectedErr: "namespace is required",
		},
		{
			name: "missing pod name",
			cfg: &ExecConfig{
				ClusterName:       "test-cluster",
				Namespace:         "default",
				Command:           []string{"/bin/sh"},
				Clientset:         fakeClient,
				RestConfig:        restConfig,
				SkipExecutorSetup: true,
			},
			expectedErr: "pod name is required",
		},
		{
			name: "missing command",
			cfg: &ExecConfig{
				ClusterName:       "test-cluster",
				Namespace:         "default",
				PodName:           "test-pod",
				Clientset:         fakeClient,
				RestConfig:        restConfig,
				SkipExecutorSetup: true,
			},
			expectedErr: "command is required",
		},
		{
			name: "empty command",
			cfg: &ExecConfig{
				ClusterName:       "test-cluster",
				Namespace:         "default",
				PodName:           "test-pod",
				Command:           []string{},
				Clientset:         fakeClient,
				RestConfig:        restConfig,
				SkipExecutorSetup: true,
			},
			expectedErr: "command is required",
		},
		{
			name: "missing clientset",
			cfg: &ExecConfig{
				ClusterName:       "test-cluster",
				Namespace:         "default",
				PodName:           "test-pod",
				Command:           []string{"/bin/sh"},
				RestConfig:        restConfig,
				SkipExecutorSetup: true,
			},
			expectedErr: "clientset is required",
		},
		{
			name: "missing rest config",
			cfg: &ExecConfig{
				ClusterName: "test-cluster",
				Namespace:   "default",
				PodName:     "test-pod",
				Command:     []string{"/bin/sh"},
				Clientset:   fakeClient,
			},
			expectedErr: "rest config is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			session, err := NewExecSession(ctx, tt.cfg)
			if err == nil {
				t.Errorf("Expected error, got nil")
			}
			if session != nil {
				t.Errorf("Expected session to be nil, got: %v", session)
			}
			if err != nil && err.Error() != tt.expectedErr {
				t.Errorf("Expected error '%s', got: '%s'", tt.expectedErr, err.Error())
			}
		})
	}
}

// TestExecSession_IDGeneration checks generation of unique IDs
func TestExecSession_IDGeneration(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	cfg := &ExecConfig{
		ClusterName:       "test-cluster",
		Namespace:         "default",
		PodName:           "test-pod",
		Command:           []string{"/bin/sh"},
		Clientset:         fakeClient,
		RestConfig:        restConfig,
		SkipExecutorSetup: true,
	}

	session1, err1 := NewExecSession(ctx, cfg)
	if err1 != nil {
		t.Fatalf("Failed to create first session: %v", err1)
	}

	session2, err2 := NewExecSession(ctx, cfg)
	if err2 != nil {
		t.Fatalf("Failed to create second session: %v", err2)
	}

	if session1.ID() == session2.ID() {
		t.Errorf("Expected different session IDs, got same: %s", session1.ID())
	}

	// Whoever knows when a session was opened must not be able to guess its ID.
	for _, id := range []string{session1.ID(), session2.ID()} {
		random, err := uuid.Parse(strings.TrimPrefix(id, "exec-"))
		if err != nil || !strings.HasPrefix(id, "exec-") || random.Version() != 4 {
			t.Errorf("ID = %q, want exec-<random UUID> (%v)", id, err)
		}
	}
}

// TestExecSession_CreatedAt checks the creation timestamp is set
func TestExecSession_CreatedAt(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	beforeCreate := time.Now()

	cfg := &ExecConfig{
		ClusterName:       "test-cluster",
		Namespace:         "default",
		PodName:           "test-pod",
		Command:           []string{"/bin/sh"},
		Clientset:         fakeClient,
		RestConfig:        restConfig,
		SkipExecutorSetup: true,
	}

	session, err := NewExecSession(ctx, cfg)
	if err != nil {
		t.Fatalf("Failed to create session: %v", err)
	}

	afterCreate := time.Now()

	createdAt := session.CreatedAt()
	if createdAt.Before(beforeCreate) || createdAt.After(afterCreate) {
		t.Errorf("CreatedAt timestamp %v is outside expected range [%v, %v]",
			createdAt, beforeCreate, afterCreate)
	}
}

// TestExecSession_TTYMode checks TTY mode setup
func TestExecSession_TTYMode(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	tests := []struct {
		name        string
		tty         bool
		initialSize *remotecommand.TerminalSize
	}{
		{
			name:        "TTY enabled with initial size",
			tty:         true,
			initialSize: &remotecommand.TerminalSize{Width: 80, Height: 24},
		},
		{
			name:        "TTY enabled without initial size",
			tty:         true,
			initialSize: nil,
		},
		{
			name:        "TTY disabled",
			tty:         false,
			initialSize: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &ExecConfig{
				ClusterName:       "test-cluster",
				Namespace:         "default",
				PodName:           "test-pod",
				Command:           []string{"/bin/sh"},
				TTY:               tt.tty,
				InitialSize:       tt.initialSize,
				Clientset:         fakeClient,
				RestConfig:        restConfig,
				SkipExecutorSetup: true,
			}

			session, err := NewExecSession(ctx, cfg)
			if err != nil {
				t.Fatalf("Failed to create session: %v", err)
			}

			if tt.tty {
				if session.termSizeQueue == nil {
					t.Error("Expected termSizeQueue to be initialized for TTY mode")
				}
			} else {
				if session.termSizeQueue != nil {
					t.Error("Expected termSizeQueue to be nil for non-TTY mode")
				}
			}
		})
	}
}

// TestExecSession_Stop checks idempotent cleanup
func TestExecSession_Stop(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	cfg := &ExecConfig{
		ClusterName:       "test-cluster",
		Namespace:         "default",
		PodName:           "test-pod",
		Command:           []string{"/bin/sh"},
		Clientset:         fakeClient,
		RestConfig:        restConfig,
		SkipExecutorSetup: true,
	}

	session, err := NewExecSession(ctx, cfg)
	if err != nil {
		t.Fatalf("Failed to create session: %v", err)
	}

	// First stop
	err1 := session.Stop()
	if err1 != nil {
		t.Errorf("First Stop() should not return error, got: %v", err1)
	}

	if session.IsActive() {
		t.Error("Session should be inactive after Stop()")
	}

	// Second stop (should be idempotent)
	err2 := session.Stop()
	if err2 != nil {
		t.Errorf("Second Stop() should not return error, got: %v", err2)
	}
}

// TestTerminalSizeQueue_Resize checks the resize queue
func TestTerminalSizeQueue_Resize(t *testing.T) {
	initialSize := &remotecommand.TerminalSize{Width: 80, Height: 24}
	tsq := newTerminalSizeQueue(initialSize)

	// Check initial size
	size1 := tsq.Next()
	if size1 == nil {
		t.Fatal("Expected initial size, got nil")
	}
	if size1.Width != 80 || size1.Height != 24 {
		t.Errorf("Expected size 80x24, got %dx%d", size1.Width, size1.Height)
	}

	// Add new size
	tsq.resize(30, 100)

	size2 := tsq.Next()
	if size2 == nil {
		t.Fatal("Expected resized size, got nil")
	}
	if size2.Width != 100 || size2.Height != 30 {
		t.Errorf("Expected size 100x30, got %dx%d", size2.Width, size2.Height)
	}

	// Close queue
	tsq.close()

	// Next should return nil after close
	size3 := tsq.Next()
	if size3 != nil {
		t.Errorf("Expected nil after close, got: %v", size3)
	}
}

// TestTerminalSizeQueue_NoInitialSize checks creation without an initial size
func TestTerminalSizeQueue_NoInitialSize(t *testing.T) {
	tsq := newTerminalSizeQueue(nil)

	// Add size
	go func() {
		time.Sleep(10 * time.Millisecond)
		tsq.resize(24, 80)
	}()

	// Next should block until resize is called
	size := tsq.Next()
	if size == nil {
		t.Fatal("Expected size, got nil")
	}
	if size.Width != 80 || size.Height != 24 {
		t.Errorf("Expected size 80x24, got %dx%d", size.Width, size.Height)
	}
}

// TestNewExecSession_ProtocolModes checks the protocol mode is set
func TestNewExecSession_ProtocolModes(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	tests := []struct {
		name             string
		protocol         scoutv1.SessionProtocol
		expectedProtocol scoutv1.SessionProtocol
	}{
		{
			name:             "AUTO mode (default)",
			protocol:         scoutv1.SessionProtocol_PROTOCOL_AUTO,
			expectedProtocol: scoutv1.SessionProtocol_PROTOCOL_AUTO,
		},
		{
			name:             "WEBSOCKET mode",
			protocol:         scoutv1.SessionProtocol_PROTOCOL_WEBSOCKET,
			expectedProtocol: scoutv1.SessionProtocol_PROTOCOL_WEBSOCKET,
		},
		{
			name:             "SPDY mode",
			protocol:         scoutv1.SessionProtocol_PROTOCOL_SPDY,
			expectedProtocol: scoutv1.SessionProtocol_PROTOCOL_SPDY,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &ExecConfig{
				ClusterName:       "test-cluster",
				Namespace:         "default",
				PodName:           "test-pod",
				Command:           []string{"/bin/sh"},
				Protocol:          tt.protocol,
				Clientset:         fakeClient,
				RestConfig:        restConfig,
				SkipExecutorSetup: true, // Skip executor for unit tests
			}

			session, err := NewExecSession(ctx, cfg)
			if err != nil {
				t.Fatalf("Failed to create session: %v", err)
			}

			if session.protocol != tt.expectedProtocol {
				t.Errorf("Expected protocol %v, got %v", tt.expectedProtocol, session.protocol)
			}
		})
	}
}

// TestNewExecSession_DefaultProtocol checks the default protocol value
func TestNewExecSession_DefaultProtocol(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewSimpleClientset()
	restConfig := &rest.Config{Host: "https://localhost:6443"}

	cfg := &ExecConfig{
		ClusterName: "test-cluster",
		Namespace:   "default",
		PodName:     "test-pod",
		Command:     []string{"/bin/sh"},
		// Protocol not set (should default to AUTO = 0)
		Clientset:         fakeClient,
		RestConfig:        restConfig,
		SkipExecutorSetup: true,
	}

	session, err := NewExecSession(ctx, cfg)
	if err != nil {
		t.Fatalf("Failed to create session: %v", err)
	}

	// Protocol should default to PROTOCOL_AUTO
	if session.protocol != scoutv1.SessionProtocol_PROTOCOL_AUTO {
		t.Errorf("Expected default protocol AUTO, got %v", session.protocol)
	}
}
