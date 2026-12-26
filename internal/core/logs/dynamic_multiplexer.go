// Package logs - dynamic_multiplexer.go
//
// DynamicMultiplexer merges the logs of a controller's pods as they come and
// go: scale up and down, rolling updates, replaced pods of a StatefulSet.
//
//   - PodWatcher reports the pods in order. A callback only notes the change;
//     each pod has one goroutine that reads its stream and sends its events.
//   - Every send waits for the reader. A slow client delays lines, it does not
//     lose them.
//   - A deleted pod is read to its end first; its POD_REMOVED follows the last
//     line. A pod of the same name is opened after that.
//   - The pods found at the start share firstLines, so that a large controller
//     does not send the tail of every container at once.
package logs

import (
	"context"
	"fmt"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
)

const (
	// firstLines is how many lines the pods found at the start may send
	// together; minFirstLines of each container are sent however many there are.
	firstLines    = 20_000
	minFirstLines = 20
	// deletedPodRest is how long a deleted pod may stay silent before its
	// stream is ended: the last lines are still on their way.
	deletedPodRest = 5 * time.Second
)

// DynamicMultiplexer multiplexes logs from a dynamic set of pods.
type DynamicMultiplexer struct {
	config     ControllerStreamConfig
	podLogger  *PodLogger
	podWatcher *PodWatcher

	mu      sync.Mutex
	pods    map[string]*podEntry // pod name -> entry
	started bool                 // the first list is complete, the pods are being read

	output    chan *LogLine
	errorChan chan error

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// Protection from double Stop()
	stopOnce sync.Once
}

// podEntry is one pod of the controller, from its discovery to its POD_REMOVED.
type podEntry struct {
	pod  *corev1.Pod
	tail int64
	gone chan struct{} // closed when the pod was deleted

	// Guarded by DynamicMultiplexer.mu.
	latest  *corev1.Pod // pod as the watch reported it last
	deleted bool
	stream  *LogStream
	next    *corev1.Pod // a pod of the same name that waits for this one to end
}

// NewDynamicMultiplexer creates a new DynamicMultiplexer.
func NewDynamicMultiplexer(
	config ControllerStreamConfig,
	podLogger *PodLogger,
	output chan *LogLine,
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
		pods:       make(map[string]*podEntry), output: output,
		errorChan: errorChan,
		ctx:       ctx,
		cancel:    cancel,
	}
	podWatcher.SetCallbacks(
		dm.onPod,
		func(_, pod *corev1.Pod) { dm.onPod(pod) },
		dm.onPodDeleted,
	)
	return dm, nil
}

