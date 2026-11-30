// Package app - app.go
//
// Scout application lifecycle: struct definition, constructors, and getters.
//
// The App aggregates all long-lived subsystems (pools, managers, servers, and
// an extension's runtime and licence) and orchestrates their startup/shutdown
// in lockstep.
//
// Related files (this package):
//   - app_init.go:     builder helpers extracted from NewWithConfig
//     (ClusterManager wiring, action handlers)
//   - app_pools.go:    InformerPool/AggregatorPool/PollerPool/SubscriptionManager
//     init + shutdownPools helper
//   - app_run.go:      Run, RunWithContext, runWithSignals
//   - app_shutdown.go: Shutdown orchestrator (subsystem stop ordering)
//   - extension.go:    the extension point: the OIDC
//     guard and whatever else an extension brings are wired in through it
//   - app_not_in_build.go: what the free core refuses to start without an
//     extension
//   - process_parts.go: the core's parts a process the extension builds itself
//     reuses (ClusterManager wiring); app_oidc.go
//     says where the guard is required
//   - builder.go:      NewEmbeddedWithOptions builder pattern for desktop apps
//   - printers.go:     default PrinterRegistry factory
package app

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/core/metricsstore"
	"vortilis.com/vorpilot/internal/core/operations"
	"vortilis.com/vorpilot/internal/core/printers"
	"vortilis.com/vorpilot/internal/core/session"
	"vortilis.com/vorpilot/internal/core/subscription"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/observability/debug"
	"vortilis.com/vorpilot/internal/observability/healthserver"
	observabilityMetrics "vortilis.com/vorpilot/internal/observability/metrics"
	"vortilis.com/vorpilot/internal/observability/metricsserver"
	"vortilis.com/vorpilot/internal/server"
	"vortilis.com/vorpilot/internal/service"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// App is the main Scout application.
type App struct {
	config                  *config.Config
	logger                  *logpkg.Logger
	server                  *server.GRPCServer
	debugServer             *debug.DebugServer
	metricsServer           *metricsserver.Server // /metrics on SCOUT_METRICS_PORT; nil when off
	healthServer            *healthserver.Server  // /readyz/<name> on SCOUT_HEALTH_PORT; nil when off
	metricsCollector        *observabilityMetrics.MetricsCollector
	clusterManager          *kubernetes.ClusterManager
	informerPool            *informer.InformerPool
	subscriptionManager     *subscription.SubscriptionManager
	aggregatorPool          *metrics.MetricsAggregatorPool
	namespaceAggregatorPool *metrics.NamespaceMetricsAggregatorPool // Namespace metrics aggregator pool
	workloadAggregatorPool  *metrics.WorkloadMetricsAggregatorPool  // Workload metrics aggregator pool
	accessRegistry          *access.Registry                        // access scopes: Desktop and a licensed main Scout, nil elsewhere
	metricsStore            *metricsstore.Store                     // Cluster Health metrics-store source
	pollerPool              *metrics.MetricsPollerPool              // Shared metrics pollers for graceful shutdown
	sessionManager          *session.SessionManager                 // Stopped on graceful shutdown
	clientPool              *kubernetes.ClientPool                  // Kubernetes client pool for ActionService
	uploadSessionManager    *operations.UploadSessionManager        // Upload session manager for file copy
	printerRegistry         *printers.Registry                      // Table cells extractor registry
	watchService            *service.WatchService                   // WatchService, stopped on graceful shutdown
	sessionService          *service.SessionService                 // SessionService, for the reaper notify hook
	extension               Runtime                                 // the extension's runtime (extension.go); nil in the free core

	// extensionStartsClusterManager: the extension starts ClusterManager in
	// this process when it decides to; the core does not start it.
	extensionStartsClusterManager bool

	// Licensing: the Licence seam, licence.go — the extension's
	// licence, nil in the free core (no licence).
	licence Licence
	// Remote port-forward (app_portforward.go) — the extension's,
	// nil in the free core.
	portForwardRuntime PortForwardRuntime
	// clusterManagerReady is shared with the port-forward runtime's deps
	// (ClusterManagerReady), which exist before the App.
	clusterManagerReady *atomic.Bool

	// BuffConn fields for embedded mode (in-memory gRPC)
	bufListener  *bufconn.Listener // In-memory listener for embedded mode
	embeddedConn *grpc.ClientConn  // Lazy-created client connection (created on the first GetClientConn())
	mu           sync.Mutex        // Guards embeddedConn creation (thread-safe lazy init)
}

