package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// loadTestConfig loads the real config and turns licensing OFF.
//
// NewWithConfig refuses to start when the binary was linked without its build
// secrets AND licensing is enforced — and `go test` never links them, since they are
// a property of the link rather than of the source. The tests in this file exercise
// buffconn, lifecycle and client-connection behaviour, none of which touch
// licensing, so switching it off states that intent explicitly instead of depending
// on however the gate happens to be wired.
//
// A test that DOES want licensing must build its config itself and supply the
// secrets, or assert on the refusal.
func loadTestConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Failed to load config: %v", err)
	}
	cfg.LicensingRequired = false
	return cfg
}

// TestNewEmbedded_NilConfig checks the error for a nil config
func TestNewEmbedded_NilConfig(t *testing.T) {
	// Create a minimal ClusterManager for the test
	log, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "json",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	defer func() { _ = log.Close() }()

	clusterMgr, err := kubernetes.NewClusterManager(&config.ClusterManagerConfig{}, log)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	// Try to create an App with a nil config
	app, err := NewEmbedded(nil, clusterMgr)

	// Check the error
	if err == nil {
		t.Error("NewEmbedded(nil, clusterMgr) expected error, got nil")
	}
	if app != nil {
		t.Error("NewEmbedded(nil, clusterMgr) expected nil app, got non-nil")
	}
	if err != nil && err.Error() != "config is required" {
		t.Errorf("NewEmbedded(nil, clusterMgr) expected 'config is required', got %q", err.Error())
	}
}

// TestNewEmbedded_NilClusterManager checks the error for a nil ClusterManager
func TestNewEmbedded_NilClusterManager(t *testing.T) {
	// Create a minimal configuration
	cfg := &config.Config{
		Server: config.ServerConfig{
			Host: "localhost",
			Port: 50051,
		},
		Logger: config.LoggerConfig{
			Level:  "INFO",
			Format: "json",
			Output: "stdout",
		},
		BuffConn: *config.DefaultBuffConnConfig(),
	}

	// Try to create an App with a nil ClusterManager
	app, err := NewEmbedded(cfg, nil)

	// Check the error
	if err == nil {
		t.Error("NewEmbedded(cfg, nil) expected error, got nil")
	}
	if app != nil {
		t.Error("NewEmbedded(cfg, nil) expected nil app, got non-nil")
	}
	if err != nil && err.Error() != "cluster manager is required" {
		t.Errorf("NewEmbedded(cfg, nil) expected 'cluster manager is required', got %q", err.Error())
	}
}

// TestNewEmbedded_Success checks that an App is created in embedded mode
func TestNewEmbedded_Success(t *testing.T) {
	// Load the configuration from ENV (with defaults)
	cfg := loadTestConfig(t)

	// Set a custom buffer size to check it
	customBufferSize := 20 * 1024 * 1024 // 20MB
	cfg.BuffConn.BufferSize = customBufferSize

	// Create the ClusterManager
	log, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "json",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	defer func() { _ = log.Close() }()

	clusterMgr, err := kubernetes.NewClusterManager(&cfg.Lifecycle.ClusterManager, log)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	// Create the App in embedded mode
	app, err := NewEmbedded(cfg, clusterMgr)

	// Check the result
	if err != nil {
		t.Fatalf("NewEmbedded() unexpected error: %v", err)
	}
	if app == nil {
		t.Fatal("NewEmbedded() returned nil app")
	}

	// Check that bufListener is created
	if app.bufListener == nil {
		t.Error("NewEmbedded() expected bufListener to be initialized, got nil")
	}

	// Check that embeddedConn == nil (lazy creation)
	if app.embeddedConn != nil {
		t.Error("NewEmbedded() expected embeddedConn to be nil (lazy creation), got non-nil")
	}

	// Check the basic App fields
	if app.config == nil {
		t.Error("NewEmbedded() expected config to be initialized, got nil")
	}
	if app.logger == nil {
		t.Error("NewEmbedded() expected logger to be initialized, got nil")
	}
	if app.server == nil {
		t.Error("NewEmbedded() expected server to be initialized, got nil")
	}
	if app.clusterManager == nil {
		t.Error("NewEmbedded() expected clusterManager to be initialized, got nil")
	}

	// Cleanup
	if err := app.Shutdown(); err != nil {
		t.Errorf("Failed to shutdown app: %v", err)
	}
}

