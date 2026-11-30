// grpc.go builds the public gRPC server of Scout: the interceptor chain,
// keepalive, the service registrations, and the TCP / bufconn serve loops.
// Optional services that the integration tests do not construct are added
// through RegisterService before Start, so NewGRPCServer's signature stays
// stable for its callers.
package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"reflect"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/test/bufconn"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/service"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// GRPCServer is the Scout gRPC server.
type GRPCServer struct {
	server             *grpc.Server
	config             *config.Config
	logger             *logpkg.Logger
	compressionManager *CompressionManager

	// Services
	clusterService       *service.ClusterService
	apiService           *service.ApiService
	watchService         *service.WatchService
	observabilityService *service.ObservabilityService
	sessionService       *service.SessionService
	actionService        *service.ActionService
	discoveryService     *service.DiscoveryService
	authService          *service.AuthService   // AuthService RBAC (2026-01-18)
	systemService        *service.SystemService // SystemService version info (CI verify)
	statsService         *service.StatsService  // StatsService kubelet stats (2026-03-05)
	metaService          *service.MetaService   // MetaService license diagnostics

	// BuffConn support for embedded mode (in-memory gRPC)
	// nil for the standard TCP mode
	bufListener *bufconn.Listener

	// registerMu orders optional registrations against Start: grpc-go exits
	// the process (logger.Fatalf) on a registration after Serve or on a
	// duplicate, so both are refused with an error instead.
	registerMu sync.Mutex
	serving    bool // guarded by registerMu
}

// RegisterService adds an optional service — one an extension brings — to
// the server: desc is its generated ServiceDesc, impl its implementation. Kept
// out of NewGRPCServer so its signature, which the integration tests call,
// does not change. grpc-go exits the process (logger.Fatalf) on a duplicate, a
// registration after Serve or an impl that does not implement desc's handler
// type, so all three — and a nil desc or impl — are refused with an error.
func (s *GRPCServer) RegisterService(desc *grpc.ServiceDesc, impl any) error {
	if desc == nil || desc.ServiceName == "" || desc.HandlerType == nil ||
		reflect.TypeOf(desc.HandlerType).Kind() != reflect.Pointer ||
		reflect.TypeOf(desc.HandlerType).Elem().Kind() != reflect.Interface {
		return errors.New("service description is missing or malformed")
	}
	if impl == nil || (reflect.ValueOf(impl).Kind() == reflect.Pointer && reflect.ValueOf(impl).IsNil()) {
		return fmt.Errorf("service %s: implementation is nil", desc.ServiceName)
	}
	if handler := reflect.TypeOf(desc.HandlerType).Elem(); !reflect.TypeOf(impl).Implements(handler) {
		return fmt.Errorf("service %s: %T does not implement %s", desc.ServiceName, impl, handler)
	}
	s.registerMu.Lock()
	defer s.registerMu.Unlock()
	if s.serving {
		return fmt.Errorf("service %s must be registered before the gRPC server starts", desc.ServiceName)
	}
	if _, registered := s.server.GetServiceInfo()[desc.ServiceName]; registered {
		return fmt.Errorf("service %s is already registered", desc.ServiceName)
	}
	s.server.RegisterService(desc, impl)
	return nil
}

// markServing closes the registration window right before Serve.
func (s *GRPCServer) markServing() {
	s.registerMu.Lock()
	s.serving = true
	s.registerMu.Unlock()
}

