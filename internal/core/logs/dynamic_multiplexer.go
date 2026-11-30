// Package logs - DynamicMultiplexer for multiplexing with dynamic add/remove of pod streams
//
// DynamicMultiplexer multiplexes logs from a dynamic set of pods.
// Unlike the static LogMultiplexer, it supports:
// - Dynamically adding new pods (scale up, rolling update)
// - Dynamically removing pods (scale down, termination)
// - POD_ADDED/POD_REMOVED events for client visibility
//
// It uses a PodWatcher for real-time pod discovery and a PodLogger
// for per-pod resilient streaming.
package logs

import (
	"context"
	"fmt"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
)

// DynamicMultiplexer multiplexes logs from a dynamic set of pods.
// It adds and removes pods on the fly through a PodWatcher.
type DynamicMultiplexer struct {
	config     ControllerStreamConfig
	podLogger  *PodLogger
	podWatcher *PodWatcher

	// Active pod streams (protected by mutex)
	podStreams      map[string]*podStreamEntry // pod name -> entry
	podStreamsMutex sync.RWMutex

	// Output channels
	output    chan *LogLine
	done      chan struct{}
	errorChan chan error

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// Protection from double Stop()
	stopOnce sync.Once
}

// NewDynamicMultiplexer creates a new DynamicMultiplexer.
func NewDynamicMultiplexer(
	config ControllerStreamConfig,
	podLogger *PodLogger,
	output chan *LogLine,
	done chan struct{},
	errorChan chan error,
	resyncPeriod time.Duration,
) (*DynamicMultiplexer, error) {
	ctx, cancel := context.WithCancel(config.Context)
	if config.ClientForAttempt != nil {
		current, err := config.ClientForAttempt(ctx)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("failed to acquire controller logs client: %w", err)
		}
		config.Client = current
	}

	// Create the PodWatcher
	podWatcher, err := NewPodWatcherWithClientProvider(
		ctx,
		config.Client,
		config.ClientForAttempt,
		config.CredentialMayRotate,
		config.Namespace,
		config.ControllerType,
		config.ControllerName,
		resyncPeriod,
	)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("failed to create pod watcher: %w", err)
	}
	podWatcher.SetUnavailableTimeout(podLogger.logsConfig.ReconnectTimeout)

	dm := &DynamicMultiplexer{
		config:     config,
		podLogger:  podLogger,
		podWatcher: podWatcher,
		podStreams: make(map[string]*podStreamEntry),
		output:     output,
		done:       done,
		errorChan:  errorChan,
		ctx:        ctx,
		cancel:     cancel,
	}

	// Set the callbacks for pod events
	podWatcher.SetCallbacks(
		dm.onPodAdded,
		dm.onPodUpdated,
		dm.onPodDeleted,
	)

	return dm, nil
}

// Start starts the multiplexer.
func (dm *DynamicMultiplexer) Start() error {
	// Start the pod watcher
	if err := dm.podWatcher.Start(); err != nil {
		return fmt.Errorf("failed to start pod watcher: %w", err)
	}
	go func() {
		select {
		case err := <-dm.podWatcher.Errors():
			select {
			case dm.errorChan <- err:
			case <-dm.ctx.Done():
			}
			dm.cancel()
		case <-dm.ctx.Done():
		}
	}()

	return nil
}

// Stop stops the multiplexer.
func (dm *DynamicMultiplexer) Stop() {
	dm.stopOnce.Do(func() {
		dm.cancel()

		// Stop the pod watcher
		dm.podWatcher.Stop()

		// Close all pod streams
		dm.podStreamsMutex.Lock()
		for podName, entry := range dm.podStreams {
			entry.cancelFunc()
			entry.stream.Close()
			delete(dm.podStreams, podName)
		}
		dm.podStreamsMutex.Unlock()

		// Wait for all goroutines to finish
		dm.wg.Wait()

		// Close the output channels
		close(dm.output)
		close(dm.done)
	})
}

// Pod lifecycle callbacks

