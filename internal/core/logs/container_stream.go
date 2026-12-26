// Package logs - container_stream.go
//
// containerStream reads the log of one container of one pod, from the first
// open to the end of the container's life, across broken connections and
// restarts. One goroutine per container runs it.
//
// The loop: look at the container (container_state.go), read the run the
// kubelet has if it was not read to its end yet (container_read.go), ask for the
// pod again, repeat.
//   - The first open takes the tail and the time range of the request. Every
//     later one starts at the last line handed on (logPosition) with no tail,
//     so nothing in between is lost and nothing comes twice.
//   - A run counts as read to its end only when it was already over at the
//     time of the open and the log ended cleanly: a log that merely stops may
//     have been cut on the way.
//   - A run that ended while it was not being read is read with previous=true.
//     What the kubelet no longer keeps is said with a GAP line, never skipped
//     in silence.
//   - The pod is known by its UID: another pod of the same name is not this one.
package logs

import (
	"context"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"vortilis.com/vorpilot/internal/clusteraccess"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

const (
	podRequestTimeout = 3 * time.Second
	// failedOpensReported is how many opens in a row fail before the client is
	// told; the attempts go on.
	failedOpensReported = 3
	// terminatingGrace is how long after its deadline a pod being deleted may
	// still be there: with its node lost it stays, and nobody writes its log.
	terminatingGrace = 10 * time.Second
	// previousRun stands for the id of a run read with previous=true that was
	// never the current one while this stream looked.
	previousRun = "previous"
)

var errPodReplaced = errors.New("another pod has the name of this one")

type containerStream struct {
	logger *PodLogger
	stream *LogStream
	name   string
	pod    *corev1.Pod // as last seen

	nudge chan struct{} // the pod has changed: look at it now
	wait  retryWait

	podSeen     time.Time   // when pod was received
	outdated    *corev1.Pod // what CurrentPod gave when the cluster knew better
	opens       int         // attempts to open the log
	failedOpens int         // in a row
	// emptySince is when the log is known to have had nothing for this request:
	// everything written later is new. Zero while that is not known.
	emptySince time.Time
	left       bool // this container no longer counts in LogStream.reading

	position logPosition
	run      string // the run read last; empty when its status did not name it
	restarts int32  // its restart count
	runLines bool   // a line of that run was handed on
	// complete: that run was read to its end. cleanEnd is weaker: its log ended
	// without an error, but the run was not known to be over then.
	complete, cleanEnd bool
}

// retryWait is the pause before the next look at the container: none after
// progress, then growing.
type retryWait struct {
	unit, next time.Duration
}

func (w *retryWait) take() time.Duration {
	pause := w.next
	w.next = min(max(w.unit, 2*w.next), 16*w.unit)
	return pause
}

func (w *retryWait) reset() { w.next = 0 }

// follow reads the container until it cannot start again.
func (c *containerStream) follow(ctx context.Context) {
	if c.stream.Config.IncludePrevious {
		c.readPreviousFirst(ctx)
	}
	view := viewContainer(c.pod, c.name)
	c.doneWith(view.restarts - 1) // every run from the current one on is to be read
	if view.run == "" && !view.ended && !view.readable {
		c.emptySince = c.podSeen // it has not run yet: what it writes is new, all of it
	}
	for ctx.Err() == nil && !c.step(ctx, viewContainer(c.pod, c.name)) && c.refreshPod(ctx) {
	}
}

// doneWith notes that the runs up to this restart count need no more reading.
func (c *containerStream) doneWith(restarts int32) {
	c.run, c.restarts, c.runLines = previousRun, restarts, false
	c.complete, c.cleanEnd = true, true
}

// step reads what the container has for us now. It returns true when nothing
// more can come.
func (c *containerStream) step(ctx context.Context, view containerView) (ended bool) {
	progress, began := false, time.Now()
	var err error
	switch {
	case !view.inSpec:
		c.close(ctx, ErrorCodeContainerNotFound, fmt.Sprintf("Container %s is not in pod %s.", c.name, c.pod.Name))
		return true
	case view.readable && (!c.complete || c.run != view.run):
		progress, err = c.readNext(ctx, view)
		if c.endAfterRead(ctx, view, err) {
			return true
		}
	case view.finished:
		c.closeFinished(ctx)
		return true
	}
	if progress {
		c.wait.reset()
		if (err != nil || !view.ended) && time.Since(began) < c.wait.unit {
			// The log of a live container ended at once. A kubelet that cannot
			// follow (no inotify watches left) does that every time.
			c.wait.next = c.wait.unit
		}
		return false
	}
	if deadline := c.pod.DeletionTimestamp; deadline != nil && time.Since(deadline.Time) > terminatingGrace {
		c.close(ctx, ErrorCodePodDeleted, fmt.Sprintf("Pod %s is being deleted, and its node does not answer.", c.pod.Name))
		return true
	}
	return false
}

// endAfterRead ends the stream on an error that no retry can help. A log that
// cannot be read is retried for as long as its container may still write.
func (c *containerStream) endAfterRead(ctx context.Context, view containerView, err error) bool {
	if ctx.Err() != nil || (err == nil && c.stream.Config.LimitBytes != nil) {
		return true
	}
	if err == nil || errors.Is(err, errIdle) || errors.Is(err, errRunChanged) {
		c.failedOpens = 0
		return false
	}
	code, permanent := c.logger.classifyStreamError(c.stream.Config, err)
	c.logger.logStreamError(c.stream, c.name, err, code, permanent)
	if permanent {
		c.fail(ctx, code, c.readFailure(err))
		return true
	}
	if c.failedOpens == 0 {
		return false // it was open and broke
	}
	if view.finished && c.failedOpens >= c.logger.logsConfig.MaxReconnectAttempts {
		c.gap(ctx, fmt.Sprintf("the log of container %s could not be read: %v", c.name, err))
		c.closeFinished(ctx)
		return true
	}
	if c.failedOpens == failedOpensReported {
		c.stream.sendEvent(ctx, c.event(EventTypeError, code, c.readFailure(err)+" Trying again."))
	}
	return false
}

func (c *containerStream) readFailure(err error) string {
	return fmt.Sprintf("The log of container %s could not be read: %v.", c.name, err)
}

// closeFinished ends the stream of a container that will not run again. In a pod
// being deleted the last of them says that the pod is gone, where another one
// may take its place; until then the others still write.
func (c *containerStream) closeFinished(ctx context.Context) {
	if c.pod.DeletionTimestamp != nil {
		c.closeOfPod(ctx, ErrorCodePodDeleted, fmt.Sprintf("Pod %s was deleted.", c.pod.Name))
		return
	}
	c.close(ctx, ErrorCodeContainerTerminated, fmt.Sprintf("Container %s has finished.", c.name))
}

// closeOfPod ends the stream of a container whose pod is gone or going.
func (c *containerStream) closeOfPod(ctx context.Context, code ErrorCode, message string) {
	if !c.leave() {
		code, message = ErrorCodeContainerTerminated, fmt.Sprintf("Container %s has finished.", c.name)
	}
	c.close(ctx, code, message)
}

// leave takes the container out of those still being read, once; last: it was
// the last of its pod.
func (c *containerStream) leave() (last bool) {
	if c.left {
		return false
	}
	c.left = true
	return c.stream.reading.Add(-1) == 0
}

// fail ends the stream with an error.
func (c *containerStream) fail(ctx context.Context, code ErrorCode, message string) {
	c.stream.sendEvent(ctx, c.event(EventTypeError, code, message))
	c.close(ctx, code, message)
}

// once reads the log a single time, for a request that does not follow it.
func (c *containerStream) once(ctx context.Context) {
	if c.stream.Config.IncludePrevious && !c.stream.Config.Previous {
		c.readPreviousFirst(ctx)
	}
	view := viewContainer(c.pod, c.name)
	if view.inSpec && !view.readable && !c.stream.Config.Previous && c.stream.Config.Container == "" {
		return // it has not run: nothing to read, and no failure of the others
	}
	opts := c.firstOptions()
	opts.Previous = c.stream.Config.Previous
	view.ended = true
	if _, err := c.read(ctx, opts, view, false); err != nil && ctx.Err() == nil {
		code, _ := c.logger.classifyStreamError(c.stream.Config, err)
		if code == ErrorCodeStreamInterrupted && !view.inSpec {
			code = ErrorCodeContainerNotFound
		}
		if code == ErrorCodeStreamInterrupted && apierrors.IsNotFound(err) {
			code = ErrorCodePodNotFound
		}
		c.fail(ctx, code, c.readFailure(err))
	}
}

// readPreviousFirst hands on the run before the current one, for a client that
// opens a container which has crashed. A container waiting to start again
// answers an ordinary request with that run, so there is nothing to add.
func (c *containerStream) readPreviousFirst(ctx context.Context) {
	view := viewContainer(c.pod, c.name)
	if !view.previous {
		return
	}
	opts := c.firstOptions()
	opts.Previous = true
	opts.SinceSeconds = nil // what the container died of, however long ago
	// Lines of its own: the current run is still to be opened with the tail.
	previous := *c
	if _, err := previous.read(ctx, opts, containerView{ended: true}, true); err != nil && ctx.Err() == nil {
		c.gapPrevious(ctx, err)
	}
}

// gapPrevious says that the previous run is missing. That the kubelet no longer
// keeps it is ordinary for an old restart and alone not worth a line.
func (c *containerStream) gapPrevious(ctx context.Context, err error) {
	if previousGone(err) {
		return
	}
	c.gap(ctx, fmt.Sprintf("the previous run of container %s could not be read: %v", c.name, err))
}

// readNext reads the run the kubelet has now, after what was missed before it.
func (c *containerStream) readNext(ctx context.Context, view containerView) (progress bool, err error) {
	if c.run != "" && c.run != view.run {
		if progress, err = c.readMissedRuns(ctx, view); err != nil || ctx.Err() != nil {
			return progress, err
		}
		c.doneWith(view.restarts - 1) // whatever becomes of the next open
	}
	more, err := c.read(ctx, c.nextOptions(), view, false)
	return progress || more, err
}

// readMissedRuns covers the runs between the one read last and the current one.
// The kubelet keeps one run before the current; anything older is a gap.
func (c *containerStream) readMissedRuns(ctx context.Context, view containerView) (progress bool, err error) {
	between := max(0, int(view.restarts)-int(c.restarts)-1) // whole runs between the two
	missing, kept := between, 0
	if !c.cleanEnd {
		missing++ // the rest of the run read last
	}
	if view.previous {
		kept = 1
	}
	if missing > kept {
		c.gap(ctx, fmt.Sprintf("container %s restarted, and a part of its log is no longer available", c.name))
	}
	if !view.previous || between == 0 && c.complete {
		return false, nil
	}
	if missing > kept {
		// Said once: another attempt is only about the run before the current.
		c.doneWith(view.restarts - 2)
		between = 1
	}
	missed := containerView{run: c.run, restarts: c.restarts, ended: true}
	if between > 0 {
		missed.run, missed.restarts = previousRun, view.restarts-1
	}
	opts := c.nextOptions()
	opts.Previous, opts.Follow = true, false
	progress, err = c.read(ctx, opts, missed, false)
	switch {
	case ctx.Err() != nil:
		return progress, nil
	case previousGone(err):
		c.gap(ctx, fmt.Sprintf("container %s restarted, and the log of its previous run is no longer available", c.name))
		return progress, nil
	case err != nil && c.failedOpens >= c.logger.logsConfig.MaxReconnectAttempts:
		// The current run must not wait for this one for ever.
		c.gap(ctx, fmt.Sprintf("container %s restarted, and the log of its previous run could not be read: %v", c.name, err))
		return progress, nil
	default:
		return progress, err
	}
}

func (c *containerStream) baseOptions() *corev1.PodLogOptions {
	return &corev1.PodLogOptions{
		Container: c.name,
		Follow:    c.stream.Config.Follow,
		// Always: the position is a time. It is parsed off every line.
		Timestamps: true,
		LimitBytes: c.stream.Config.LimitBytes,
	}
}

// firstOptions are the options of the client's request. The kubelet takes the
// tail over the whole log first and applies the time after it; it refuses both
// time options together.
func (c *containerStream) firstOptions() *corev1.PodLogOptions {
	opts, config := c.baseOptions(), &c.stream.Config
	if config.TailLines > 0 {
		opts.TailLines = &config.TailLines
	}
	if config.SinceTime != nil {
		since := metav1.NewTime(*config.SinceTime)
		opts.SinceTime = &since
	} else {
		opts.SinceSeconds = config.SinceSeconds
	}
	return opts
}

func (c *containerStream) nextOptions() *corev1.PodLogOptions {
	if !c.position.known() && c.emptySince.IsZero() {
		return c.firstOptions()
	}
	opts, config := c.baseOptions(), &c.stream.Config
	var since time.Time
	switch {
	case c.position.known():
		since = c.position.since()
	case config.SinceTime != nil:
		since = *config.SinceTime
	case config.SinceSeconds != nil:
		// Nothing was in the range: the range as it was then.
		since = c.emptySince.Add(-time.Duration(*config.SinceSeconds) * time.Second)
	default:
		return opts // the log was empty: from its beginning
	}
	sinceTime := metav1.NewTime(since)
	opts.SinceTime = &sinceTime
	return opts
}

// pause waits for the next look at the container, or for a change of its pod.
// It returns false when the stream is being stopped.
func (c *containerStream) pause(ctx context.Context) bool {
	pause := c.wait.take()
	if pause == 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(pause)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-c.nudge:
	case <-ctx.Done():
		return false
	}
	return true
}

