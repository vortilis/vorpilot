// session_remote_test.go pins SessionService without a remote port-forward
// service — the free core and Server CE: remote Create
// and Attach are FailedPrecondition before anything else, List and Close see
// only embedded sessions; the seam accepts one service; the legacy reaper hook
// wiring is safe.
package service

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/session"
)

type noRemote struct{ RemotePortForwardService }

type unusedAttachStream struct {
	grpc.ServerStream
}

func (unusedAttachStream) Context() context.Context             { return context.Background() }
func (unusedAttachStream) Send(*pbv1.PortForwardData) error     { return nil }
func (unusedAttachStream) Recv() (*pbv1.PortForwardData, error) { return nil, nil }

func TestRemoteCreateAndAttachWithoutTheServiceAreFailedPrecondition(t *testing.T) {
	svc := NewSessionService(session.NewSessionManager(), nil, visLogger(t))
	// No identity (would be Unauthenticated) and a malformed key (would be
	// InvalidArgument): the edition answers first.
	_, err := svc.CreatePortForward(context.Background(), &pbv1.PortForwardRequest{
		ClusterName: "c", Namespace: "default", Target: &pbv1.PortForwardRequest_PodName{PodName: "p"},
		ForceMode: pbv1.PortForwardMode_REMOTE, RequestId: "key with space",
	})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), "not available in this edition") {
		t.Fatalf("remote Create without remote port-forward = %v", err)
	}
	err = svc.AttachPortForward(unusedAttachStream{})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), "not available in this edition") {
		t.Fatalf("Attach without remote port-forward = %v", err)
	}
}

func TestListAndCloseWithoutTheServiceSeeOnlyEmbeddedSessions(t *testing.T) {
	manager := session.NewSessionManager()
	svc := NewSessionService(manager, nil, visLogger(t))
	exec := newOwnedExecForList(t, manager)
	response, err := svc.ListPortForwardSessions(context.Background(), &pbv1.ListPortForwardSessionsRequest{})
	if err != nil || len(response.Sessions) != 0 {
		t.Fatalf("list = %v, %v; want no port-forwards", response, err)
	}
	closed, err := svc.CloseSession(context.Background(), &pbv1.CloseSessionRequest{SessionId: exec})
	if err != nil || closed.Success || !strings.Contains(closed.Message, "not a port-forward session") {
		t.Fatalf("closing an exec through CloseSession = %#v, %v", closed, err)
	}
	if _, err := manager.Find(exec); err != nil {
		t.Fatal("a refused close removed the exec session")
	}
}

func TestSetRemotePortForward_AcceptsOneService(t *testing.T) {
	svc := NewSessionService(session.NewSessionManager(), nil, visLogger(t))
	if err := svc.SetRemotePortForward(nil); err == nil {
		t.Fatal("a nil service was accepted")
	}
	if err := svc.SetRemotePortForward(noRemote{}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetRemotePortForward(noRemote{}); err == nil {
		t.Fatal("a second service was accepted")
	}
}

func TestRegisterReaperNotifyHook_NilManagerIsNoOp(t *testing.T) {
	service := &SessionService{}
	service.RegisterReaperNotifyHook(nil)
}

func TestRegisterReaperNotifyHook_Wiring(t *testing.T) {
	service := &SessionService{}
	manager := session.NewSessionManager()
	service.RegisterReaperNotifyHook(manager)
	manager.SetNotifyHook(nil)
}

// newOwnedExecForList registers a never-started exec session and returns its ID.
func newOwnedExecForList(t *testing.T, manager *session.SessionManager) string {
	t.Helper()
	exec, err := session.NewExecSession(context.Background(), &session.ExecConfig{
		ClusterName: "c", Namespace: "default", PodName: "p", Command: []string{"sh"},
		Clientset: fake.NewClientset(), RestConfig: &rest.Config{Host: "https://127.0.0.1:1"}, SkipExecutorSetup: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Register(exec); err != nil {
		t.Fatal(err)
	}
	return exec.ID()
}
