// Package config provides the BuffConn (embedded mode) configuration parameters.
package config

// BuffConnConfig holds the settings for embedded mode (in-memory gRPC communication).
//
// Embedded mode uses bufconn instead of TCP for gRPC communication,
// which removes network overhead and simplifies the lifecycle for desktop applications.
type BuffConnConfig struct {
	// BufferSize sets the size of the in-memory buffer for buffconn (bytes).
	//
	// Default: 10MB (10485760 bytes)
	// ENV: SCOUT_BUFFCONN_BUFFER_SIZE
	//
	// Sizing recommendations:
	// - Desktop apps: 10-20MB (the default fits)
	// - Integration tests: 1-5MB (a smaller buffer for fast tests)
	// - High-throughput: 50-100MB (for streaming large volumes)
	//
	// NOTE: Buffconn uses natural backpressure (server.Send() blocks),
	// so a buffer overflow does not lose data, it only causes backpressure.
	BufferSize int `json:"buffer_size"`
}

// DefaultBuffConnConfig returns the default BuffConn configuration.
func DefaultBuffConnConfig() *BuffConnConfig {
	return &BuffConnConfig{
		BufferSize: 10 * 1024 * 1024, // 10MB
	}
}

// LoadBuffConnConfigFromEnv loads the BuffConn configuration from environment variables.
func LoadBuffConnConfigFromEnv() *BuffConnConfig {
	return loadBuffConnConfigFrom(processEnv())
}

func loadBuffConnConfigFrom(env envSource) *BuffConnConfig {
	config := DefaultBuffConnConfig()

	// BufferSize (int, bytes)
	if size := env.getEnvInt("SCOUT_BUFFCONN_BUFFER_SIZE", 0); size > 0 {
		config.BufferSize = size
	}

	return config
}
