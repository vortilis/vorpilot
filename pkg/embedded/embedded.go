// Package embedded provides a simple SDK for embedding Scout in desktop applications.
//
// This package wraps Scout's internal components into a clean public API
// optimized for in-process usage with zero network overhead.
//
// Quick Start:
//
//	// Create with defaults (silent, minimal resources)
//	app, err := embedded.New()
//	if err != nil {
//	    log.Fatal(err)
//	}
//	defer app.Shutdown()
//
//	// Start server
//	ctx, cancel := context.WithCancel(context.Background())
//	defer cancel()
//	go app.Run(ctx)
//
//	// Wait for server to start
//	time.Sleep(100 * time.Millisecond)
//
//	// Get gRPC connection
//	conn, err := app.GetClientConn(ctx)
//	if err != nil {
//	    log.Fatal(err)
//	}
//
//	// Use Scout API
//	client := scoutv1.NewClusterServiceClient(conn)
//	resp, err := client.ListClusters(ctx, &scoutv1.ListClustersRequest{})
//
// Custom Options:
//
//	app, err := embedded.NewWithOptions(embedded.Options{
//	    LogOutput: "stdout",   // Enable logging
//	    LogLevel:  "info",     // Info level
//	    BufferSize: 5 * 1024 * 1024, // 5MB buffer
//	})
//
// Full Config Control:
//
//	cfg := embedded.DefaultConfig()
//	cfg.Logger.Level = "DEBUG"
//	cfg.Lifecycle.InformerPool.TTL = 1 * time.Minute
//	app, err := embedded.NewWithConfig(cfg)
package embedded

import (
	"context"
	"time"

	"google.golang.org/grpc"
	"vortilis.com/vorpilot/internal/app"
	"vortilis.com/vorpilot/internal/config"
)

// Options configures embedded Scout application.
// Use DefaultOptions() for sensible defaults.
//
// For full configuration control, use NewWithConfig() instead.
type Options = app.EmbeddedOptions

// Config provides full configuration control for embedded Scout.
// Use DefaultConfig() as a starting point.
//
// Note: This exposes internal config structure. Changes to Scout internals
// may affect this type. For stability, prefer Options when possible.
type Config = config.Config

// InformerInfo contains information about a single informer.
// Used for debugging and monitoring embedded Scout.
type InformerInfo struct {
	Key          string        `json:"key"`          // Unique key: cluster/namespace/resourceType
	RefCount     int32         `json:"refCount"`     // Number of active subscriptions
	Status       string        `json:"status"`       // "ACTIVE" or "STALE"
	CacheSize    int32         `json:"cacheSize"`    // Number of cached objects
	CreatedAt    time.Time     `json:"createdAt"`    // When informer was created
	ResourceType string        `json:"resourceType"` // pods, services, etc.
	Namespace    string        `json:"namespace"`    // Empty for cluster-scoped
	ClusterName  string        `json:"clusterName"`  // Kubernetes cluster name
	TTLRemaining time.Duration `json:"ttlRemaining"` // Time until cleanup (0 if active)
}

// InformerStats contains pool statistics and individual informer info.
// Returned by App.GetInformerStats() for debugging and monitoring.
type InformerStats struct {
	ActiveInformers int32          `json:"activeInformers"` // Informers with refCount > 0
	StaleInformers  int32          `json:"staleInformers"`  // Informers waiting for TTL cleanup
	TotalCacheSize  int32          `json:"totalCacheSize"`  // Total cached objects across all informers
	TTLDuration     time.Duration  `json:"ttlDuration"`     // Configured TTL for stale informers
	Informers       []InformerInfo `json:"informers"`       // Individual informer details
}

// DefaultOptions returns defaults optimized for desktop applications:
//   - LogOutput: "/dev/null" (silent)
//   - LogLevel: "error" (only errors)
//   - BufferSize: 10MB
//   - EnableDebugServer: false
//   - EnableMetrics: false
func DefaultOptions() Options {
	return app.DefaultEmbeddedOptions()
}

// DefaultConfig returns a new Config with sensible defaults for embedded mode.
// Use this as a starting point for full configuration control.
//
// Example:
//
//	cfg := embedded.DefaultConfig()
//	cfg.Logger.Level = "INFO"
//	cfg.Logger.Output = "stdout"
//	cfg.Lifecycle.InformerPool.TTL = 1 * time.Minute
//	app, err := embedded.NewWithConfig(cfg)
func DefaultConfig() *Config {
	return app.DefaultConfig()
}

// App wraps Scout server for embedded usage.
// Provides simplified lifecycle management for desktop applications.
type App struct {
	internal *app.App
}

// New creates embedded Scout app with default options.
// This is the simplest way to embed Scout in your application.
//
// Returns error if:
//   - KUBECONFIG is not set or invalid
//   - No Kubernetes clusters are accessible
func New() (*App, error) {
	return NewWithOptions(DefaultOptions())
}

