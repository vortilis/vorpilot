package config

import (
	"os"
	"testing"
)

func TestDefaultBuffConnConfig(t *testing.T) {
	cfg := DefaultBuffConnConfig()

	// Verify default buffer size is 10MB
	expectedSize := 10 * 1024 * 1024 // 10MB
	if cfg.BufferSize != expectedSize {
		t.Errorf("DefaultBuffConnConfig().BufferSize = %d, want %d", cfg.BufferSize, expectedSize)
	}
}

func TestLoadBuffConnConfigFromEnv(t *testing.T) {
	tests := []struct {
		name         string
		envValue     string
		expectedSize int
		shouldUseDef bool
	}{
		{
			name:         "default when env not set",
			envValue:     "",
			expectedSize: 10 * 1024 * 1024,
			shouldUseDef: true,
		},
		{
			name:         "custom buffer size from env",
			envValue:     "5242880", // 5MB
			expectedSize: 5242880,
			shouldUseDef: false,
		},
		{
			name:         "large buffer size",
			envValue:     "104857600", // 100MB
			expectedSize: 104857600,
			shouldUseDef: false,
		},
		{
			name:         "invalid env value uses default",
			envValue:     "invalid",
			expectedSize: 10 * 1024 * 1024,
			shouldUseDef: true,
		},
		{
			name:         "negative value uses default",
			envValue:     "-1",
			expectedSize: 10 * 1024 * 1024,
			shouldUseDef: true,
		},
		{
			name:         "zero value uses default",
			envValue:     "0",
			expectedSize: 10 * 1024 * 1024,
			shouldUseDef: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Set env variable
			if tt.envValue != "" {
				_ = os.Setenv("SCOUT_BUFFCONN_BUFFER_SIZE", tt.envValue)
				defer func() { _ = os.Unsetenv("SCOUT_BUFFCONN_BUFFER_SIZE") }()
			} else {
				_ = os.Unsetenv("SCOUT_BUFFCONN_BUFFER_SIZE")
			}

			// Load config
			cfg := LoadBuffConnConfigFromEnv()

			// Verify buffer size
			if cfg.BufferSize != tt.expectedSize {
				t.Errorf("LoadBuffConnConfigFromEnv().BufferSize = %d, want %d", cfg.BufferSize, tt.expectedSize)
			}
		})
	}
}

func TestLoadBuffConnConfigFromEnv_MultipleLoads(t *testing.T) {
	// Test that multiple loads with different env values work correctly

	// First load with 5MB
	_ = os.Setenv("SCOUT_BUFFCONN_BUFFER_SIZE", "5242880")
	cfg1 := LoadBuffConnConfigFromEnv()
	_ = os.Unsetenv("SCOUT_BUFFCONN_BUFFER_SIZE")

	if cfg1.BufferSize != 5242880 {
		t.Errorf("First load: BufferSize = %d, want 5242880", cfg1.BufferSize)
	}

	// Second load with default (no env)
	cfg2 := LoadBuffConnConfigFromEnv()
	if cfg2.BufferSize != 10*1024*1024 {
		t.Errorf("Second load: BufferSize = %d, want %d", cfg2.BufferSize, 10*1024*1024)
	}

	// Third load with 1MB
	_ = os.Setenv("SCOUT_BUFFCONN_BUFFER_SIZE", "1048576")
	cfg3 := LoadBuffConnConfigFromEnv()
	_ = os.Unsetenv("SCOUT_BUFFCONN_BUFFER_SIZE")

	if cfg3.BufferSize != 1048576 {
		t.Errorf("Third load: BufferSize = %d, want 1048576", cfg3.BufferSize)
	}
}
