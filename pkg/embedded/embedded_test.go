package embedded

import (
	"testing"
	"time"
)

func TestDefaultOptions(t *testing.T) {
	opts := DefaultOptions()

	// Verify defaults are optimized for desktop apps
	if opts.LogOutput != "/dev/null" {
		t.Errorf("LogOutput = %q, want /dev/null", opts.LogOutput)
	}
	if opts.LogLevel != "error" {
		t.Errorf("LogLevel = %q, want error", opts.LogLevel)
	}
	if opts.BufferSize != 10*1024*1024 {
		t.Errorf("BufferSize = %d, want %d", opts.BufferSize, 10*1024*1024)
	}
	if opts.EnableDebugServer {
		t.Error("EnableDebugServer = true, want false")
	}
	if opts.EnableMetrics {
		t.Error("EnableMetrics = true, want false")
	}
}

func TestOptionsCustomization(t *testing.T) {
	opts := Options{
		LogOutput:                 "stdout",
		LogLevel:                  "debug",
		BufferSize:                5 * 1024 * 1024, // 5MB
		EnableDebugServer:         true,
		EnableMetrics:             true,
		DebugPort:                 9091,
		InformerTTL:               2 * time.Minute,
		HeartbeatInterval:         15 * time.Second,
		ClusterValidationInterval: 30 * time.Second,
		MaxClientsPerCluster:      5,
	}

	// Basic options
	if opts.LogOutput != "stdout" {
		t.Errorf("LogOutput = %q, want stdout", opts.LogOutput)
	}
	if opts.LogLevel != "debug" {
		t.Errorf("LogLevel = %q, want debug", opts.LogLevel)
	}
	if opts.BufferSize != 5*1024*1024 {
		t.Errorf("BufferSize = %d, want %d", opts.BufferSize, 5*1024*1024)
	}

	// Advanced options
	if opts.InformerTTL != 2*time.Minute {
		t.Errorf("InformerTTL = %v, want 2m", opts.InformerTTL)
	}
}

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	// Verify compression is disabled for embedded mode
	if cfg.Server.Compression.Enabled {
		t.Error("Compression.Enabled = true, want false")
	}

	// Verify logger defaults
	if cfg.Logger.Level != "ERROR" {
		t.Errorf("Logger.Level = %q, want ERROR", cfg.Logger.Level)
	}
	if cfg.Logger.Output != "/dev/null" {
		t.Errorf("Logger.Output = %q, want /dev/null", cfg.Logger.Output)
	}

	// Verify debug defaults
	if cfg.Debug.Enabled {
		t.Error("Debug.Enabled = true, want false")
	}

	// Verify lifecycle config is populated
	if cfg.Lifecycle.InformerPool.TTL == 0 {
		t.Error("Lifecycle.InformerPool.TTL = 0, want non-zero")
	}
}

func TestDefaultConfigModification(t *testing.T) {
	cfg := DefaultConfig()

	// Modify config as an embedding app may
	cfg.Logger.Level = "INFO"
	cfg.Logger.Output = "stdout"
	cfg.Debug.Enabled = true
	cfg.Debug.Port = 9091
	cfg.Lifecycle.InformerPool.TTL = 1 * time.Minute
	cfg.Lifecycle.Subscription.HeartbeatInterval = 15 * time.Second
	cfg.Lifecycle.ClusterManager.ValidationInterval = 30 * time.Second

	// Verify modifications
	if cfg.Logger.Level != "INFO" {
		t.Errorf("Logger.Level = %q, want INFO", cfg.Logger.Level)
	}
	if cfg.Logger.Output != "stdout" {
		t.Errorf("Logger.Output = %q, want stdout", cfg.Logger.Output)
	}
	if !cfg.Debug.Enabled {
		t.Error("Debug.Enabled = false, want true")
	}
	if cfg.Lifecycle.InformerPool.TTL != 1*time.Minute {
		t.Errorf("InformerPool.TTL = %v, want 1m", cfg.Lifecycle.InformerPool.TTL)
	}
	if cfg.Lifecycle.Subscription.HeartbeatInterval != 15*time.Second {
		t.Errorf("HeartbeatInterval = %v, want 15s", cfg.Lifecycle.Subscription.HeartbeatInterval)
	}
	if cfg.Lifecycle.ClusterManager.ValidationInterval != 30*time.Second {
		t.Errorf("ValidationInterval = %v, want 30s", cfg.Lifecycle.ClusterManager.ValidationInterval)
	}
}

// Note: Full integration tests for New(), NewWithOptions(), and NewWithConfig()
// require Kubernetes cluster access; they are covered by integration tests against a real cluster.
//
// Example integration test (requires KUBECONFIG):
//
//	func TestNewWithConfig(t *testing.T) {
//	    cfg := DefaultConfig()
//	    cfg.Logger.Level = "INFO"
//	    cfg.Logger.Output = "stdout"
//
//	    app, err := NewWithConfig(cfg)
//	    if err != nil {
//	        t.Fatalf("NewWithConfig() error: %v", err)
//	    }
//	    defer app.Shutdown()
//
//	    ctx, cancel := context.WithCancel(context.Background())
//	    defer cancel()
//
//	    go app.Run(ctx)
//	    time.Sleep(100 * time.Millisecond)
//
//	    conn, err := app.GetClientConn(ctx)
//	    if err != nil {
//	        t.Fatalf("GetClientConn() error: %v", err)
//	    }
//
//	    client := scoutv1.NewClusterServiceClient(conn)
//	    resp, err := client.ListClusters(ctx, &scoutv1.ListClustersRequest{})
//	    if err != nil {
//	        t.Fatalf("ListClusters() error: %v", err)
//	    }
//
//	    t.Logf("Found %d clusters", len(resp.Clusters))
//	}
