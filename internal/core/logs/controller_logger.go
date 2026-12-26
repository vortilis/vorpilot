package logs

import (
	"context"
	"fmt"
	"time"

	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ControllerLogger provides an advanced API for streaming logs from all pods of a controller.
// The lines of one container keep their order; the client orders the containers among themselves.
// The client is passed through ControllerStreamConfig to support multi-cluster.
type ControllerLogger struct {
	podLogger *PodLogger
}

// NewControllerLogger creates a new ControllerLogger.
// The client is passed through ControllerStreamConfig, not at creation.
// logger may be nil (optional dependency).
func NewControllerLogger(logsConfig config.LogsConfig, logger *logpkg.Logger) *ControllerLogger {
	return &ControllerLogger{podLogger: NewPodLogger(logsConfig, logger)}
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
		Error:  make(chan error, 1),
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

// Close stops the stream and closes its Output. It may be called repeatedly.
func (mls *MultiLogStream) Close() {
	mls.cancel()
	mls.dynamicMux.Stop()
}
