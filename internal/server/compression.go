package server

import (
	"compress/gzip"
	"fmt"
	"io"
	"strings"
	"sync"

	"google.golang.org/grpc/encoding"
	_ "google.golang.org/grpc/encoding/gzip" // Import the standard gzip support

	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// CompressionManager manages the gRPC compressors.
type CompressionManager struct {
	config *config.CompressionConfig
	logger *logpkg.Logger

	// Compression statistics
	stats CompressionStats
	mutex sync.RWMutex
}

// CompressionStats holds compression statistics.
type CompressionStats struct {
	CompressedBytes   int64   // Number of compressed bytes
	UncompressedBytes int64   // Number of uncompressed bytes
	CompressionRatio  float64 // Compression ratio
	RequestCount      int64   // Number of requests with compression
}

// CustomGzipCompressor is a gzip compressor with a configurable level.
type CustomGzipCompressor struct {
	level int
}

// Name returns the compressor name.
func (c *CustomGzipCompressor) Name() string {
	return "gzip"
}

// Compress compresses data.
func (c *CustomGzipCompressor) Compress(w io.Writer) (io.WriteCloser, error) {
	writer, err := gzip.NewWriterLevel(w, c.level)
	if err != nil {
		return nil, fmt.Errorf("failed to create gzip writer: %w", err)
	}
	return writer, nil
}

// Decompress decompresses data.
func (c *CustomGzipCompressor) Decompress(r io.Reader) (io.Reader, error) {
	reader, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("failed to create gzip reader: %w", err)
	}
	return reader, nil
}

// NewCompressionManager creates a new compression manager.
func NewCompressionManager(cfg *config.CompressionConfig, logger *logpkg.Logger) *CompressionManager {
	if cfg == nil {
		// Default configuration - compression is on
		cfg = &config.CompressionConfig{
			Enabled: true,
			Type:    "gzip",
			Level:   6,
		}
	}

	cm := &CompressionManager{
		config: cfg,
		logger: logger,
		stats:  CompressionStats{},
	}

	if cfg.Enabled {
		cm.registerCompressors()
	}

	return cm
}

// registerCompressors registers the compressors in gRPC.
func (cm *CompressionManager) registerCompressors() {
	switch strings.ToLower(cm.config.Type) {
	case "gzip":
		// Register the custom gzip compressor with a configurable level
		compressor := &CustomGzipCompressor{level: cm.config.Level}
		encoding.RegisterCompressor(compressor)

		cm.logger.TypedInfof(logpkg.LogTypeGRPC,
			"Registered gzip compressor with level %d", cm.config.Level)

	default:
		cm.logger.TypedWarnf(logpkg.LogTypeGRPC,
			"Unsupported compression type: %s, using gzip", cm.config.Type)

		// Use standard gzip
		compressor := &CustomGzipCompressor{level: 6}
		encoding.RegisterCompressor(compressor)
	}
}

// IsEnabled returns true if compression is enabled.
func (cm *CompressionManager) IsEnabled() bool {
	return cm.config.Enabled
}

// GetType returns the compression type.
func (cm *CompressionManager) GetType() string {
	if !cm.config.Enabled {
		return "none"
	}
	return cm.config.Type
}

// GetLevel returns the compression level.
func (cm *CompressionManager) GetLevel() int {
	return cm.config.Level
}

// UpdateStats updates the compression statistics.
func (cm *CompressionManager) UpdateStats(compressedSize, uncompressedSize int64) {
	cm.mutex.Lock()
	defer cm.mutex.Unlock()

	cm.stats.CompressedBytes += compressedSize
	cm.stats.UncompressedBytes += uncompressedSize
	cm.stats.RequestCount++

	// Compute the compression ratio
	if cm.stats.UncompressedBytes > 0 {
		cm.stats.CompressionRatio = float64(cm.stats.CompressedBytes) / float64(cm.stats.UncompressedBytes)
	}

	// Log the statistics every 100 requests
	if cm.stats.RequestCount%100 == 0 {
		cm.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]interface{}{
			"requests_count":     cm.stats.RequestCount,
			"compressed_bytes":   cm.stats.CompressedBytes,
			"uncompressed_bytes": cm.stats.UncompressedBytes,
			"compression_ratio":  cm.stats.CompressionRatio,
			"compression_type":   cm.config.Type,
			"compression_level":  cm.config.Level,
		}).Info("Compression statistics")
	}
}

// GetStats returns the current compression statistics.
func (cm *CompressionManager) GetStats() CompressionStats {
	cm.mutex.RLock()
	defer cm.mutex.RUnlock()
	return cm.stats
}

// ResetStats resets the statistics.
func (cm *CompressionManager) ResetStats() {
	cm.mutex.Lock()
	defer cm.mutex.Unlock()
	cm.stats = CompressionStats{}
	cm.logger.TypedInfo(logpkg.LogTypeGRPC, "Compression statistics reset")
}

// ValidateCompressionConfig validates the compression configuration.
func ValidateCompressionConfig(config *config.CompressionConfig) error {
	if !config.Enabled {
		return nil
	}

	// Check the compression type
	switch strings.ToLower(config.Type) {
	case "gzip", "deflate":
		// Supported types
	default:
		return fmt.Errorf("unsupported compression type: %s", config.Type)
	}

	// Check the gzip compression level
	if strings.ToLower(config.Type) == "gzip" {
		if config.Level < 1 || config.Level > 9 {
			return fmt.Errorf("invalid gzip compression level: %d (must be 1-9)", config.Level)
		}
	}

	return nil
}