// NewGRPCServer creates a new gRPC server.
func NewGRPCServer(
	cfg *config.Config,
	log *logpkg.Logger,
	clusterService *service.ClusterService,
	apiService *service.ApiService,
	watchService *service.WatchService,
	observabilityService *service.ObservabilityService,
	sessionService *service.SessionService,
	actionService *service.ActionService,
	discoveryService *service.DiscoveryService,
	authService *service.AuthService, // AuthService RBAC (2026-01-18)
	systemService *service.SystemService, // SystemService version info (CI verify)
	statsService *service.StatsService, // StatsService kubelet stats (2026-03-05)
	metaService *service.MetaService, // MetaService license diagnostics
	deploymentPolicy DeploymentPolicy, // an extension's licence admission (nil = none, all pass through)
	extension ExtensionInterceptors, // an extension's own gates and authentication (empty = none)
) *GRPCServer {
	// Validate the compression configuration
	if err := ValidateCompressionConfig(&cfg.Server.Compression); err != nil {
		log.TypedWarnf(logpkg.LogTypeGRPC, "Invalid compression config: %v, disabling compression", err)
		cfg.Server.Compression.Enabled = false
	}

	// Create the compression manager
	compressionManager := NewCompressionManager(&cfg.Server.Compression, log)

	// Prepare the gRPC server options
	var serverOptions []grpc.ServerOption

	// The extension's links before the policy come first in the public chain,
	// then the policy, the extension's authentication and logging.
	serverOptions = append(serverOptions, publicInterceptorOptions(deploymentPolicy, extension, chainOptions{
		metrics:   cfg.Metrics.Port > 0,
		accessLog: cfg.Metrics.AccessLog && !cfg.Embedded,
	}, log)...)

	// Add the keepalive parameters (MaxConnectionAge is configurable)
	keepaliveParams := keepalive.ServerParameters{
		MaxConnectionIdle:     2 * time.Minute,                            // > heartbeat interval (30s)
		MaxConnectionAge:      cfg.Server.Keepalive.MaxConnectionAge,      // 0 = disabled (default)
		MaxConnectionAgeGrace: cfg.Server.Keepalive.MaxConnectionAgeGrace, // 30s default
		Time:                  30 * time.Second,                           // ping interval
		Timeout:               5 * time.Second,                            // pong timeout
	}

	// Log if MaxConnectionAge is enabled (non-zero) — safety net mode
	if cfg.Server.Keepalive.MaxConnectionAge > 0 {
		log.TypedInfof(logpkg.LogTypeGRPC,
			"MaxConnectionAge safety net enabled: %v (grace: %v)",
			cfg.Server.Keepalive.MaxConnectionAge,
			cfg.Server.Keepalive.MaxConnectionAgeGrace)
	}

	serverOptions = append(serverOptions,
		grpc.KeepaliveParams(keepaliveParams),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             10 * time.Second, // allow more frequent client pings
			PermitWithoutStream: true,             // allow keepalive without active RPCs
		}),
	)

	// Create the gRPC server with all options
	server := grpc.NewServer(serverOptions...)

	// Register the services
	pbv1.RegisterClusterServiceServer(server, clusterService)
	pbv1.RegisterApiServiceServer(server, apiService)
	pbv1.RegisterWatchServiceServer(server, watchService)
	pbv1.RegisterObservabilityServiceServer(server, observabilityService)
	pbv1.RegisterSessionServiceServer(server, sessionService)
	pbv1.RegisterActionServiceServer(server, actionService)
	pbv1.RegisterDiscoveryServiceServer(server, discoveryService)
	pbv1.RegisterAuthServiceServer(server, authService)     // AuthService RBAC (2026-01-18)
	pbv1.RegisterSystemServiceServer(server, systemService) // SystemService version (CI verify)
	pbv1.RegisterStatsServiceServer(server, statsService)   // StatsService kubelet stats (2026-03-05)
	pbv1.RegisterMetaServiceServer(server, metaService)     // MetaService license diagnostics
	// Services an extension or the licence brings are added later
	// (RegisterService, before Start).

	// Enable reflection for debugging
	reflection.Register(server)

	return &GRPCServer{
		server:               server,
		config:               cfg,
		logger:               log,
		compressionManager:   compressionManager,
		clusterService:       clusterService,
		apiService:           apiService,
		watchService:         watchService,
		observabilityService: observabilityService,
		sessionService:       sessionService,
		actionService:        actionService,
		discoveryService:     discoveryService,
		authService:          authService,   // AuthService RBAC (2026-01-18)
		systemService:        systemService, // SystemService version (CI verify)
		statsService:         statsService,  // StatsService kubelet stats (2026-03-05)
		metaService:          metaService,   // MetaService license diagnostics
	}
}

// Start starts the gRPC server.
func (s *GRPCServer) Start(ctx context.Context) error {
	// Check the operating mode: embedded (bufconn) vs TCP
	if s.bufListener != nil {
		// Embedded mode - use the in-memory bufconn listener
		return s.startWithBuffConn(ctx)
	}

	// TCP mode - standard network operation
	address := s.config.Server.Address()

	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("failed to listen on %s: %w", address, err)
	}

	// Log the compression information
	if s.compressionManager.IsEnabled() {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]interface{}{
			"address":             address,
			"compression_enabled": true,
			"compression_type":    s.compressionManager.GetType(),
			"compression_level":   s.compressionManager.GetLevel(),
		}).Info("Starting gRPC server with compression")
	} else {
		s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).WithField("address", address).Info("Starting gRPC server")
	}

	// Run the server in a separate goroutine
	s.markServing()
	errChan := make(chan error, 1)
	go func() {
		if err := s.server.Serve(listener); err != nil {
			errChan <- fmt.Errorf("gRPC server failed: %w", err)
		}
	}()

	// Wait for the context to end or an error
	select {
	case <-ctx.Done():
		s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).Info("Shutting down gRPC server")
		s.server.GracefulStop()
		return ctx.Err()
	case err := <-errChan:
		return err
	}
}

