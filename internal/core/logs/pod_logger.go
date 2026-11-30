// Package logs - pod_logger.go
//
// PodLogger — simple streaming API for pod logs. Thread-safe, supports
// multi-cluster via StreamConfig (client passed per-stream, not
// per-logger).
//
// Base streaming pipeline:
//  1. StreamLogs validates config, fetches container list, launches one
//     streamContainerLogsResilient goroutine per container
//  2. streamContainerLogs opens the K8s GetLogs stream, scans output, and
//     forwards LogLine to stream.Output with idle-timeout detection
//  3. getContainers / buildLogOptions / parseLogLine / validateStreamConfig
//     / generateStreamID — utility helpers
//  4. LogStream methods (Close, close, incrementStats, Stats) — stream
//     lifecycle and stats
//
// Resilience layer (streamContainerLogsResilient + reconnect/classify/
// error-event senders) lives in pod_logger_resilience.go.
package logs

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// PodLogger provides a simple API for streaming logs from one pod.
// Thread-safe, can be used from several goroutines.
// The client is passed through StreamConfig to support multi-cluster.
type PodLogger struct {
	logsConfig config.LogsConfig
	logger     *logpkg.Logger
}

type scanResult struct {
	text string
}

// NewPodLogger creates a new PodLogger with the given config.
// The client is passed through StreamConfig, not when creating the PodLogger.
// logger may be nil (optional dependency).
func NewPodLogger(logsConfig config.LogsConfig, logger *logpkg.Logger) *PodLogger {
	return &PodLogger{
		logsConfig: logsConfig,
		logger:     logger,
	}
}

// StreamLogs starts streaming logs from a pod.
// It returns a LogStream that must be read from the Output channel.
//
// Example usage:
//
//	stream, err := logger.StreamLogs(ctx, config)
//	if err != nil {
//	    return err
//	}
//	defer stream.Close()
//
//	for {
//	    select {
//	    case line := <-stream.Output:
//	        // Handle the log line
//	    case err := <-stream.Error:
//	        // Handle the error
//	    case <-stream.Done:
//	        return nil
//	    }
//	}
func (pl *PodLogger) StreamLogs(ctx context.Context, config StreamConfig) (*LogStream, error) {
	// Validate the configuration
	if err := validateStreamConfig(config); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	client, err := config.currentClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to acquire logs client: %w", err)
	}
	config.Client = client

	// Create a cancellable context
	streamCtx, cancel := context.WithCancel(ctx)

	stream := &LogStream{
		ID:          generateStreamID(),
		Config:      config,
		Output:      make(chan *LogLine, 100), // Buffered channel
		Done:        make(chan struct{}),
		Error:       make(chan error, 10), // Larger buffer for multiple errors
		Reconnected: make(chan int, 5),    // Reconnect notifications
		cancel:      cancel,
		reconnectState: &reconnectState{
			enabled:     config.Follow, // Auto-reconnect only in follow mode
			maxAttempts: pl.logsConfig.MaxReconnectAttempts,
			timeout:     pl.logsConfig.ReconnectTimeout,
		},
	}

	// If no container is given, get the list of all containers
	containers, err := pl.getContainers(ctx, config)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("failed to get containers: %w", err)
	}

	// Get the pod information for metadata
	pod, err := config.Client.CoreV1().Pods(config.Namespace).Get(ctx, config.PodName, metav1.GetOptions{})
	if err != nil {
		cancel()
		return nil, fmt.Errorf("failed to get pod info: %w", err)
	}

	// Start a goroutine for each container
	var wg sync.WaitGroup
	for _, container := range containers {
		wg.Add(1)
		go func(containerName string) {
			defer wg.Done()
			// The resilient wrapper, not a direct streamContainerLogs
			pl.streamContainerLogsResilient(streamCtx, stream, pod, containerName)
		}(container)
	}

	// Goroutine that closes the stream once all containers finish
	go func() {
		wg.Wait()
		stream.close()
	}()

	return stream, nil
}

