// visibility_refusal_test.go is the visibility refusal table:
// for every cluster-bound RPC a non-admin can call — API, watch, logs, events,
// exec, port-forward, actions, topology, printer columns, stats, permissions —
// the FULL gRPC status (code and message) and everything sent before it
// for a cluster the policy hides is exactly what the same caller gets for a
// kubeconfig context that does not exist.
//
// Fixtures (cluster_ready_visibility_test.go and the other *_visibility_*
// tests): the hidden cluster is "prod", a real kubeconfig context marked
// UNHEALTHY (so a readiness answer would leak it), behind a gate that hides it
// from the caller; the absent cluster is the same request against a
// ClusterManager whose only context is "other". Exec input and output address
// a session, not a cluster: there the reference is an unknown session ID.
package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/metricsstore"
	"vortilis.com/vorpilot/internal/core/operations"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// capturingStream is a server stream that records every message sent.
type capturingStream[T any] struct {
	grpc.ServerStream
	ctx  context.Context
	sent []proto.Message
}

func (s *capturingStream[T]) Context() context.Context { return s.ctx }

func (s *capturingStream[T]) Send(message *T) error {
	if m, ok := any(message).(proto.Message); ok {
		s.sent = append(s.sent, proto.Clone(m))
	}
	return nil
}

// refusalOutcome is what the caller observes: the messages (a unary response
// or the stream's sends) and the final error.
type refusalOutcome struct {
	messages []proto.Message
	err      error
}

type refusalRPC func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome

// refusingUsageStore fails the test when read: a refused cluster must be
// answered before the shared metrics-store result is touched.
type refusingUsageStore struct{ t *testing.T }

func (s refusingUsageStore) Get(context.Context, string) *metricsstore.Result {
	s.t.Error("the shared metrics-store result was read for a refused cluster")
	return &metricsstore.Result{Status: metricsstore.StatusNone}
}

func (s refusingUsageStore) History(context.Context, string, metricsstore.HistoryRequest) (*metricsstore.History, error) {
	s.t.Error("a usage history was read for a refused cluster")
	return &metricsstore.History{Status: metricsstore.StatusNone}, nil
}

func (s refusingUsageStore) NodeLabels(context.Context, string, metricsstore.NodeLabelReader) (*metricsstore.NodeLabels, error) {
	s.t.Error("the nodes' labels were read for a refused cluster")
	return &metricsstore.NodeLabels{}, nil
}

func (s refusingUsageStore) NodeGroups(context.Context, string, metricsstore.NodeGroupsRequest) (*metricsstore.NodeGroups, error) {
	s.t.Error("node groups were read for a refused cluster")
	return &metricsstore.NodeGroups{History: &metricsstore.History{}}, nil
}

func unary[R proto.Message](response R, err error) refusalOutcome {
	var messages []proto.Message
	if any(response) != nil && !isNilMessage(response) {
		messages = append(messages, response)
	}
	return refusalOutcome{messages: messages, err: err}
}

func isNilMessage(m proto.Message) bool {
	return m == nil || !m.ProtoReflect().IsValid()
}

func streamed[T any](call func(stream *capturingStream[T]) error, ctx context.Context) refusalOutcome {
	stream := &capturingStream[T]{ctx: ctx}
	err := call(stream)
	return refusalOutcome{messages: stream.sent, err: err}
}

// newRefusalActionService wires ActionService over real operation handlers:
// every action resolves its client through ClusterManager.GetExecRestConfig.
func newRefusalActionService(t *testing.T, cm *kubernetes.ClusterManager) *ActionService {
	t.Helper()
	log := visLogger(t)
	clientPool := kubernetes.NewClientPool(log)
	t.Cleanup(clientPool.Stop)
	lifecycle := config.DefaultLifecycleConfig()
	op := operations.NewOperationHandler(clientPool, cm, log)
	return NewActionService(op,
		operations.NewWorkloadHandler(op, log, nil),
		operations.NewNodeHandler(op, log, nil),
		operations.NewCronJobHandler(op, log, nil),
		operations.NewJobHandler(op, log, nil),
		operations.NewFileCopyHandler(op, log, nil, &lifecycle.Download),
		nil, nil, log)
}

