// session_exec_close_stdin_test.go covers SendExecInput's close_stdin input:
// the command reads EOF after the data sent and the session keeps
// running, a repeated close succeeds, data afterwards and a close on a TTY
// session are FailedPrecondition.
package service

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	k8s "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/session"
)

// stdinEOFExecutor reports everything read from stdin once it reaches EOF and
// then runs until the session stops, like `cat > file && wc -c < file` that
// has not exited yet.
type stdinEOFExecutor struct{ got chan []byte }

func (e *stdinEOFExecutor) Stream(opts remotecommand.StreamOptions) error {
	return e.StreamWithContext(context.Background(), opts)
}

func (e *stdinEOFExecutor) StreamWithContext(ctx context.Context, opts remotecommand.StreamOptions) error {
	data, err := io.ReadAll(opts.Stdin)
	if err != nil {
		return err
	}
	e.got <- data
	<-ctx.Done()
	return nil
}

// newCloseStdinService registers a started exec session on cluster "prod",
// visible to every caller, and returns the service and the session ID.
func newCloseStdinService(t *testing.T, tty bool, executor remotecommand.Executor) (*SessionService, string) {
	t.Helper()
	restConfig := &rest.Config{Host: "https://127.0.0.1:1"}
	clientset, err := k8s.NewForConfig(restConfig)
	require.NoError(t, err)
	execSession, err := session.NewExecSession(context.Background(), &session.ExecConfig{
		ClusterName: "prod", Namespace: "default", PodName: "x", Command: []string{"cat"}, TTY: tty,
		Clientset: clientset, RestConfig: restConfig, Executor: executor,
	})
	require.NoError(t, err)
	require.NoError(t, execSession.Start())
	t.Cleanup(func() { _ = execSession.Stop() })
	manager := session.NewSessionManager()
	require.NoError(t, manager.Register(execSession))
	t.Cleanup(func() { _ = manager.Unregister(execSession.ID()) })
	return NewSessionService(manager, newVisCM(t, "prod"), visLogger(t)), execSession.ID()
}

func sendExecInput(svc *SessionService, id string, input any) error {
	req := &pbv1.SendInputRequest{SessionId: id}
	switch in := input.(type) {
	case []byte:
		req.Input = &pbv1.SendInputRequest_Data{Data: in}
	case *pbv1.CloseStdin:
		req.Input = &pbv1.SendInputRequest_CloseStdin{CloseStdin: in}
	}
	_, err := svc.SendExecInput(context.Background(), req)
	return err
}

func TestSendExecInput_CloseStdinEndsInputAndKeepsSession(t *testing.T) {
	executor := &stdinEOFExecutor{got: make(chan []byte, 1)}
	svc, id := newCloseStdinService(t, false, executor)

	require.NoError(t, sendExecInput(svc, id, []byte("payload")))
	require.NoError(t, sendExecInput(svc, id, &pbv1.CloseStdin{}))
	select {
	case got := <-executor.got:
		assert.Equal(t, "payload", string(got))
	case <-time.After(5 * time.Second):
		t.Fatal("the command did not read EOF on stdin")
	}

	assert.NoError(t, sendExecInput(svc, id, &pbv1.CloseStdin{}), "a repeated close succeeds")
	err := sendExecInput(svc, id, []byte("late"))
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Equal(t, "stdin is closed", status.Convert(err).Message())
}

func TestSendExecInput_CloseStdinOnTTYSessionIsFailedPrecondition(t *testing.T) {
	executor := &stdinEOFExecutor{got: make(chan []byte, 1)}
	svc, id := newCloseStdinService(t, true, executor)

	err := sendExecInput(svc, id, &pbv1.CloseStdin{})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Equal(t, session.ErrStdinCloseTTY.Error(), status.Convert(err).Message())
	require.NoError(t, sendExecInput(svc, id, []byte("still open")), "the TTY session keeps its input")
}