// TestNewEmbedded_BufferSize checks that the buffer size follows the configuration
func TestNewEmbedded_BufferSize(t *testing.T) {
	tests := []struct {
		name       string
		bufferSize int
	}{
		{"1MB buffer", 1 * 1024 * 1024},
		{"10MB buffer (default)", 10 * 1024 * 1024},
		{"50MB buffer", 50 * 1024 * 1024},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create the configuration
			cfg := loadTestConfig(t)
			cfg.BuffConn.BufferSize = tt.bufferSize

			// Create the ClusterManager
			log, err := logpkg.New(&logpkg.Config{
				Level:  logpkg.LevelInfo,
				Format: "json",
				Output: "stdout",
			})
			if err != nil {
				t.Fatalf("Failed to create logger: %v", err)
			}
			defer func() { _ = log.Close() }()

			clusterMgr, err := kubernetes.NewClusterManager(&cfg.Lifecycle.ClusterManager, log)
			if err != nil {
				t.Fatalf("Failed to create cluster manager: %v", err)
			}

			// Create the App
			app, err := NewEmbedded(cfg, clusterMgr)
			if err != nil {
				t.Fatalf("NewEmbedded() unexpected error: %v", err)
			}
			defer func() { _ = app.Shutdown() }()

			// Check that bufListener is created
			// (we cannot check the buffer size of bufconn.Listener directly,
			// but we can check that the listener exists)
			if app.bufListener == nil {
				t.Error("Expected bufListener to be created, got nil")
			}
		})
	}
}

// TestGetClientConn_NotEmbeddedMode checks the error for TCP mode apps
func TestGetClientConn_NotEmbeddedMode(t *testing.T) {
	// Create an App through New() (TCP mode, not embedded)
	cfg := loadTestConfig(t)

	log, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "json",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	defer func() { _ = log.Close() }()

	clusterMgr, err := kubernetes.NewClusterManager(&cfg.Lifecycle.ClusterManager, log)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	// Create through NewWithConfig (not embedded)
	app, err := NewWithConfig(cfg, clusterMgr)
	if err != nil {
		t.Fatalf("NewWithConfig() unexpected error: %v", err)
	}
	defer func() { _ = app.Shutdown() }()

	// Try to get a connection
	ctx := context.Background()
	conn, err := app.GetClientConn(ctx)

	// An error is expected (not embedded mode)
	if err == nil {
		t.Error("GetClientConn() expected error for TCP mode app, got nil")
	}
	if conn != nil {
		t.Error("GetClientConn() expected nil connection for TCP mode app, got non-nil")
	}
	if err != nil && err.Error() != "app not created with NewEmbedded(), use TCP mode instead" {
		t.Errorf("GetClientConn() unexpected error message: %v", err)
	}
}

// TestGetClientConn_LazyCreation checks the lazy creation pattern
func TestGetClientConn_LazyCreation(t *testing.T) {
	// Create an embedded App
	cfg := loadTestConfig(t)

	log, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "json",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	defer func() { _ = log.Close() }()

	clusterMgr, err := kubernetes.NewClusterManager(&cfg.Lifecycle.ClusterManager, log)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	app, err := NewEmbedded(cfg, clusterMgr)
	if err != nil {
		t.Fatalf("NewEmbedded() unexpected error: %v", err)
	}
	defer func() { _ = app.Shutdown() }()

	// Before the server starts and before the first GetClientConn(), embeddedConn must be nil
	if app.embeddedConn != nil {
		t.Error("Expected embeddedConn to be nil before GetClientConn(), got non-nil")
	}

	// Start the server in the background
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		_ = app.RunWithContext(ctx)
	}()

	// Wait for the server to start
	time.Sleep(200 * time.Millisecond)

	// The first GetClientConn() call must create the connection
	conn1, err := app.GetClientConn(context.Background())
	if err != nil {
		t.Fatalf("GetClientConn() unexpected error: %v", err)
	}
	if conn1 == nil {
		t.Fatal("GetClientConn() returned nil connection")
	}

	// Check that embeddedConn is now non-nil
	if app.embeddedConn == nil {
		t.Error("Expected embeddedConn to be set after GetClientConn(), got nil")
	}

	// The second GetClientConn() call must return the same connection (not create a new one)
	conn2, err := app.GetClientConn(context.Background())
	if err != nil {
		t.Fatalf("GetClientConn() second call unexpected error: %v", err)
	}
	if conn2 != conn1 {
		t.Error("GetClientConn() second call returned different connection (expected same)")
	}

	// Stop the server
	cancel()
	time.Sleep(100 * time.Millisecond)
}