// onPodAdded is called when a new pod appears.
func (dm *DynamicMultiplexer) onPodAdded(pod *corev1.Pod) {
	// Check that the pod is in a suitable state
	if !dm.shouldStreamPod(pod) {
		return
	}

	// Check that this pod is not streaming yet
	dm.podStreamsMutex.RLock()
	_, exists := dm.podStreams[pod.Name]
	dm.podStreamsMutex.RUnlock()

	if exists {
		return // Already streaming
	}

	// Add the pod stream
	if err := dm.addPodStream(pod); err != nil {
		// Send the error to the error channel (non-blocking)
		select {
		case dm.errorChan <- fmt.Errorf("failed to add pod %s: %w", pod.Name, err):
		default:
		}
		return
	}

	// Send the POD_ADDED event to the client
	dm.sendPodLifecycleEvent(pod.Name, EventTypePodAdded, "New pod discovered")
}

// onPodUpdated is called when a pod is updated.
func (dm *DynamicMultiplexer) onPodUpdated(oldPod, newPod *corev1.Pod) {
	// IMPORTANT: check DeletionTimestamp SEPARATELY from the phase change
	// On graceful deletion DeletionTimestamp is set while the phase is still Running
	if newPod.DeletionTimestamp != nil && oldPod.DeletionTimestamp == nil {
		dm.removePodStream(newPod.Name, "Pod terminating")
		return
	}

	// Check for a change in the pod phase
	if oldPod.Status.Phase != newPod.Status.Phase {
		// If it became running → add the stream (if not there yet)
		if newPod.Status.Phase == corev1.PodRunning {
			dm.onPodAdded(newPod)
		}
	}

	// NOTE: Container restarts handled automatically by PodLogger (resilient reconnect)
}

// onPodDeleted is called when a pod is deleted.
func (dm *DynamicMultiplexer) onPodDeleted(pod *corev1.Pod) {
	dm.removePodStream(pod.Name, "Pod deleted")
}

// addPodStream adds a new pod stream to the multiplexer.
func (dm *DynamicMultiplexer) addPodStream(pod *corev1.Pod) error {
	// Create the context for this pod stream
	podCtx, podCancel := context.WithCancel(dm.ctx)

	// Determine container to stream
	// Priority: LogOptions.Container > ContainerFilter
	container := dm.config.LogOptions.Container
	if container == "" && dm.config.ContainerFilter != "" {
		// Use ContainerFilter as exact container name
		// (ContainerFilter from UI is exact name from dropdown, not regex)
		container = dm.config.ContainerFilter
	}

	// Create the stream config
	streamConfig := StreamConfig{
		Client:              dm.config.Client,
		ClientForAttempt:    dm.config.ClientForAttempt,
		CredentialMayRotate: dm.config.CredentialMayRotate,
		ClusterID:           dm.config.ClusterID,
		Namespace:           pod.Namespace,
		PodName:             pod.Name,
		Container:           container,
		TailLines:           dm.config.LogOptions.TailLines,
		Follow:              dm.config.LogOptions.Follow,
		Timestamps:          dm.config.LogOptions.Timestamps,
		SinceTime:           dm.config.LogOptions.SinceTime,
		SinceSeconds:        dm.config.LogOptions.SinceSeconds,
		LimitBytes:          dm.config.LogOptions.LimitBytes,
		Previous:            dm.config.LogOptions.Previous,
		IncludePrevious:     dm.config.LogOptions.IncludePrevious, // otherwise the controller path silently skips the dump
		Context:             podCtx,
	}

	// Create the pod stream through the PodLogger (with the resilient wrapper)
	stream, err := dm.podLogger.StreamLogs(podCtx, streamConfig)
	if err != nil {
		podCancel()
		return fmt.Errorf("failed to create stream: %w", err)
	}

	// Add to the map
	entry := &podStreamEntry{
		podName:    pod.Name,
		stream:     stream,
		cancelFunc: podCancel,
		startedAt:  time.Now(),
	}

	dm.podStreamsMutex.Lock()
	dm.podStreams[pod.Name] = entry
	dm.podStreamsMutex.Unlock()

	// Start a goroutine that reads from the stream and proxies to the output
	dm.wg.Add(1)
	go dm.streamPodLogs(entry)

	return nil
}