// New creates a new application (the free core: no Extension).
func New() (*App, error) {
	return NewWithExtension(nil)
}

// NewWithExtension creates the application from the environment with an
// extension; nil is the free core, exactly New.
func NewWithExtension(ext Extension) (*App, error) {
	// Load the configuration
	cfg, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}
	// What this build cannot run is refused before anything is allocated; the
	// extension validates its guard's settings in Prepare.
	if err := requireClosedParts(cfg, ext); err != nil {
		return nil, err
	}

	// Create the logger first, for ClusterManager
	loggerConfig := &logpkg.Config{
		Level:            logpkg.LogLevel(cfg.Logger.Level),
		Format:           cfg.Logger.Format,
		Output:           cfg.Logger.Output,
		Component:        cfg.Logger.Component,
		UseColoredOutput: cfg.Logger.UseColoredOutput,
		ForceLogTypes:    cfg.Logger.ForceLogTypes,
	}

	log, err := logpkg.New(loggerConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create logger: %w", err)
	}
	cleanupLogger := true
	defer func() {
		if cleanupLogger {
			_ = log.Close()
		}
	}()

	// Create the cluster manager with the configuration and logger
	clusterManager, err := kubernetes.NewClusterManager(&cfg.Lifecycle.ClusterManager, log)
	if err != nil {
		return nil, fmt.Errorf("failed to create cluster manager: %w", err)
	}

	application, err := newWithConfig(cfg, clusterManager, ext)
	if err != nil {
		_ = clusterManager.Stop()
		return nil, err
	}
	cleanupLogger = false
	return application, nil
}

// NewEmbedded creates an application for embedded mode with in-memory gRPC (bufconn).
// Used by desktop applications, where client and server live in one process.
//
// Parameters:
//   - cfg: application configuration
//   - clusterManager: cluster manager
//
// Returns:
//   - an App with an initialized bufListener for in-memory gRPC
//   - embeddedConn is created lazily on the first GetClientConn() call
//
// Example:
//
//	cfg := &config.Config{...}
//	clusterMgr, _ := kubernetes.NewClusterManager(...)
//	app, err := NewEmbedded(cfg, clusterMgr)
//	// The server runs in the background
//	go app.RunWithContext(ctx)
//	// The client gets its connection lazily
//	conn, _ := app.GetClientConn(ctx)
func NewEmbedded(cfg *config.Config, clusterManager *kubernetes.ClusterManager) (*App, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config is required")
	}
	if !cfg.IsMainRole() {
		return nil, fmt.Errorf("%s process role cannot run in embedded mode", cfg.ProcessRole)
	}
	if clusterManager == nil {
		return nil, fmt.Errorf("cluster manager is required")
	}

	// Mark as embedded mode — disables OIDC guard (no Envoy in desktop)
	cfg.Embedded = true
	// Desktop is free and carries no licence: an embedded Scout builds no
	// licence manager, whatever the host passed.
	cfg.LicensingRequired = false

	// Create a bufconn.Listener for in-memory gRPC
	// Buffer size comes from the configuration (default: 10MB)
	bufListener := bufconn.Listen(cfg.BuffConn.BufferSize)

	// Create the App through NewWithConfig
	app, err := NewWithConfig(cfg, clusterManager)
	if err != nil {
		// Close the listener on error
		_ = bufListener.Close()
		return nil, err
	}

	// Store bufListener in the App
	app.bufListener = bufListener

	// CRITICAL: pass bufListener to GRPCServer for embedded mode.
	// Without this call GRPCServer.Start() starts in TCP mode instead of bufconn!
	app.server.SetBuffConnListener(bufListener)

	// embeddedConn stays nil - lazily created in GetClientConn()

	return app, nil
}

