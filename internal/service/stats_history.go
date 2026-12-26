// stats_history.go implements StatsService.GetUsageHistory: one
// object's usage over a window, for its detail page, from the cluster's
// metrics store (internal/core/metricsstore).
//
// Order, as GetClusterUsage:
//  1. arguments — kind and window are enums, names are DNS names;
//  2. the cluster exists and is visible to the caller, and is ready;
//  3. the caller may get the object itself, with its own credentials. That
//     is the gate: the same permission without which the
//     detail page cannot be opened. The history is read with the cluster's
//     base identity, so without this check anyone calling the RPC directly
//     would get any object's usage. A node needs get on that node; a
//     namespace, list pods in it (its history is all of them); the whole
//     cluster (Cluster Dashboard), list nodes across the cluster — the gate
//     of Cluster Dashboard's node data.
//
// The object read here also gives what its pods are found from (selector,
// completion mode, active runs); the store builds the pod set, falling back
// to the caller's reads where Scout's identity is refused.
package service

import (
	"context"
	"errors"
	"math"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	k8sclient "k8s.io/client-go/kubernetes"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/metricsstore"
	"vortilis.com/vorpilot/internal/k8sstatus"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

var historyWindows = map[pbv1.UsageWindow]time.Duration{
	pbv1.UsageWindow_USAGE_WINDOW_UNSPECIFIED: time.Hour,
	pbv1.UsageWindow_USAGE_WINDOW_HOUR:        time.Hour,
	pbv1.UsageWindow_USAGE_WINDOW_SIX_HOURS:   6 * time.Hour,
	pbv1.UsageWindow_USAGE_WINDOW_DAY:         24 * time.Hour,
	pbv1.UsageWindow_USAGE_WINDOW_WEEK:        7 * 24 * time.Hour,
}

var historyKinds = map[pbv1.UsageTargetKind]metricsstore.TargetKind{
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_POD:                     metricsstore.TargetPod,
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_DEPLOYMENT:              metricsstore.TargetDeployment,
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_REPLICA_SET:             metricsstore.TargetReplicaSet,
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_STATEFUL_SET:            metricsstore.TargetStatefulSet,
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_DAEMON_SET:              metricsstore.TargetDaemonSet,
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_JOB:                     metricsstore.TargetJob,
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_CRON_JOB:                metricsstore.TargetCronJob,
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_NODE:                    metricsstore.TargetNode,
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_PERSISTENT_VOLUME_CLAIM: metricsstore.TargetPVC,
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_NAMESPACE:               metricsstore.TargetNamespace,
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_CLUSTER:                 metricsstore.TargetCluster,
}

// GetUsageHistory returns one object's usage history.
func (s *StatsService) GetUsageHistory(ctx context.Context, req *pbv1.GetUsageHistoryRequest) (*pbv1.GetUsageHistoryResponse, error) {
	clusterID := req.GetClusterId()
	kind, window, err := validateHistoryRequest(req)
	if err != nil {
		return nil, err
	}
	if err := s.clusterManager.CheckAccess(ctx, clusterID); err != nil {
		return nil, statsClientError(err, clusterID)
	}
	if err := requireClusterReady(ctx, s.clusterManager, clusterID); err != nil {
		return nil, err
	}
	var request metricsstore.HistoryRequest
	if kind == pbv1.UsageTargetKind_USAGE_TARGET_KIND_CLUSTER {
		request, err = s.clusterHistoryRequest(ctx, clusterID, window)
	} else {
		request, err = s.workloadHistoryRequest(ctx, clusterID, kind, req.GetNamespace(), req.GetName(), window)
	}
	if err != nil {
		return nil, err
	}
	if s.metricsStore == nil {
		return &pbv1.GetUsageHistoryResponse{Source: pbv1.UsageSource_USAGE_SOURCE_NONE, Reason: metricsstore.ReasonDisabled}, nil
	}
	history, err := s.metricsStore.History(ctx, clusterID, request)
	if err != nil {
		return nil, historyError(err)
	}
	response := historyResponse(history)
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": clusterID, "kind": kind.String(), "window": window.String(),
		"source": response.GetSource().String(), "series": len(response.GetSeries()),
		"too_large": response.GetTooLarge(), "partial": response.GetPartial(),
	}).Debug("GetUsageHistory")
	return response, nil
}