// streamContainerLogs reads the logs of one container.
// It returns an error if the stream was interrupted (for the reconnect logic).
func (pl *PodLogger) streamContainerLogs(ctx context.Context, stream *LogStream, pod *corev1.Pod, containerName string, reconnected bool, attempt int) error {
	client, err := stream.Config.currentClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to acquire logs client: %w", err)
	}
	// Build the options for GetLogs
	opts := pl.buildLogOptions(stream.Config, containerName)

	// IMPORTANT: create a new context WITHOUT a deadline for the K8s GetLogs call.
	// context.WithoutCancel() would avoid inheriting the deadline,
	// but we react to cancellation through a manual check instead.
	// A background context for the K8s request (no timeout), with our own cancellation
	logCtx, logCancel := context.WithCancel(context.Background())
	defer logCancel()

	// Goroutine that watches the parent context and cancels the log context
	go func() {
		select {
		case <-ctx.Done():
			logCancel()
		case <-logCtx.Done():
		}
	}()

	// Get the stream from the K8s API with the new context
	req := client.CoreV1().Pods(stream.Config.Namespace).GetLogs(stream.Config.PodName, opts)
	logStream, err := req.Stream(logCtx)
	if err != nil {
		return fmt.Errorf("failed to open log stream for container %s: %w", containerName, err)
	}
	defer func() {
		pl.reportLogStreamClose(ctx, stream, containerName, logStream)
	}()
	if reconnected && !pl.sendReconnectedEvent(ctx, stream, pod, containerName, attempt) {
		return nil
	}

	// Read line by line
	scanner := bufio.NewScanner(logStream)

	// Enlarge the buffer for large log lines (default 64KB, raised to 1MB).
	// maxScanTokenSize is a shared package-level constant (see pod_logger_resilience.go).
	buf := make([]byte, maxScanTokenSize)
	scanner.Buffer(buf, maxScanTokenSize)

	scanChan := scanLogLines(ctx, scanner)
	return pl.forwardScannedLines(ctx, stream, pod, containerName, scanner, scanChan)
}

func (pl *PodLogger) reportLogStreamClose(
	ctx context.Context,
	stream *LogStream,
	containerName string,
	logStream io.Closer,
) {
	closeErr := logStream.Close()
	if closeErr == nil || ctx.Err() != nil {
		return
	}
	select {
	case stream.Error <- fmt.Errorf("failed to close log stream for container %s: %w", containerName, closeErr):
	default:
	}
}

func scanLogLines(ctx context.Context, scanner *bufio.Scanner) <-chan scanResult {
	scanChan := make(chan scanResult, 1)
	go func() {
		defer close(scanChan)
		for scanner.Scan() {
			select {
			case scanChan <- scanResult{text: scanner.Text()}:
			case <-ctx.Done():
				return
			}
		}
	}()
	return scanChan
}

func (pl *PodLogger) forwardScannedLines(
	ctx context.Context,
	stream *LogStream,
	pod *corev1.Pod,
	containerName string,
	scanner *bufio.Scanner,
	scanChan <-chan scanResult,
) error {
	for {
		select {
		case result, ok := <-scanChan:
			if !ok {
				if err := scanner.Err(); err != nil && err != io.EOF {
					return fmt.Errorf("scanner error for container %s: %w", containerName, err)
				}
				return nil
			}
			if !pl.forwardLogLine(ctx, stream, pod, containerName, result.text) {
				return nil
			}
		case <-time.After(pl.logsConfig.IdleTimeout):
			return fmt.Errorf("no log data received for %v (stream idle timeout)", pl.logsConfig.IdleTimeout)
		case <-ctx.Done():
			return nil
		}
	}
}

func (pl *PodLogger) forwardLogLine(
	ctx context.Context,
	stream *LogStream,
	pod *corev1.Pod,
	containerName string,
	text string,
) bool {
	timestamp, message := parseLogLine(text, stream.Config.Timestamps)
	line := &LogLine{
		Timestamp:     timestamp,
		PodName:       pod.Name,
		ContainerName: containerName,
		Namespace:     pod.Namespace,
		Message:       message,
		Stream:        "stdout",
		NodeName:      pod.Spec.NodeName,
		PodPhase:      pod.Status.Phase,
	}
	select {
	case stream.Output <- line:
		stream.incrementStats(int64(len(message)))
		if stream.reconnectState != nil {
			stream.reconnectState.reset()
		}
		return true
	case <-ctx.Done():
		return false
	}
}

