package logs

import (
	"context"
	"fmt"
	"time"

	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ControllerLogger provides an advanced API for streaming logs from all pods of a controller,
// with server-side multiplexing and timestamp ordering.
// The client is passed through ControllerStreamConfig to support multi-cluster.
type ControllerLogger struct {
	podLogger   *PodLogger
	multiplexer *LogMultiplexer
	logsConfig  config.LogsConfig
	logger      *logpkg.Logger
}

// NewControllerLogger creates a new ControllerLogger.
// The client is passed through ControllerStreamConfig, not at creation.
// logger may be nil (optional dependency).
func NewControllerLogger(logsConfig config.LogsConfig, logger *logpkg.Logger) *ControllerLogger {
	return &ControllerLogger{
		podLogger:   NewPodLogger(logsConfig, logger),
		multiplexer: NewLogMultiplexer(),
		logsConfig:  logsConfig,
		logger:      logger,
	}
}

// StreamLogs starts streaming logs from all pods of a controller.
// It uses a DynamicMultiplexer to auto-discover new pods.
func (cl *ControllerLogger) StreamLogs(ctx context.Context, config ControllerStreamConfig) (*MultiLogStream, error) {
	// Validation
	if err := validateControllerConfig(config); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	// Create the MultiLogStream
	streamCtx, cancel := context.WithCancel(ctx)
	multiStream := &MultiLogStream{
		ID:     generateStreamID(),
		Config: config,
		Output: make(chan *LogLine, 200), // Larger buffer for N pods
		Done:   make(chan struct{}),
		Error:  make(chan error, 10),
		cancel: cancel,
	}

	// Use the DynamicMultiplexer instead of static pod discovery
	resyncPeriod := config.PodWatcherResyncPeriod
	if resyncPeriod == 0 {
		resyncPeriod = 30 * time.Second // Default
	}
	dynamicMux, err := NewDynamicMultiplexer(
		config,
		cl.podLogger,
		multiStream.Output,
		multiStream.Done,
		multiStream.Error,
		resyncPeriod,
	)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("failed to create dynamic multiplexer: %w", err)
	}

	// Start the multiplexer
	if err := dynamicMux.Start(); err != nil {
		dynamicMux.Stop()
		cancel()
		return nil, fmt.Errorf("failed to start multiplexer: %w", err)
	}

	multiStream.dynamicMux = dynamicMux // Keep for cleanup

	// Goroutine for cleanup on context cancel
	go func() {
		<-streamCtx.Done()
		dynamicMux.Stop()
	}()

	return multiStream, nil
}

// validateControllerConfig validates the configuration.
func validateControllerConfig(config ControllerStreamConfig) error {
	if config.Client == nil {
		return fmt.Errorf("client is required")
	}
	if config.ClusterID == "" {
		return fmt.Errorf("cluster_id is required")
	}
	if config.Namespace == "" {
		return fmt.Errorf("namespace is required")
	}
	if config.ControllerType == "" {
		return fmt.Errorf("controller_type is required")
	}
	if config.ControllerName == "" {
		return fmt.Errorf("controller_name is required")
	}
	if config.Context == nil {
		return fmt.Errorf("context is required")
	}

	// Validate the controller type
	validTypes := map[string]bool{
		"Deployment":  true,
		"StatefulSet": true,
		"ReplicaSet":  true,
		"DaemonSet":   true,
		"Job":         true,
		"CronJob":     true,
	}
	if !validTypes[config.ControllerType] {
		return fmt.Errorf("unsupported controller type: %s", config.ControllerType)
	}

	return nil
}

// Close closes the MultiLogStream.
func (mls *MultiLogStream) Close() {
	mls.mu.Lock()
	defer mls.mu.Unlock()

	if mls.closed {
		return
	}

	// Stop the dynamic multiplexer
	if mls.dynamicMux != nil {
		mls.dynamicMux.Stop()
	}

	mls.cancel()
	mls.closed = true
}

// Stats returns the statistics of the MultiLogStream.
func (mls *MultiLogStream) Stats() StreamStats {
	mls.mu.RLock()
	defer mls.mu.RUnlock()

	// For the dynamic multiplexer, statistics are collected from the active pod streams
	if mls.dynamicMux != nil {
		mls.dynamicMux.podStreamsMutex.RLock()
		activePods := len(mls.dynamicMux.podStreams)

		var totalLines, totalBytes int64
		for _, entry := range mls.dynamicMux.podStreams {
			stats := entry.stream.Stats()
			totalLines += stats.LinesStreamed
			totalBytes += stats.BytesStreamed
		}
		mls.dynamicMux.podStreamsMutex.RUnlock()

		return StreamStats{
			LinesStreamed: totalLines,
			BytesStreamed: totalBytes,
			ActivePods:    activePods,
		}
	}

	return StreamStats{}
}