// refreshPod waits its turn and looks at the pod again: at the one a watch keeps
// (CurrentPod), or it asks the cluster until it gets an answer. It returns false
// when the stream has ended.
func (c *containerStream) refreshPod(ctx context.Context) bool {
	failures := 0
	for {
		if !c.pause(ctx) {
			return false
		}
		if c.stream.Config.CurrentPod != nil {
			return c.takeWatchedPod(ctx)
		}
		pod, code, err := c.getPod(ctx)
		if ctx.Err() != nil {
			return false
		}
		if err == nil {
			c.pod, c.podSeen = pod, time.Now()
			return true
		}
		if code == ErrorCodeUnspecified {
			// The API server did not answer: a few more attempts.
			if failures++; failures < c.logger.logsConfig.MaxReconnectAttempts {
				continue
			}
			code = ErrorCodeTimeout
		}
		switch {
		case code != ErrorCodePodNotFound:
			c.fail(ctx, code, fmt.Sprintf("The cluster did not answer about pod %s: %v.", c.pod.Name, err))
		case errors.Is(err, errPodReplaced):
			c.closeOfPod(ctx, code, fmt.Sprintf("Pod %s was deleted, and another pod has its name now.", c.pod.Name))
		default:
			c.closeOfPod(ctx, code, fmt.Sprintf("Pod %s was deleted.", c.pod.Name))
		}
		return false
	}
}