func prodNames() *pbv1.ResourceNameList { return &pbv1.ResourceNameList{Names: []string{"x"}} }

// actionRefusalRPCs are the ActionService RPCs addressed by cluster ID.
func actionRefusalRPCs() map[string]refusalRPC {
	prodPod := &pbv1.ResourceIdentifier{ClusterId: "prod", Namespace: "default", ResourceType: "pods", Name: "x"}
	return map[string]refusalRPC{
		"GetManifest": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(newRefusalActionService(t, cm).GetManifest(ctx, &pbv1.GetManifestRequest{Resource: prodPod}))
		},
		"PatchResource": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(newRefusalActionService(t, cm).PatchResource(ctx, &pbv1.PatchResourceRequest{
				Resource: prodPod, Patch: []byte(`{"metadata":{"labels":{"a":"b"}}}`),
			}))
		},
		"AddDebugContainer": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(newRefusalActionService(t, cm).AddDebugContainer(ctx, &pbv1.AddDebugContainerRequest{
				ClusterId: "prod", Namespace: "default", PodName: "x", Image: "busybox", LifetimeSeconds: 3600,
			}))
		},
		"ApplyManifest": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(newRefusalActionService(t, cm).ApplyManifest(ctx, &pbv1.ApplyManifestRequest{
				ClusterId: "prod", Manifest: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n  namespace: default\n",
			}))
		},
		"ExecuteWorkloadAction": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return streamed(func(stream *capturingStream[pbv1.WorkloadActionUpdate]) error {
				return newRefusalActionService(t, cm).ExecuteWorkloadAction(&pbv1.WorkloadActionRequest{
					ClusterId: "prod", Namespace: "default", Action: pbv1.WorkloadActionType_RESTART,
					TargetSelector: &pbv1.WorkloadActionRequest_Names{Names: prodNames()},
				}, stream)
			}, ctx)
		},
		"ExecuteNodeAction": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return streamed(func(stream *capturingStream[pbv1.NodeActionUpdate]) error {
				return newRefusalActionService(t, cm).ExecuteNodeAction(&pbv1.NodeActionRequest{
					ClusterId: "prod", Action: pbv1.NodeActionRequest_CORDON,
					TargetSelector: &pbv1.NodeActionRequest_Names{Names: prodNames()},
				}, stream)
			}, ctx)
		},
		"ExecuteCronJobAction": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return streamed(func(stream *capturingStream[pbv1.CronJobActionUpdate]) error {
				return newRefusalActionService(t, cm).ExecuteCronJobAction(&pbv1.CronJobActionRequest{
					ClusterId: "prod", Namespace: "default", Action: pbv1.CronJobActionRequest_SUSPEND,
					TargetSelector: &pbv1.CronJobActionRequest_Names{Names: prodNames()},
				}, stream)
			}, ctx)
		},
		"ExecuteJobAction": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return streamed(func(stream *capturingStream[pbv1.JobActionUpdate]) error {
				return newRefusalActionService(t, cm).ExecuteJobAction(&pbv1.JobActionRequest{
					ClusterId: "prod", Namespace: "default", Action: pbv1.JobActionRequest_RETRIGGER,
					TargetSelector: &pbv1.JobActionRequest_Names{Names: prodNames()},
				}, stream)
			}, ctx)
		},
		"ExecuteBulkAction": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return streamed(func(stream *capturingStream[pbv1.BulkActionUpdate]) error {
				return newRefusalActionService(t, cm).ExecuteBulkAction(&pbv1.BulkActionRequest{
					ClusterId: "prod", Namespace: "default", ResourceType: "configmaps", Action: pbv1.BulkActionRequest_DELETE,
					TargetSelector: &pbv1.BulkActionRequest_Names{Names: prodNames()},
				}, stream)
			}, ctx)
		},
		"DownloadFile": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return streamed(func(stream *capturingStream[pbv1.FileChunk]) error {
				return newRefusalActionService(t, cm).DownloadFile(&pbv1.DownloadFileRequest{
					ClusterId: "prod", Namespace: "default", PodName: "x", SourcePath: "/etc/hostname",
				}, stream)
			}, ctx)
		},
	}
}

