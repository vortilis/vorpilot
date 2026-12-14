// builder_test.go covers the embedded builder: EmbeddedOptions defaults and
// customisation, DefaultConfig, and that an App built from DefaultConfig()
// runs without the cluster catalog.
package app

import (
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func TestDefaultEmbeddedOptions(t *testing.T) {
	opts := DefaultEmbeddedOptions()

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

	// Advanced options should be zero (use config defaults)
	if opts.DebugPort != 0 {
		t.Errorf("DebugPort = %d, want 0", opts.DebugPort)
	}
	if opts.InformerTTL != 0 {
		t.Errorf("InformerTTL = %v, want 0", opts.InformerTTL)
	}
	if opts.HeartbeatInterval != 0 {
		t.Errorf("HeartbeatInterval = %v, want 0", opts.HeartbeatInterval)
	}
	if opts.ClusterValidationInterval != 0 {
		t.Errorf("ClusterValidationInterval = %v, want 0", opts.ClusterValidationInterval)
	}
	if opts.MaxClientsPerCluster != 0 {
		t.Errorf("MaxClientsPerCluster = %d, want 0", opts.MaxClientsPerCluster)
	}
}

func TestEmbeddedOptionsCustomization(t *testing.T) {
	// Test that custom options can be set
	opts := EmbeddedOptions{
		LogOutput:                 "stdout",
		LogLevel:                  "debug",
		BufferSize:                1024 * 1024, // 1MB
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
	if opts.BufferSize != 1024*1024 {
		t.Errorf("BufferSize = %d, want %d", opts.BufferSize, 1024*1024)
	}
	if !opts.EnableDebugServer {
		t.Error("EnableDebugServer = false, want true")
	}
	if !opts.EnableMetrics {
		t.Error("EnableMetrics = false, want true")
	}

	// Advanced options
	if opts.DebugPort != 9091 {
		t.Errorf("DebugPort = %d, want 9091", opts.DebugPort)
	}
	if opts.InformerTTL != 2*time.Minute {
		t.Errorf("InformerTTL = %v, want 2m", opts.InformerTTL)
	}
	if opts.HeartbeatInterval != 15*time.Second {
		t.Errorf("HeartbeatInterval = %v, want 15s", opts.HeartbeatInterval)
	}
	if opts.ClusterValidationInterval != 30*time.Second {
		t.Errorf("ClusterValidationInterval = %v, want 30s", opts.ClusterValidationInterval)
	}
	if opts.MaxClientsPerCluster != 5 {
		t.Errorf("MaxClientsPerCluster = %d, want 5", opts.MaxClientsPerCluster)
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
	if cfg.Debug.Port != 9090 {
		t.Errorf("Debug.Port = %d, want 9090", cfg.Debug.Port)
	}

	// Verify metrics defaults
	if cfg.Metrics.Enabled {
		t.Error("Metrics.Enabled = true, want false")
	}

	// Verify lifecycle config is populated
	if cfg.Lifecycle.InformerPool.TTL == 0 {
		t.Error("Lifecycle.InformerPool.TTL = 0, want non-zero")
	}
	if cfg.Lifecycle.Subscription.BufferSize == 0 {
		t.Error("Lifecycle.Subscription.BufferSize = 0, want non-zero")
	}
}

func TestDefaultConfigModification(t *testing.T) {
	cfg := DefaultConfig()

	// Modify config
	cfg.Logger.Level = "DEBUG"
	cfg.Logger.Output = "stdout"
	cfg.Lifecycle.InformerPool.TTL = 1 * time.Minute
	cfg.Debug.Enabled = true
	cfg.Debug.Port = 9091

	// Verify modifications
	if cfg.Logger.Level != "DEBUG" {
		t.Errorf("Logger.Level = %q, want DEBUG", cfg.Logger.Level)
	}
	if cfg.Logger.Output != "stdout" {
		t.Errorf("Logger.Output = %q, want stdout", cfg.Logger.Output)
	}
	if cfg.Lifecycle.InformerPool.TTL != 1*time.Minute {
		t.Errorf("InformerPool.TTL = %v, want 1m", cfg.Lifecycle.InformerPool.TTL)
	}
	if !cfg.Debug.Enabled {
		t.Error("Debug.Enabled = false, want true")
	}
	if cfg.Debug.Port != 9091 {
		t.Errorf("Debug.Port = %d, want 9091", cfg.Debug.Port)
	}
}

// TestDefaultConfig_AppBuildsWithoutExtension: an App built from the
// embedded/Desktop config has no extension runtime — ClusterService stays on
// the ClusterManager path. Licensing is switched off only to pass the
// build-secret gate that `go test` binaries cannot satisfy (see
// loadTestConfig).
func TestDefaultConfig_AppBuildsWithoutExtension(t *testing.T) {
	cfg := DefaultConfig()
	cfg.LicensingRequired = false

	log, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelError, Format: "text", Output: "/dev/null"})
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	defer func() { _ = log.Close() }()
	clusterManager, err := kubernetes.NewClusterManager(&cfg.Lifecycle.ClusterManager, log)
	if err != nil {
		t.Fatalf("cluster manager: %v", err)
	}
	application, err := NewEmbedded(cfg, clusterManager)
	if err != nil {
		t.Fatalf("NewEmbedded(DefaultConfig()) failed: %v", err)
	}
	defer func() { _ = application.Shutdown() }()
	if application.extension != nil {
		t.Fatal("an App built from DefaultConfig() must not have an extension runtime")
	}
	if application.extensionStartsClusterManager {
		t.Fatal("embedded: the core starts ClusterManager itself")
	}
	if application.clusterManager.AuthMarkRecheckEnabled() {
		t.Fatal("embedded: the validator clears the marks, no re-check")
	}
}

// Note: NewEmbeddedWithOptions and NewEmbeddedWithConfig require Kubernetes cluster access.
// Full integration tests run against a real cluster.
