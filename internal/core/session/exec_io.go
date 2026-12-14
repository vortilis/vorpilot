// Package session - exec_io.go
//
// IO and lifecycle plumbing for ExecSession.
//
//   - Start: idempotent startup; spawns runExecutor + readStdout (+readStderr
//     for non-TTY) goroutines, tracked via es.wg
//   - runExecutor: calls executor.StreamWithContext; on return marks the
//     session inactive and fails stdin writes, closes stdout/stderr pipes to
//     unblock readers, waits until they delivered the last output, then emits
//     the one terminal message: EXIT for the command's end, ERROR for a failed
//     session
//   - the final worker closes outputChan after all senders have exited
//   - readStdout / readStderr: 32KB read loops feeding outputChan via
//     sendOutput until EOF or error
//   - sendOutput: blocking send to outputChan with ctx.Done() escape hatch;
//     drops stdout/stderr once the close has begun; touches execActivity on
//     successful send (TTL reaper liveness signal)
//   - SendInput: writes to stdin pipe; rate-limited (ErrInputRateLimited, the
//     input is not written), touches activity
//   - CloseStdin: non-TTY only; closes the stdin pipe so the command reads
//     EOF while the session keeps running
//   - Resize: TTY-only, forwards to termSizeQueue
//   - Stop: triggers cleanup then waits for goroutines
//   - cleanup: sync.Once — beginClose, letShellEnd (TTY), cut
//     (exec_close.go); deliberately does NOT close the stdout/stderr write
//     ends or outputChan (that's runExecutor's job on StreamWithContext return)
package session

import (
	"context"
	"errors"
	"fmt"
	"io"

	"k8s.io/client-go/tools/remotecommand"
	utilexec "k8s.io/client-go/util/exec"
)

var (
	// ErrStdinClosed refuses input after CloseStdin ended the command's input.
	ErrStdinClosed = errors.New("stdin is closed")
	// ErrStdinCloseTTY refuses CloseStdin on a TTY session: there the end of
	// stdin detaches the output instead of giving the command an EOF.
	ErrStdinCloseTTY = errors.New("closing stdin applies to sessions without a TTY")
	// ErrInputRateLimited refuses input over MaxExecInputCallsPerSecond. The
	// refused data is not written, so the caller may send the same input again
	// once the one-second window has passed.
	ErrInputRateLimited = errors.New("input rate limit exceeded")
)

// Start starts the exec session.
//
// Order:
// 1. Check that the session is not started yet
// 2. Run the SPDY executor in a separate goroutine
// 3. Start the output readers (stdout/stderr)
// 4. Set active = true
//
// Not repeatable: a second call returns an error.
func (es *ExecSession) Start() error {
	// Check if already started
	if es.started.Load() {
		return fmt.Errorf("session %s already started", es.id)
	}

	es.mu.Lock()
	defer es.mu.Unlock()

	// Double-check after acquiring lock
	if es.started.Load() {
		return fmt.Errorf("session %s already started", es.id)
	}

	// Mark as started
	es.done = make(chan struct{})
	workers := int32(2)
	if !es.tty {
		workers++
	}
	es.running.Store(workers)
	es.started.Store(true)
	es.active.Store(true)

	// Start output readers
	es.wg.Add(1)
	es.readers.Add(1)
	go es.readStdout()
	if !es.tty {
		// separate stderr only for non-TTY
		es.wg.Add(1)
		es.readers.Add(1)
		go es.readStderr()
	}

	// Start SPDY executor
	es.wg.Add(1)
	go es.runExecutor()

	return nil
}

// runExecutor runs the K8s SPDY executor.
func (es *ExecSession) runExecutor() {
	defer es.wg.Done()
	defer es.workerDone()

	// Setup stream options
	streamOpts := remotecommand.StreamOptions{
		Stdin:  es.stdinReader,
		Stdout: es.stdoutPipe,
		Stderr: es.stderrPipe,
		Tty:    es.tty,
	}

	// Add terminal size queue if TTY
	if es.tty && es.termSizeQueue != nil {
		streamOpts.TerminalSizeQueue = es.termSizeQueue
	}

	// Execute command (blocks until completion or error)
	err := es.executor.StreamWithContext(es.ctx, streamOpts)
	close(es.streamEnded)

	// The command has ended: refuse input from now on. Closing the
	// write end of stdin fails a SendInput blocked in the pipe at once — an
	// executor that failed before copying stdin (pod gone, tunnel down) never
	// reads it, and the write would wait for the reaper — and gives an
	// executor's leftover stdin copy EOF. Not the read end: client-go's copy
	// would then fail and log "Copying stdin failed" as an ERROR.
	es.active.Store(false)
	if es.stdinPipe != nil {
		_ = es.stdinPipe.Close()
	}

	// IMPORTANT: close the stdout/stderr pipes right after StreamWithContext returns.
	// This unblocks the reader goroutines (readStdout/readStderr) so they can finish.
	// Without it, wg.Wait() in Stop() would hang waiting for the readers.
	if es.stdoutPipe != nil {
		_ = es.stdoutPipe.Close()
	}
	if es.stderrPipe != nil {
		_ = es.stderrPipe.Close()
	}

	// The readers drain the closed pipes before ERROR/EXIT: EXIT ends
	// WatchExecOutput's stream, so output queued after it is never delivered
	// (an upload's size line is the command's last output).
	es.readers.Wait()

	// The cause as the stream ended, not as the message is read: a command
	// that ended by itself before a close began keeps its own end.
	msg := terminalMessage(err)
	msg.CloseCause, msg.Closing = es.CloseCause()
	es.sendOutput(msg)
}