// refusalRPCs is the acceptance-4 table: every cluster-addressed RPC of the
// service package, each called for cluster "prod".
func refusalRPCs(t *testing.T) map[string]refusalRPC {
	lifecycle := config.DefaultLifecycleConfig()
	log := visLogger(t)
	observability := func(cm *kubernetes.ClusterManager) *ObservabilityService {
		return NewObservabilityService(cm, log, &lifecycle.Events, lifecycle.Logs, nil)
	}
	rpcs := map[string]refusalRPC{
		"GetResource": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(NewApiService(cm, log).GetResource(ctx, &pbv1.GetResourceRequest{
				Resource: &pbv1.ResourceIdentifier{ClusterId: "prod", ResourceType: "pods", Name: "x"},
			}))
		},
		"ListResources": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(NewApiService(cm, log).ListResources(ctx, &pbv1.ListResourcesRequest{
				Selector: &pbv1.ResourceSelector{ClusterId: "prod", ResourceType: "pods"},
			}))
		},
		"GetResourceSchema": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(NewApiService(cm, log).GetResourceSchema(ctx, &pbv1.GetResourceSchemaRequest{
				ClusterId: "prod", Version: "v1", Kind: "Pod",
			}))
		},
		"WatchResources": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			err, stream := watchProd(newVisWatchService(t, cm), ctx, true)
			messages := make([]proto.Message, 0, len(stream.updates))
			for _, update := range stream.updates {
				messages = append(messages, update)
			}
			return refusalOutcome{messages: messages, err: err}
		},
		"WatchPodLogs": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return streamed(func(stream *capturingStream[pbv1.LogEntry]) error {
				return observability(cm).WatchPodLogs(&pbv1.PodLogsRequest{ClusterId: "prod", Namespace: "default", PodName: "x"}, stream)
			}, ctx)
		},
		"WatchControllerLogs": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return streamed(func(stream *capturingStream[pbv1.LogEntry]) error {
				return observability(cm).WatchControllerLogs(&pbv1.ControllerLogsRequest{
					ClusterId: "prod", Namespace: "default", ControllerType: "Deployment", ControllerName: "x",
				}, stream)
			}, ctx)
		},
		"WatchResourceEvents": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return streamed(func(stream *capturingStream[pbv1.EventEntry]) error {
				return observability(cm).WatchResourceEvents(&pbv1.ResourceEventsRequest{
					ClusterId: "prod", Namespace: "default", Kind: "Pod", Name: "x",
				}, stream)
			}, ctx)
		},
		"WatchControllerEvents": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return streamed(func(stream *capturingStream[pbv1.EventEntry]) error {
				return observability(cm).WatchControllerEvents(&pbv1.ControllerEventsRequest{
					ClusterId: "prod", Namespace: "default", ControllerKind: "Deployment", ControllerName: "x",
				}, stream)
			}, ctx)
		},
		"WatchNamespaceEvents": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return streamed(func(stream *capturingStream[pbv1.EventEntry]) error {
				return observability(cm).WatchNamespaceEvents(&pbv1.NamespaceEventsRequest{ClusterId: "prod", Namespace: "default"}, stream)
			}, ctx)
		},
		"CreateExecSession": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			svc, _ := newVisSessionService(t, cm)
			return unary(createProdExec(svc, ctx))
		},
		"GetPrinterColumns": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(NewDiscoveryService(cm, nil, time.Hour, log).GetPrinterColumns(ctx, &pbv1.GetPrinterColumnsRequest{
				ClusterId: "prod", ApiGroup: "apps", ApiVersion: "v1", Resource: "deployments",
			}))
		},
		"GetNodeStats": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			svc := NewStatsService(cm, kubernetes.NewKubeletStatsClient(log, &lifecycle.KubeletStats), log, &lifecycle.KubeletStats)
			return unary(svc.GetNodeStats(ctx, &pbv1.GetNodeStatsRequest{ClusterId: "prod", NodeName: "n1"}))
		},
		// Data cached per cluster with no caller identity — the
		// refusal must come before the store is consulted.
		"GetClusterUsage": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			svc := NewStatsService(cm, kubernetes.NewKubeletStatsClient(log, &lifecycle.KubeletStats), log, &lifecycle.KubeletStats)
			svc.SetMetricsStore(refusingUsageStore{t}, nil)
			return unary(svc.GetClusterUsage(ctx, &pbv1.GetClusterUsageRequest{ClusterId: "prod"}))
		},
		// The same store, histories read with no caller identity.
		"GetUsageHistory": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			svc := NewStatsService(cm, kubernetes.NewKubeletStatsClient(log, &lifecycle.KubeletStats), log, &lifecycle.KubeletStats)
			svc.SetMetricsStore(refusingUsageStore{t}, nil)
			return unary(svc.GetUsageHistory(ctx, &pbv1.GetUsageHistoryRequest{
				ClusterId: "prod", Kind: pbv1.UsageTargetKind_USAGE_TARGET_KIND_POD, Namespace: "default", Name: "x",
			}))
		},
		// The namespace and cluster kinds take other gates (list pods, list
		// nodes): a hidden cluster still answers as an absent one.
		"GetUsageHistory/Namespace": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			svc := NewStatsService(cm, kubernetes.NewKubeletStatsClient(log, &lifecycle.KubeletStats), log, &lifecycle.KubeletStats)
			svc.SetMetricsStore(refusingUsageStore{t}, nil)
			return unary(svc.GetUsageHistory(ctx, &pbv1.GetUsageHistoryRequest{
				ClusterId: "prod", Kind: pbv1.UsageTargetKind_USAGE_TARGET_KIND_NAMESPACE, Name: "default",
			}))
		},
		"GetUsageHistory/Cluster": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			svc := NewStatsService(cm, kubernetes.NewKubeletStatsClient(log, &lifecycle.KubeletStats), log, &lifecycle.KubeletStats)
			svc.SetMetricsStore(refusingUsageStore{t}, nil)
			return unary(svc.GetUsageHistory(ctx, &pbv1.GetUsageHistoryRequest{
				ClusterId: "prod", Kind: pbv1.UsageTargetKind_USAGE_TARGET_KIND_CLUSTER,
			}))
		},
		"ListNodeGroupLabels": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			svc := NewStatsService(cm, kubernetes.NewKubeletStatsClient(log, &lifecycle.KubeletStats), log, &lifecycle.KubeletStats)
			svc.SetMetricsStore(refusingUsageStore{t}, nil)
			return unary(svc.ListNodeGroupLabels(ctx, &pbv1.ListNodeGroupLabelsRequest{ClusterId: "prod"}))
		},
		"GetNodeGroupUsage": func(t *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			svc := NewStatsService(cm, kubernetes.NewKubeletStatsClient(log, &lifecycle.KubeletStats), log, &lifecycle.KubeletStats)
			svc.SetMetricsStore(refusingUsageStore{t}, nil)
			return unary(svc.GetNodeGroupUsage(ctx, &pbv1.GetNodeGroupUsageRequest{ClusterId: "prod", LabelKeys: []string{"pool"}}))
		},
		// Helm releases: Secrets read with the caller's credentials.
		"ListHelmReleases": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(NewHelmService(cm, nil, log).ListHelmReleases(ctx, &pbv1.ListHelmReleasesRequest{ClusterId: "prod"}))
		},
		"GetHelmReleaseSummaries": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(NewHelmService(cm, nil, log).GetHelmReleaseSummaries(ctx, &pbv1.GetHelmReleaseSummariesRequest{
				ClusterId: "prod", Releases: []*pbv1.HelmRevisionRef{{Namespace: "default", Name: "web", Revision: 1}},
			}))
		},
		"GetHelmReleaseHistory": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(NewHelmService(cm, nil, log).GetHelmReleaseHistory(ctx, &pbv1.GetHelmReleaseHistoryRequest{
				ClusterId: "prod", Namespace: "default", Name: "web",
			}))
		},
		"GetHelmRelease": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(NewHelmService(cm, nil, log).GetHelmRelease(ctx, &pbv1.GetHelmReleaseRequest{
				ClusterId: "prod", Namespace: "default", Name: "web",
			}))
		},
		"GetHelmReleaseFailure": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(NewHelmService(cm, nil, log).GetHelmReleaseFailure(ctx, &pbv1.GetHelmReleaseFailureRequest{
				ClusterId: "prod", Namespace: "default", Name: "web",
			}))
		},
		"PlanHelmOperation": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(NewHelmService(cm, nil, log).PlanHelmOperation(ctx, &pbv1.PlanHelmOperationRequest{
				ClusterId: "prod", Namespace: "default", Name: "web",
				Kind: pbv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK, Revision: 1,
			}))
		},
		"PreviewHelmValues": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(NewHelmService(cm, nil, log).PreviewHelmValues(ctx, &pbv1.PreviewHelmValuesRequest{
				ClusterId: "prod", Namespace: "default", Name: "web", ValuesYaml: "a: 1\n",
			}))
		},
		"PreviewHelmChartUpgrade": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(NewHelmService(cm, nil, log).PreviewHelmChartUpgrade(ctx, &pbv1.PreviewHelmChartUpgradeRequest{
				ClusterId: "prod", Namespace: "default", Name: "web", Source: "repo", ChartVersion: "1.0.0",
			}))
		},
		"RunHelmOperation": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return streamed(func(stream *capturingStream[pbv1.HelmOperationUpdate]) error {
				return NewHelmService(cm, nil, log).RunHelmOperation(&pbv1.RunHelmOperationRequest{
					ClusterId: "prod", Namespace: "default", Name: "web",
					Kind: pbv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL,
				}, stream)
			}, ctx)
		},
		// Upgrade readiness: everything read with the caller's credentials.
		"CheckUpgradeReadiness": func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return unary(NewUpgradeService(cm, nil, log).CheckUpgradeReadiness(ctx, &pbv1.CheckUpgradeReadinessRequest{ClusterId: "prod"}))
		},
	}
	// CanPortForward, ListExposedPorts, ResolveServiceEndpoints, GetTopology.
	// Remote CreatePortForward is the remote port-forward service's, covered
	// by the extension's own tests.
	for name, call := range portForwardAndTopologyRPCs(t) {
		rpcs[name] = func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			response, err := call(ctx, cm)
			message, _ := response.(proto.Message)
			if isNilMessage(message) {
				return refusalOutcome{err: err}
			}
			return refusalOutcome{messages: []proto.Message{message}, err: err}
		}
	}
	// GetPermissionsSummary, GetAllPermissions (documented InvalidArgument).
	for name, call := range authRPCs(t) {
		rpcs[name] = func(_ *testing.T, ctx context.Context, cm *kubernetes.ClusterManager) refusalOutcome {
			return refusalOutcome{err: call(ctx, cm)}
		}
	}
	for name, call := range actionRefusalRPCs() {
		rpcs[name] = call
	}
	return rpcs
}

