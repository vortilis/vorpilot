// Package session - exec_close.go
//
// Closing an exec session: beginClose (with its cause), letShellEnd, cut.
//
// Cutting the stream does not end a TTY command: after the session's cut the
// shell and everything under it keep running in the container, with no end,
// over WebSocket and over SPDY alike. So the close of a TTY session first asks
// the shell to end, the way a person leaving a terminal would: ^C ^C interrupts
// a foreground job, and ^D after a short pause ends the shell's input at its
// empty prompt. The rounds repeat — a nested shell needs
// one per level, and a ^D typed while the interrupted job still held the
// terminal may be lost — until the stream ends by itself or the close grace
// runs out; then the stream is cut. A full-screen program (vi, nano) reads
// those bytes as keys and keeps running, and a job started with `&` outlives
// the shell, as after `exit`.
//
// The executor gets a logger of its own in the stream's context: client-go logs
// the copies of a broken stream ("Copying stdout failed", "Waiting for server
// to close stdin failed") through it. Once the close has begun, those errors
// come from the session's own cut, and they go to the info level (Debug in
// Scout's klog bridge).
package session

import (
	"context"
	"time"

	"github.com/go-logr/logr"
	"k8s.io/klog/v2"
)

// The close keys and their timing.
const (
	closeInterruptKeys = "\x03\x03"
	closeEOFKey        = "\x04"
	closeKeysPause     = 100 * time.Millisecond
	closeRoundPeriod   = 300 * time.Millisecond
)

// ExecCloseCause is why a session's close began; the service tells its client
// all but ExecCloseRequested in the EXIT that ends the output stream.
type ExecCloseCause uint8

const (
	// ExecCloseRequested: its client closed it, its output stream ended, or it
	// was refused — no client is shown its end. Stop's cause.
	ExecCloseRequested ExecCloseCause = iota
	// ExecCloseIdle: the reaper found no input or output for the idle TTL.
	ExecCloseIdle
	// ExecCloseShutdown: Scout is shutting down (Shutdown).
	ExecCloseShutdown
	// ExecCloseClusterRemoved: its cluster is gone (CloseSessionsForCluster).
	ExecCloseClusterRemoved
	// ExecCloseClusterChanged: its cluster's server, CA or credentials in the
	// kubeconfig changed (CloseSessionsForChangedCluster).
	ExecCloseClusterChanged
	// ExecCloseCredentialsChanged: its cluster's credential was invalidated
	// (CloseSessionsForClusterBefore*).
	ExecCloseCredentialsChanged
	// ExecCloseAccessChanged: its owner may no longer use its cluster
	// (CloseExecSessionsWhere). A caller that cancels the owner's output stream
	// first, with a status of its own, leaves no client to tell.
	ExecCloseAccessChanged
)

// beginClose starts the close for cause without blocking: input is refused
// and output is dropped from now on, and the executor's errors are reported as
// the close's own. Idempotent: the first cause is the one kept.
func (es *ExecSession) beginClose(cause ExecCloseCause) {
	es.closeOnce.Do(func() {
		es.closeCause = cause
		es.active.Store(false)
		close(es.closeStarted)
	})
}

// Closing reports whether the session's close has begun: input is refused,
// output is dropped, and its end interests no client but for its cause.
func (es *ExecSession) Closing() bool {
	_, closing := es.CloseCause()
	return closing
}

// CloseCause returns why the session's close began, and whether it has. The
// cause is written before closeStarted is closed, so a reader that sees the
// channel closed sees the cause.
func (es *ExecSession) CloseCause() (ExecCloseCause, bool) {
	select {
	case <-es.closeStarted:
		return es.closeCause, true
	default:
		return ExecCloseRequested, false
	}
}

// TTY reports whether the session runs its command on a terminal: a person's
// shell, not a command a program reads the result of (the file browser's).
func (es *ExecSession) TTY() bool {
	return es.tty
}

// letShellEnd types the close keys into a TTY session's shell and waits for
// the stream to end by itself, at most the close grace and until ctx ends. A
// session without a TTY or a grace, never started, whose stream already ended,
// or closed with ctx already done returns at once. Call after beginClose and
// before cut: cut closes stdin, which ends a key write still waiting for the
// executor.
func (es *ExecSession) letShellEnd(ctx context.Context) {
	if !es.tty || es.closeGrace <= 0 || !es.started.Load() || ctx.Err() != nil {
		return
	}
	select {
	case <-es.streamEnded:
		return
	default:
	}
	stop := make(chan struct{})
	defer close(stop)
	es.wg.Add(1)
	go es.typeCloseKeys(stop)

	grace := time.NewTimer(es.closeGrace)
	defer grace.Stop()
	select {
	case <-es.streamEnded:
	case <-grace.C:
	case <-ctx.Done():
	}
}