// NewWithConfig creates an application with the given configuration and ClusterManager.
// Used for embedded mode, when full control over initialization is needed.
//
// Heavy-lifting init steps are delegated to builder helpers in app_init.go:
// buildLicence (licence.go), wireClusterManager, buildActionHandlers; the extension's per-App part
// comes from its Prepare.
// Pool initialization lives in app_pools.go (initPools).
//
// Parameters:
//   - cfg: application configuration
//   - clusterManager: cluster manager (can be created through NewClusterManagerWithConfig for envtest)
//
// Example:
//
//	cfg := &config.Config{...}
//	restConfig := envTestManager.GetRESTConfig()
//	clusterMgr, _ := kubernetes.NewClusterManagerWithConfig(restConfig, "envtest")
//	app, err := NewWithConfig(cfg, clusterMgr)
func NewWithConfig(cfg *config.Config, clusterManager *kubernetes.ClusterManager) (*App, error) {
	return newWithConfig(cfg, clusterManager, nil)
}

// NewWithConfigAndExtension is NewWithConfig with an extension —
// for the extension's own tests; production builds use NewWithExtension.
func NewWithConfigAndExtension(cfg *config.Config, clusterManager *kubernetes.ClusterManager, ext Extension) (*App, error) {
	return newWithConfig(cfg, clusterManager, ext)
}

// newWithConfig is NewWithConfig with an optional extension (nil = free core).
func newWithConfig(cfg *config.Config, clusterManager *kubernetes.ClusterManager, ext Extension) (*App, error) {
	if err := validateAppConstruction(cfg, clusterManager); err != nil {
		return nil, err
	}
	// What this build cannot run is refused before anything is allocated; the
	// extension validates its guard's settings in Prepare.
	if err := requireClosedParts(cfg, ext); err != nil {
		return nil, err
	}

	// Create the logger
	loggerConfig := &logpkg.Config{
		Level:            logpkg.LogLevel(cfg.Logger.Level),
		Format:           cfg.Logger.Format,
		Output:           cfg.Logger.Output,
		Component:        cfg.Logger.Component,
		UseColoredOutput: cfg.Logger.UseColoredOutput,
		ForceLogTypes:    cfg.Logger.ForceLogTypes,
	}

	log, err := logpkg.New(loggerConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create logger: %w", err)
	}
	cleanupLogger := true
	defer func() {
		if cleanupLogger {
			_ = log.Close()
		}
	}()

	// Redirect client-go klog output through Scout structured logger
	logpkg.InitKlogBridge(log)

	// k8sstatus knows no access provider: the core plugs no error
	// classifier in, and clears what an earlier App of this process installed.
	// An extension installs its own (SetClassifiers) before anything is served.
	k8sstatus.SetClassifiers()

	// The extension's per-App part (the OIDC guard and whatever else it runs)
	// and the licence, before the runtime deps. Prepare builds what Release
	// frees; the licence starts nothing. The free core inside a cluster is
	// Server CE: one replica, no guard — a licensed config was already refused
	// by requireClosedParts.
	instance, err := prepareExtension(ext, cfg, log)
	if err != nil {
		return nil, err
	}
	owned := instance // released on any error below, until the Runtime owns it
	defer func() {
		if owned != nil {
			owned.Release()
		}
	}()
	if err := requireInstanceParts(cfg, ext, instance); err != nil {
		return nil, err
	}
	licence, err := buildLicence(ext, LicenceDeps{Config: cfg, Instance: instance, Log: log})
	if err != nil {
		return nil, err
	}
	wireClusterManager(cfg, clusterManager)

	runtimeDeps, err := buildBaseRuntimeDeps(cfg, clusterManager, instance, log)
	if err != nil {
		return nil, err
	}

	rpcDeps, err := buildRPCServices(cfg, clusterManager, runtimeDeps, licence, ext, instance, log)
	if err != nil {
		return nil, err
	}

	application := assembleApp(cfg, log, clusterManager, runtimeDeps, rpcDeps, instance != nil && instance.StartsClusterManager(), licence)
	owned = nil
	cleanupLogger = false
	return application, nil
}