// terminalMessage is the one message that ends a session's output, for the
// result of StreamWithContext. The command's own end is EXIT with its code — a
// non-zero code is the command's result, not a failed session — and any other
// error is ERROR.
//
// nil is a reported success. Over SPDY the executor turns a stream that ended
// without the status the protocol guarantees into
// kubernetes.ErrExecStatusMissing (an ERROR); over WebSocket client-go
// reports such an end as success itself, and nothing above it can tell.
func terminalMessage(err error) *ExecOutputMessage {
	var exitErr utilexec.ExitError
	switch {
	case err == nil:
		return &ExecOutputMessage{Type: ExecOutputExit, ExitCode: 0}
	case errors.As(err, &exitErr) && exitErr.Exited():
		return &ExecOutputMessage{Type: ExecOutputExit, ExitCode: int32(exitErr.ExitStatus())}
	default:
		return &ExecOutputMessage{Type: ExecOutputError, Error: err}
	}
}

// readStdout reads stdout and sends it to the output channel.
func (es *ExecSession) readStdout() {
	defer es.wg.Done()
	defer es.workerDone()
	defer es.readers.Done()
	buf := make([]byte, 32*1024) // 32KB buffer

	for {
		n, err := es.stdoutReader.Read(buf)
		if n > 0 {
			// Send data to output channel
			data := make([]byte, n)
			copy(data, buf[:n])
			es.sendOutput(&ExecOutputMessage{
				Type: ExecOutputStdout,
				Data: data,
			})
		}

		if err != nil {
			// A read end closed by the close (cut) is not a failure.
			if err != io.EOF && !es.Closing() {
				es.sendOutput(&ExecOutputMessage{
					Type:  ExecOutputError,
					Error: fmt.Errorf("stdout read error: %w", err),
				})
			}
			break
		}
	}
}

// readStderr reads stderr and sends it to the output channel (non-TTY only).
func (es *ExecSession) readStderr() {
	defer es.wg.Done()
	defer es.workerDone()
	defer es.readers.Done()
	buf := make([]byte, 32*1024) // 32KB buffer

	for {
		n, err := es.stderrReader.Read(buf)
		if n > 0 {
			// Send data to output channel
			data := make([]byte, n)
			copy(data, buf[:n])
			es.sendOutput(&ExecOutputMessage{
				Type: ExecOutputStderr,
				Data: data,
			})
		}

		if err != nil {
			// A read end closed by the close (cut) is not a failure.
			if err != io.EOF && !es.Closing() {
				es.sendOutput(&ExecOutputMessage{
					Type:  ExecOutputError,
					Error: fmt.Errorf("stderr read error: %w", err),
				})
			}
			break
		}
	}
}

// sendOutput sends a message to the output channel.
// Blocks while the channel is full — this gives backpressure to the process in the container.
// Unblocks when the session context is cancelled (disconnect, timeout).
//
// Touches execActivity on successful channel send (not on ctx.Done) so the
// TTL reaper treats active stdout flow as liveness.
//
// Once the close has begun, stdout and stderr are dropped: no client shows
// them any more, and output nobody reads would stall the stream, so a shell
// asked to end (letShellEnd) could not print its prompt and read ^D. The
// terminal message is still sent — after the cut too, when the channel has
// room, without blocking: a client still watching a session Scout closed is
// told why even when its shell ignored the close keys (exec_close.go).
func (es *ExecSession) sendOutput(msg *ExecOutputMessage) {
	if msg.Type == ExecOutputStdout || msg.Type == ExecOutputStderr {
		if es.Closing() {
			return
		}
		select {
		case es.outputChan <- msg:
			es.touchActivity()
		case <-es.closeStarted:
		case <-es.ctx.Done():
		}
		return
	}
	select {
	case es.outputChan <- msg:
		es.touchActivity()
	case <-es.ctx.Done():
		select {
		case es.outputChan <- msg:
		default:
		}
	}
}