// TestGetClientConn_ThreadSafety checks thread-safe lazy creation
func TestGetClientConn_ThreadSafety(t *testing.T) {
	// Create an embedded App
	cfg := loadTestConfig(t)

	log, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "json",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	defer func() { _ = log.Close() }()

	clusterMgr, err := kubernetes.NewClusterManager(&cfg.Lifecycle.ClusterManager, log)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	app, err := NewEmbedded(cfg, clusterMgr)
	if err != nil {
		t.Fatalf("NewEmbedded() unexpected error: %v", err)
	}
	defer func() { _ = app.Shutdown() }()

	// Start the server
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		_ = app.RunWithContext(ctx)
	}()
	time.Sleep(200 * time.Millisecond)

	// Concurrent GetClientConn() calls
	const numGoroutines = 10
	var wg sync.WaitGroup
	connections := make([]interface{}, numGoroutines)
	errors := make([]error, numGoroutines)

	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			conn, err := app.GetClientConn(context.Background())
			if err != nil {
				errors[idx] = err
				return
			}
			// Keep the connection to compare pointer equality
			connections[idx] = conn
		}(i)
	}

	wg.Wait()

	// Check that all calls succeeded
	for i, err := range errors {
		if err != nil {
			t.Errorf("Goroutine %d got error: %v", i, err)
		}
	}

	// Check that all got the same connection (the same pointer)
	firstConn := connections[0]
	for i := 1; i < numGoroutines; i++ {
		if connections[i] != firstConn {
			t.Errorf("Goroutine %d got different connection pointer", i)
		}
	}

	cancel()
	time.Sleep(100 * time.Millisecond)
}

// TestUsesBuffConn checks how the App's operating mode is detected
func TestUsesBuffConn(t *testing.T) {
	cfg := loadTestConfig(t)

	log, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "json",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	defer func() { _ = log.Close() }()

	clusterMgr, err := kubernetes.NewClusterManager(&cfg.Lifecycle.ClusterManager, log)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	t.Run("Embedded mode returns true", func(t *testing.T) {
		// Create an App through NewEmbedded (embedded mode)
		app, err := NewEmbedded(cfg, clusterMgr)
		if err != nil {
			t.Fatalf("NewEmbedded() unexpected error: %v", err)
		}
		defer func() { _ = app.Shutdown() }()

		// Check that UsesBuffConn() returns true
		if !app.UsesBuffConn() {
			t.Error("UsesBuffConn() = false for embedded mode app, want true")
		}
	})

	t.Run("TCP mode returns false", func(t *testing.T) {
		// Create an App through NewWithConfig (TCP mode)
		app, err := NewWithConfig(cfg, clusterMgr)
		if err != nil {
			t.Fatalf("NewWithConfig() unexpected error: %v", err)
		}
		defer func() { _ = app.Shutdown() }()

		// Check that UsesBuffConn() returns false
		if app.UsesBuffConn() {
			t.Error("UsesBuffConn() = true for TCP mode app, want false")
		}
	})
}

// TestShutdown_EmbeddedMode checks graceful shutdown in embedded mode
func TestShutdown_EmbeddedMode(t *testing.T) {
	cfg := loadTestConfig(t)

	log, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "json",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}
	defer func() { _ = log.Close() }()

	clusterMgr, err := kubernetes.NewClusterManager(&cfg.Lifecycle.ClusterManager, log)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	t.Run("Shutdown with active connection", func(t *testing.T) {
		// Create an embedded App
		app, err := NewEmbedded(cfg, clusterMgr)
		if err != nil {
			t.Fatalf("NewEmbedded() unexpected error: %v", err)
		}

		// Start the server in the background
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		go func() {
			_ = app.RunWithContext(ctx)
		}()

		// Wait for the server to start
		time.Sleep(200 * time.Millisecond)

		// Create the connection
		conn, err := app.GetClientConn(context.Background())
		if err != nil {
			t.Fatalf("GetClientConn() unexpected error: %v", err)
		}
		if conn == nil {
			t.Fatal("GetClientConn() returned nil connection")
		}

		// Call Shutdown - it must close the connection and the listener cleanly
		if err := app.Shutdown(); err != nil {
			t.Errorf("Shutdown() unexpected error: %v", err)
		}

		// Check that the connection is closed (using it should return an error)
		// Note: we cannot check the connection state directly,
		// but Shutdown() must have called Close() without errors
	})

	t.Run("Shutdown without connection (TCP mode)", func(t *testing.T) {
		// Create a TCP mode App
		app, err := NewWithConfig(cfg, clusterMgr)
		if err != nil {
			t.Fatalf("NewWithConfig() unexpected error: %v", err)
		}

		// Call Shutdown - it must pass without errors (embeddedConn and bufListener are nil)
		if err := app.Shutdown(); err != nil {
			t.Errorf("Shutdown() unexpected error: %v", err)
		}
	})
}