// Start starts the multiplexer.
func (dm *DynamicMultiplexer) Start() error {
	if err := dm.podWatcher.Start(); err != nil {
		return fmt.Errorf("failed to start pod watcher: %w", err)
	}
	dm.startPods()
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

// Stop stops the multiplexer and closes the output.
func (dm *DynamicMultiplexer) Stop() {
	dm.stopOnce.Do(func() {
		dm.cancel()
		dm.podWatcher.Stop() // no callback runs after this
		dm.wg.Wait()
		close(dm.output)
	})
}

// startPods begins to read the pods of the first list. Their number is known
// now, and with it how many lines each container may send.
func (dm *DynamicMultiplexer) startPods() {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	containers := 0
	for _, entry := range dm.pods {
		containers += len(dm.containersToRead(entry.pod))
	}
	dm.started = true
	for _, entry := range dm.pods {
		entry.tail = firstTail(dm.config.LogOptions.TailLines, containers)
		dm.wg.Go(func() { dm.runPod(entry) })
	}
	if !dm.config.LogOptions.Follow {
		// Read once: the stream ends with these pods.
		go func() {
			dm.wg.Wait()
			dm.Stop()
		}()
	}
}

// firstTail is the tail of one container among so many. No tail asked for (0)
// means the whole log, and stays so.
func firstTail(asked int64, containers int) int64 {
	if asked <= 0 || containers <= 0 {
		return asked
	}
	return min(asked, max(minFirstLines, int64(firstLines/containers)))
}

// onPod is called for a new pod and for every change of a known one.
func (dm *DynamicMultiplexer) onPod(pod *corev1.Pod) {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	dm.notePod(pod)
}

// notePod is onPod with mu held.
func (dm *DynamicMultiplexer) notePod(pod *corev1.Pod) {
	entry := dm.pods[pod.Name]
	if entry == nil {
		if !dm.shouldStreamPod(pod) || dm.started && !dm.config.LogOptions.Follow {
			return
		}
		entry = &podEntry{pod: pod, latest: pod, tail: dm.config.LogOptions.TailLines, gone: make(chan struct{})}
		dm.pods[pod.Name] = entry
		if dm.started && dm.ctx.Err() == nil {
			dm.wg.Go(func() { dm.runPod(entry) })
		}
		return
	}
	if entry.pod.UID != pod.UID {
		entry.next = pod
		dm.markDeleted(entry)
		return
	}
	entry.latest = pod
	if entry.stream != nil {
		entry.stream.PodChanged()
	}
}

// currentPod is the entry's pod as the watch knows it, nil once it is deleted.
func (dm *DynamicMultiplexer) currentPod(entry *podEntry) *corev1.Pod {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	if entry.deleted {
		return nil
	}
	return entry.latest
}

// onPodDeleted is called when a pod is gone from the cluster. A pod that is
// only being deleted still runs and still writes.
func (dm *DynamicMultiplexer) onPodDeleted(pod *corev1.Pod) {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	entry := dm.pods[pod.Name]
	switch {
	case entry == nil:
	case entry.pod.UID == pod.UID:
		if !dm.started {
			delete(dm.pods, pod.Name) // it was never announced
			return
		}
		dm.markDeleted(entry)
	case entry.next != nil && entry.next.UID == pod.UID:
		entry.next = nil
	}
}

func (dm *DynamicMultiplexer) markDeleted(entry *podEntry) {
	if !entry.deleted {
		entry.deleted = true
		close(entry.gone)
		if entry.stream != nil {
			entry.stream.PodChanged()
		}
	}
}

// runPod is the only sender of one pod's lines and events, so their order is
// the pod's own: POD_ADDED, the lines, POD_REMOVED.
func (dm *DynamicMultiplexer) runPod(entry *podEntry) {
	dm.sendPodLifecycleEvent(entry.pod.Name, EventTypePodAdded, "New pod discovered")
	if len(dm.containersToRead(entry.pod)) > 0 {
		dm.readPod(entry)
	}
	if !dm.config.LogOptions.Follow {
		return
	}
	select {
	case <-entry.gone:
	case <-dm.ctx.Done():
		return
	}
	dm.sendPodLifecycleEvent(entry.pod.Name, EventTypePodRemoved, "Pod deleted")

	dm.mu.Lock()
	defer dm.mu.Unlock()
	delete(dm.pods, entry.pod.Name)
	if entry.next != nil {
		dm.notePod(entry.next)
	}
}

// readPod forwards the pod's stream until it ends.
func (dm *DynamicMultiplexer) readPod(entry *podEntry) {
	ctx, cancel := context.WithCancel(dm.ctx)
	defer cancel()
	config := dm.config.LogOptions
	config.Client = dm.config.Client
	config.ClientForAttempt = dm.config.ClientForAttempt
	config.CredentialMayRotate = dm.config.CredentialMayRotate
	config.ClusterID = dm.config.ClusterID
	config.Namespace = entry.pod.Namespace
	config.PodName = entry.pod.Name
	config.Pod = entry.pod
	if latest := dm.currentPod(entry); latest != nil {
		config.Pod = latest
	}
	config.CurrentPod = func() *corev1.Pod { return dm.currentPod(entry) }
	config.Container = dm.container()
	config.TailLines = entry.tail
	config.Context = ctx
	stream, err := dm.podLogger.StreamLogs(ctx, config)
	if err != nil {
		dm.send(&LogLine{
			Timestamp: time.Now(), PodName: entry.pod.Name, Namespace: entry.pod.Namespace, EventType: EventTypeGap,
			Message: fmt.Sprintf("the logs of pod %s could not be opened: %v", entry.pod.Name, err),
		})
		return
	}
	dm.mu.Lock()
	entry.stream = stream
	dm.mu.Unlock()

	gone := (<-chan struct{})(entry.gone)
	silence := dm.podLogger.deletedPodRest
	rest := time.NewTimer(silence)
	rest.Stop()
	for {
		select {
		case line, ok := <-stream.Output:
			if !ok {
				return
			}
			if !endOfDeletedPod(line, gone == nil) {
				dm.send(line)
			}
			if gone == nil {
				rest.Reset(silence)
			}
		case <-gone:
			gone = nil
			rest.Reset(silence)
		case <-rest.C:
			cancel() // Output is closed once its goroutines have left
		}
	}
}

// endOfDeletedPod reports the errors that only say the pod is gone. For a
// controller this is a scale down or an update: POD_REMOVED says it.
func endOfDeletedPod(line *LogLine, deleted bool) bool {
	if line.EventType != EventTypeError && line.EventType != EventTypeClosed {
		return false
	}
	return deleted || line.ErrorCode == ErrorCodePodNotFound || line.ErrorCode == ErrorCodePodDeleted
}

// container is the only container to read, or empty for all of them.
func (dm *DynamicMultiplexer) container() string {
	if dm.config.LogOptions.Container != "" {
		return dm.config.LogOptions.Container
	}
	return dm.config.ContainerFilter
}

// containersToRead applies the filters to a pod. The events of a pod that is
// not read are still sent: the client counts and lists all pods.
func (dm *DynamicMultiplexer) containersToRead(pod *corev1.Pod) []string {
	if dm.config.PodNameFilter != "" && dm.config.PodNameFilter != pod.Name {
		return nil
	}
	all, only := podContainers(pod), dm.container()
	if only == "" {
		return all
	}
	for _, name := range all {
		if name == only {
			return []string{only}
		}
	}
	return nil
}

// shouldStreamPod checks that the pod is suitable for streaming.
func (dm *DynamicMultiplexer) shouldStreamPod(pod *corev1.Pod) bool {
	switch pod.Status.Phase {
	case corev1.PodRunning:
		return true
	case corev1.PodPending, corev1.PodSucceeded, corev1.PodFailed:
		return dm.config.IncludeTerminated
	default:
		return false
	}
}

// send hands a line on, waiting for the reader while the stream lives.
func (dm *DynamicMultiplexer) send(line *LogLine) { sendLine(dm.ctx, dm.output, line) }

// sendPodLifecycleEvent sends a lifecycle event to the output.
func (dm *DynamicMultiplexer) sendPodLifecycleEvent(podName string, eventType EventType, reason string) {
	now := time.Now()
	dm.send(&LogLine{
		Timestamp: now,
		PodName:   podName,
		Namespace: dm.config.Namespace,
		EventType: eventType,
		Message:   reason,
		PodLifecycle: &PodLifecycleInfo{
			PodName:   podName,
			Reason:    reason,
			TotalPods: dm.livePods(),
			Timestamp: now,
		},
	})
}

// livePods counts the pods that were not deleted.
func (dm *DynamicMultiplexer) livePods() int32 {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	count := int32(0)
	for _, entry := range dm.pods {
		if !entry.deleted {
			count++
		}
	}
	return count
}