// SendInput sends data to the process stdin.
//
// Scout works as a "dumb pipe": NO batching, data goes straight to K8s.
// Client-side batching is recommended (50ms) but not required.
//
// Rate limiting: at most 100 calls per second (abuse protection).
//
// Thread-safe.
func (es *ExecSession) SendInput(data []byte) error {
	if !es.IsActive() {
		return fmt.Errorf("session %s is not active", es.id)
	}
	if es.stdinClosed.Load() {
		return ErrStdinClosed
	}

	// Check rate limit before writing: a refused call leaves stdin untouched.
	if !es.rateLimiter.AllowCall() {
		return fmt.Errorf("%w: max %d calls per second", ErrInputRateLimited, MaxExecInputCallsPerSecond)
	}

	_, err := es.stdinPipe.Write(data)
	if err != nil {
		return fmt.Errorf("failed to write to stdin: %w", err)
	}

	// Record stdin activity for the TTL reaper.
	es.touchActivity()

	return nil
}

// CloseStdin ends the command's input without stopping the session.
//
// Closing the stdin pipe gives its reader — the executor's stdin copy — EOF
// after the data already written; the executor then half-closes the stdin
// stream (SPDY) or signals its close (WebSocket v5), and the runtime closes the
// command's stdin once that data is delivered. The context is not cancelled:
// stdout, stderr and the EXIT event keep flowing. This is the only EOF a
// non-TTY command gets: a 0x04 byte is plain data there.
//
// Contract: call after the last SendInput has returned — a concurrent
// SendInput may be cut off by the close. Repeated calls succeed. A TTY session
// returns ErrStdinCloseTTY, an inactive one the same error as SendInput.
//
// Thread-safe.
func (es *ExecSession) CloseStdin() error {
	if es.tty {
		return ErrStdinCloseTTY
	}
	if !es.IsActive() {
		return fmt.Errorf("session %s is not active", es.id)
	}
	if !es.stdinClosed.CompareAndSwap(false, true) {
		return nil
	}
	es.touchActivity()
	return es.stdinPipe.Close()
}

// Resize changes the terminal size (TTY mode only).
//
// Thread-safe.
func (es *ExecSession) Resize(rows, cols uint16) error {
	if !es.tty {
		return fmt.Errorf("resize not supported in non-TTY mode")
	}

	if !es.IsActive() {
		return fmt.Errorf("session %s is not active", es.id)
	}

	if es.termSizeQueue != nil {
		es.termSizeQueue.resize(rows, cols)
	}

	return nil
}

// Stop stops the session and releases its resources.
//
// Order:
//  1. cleanup() begins the close, lets a TTY session's shell end within the
//     close grace, then cancels the context and closes stdin
//  2. StreamWithContext returns and closes the stdout/stderr pipes
//  3. The readers (readStdout/readStderr) unblock and finish
//  4. wg.Wait() waits for all goroutines to finish
//
// Blocks up to the close grace for a TTY session whose shell does not end.
// Idempotent: calling it again is safe.
func (es *ExecSession) Stop() error {
	es.cleanup(context.Background())

	// Wait for all goroutines to finish
	// This is safe here because Stop() is called from outside,
	// not from within the goroutines themselves
	es.wg.Wait()

	return nil
}

// StopWithContext performs the same cleanup but bounds it by ctx: the wait for
// the shell to end (it is cut when ctx ends first) and the wait for a remote
// executor that does not honor cancellation. The session is inactive even if
// the transport takes longer to finish; no additional waiter is spawned. When
// another caller's close is already running, this call first waits for that
// close, which its own grace bounds, whatever ctx says.
func (es *ExecSession) StopWithContext(ctx context.Context) error {
	es.cleanup(ctx)
	es.mu.Lock()
	done := es.done
	es.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (es *ExecSession) workerDone() {
	if es.running.Add(-1) == 0 {
		close(es.outputChan)
		close(es.done)
	}
}

// cleanup closes the session (runs once; a concurrent caller waits for it):
// beginClose refuses input and drops output (a close the manager began for a
// cause of its own keeps that cause), letShellEnd gives a TTY session's shell
// the close grace (bounded by ctx) to end by itself, and cut ends the stream
// (exec_close.go). Does NOT wait for the goroutines to finish — Stop() does
// that. The final worker closes outputChan after every sender has stopped.
func (es *ExecSession) cleanup(ctx context.Context) {
	es.cleanupOnce.Do(func() {
		es.beginClose(ExecCloseRequested)
		es.letShellEnd(ctx)
		es.cut()
	})
}
