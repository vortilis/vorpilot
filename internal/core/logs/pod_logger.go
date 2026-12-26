// Package logs - pod_logger.go
//
// PodLogger: the streaming API for the logs of one pod. Thread-safe, supports
// several clusters: the client is passed per stream (StreamConfig), not per
// logger.
//
//   - StreamLogs validates the request, finds the containers and starts one
//     containerStream goroutine for each (container_stream.go)
//   - LogStream: what the caller reads from; send and sendEvent wait for the
//     reader, so a slow one delays lines instead of losing them
package logs

import (
	"context"
	"fmt"
	"sync"
	"time"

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
	// Constants of the package, shorter in tests.
	retryUnit      time.Duration // the first pause between attempts (retryWait)
	deletedPodRest time.Duration
}

// NewPodLogger creates a new PodLogger with the given config.
// The client is passed through StreamConfig, not when creating the PodLogger.
// logger may be nil (optional dependency).
func NewPodLogger(logsConfig config.LogsConfig, logger *logpkg.Logger) *PodLogger {
	return &PodLogger{logsConfig: logsConfig, logger: logger, retryUnit: time.Second, deletedPodRest: deletedPodRest}
}

// StreamLogs starts streaming logs from a pod. The caller reads Output until it
// is closed, which happens once every container has ended or the stream was
// closed:
//
//	stream, err := logger.StreamLogs(ctx, config)
//	if err != nil {
//	    return err
//	}
//	defer stream.Close()
//	for line := range stream.Output {
//	    // Handle the log line
//	}
func (pl *PodLogger) StreamLogs(ctx context.Context, config StreamConfig) (*LogStream, error) {
	if err := validateStreamConfig(config); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	if config.Previous {
		config.Follow = false // a run that is over grows no more
	}
	pod := config.Pod
	if pod == nil {
		client, err := config.podClient(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to acquire logs client: %w", err)
		}
		pod, err = client.CoreV1().Pods(config.Namespace).Get(ctx, config.PodName, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to get pod info: %w", err)
		}
	}
	containers := podContainers(pod)
	if config.Container != "" {
		containers = []string{config.Container}
	}
	if len(containers) == 0 {
		return nil, fmt.Errorf("no containers found in pod %s/%s", config.Namespace, config.PodName)
	}

	streamCtx, cancel := context.WithCancel(ctx)
	stream := &LogStream{
		ID:     generateStreamID(),
		Config: config,
		Output: make(chan *LogLine, 100),
		cancel: cancel,
	}
	stream.reading.Store(int32(len(containers)))
	podSeen := time.Now()
	var wg sync.WaitGroup
	for _, name := range containers {
		container := &containerStream{
			logger: pl, stream: stream, name: name, pod: pod, podSeen: podSeen,
			nudge: make(chan struct{}, 1), wait: retryWait{unit: pl.retryUnit},
		}
		stream.nudges = append(stream.nudges, container.nudge)
		wg.Go(func() {
			if config.Follow {
				container.follow(streamCtx)
			} else {
				container.once(streamCtx)
			}
		})
	}
	go func() {
		wg.Wait()
		cancel()
		close(stream.Output)
	}()
	return stream, nil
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

// Close stops the stream. Output is closed when its goroutines have left.
func (ls *LogStream) Close() { ls.cancel() }

// PodChanged tells the containers that wait for something to look at the pod
// now instead of at their next turn.
func (ls *LogStream) PodChanged() {
	for _, nudge := range ls.nudges {
		select {
		case nudge <- struct{}{}:
		default:
		}
	}
}

// send hands a line on, waiting for the reader while the stream lives.
func (ls *LogStream) send(ctx context.Context, line *LogLine) bool {
	return sendLine(ctx, ls.Output, line)
}

// sendEvent hands an ERROR or CLOSED on. It tries at once first: when the
// stream is being stopped (a request with a time limit), the reader may still
// drain what is there.
func (ls *LogStream) sendEvent(ctx context.Context, line *LogLine) {
	select {
	case ls.Output <- line:
	default:
		sendLine(ctx, ls.Output, line)
	}
}

func sendLine(ctx context.Context, output chan<- *LogLine, line *LogLine) bool {
	select {
	case output <- line:
		return true
	case <-ctx.Done():
		return false
	}
}
