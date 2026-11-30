// session_visibility_close_test.go covers the visibility closure of
// exec sessions in SessionService, and the "not loaded → Unavailable" routing
// of the port-forward query RPCs and GetTopology:
//   - CreateExecSession records the creator's identity (user and groups, as
//     the verified context carries them) for the SessionManager closure;
//   - a policy change between the entry check and the registration is caught
//     by the post-registration re-check: the session is taken back and the RPC
//     answers exactly what the entry check answers a hidden cluster;
//   - a policy not loaded yet is Unavailable on CanPortForward,
//     ListExposedPorts, ResolveServiceEndpoints and GetTopology, while a hidden
//     cluster keeps the answer of an absent one.
//
// Remote CreatePortForward's half is covered by the extension's own tests.
package service

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/core/session"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// flipOnRegistrationGate answers from the old policy (visible) until a session
// is registered, then from the new one (hidden from every non-admin): the
// policy changed after the entry check and the closure ran before the
// registration, so only the re-check can catch the session.
type flipOnRegistrationGate struct {
	registered func() bool
}

func (g flipOnRegistrationGate) Check(ctx context.Context, _ clusteraccess.Key) clusteraccess.Outcome {
	if identity.UserFromContext(ctx) == "" || isVisTestAdmin(ctx) || !g.registered() {
		return clusteraccess.OutcomeVisible
	}
	return clusteraccess.OutcomeInvisible
}

func isVisTestAdmin(ctx context.Context) bool {
	for _, group := range identity.GroupsFromContext(ctx) {
		if group == visTestAdminGroup {
			return true
		}
	}
	return false
}

func newVisSessionService(t *testing.T, cm *kubernetes.ClusterManager) (*SessionService, *session.SessionManager) {
	t.Helper()
	manager := session.NewSessionManager()
	manager.ConfigureCredentialSessionCloseTimeout(2 * time.Second)
	t.Cleanup(func() { _ = manager.Shutdown() })
	svc := NewSessionService(manager, cm, visLogger(t))
	return svc, manager
}

func createProdExec(svc *SessionService, ctx context.Context) (*pbv1.ExecSessionResponse, error) {
	return svc.CreateExecSession(ctx, &pbv1.ExecSessionRequest{
		ClusterName: "prod", Namespace: "default", PodName: "x", Command: []string{"sh"},
	})
}

func TestCreateExecSession_PolicyChangeBeforeRegistrationWithdrawsTheSession(t *testing.T) {
	hidden, _ := newHiddenCM(t, clusteraccess.OutcomeInvisible)
	hiddenSvc, _ := newVisSessionService(t, hidden)
	_, want := createProdExec(hiddenSvc, visUserCtx()) // refused at entry
	require.Error(t, want)
	require.Equal(t, codes.NotFound, status.Code(want))

	cm := newVisCM(t, "prod")
	svc, manager := newVisSessionService(t, cm)
	cm.SetAccessGate(flipOnRegistrationGate{registered: func() bool { return len(manager.ListExecSessions()) > 0 }})

	resp, got := createProdExec(svc, visUserCtx())
	assert.Nil(t, resp)
	assert.Equal(t, status.Code(want), status.Code(got))
	assert.Equal(t, status.Convert(want).Message(), status.Convert(got).Message())
	assert.Empty(t, manager.ListExecSessions(), "the session refused after registration is withdrawn")
}