// NewWithOptions creates embedded Scout app with custom options.
// Use this when you need logging, debugging, or custom buffer sizes.
//
// Example:
//
//	app, err := embedded.NewWithOptions(embedded.Options{
//	    LogOutput: "stdout",
//	    LogLevel:  "debug",
//	    InformerTTL: 1 * time.Minute,  // Advanced option
//	})
func NewWithOptions(opts Options) (*App, error) {
	internal, err := app.NewEmbeddedWithOptions(opts)
	if err != nil {
		return nil, err
	}
	return &App{internal: internal}, nil
}

// NewWithConfig creates embedded Scout app with full config control.
// Use this when you need fine-grained configuration beyond Options.
//
// Note: This uses internal config structure. For API stability,
// prefer NewWithOptions() when possible.
//
// Example:
//
//	cfg := embedded.DefaultConfig()
//	cfg.Logger.Level = "INFO"
//	cfg.Logger.Output = "stdout"
//	cfg.Lifecycle.InformerPool.TTL = 1 * time.Minute
//	cfg.Lifecycle.Subscription.HeartbeatInterval = 15 * time.Second
//	cfg.Lifecycle.ClusterManager.ValidationInterval = 30 * time.Second
//
//	app, err := embedded.NewWithConfig(cfg)
func NewWithConfig(cfg *Config) (*App, error) {
	internal, err := app.NewEmbeddedWithConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &App{internal: internal}, nil
}

// Run starts the Scout server. Call this in a goroutine.
// The server runs until context is cancelled.
//
// Example:
//
//	ctx, cancel := context.WithCancel(context.Background())
//	defer cancel()
//
//	go func() {
//	    if err := app.Run(ctx); err != nil {
//	        log.Printf("Scout error: %v", err)
//	    }
//	}()
func (a *App) Run(ctx context.Context) error {
	return a.internal.RunWithContext(ctx)
}

// GetClientConn returns gRPC connection for making API calls.
// The connection uses in-memory transport (no network overhead).
//
// Important: Call this AFTER starting the server with Run().
// The connection is created lazily on first call.
//
// Example:
//
//	conn, err := app.GetClientConn(ctx)
//	if err != nil {
//	    return err
//	}
//
//	// Create service clients
//	clusterClient := scoutv1.NewClusterServiceClient(conn)
//	watchClient := scoutv1.NewWatchServiceClient(conn)
func (a *App) GetClientConn(ctx context.Context) (*grpc.ClientConn, error) {
	return a.internal.GetClientConn(ctx)
}

// Shutdown gracefully stops the Scout server.
// Always call this when done (use defer).
//
// Shutdown order:
//  1. Close gRPC connection
//  2. Stop active sessions (port-forward, exec)
//  3. Stop subscriptions and informers
//  4. Stop cluster manager
//
// Example:
//
//	app, err := embedded.New()
//	if err != nil {
//	    return err
//	}
//	defer app.Shutdown() // Always cleanup
func (a *App) Shutdown() error {
	return a.internal.Shutdown()
}

// UsesBuffConn returns true (embedded always uses in-memory transport).
// Provided for API compatibility with internal App.
func (a *App) UsesBuffConn() bool {
	return a.internal.UsesBuffConn()
}

// GetInformerStats returns statistics about the informer pool.
// Useful for debugging and monitoring embedded Scout.
//
// Returns information about:
//   - Pool totals: active/stale informers count, total cache size
//   - Per-informer: resource type, cluster, ref count, cache size, TTL
//
// Example:
//
//	stats := app.GetInformerStats()
//	fmt.Printf("Active: %d, Stale: %d\n",
//	    stats.ActiveInformers, stats.StaleInformers)
//	for _, info := range stats.Informers {
//	    fmt.Printf("  %s: %d refs, %d cached\n",
//	        info.Key, info.RefCount, info.CacheSize)
//	}
func (a *App) GetInformerStats() InformerStats {
	poolStats, infos := a.internal.GetInformerPoolStats()

	result := InformerStats{
		ActiveInformers: poolStats.ActiveInformers,
		StaleInformers:  poolStats.StaleInformers,
		TotalCacheSize:  poolStats.TotalCacheSize,
		TTLDuration:     poolStats.TTLDuration,
		Informers:       make([]InformerInfo, len(infos)),
	}

	for i, info := range infos {
		result.Informers[i] = InformerInfo{
			Key:          info.Key,
			RefCount:     info.RefCount,
			Status:       info.Status.String(),
			CacheSize:    info.CacheSize,
			CreatedAt:    info.CreatedAt,
			ResourceType: info.ResourceType,
			Namespace:    info.Namespace,
			ClusterName:  info.ClusterName,
			TTLRemaining: info.TTLRemaining,
		}
	}

	return result
}
