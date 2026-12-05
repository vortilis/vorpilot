// logging.go - File-based logging for desktop debug builds
//
// Redirects os.Stdout and os.Stderr to log files via os.Pipe + a fan-out writer.
// Activated only when debugBuild=true (set via ldflags in Makefile).
//
// The fan-out is deliberately NOT io.MultiWriter: a destination that errors must
// not stop the goroutine draining the pipe, or the process deadlocks on its own
// output once the buffer fills. See tolerantMultiWriter.
//
// Panic capture: fd 2 is dup2'd directly to vorpilot-error.log so that Go runtime
// panic output (which bypasses os.Stderr and writes to fd 2 via syscall) is
// always captured. The pipe + timestampWriter handles Go-level stderr only.
//
// Log directory (LogDir):
//   macOS:   ~/Library/Logs/VorPilot/
//   Linux:   $XDG_STATE_HOME/VorPilot/logs/ (default ~/.local/state/VorPilot/logs/)
//   Windows: %LOCALAPPDATA%\VorPilot\logs\
//
// Files:
//   vorpilot.log           - all stdout (Scout slog + backend fmt.Printf)
//   vorpilot-error.log     - stderr only (errors, panics, runtime crashes)
//   vorpilot-frontend.log  - JS console.* output (via WriteLog binding)

package backend

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// maxFrontendLogMessage limits individual log messages from the frontend
// to prevent unbounded disk writes from malformed or excessive output.
const maxFrontendLogMessage = 16 * 1024 // 16 KiB per message

// logState holds file handles for cleanup
var logState struct {
	mu           sync.Mutex
	logFile      *os.File
	errFile      *os.File
	frontendFile *os.File
	origStdout   *os.File
	origStderr   *os.File
	stdoutPipeW  *os.File         // write end of stdout pipe
	stderrPipeW  *os.File         // write end of stderr pipe
	stdoutPipeR  *os.File         // read end of stdout pipe (for cleanup)
	stderrPipeR  *os.File         // read end of stderr pipe (for cleanup)
	errTsWriter  *timestampWriter // timestamps for error log
	copyDone     chan struct{}
	logDir       string // cached at init time
	initialized  bool
}

// timestampWriter wraps an io.Writer and prepends a timestamp to each line.
// Uses line buffering: accumulates bytes until \n, then writes the complete line
// with a timestamp prefix. Partial lines (no trailing \n) are flushed on close().
type timestampWriter struct {
	mu      sync.Mutex
	dest    io.Writer
	lineBuf []byte
}

// newTimestampWriter creates a writer that prepends [YYYY-MM-DD HH:MM:SS.mmm] to each line
// written to dest.
func newTimestampWriter(dest io.Writer) *timestampWriter {
	return &timestampWriter{dest: dest}
}

func (tw *timestampWriter) Write(p []byte) (int, error) {
	tw.mu.Lock()
	defer tw.mu.Unlock()

	total := len(p)
	for len(p) > 0 {
		idx := bytes.IndexByte(p, '\n')
		if idx < 0 {
			// No newline — buffer partial line
			tw.lineBuf = append(tw.lineBuf, p...)
			break
		}
		// Complete line found — write with timestamp
		tw.lineBuf = append(tw.lineBuf, p[:idx]...)
		ts := time.Now().Format("2006-01-02 15:04:05.000")
		// A log line that cannot be written has nowhere else to go (best effort,
		// like every write and close of the log files below).
		_, _ = fmt.Fprintf(tw.dest, "[%s] %s\n", ts, tw.lineBuf)
		tw.lineBuf = tw.lineBuf[:0]
		p = p[idx+1:]
	}
	return total, nil
}

// flush writes any remaining partial line with a timestamp.
func (tw *timestampWriter) flush() {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	if len(tw.lineBuf) > 0 {
		ts := time.Now().Format("2006-01-02 15:04:05.000")
		_, _ = fmt.Fprintf(tw.dest, "[%s] %s\n", ts, tw.lineBuf)
		tw.lineBuf = tw.lineBuf[:0]
	}
}

// tolerantMultiWriter fans each write out to every destination and reports
// success unconditionally.
//
// io.MultiWriter cannot be used here. It stops at the first destination that
// errors, so a dead terminal takes the log file down with it — and the error
// propagates out of the io.Copy that drains the pipe, ending that goroutine.
// With nobody reading, the next write to os.Stdout blocks as soon as the pipe
// buffer fills, and the process hangs before it ever opens a window.
//
// That is not hypothetical: a GUI-subsystem Windows binary owns no console, so
// its std handles are NULL and every write to them fails. The first line of
// output killed the reader and the app froze with only the two startup markers
// on disk — those are written to the file directly, bypassing the pipe.
//
// Reporting the full length keeps io.Copy alive even when every destination is
// broken. Draining the pipe is the property that must hold; delivering the bytes
// is best-effort by comparison.
type tolerantMultiWriter struct {
	dests []io.Writer
}