// assertSameOutcome compares code, message and every message sent.
func assertSameOutcome(t *testing.T, want, got refusalOutcome) {
	t.Helper()
	assert.Equal(t, status.Code(want.err), status.Code(got.err), "code: absent %v, hidden %v", want.err, got.err)
	assert.Equal(t, comparableMessage(want.err), comparableMessage(got.err), "message")
	require.Equal(t, len(want.messages), len(got.messages), "messages sent: absent %v, hidden %v", want.messages, got.messages)
	for i := range want.messages {
		assert.True(t, proto.Equal(want.messages[i], got.messages[i]), "message %d: absent %v, hidden %v", i, want.messages[i], got.messages[i])
	}
}

func TestVisibilityRefusal_HiddenDirectKeyAnswersExactlyAsAbsent(t *testing.T) {
	rpcs := refusalRPCs(t)
	covered := make([]string, 0, len(rpcs))
	for name := range rpcs {
		covered = append(covered, name)
	}
	// API; watch; logs; events; exec (input / output: the test below);
	// port-forward; actions; topology, printer columns, stats; permissions.
	require.ElementsMatch(t, []string{
		"GetResource", "ListResources", "GetResourceSchema",
		"WatchResources",
		"WatchPodLogs", "WatchControllerLogs",
		"WatchResourceEvents", "WatchControllerEvents", "WatchNamespaceEvents",
		"CreateExecSession",
		"CanPortForward", "ListExposedPorts", "ResolveServiceEndpoints",
		"GetManifest", "PatchResource", "AddDebugContainer", "ApplyManifest", "ExecuteWorkloadAction", "ExecuteNodeAction",
		"ExecuteCronJobAction", "ExecuteJobAction", "ExecuteBulkAction", "DownloadFile",
		"GetTopology", "GetPrinterColumns", "GetNodeStats", "GetClusterUsage", "GetUsageHistory",
		"GetUsageHistory/Namespace", "GetUsageHistory/Cluster", "ListNodeGroupLabels", "GetNodeGroupUsage",
		"GetPermissionsSummary", "GetAllPermissions",
		"ListHelmReleases", "GetHelmReleaseSummaries", "GetHelmReleaseHistory", "GetHelmRelease", "GetHelmReleaseFailure",
		"PlanHelmOperation", "RunHelmOperation", "PreviewHelmValues", "PreviewHelmChartUpgrade",
		"CheckUpgradeReadiness",
	}, covered, "the acceptance-4 table changed")
	for name, call := range rpcs {
		t.Run(name, func(t *testing.T) {
			hidden, _ := newHiddenCM(t, clusteraccess.OutcomeInvisible)
			absent := newVisCM(t, "other")
			want := call(t, visUserCtx(), absent)
			got := call(t, visUserCtx(), hidden)
			if gap, known := knownRefusalGaps[name]; known {
				// Tripwire: once the gap is closed this fails, so the entry is
				// removed and the row is held to the full comparison.
				if status.Code(want.err) == status.Code(got.err) && comparableMessage(want.err) == comparableMessage(got.err) {
					t.Fatalf("%s now answers like an absent cluster: remove it from knownRefusalGaps", name)
				}
				t.Skipf("known gap, reported to the lead: %s", gap)
			}
			assertSameOutcome(t, want, got)
		})
	}
}

