// exec_close_test.go covers the close of an exec session (exec_close.go): a
// TTY shell gets ^C ^C, ^D and ends by itself within the close grace; one
// that ignores the keys is cut when the grace runs out; no grace, no TTY or the
// caller's deadline cut at once; output nobody reads does not hold the shell;
// a read end closed by the cut is not reported, while the terminal message
// still goes out after it; the executor's errors after the close began go to
// the info level.
package session

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/klog/v2"
)

// shellExecutor plays a TTY shell: it records stdin and ends by itself on ^D,
// or is cut when ctx ends. With ignoreKeys it never ends by itself (a
// full-screen program); with chatty it writes output until it ends and, like
// client-go's executors, returns only once that output was taken.
type shellExecutor struct {
	ignoreKeys bool
	chatty     bool
	mu         sync.Mutex
	got        []byte
	cut        atomic.Bool
	stdinDone  chan struct{} // closed when the shell stops reading stdin
}

func (e *shellExecutor) Stream(opts remotecommand.StreamOptions) error {
	return e.StreamWithContext(context.Background(), opts)
}

func (e *shellExecutor) StreamWithContext(ctx context.Context, opts remotecommand.StreamOptions) error {
	eof := make(chan struct{})
	e.mu.Lock()
	e.stdinDone = make(chan struct{})
	stdinDone := e.stdinDone
	e.mu.Unlock()
	go func() {
		defer close(stdinDone)
		buf := make([]byte, 64)
		for {
			n, err := opts.Stdin.Read(buf)
			if n > 0 {
				e.mu.Lock()
				e.got = append(e.got, buf[:n]...)
				e.mu.Unlock()
				if !e.ignoreKeys && bytes.IndexByte(buf[:n], 0x04) >= 0 {
					close(eof)
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	stopWriting := make(chan struct{})
	written := make(chan struct{})
	go func() {
		defer close(written)
		chunk := bytes.Repeat([]byte("x"), 1024)
		for e.chatty {
			select {
			case <-stopWriting:
				return
			default:
			}
			if _, err := opts.Stdout.Write(chunk); err != nil {
				return
			}
		}
	}()
	select {
	case <-eof:
		close(stopWriting)
		<-written
		return nil
	case <-ctx.Done():
		e.cut.Store(true)
		close(stopWriting)
		return ctx.Err()
	}
}

// received is what the shell read from stdin, once it stopped reading (the
// stream ended or stdin was closed by the cut).
func (e *shellExecutor) received() []byte {
	e.mu.Lock()
	stdinDone := e.stdinDone
	e.mu.Unlock()
	if stdinDone != nil {
		select {
		case <-stdinDone:
		case <-time.After(time.Second):
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]byte(nil), e.got...)
}

func newShellSession(t *testing.T, tty bool, grace time.Duration, executor remotecommand.Executor) *ExecSession {
	t.Helper()
	es, err := NewExecSession(context.Background(), &ExecConfig{
		ClusterName: "c", Namespace: "default", PodName: "p", Command: []string{"sh"},
		TTY: tty, CloseGrace: grace, Clientset: fake.NewSimpleClientset(),
		RestConfig: &rest.Config{Host: "https://localhost:6443"}, Executor: executor,
	})
	require.NoError(t, err)
	require.NoError(t, es.Start())
	return es
}

func TestCloseTTY_ShellEndsOnTheCloseKeys(t *testing.T) {
	shell := &shellExecutor{}
	es := newShellSession(t, true, 2*time.Second, shell)

	start := time.Now()
	require.NoError(t, es.Stop())
	assert.Less(t, time.Since(start), time.Second)
	assert.False(t, shell.cut.Load(), "the shell ended by itself, not by the cut")
	got := shell.received()
	assert.True(t, bytes.HasPrefix(got, []byte("\x03\x03")), "the close starts with ^C ^C, got %q", got)
	assert.Contains(t, string(got), "\x04")
}

func TestCloseTTY_ShellThatIgnoresTheKeysIsCutWhenTheGraceRunsOut(t *testing.T) {
	shell := &shellExecutor{ignoreKeys: true}
	es := newShellSession(t, true, 600*time.Millisecond, shell)

	start := time.Now()
	require.NoError(t, es.Stop())
	elapsed := time.Since(start)
	assert.GreaterOrEqual(t, elapsed, 600*time.Millisecond)
	assert.Less(t, elapsed, 1700*time.Millisecond)
	assert.True(t, shell.cut.Load())
	assert.True(t, strings.HasPrefix(string(shell.received()), "\x03\x03\x04\x03\x03"),
		"the rounds repeat, got %q", shell.received())
}

func TestClose_NoGraceNoTTYOrTheCallersDeadlineCutAtOnce(t *testing.T) {
	for _, tt := range []struct {
		name  string
		tty   bool
		grace time.Duration
		stop  func(*ExecSession)
	}{
		{name: "no grace", tty: true, grace: 0, stop: func(es *ExecSession) { _ = es.Stop() }},
		{name: "no TTY", tty: false, grace: 2 * time.Second, stop: func(es *ExecSession) { _ = es.Stop() }},
		{name: "the caller's deadline", tty: true, grace: 2 * time.Second, stop: func(es *ExecSession) {
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer cancel()
			_ = es.StopWithContext(ctx)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			shell := &shellExecutor{ignoreKeys: true}
			es := newShellSession(t, tt.tty, tt.grace, shell)

			start := time.Now()
			tt.stop(es)
			assert.Less(t, time.Since(start), time.Second)
			_ = es.Stop()
			assert.True(t, shell.cut.Load())
			if !tt.tty || tt.grace == 0 {
				assert.Empty(t, shell.received(), "no close keys")
			}
		})
	}
}

func TestCloseTTY_OutputNobodyReadsDoesNotHoldTheShell(t *testing.T) {
	shell := &shellExecutor{chatty: true}
	es := newShellSession(t, true, 2*time.Second, shell)
	time.Sleep(100 * time.Millisecond) // the output channel fills up, nobody reads it

	start := time.Now()
	require.NoError(t, es.Stop())
	assert.Less(t, time.Since(start), time.Second)
	assert.False(t, shell.cut.Load(), "the shell read ^D and ended by itself")
}

func TestClose_ReadEndClosedByTheCutIsNotReported(t *testing.T) {
	es := newShellSession(t, false, 0, &shellExecutor{ignoreKeys: true})
	require.NoError(t, es.Stop())
	for msg := range es.OutputChan() {
		if msg.Type == ExecOutputError {
			assert.NotContains(t, msg.Error.Error(), "read error")
		}
	}
}

// A shell that ignored the close keys is cut, and its session still ends with
// one terminal message, so a client watching a session Scout closed learns
// why. Repeated: before, the cut raced the send and dropped it at random.
func TestClose_CutStillSendsTheTerminalMessage(t *testing.T) {
	for range 20 {
		es := newShellSession(t, true, 0, &shellExecutor{ignoreKeys: true})
		require.NoError(t, es.Stop())
		var terminal int
		for msg := range es.OutputChan() {
			if msg.Type == ExecOutputExit || msg.Type == ExecOutputError {
				terminal++
			}
		}
		require.Equal(t, 1, terminal, "one terminal message after the cut")
	}
}

// recordingSink records the level, name and fields of each entry.
type recordingSink struct {
	mu      *sync.Mutex
	entries *[]string
	name    string
}

func newRecordingSink() recordingSink {
	return recordingSink{mu: &sync.Mutex{}, entries: &[]string{}}
}

func (s recordingSink) Init(logr.RuntimeInfo) {}
func (s recordingSink) Enabled(int) bool      { return true }
func (s recordingSink) Info(_ int, msg string, kv ...any) {
	s.record("info", msg, kv)
}
func (s recordingSink) Error(err error, msg string, kv ...any) {
	s.record("error", msg, append(kv, "error", err.Error()))
}
func (s recordingSink) WithValues(...any) logr.LogSink { return s }
func (s recordingSink) WithName(name string) logr.LogSink {
	s.name = name
	return s
}
func (s recordingSink) record(level, msg string, kv []any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := level + " " + s.name + ": " + msg
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i] == "error" {
			entry += " error=" + kv[i+1].(string)
		}
	}
	*s.entries = append(*s.entries, entry)
}

// client-go reports a broken stream's copies through runtime.HandleErrorWithLogger
// with the stream context's logger: an error before the close stays an error,
// one after it is the close's own and goes to the info level.
func TestClosingLogger_LowersTheExecutorsErrorsOnceTheCloseBegan(t *testing.T) {
	sink := newRecordingSink()
	closeStarted := make(chan struct{})
	logger := logr.New(closingLogSink{LogSink: sink, closeStarted: closeStarted})

	runtime.HandleErrorWithLogger(logger, errors.New("connection reset by peer"), "Copying stdout failed")
	close(closeStarted)
	runtime.HandleErrorWithLogger(logger, errors.New("use of closed network connection"), "Waiting for server to close stdin failed")

	assert.Equal(t, []string{
		"error UnhandledError: Copying stdout failed error=connection reset by peer",
		"info UnhandledError: Waiting for server to close stdin failed error=use of closed network connection",
	}, *sink.entries)
}

// depthSink is a pointer sink, like klog's process-wide fallback: it counts
// Init calls on itself and carries a call depth.
type depthSink struct {
	inits int
	depth int
}

func (s *depthSink) Init(logr.RuntimeInfo)          { s.inits++ }
func (s *depthSink) Enabled(int) bool               { return true }
func (s *depthSink) Info(int, string, ...any)       {}
func (s *depthSink) Error(error, string, ...any)    {}
func (s *depthSink) WithValues(...any) logr.LogSink { return s }
func (s *depthSink) WithName(string) logr.LogSink   { return s }
func (s *depthSink) WithCallDepth(depth int) logr.LogSink {
	return &depthSink{depth: s.depth + depth}
}

// The executor's logger is built per session from the process's logger: it
// must not call Init on that shared sink (klog's fallback would change its
// call depth for everyone), and it accounts for the wrapper's own frame.
func TestClosingLogger_LeavesTheSharedSinkAloneAndCountsItsFrame(t *testing.T) {
	shared := &depthSink{}
	base := logr.Logger{}.WithSink(shared)

	logger := closingLogger(base, make(chan struct{}))
	assert.Zero(t, shared.inits, "Init was called on the shared sink")
	assert.Zero(t, shared.depth, "the shared sink was changed")

	wrapped, ok := logger.GetSink().(closingLogSink)
	require.True(t, ok)
	assert.Equal(t, 1, wrapped.LogSink.(*depthSink).depth, "the wrapper's frame")

	deeper, ok := logger.WithCallDepth(3).GetSink().(closingLogSink)
	require.True(t, ok, "WithCallDepth keeps the wrapper")
	assert.Equal(t, 4, deeper.LogSink.(*depthSink).depth)
}

func TestExecSessionContextCarriesTheClosingLogger(t *testing.T) {
	es := newShellSession(t, true, 0, &shellExecutor{ignoreKeys: true})
	defer func() { _ = es.Stop() }()
	_, ok := klog.FromContext(es.ctx).GetSink().(closingLogSink)
	assert.True(t, ok, "the executor's context logger lowers the errors of the close")
}
