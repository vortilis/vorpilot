// grpc_test.go covers the gRPC server's construction: service registration
// (mandatory and optional) and the bufconn / TCP start paths.
package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/service"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Two optional services of this test only, the way an extension brings its own.
type optionalSurfaceServer interface{ optionalSurface() }
type otherSurfaceServer interface{ otherSurface() }

type optionalSurfaceTestService struct{}

func (*optionalSurfaceTestService) optionalSurface() {}

type otherSurfaceTestService struct{}

func (*otherSurfaceTestService) otherSurface() {}

var (
	optionalSurfaceDesc = grpc.ServiceDesc{
		ServiceName: "test.v1.OptionalSurface",
		HandlerType: (*optionalSurfaceServer)(nil),
		Methods:     []grpc.MethodDesc{{MethodName: "First"}, {MethodName: "Second"}},
	}
	otherSurfaceDesc = grpc.ServiceDesc{
		ServiceName: "test.v1.OtherSurface",
		HandlerType: (*otherSurfaceServer)(nil),
	}
)

func newBareGRPCServer(t *testing.T) *GRPCServer {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	return NewGRPCServer(
		cfg, testServerLogger(t),
		nil, nil, nil, nil, nil, nil, nil, nil, nil,
		nil, nil, nil, ExtensionInterceptors{},
	)
}

// TestRegisterService_OptionalBeforeStart: an optional service is absent
// unless registered; registration works before Start only, once, and never
// with a nil description or implementation or one of another service —
// grpc-go would exit the process instead.
func TestRegisterService_OptionalBeforeStart(t *testing.T) {
	desc := &optionalSurfaceDesc
	grpcServer := newBareGRPCServer(t)
	if _, ok := grpcServer.server.GetServiceInfo()[desc.ServiceName]; ok {
		t.Fatal("an optional service registered without being asked for")
	}
	var typedNil *optionalSurfaceTestService
	for name, tc := range map[string]struct {
		register func() error
		wantErr  string
	}{
		"nil description": {func() error { return grpcServer.RegisterService(nil, &optionalSurfaceTestService{}) }, "description"},
		"no handler type": {func() error {
			return grpcServer.RegisterService(&grpc.ServiceDesc{ServiceName: "x.Y"}, &optionalSurfaceTestService{})
		}, "malformed"},
		"nil implementation": {func() error { return grpcServer.RegisterService(desc, nil) }, "nil"},
		"typed nil":          {func() error { return grpcServer.RegisterService(desc, typedNil) }, "nil"},
		"another service":    {func() error { return grpcServer.RegisterService(desc, &otherSurfaceTestService{}) }, "does not implement"},
	} {
		if err := tc.register(); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: err = %v, want one naming %q", name, err, tc.wantErr)
		}
	}
	if err := grpcServer.RegisterService(desc, &optionalSurfaceTestService{}); err != nil {
		t.Fatal(err)
	}
	info, ok := grpcServer.server.GetServiceInfo()[desc.ServiceName]
	if !ok || len(info.Methods) != 2 {
		t.Fatalf("optional service = %+v, registered = %v", info, ok)
	}
	if err := grpcServer.RegisterService(desc, &optionalSurfaceTestService{}); err == nil ||
		!strings.Contains(err.Error(), "already registered") {
		t.Fatalf("duplicate registration: err = %v", err)
	}
	if err := grpcServer.RegisterService(&otherSurfaceDesc, &otherSurfaceTestService{}); err != nil {
		t.Fatalf("a second, different service: %v", err)
	}

	started := newBareGRPCServer(t)
	listener := bufconn.Listen(1024 * 1024)
	defer func() { _ = listener.Close() }()
	started.SetBuffConnListener(listener)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- started.Start(ctx) }()
	deadline := time.Now().Add(2 * time.Second)
	for !started.isServing() {
		if time.Now().After(deadline) {
			t.Fatal("server did not start")
		}
		time.Sleep(time.Millisecond)
	}
	if err := started.RegisterService(desc, &optionalSurfaceTestService{}); err == nil ||
		!strings.Contains(err.Error(), "before the gRPC server starts") {
		t.Fatalf("registration after Start: err = %v", err)
	}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatalf("Start returned %v", err)
	}
}

func (s *GRPCServer) isServing() bool {
	s.registerMu.Lock()
	defer s.registerMu.Unlock()
	return s.serving
}

