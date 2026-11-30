// exec_close_stdin_test.go covers ExecSession.CloseStdin: the
// command reads EOF after the data already sent while the session keeps
// running, its output and EXIT still arrive — the last output before EXIT —
// repeated calls succeed, input afterwards is ErrStdinClosed, TTY and inactive
// sessions refuse it. A stdin write waiting on an executor that never reads
// stdin fails once the executor returns.
package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
)

// stdinDrainExecutor reads stdin to EOF, reports what it read on got, then
// stays in StreamWithContext until release is closed or ctx ends — a command
// that keeps running after its input ended.
type stdinDrainExecutor struct {
	got     chan []byte
	release chan struct{}
}

func newStdinDrainExecutor() *stdinDrainExecutor {
	return &stdinDrainExecutor{got: make(chan []byte, 1), release: make(chan struct{})}
}

func (e *stdinDrainExecutor) Stream(opts remotecommand.StreamOptions) error {
	return e.StreamWithContext(context.Background(), opts)
}

func (e *stdinDrainExecutor) StreamWithContext(ctx context.Context, opts remotecommand.StreamOptions) error {
	data, err := io.ReadAll(opts.Stdin)
	if err != nil {
		return err
	}
	e.got <- data
	select {
	case <-e.release:
	case <-ctx.Done():
	}
	return nil
}

func newCloseStdinSession(t *testing.T, tty bool, executor remotecommand.Executor) *ExecSession {
	t.Helper()
	es, err := NewExecSession(context.Background(), &ExecConfig{
		ClusterName: "c", Namespace: "default", PodName: "p", Command: []string{"cat"},
		TTY: tty, Clientset: fake.NewSimpleClientset(), RestConfig: &rest.Config{Host: "https://localhost:6443"},
		SkipExecutorSetup: executor == nil, Executor: executor,
	})
	require.NoError(t, err)
	if executor != nil {
		require.NoError(t, es.Start())
		t.Cleanup(func() { _ = es.Stop() })
	}
	return es
}

func receiveStdin(t *testing.T, e *stdinDrainExecutor) []byte {
	t.Helper()
	select {
	case data := <-e.got:
		return data
	case <-time.After(5 * time.Second):
		t.Fatal("the command did not read EOF on stdin")
		return nil
	}
}

func TestCloseStdin_CommandReadsEOFAfterDataAndSessionStaysActive(t *testing.T) {
	executor := newStdinDrainExecutor()
	es := newCloseStdinSession(t, false, executor)

	require.NoError(t, es.SendInput([]byte("first ")))
	require.NoError(t, es.SendInput([]byte("second")))
	require.NoError(t, es.CloseStdin())

	assert.Equal(t, "first second", string(receiveStdin(t, executor)))
	assert.True(t, es.IsActive(), "closing stdin does not stop the session")
	assert.NoError(t, es.CloseStdin(), "a repeated close succeeds")
	assert.ErrorIs(t, es.SendInput([]byte("late")), ErrStdinClosed)

	close(executor.release)
	select {
	case <-es.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the session did not end after the command returned")
	}
	assert.False(t, es.IsActive())
}

func TestCloseStdin_EmptyInputIsEOF(t *testing.T) {
	executor := newStdinDrainExecutor()
	es := newCloseStdinSession(t, false, executor)

	require.NoError(t, es.CloseStdin())
	assert.Empty(t, receiveStdin(t, executor))
	close(executor.release)
}

// countingExecutor reads stdin to EOF, writes the byte count to stdout and
// returns at once — like `cat > f && wc -c < f`: its only output is the last
// thing it does.
type countingExecutor struct{}

func (countingExecutor) Stream(opts remotecommand.StreamOptions) error {
	return countingExecutor{}.StreamWithContext(context.Background(), opts)
}

func (countingExecutor) StreamWithContext(_ context.Context, opts remotecommand.StreamOptions) error {
	data, err := io.ReadAll(opts.Stdin)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(opts.Stdout, "%d\n", len(data))
	return err
}

