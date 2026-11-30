// Package session - exec_io.go
//
// IO and lifecycle plumbing for ExecSession.
//
//   - Start: idempotent startup; spawns runExecutor + readStdout (+readStderr
//     for non-TTY) goroutines, tracked via es.wg
//   - runExecutor: calls executor.StreamWithContext; on return marks the
//     session inactive and fails stdin writes, closes stdout/stderr pipes to
//     unblock readers, waits until they delivered the last output, then emits
//     EXIT (+ ERROR on failure)
//   - the final worker closes outputChan after all senders have exited
//   - readStdout / readStderr: 32KB read loops feeding outputChan via
//     sendOutput until EOF or error
//   - sendOutput: blocking send to outputChan with ctx.Done() escape hatch;
//     touches execActivity on successful send (TTL reaper liveness signal)
//   - SendInput: writes to stdin pipe; rate-limited (ErrInputRateLimited, the
//     input is not written), touches activity
//   - CloseStdin: non-TTY only; closes the stdin pipe so the command reads
//     EOF while the session keeps running
//   - Resize: TTY-only, forwards to termSizeQueue
//   - Stop: triggers cleanup then waits for goroutines
//   - cleanup: sync.Once — cancels ctx, marks inactive, closes stdin and
//     termSizeQueue; deliberately does NOT close stdout/stderr pipes or
//     outputChan (that's runExecutor's job on StreamWithContext return)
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

	// Determine exit code. A nil result is a reported success: the executor
	// returns kubernetes.ErrExecStatusMissing when the stream ended without
	// the status the protocol guarantees.
	var exitCode int32
	if err != nil {
		// Send error to output channel
		es.sendOutput(&ExecOutputMessage{
			Type:  ExecOutputError,
			Error: err,
		})
		exitCode = 1
		// Keep the command's own code when the runtime reported one.
		var exitErr utilexec.ExitError
		if errors.As(err, &exitErr) && exitErr.Exited() {
			exitCode = int32(exitErr.ExitStatus())
		}
	} else {
		exitCode = 0
	}

	// Send EXIT event
	es.sendOutput(&ExecOutputMessage{
		Type:     ExecOutputExit,
		ExitCode: exitCode,
	})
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
			if err != io.EOF {
				// Unexpected error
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
			if err != io.EOF {
				// Unexpected error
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
func (es *ExecSession) sendOutput(msg *ExecOutputMessage) {
	select {
	case es.outputChan <- msg:
		es.touchActivity()
	case <-es.ctx.Done():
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
// 1. cleanup() cancels the context and closes stdin
// 2. StreamWithContext returns and closes the stdout/stderr pipes
// 3. The readers (readStdout/readStderr) unblock and finish
// 4. wg.Wait() waits for all goroutines to finish
//
// Idempotent: calling it again is safe.
func (es *ExecSession) Stop() error {
	// Trigger cleanup (cancel context, close stdin)
	es.cleanup()

	// Wait for all goroutines to finish
	// This is safe here because Stop() is called from outside,
	// not from within the goroutines themselves
	es.wg.Wait()

	return nil
}

// StopWithContext performs the same cleanup but bounds the wait for a remote
// executor that does not honor cancellation. The session is inactive even if
// the transport takes longer to finish; no additional waiter is spawned.
func (es *ExecSession) StopWithContext(ctx context.Context) error {
	es.cleanup()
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

// cleanup performs graceful resource cleanup (runs once).
//
// Cancels the context and closes the stdin pipe to start shutting the session down.
// Does NOT wait for the goroutines to finish — Stop() does that.
func (es *ExecSession) cleanup() {
	es.cleanupOnce.Do(func() {
		// 1. Cancel context (stops StreamWithContext)
		es.cancelFunc()

		// 2. Mark as inactive immediately (blocks new SendInput calls)
		es.active.Store(false)

		// 3. Close stdin pipe to signal EOF to the remote command
		// This allows the remote process to exit gracefully. The write end
		// only: the executor's stdin copy then ends on EOF, where a closed read
		// end made client-go log "Copying stdin failed" on every close.
		if es.stdinPipe != nil {
			_ = es.stdinPipe.Close()
		}

		// 4. Close terminal size queue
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
		//
		// The final worker closes outputChan after every sender has stopped.
	})
}