// typeCloseKeys writes the close rounds into stdin until stop is closed or the
// write fails (the stream ended, cut closed stdin).
func (es *ExecSession) typeCloseKeys(stop <-chan struct{}) {
	defer es.wg.Done()
	for {
		if !es.writeCloseKeys(closeInterruptKeys) || !pause(closeKeysPause, stop) {
			return
		}
		if !es.writeCloseKeys(closeEOFKey) || !pause(closeRoundPeriod-closeKeysPause, stop) {
			return
		}
	}
}

// writeCloseKeys writes keys into stdin past SendInput: the session is no
// longer active, and these bytes are not the user's input.
func (es *ExecSession) writeCloseKeys(keys string) bool {
	_, err := es.stdinPipe.Write([]byte(keys))
	return err == nil
}

// pause waits d and reports false when stop is closed first.
func pause(d time.Duration, stop <-chan struct{}) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-stop:
		return false
	}
}

// cut ends the stream: it cancels the context (the executor closes its
// connection) and closes stdin, the resize queue and the output pipes' read
// ends. It does NOT close the output pipes' write ends or outputChan: that is
// runExecutor's job once StreamWithContext returns, and the final worker's.
func (es *ExecSession) cut() {
	es.cancelFunc()

	// The write end of stdin only: the executor's stdin copy then ends on EOF,
	// where a closed read end made client-go log "Copying stdin failed" on every
	// close.
	if es.stdinPipe != nil {
		_ = es.stdinPipe.Close()
	}
	if es.termSizeQueue != nil {
		es.termSizeQueue.close()
	}

	// Closing the read ends also unblocks output readers if a transport
	// ignores cancellation. runExecutor may close the write ends later.
	if es.stdoutReader != nil {
		_ = es.stdoutReader.Close()
	}
	if es.stderrReader != nil {
		_ = es.stderrReader.Close()
	}
}

// closingLogger is the executor's logger: base (the process's klog logger),
// with an error reported once closeStarted is closed lowered to the info level.
//
// WithSink, not logr.New: New calls the sink's Init, and klog's fallback sink
// is one pointer shared by the whole process — Init would change its call
// depth for every caller, racing their reads.
func closingLogger(base klog.Logger, closeStarted <-chan struct{}) klog.Logger {
	sink := base.GetSink()
	if sink == nil {
		return base
	}
	// The wrapper's own frame sits between the logger and the sink.
	if withDepth, ok := sink.(logr.CallDepthLogSink); ok {
		sink = withDepth.WithCallDepth(1)
	}
	return base.WithSink(closingLogSink{LogSink: sink, closeStarted: closeStarted})
}

// closingLogSink lowers errors to the info level once the close has begun.
// WithName, WithValues and WithCallDepth keep the wrapper: client-go's
// unhandled errors go through a named logger ("UnhandledError") with an added
// call depth.
type closingLogSink struct {
	logr.LogSink
	closeStarted <-chan struct{}
}

func (s closingLogSink) Error(err error, msg string, keysAndValues ...any) {
	select {
	case <-s.closeStarted:
		if !s.Enabled(0) {
			return
		}
		if err != nil {
			keysAndValues = append(keysAndValues, "error", err.Error())
		}
		s.Info(0, msg, keysAndValues...)
	default:
		s.LogSink.Error(err, msg, keysAndValues...)
	}
}

func (s closingLogSink) WithValues(keysAndValues ...any) logr.LogSink {
	return closingLogSink{LogSink: s.LogSink.WithValues(keysAndValues...), closeStarted: s.closeStarted}
}

func (s closingLogSink) WithName(name string) logr.LogSink {
	return closingLogSink{LogSink: s.LogSink.WithName(name), closeStarted: s.closeStarted}
}

func (s closingLogSink) WithCallDepth(depth int) logr.LogSink {
	withDepth, ok := s.LogSink.(logr.CallDepthLogSink)
	if !ok {
		return s
	}
	return closingLogSink{LogSink: withDepth.WithCallDepth(depth), closeStarted: s.closeStarted}
}
