// Package logs - container_read.go
//
// One open log of a container, from the request to its end: which lines are new
// after a reopen, when its silence is too long, and how it ended.
package logs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

var (
	errIdle       = errors.New("no log data received (idle timeout)")
	errRunChanged = errors.New("the container has restarted")
	errPodUnknown = errors.New("the cluster does not tell the state of the pod")
)

// kubeletError is what the kubelet wrote instead of the log, for example that
// the container's files are gone.
type kubeletError string

func (e kubeletError) Error() string { return string(e) }

// previousGone reports that the kubelet no longer keeps the run asked for with
// previous=true. It refuses the request (400, or 404 behind some runtimes), or,
// while the pod's status still names the run, accepts it and says so instead of
// the log. Asking again does not help.
func previousGone(err error) bool {
	words := kubeletError("")
	return apierrors.IsBadRequest(err) || apierrors.IsNotFound(err) ||
		errors.As(err, &words) && strings.HasPrefix(string(words), "unable to retrieve container logs")
}

// logReading is one open log being handed on.
type logReading struct {
	*containerStream
	ended        bool // the run was over when the log was opened
	previous     bool // opened with previous=true
	fromPrevious bool // its lines are marked so

	resumed bool // the client has lines of this run already
	checked bool // the first new line was looked at (checkFirst)
	handed  bool // a line was handed on

	idle  atomic.Bool
	timer *time.Timer
}

// read opens the log once and hands its lines on until it ends. A nil error is
// a log that ended, not one that broke. progress: a line was handed on, or the
// log stayed open for a while.
func (c *containerStream) read(
	ctx context.Context, opts *corev1.PodLogOptions, view containerView, fromPrevious bool,
) (progress bool, err error) {
	client, err := c.stream.Config.currentClient(ctx)
	if err != nil {
		c.noteFailedOpen(view)
		return false, fmt.Errorf("no access to the cluster: %w", err)
	}
	if view.ended {
		opts.Follow = false
	}
	// The request must not inherit the deadline of ctx, only its cancellation.
	logCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	defer context.AfterFunc(ctx, cancel)()

	c.opens++
	body, err := client.CoreV1().Pods(c.stream.Config.Namespace).GetLogs(c.pod.Name, opts).Stream(logCtx)
	if err != nil {
		c.noteFailedOpen(view)
		return false, err
	}
	defer func() { _ = body.Close() }()

	opened := time.Now()
	c.runLines = c.runLines && c.run == view.run
	c.cleanEnd = c.cleanEnd && c.run == view.run
	c.run, c.restarts, c.complete = view.run, view.restarts, false
	if c.opens > 1 && !opts.Previous && !c.sendReconnected(ctx) {
		return false, nil
	}

	c.position.reopen()
	reading := &logReading{
		containerStream: c, ended: view.ended, previous: opts.Previous, fromPrevious: fromPrevious,
		resumed: c.position.known() && c.runLines,
		// The first open has nothing to compare with. It is checked only when the
		// pod was looked at some time ago and may have been replaced since.
		checked: c.opens <= 1 && opened.Sub(c.podSeen) < c.wait.unit,
	}
	timeout := c.logger.logsConfig.IdleTimeout
	reading.timer = time.AfterFunc(timeout, func() { reading.idle.Store(true); cancel() })
	defer reading.timer.Stop()

	err = reading.lines(ctx, newLineReader(body), timeout)
	return c.noteEnd(opened, view.ended, reading.handed, err), err
}

func (c *containerStream) noteFailedOpen(view containerView) {
	c.failedOpens++
	if c.run == view.run && !c.complete {
		c.cleanEnd = false // there may be more in it than was read
	}
}