func (w *tolerantMultiWriter) Write(p []byte) (int, error) {
	for _, d := range w.dests {
		_, _ = d.Write(p)
	}
	return len(p), nil
}

// usableStdio reports whether f is a real, writable destination.
//
// Go hands back an *os.File even for a NULL Windows std handle, and it fails
// every operation. Stat is the cheapest way to ask without emitting anything.
// Keeping a dead handle out of the fan-out saves one failing syscall per line;
// correctness no longer rests on it, since tolerantMultiWriter survives the
// failure either way.
func usableStdio(f *os.File) bool {
	if f == nil {
		return false
	}
	_, err := f.Stat()
	return err == nil
}

// fanout builds the destination set for one of the copy goroutines, dropping
// orig when it is not a usable handle. rest is always kept — those are the log
// files, which are the whole point of the exercise.
func fanout(orig *os.File, rest ...io.Writer) *tolerantMultiWriter {
	dests := make([]io.Writer, 0, len(rest)+1)
	if usableStdio(orig) {
		dests = append(dests, orig)
	}
	return &tolerantMultiWriter{dests: append(dests, rest...)}
}

// LogDir returns the platform's place for this user's application logs.
func LogDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return logDirFor(runtime.GOOS, home, os.Getenv, os.TempDir())
}

// logDirFor is LogDir for an operating system, home directory and environment:
//   - macOS: ~/Library/Logs/VorPilot;
//   - Windows: %LOCALAPPDATA%\VorPilot\logs — the machine's own profile, not the
//     roaming %APPDATA% a domain profile copies between machines;
//   - Linux and the rest: $XDG_STATE_HOME/VorPilot/logs, by default
//     ~/.local/state/VorPilot/logs (the XDG base directories put logs in state).
//
// Without a home or the variable it needs, the logs go to the temporary
// directory rather than nowhere.
func logDirFor(goos, home string, getenv func(string) string, tmp string) string {
	switch goos {
	case "darwin":
		if home == "" {
			return tmp
		}
		return filepath.Join(home, "Library", "Logs", "VorPilot")
	case "windows":
		if local := getenv("LOCALAPPDATA"); local != "" {
			return filepath.Join(local, "VorPilot", "logs")
		}
		return tmp
	default:
		if state := getenv("XDG_STATE_HOME"); filepath.IsAbs(state) {
			return filepath.Join(state, "VorPilot", "logs")
		}
		if home == "" {
			return tmp
		}
		return filepath.Join(home, ".local", "state", "VorPilot", "logs")
	}
}

// openLogFile creates a log file with restricted permissions (owner-only read/write).
// Uses 0600 because log files may contain cluster names, resource names, and error details.
func openLogFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
}

// InitFileLogging sets up file logging if debugBuild is true.
// Must be called before any fmt.Print or log output.
// Safe to call with debugBuild=false (no-op).
func InitFileLogging(debugBuild bool) error {
	if !debugBuild {
		return nil
	}

	logState.mu.Lock()
	defer logState.mu.Unlock()

	if logState.initialized {
		return nil
	}

	dir := LogDir()
	if err := os.MkdirAll(dir, 0750); err != nil {
		return fmt.Errorf("failed to create log dir %s: %w", dir, err)
	}

	// Open log files (truncate on each launch -- no rotation)
	var err error
	logState.logFile, err = openLogFile(filepath.Join(dir, "vorpilot.log"))
	if err != nil {
		return fmt.Errorf("failed to create vorpilot.log: %w", err)
	}

	logState.errFile, err = openLogFile(filepath.Join(dir, "vorpilot-error.log"))
	if err != nil {
		_ = logState.logFile.Close()
		return fmt.Errorf("failed to create vorpilot-error.log: %w", err)
	}

	logState.frontendFile, err = openLogFile(filepath.Join(dir, "vorpilot-frontend.log"))
	if err != nil {
		_ = logState.logFile.Close()
		_ = logState.errFile.Close()
		return fmt.Errorf("failed to create vorpilot-frontend.log: %w", err)
	}

	// Redirect fd 2 directly to errFile BEFORE pipe setup.
	// Go runtime panic writes to fd 2 via syscall, bypassing os.Stderr.
	// Without this, panic output only goes to the terminal and is lost.
	if err := redirectFd2(logState.errFile); err != nil {
		// Non-fatal: pipe-based logging still works for Go-level stderr.
		// Only runtime panic output will be missing from vorpilot-error.log.
		fmt.Fprintf(os.Stderr, "[logging] warning: fd2 redirect failed: %v\n", err)
	}

	// Save originals
	logState.origStdout = os.Stdout
	logState.origStderr = os.Stderr

	// Channel to wait for io.Copy goroutines to drain during shutdown.
	// Both goroutines signal when done, so capacity = 2.
	logState.copyDone = make(chan struct{}, 2)

	// Redirect stdout: original terminal + logFile
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("failed to create stdout pipe: %w", err)
	}
	logState.stdoutPipeW = stdoutW
	logState.stdoutPipeR = stdoutR
	os.Stdout = stdoutW
	go func() {
		defer func() { logState.copyDone <- struct{}{} }()
		if _, err := io.Copy(fanout(logState.origStdout, logState.logFile), stdoutR); err != nil {
			// Write to original stderr (not redirected yet or already restored)
			_, _ = fmt.Fprintf(logState.origStderr, "[logging] stdout copy error: %v\n", err)
		}
	}()

	// Redirect stderr: original terminal + logFile + errFile (with timestamps)
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("failed to create stderr pipe: %w", err)
	}
	logState.stderrPipeW = stderrW
	logState.stderrPipeR = stderrR
	logState.errTsWriter = newTimestampWriter(logState.errFile)
	os.Stderr = stderrW
	go func() {
		defer func() { logState.copyDone <- struct{}{} }()
		if _, err := io.Copy(
			fanout(logState.origStderr, logState.logFile, logState.errTsWriter),
			stderrR,
		); err != nil {
			_, _ = fmt.Fprintf(logState.origStdout, "[logging] stderr copy error: %v\n", err)
		}
	}()

	logState.logDir = dir
	logState.initialized = true

	// Write startup marker
	_, _ = fmt.Fprintf(logState.logFile, "=== VorPilot debug logging started at %s ===\n",
		time.Now().Format(time.RFC3339))
	_, _ = fmt.Fprintf(logState.logFile, "=== Log dir: %s ===\n", dir)

	return nil
}

