// stream_visibility_close_test.go covers the closure of open streams
// when the visibility policy hides their cluster (the stream gate's
// CancelWhere; the gate of these tests is stream_gate_fake_test.go — the real
// one lives in an extension):
//   - every cluster-bound stream (WatchResources, pod / controller logs, the
//     three events streams, WatchExecOutput) is scoped BEFORE its entry check,
//     so a policy change whose closure runs after the scoping but whose check
//     still saw the old policy closes the stream anyway;
//   - a stream closed that way answers exactly what the RPC answers a cluster
//     hidden at entry — the RPC's own absent answer: the absent-context
//     NotFound for resource / log / events streams, "session not found" for
//     WatchExecOutput;
//   - admin and identity-less streams are never closed.
//
// The closure of WatchKubernetesApiDiscovery streams by the catalog's policy
// is covered by the extension's own tests; the
// scoping before the discovery hook in discovery_hook_test.go.
package service

import (
	"context"
	"regexp"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// staleCheckGate models a policy change that lands after the handler scoped
// its stream but before its entry check observed the new policy: the first
// check runs the visibility closure (the new policy hides "prod" from every
// non-admin) and still answers from the old policy (visible).
type staleCheckGate struct {
	streams *testStreamGate
	once    sync.Once
	closed  int
}

func (g *staleCheckGate) Check(_ context.Context, key clusteraccess.Key) clusteraccess.Outcome {
	g.once.Do(func() {
		g.closed = g.streams.CancelWhere(func(scope testStreamScope) bool {
			return scope.ClusterID == key.ID && !scope.Admin
		})
	})
	return clusteraccess.OutcomeVisible
}

// newVisStreamGate is the stream gate of a Server deployment (stream_gate_fake_test.go),
// with an admin decision by group (the extension's decision in production).
func newVisStreamGate() *testStreamGate {
	return newTestStreamGate(func(ctx context.Context) bool {
		return slices.Contains(identity.GroupsFromContext(ctx), visTestAdminGroup)
	})
}

// throughStreamGate runs call as the handler of a stream the gate tracks.
func throughStreamGate(gate *testStreamGate, ctx context.Context, call func(ctx context.Context) error) error {
	return gate.run(ctx, call)
}

type clusterStreamRPC func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) error

// clusterStreamRPCs are the cluster-bound streams, each opened on cluster prod.
// ready marks the ones whose readiness gate ends a visible call on the
// UNHEALTHY fixture cluster at once.
func clusterStreamRPCs() map[string]struct {
	call  clusterStreamRPC
	ready bool
} {
	lifecycle := config.DefaultLifecycleConfig()
	observability := func(t *testing.T, cm *kubernetes.ClusterManager) *ObservabilityService {
		return NewObservabilityService(cm, visLogger(t), &lifecycle.Events, lifecycle.Logs, nil)
	}
	return map[string]struct {
		call  clusterStreamRPC
		ready bool
	}{
		"WatchResources": {ready: true, call: func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) error {
			err, _ := watchProd(newVisWatchService(t, cm), ctx, false)
			return err
		}},
		"WatchPodLogs": {ready: true, call: func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) error {
			return observability(t, cm).WatchPodLogs(&pbv1.PodLogsRequest{ClusterId: "prod", Namespace: "default", PodName: "x"},
				&visStream[pbv1.LogEntry]{ctx: ctx})
		}},
		"WatchControllerLogs": {call: func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) error {
			return observability(t, cm).WatchControllerLogs(&pbv1.ControllerLogsRequest{
				ClusterId: "prod", Namespace: "default", ControllerType: "Deployment", ControllerName: "x",
			}, &visStream[pbv1.LogEntry]{ctx: ctx})
		}},
		"WatchResourceEvents": {ready: true, call: func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) error {
			return observability(t, cm).WatchResourceEvents(&pbv1.ResourceEventsRequest{ClusterId: "prod", Namespace: "default", Kind: "Pod", Name: "x"},
				&visStream[pbv1.EventEntry]{ctx: ctx})
		}},
		"WatchControllerEvents": {ready: true, call: func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) error {
			return observability(t, cm).WatchControllerEvents(&pbv1.ControllerEventsRequest{
				ClusterId: "prod", Namespace: "default", ControllerKind: "Deployment", ControllerName: "x",
			}, &visStream[pbv1.EventEntry]{ctx: ctx})
		}},
		"WatchNamespaceEvents": {ready: true, call: func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) error {
			return observability(t, cm).WatchNamespaceEvents(&pbv1.NamespaceEventsRequest{ClusterId: "prod", Namespace: "default"},
				&visStream[pbv1.EventEntry]{ctx: ctx})
		}},
		"WatchExecOutput": {call: func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) error {
			svc, _, id := newVisExecService(t, cm)
			return svc.WatchExecOutput(&pbv1.WatchOutputRequest{SessionId: id}, &visStream[pbv1.ExecOutput]{ctx: ctx})
		}},
	}
}

// execSessionIDPattern matches the random exec session IDs of the
// fixtures, which differ between the two calls a test compares.
var execSessionIDPattern = regexp.MustCompile(`exec-[0-9a-f-]+`)

func comparableMessage(err error) string {
	return execSessionIDPattern.ReplaceAllString(status.Convert(err).Message(), "exec-<id>")
}

func TestStreamClosure_PolicyChangeAfterScopingClosesWithTheAbsentAnswer(t *testing.T) {
	for name, rpc := range clusterStreamRPCs() {
		t.Run(name, func(t *testing.T) {
			hidden, _ := newHiddenCM(t, clusteraccess.OutcomeInvisible)
			want := rpc.call(t, visUserCtx(), hidden) // refused at entry
			require.Error(t, want)
			require.Equal(t, codes.NotFound, status.Code(want), "entry refusal: %v", want)

			cm, _ := newHiddenCM(t, clusteraccess.OutcomeVisible)
			streams := newVisStreamGate()
			gate := &staleCheckGate{streams: streams}
			cm.SetAccessGate(gate)

			got := throughStreamGate(streams, visUserCtx(), func(ctx context.Context) error { return rpc.call(t, ctx, cm) })
			assert.Equal(t, 1, gate.closed, "the stream must be scoped before the entry check")
			assert.Equal(t, status.Code(want), status.Code(got))
			assert.Equal(t, comparableMessage(want), comparableMessage(got))
		})
	}
}

func TestStreamClosure_AdminAndSystemStreamsAreNeverClosed(t *testing.T) {
	for name, rpc := range clusterStreamRPCs() {
		if !rpc.ready {
			continue // a visible call of these streams runs until the client leaves
		}
		for who, ctx := range map[string]context.Context{"admin": visAdminCtx(), "system": context.Background()} {
			t.Run(name+"/"+who, func(t *testing.T) {
				cm, _ := newHiddenCM(t, clusteraccess.OutcomeVisible)
				streams := newVisStreamGate()
				gate := &staleCheckGate{streams: streams}
				cm.SetAccessGate(gate)

				got := throughStreamGate(streams, ctx, func(ctx context.Context) error { return rpc.call(t, ctx, cm) })
				assert.Zero(t, gate.closed)
				assert.Equal(t, codes.FailedPrecondition, status.Code(got), "the stream reached the readiness gate: %v", got)
			})
		}
	}
}