// GetSubscriptionManager returns the SubscriptionManager for access to internal metrics.
// Used in test environments to collect detailed subscription statistics.
//
// IMPORTANT: this method is meant only for load testing and debugging.
// Do not use it in production code.
func (a *App) GetSubscriptionManager() *subscription.SubscriptionManager {
	return a.subscriptionManager
}

// GetPrinterRegistry returns the PrinterRegistry for table cells extraction.
// WatchService uses it to extract cells from resources.
func (a *App) GetPrinterRegistry() *printers.Registry {
	return a.printerRegistry
}

// GetInformerPoolStats returns raw informer pool data for embedded SDK.
// Returns internal types to avoid circular import with pkg/embedded.
//
// Used by pkg/embedded.App.GetInformerStats() which converts to public types.
func (a *App) GetInformerPoolStats() (informer.PoolStats, []informer.InformerInfo) {
	if a.informerPool == nil {
		return informer.PoolStats{}, nil
	}
	return a.informerPool.GetStats(), a.informerPool.ListAllInformers()
}

// GetClientConn returns the gRPC connection for embedded mode.
// For applications created through NewEmbedded(), it creates an in-memory
// connection to bufListener on the first call (lazy creation).
//
// Lazy creation prevents a race condition:
// the connection is created AFTER the gRPC server has started.
//
// Thread-safe: uses a mutex to guard embeddedConn.
//
// Returns:
//   - *grpc.ClientConn for embedded mode apps (created through NewEmbedded)
//   - an error if the App was created through New() or NewWithConfig() (use TCP mode)
//
// Example:
//
//	// After the server starts in the background
//	go app.RunWithContext(ctx)
//	// Wait for the server to start
//	time.Sleep(100 * time.Millisecond)
//	// Get the connection
//	conn, err := app.GetClientConn()
//	client := pbv1.NewClusterServiceClient(conn)
func (a *App) GetClientConn(ctx context.Context) (*grpc.ClientConn, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	// Lazy creation on the first call
	if a.embeddedConn == nil && a.bufListener != nil {
		a.logger.TypedInfo(logpkg.LogTypeGRPC, "Creating embedded connection (lazy)")

		// The server must be running by now
		// Use bufListener.Dial() as the context dialer
		//nolint:staticcheck // DialContext preserves eager exit-idle and passthrough target semantics for the bufconn dialer; NewClient does neither.
		conn, err := grpc.DialContext(ctx, "bufnet",
			grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
				return a.bufListener.Dial()
			}),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		)
		if err != nil {
			return nil, fmt.Errorf("failed to create embedded connection: %w", err)
		}

		a.embeddedConn = conn
		a.logger.TypedInfo(logpkg.LogTypeGRPC, "Embedded connection created successfully")
	}

	// Check that the App is in embedded mode
	if a.embeddedConn == nil {
		return nil, fmt.Errorf("app not created with NewEmbedded(), use TCP mode instead")
	}

	return a.embeddedConn, nil
}

// UsesBuffConn returns true if the application runs in embedded mode (bufconn).
// For applications created through NewEmbedded() it returns true.
// For applications created through New() or NewWithConfig() it returns false (TCP mode).
//
// Used to detect the operating mode and choose how to connect:
//   - true: embedded mode, use GetClientConn()
//   - false: TCP mode, connect through host:port
//
// Example:
//
//	if app.UsesBuffConn() {
//	    // Embedded mode - use the in-memory connection
//	    conn, err := app.GetClientConn(ctx)
//	} else {
//	    // TCP mode - connect over the network
//	    conn, err := grpc.Dial("localhost:50051", ...)
//	}
func (a *App) UsesBuffConn() bool {
	return a.bufListener != nil
}