// takeWatchedPod looks at the pod as the watch knows it, unless a request has
// shown since that the watch is behind (checkRun).
func (c *containerStream) takeWatchedPod(ctx context.Context) bool {
	pod := c.stream.Config.CurrentPod()
	if pod == nil {
		c.closeOfPod(ctx, ErrorCodePodNotFound, fmt.Sprintf("Pod %s was deleted.", c.pod.Name))
		return false
	}
	if pod != c.outdated {
		c.pod, c.podSeen, c.outdated = pod, time.Now(), nil
	}
	return true
}

// getPod asks for the pod this stream was opened for. An error with a code is
// final.
func (c *containerStream) getPod(ctx context.Context) (*corev1.Pod, ErrorCode, error) {
	requestCtx, cancel := context.WithTimeout(ctx, podRequestTimeout)
	defer cancel()
	client, err := c.stream.Config.podClient(requestCtx)
	var pod *corev1.Pod
	if err == nil {
		pod, err = client.CoreV1().Pods(c.stream.Config.Namespace).Get(requestCtx, c.pod.Name, metav1.GetOptions{})
	}
	switch {
	case err == nil && pod.UID == c.pod.UID:
		return pod, ErrorCodeUnspecified, nil
	case err == nil:
		return nil, ErrorCodePodNotFound, errPodReplaced
	case apierrors.IsNotFound(err):
		return nil, ErrorCodePodNotFound, err
	case errors.Is(err, clusteraccess.ErrRevoked):
		return nil, ErrorCodeAuthenticationFailed, err
	case apierrors.IsForbidden(err):
		return nil, ErrorCodePermissionDenied, err
	case apierrors.IsUnauthorized(err) && !c.stream.Config.CredentialMayRotate:
		return nil, ErrorCodeAuthenticationFailed, err
	default:
		return nil, ErrorCodeUnspecified, err
	}
}

