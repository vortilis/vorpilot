// builder.go provides builder pattern for creating embedded Scout applications.
// Use NewEmbeddedWithOptions for desktop apps and in-process SDK usage.
// Use NewEmbeddedWithConfig for full configuration control.
package app

import (
	"fmt"
	"strings"
	"time"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// EmbeddedOptions configures embedded Scout application for desktop apps.
// All fields have sensible defaults optimized for desktop/SDK usage.
//
// For full configuration control, use NewEmbeddedWithConfig instead.
type EmbeddedOptions struct {
	// === Basic Options ===

	// LogOutput specifies where to write logs.
	// Values: "stdout", "stderr", "/dev/null", or file path.
	// Default: "/dev/null" (silent for desktop apps)
	LogOutput string

	// LogLevel sets minimum log level.
	// Values: "debug", "info", "warn", "error".
	// Default: "error" (only errors for desktop apps)
	LogLevel string

	// BufferSize sets in-memory buffer size for gRPC communication.
	// Default: 10MB (10 * 1024 * 1024)
	BufferSize int

	// EnableDebugServer enables HTTP debug server on port 9090.
	// Provides /debug/informers, /debug/subscriptions, etc.
	// Default: false (disabled for desktop apps)
	EnableDebugServer bool

	// EnableMetrics enables Prometheus metrics collection.
	// Default: false (disabled for desktop apps)
	EnableMetrics bool

	// === Advanced Options (commonly customized) ===

	// DebugPort sets HTTP debug server port (if EnableDebugServer is true).
	// Default: 9090
	DebugPort int

	// InformerTTL sets how long unused informers are kept alive.
	// Shorter TTL = less memory, longer = faster resubscription.
	// Default: 5m
	InformerTTL time.Duration

	// HeartbeatInterval sets how often heartbeats are sent to clients.
	// Default: 30s
	HeartbeatInterval time.Duration

	// ClusterValidationInterval sets how often clusters are health-checked.
	// Default: 60s
	ClusterValidationInterval time.Duration

	// MaxClientsPerCluster limits concurrent K8s clients per cluster.
	// Default: 10
	MaxClientsPerCluster int
}

// DefaultEmbeddedOptions returns sensible defaults for desktop applications.
// Optimized for minimal resource usage and silent operation.
func DefaultEmbeddedOptions() EmbeddedOptions {
	return EmbeddedOptions{
		LogOutput:         "/dev/null",
		LogLevel:          "error",
		BufferSize:        10 * 1024 * 1024, // 10MB
		EnableDebugServer: false,
		EnableMetrics:     false,
		// Advanced defaults (0 = use config defaults)
		DebugPort:                 0,
		InformerTTL:               0,
		HeartbeatInterval:         0,
		ClusterValidationInterval: 0,
		MaxClientsPerCluster:      0,
	}
}

// NewEmbeddedWithOptions creates embedded Scout app with custom options.
// This is the recommended way to create Scout for desktop applications.
//
// The returned App uses in-memory gRPC (bufconn) for zero network overhead.
// Compression is automatically disabled (not beneficial for in-memory).
//
// Example:
//
//	opts := app.DefaultEmbeddedOptions()
//	opts.LogLevel = "info"
//	opts.LogOutput = "stdout"
//
//	app, err := app.NewEmbeddedWithOptions(opts)
//	if err != nil {
//	    return err
//	}
//	defer app.Shutdown()
//
//	// Start server in background
//	ctx, cancel := context.WithCancel(context.Background())
//	defer cancel()
//	go app.RunWithContext(ctx)
//
//	// Get client connection
//	conn, err := app.GetClientConn(ctx)
//	client := scoutv1.NewClusterServiceClient(conn)
func NewEmbeddedWithOptions(opts EmbeddedOptions) (*App, error) {
	// Load base config from environment
	cfg, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}

	// Apply options to config
	applyOptionsToConfig(cfg, opts)

	// Create embedded app with the configured config
	return NewEmbeddedWithConfig(cfg)
}