// CloseFileLogging flushes and closes log files, restores original stdout/stderr.
// Waits for io.Copy goroutines to drain before closing files to prevent
// writes to closed file handles.
func CloseFileLogging() {
	logState.mu.Lock()

	if !logState.initialized {
		logState.mu.Unlock()
		return
	}

	// Restore original descriptors first so no new writes go to pipes
	os.Stdout = logState.origStdout
	os.Stderr = logState.origStderr

	// Close pipe write ends -- this causes io.Copy to see EOF and return
	if logState.stdoutPipeW != nil {
		_ = logState.stdoutPipeW.Close()
	}
	if logState.stderrPipeW != nil {
		_ = logState.stderrPipeW.Close()
	}

	copyDone := logState.copyDone
	logState.initialized = false
	logState.mu.Unlock()

	// Wait for both io.Copy goroutines to finish draining (outside lock).
	// This ensures all buffered data is written before we close files.
	// Timeout after 2s to avoid blocking app exit if something goes wrong.
	deadline := time.After(2 * time.Second)
	for i := 0; i < 2; i++ {
		select {
		case <-copyDone:
		case <-deadline:
			// Timed out waiting for goroutines -- proceed with cleanup
			_, _ = fmt.Fprintf(logState.origStderr, "[logging] timeout waiting for copy goroutines\n")
			goto cleanup
		}
	}

cleanup:
	// Close pipe read ends (safe now that goroutines are done)
	if logState.stdoutPipeR != nil {
		_ = logState.stdoutPipeR.Close()
	}
	if logState.stderrPipeR != nil {
		_ = logState.stderrPipeR.Close()
	}

	// Flush timestamp writer so remaining buffered lines are written before closing errFile
	if logState.errTsWriter != nil {
		logState.errTsWriter.flush()
	}

	// Close log files
	if logState.logFile != nil {
		_ = logState.logFile.Close()
	}
	if logState.errFile != nil {
		_ = logState.errFile.Close()
	}
	if logState.frontendFile != nil {
		_ = logState.frontendFile.Close()
	}
}

// WriteFrontendLog writes a timestamped entry to vorpilot-frontend.log.
// Safe to call when logging is not initialized (no-op).
// Messages exceeding maxFrontendLogMessage are truncated.
func WriteFrontendLog(level, message string) {
	logState.mu.Lock()
	defer logState.mu.Unlock()

	if !logState.initialized || logState.frontendFile == nil {
		return
	}

	// Truncate oversized messages to prevent unbounded disk writes
	if len(message) > maxFrontendLogMessage {
		message = message[:maxFrontendLogMessage] + "...[truncated]"
	}

	timestamp := time.Now().Format("2006-01-02 15:04:05.000")
	_, _ = fmt.Fprintf(logState.frontendFile, "[%s] [%s] %s\n", timestamp, level, message)
}

// GetLogDir returns the log directory path (for UI display).
// Returns empty string if logging is not initialized.
func GetLogDir() string {
	logState.mu.Lock()
	defer logState.mu.Unlock()
	if !logState.initialized {
		return ""
	}
	return logState.logDir
}