// clusterHistoryRequest is the request for a whole cluster's history. An
// unknown cluster answers as GetClusterUsage does, like a hidden one, before
// anything is read; then the RPC's caller must pass the gate of Cluster
// Dashboard's nodes.
func (s *StatsService) clusterHistoryRequest(ctx context.Context, clusterID string, window time.Duration) (metricsstore.HistoryRequest, error) {
	if _, err := s.clusterManager.GetCallerRestConfig(ctx, clusterID); err != nil {
		return metricsstore.HistoryRequest{}, statsClientError(err, clusterID)
	}
	if err := s.clusterNodesGate(ctx, clusterID); err != nil {
		return metricsstore.HistoryRequest{}, err
	}
	return metricsstore.HistoryRequest{Target: metricsstore.Target{Kind: metricsstore.TargetCluster}, Window: window}, nil
}

// workloadHistoryRequest is the request for one object's history: the object is
// read as the caller (a refusal there is the caller's), with a workload reader
// over the same client as the request's Fallback.
func (s *StatsService) workloadHistoryRequest(
	ctx context.Context, clusterID string, kind pbv1.UsageTargetKind, namespace, name string, window time.Duration,
) (metricsstore.HistoryRequest, error) {
	client, requestInfo, err := s.clusterManager.GetCallerClientWithTimeoutAndRequestInfo(ctx, clusterID, s.historyReadTimeout)
	if err != nil {
		return metricsstore.HistoryRequest{}, statsClientError(err, clusterID)
	}
	target, err := readHistoryTarget(ctx, client, kind, namespace, name)
	if err != nil {
		s.clusterManager.ProjectDataPathAuthFailure(clusterID, s.clusterManager.ClassifyAuthFailure(err, clusterID, requestInfo))
		return metricsstore.HistoryRequest{}, k8sstatus.Errorf(err, clusterID, "cannot read %s %q: %v", kind.String(), name, err)
	}
	return metricsstore.HistoryRequest{Target: target, Window: window, Fallback: metricsstore.NewWorkloadReader(client)}, nil
}

// clusterNodesGate: the caller may list nodes across the cluster — the gate
// of Cluster Dashboard's node data (usageView). A refusal is PermissionDenied;
// an answer not known yet (the scope still being evaluated, or no scope just
// now) is Unavailable, so the client asks again instead of hiding the panel
// for good. A caller who reads clusters as Scout does (no scope applies to
// it) passes.
func (s *StatsService) clusterNodesGate(ctx context.Context, clusterID string) error {
	registry := s.accessRegistry
	if registry == nil || !registry.CallerScoped(ctx) {
		return nil
	}
	scope, release := registry.Acquire(ctx, clusterID)
	defer release()
	if scope == nil {
		return status.Error(codes.Unavailable, "the caller's permissions on the cluster are not known yet")
	}
	ctx, cancel := context.WithTimeout(ctx, registry.Config().SingleTimeout)
	defer cancel()
	allowed, known := scope.ClusterWideList(ctx, usageNodesGVR)
	switch {
	case !known:
		return status.Error(codes.Unavailable, "the caller's permissions on the cluster are not known yet")
	case !allowed:
		return status.Error(codes.PermissionDenied, "the cluster's usage needs permission to list nodes")
	}
	return nil
}