func TestCreateExecSession_RecordsTheCreatorForTheClosure(t *testing.T) {
	cm := newVisCM(t, "prod")
	svc, manager := newVisSessionService(t, cm)

	user, err := createProdExec(svc, visUserCtx())
	require.NoError(t, err)
	admin, err := createProdExec(svc, visAdminCtx())
	require.NoError(t, err)

	owners := map[string]session.Owner{}
	for _, exec := range manager.ListExecSessions() {
		owners[exec.ID()] = exec.Owner()
	}
	assert.Equal(t, session.Owner{User: "alice@example.com", Groups: []string{"dev"}}, owners[user.GetSessionId()])
	assert.Equal(t, session.Owner{User: "root@example.com", Groups: []string{visTestAdminGroup}}, owners[admin.GetSessionId()],
		"the groups as the context carries them: an extension's predicate decides admin by them")

	// The dispatcher's closure ends the hidden session; its ID then answers
	// like an unknown one, the admin's session is untouched.
	closed := manager.CloseExecSessionsWhere(func(scope session.SessionScope) bool {
		return scope.ClusterID == "prod" && !slices.Contains(scope.Owner.Groups, visTestAdminGroup)
	})
	assert.Equal(t, 1, closed)
	err = sendInput(svc, visUserCtx(), user.GetSessionId())
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Equal(t, "session not found: "+user.GetSessionId(), status.Convert(err).Message())
	_, err = manager.FindExec(admin.GetSessionId())
	assert.NoError(t, err)
}

// portForwardAndTopologyRPCs reduces each RPC to "call it for cluster prod".
func portForwardAndTopologyRPCs(t *testing.T) map[string]func(ctx context.Context, cm *kubernetes.ClusterManager) (any, error) {
	return map[string]func(context.Context, *kubernetes.ClusterManager) (any, error){
		"CanPortForward": func(ctx context.Context, cm *kubernetes.ClusterManager) (any, error) {
			svc, _ := newVisSessionService(t, cm)
			return svc.CanPortForward(ctx, &pbv1.CanPortForwardRequest{
				ClusterName: "prod", Namespace: "default", Target: &pbv1.CanPortForwardRequest_PodName{PodName: "x"},
			})
		},
		"ListExposedPorts": func(ctx context.Context, cm *kubernetes.ClusterManager) (any, error) {
			svc, _ := newVisSessionService(t, cm)
			return svc.ListExposedPorts(ctx, &pbv1.ListExposedPortsRequest{
				ClusterName: "prod", Namespace: "default", Target: &pbv1.ListExposedPortsRequest_PodName{PodName: "x"},
			})
		},
		"ResolveServiceEndpoints": func(ctx context.Context, cm *kubernetes.ClusterManager) (any, error) {
			svc, _ := newVisSessionService(t, cm)
			return svc.ResolveServiceEndpoints(ctx, &pbv1.ResolveServiceEndpointsRequest{
				ClusterName: "prod", Namespace: "default", ServiceName: "x",
			})
		},
		"GetTopology": func(ctx context.Context, cm *kubernetes.ClusterManager) (any, error) {
			svc := NewDiscoveryService(cm, nil, time.Hour, visLogger(t))
			return svc.GetTopology(ctx, &pbv1.GetTopologyRequest{Resource: &pbv1.ResourceIdentifier{
				ClusterId: "prod", Namespace: "default", ResourceType: "deployments", Name: "x",
			}})
		},
	}
}

func TestPortForwardAndTopology_NotLoadedIsUnavailable(t *testing.T) {
	cm, _ := newHiddenCM(t, clusteraccess.OutcomeNotLoaded)
	for name, call := range portForwardAndTopologyRPCs(t) {
		t.Run(name, func(t *testing.T) {
			resp, err := call(visUserCtx(), cm)
			assert.Equal(t, codes.Unavailable, status.Code(err), "response %v", resp)
		})
	}
}

func TestPortForwardAndTopology_HiddenKeepsTheAbsentAnswer(t *testing.T) {
	hidden, _ := newHiddenCM(t, clusteraccess.OutcomeInvisible)
	absent := newVisCM(t, "other")
	for name, call := range portForwardAndTopologyRPCs(t) {
		t.Run(name, func(t *testing.T) {
			wantResp, want := call(visUserCtx(), absent)
			gotResp, got := call(visUserCtx(), hidden)
			// Equal answers prove nothing if both stopped before the cluster.
			assert.NotContains(t, status.Convert(got).Message(), "not available in this edition")
			assert.Equal(t, status.Code(want), status.Code(got))
			assert.Equal(t, status.Convert(want).Message(), status.Convert(got).Message())
			assert.True(t, proto.Equal(wantResp.(proto.Message), gotResp.(proto.Message)), "%v vs %v", wantResp, gotResp)
		})
	}
}