// NewEmbeddedWithConfig creates embedded Scout app with full config control.
// Use this when you need fine-grained configuration beyond EmbeddedOptions.
//
// Note: This uses internal config structure. For API stability,
// prefer NewEmbeddedWithOptions() when possible.
//
// Compression is automatically disabled for embedded mode.
//
// Example:
//
//	cfg := config.DefaultConfig()
//
//	// Customize everything
//	cfg.Logger.Level = "INFO"
//	cfg.Logger.Output = "stdout"
//	cfg.Lifecycle.InformerPool.TTL = 1 * time.Minute
//	cfg.Lifecycle.Subscription.HeartbeatInterval = 15 * time.Second
//
//	app, err := app.NewEmbeddedWithConfig(cfg)
func NewEmbeddedWithConfig(cfg *config.Config) (*App, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config is required")
	}
	if !cfg.IsMainRole() {
		return nil, fmt.Errorf("%s process role cannot run in embedded mode", cfg.ProcessRole)
	}

	// Force embedded mode settings (REQUIRED for bufconn)
	cfg.Server.Compression.Enabled = false

	// Create logger first (needed for ClusterManager)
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

	// Create cluster manager
	clusterManager, err := kubernetes.NewClusterManager(&cfg.Lifecycle.ClusterManager, log)
	if err != nil {
		return nil, fmt.Errorf("failed to create cluster manager: %w", err)
	}

	// Create embedded app (uses bufconn)
	app, err := NewEmbedded(cfg, clusterManager)
	if err != nil {
		// Cleanup on error
		_ = clusterManager.Stop()
		return nil, fmt.Errorf("failed to create embedded app: %w", err)
	}

	return app, nil
}

// applyOptionsToConfig applies EmbeddedOptions to Config
func applyOptionsToConfig(cfg *config.Config, opts EmbeddedOptions) {
	// Basic options
	if opts.LogOutput != "" {
		cfg.Logger.Output = opts.LogOutput
	}
	if opts.LogLevel != "" {
		cfg.Logger.Level = strings.ToUpper(opts.LogLevel)
	}
	if opts.BufferSize > 0 {
		cfg.BuffConn.BufferSize = opts.BufferSize
	}

	// Optional components
	cfg.Debug.Enabled = opts.EnableDebugServer
	cfg.Metrics.Enabled = opts.EnableMetrics

	// Advanced options (only apply if non-zero)
	if opts.DebugPort > 0 {
		cfg.Debug.Port = opts.DebugPort
	}
	if opts.InformerTTL > 0 {
		cfg.Lifecycle.InformerPool.TTL = opts.InformerTTL
	}
	if opts.HeartbeatInterval > 0 {
		cfg.Lifecycle.Subscription.HeartbeatInterval = opts.HeartbeatInterval
	}
	if opts.ClusterValidationInterval > 0 {
		cfg.Lifecycle.ClusterManager.ValidationInterval = opts.ClusterValidationInterval
	}
	if opts.MaxClientsPerCluster > 0 {
		cfg.Lifecycle.ClientPool.MaxClientsPerCluster = opts.MaxClientsPerCluster
	}
}

// DefaultConfig returns a new Config with sensible defaults for embedded mode.
// This is a convenience function for NewEmbeddedWithConfig users.
//
// Example:
//
//	cfg := app.DefaultConfig()
//	cfg.Logger.Level = "DEBUG"
//	app, err := app.NewEmbeddedWithConfig(cfg)
func DefaultConfig() *config.Config {
	cfg := &config.Config{
		ProcessRole: config.ProcessRoleDefault,
		Server: config.ServerConfig{
			Compression: config.CompressionConfig{Enabled: false},
		},
		Logger: config.LoggerConfig{
			Level:            "ERROR",
			Format:           "colored",
			Output:           "/dev/null",
			Component:        "scout",
			UseColoredOutput: false,
		},
		Debug: config.DebugConfig{
			Enabled: false,
			Port:    9090,
		},
		Metrics: config.MetricsConfig{
			Enabled:   false,
			Namespace: "scout",
		},
		Lifecycle: *config.DefaultLifecycleConfig(),
		BuffConn:  *config.DefaultBuffConnConfig(),
		Topology:  *config.DefaultTopologyConfig(),
		// Unlike config.Load's default (false): this is the licensed shape an
		// extension's tests build on. The embedded builders turn it off.
		LicensingRequired: true,
	}
	return cfg
}