// validateHistoryRequest checks the arguments before anything is read.
func validateHistoryRequest(req *pbv1.GetUsageHistoryRequest) (pbv1.UsageTargetKind, time.Duration, error) {
	kind := req.GetKind()
	if req.GetClusterId() == "" {
		return kind, 0, status.Error(codes.InvalidArgument, "cluster_id is required")
	}
	if _, ok := historyKinds[kind]; !ok {
		return kind, 0, status.Errorf(codes.InvalidArgument, "kind %s is not supported", kind)
	}
	window, ok := historyWindows[req.GetWindow()]
	if !ok {
		return kind, 0, status.Errorf(codes.InvalidArgument, "window %s is not supported", req.GetWindow())
	}
	switch kind {
	case pbv1.UsageTargetKind_USAGE_TARGET_KIND_CLUSTER:
		if req.GetName() != "" || req.GetNamespace() != "" {
			return kind, 0, status.Error(codes.InvalidArgument, "the cluster's history takes no name or namespace")
		}
		return kind, window, nil
	case pbv1.UsageTargetKind_USAGE_TARGET_KIND_NAMESPACE:
		if problems := validation.IsDNS1123Label(req.GetName()); len(problems) > 0 || req.GetNamespace() != "" {
			return kind, 0, status.Errorf(codes.InvalidArgument, "namespace %q: give it as the name, alone", req.GetName())
		}
		return kind, window, nil
	}
	if problems := validation.IsDNS1123Subdomain(req.GetName()); len(problems) > 0 {
		return kind, 0, status.Errorf(codes.InvalidArgument, "name %q: %v", req.GetName(), problems)
	}
	namespaced := kind != pbv1.UsageTargetKind_USAGE_TARGET_KIND_NODE
	switch {
	case namespaced && len(validation.IsDNS1123Label(req.GetNamespace())) > 0:
		return kind, 0, status.Errorf(codes.InvalidArgument, "namespace %q is not a valid namespace", req.GetNamespace())
	case !namespaced && req.GetNamespace() != "":
		return kind, 0, status.Error(codes.InvalidArgument, "a node has no namespace")
	}
	return kind, window, nil
}

// historyObject is what a history keeps of the object the caller read.
type historyObject struct {
	meta     metav1.Object
	selector *metav1.LabelSelector // nil: none needed
	fill     func(*metricsstore.Target)
}

type historyGetter func(ctx context.Context, client k8sclient.Interface, namespace, name string) (historyObject, error)

// historyGetters read each kind with the caller's client.
var historyGetters = map[pbv1.UsageTargetKind]historyGetter{
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_POD: func(ctx context.Context, c k8sclient.Interface, ns, name string) (historyObject, error) {
		pod, err := c.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return historyObject{}, err
		}
		return historyObject{meta: pod, fill: func(t *metricsstore.Target) { t.Pod = pod }}, nil
	},
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_DEPLOYMENT: func(ctx context.Context, c k8sclient.Interface, ns, name string) (historyObject, error) {
		object, err := c.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return historyObject{}, err
		}
		return historyObject{meta: object, selector: object.Spec.Selector}, nil
	},
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_REPLICA_SET: func(ctx context.Context, c k8sclient.Interface, ns, name string) (historyObject, error) {
		object, err := c.AppsV1().ReplicaSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return historyObject{}, err
		}
		return historyObject{meta: object, selector: object.Spec.Selector}, nil
	},
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_STATEFUL_SET: func(ctx context.Context, c k8sclient.Interface, ns, name string) (historyObject, error) {
		object, err := c.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return historyObject{}, err
		}
		return historyObject{meta: object, selector: object.Spec.Selector}, nil
	},
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_DAEMON_SET: func(ctx context.Context, c k8sclient.Interface, ns, name string) (historyObject, error) {
		object, err := c.AppsV1().DaemonSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return historyObject{}, err
		}
		return historyObject{meta: object, selector: object.Spec.Selector}, nil
	},
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_JOB: func(ctx context.Context, c k8sclient.Interface, ns, name string) (historyObject, error) {
		object, err := c.BatchV1().Jobs(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return historyObject{}, err
		}
		return historyObject{meta: object, selector: object.Spec.Selector, fill: func(t *metricsstore.Target) {
			t.Indexed, t.Completions = jobIndexed(object.Spec.CompletionMode), derefInt32(object.Spec.Completions)
		}}, nil
	},
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_CRON_JOB: func(ctx context.Context, c k8sclient.Interface, ns, name string) (historyObject, error) {
		object, err := c.BatchV1().CronJobs(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return historyObject{}, err
		}
		return historyObject{meta: object, fill: func(t *metricsstore.Target) {
			template := object.Spec.JobTemplate.Spec
			t.Indexed, t.Completions = jobIndexed(template.CompletionMode), derefInt32(template.Completions)
			for _, active := range object.Status.Active {
				t.ActiveJobs = append(t.ActiveJobs, active.Name)
			}
		}}, nil
	},
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_NODE: func(ctx context.Context, c k8sclient.Interface, _, name string) (historyObject, error) {
		object, err := c.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
		return historyObject{meta: object}, err
	},
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_PERSISTENT_VOLUME_CLAIM: func(ctx context.Context, c k8sclient.Interface, ns, name string) (historyObject, error) {
		object, err := c.CoreV1().PersistentVolumeClaims(ns).Get(ctx, name, metav1.GetOptions{})
		return historyObject{meta: object}, err
	},
	// A namespace's history is the sum of its pods: the gate is listing them
	// (one item is enough to be refused or allowed), not getting the
	// Namespace object, which is often granted more widely.
	pbv1.UsageTargetKind_USAGE_TARGET_KIND_NAMESPACE: func(ctx context.Context, c k8sclient.Interface, _, name string) (historyObject, error) {
		if _, err := c.CoreV1().Pods(name).List(ctx, metav1.ListOptions{Limit: 1}); err != nil {
			return historyObject{}, err
		}
		return historyObject{meta: &metav1.ObjectMeta{Name: name}, fill: func(t *metricsstore.Target) { t.Namespace = name }}, nil
	},
}