// TestSetBuffConnListener checks that the bufconn listener is set.
func TestSetBuffConnListener(t *testing.T) {
	// Create a minimal configuration
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Failed to load config: %v", err)
	}

	// Create the logger
	log, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "json",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	defer func() { _ = log.Close() }()

	// Create nil services (not needed for the test)
	var (
		clusterService       *service.ClusterService
		apiService           *service.ApiService
		watchService         *service.WatchService
		observabilityService *service.ObservabilityService
		sessionService       *service.SessionService
		actionService        *service.ActionService
		discoveryService     *service.DiscoveryService
		authService          *service.AuthService
		systemService        *service.SystemService
	)

	// Create the GRPCServer
	grpcServer := NewGRPCServer(
		cfg,
		log,
		clusterService,
		apiService,
		watchService,
		observabilityService,
		sessionService,
		actionService,
		discoveryService,
		authService,
		systemService,
		nil, // statsService
		nil, // metaService
		nil, // deploymentPolicy
		ExtensionInterceptors{},
	)

	// Check that bufListener is nil by default (TCP mode)
	if grpcServer.bufListener != nil {
		t.Error("Expected bufListener to be nil by default (TCP mode), got non-nil")
	}

	// Create the bufconn listener
	bufListener := bufconn.Listen(1024 * 1024) // 1MB buffer
	defer func() { _ = bufListener.Close() }()

	// Set the listener through SetBuffConnListener
	grpcServer.SetBuffConnListener(bufListener)

	// Check that the listener is set
	if grpcServer.bufListener == nil {
		t.Error("Expected bufListener to be set after SetBuffConnListener(), got nil")
	}

	// Check that it is the same listener (pointer equality)
	if grpcServer.bufListener != bufListener {
		t.Error("SetBuffConnListener() set different listener pointer")
	}
}

// TestStartWithBuffConn checks that the server starts in embedded mode.
func TestStartWithBuffConn(t *testing.T) {
	// Create the configuration
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Failed to load config: %v", err)
	}

	// Create the logger
	log, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "json",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	defer func() { _ = log.Close() }()

	// Create nil services (not needed for the test)
	var (
		clusterService       *service.ClusterService
		apiService           *service.ApiService
		watchService         *service.WatchService
		observabilityService *service.ObservabilityService
		sessionService       *service.SessionService
		actionService        *service.ActionService
		discoveryService     *service.DiscoveryService
		authService          *service.AuthService
		systemService        *service.SystemService
	)

	// Create the GRPCServer
	grpcServer := NewGRPCServer(
		cfg,
		log,
		clusterService,
		apiService,
		watchService,
		observabilityService,
		sessionService,
		actionService,
		discoveryService,
		authService,
		systemService,
		nil, // statsService
		nil, // metaService
		nil, // deploymentPolicy
		ExtensionInterceptors{},
	)

	// Create the bufconn listener
	bufListener := bufconn.Listen(1024 * 1024) // 1MB buffer
	defer func() { _ = bufListener.Close() }()

	// Set the listener
	grpcServer.SetBuffConnListener(bufListener)

	// Start the server in the background
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	errChan := make(chan error, 1)
	go func() {
		err := grpcServer.startWithBuffConn(ctx)
		errChan <- err
	}()

	// Wait a little so the server can start
	time.Sleep(100 * time.Millisecond)

	// Stop the server through cancel
	cancel()

	// Check that we got context.Canceled
	select {
	case err := <-errChan:
		if err != context.Canceled {
			t.Errorf("Expected context.Canceled error, got: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Error("startWithBuffConn() did not return within timeout")
	}
}

// TestStart_ModeDetection checks the automatic mode detection (TCP vs BuffConn).
func TestStart_ModeDetection(t *testing.T) {
	// Create the configuration
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Failed to load config: %v", err)
	}

	// Create the logger
	log, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "json",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	defer func() { _ = log.Close() }()

	// Create nil services
	var (
		clusterService       *service.ClusterService
		apiService           *service.ApiService
		watchService         *service.WatchService
		observabilityService *service.ObservabilityService
		sessionService       *service.SessionService
		actionService        *service.ActionService
		discoveryService     *service.DiscoveryService
		authService          *service.AuthService
		systemService        *service.SystemService
	)

	t.Run("BuffConn mode detection", func(t *testing.T) {
		// Create the GRPCServer
		grpcServer := NewGRPCServer(
			cfg,
			log,
			clusterService,
			apiService,
			watchService,
			observabilityService,
			sessionService,
			actionService,
			discoveryService,
			authService,
			systemService,
			nil, // statsService
			nil, // metaService
			nil, // deploymentPolicy
			ExtensionInterceptors{},
		)

		// Create and set the bufconn listener
		bufListener := bufconn.Listen(1024 * 1024)
		defer func() { _ = bufListener.Close() }()
		grpcServer.SetBuffConnListener(bufListener)

		// Run Start() - it must detect embedded mode automatically
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		errChan := make(chan error, 1)
		go func() {
			err := grpcServer.Start(ctx) // must call startWithBuffConn()
			errChan <- err
		}()

		// Wait a little
		time.Sleep(100 * time.Millisecond)

		// Stop
		cancel()

		// Check that we got context.Canceled (embedded mode works)
		select {
		case err := <-errChan:
			if err != context.Canceled {
				t.Errorf("Expected context.Canceled from embedded mode, got: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Error("Start() did not return within timeout")
		}
	})

	// NOTE: there is no TCP mode test - it needs a real listener on a port,
	// which complicates the tests (free ports are needed, it may clash with other tests)
}
