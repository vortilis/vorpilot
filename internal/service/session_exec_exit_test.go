// session_exec_exit_test.go covers how an exec session's end reaches the
// client: WatchExecOutput streams the command's own exit code as one
// ExitEvent with no ErrorEvent before it, and a lost status as one
// non-recoverable ErrorEvent; an exit is classified as a deleted pod only when
// the pod is gone, not when reading it failed; a kill in a debug container
// names the container's end, not memory; a closing session's exit reads
// no pod, and a terminal Scout closed says why (SESSION_CLOSED).
package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/remotecommand"
	utilexec "k8s.io/client-go/util/exec"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/session"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// recordingExecStream keeps what WatchExecOutput sent.
type recordingExecStream struct {
	grpc.ServerStream
	ctx  context.Context
	sent []*pbv1.ExecOutput
}

func (s *recordingExecStream) Context() context.Context { return s.ctx }

func (s *recordingExecStream) Send(out *pbv1.ExecOutput) error {
	s.sent = append(s.sent, out)
	return nil
}

// resultExecutor ends the stream at once with result.
type resultExecutor struct{ result error }

func (e resultExecutor) Stream(remotecommand.StreamOptions) error { return e.result }

func (e resultExecutor) StreamWithContext(context.Context, remotecommand.StreamOptions) error {
	return e.result
}

func TestWatchExecOutput_StreamsTheCommandsExitCodeAndALostStatus(t *testing.T) {
	for _, tt := range []struct {
		name     string
		result   error
		wantExit bool
		wantCode int32
	}{
		{name: "exit code 3", result: utilexec.CodeExitError{Err: errors.New("command terminated with exit code 3"), Code: 3}, wantExit: true, wantCode: 3},
		{name: "lost status", result: kubernetes.ErrExecStatusMissing},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cm, _ := newHiddenCM(t, clusteraccess.OutcomeVisible)
			svc, _, id := newVisExecSession(t, cm, visExecOwner, resultExecutor{result: tt.result})
			stream := &recordingExecStream{ctx: visUserCtx()}

			require.NoError(t, svc.WatchExecOutput(&pbv1.WatchOutputRequest{SessionId: id}, stream))
			require.Len(t, stream.sent, 1, "one terminal event")
			got := stream.sent[0]
			if tt.wantExit {
				require.NotNil(t, got.GetExit(), "an ExitEvent, not an ErrorEvent")
				assert.Equal(t, tt.wantCode, got.GetExit().GetExitCode())
				return
			}
			require.NotNil(t, got.GetError())
			assert.False(t, got.GetError().GetRecoverable())
		})
	}
}

// A shell asked to end by the close exits 130; nobody reads that exit any
// more, so it costs no pod lookup. A live session's exit is classified.
func TestBuildExecOutput_ClosingSessionsExitReadsNoPod(t *testing.T) {
	for _, closing := range []bool{false, true} {
		clientset := fake.NewSimpleClientset()
		var podReads int
		clientset.PrependReactor("get", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
			podReads++
			return false, nil, nil
		})
		es, err := session.NewExecSession(context.Background(), &session.ExecConfig{
			ClusterName: "c", Namespace: "default", PodName: "x", Command: []string{"sh"},
			Clientset: clientset, RestConfig: &rest.Config{Host: "https://localhost:6443"}, SkipExecutorSetup: true,
		})
		require.NoError(t, err)
		if closing {
			require.NoError(t, es.Stop())
		}

		out, terminal := (&SessionService{}).buildExecOutput(context.Background(), es,
			&session.ExecOutputMessage{Type: session.ExecOutputExit, ExitCode: 130})
		assert.True(t, terminal)
		assert.Equal(t, int32(130), out.GetExit().GetExitCode())
		if closing {
			assert.Zero(t, podReads, "a closing session's exit reads no pod")
			assert.Equal(t, pbv1.ExitReason_EXIT_REASON_UNSPECIFIED, out.GetExit().GetReason(),
				"a close its client asked for tells it nothing")
			assert.Empty(t, out.GetExit().GetMessage())
		} else {
			assert.Equal(t, 1, podReads, "a live session's exit is classified")
		}
	}
}