// readHistoryTarget gets the object with the caller's client and keeps what
// its history needs.
func readHistoryTarget(ctx context.Context, client k8sclient.Interface, kind pbv1.UsageTargetKind, namespace, name string) (metricsstore.Target, error) {
	target := metricsstore.Target{Kind: historyKinds[kind], Namespace: namespace, Name: name}
	object, err := historyGetters[kind](ctx, client, namespace, name)
	if err != nil {
		return target, err
	}
	target.UID = string(object.meta.GetUID())
	if object.selector != nil {
		selector, err := metav1.LabelSelectorAsSelector(object.selector)
		if err != nil {
			return target, status.Errorf(codes.FailedPrecondition, "the object's selector cannot be read: %v", err)
		}
		target.Selector = selector.String()
	}
	if object.fill != nil {
		object.fill(&target)
	}
	return target, nil
}

func jobIndexed(mode *batchv1.CompletionMode) bool {
	return mode != nil && *mode == batchv1.IndexedCompletion
}

// derefInt32 is *p, or 1 (the API default of completions) when unset.
func derefInt32(p *int32) int32 {
	if p == nil {
		return 1
	}
	return *p
}

// historyError maps a failure of the store's history.
func historyError(err error) error {
	var unavailable *metricsstore.HistoryUnavailableError
	switch {
	case errors.Is(err, metricsstore.ErrHistoryBusy):
		return status.Error(codes.Unavailable, err.Error())
	case errors.As(err, &unavailable):
		return status.Error(codes.Unavailable, err.Error())
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, err.Error())
	}
	return status.Error(codes.Internal, err.Error())
}