// The command's output and EXIT 0 still arrive after CloseStdin, and the last
// output always precedes EXIT, which ends the client's stream.
func TestCloseStdin_LastOutputPrecedesExit(t *testing.T) {
	for i := 0; i < 200; i++ {
		es := newCloseStdinSession(t, false, countingExecutor{})
		require.NoError(t, es.SendInput([]byte("12345")))
		require.NoError(t, es.CloseStdin())

		var stdout string
		for msg := range es.OutputChan() {
			switch msg.Type {
			case ExecOutputStdout:
				stdout += string(msg.Data)
			case ExecOutputExit:
				require.Equal(t, "5\n", stdout, "iteration %d: output after EXIT", i)
				assert.Equal(t, int32(0), msg.ExitCode)
			case ExecOutputError:
				t.Fatalf("iteration %d: unexpected error %v", i, msg.Error)
			}
		}
	}
}

// unreadStdinExecutor never reads stdin and fails when released — an exec
// whose upgrade failed (pod gone, tunnel down) after the session started.
type unreadStdinExecutor struct{ release chan struct{} }

func (e *unreadStdinExecutor) Stream(opts remotecommand.StreamOptions) error {
	return e.StreamWithContext(context.Background(), opts)
}

func (e *unreadStdinExecutor) StreamWithContext(context.Context, remotecommand.StreamOptions) error {
	<-e.release
	return errors.New("unable to upgrade connection: pod not found")
}

// A write waiting in the stdin pipe fails as soon as the executor returns,
// instead of waiting for the session reaper.
func TestSendInput_FailsOnceExecutorEndsWithoutReadingStdin(t *testing.T) {
	executor := &unreadStdinExecutor{release: make(chan struct{})}
	es := newCloseStdinSession(t, false, executor)

	result := make(chan error, 1)
	go func() { result <- es.SendInput([]byte("data")) }()
	time.Sleep(50 * time.Millisecond) // let the write block in the pipe
	close(executor.release)

	select {
	case err := <-result:
		assert.Error(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("SendInput still blocked after the executor returned")
	}
	assert.False(t, es.IsActive())
}

// copyingExecutor copies stdin the way client-go's executors do — in a
// goroutine nobody waits for — and reports how that copy ended on copied. It
// stays in StreamWithContext until release is closed or ctx ends.
type copyingExecutor struct {
	copied  chan error
	release chan struct{}
}

func newCopyingExecutor() *copyingExecutor {
	return &copyingExecutor{copied: make(chan error, 1), release: make(chan struct{})}
}

func (e *copyingExecutor) Stream(opts remotecommand.StreamOptions) error {
	return e.StreamWithContext(context.Background(), opts)
}

func (e *copyingExecutor) StreamWithContext(ctx context.Context, opts remotecommand.StreamOptions) error {
	go func() {
		_, err := io.Copy(io.Discard, opts.Stdin)
		e.copied <- err
	}()
	select {
	case <-e.release:
	case <-ctx.Done():
	}
	return nil
}

func copyResult(t *testing.T, e *copyingExecutor) error {
	t.Helper()
	select {
	case err := <-e.copied:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("the stdin copy never ended")
		return nil
	}
}

// client-go logs a failed stdin copy as an ERROR. The copy must end
// on EOF both when the client closes the session and when the command ends by
// itself, not on a closed pipe.
func TestStdinCopyEndsCleanlyWhenTheClientCloses(t *testing.T) {
	executor := newCopyingExecutor()
	es := newCloseStdinSession(t, true, executor)
	require.NoError(t, es.SendInput([]byte("ls\n")))
	time.Sleep(20 * time.Millisecond) // the copy waits for more input
	require.NoError(t, es.Stop())
	assert.NoError(t, copyResult(t, executor))
}

func TestStdinCopyEndsCleanlyWhenTheCommandEnds(t *testing.T) {
	executor := newCopyingExecutor()
	newCloseStdinSession(t, true, executor)
	time.Sleep(20 * time.Millisecond)
	close(executor.release) // the command exits; its stdin copy is still reading
	assert.NoError(t, copyResult(t, executor))
}

func TestCloseStdin_TTYSessionRefuses(t *testing.T) {
	es := newCloseStdinSession(t, true, nil)
	assert.ErrorIs(t, es.CloseStdin(), ErrStdinCloseTTY)
	assert.False(t, es.stdinClosed.Load())
}

func TestCloseStdin_InactiveSessionRefuses(t *testing.T) {
	es := newCloseStdinSession(t, false, nil)
	err := es.CloseStdin()
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrStdinCloseTTY))
	assert.Contains(t, err.Error(), "is not active")
	assert.False(t, es.stdinClosed.Load(), "a refused close leaves stdin open")
}