// knownRefusalGaps are rows this table found NOT answering like an absent
// cluster. They are
// reported, not hidden: each one is a tripwire (see above). Empty since the only
// one was closed (ExecuteNodeAction lost the caller identity).
var knownRefusalGaps = map[string]string{}

// TestVisibilityRefusal_ExecIOOfHiddenClusterAnswersAsUnknownSession: exec
// input and output address an existing session; for a hidden cluster both
// answer exactly like an unknown session ID (the fixture session belongs to
// the caller, so it is also closed; non-owners: session_exec_visibility_test.go).
func TestVisibilityRefusal_ExecIOOfHiddenClusterAnswersAsUnknownSession(t *testing.T) {
	calls := map[string]func(svc *SessionService, ctx context.Context, id string) refusalOutcome{
		"SendExecInput": func(svc *SessionService, ctx context.Context, id string) refusalOutcome {
			return refusalOutcome{err: sendInput(svc, ctx, id)}
		},
		"WatchExecOutput": func(svc *SessionService, ctx context.Context, id string) refusalOutcome {
			return streamed(func(stream *capturingStream[pbv1.ExecOutput]) error {
				return svc.WatchExecOutput(&pbv1.WatchOutputRequest{SessionId: id}, stream)
			}, ctx)
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			hidden, _ := newHiddenCM(t, clusteraccess.OutcomeInvisible)
			svc, _, id := newVisExecService(t, hidden)
			got := call(svc, visUserCtx(), id)

			unknownSvc, _, _ := newVisExecService(t, newVisCM(t, "prod"))
			want := call(unknownSvc, visUserCtx(), id+"-unknown")
			want.err = status.Error(status.Code(want.err), replaceSuffix(status.Convert(want.err).Message(), id+"-unknown", id))
			assertSameOutcome(t, want, got)
		})
	}
}

// replaceSuffix rewrites the unknown ID in a message to the hidden session's
// ID, so the comparison checks the text around it.
func replaceSuffix(message, from, to string) string {
	if len(message) >= len(from) && message[len(message)-len(from):] == from {
		return message[:len(message)-len(from)] + to
	}
	return message
}