// historyResponse renders a history.
func historyResponse(history *metricsstore.History) *pbv1.GetUsageHistoryResponse {
	response := &pbv1.GetUsageHistoryResponse{}
	switch history.Status {
	case metricsstore.StatusNone:
		response.Source, response.Reason = pbv1.UsageSource_USAGE_SOURCE_NONE, history.Reason
		return response
	case metricsstore.StatusDetecting:
		response.Source = pbv1.UsageSource_USAGE_SOURCE_DETECTING
		return response
	}
	response.Source = pbv1.UsageSource_USAGE_SOURCE_STORE
	response.Start = timestamppb.New(history.Start)
	response.StepSeconds = int64(history.Step / time.Second)
	response.Points = uint32(history.Points)
	for _, series := range history.Series {
		response.Series = append(response.Series, usageSeries(series))
	}
	response.RestartsAvailable = history.RestartsAvailable
	for _, restart := range history.Restarts {
		response.Restarts = append(response.Restarts, &pbv1.UsageRestart{
			At: timestamppb.New(restart.At), Pod: restart.Pod, Container: restart.Container, Oom: restart.OOM,
		})
	}
	switch history.RequestsSource {
	case metricsstore.RequestsHistory:
		response.RequestsSource = pbv1.UsageRequestsSource_USAGE_REQUESTS_SOURCE_HISTORY
	case metricsstore.RequestsCurrent:
		response.RequestsSource = pbv1.UsageRequestsSource_USAGE_REQUESTS_SOURCE_CURRENT
	}
	if current := history.Current; current != nil {
		resources := &pbv1.UsageResources{
			Pods: uint32(current.Pods), CpuRequests: current.CPURequests, MemoryRequests: current.MemoryRequests,
		}
		if current.Pods > 0 && current.HasCPULimits {
			resources.CpuLimits = &current.CPULimits
		}
		if current.Pods > 0 && current.HasMemLimits {
			resources.MemoryLimits = &current.MemoryLimits
		}
		response.Current = resources
	}
	if !history.PodsKnownSince.IsZero() {
		response.PodsKnownSince = timestamppb.New(history.PodsKnownSince)
	}
	if history.HasForecast {
		seconds := int64(history.FullIn / time.Second)
		response.FullInSeconds = &seconds
	}
	response.Partial, response.TooLarge, response.PodsUnknown = history.Partial, history.TooLarge, history.PodsUnknown
	return response
}

// usageSeries renders values with NaN as gaps (JSON, on the Wails transport,
// has no NaN).
func usageSeries(series metricsstore.Series) *pbv1.UsageSeries {
	out := &pbv1.UsageSeries{Metric: usageMetrics[series.Metric], Values: make([]float64, len(series.Values))}
	for i, value := range series.Values {
		if math.IsNaN(value) {
			out.Gaps = append(out.Gaps, uint32(i))
			continue
		}
		out.Values[i] = value
	}
	return out
}

var usageMetrics = map[metricsstore.Metric]pbv1.UsageMetric{
	metricsstore.MetricCPU:               pbv1.UsageMetric_USAGE_METRIC_CPU,
	metricsstore.MetricMemory:            pbv1.UsageMetric_USAGE_METRIC_MEMORY,
	metricsstore.MetricCPURequests:       pbv1.UsageMetric_USAGE_METRIC_CPU_REQUESTS,
	metricsstore.MetricCPULimits:         pbv1.UsageMetric_USAGE_METRIC_CPU_LIMITS,
	metricsstore.MetricMemoryRequests:    pbv1.UsageMetric_USAGE_METRIC_MEMORY_REQUESTS,
	metricsstore.MetricMemoryLimits:      pbv1.UsageMetric_USAGE_METRIC_MEMORY_LIMITS,
	metricsstore.MetricFSUsed:            pbv1.UsageMetric_USAGE_METRIC_FS_USED,
	metricsstore.MetricFSCapacity:        pbv1.UsageMetric_USAGE_METRIC_FS_CAPACITY,
	metricsstore.MetricPVCUsed:           pbv1.UsageMetric_USAGE_METRIC_PVC_USED,
	metricsstore.MetricPVCCapacity:       pbv1.UsageMetric_USAGE_METRIC_PVC_CAPACITY,
	metricsstore.MetricCPUAllocatable:    pbv1.UsageMetric_USAGE_METRIC_CPU_ALLOCATABLE,
	metricsstore.MetricMemoryAllocatable: pbv1.UsageMetric_USAGE_METRIC_MEMORY_ALLOCATABLE,
	metricsstore.MetricCost:              pbv1.UsageMetric_USAGE_METRIC_COST,
}