// removePodStream removes a pod stream from the multiplexer.
func (dm *DynamicMultiplexer) removePodStream(podName string, reason string) {
	dm.podStreamsMutex.Lock()
	entry, exists := dm.podStreams[podName]
	if !exists {
		dm.podStreamsMutex.Unlock()
		return
	}
	delete(dm.podStreams, podName)
	dm.podStreamsMutex.Unlock()

	// Close the stream
	entry.cancelFunc()
	entry.stream.Close()

	// Send the POD_REMOVED event
	dm.sendPodLifecycleEvent(podName, EventTypePodRemoved, reason)
}

// streamPodLogs reads from the pod stream and proxies to the output.
func (dm *DynamicMultiplexer) streamPodLogs(entry *podStreamEntry) {
	defer dm.wg.Done()

	for {
		select {
		case <-dm.ctx.Done():
			return

		case line, ok := <-entry.stream.Output:
			if !ok {
				// Stream closed
				return
			}
			if !dm.forwardPodLine(line) {
				return
			}

		case <-entry.stream.Done:
			// PodLogger closes Output before Done. Drain buffered terminal events
			// even when select chooses Done first; the controller RPC uses CLOSED
			// to end a failed aggregate and let the frontend resubscribe.
			for line := range entry.stream.Output {
				if !dm.forwardPodLine(line) {
					return
				}
			}
			return
		}
	}
}

func (dm *DynamicMultiplexer) forwardPodLine(line *LogLine) bool {
	if line.EventType == EventTypeError || line.EventType == EventTypeClosed || line.EventType == EventTypeReconnected {
		// Control events must not disappear behind a full log buffer: a lost
		// CLOSED(TIMEOUT) would leave the aggregate open but permanently silent.
		select {
		case dm.output <- line:
			return true
		case <-dm.ctx.Done():
			return false
		}
	}
	select {
	case dm.output <- line:
		return true
	case <-dm.ctx.Done():
		return false
	case <-time.After(100 * time.Millisecond):
		return true // Best-effort log line; preserve existing overload behavior.
	}
}

// shouldStreamPod checks that the pod is suitable for streaming.
func (dm *DynamicMultiplexer) shouldStreamPod(pod *corev1.Pod) bool {
	// Check the pod phase
	switch pod.Status.Phase {
	case corev1.PodRunning:
		return true
	case corev1.PodPending:
		// Pending pods may become running soon
		return dm.config.IncludeTerminated // If the option is on
	case corev1.PodSucceeded, corev1.PodFailed:
		// Terminated pods → only if the option is on
		return dm.config.IncludeTerminated
	default:
		return false
	}
}

// sendPodLifecycleEvent sends a lifecycle event to the output.
// Lifecycle events are critical for the client - a blocking send with a long timeout is used.
func (dm *DynamicMultiplexer) sendPodLifecycleEvent(
	podName string,
	eventType EventType,
	reason string,
) {
	// Count the current number of pods
	dm.podStreamsMutex.RLock()
	totalPods := len(dm.podStreams)
	dm.podStreamsMutex.RUnlock()

	event := &LogLine{
		Timestamp: time.Now(),
		PodName:   podName,
		Namespace: dm.config.Namespace,
		EventType: eventType,
		Message:   reason,
		PodLifecycle: &PodLifecycleInfo{
			PodName:   podName,
			Reason:    reason,
			TotalPods: int32(totalPods),
			Timestamp: time.Now(),
		},
	}

	// Lifecycle events are critical - a blocking send with a long timeout.
	// Unlike log lines, lifecycle events must NOT be lost
	select {
	case dm.output <- event:
		// Successfully sent
	case <-dm.ctx.Done():
		// Context cancelled, stop trying
	case <-time.After(5 * time.Second):
		// Timeout - log warning but don't block forever
		// This should rarely happen if client is reading properly
	}
}