// noteEnd remembers what the end of a log says about it, and reports progress.
func (c *containerStream) noteEnd(opened time.Time, ended, handed bool, err error) (progress bool) {
	unknown := errors.Is(err, errPodUnknown)
	if !unknown && !errors.Is(err, errRunChanged) { // that was another run's log
		c.cleanEnd = err == nil
	}
	c.complete = err == nil && ended
	if words := kubeletError(""); unknown || errors.As(err, &words) && !handed {
		c.failedOpens++ // no better than a refused request
		return false
	}
	c.failedOpens = 0
	// The kubelet sends what it has at once. Nothing for a while, or to the end
	// of the run, means there was nothing; a break right after the open does not.
	if c.emptySince.IsZero() && (c.complete || time.Since(opened) > 5*c.wait.unit) {
		c.emptySince = opened
	}
	return handed || time.Since(opened) > 16*c.wait.unit
}

func (r *logReading) lines(ctx context.Context, reader *lineReader, timeout time.Duration) error {
	for {
		text, end := reader.next()
		if ctx.Err() != nil {
			return nil
		}
		if end != nil {
			if _, _, timed := parseLogLine(text); end == io.EOF && text != "" && !timed {
				// The kubelet failed after it had begun to answer: its words end
				// the log, with no time and no line break.
				return kubeletError(text)
			}
			// The end of the log without a line break is a line only if nothing
			// can follow it; otherwise it was cut on the way and comes again.
			if end != io.EOF || text == "" || !r.ended {
				return r.endError(end)
			}
		}
		if more, err := r.handOn(ctx, text); !more || end != nil {
			return err
		}
		r.timer.Reset(timeout)
	}
}

func (r *logReading) endError(end error) error {
	switch {
	case r.idle.Load():
		return errIdle
	case end == io.EOF:
		return nil
	default:
		return fmt.Errorf("the connection broke: %w", end)
	}
}

// handOn passes one line on unless it was passed on before the log was reopened.
func (r *logReading) handOn(ctx context.Context, text string) (more bool, err error) {
	at, message, timed := parseLogLine(text)
	if timed && r.position.isRepeated(at, message) {
		return true, nil
	}
	if !timed && r.position.catchingUp {
		return true, nil // the rest of a long line that began before the reopen's time
	}
	if timed && !r.checked {
		if err := r.checkFirst(ctx, at); err != nil {
			return false, err
		}
	}
	if !timed { // it moves no position and takes the time of the line before it
		if at = r.position.last; at.IsZero() {
			at = time.Now()
		}
	}
	r.timer.Stop() // a slow client is not a silent log
	line := r.line(EventTypeLog)
	line.Timestamp, line.Message, line.FromPrevious = at, message, r.fromPrevious
	line.NodeName, line.PodPhase = r.pod.Spec.NodeName, r.pod.Status.Phase
	if !r.stream.send(ctx, line) {
		return false, nil
	}
	r.handed = true
	if timed {
		r.position.advance(at, message)
		r.runLines = true
	}
	return true, nil
}

// checkFirst looks at the first new line of a reopened log. When no line known
// to us came before it, the kubelet answers with another run than the one asked
// for, or the log was rotated in the meantime.
func (r *logReading) checkFirst(ctx context.Context, at time.Time) error {
	r.checked = true
	if r.position.met {
		return nil
	}
	if !r.previous {
		if err := r.checkRun(ctx); err != nil {
			return err
		}
	}
	if r.resumed {
		r.gapAt(ctx, at, fmt.Sprintf(
			"the log of container %s was rotated while it was not being read, lines may be missing here", r.name))
	}
	return nil
}

// checkRun asks whether the container has restarted since it was looked at: the
// kubelet chooses the run at the open. With an error the log is not taken, and
// is opened again after the next look.
func (c *containerStream) checkRun(ctx context.Context) error {
	var watched *corev1.Pod
	if current := c.stream.Config.CurrentPod; current != nil {
		watched = current()
	}
	pod, code, err := c.getPod(ctx)
	switch {
	case err == nil:
	case code == ErrorCodePodNotFound: // another pod of the same name answers
		return errRunChanged
	case code == ErrorCodeUnspecified:
		return fmt.Errorf("%w: %w", errPodUnknown, err)
	default: // without the right to look at the pod it can never be told
		return nil
	}
	c.pod, c.podSeen, c.outdated = pod, time.Now(), watched
	if viewContainer(pod, c.name).run != c.run {
		return errRunChanged
	}
	return nil
}