// closedExecSession is a stopped session (no executor), TTY or not.
func closedExecSession(t *testing.T, tty bool) *session.ExecSession {
	t.Helper()
	es, err := session.NewExecSession(context.Background(), &session.ExecConfig{
		ClusterName: "c", Namespace: "default", PodName: "x", Command: []string{"sh"}, TTY: tty,
		Clientset: fake.NewSimpleClientset(), RestConfig: &rest.Config{Host: "https://localhost:6443"}, SkipExecutorSetup: true,
	})
	require.NoError(t, err)
	require.NoError(t, es.Stop())
	return es
}

// A terminal session Scout closed ends with SESSION_CLOSED and why, not with
// the code its shell answered the close keys with; a shell that ignored them
// was cut, and its client still learns why, with code -1.
func TestBuildExecOutput_ScoutsCloseSaysWhy(t *testing.T) {
	es := closedExecSession(t, true)
	svc := &SessionService{sessionManager: session.NewSessionManager()}
	closedBy := func(typ session.ExecOutputType, code int32) *session.ExecOutputMessage {
		return &session.ExecOutputMessage{Type: typ, ExitCode: code, Error: context.Canceled,
			Closing: true, CloseCause: session.ExecCloseClusterChanged}
	}

	out, terminal := svc.buildExecOutput(context.Background(), es, closedBy(session.ExecOutputExit, 130))
	assert.True(t, terminal)
	assert.Equal(t, pbv1.ExitReason_EXIT_REASON_SESSION_CLOSED, out.GetExit().GetReason())
	assert.Equal(t, "Session closed: the cluster's connection settings changed", out.GetExit().GetMessage())
	assert.Equal(t, int32(130), out.GetExit().GetExitCode())

	out, terminal = svc.buildExecOutput(context.Background(), es, closedBy(session.ExecOutputError, 0))
	assert.True(t, terminal)
	require.NotNil(t, out.GetExit(), "an ExitEvent, not an ErrorEvent")
	assert.Equal(t, pbv1.ExitReason_EXIT_REASON_SESSION_CLOSED, out.GetExit().GetReason())
	assert.Equal(t, int32(-1), out.GetExit().GetExitCode(), "a cut is never read as a success")
}

// The rest end as they always did: a command that ended by itself before the
// close began keeps its own code; a close its client asked for keeps its
// error; a session without a TTY — a program reads its result — keeps an
// error as a failure.
func TestBuildExecOutput_OnlyScoutsCloseOfATerminalSaysWhy(t *testing.T) {
	svc := &SessionService{sessionManager: session.NewSessionManager()}

	out, _ := svc.buildExecOutput(context.Background(), closedExecSession(t, true),
		&session.ExecOutputMessage{Type: session.ExecOutputExit, ExitCode: 3})
	assert.Equal(t, pbv1.ExitReason_EXIT_REASON_UNSPECIFIED, out.GetExit().GetReason(), "ended before the close")
	assert.Equal(t, int32(3), out.GetExit().GetExitCode())

	out, _ = svc.buildExecOutput(context.Background(), closedExecSession(t, true),
		&session.ExecOutputMessage{Type: session.ExecOutputError, Error: context.Canceled,
			Closing: true, CloseCause: session.ExecCloseRequested})
	assert.NotNil(t, out.GetError(), "a close its client asked for")

	out, _ = svc.buildExecOutput(context.Background(), closedExecSession(t, false),
		&session.ExecOutputMessage{Type: session.ExecOutputError, Error: context.Canceled,
			Closing: true, CloseCause: session.ExecCloseClusterChanged})
	assert.NotNil(t, out.GetError(), "no TTY: the cut stays a failure")
}