func (c *containerStream) line(event EventType) *LogLine {
	return &LogLine{
		Timestamp:     time.Now(),
		PodName:       c.pod.Name,
		ContainerName: c.name,
		Namespace:     c.stream.Config.Namespace,
		Stream:        "stdout",
		EventType:     event,
	}
}

func (c *containerStream) event(event EventType, code ErrorCode, message string) *LogLine {
	line := c.line(event)
	line.ErrorCode, line.Message, line.ErrorMessage = code, message, message
	line.StreamClosed = event == EventTypeClosed
	return line
}

func (c *containerStream) close(ctx context.Context, code ErrorCode, message string) {
	c.leave()
	c.stream.sendEvent(ctx, c.event(EventTypeClosed, code, message))
}

func (c *containerStream) sendReconnected(ctx context.Context) bool {
	line := c.line(EventTypeReconnected)
	line.ReconnectAttempt = int32(c.opens - 1)
	line.Resumed = c.position.known()
	return c.stream.send(ctx, line)
}

// gap tells the reader that lines are missing at this place.
func (c *containerStream) gap(ctx context.Context, message string) {
	at := c.position.last
	if at.IsZero() {
		at = time.Now()
	}
	c.gapAt(ctx, at, message)
}

func (c *containerStream) gapAt(ctx context.Context, at time.Time, message string) {
	line := c.line(EventTypeGap)
	line.Timestamp, line.Message = at, message
	c.stream.send(ctx, line)
}

// logStreamError notes a broken or refused log for the debug log.
func (pl *PodLogger) logStreamError(stream *LogStream, container string, err error, code ErrorCode, permanent bool) {
	if pl.logger == nil {
		return
	}
	pl.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"pod":        stream.Config.PodName,
		"container":  container,
		"error":      err.Error(),
		"error_code": int(code),
		"permanent":  permanent,
	}).Debug("Container log interrupted")
}
