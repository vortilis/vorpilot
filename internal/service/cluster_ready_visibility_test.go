// cluster_ready_visibility_test.go covers the visibility gate at the
// service entry points that share requireClusterReady (ApiService, events,
// logs, stats): a hidden cluster — even UNHEALTHY, whose readiness status
// would otherwise leak — answers with exactly the status of an absent
// kubeconfig context; a policy not loaded answers Unavailable (not the
// readiness FailedPrecondition); a visible / admin / identity-less caller keeps
// the old behaviour. It also holds the visibility test fixtures the other
// *_visibility_test.go files of this package use.
package service

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/pkg/logger"
)

const visTestAdminGroup = "scout-admins"

// visGateStub follows the production AccessGate contract (wired in
// internal/app): no OIDC identity → visible, admin group → visible, otherwise
// the configured outcome per cluster ID (missing = invisible).
type visGateStub struct {
	mu       sync.Mutex
	outcomes map[string]clusteraccess.Outcome
}

func (g *visGateStub) set(clusterID string, outcome clusteraccess.Outcome) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.outcomes[clusterID] = outcome
}

func (g *visGateStub) Check(ctx context.Context, key clusteraccess.Key) clusteraccess.Outcome {
	if identity.UserFromContext(ctx) == "" {
		return clusteraccess.OutcomeVisible
	}
	for _, group := range identity.GroupsFromContext(ctx) {
		if group == visTestAdminGroup {
			return clusteraccess.OutcomeVisible
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.outcomes[key.ID]
}

func visUserCtx() context.Context {
	return identity.ContextWithIdentity(context.Background(), "alice@example.com", []string{"dev"})
}

func visAdminCtx() context.Context {
	return identity.ContextWithIdentity(context.Background(), "root@example.com", []string{visTestAdminGroup})
}

func visLogger(t *testing.T) *logger.Logger {
	t.Helper()
	l, err := logger.New(&logger.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	require.NoError(t, err)
	return l
}

// newVisCM is an embedded-style ClusterManager whose only context is
// contextName; the host is unroutable, so nothing here ever reaches a cluster.
func newVisCM(t *testing.T, contextName string) *kubernetes.ClusterManager {
	t.Helper()
	cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1"}, contextName)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cm.Stop() })
	return cm
}

// newHiddenCM has context "prod" marked UNHEALTHY and a gate with the given
// outcome for it.
func newHiddenCM(t *testing.T, outcome clusteraccess.Outcome) (*kubernetes.ClusterManager, *visGateStub) {
	t.Helper()
	cm := newVisCM(t, "prod")
	cm.RecordProbeResult("prod", errors.New("down")) // UNHEALTHY: readiness would refuse
	gate := &visGateStub{outcomes: map[string]clusteraccess.Outcome{"prod": outcome}}
	cm.SetAccessGate(gate)
	return cm, gate
}

// visStream is a server stream for any server-streaming RPC; it counts sends.
type visStream[T any] struct {
	grpc.ServerStream
	ctx  context.Context
	sent int
}

func (s *visStream[T]) Context() context.Context { return s.ctx }
func (s *visStream[T]) Send(*T) error {
	s.sent++
	return nil
}

func TestRequireClusterReady_HiddenOrNotLoadedAnswersAsAbsent(t *testing.T) {
	cm, gate := newHiddenCM(t, clusteraccess.OutcomeInvisible)
	assert.NoError(t, requireClusterReady(visUserCtx(), cm, "prod"), "hidden: no status that reveals the cluster")

	gate.set("prod", clusteraccess.OutcomeNotLoaded)
	assert.NoError(t, requireClusterReady(visUserCtx(), cm, "prod"), "not loaded: the gated call answers Unavailable")

	for name, ctx := range map[string]context.Context{"admin": visAdminCtx(), "system": context.Background()} {
		assert.Equal(t, codes.FailedPrecondition, status.Code(requireClusterReady(ctx, cm, "prod")), name)
	}
	gate.set("prod", clusteraccess.OutcomeVisible)
	assert.Equal(t, codes.FailedPrecondition, status.Code(requireClusterReady(visUserCtx(), cm, "prod")),
		"a visible cluster keeps the readiness gate")
}

// visibilityRPCs are the requireClusterReady entry points, each reduced to
// "call it for cluster prod and return the error".
func visibilityRPCs(t *testing.T) map[string]func(ctx context.Context, cm *kubernetes.ClusterManager) error {
	lifecycle := config.DefaultLifecycleConfig()
	log := visLogger(t)
	return map[string]func(context.Context, *kubernetes.ClusterManager) error{
		"GetResource": func(ctx context.Context, cm *kubernetes.ClusterManager) error {
			_, err := NewApiService(cm, log).GetResource(ctx, &pbv1.GetResourceRequest{
				Resource: &pbv1.ResourceIdentifier{ClusterId: "prod", ResourceType: "pods", Name: "x"},
			})
			return err
		},
		"ListResources": func(ctx context.Context, cm *kubernetes.ClusterManager) error {
			_, err := NewApiService(cm, log).ListResources(ctx, &pbv1.ListResourcesRequest{
				Selector: &pbv1.ResourceSelector{ClusterId: "prod", ResourceType: "pods"},
			})
			return err
		},
		"GetNodeStats": func(ctx context.Context, cm *kubernetes.ClusterManager) error {
			svc := NewStatsService(cm, kubernetes.NewKubeletStatsClient(log, &lifecycle.KubeletStats), log, &lifecycle.KubeletStats)
			_, err := svc.GetNodeStats(ctx, &pbv1.GetNodeStatsRequest{ClusterId: "prod", NodeName: "n1"})
			return err
		},
		"GetClusterUsage": func(ctx context.Context, cm *kubernetes.ClusterManager) error {
			svc := NewStatsService(cm, kubernetes.NewKubeletStatsClient(log, &lifecycle.KubeletStats), log, &lifecycle.KubeletStats)
			_, err := svc.GetClusterUsage(ctx, &pbv1.GetClusterUsageRequest{ClusterId: "prod"})
			return err
		},
		"GetUsageHistory": func(ctx context.Context, cm *kubernetes.ClusterManager) error {
			svc := NewStatsService(cm, kubernetes.NewKubeletStatsClient(log, &lifecycle.KubeletStats), log, &lifecycle.KubeletStats)
			_, err := svc.GetUsageHistory(ctx, &pbv1.GetUsageHistoryRequest{
				ClusterId: "prod", Kind: pbv1.UsageTargetKind_USAGE_TARGET_KIND_POD, Namespace: "default", Name: "x",
			})
			return err
		},
		"ListNodeGroupLabels": func(ctx context.Context, cm *kubernetes.ClusterManager) error {
			svc := NewStatsService(cm, kubernetes.NewKubeletStatsClient(log, &lifecycle.KubeletStats), log, &lifecycle.KubeletStats)
			_, err := svc.ListNodeGroupLabels(ctx, &pbv1.ListNodeGroupLabelsRequest{ClusterId: "prod"})
			return err
		},
		"GetNodeGroupUsage": func(ctx context.Context, cm *kubernetes.ClusterManager) error {
			svc := NewStatsService(cm, kubernetes.NewKubeletStatsClient(log, &lifecycle.KubeletStats), log, &lifecycle.KubeletStats)
			_, err := svc.GetNodeGroupUsage(ctx, &pbv1.GetNodeGroupUsageRequest{ClusterId: "prod", LabelKeys: []string{"pool"}})
			return err
		},
		"WatchNamespaceEvents": func(ctx context.Context, cm *kubernetes.ClusterManager) error {
			svc := NewObservabilityService(cm, log, &lifecycle.Events, lifecycle.Logs, nil)
			return svc.WatchNamespaceEvents(&pbv1.NamespaceEventsRequest{ClusterId: "prod", Namespace: "default"},
				&visStream[pbv1.EventEntry]{ctx: ctx})
		},
		"WatchResourceEvents": func(ctx context.Context, cm *kubernetes.ClusterManager) error {
			svc := NewObservabilityService(cm, log, &lifecycle.Events, lifecycle.Logs, nil)
			return svc.WatchResourceEvents(&pbv1.ResourceEventsRequest{ClusterId: "prod", Namespace: "default", Kind: "Pod", Name: "x"},
				&visStream[pbv1.EventEntry]{ctx: ctx})
		},
		"WatchPodLogs": func(ctx context.Context, cm *kubernetes.ClusterManager) error {
			svc := NewObservabilityService(cm, log, &lifecycle.Events, lifecycle.Logs, nil)
			return svc.WatchPodLogs(&pbv1.PodLogsRequest{ClusterId: "prod", Namespace: "default", PodName: "x"},
				&visStream[pbv1.LogEntry]{ctx: ctx})
		},
	}
}

func TestVisibility_HiddenUnhealthyClusterAnswersAsAbsent(t *testing.T) {
	hidden, _ := newHiddenCM(t, clusteraccess.OutcomeInvisible)
	absent := newVisCM(t, "other")
	for name, call := range visibilityRPCs(t) {
		t.Run(name, func(t *testing.T) {
			want := call(visUserCtx(), absent)
			require.Error(t, want)
			got := call(visUserCtx(), hidden)
			require.Error(t, got)
			assert.Equal(t, status.Code(want), status.Code(got))
			assert.Equal(t, status.Convert(want).Message(), status.Convert(got).Message())
			assert.NotEqual(t, codes.FailedPrecondition, status.Code(got), "readiness must not reveal a hidden cluster")
		})
	}
}

func TestVisibility_NotLoadedUnhealthyDirectIsUnavailable(t *testing.T) {
	cm, _ := newHiddenCM(t, clusteraccess.OutcomeNotLoaded)
	for name, call := range visibilityRPCs(t) {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, codes.Unavailable, status.Code(call(visUserCtx(), cm)))
		})
	}
}

func TestVisibility_VisibleAdminSystemKeepReadinessGate(t *testing.T) {
	cm, gate := newHiddenCM(t, clusteraccess.OutcomeInvisible)
	rpcs := visibilityRPCs(t)
	for name, ctx := range map[string]context.Context{"admin": visAdminCtx(), "system": context.Background()} {
		for rpc, call := range rpcs {
			assert.Equal(t, codes.FailedPrecondition, status.Code(call(ctx, cm)), "%s %s", name, rpc)
		}
	}
	gate.set("prod", clusteraccess.OutcomeVisible)
	for rpc, call := range rpcs {
		assert.Equal(t, codes.FailedPrecondition, status.Code(call(visUserCtx(), cm)), "visible %s", rpc)
	}
}