// Stop stops the gRPC server with graceful shutdown and a timeout.
// It first tries GracefulStop() (waits for active streams to finish);
// if that does not finish within 5 seconds, it forces Stop().
func (s *GRPCServer) Stop() {
	// Log the final compression statistics
	if s.compressionManager.IsEnabled() {
		stats := s.compressionManager.GetStats()
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]interface{}{
			"requests_count":     stats.RequestCount,
			"compressed_bytes":   stats.CompressedBytes,
			"uncompressed_bytes": stats.UncompressedBytes,
			"compression_ratio":  stats.CompressionRatio,
		}).Info("Final compression statistics")
	}

	s.logger.TypedInfo(logpkg.LogTypeGRPC, "Stopping gRPC server (graceful, 5s timeout)")

	// GracefulStop in a separate goroutine with a timeout
	done := make(chan struct{})
	go func() {
		s.server.GracefulStop()
		close(done)
	}()

	// Wait for graceful shutdown or the timeout
	select {
	case <-done:
		s.logger.TypedInfo(logpkg.LogTypeGRPC, "gRPC server stopped gracefully")
	case <-time.After(5 * time.Second):
		s.logger.TypedWarn(logpkg.LogTypeGRPC, "GracefulStop timeout, forcing Stop()")
		s.server.Stop()
	}
}

// SetBuffConnListener sets the bufconn listener for embedded mode.
// App.NewEmbedded() uses it to configure the server for in-memory mode.
//
// IMPORTANT: it must be called BEFORE Start(), otherwise the server starts in TCP mode.
//
// Parameters:
//   - listener: bufconn.Listener for in-memory gRPC communication
//
// Example:
//
//	bufListener := bufconn.Listen(cfg.BuffConn.BufferSize)
//	grpcServer.SetBuffConnListener(bufListener)
//	grpcServer.Start(ctx) // starts in embedded mode
func (s *GRPCServer) SetBuffConnListener(listener *bufconn.Listener) {
	s.bufListener = listener
	s.logger.TypedInfo(logpkg.LogTypeGRPC, "BuffConn listener set, will use embedded mode")
}

// startWithBuffConn starts the gRPC server in embedded mode (in-memory, bufconn).
// It is used instead of a TCP listener for applications where client and server share one process.
//
// Properties of embedded mode:
//   - No network operations (everything is in memory)
//   - No serialization over the network (only the bufconn internal buffer)
//   - Compression is NOT recommended (pure CPU overhead with no network benefit)
//
// It returns an error when the context ends or the server fails.
func (s *GRPCServer) startWithBuffConn(ctx context.Context) error {
	// Log the start in embedded mode
	s.logger.TypedInfo(logpkg.LogTypeGRPC, "Starting gRPC server in embedded mode (buffconn)")

	// Log compression if enabled (WARNING: not recommended for bufconn)
	if s.compressionManager.IsEnabled() {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]interface{}{
			"mode":                "embedded (buffconn)",
			"compression_enabled": true,
			"compression_type":    s.compressionManager.GetType(),
			"compression_level":   s.compressionManager.GetLevel(),
		}).Warn("Compression enabled in embedded mode - not recommended (pure CPU overhead)")
	}

	// Run the server in a separate goroutine
	s.markServing()
	errChan := make(chan error, 1)
	go func() {
		if err := s.server.Serve(s.bufListener); err != nil {
			errChan <- fmt.Errorf("gRPC server (buffconn) failed: %w", err)
		}
	}()

	// Wait for the context to end or an error
	select {
	case <-ctx.Done():
		s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).Info("Shutting down gRPC server (embedded mode)")
		s.server.GracefulStop()
		return ctx.Err()
	case err := <-errChan:
		return err
	}
}

// GetCompressionStats returns the compression statistics.
func (s *GRPCServer) GetCompressionStats() CompressionStats {
	return s.compressionManager.GetStats()
}

// IsCompressionEnabled returns true if compression is enabled.
func (s *GRPCServer) IsCompressionEnabled() bool {
	return s.compressionManager.IsEnabled()
}