// getContainers returns the list of containers to stream.
func (pl *PodLogger) getContainers(ctx context.Context, config StreamConfig) ([]string, error) {
	if config.Container != "" {
		return []string{config.Container}, nil
	}

	// Get the pod for the container list
	pod, err := config.Client.CoreV1().Pods(config.Namespace).Get(ctx, config.PodName, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}

	// Collect the names of all containers
	var containers []string
	for _, c := range pod.Spec.Containers {
		containers = append(containers, c.Name)
	}
	for _, c := range pod.Spec.InitContainers {
		containers = append(containers, c.Name)
	}

	if len(containers) == 0 {
		return nil, fmt.Errorf("no containers found in pod %s/%s", config.Namespace, config.PodName)
	}

	return containers, nil
}

// buildLogOptions creates PodLogOptions from a StreamConfig.
//
// IMPORTANT: TailLines is ignored if Follow=true, because the K8s API
// closes the stream after sending the tail lines (known API behaviour).
// In Follow mode SinceSeconds is used as an alternative.
func (pl *PodLogger) buildLogOptions(config StreamConfig, container string) *corev1.PodLogOptions {
	opts := &corev1.PodLogOptions{
		Container:  container,
		Follow:     config.Follow,
		Timestamps: config.Timestamps,
		Previous:   config.Previous,
	}

	// TailLines is NOT compatible with Follow=true - K8s closes the stream after the tail lines.
	// Ignore TailLines in follow mode
	if config.TailLines > 0 && !config.Follow {
		opts.TailLines = &config.TailLines
	}

	if config.SinceSeconds != nil {
		opts.SinceSeconds = config.SinceSeconds
	}

	if config.SinceTime != nil {
		t := metav1.NewTime(*config.SinceTime)
		opts.SinceTime = &t
	}

	if config.LimitBytes != nil {
		opts.LimitBytes = config.LimitBytes
	}

	return opts
}

// parseLogLine parses the timestamp from a log line if enabled.
// K8s format: "2024-01-15T10:30:45.123456789Z message text"
func parseLogLine(line string, hasTimestamp bool) (time.Time, string) {
	if !hasTimestamp {
		return time.Now(), line
	}

	// Find the space after the timestamp
	idx := strings.IndexByte(line, ' ')
	if idx == -1 {
		// No space, the whole line is the message
		return time.Now(), line
	}

	timestampStr := line[:idx]
	message := line[idx+1:]

	// Parse the RFC3339Nano timestamp
	timestamp, err := time.Parse(time.RFC3339Nano, timestampStr)
	if err != nil {
		// Could not parse, use the current time
		return time.Now(), line
	}

	return timestamp, message
}

// validateStreamConfig validates the configuration.
func validateStreamConfig(config StreamConfig) error {
	if config.Client == nil {
		return fmt.Errorf("client is required")
	}
	if config.ClusterID == "" {
		return fmt.Errorf("cluster_id is required")
	}
	if config.Namespace == "" {
		return fmt.Errorf("namespace is required")
	}
	if config.PodName == "" {
		return fmt.Errorf("pod_name is required")
	}
	if config.Context == nil {
		return fmt.Errorf("context is required")
	}
	return nil
}

// generateStreamID generates a unique stream ID.
func generateStreamID() string {
	return fmt.Sprintf("log-stream-%d", time.Now().UnixNano())
}

// Close closes the LogStream.
func (ls *LogStream) Close() {
	ls.mu.Lock()
	defer ls.mu.Unlock()

	if ls.closed {
		return
	}

	ls.cancel()
	ls.closed = true
}

// close is the internal method that finalizes the stream.
func (ls *LogStream) close() {
	ls.mu.Lock()
	defer ls.mu.Unlock()

	if ls.closed {
		return
	}

	close(ls.Output)
	close(ls.Done)
	ls.closed = true
}

// incrementStats updates the statistics.
func (ls *LogStream) incrementStats(bytes int64) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	ls.linesStreamed++
	ls.bytesStreamed += bytes
}

// Stats returns the stream statistics.
func (ls *LogStream) Stats() StreamStats {
	ls.mu.RLock()
	defer ls.mu.RUnlock()

	return StreamStats{
		LinesStreamed: ls.linesStreamed,
		BytesStreamed: ls.bytesStreamed,
	}
}
