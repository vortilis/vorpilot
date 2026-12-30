// session_exec_visibility_test.go covers who may use an exec session
// (SendExecInput, WatchExecOutput, CloseExecSession): its owner alone. Anyone
// else gets exactly the answer of an unknown session ID and closes nothing. An
// owner whose cluster is hidden gets that answer too and the session is closed,
// within the credential session close timeout even if the executor ignores
// cancellation; a policy not loaded is Unavailable and keeps the session; where
// there are no users the session works. The end of WatchExecOutput's
// stream (StreamGate closure, client disconnect) closes the session within the
// same bound.
package service

import (
	"context"
	"strings"
	"sync"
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
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/core/session"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// visExecOwner is the creator of the fixture sessions: the visUserCtx user.
var visExecOwner = session.Owner{User: "alice@example.com", Groups: []string{"dev"}}

// newVisExecService registers an exec session on cluster "prod", owned by the
// visUserCtx user, that was never started (no executor runs; Stop is
// immediate) and returns the service and the session ID.
func newVisExecService(t *testing.T, cm *kubernetes.ClusterManager) (*SessionService, *session.SessionManager, string) {
	t.Helper()
	return newVisExecSession(t, cm, visExecOwner, nil)
}

// newVisExecSession registers an exec session on cluster "prod" with the given
// owner. With an executor the session is started on it (its workers run until
// the executor returns); without one it is never started.
func newVisExecSession(t *testing.T, cm *kubernetes.ClusterManager, owner session.Owner, executor remotecommand.Executor) (*SessionService, *session.SessionManager, string) {
	t.Helper()
	restConfig := &rest.Config{Host: "https://127.0.0.1:1"}
	clientset, err := k8s.NewForConfig(restConfig)
	require.NoError(t, err)
	execSession, err := session.NewExecSession(context.Background(), &session.ExecConfig{
		ClusterName: "prod", Namespace: "default", PodName: "x", Command: []string{"sh"},
		Clientset: clientset, RestConfig: restConfig, Owner: owner,
		SkipExecutorSetup: executor == nil, Executor: executor,
	})
	require.NoError(t, err)
	if executor != nil {
		require.NoError(t, execSession.Start())
	}
	manager := session.NewSessionManager()
	require.NoError(t, manager.Register(execSession))
	t.Cleanup(func() { _ = manager.Unregister(execSession.ID()) })
	return NewSessionService(manager, cm, visLogger(t)), manager, execSession.ID()
}

// stalledExecExecutor ignores cancellation: StreamWithContext returns only
// when release is closed, like a remote cluster's tunnel that does not honor ctx.
type stalledExecExecutor struct {
	entered chan struct{}
	release chan struct{}
}

func newStalledExecExecutor() *stalledExecExecutor {
	return &stalledExecExecutor{entered: make(chan struct{}), release: make(chan struct{})}
}

func (e *stalledExecExecutor) Stream(remotecommand.StreamOptions) error { return nil }

func (e *stalledExecExecutor) StreamWithContext(context.Context, remotecommand.StreamOptions) error {
	close(e.entered)
	<-e.release
	return nil
}

func sendInput(svc *SessionService, ctx context.Context, id string) error {
	_, err := svc.SendExecInput(ctx, &pbv1.SendInputRequest{
		SessionId: id, Input: &pbv1.SendInputRequest_Data{Data: []byte("ls\n")},
	})
	return err
}

func TestSendExecInput_HiddenClusterClosesOwnersSessionAndAnswersAsUnknown(t *testing.T) {
	cm, _ := newHiddenCM(t, clusteraccess.OutcomeInvisible)
	svc, manager, id := newVisExecService(t, cm)

	got := sendInput(svc, visUserCtx(), id)
	require.Error(t, got)
	_, err := manager.FindExec(id)
	assert.Error(t, err, "the owner's session of a hidden cluster is closed")

	// The session is gone now, so the same ID yields the genuine unknown-session
	// answer: both must be identical.
	want := sendInput(svc, visUserCtx(), id)
	assert.Equal(t, codes.NotFound, status.Code(got))
	assert.Equal(t, status.Code(want), status.Code(got))
	assert.Equal(t, status.Convert(want).Message(), status.Convert(got).Message())
}

func TestWatchExecOutput_HiddenClusterClosesOwnersSessionAndAnswersAsUnknown(t *testing.T) {
	cm, _ := newHiddenCM(t, clusteraccess.OutcomeInvisible)
	svc, manager, id := newVisExecService(t, cm)

	err := svc.WatchExecOutput(&pbv1.WatchOutputRequest{SessionId: id}, &visStream[pbv1.ExecOutput]{ctx: visUserCtx()})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Equal(t, "session not found: "+id, status.Convert(err).Message())
	_, findErr := manager.FindExec(id)
	assert.Error(t, findErr, "the owner's session of a hidden cluster is closed")
}

// execIOCalls are SendExecInput and WatchExecOutput reduced to "call it for
// session id and return the error".
var execIOCalls = map[string]func(svc *SessionService, ctx context.Context, id string) error{
	"SendExecInput": func(svc *SessionService, ctx context.Context, id string) error {
		return sendInput(svc, ctx, id)
	},
	"WatchExecOutput": func(svc *SessionService, ctx context.Context, id string) error {
		return svc.WatchExecOutput(&pbv1.WatchOutputRequest{SessionId: id}, &visStream[pbv1.ExecOutput]{ctx: ctx})
	},
}

// A terminal is its owner's alone. Whoever else knows its ID — a user who sees
// the cluster too, an administrator, a caller without an identity — gets the
// unknown-session answer whatever the cluster's visibility, and closes nothing.
func TestExecIO_NonOwnerAnswersAsUnknownAndKeepsSession(t *testing.T) {
	callers := map[string]context.Context{"user": visUserCtx(), "admin": visAdminCtx(), "no identity": context.Background()}
	outcomes := map[string]clusteraccess.Outcome{
		"visible": clusteraccess.OutcomeVisible, "hidden": clusteraccess.OutcomeInvisible, "not loaded": clusteraccess.OutcomeNotLoaded,
	}
	for name, call := range execIOCalls {
		for caller, ctx := range callers {
			for visibility, outcome := range outcomes {
				t.Run(name+"/"+caller+"/"+visibility, func(t *testing.T) {
					cm, _ := newHiddenCM(t, outcome)
					owner := session.Owner{User: "bob@example.com", Groups: []string{"ops"}}
					svc, manager, id := newVisExecSession(t, cm, owner, nil)
					// A caller let in would wait for output: end the wait.
					ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
					defer cancel()

					err := call(svc, ctx, id)
					assert.Equal(t, codes.NotFound, status.Code(err))
					assert.Equal(t, "session not found: "+id, status.Convert(err).Message())
					kept, findErr := manager.FindExec(id)
					require.NoError(t, findErr, "a non-owner's refusal must not close the owner's session")
					assert.Equal(t, owner.User, kept.Owner().User)
				})
			}
		}
	}
}

// Only the owner closes a terminal; to anyone else it is an unknown one.
func TestCloseExecSession_OnlyTheOwnerCloses(t *testing.T) {
	cm, _ := newHiddenCM(t, clusteraccess.OutcomeVisible)
	svc, manager, id := newVisExecService(t, cm)
	closeAs := func(ctx context.Context, id string) *pbv1.CloseExecSessionResponse {
		response, err := svc.CloseExecSession(ctx, &pbv1.CloseExecSessionRequest{SessionId: id})
		require.NoError(t, err)
		return response
	}

	for name, ctx := range map[string]context.Context{"admin": visAdminCtx(), "no identity": context.Background()} {
		foreign, unknown := closeAs(ctx, id), closeAs(ctx, "exec-unknown")
		assert.False(t, foreign.GetSuccess(), name)
		assert.Equal(t, strings.ReplaceAll(unknown.GetMessage(), "exec-unknown", id), foreign.GetMessage(), name)
		_, err := manager.FindExec(id)
		require.NoError(t, err, "%s must not close the owner's session", name)
	}

	assert.True(t, closeAs(visUserCtx(), id).GetSuccess())
	_, err := manager.FindExec(id)
	assert.Error(t, err, "the owner's close ends the session")
}

// Where Scout knows no users (Desktop, Server CE) sessions have no owner and
// their callers no identity: they work.
func TestExecIO_WithoutUsersTheSessionWorks(t *testing.T) {
	cm, _ := newHiddenCM(t, clusteraccess.OutcomeVisible)
	svc, _, id := newVisExecSession(t, cm, session.Owner{}, nil)

	// The never-started session is inactive: reaching that check proves access.
	assert.Equal(t, codes.FailedPrecondition, status.Code(sendInput(svc, context.Background(), id)))
	assert.Equal(t, codes.NotFound, status.Code(sendInput(svc, visUserCtx(), id)), "a known user owns no such session")
	response, err := svc.CloseExecSession(context.Background(), &pbv1.CloseExecSessionRequest{SessionId: id})
	require.NoError(t, err)
	assert.True(t, response.GetSuccess())
}

// The owner's close goes through the bounded withdrawal: an executor that
// ignores cancellation (a remote cluster's tunnel) cannot hold the handler past the
// credential session close timeout.
func TestExecIO_HiddenClusterOwnerCloseIsBoundedOnStalledExecutor(t *testing.T) {
	const closeTimeout = 200 * time.Millisecond
	for name, call := range execIOCalls {
		t.Run(name, func(t *testing.T) {
			cm, _ := newHiddenCM(t, clusteraccess.OutcomeInvisible)
			executor := newStalledExecExecutor()
			svc, manager, id := newVisExecSession(t, cm, visExecOwner, executor)
			// Runs before newVisExecSession's cleanup (LIFO): its unbounded
			// Unregister must find the workers released.
			t.Cleanup(func() { close(executor.release) })
			manager.ConfigureCredentialSessionCloseTimeout(closeTimeout)
			<-executor.entered
			execSession, err := manager.FindExec(id)
			require.NoError(t, err)

			returned := make(chan error, 1)
			start := time.Now()
			go func() { returned <- call(svc, visUserCtx(), id) }()
			select {
			case err := <-returned:
				assert.Equal(t, codes.NotFound, status.Code(err))
				assert.GreaterOrEqual(t, time.Since(start), closeTimeout, "the stalled executor was waited for up to the bound")
			case <-time.After(closeTimeout + 5*time.Second):
				t.Fatal("the handler hung on a stalled exec past the close timeout")
			}
			_, findErr := manager.FindExec(id)
			assert.Error(t, findErr, "the owner's session is withdrawn")
			assert.False(t, execSession.IsActive(), "the withdrawn session is stopped")
		})
	}
}

// checkSignalGate answers visible and reports the first access check. The
// handler scopes its stream before that check (clusteraccess.ScopeStream precedes
// execSessionAccess), so once it fires the stream is closable by CancelWhere.
type checkSignalGate struct {
	once    sync.Once
	checked chan struct{}
}

func (g *checkSignalGate) Check(context.Context, clusteraccess.Key) clusteraccess.Outcome {
	g.once.Do(func() { close(g.checked) })
	return clusteraccess.OutcomeVisible
}

// The end of WatchExecOutput's stream closes its session through the bounded
// withdrawal. A StreamGate visibility closure runs before the dispatcher's
// CloseExecSessionsWhere, so the handler can be the one closing the session;
// on an executor that ignores cancellation (a remote cluster's tunnel) it must still return
// within the credential session close timeout — as on a client disconnect.
func TestWatchExecOutput_StreamEndClosesBoundedOnStalledExecutor(t *testing.T) {
	const closeTimeout = 200 * time.Millisecond
	cases := map[string]struct {
		wantCode codes.Code
		end      func(t *testing.T, streams *testStreamGate, disconnect context.CancelFunc)
	}{
		"StreamGateCancelWhere": {wantCode: codes.NotFound, end: func(t *testing.T, streams *testStreamGate, _ context.CancelFunc) {
			require.Equal(t, 1, streams.CancelWhere(func(scope testStreamScope) bool { return scope.ClusterID == "prod" }))
		}},
		"ClientDisconnect": {wantCode: codes.Canceled, end: func(_ *testing.T, _ *testStreamGate, disconnect context.CancelFunc) {
			disconnect()
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cm, _ := newHiddenCM(t, clusteraccess.OutcomeVisible)
			gate := &checkSignalGate{checked: make(chan struct{})}
			cm.SetAccessGate(gate)
			executor := newStalledExecExecutor()
			svc, manager, id := newVisExecSession(t, cm, visExecOwner, executor)
			// Runs before newVisExecSession's cleanup (LIFO).
			t.Cleanup(func() { close(executor.release) })
			manager.ConfigureCredentialSessionCloseTimeout(closeTimeout)
			<-executor.entered
			execSession, err := manager.FindExec(id)
			require.NoError(t, err)

			streams := newVisStreamGate()
			ctx, disconnect := context.WithCancel(visUserCtx())
			defer disconnect()
			returned := make(chan error, 1)
			go func() {
				returned <- throughStreamGate(streams, ctx, func(ctx context.Context) error {
					return svc.WatchExecOutput(&pbv1.WatchOutputRequest{SessionId: id}, &visStream[pbv1.ExecOutput]{ctx: ctx})
				})
			}()
			select {
			case <-gate.checked:
			case err := <-returned:
				t.Fatalf("the stream ended (%v) before its access check", err)
			case <-time.After(5 * time.Second):
				t.Fatal("WatchExecOutput never reached its access check")
			}

			start := time.Now()
			tc.end(t, streams, disconnect)
			select {
			case err := <-returned:
				assert.Equal(t, tc.wantCode, status.Code(err), "%v", err)
				if tc.wantCode == codes.NotFound {
					assert.Equal(t, "session not found: "+id, status.Convert(err).Message())
				}
				assert.GreaterOrEqual(t, time.Since(start), closeTimeout, "the stalled executor was waited for up to the bound")
			case <-time.After(closeTimeout + 5*time.Second):
				t.Fatal("WatchExecOutput hung on a stalled exec past the close timeout")
			}
			_, findErr := manager.FindExec(id)
			assert.Error(t, findErr, "the session ends with its output stream")
			assert.False(t, execSession.IsActive(), "the withdrawn session is stopped")
		})
	}
}

func TestExecIO_NotLoadedIsUnavailableAndKeepsSession(t *testing.T) {
	cm, _ := newHiddenCM(t, clusteraccess.OutcomeNotLoaded)
	svc, manager, id := newVisExecService(t, cm)

	assert.Equal(t, codes.Unavailable, status.Code(sendInput(svc, visUserCtx(), id)))
	err := svc.WatchExecOutput(&pbv1.WatchOutputRequest{SessionId: id}, &visStream[pbv1.ExecOutput]{ctx: visUserCtx()})
	assert.Equal(t, codes.Unavailable, status.Code(err))
	_, findErr := manager.FindExec(id)
	assert.NoError(t, findErr, "a transient policy state does not end the session")
}

func TestExecIO_OwnerReachesTheSession(t *testing.T) {
	// The never-started session is inactive: reaching that check proves the
	// caller passed the visibility gate. An administrator passes it for a
	// cluster hidden from others.
	hidden, _ := newHiddenCM(t, clusteraccess.OutcomeInvisible)
	adminSvc, _, adminID := newVisExecSession(t, hidden, session.Owner{User: "root@example.com"}, nil)
	assert.Equal(t, codes.FailedPrecondition, status.Code(sendInput(adminSvc, visAdminCtx(), adminID)))

	cm, _ := newHiddenCM(t, clusteraccess.OutcomeVisible)
	svc, _, id := newVisExecService(t, cm)
	assert.Equal(t, codes.FailedPrecondition, status.Code(sendInput(svc, visUserCtx(), id)))

	cancelled, cancel := context.WithCancel(visUserCtx())
	cancel()
	err := svc.WatchExecOutput(&pbv1.WatchOutputRequest{SessionId: id}, &visStream[pbv1.ExecOutput]{ctx: cancelled})
	assert.Equal(t, codes.Canceled, status.Code(err), "visible: the output loop runs until the client leaves")
}
