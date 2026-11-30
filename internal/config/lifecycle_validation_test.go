package config

import (
	"testing"
	"time"
)

func TestLifecycleConfig_Validate(t *testing.T) {
	tests := []struct {
		name     string
		setup    func(*LifecycleConfig)
		validate func(*testing.T, *LifecycleConfig)
	}{
		{
			name: "ValidationWorkers zero should be fixed",
			setup: func(c *LifecycleConfig) {
				c.ClusterManager.ValidationWorkers = 0
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.ClusterManager.ValidationWorkers != 20 {
					t.Errorf("Expected ValidationWorkers=20, got %d", c.ClusterManager.ValidationWorkers)
				}
			},
		},
		{
			name: "ValidationWorkers negative should be fixed",
			setup: func(c *LifecycleConfig) {
				c.ClusterManager.ValidationWorkers = -5
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.ClusterManager.ValidationWorkers != 20 {
					t.Errorf("Expected ValidationWorkers=20, got %d", c.ClusterManager.ValidationWorkers)
				}
			},
		},
		{
			name: "InitialValidationWorkers zero should be fixed",
			setup: func(c *LifecycleConfig) {
				c.ClusterManager.InitialValidationWorkers = 0
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.ClusterManager.InitialValidationWorkers != 100 {
					t.Errorf("Expected InitialValidationWorkers=100, got %d", c.ClusterManager.InitialValidationWorkers)
				}
			},
		},
		{
			// The neighbours above clamp <= 0 into a default. This one must NOT:
			// zero is the legal "no limit" value and the shipped default, so copying
			// the sibling pattern here would silently arm the exec-launch limit for
			// every deployment. Guard rail against a well-meaning tidy-up.
			name: "MaxConcurrentExecLaunches zero must be left alone",
			setup: func(c *LifecycleConfig) {
				c.ClusterManager.MaxConcurrentExecLaunches = 0
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.ClusterManager.MaxConcurrentExecLaunches != 0 {
					t.Errorf("Expected MaxConcurrentExecLaunches=0 (no limit) to survive Validate, got %d",
						c.ClusterManager.MaxConcurrentExecLaunches)
				}
			},
		},
		{
			name: "MaxConcurrentExecLaunches negative should be fixed",
			setup: func(c *LifecycleConfig) {
				c.ClusterManager.MaxConcurrentExecLaunches = -3
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.ClusterManager.MaxConcurrentExecLaunches != 0 {
					t.Errorf("Expected MaxConcurrentExecLaunches=0, got %d", c.ClusterManager.MaxConcurrentExecLaunches)
				}
			},
		},
		{
			name: "MaxConcurrentExecLaunches positive should be preserved",
			setup: func(c *LifecycleConfig) {
				c.ClusterManager.MaxConcurrentExecLaunches = 6
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.ClusterManager.MaxConcurrentExecLaunches != 6 {
					t.Errorf("Expected MaxConcurrentExecLaunches=6 to survive, got %d",
						c.ClusterManager.MaxConcurrentExecLaunches)
				}
			},
		},
		{
			name: "WatcherBufferSize zero should be fixed",
			setup: func(c *LifecycleConfig) {
				c.ClusterManager.WatcherBufferSize = 0
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.ClusterManager.WatcherBufferSize != 100 {
					t.Errorf("Expected WatcherBufferSize=100, got %d", c.ClusterManager.WatcherBufferSize)
				}
			},
		},
		{
			name: "RetryAttempts negative should be fixed",
			setup: func(c *LifecycleConfig) {
				c.ClusterManager.RetryAttempts = -1
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.ClusterManager.RetryAttempts != 3 {
					t.Errorf("Expected RetryAttempts=3, got %d", c.ClusterManager.RetryAttempts)
				}
			},
		},
		{
			name: "RetryAttempts zero is valid (no retry)",
			setup: func(c *LifecycleConfig) {
				c.ClusterManager.RetryAttempts = 0
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.ClusterManager.RetryAttempts != 0 {
					t.Errorf("Expected RetryAttempts=0 (unchanged), got %d", c.ClusterManager.RetryAttempts)
				}
			},
		},
		{
			name: "ValidationHardTimeout below floor clamps to max(30s, ValidationTimeout×6)",
			setup: func(c *LifecycleConfig) {
				// default ValidationTimeout=5s → floor = max(30s, 30s) = 30s
				c.ClusterManager.ValidationHardTimeout = 1 * time.Second
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.ClusterManager.ValidationHardTimeout != 30*time.Second {
					t.Errorf("Expected ValidationHardTimeout clamped to 30s, got %v", c.ClusterManager.ValidationHardTimeout)
				}
			},
		},
		{
			name: "ValidationHardTimeout above floor is preserved",
			setup: func(c *LifecycleConfig) {
				c.ClusterManager.ValidationHardTimeout = 5 * time.Minute
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.ClusterManager.ValidationHardTimeout != 5*time.Minute {
					t.Errorf("Expected ValidationHardTimeout preserved at 5m, got %v", c.ClusterManager.ValidationHardTimeout)
				}
			},
		},
		{
			name: "ValidationHardTimeout floor tracks raised ValidationTimeout",
			setup: func(c *LifecycleConfig) {
				// ValidationTimeout=10s → floor = max(30s, 60s) = 60s
				c.ClusterManager.ValidationTimeout = 10 * time.Second
				c.ClusterManager.ValidationHardTimeout = 40 * time.Second // below 60s floor
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.ClusterManager.ValidationHardTimeout != 60*time.Second {
					t.Errorf("Expected ValidationHardTimeout clamped to derived floor 60s, got %v", c.ClusterManager.ValidationHardTimeout)
				}
			},
		},
		{
			name: "MaxClientsPerCluster zero should be fixed",
			setup: func(c *LifecycleConfig) {
				c.ClientPool.MaxClientsPerCluster = 0
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.ClientPool.MaxClientsPerCluster != 10 {
					t.Errorf("Expected MaxClientsPerCluster=10, got %d", c.ClientPool.MaxClientsPerCluster)
				}
			},
		},
		{
			name: "CleanupInterval zero should be fixed",
			setup: func(c *LifecycleConfig) {
				c.ClientPool.CleanupInterval = 0
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.ClientPool.CleanupInterval != 5*time.Minute {
					t.Errorf("Expected CleanupInterval=5m, got %v", c.ClientPool.CleanupInterval)
				}
			},
		},
		{
			name: "BufferSize zero should be fixed",
			setup: func(c *LifecycleConfig) {
				c.Subscription.BufferSize = 0
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.Subscription.BufferSize != 1000 {
					t.Errorf("Expected BufferSize=1000, got %d", c.Subscription.BufferSize)
				}
			},
		},
		{
			name: "EventBufferSize zero should be fixed",
			setup: func(c *LifecycleConfig) {
				c.Subscription.EventBufferSize = 0
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.Subscription.EventBufferSize != 10000 {
					t.Errorf("Expected EventBufferSize=10000, got %d", c.Subscription.EventBufferSize)
				}
			},
		},
		{
			name: "FullResyncBatchSize zero should be fixed",
			setup: func(c *LifecycleConfig) {
				c.Subscription.FullResyncBatchSize = 0
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.Subscription.FullResyncBatchSize != 250 {
					t.Errorf("Expected FullResyncBatchSize=250, got %d", c.Subscription.FullResyncBatchSize)
				}
			},
		},
		{
			name: "MaxConcurrentSessions zero should be fixed",
			setup: func(c *LifecycleConfig) {
				c.Upload.MaxConcurrentSessions = 0
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.Upload.MaxConcurrentSessions != 10 {
					t.Errorf("Expected MaxConcurrentSessions=10, got %d", c.Upload.MaxConcurrentSessions)
				}
			},
		},
		{
			name: "Events MaxReconnectAttempts negative should be fixed",
			setup: func(c *LifecycleConfig) {
				c.Events.MaxReconnectAttempts = -1
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.Events.MaxReconnectAttempts != 5 {
					t.Errorf("Expected MaxReconnectAttempts=5, got %d", c.Events.MaxReconnectAttempts)
				}
			},
		},
		{
			name: "Events MaxReconnectAttempts zero is valid",
			setup: func(c *LifecycleConfig) {
				c.Events.MaxReconnectAttempts = 0
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.Events.MaxReconnectAttempts != 0 {
					t.Errorf("Expected MaxReconnectAttempts=0 (unchanged), got %d", c.Events.MaxReconnectAttempts)
				}
			},
		},
		{
			name: "ExecOutputBufferSize zero should be fixed",
			setup: func(c *LifecycleConfig) {
				c.Session.ExecOutputBufferSize = 0
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.Session.ExecOutputBufferSize != 4096 {
					t.Errorf("Expected ExecOutputBufferSize=4096, got %d", c.Session.ExecOutputBufferSize)
				}
			},
		},
		{
			name: "PortForwardPayloadBuffer zero should be fixed",
			setup: func(c *LifecycleConfig) {
				c.Session.PortForwardPayloadBuffer = 0
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.Session.PortForwardPayloadBuffer != 32768 {
					t.Errorf("Expected PortForwardPayloadBuffer=32768, got %d", c.Session.PortForwardPayloadBuffer)
				}
			},
		},
		{
			name: "Logs MaxReconnectAttempts negative should be fixed",
			setup: func(c *LifecycleConfig) {
				c.Logs.MaxReconnectAttempts = -1
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.Logs.MaxReconnectAttempts != 5 {
					t.Errorf("Expected MaxReconnectAttempts=5, got %d", c.Logs.MaxReconnectAttempts)
				}
			},
		},
		{
			name: "BulkSync validation cascades",
			setup: func(c *LifecycleConfig) {
				c.BulkSync.ChunkSize = -100 // Invalid
				c.BulkSync.MaxChunks = 0    // Invalid
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				// BulkSync.Validate() must fix the values
				if c.BulkSync.ChunkSize < 50 || c.BulkSync.ChunkSize > 5000 {
					t.Errorf("Expected ChunkSize in [50, 5000], got %d", c.BulkSync.ChunkSize)
				}
				if c.BulkSync.MaxChunks < 1 || c.BulkSync.MaxChunks > 1000 {
					t.Errorf("Expected MaxChunks in [1, 1000], got %d", c.BulkSync.MaxChunks)
				}
			},
		},
		{
			name: "Multiple invalid values fixed at once",
			setup: func(c *LifecycleConfig) {
				c.ClusterManager.ValidationWorkers = 0
				c.Subscription.BufferSize = -10
				c.ClientPool.MaxClientsPerCluster = -5
			},
			validate: func(t *testing.T, c *LifecycleConfig) {
				if c.ClusterManager.ValidationWorkers != 20 {
					t.Errorf("ValidationWorkers not fixed")
				}
				if c.Subscription.BufferSize != 1000 {
					t.Errorf("BufferSize not fixed")
				}
				if c.ClientPool.MaxClientsPerCluster != 10 {
					t.Errorf("MaxClientsPerCluster not fixed")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Start with default config
			config := DefaultLifecycleConfig()

			// Apply test setup
			tt.setup(config)

			// Call Validate
			err := config.Validate()
			if err != nil {
				t.Fatalf("Validate() returned error: %v", err)
			}

			// Verify fix
			tt.validate(t, config)
		})
	}
}

// TestLoadLifecycleConfigFromEnv_Validation checks that Validate is called automatically.
func TestLoadLifecycleConfigFromEnv_Validation(t *testing.T) {
	// Set an invalid ENV for the test
	t.Setenv("SCOUT_CLUSTER_VALIDATION_WORKERS", "0")
	t.Setenv("SCOUT_SUBSCRIPTION_BUFFER_SIZE", "-100")

	config := LoadLifecycleConfigFromEnv()

	// Validate must have fixed the values automatically
	if config.ClusterManager.ValidationWorkers != 20 {
		t.Errorf("Expected auto-fixed ValidationWorkers=20, got %d", config.ClusterManager.ValidationWorkers)
	}

	if config.Subscription.BufferSize != 1000 {
		t.Errorf("Expected auto-fixed BufferSize=1000, got %d", config.Subscription.BufferSize)
	}
}

// TestValidateBatchBufferRelationship checks the validation of the batch/buffer size ratio.
func TestValidateBatchBufferRelationship(t *testing.T) {
	tests := []struct {
		name                string
		bufferSize          int
		bulkChunkSize       int
		fullResyncBatch     int
		expectChunkWarning  bool
		expectResyncWarning bool
	}{
		{
			name:                "defaults are safe (chunk < buffer)",
			bufferSize:          1000,
			bulkChunkSize:       500,
			fullResyncBatch:     250,
			expectChunkWarning:  false,
			expectResyncWarning: false,
		},
		{
			name:                "chunk > buffer triggers warning",
			bufferSize:          200,
			bulkChunkSize:       500,
			fullResyncBatch:     100,
			expectChunkWarning:  true,
			expectResyncWarning: false,
		},
		{
			name:                "resync batch > buffer triggers warning",
			bufferSize:          200,
			bulkChunkSize:       100,
			fullResyncBatch:     300,
			expectChunkWarning:  false,
			expectResyncWarning: true,
		},
		{
			name:                "both > buffer triggers both warnings",
			bufferSize:          100,
			bulkChunkSize:       500,
			fullResyncBatch:     250,
			expectChunkWarning:  true,
			expectResyncWarning: true,
		},
		{
			name:                "equal values are safe (not strictly greater)",
			bufferSize:          500,
			bulkChunkSize:       500,
			fullResyncBatch:     500,
			expectChunkWarning:  false,
			expectResyncWarning: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := DefaultLifecycleConfig()
			config.Subscription.BufferSize = tt.bufferSize
			config.BulkSync.ChunkSize = tt.bulkChunkSize
			config.Subscription.FullResyncBatchSize = tt.fullResyncBatch

			// validateBatchBufferRelationship prints warnings to stderr;
			// we only check that the function does not panic and the logic is right
			chunkExceedsBuffer := config.BulkSync.ChunkSize > config.Subscription.BufferSize
			resyncExceedsBuffer := config.Subscription.FullResyncBatchSize > config.Subscription.BufferSize

			if chunkExceedsBuffer != tt.expectChunkWarning {
				t.Errorf("chunk warning: expected %v, got condition %v (chunk=%d, buffer=%d)",
					tt.expectChunkWarning, chunkExceedsBuffer,
					config.BulkSync.ChunkSize, config.Subscription.BufferSize)
			}

			if resyncExceedsBuffer != tt.expectResyncWarning {
				t.Errorf("resync warning: expected %v, got condition %v (resync=%d, buffer=%d)",
					tt.expectResyncWarning, resyncExceedsBuffer,
					config.Subscription.FullResyncBatchSize, config.Subscription.BufferSize)
			}

			// Validate must not fail
			err := config.Validate()
			if err != nil {
				t.Errorf("Validate() returned unexpected error: %v", err)
			}
		})
	}
}

// TestBatchBufferWarning_NoAutoFix checks that warnings do not change the values.
func TestBatchBufferWarning_NoAutoFix(t *testing.T) {
	config := DefaultLifecycleConfig()

	// Set "dangerous" values
	config.Subscription.BufferSize = 100
	config.BulkSync.ChunkSize = 500
	config.Subscription.FullResyncBatchSize = 300

	// Validate
	_ = config.Validate()

	// The values must NOT change (warning only, no auto-fix)
	if config.Subscription.BufferSize != 100 {
		t.Errorf("BufferSize should NOT be auto-fixed, got %d", config.Subscription.BufferSize)
	}
	if config.BulkSync.ChunkSize != 500 {
		t.Errorf("ChunkSize should NOT be auto-fixed, got %d", config.BulkSync.ChunkSize)
	}
	if config.Subscription.FullResyncBatchSize != 300 {
		t.Errorf("FullResyncBatchSize should NOT be auto-fixed, got %d", config.Subscription.FullResyncBatchSize)
	}
}