func TestExecCloseMessage(t *testing.T) {
	manager := session.NewSessionManager()
	log, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelError, Format: "json", Output: "stdout"})
	require.NoError(t, err)
	manager.Start(context.Background(), &config.SessionsConfig{ExecIdleTTL: 30 * time.Minute, ReaperInterval: time.Hour}, log)
	t.Cleanup(manager.Stop)
	svc := &SessionService{sessionManager: manager}

	for cause, want := range map[session.ExecCloseCause]string{
		session.ExecCloseRequested:          "",
		session.ExecCloseIdle:               "Session closed after 30 minutes without activity",
		session.ExecCloseShutdown:           "Session closed: the server is shutting down",
		session.ExecCloseClusterRemoved:     "Session closed: the cluster was removed",
		session.ExecCloseClusterChanged:     "Session closed: the cluster's connection settings changed",
		session.ExecCloseCredentialsChanged: "Session closed: the cluster's credentials changed",
		session.ExecCloseAccessChanged:      "Session closed: your access to the cluster changed",
	} {
		assert.Equal(t, want, svc.execCloseMessage(cause), "cause %d", cause)
	}
}

func TestIdleSpan(t *testing.T) {
	for ttl, want := range map[time.Duration]string{
		30 * time.Minute: "30 minutes",
		time.Minute:      "1 minute",
		time.Hour:        "1 hour",
		2 * time.Hour:    "2 hours",
		90 * time.Second: "1m30s",
		0:                "a while",
	} {
		assert.Equal(t, want, idleSpan(ttl), "ttl %s", ttl)
	}
}

// A debug container that ends kills its terminals; that is not an
// out-of-memory kill, whatever state the kubelet has reported so far.
func TestClassifyExitReason_KilledInADebugContainer(t *testing.T) {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: "default"}, Spec: corev1.PodSpec{
		Containers:          []corev1.Container{{Name: "app"}},
		EphemeralContainers: []corev1.EphemeralContainer{{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "debugger-a"}}},
	}}
	for container, want := range map[string]string{
		"debugger-a": "the debug container may have ended",
		"app":        "likely OOMKilled",
	} {
		es, err := session.NewExecSession(context.Background(), &session.ExecConfig{
			ClusterName: "c", Namespace: "default", PodName: "x", Container: container, Command: []string{"sh"},
			Clientset: fake.NewSimpleClientset(pod), RestConfig: &rest.Config{Host: "https://localhost:6443"}, SkipExecutorSetup: true,
		})
		require.NoError(t, err)
		reason, message := (&SessionService{}).classifyExitReason(137, es, context.Background())
		assert.Equal(t, pbv1.ExitReason_EXIT_REASON_SIGNAL, reason, container)
		assert.Contains(t, message, want, container)
	}
}

func TestClassifyExitReason_DeletedPodOnlyWhenThePodIsGone(t *testing.T) {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: "default"}}
	readFails := fake.NewSimpleClientset()
	readFails.PrependReactor("get", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New(`pods "x" is forbidden`)
	})
	for _, tt := range []struct {
		name       string
		clientset  *fake.Clientset
		wantReason pbv1.ExitReason
	}{
		{name: "the pod is gone", clientset: fake.NewSimpleClientset(), wantReason: pbv1.ExitReason_EXIT_REASON_POD_DELETED},
		{name: "the pod is there", clientset: fake.NewSimpleClientset(pod), wantReason: pbv1.ExitReason_EXIT_REASON_UNSPECIFIED},
		{name: "reading the pod failed", clientset: readFails, wantReason: pbv1.ExitReason_EXIT_REASON_UNSPECIFIED},
	} {
		t.Run(tt.name, func(t *testing.T) {
			es, err := session.NewExecSession(context.Background(), &session.ExecConfig{
				ClusterName: "c", Namespace: "default", PodName: "x", Command: []string{"sh"},
				Clientset: tt.clientset, RestConfig: &rest.Config{Host: "https://localhost:6443"}, SkipExecutorSetup: true,
			})
			require.NoError(t, err)
			reason, message := (&SessionService{}).classifyExitReason(3, es, context.Background())
			assert.Equal(t, tt.wantReason, reason, message)
		})
	}
}
