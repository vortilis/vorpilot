// stats_history.go provides the Wails binding of StatsService.GetUsageHistory:
// one object's usage over a window from the cluster's metrics
// store, for its detail page. Flattened for JS like stats_usage.go: enums as
// strings, times as Unix milliseconds, and a point without a value as null
// (Scout sends values with a list of gaps; JSON has no NaN). Shapes match
// frontend/src/services/adapters/types-stats.ts (UsageHistoryResponse).
package backend

import (
	"fmt"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// UsageHistoryRequest from frontend. Kind is the Kubernetes kind ("Pod",
// "Deployment", …, "Namespace" with the namespace as Name) or "Cluster" (no
// Name, no Namespace); Window is "1h" | "6h" | "24h" | "7d".
type UsageHistoryRequest struct {
	ClusterID string `json:"clusterId"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Window    string `json:"window"`
}

// UsageHistoryResponse to frontend.
type UsageHistoryResponse struct {
	Source            string          `json:"source"` // none | store | detecting
	Reason            string          `json:"reason"`
	StartMs           int64           `json:"startMs"`
	StepSeconds       int64           `json:"stepSeconds"`
	Points            uint32          `json:"points"`
	Series            []UsageSeries   `json:"series"`
	RestartsAvailable bool            `json:"restartsAvailable"`
	Restarts          []UsageRestart  `json:"restarts"`
	RequestsSource    string          `json:"requestsSource"` // history | current | ""
	Current           *UsageResources `json:"current,omitempty"`
	PodsKnownSinceMs  *int64          `json:"podsKnownSinceMs,omitempty"`
	FullInSeconds     *int64          `json:"fullInSeconds,omitempty"`
	Partial           bool            `json:"partial"`
	TooLarge          bool            `json:"tooLarge"`
	PodsUnknown       bool            `json:"podsUnknown"`
}

// UsageSeries is one metric; a point without a value is null.
type UsageSeries struct {
	Metric string     `json:"metric"`
	Values []*float64 `json:"values"`
}

// UsageRestart is one container restart.
type UsageRestart struct {
	AtMs      int64  `json:"atMs"`
	Pod       string `json:"pod"`
	Container string `json:"container"`
	OOM       bool   `json:"oom"`
}

// UsageResources are the current pods' summed requests and limits.
type UsageResources struct {
	Pods           uint32   `json:"pods"`
	CPURequests    float64  `json:"cpuRequests"`
	MemoryRequests float64  `json:"memoryRequests"`
	CPULimits      *float64 `json:"cpuLimits,omitempty"`
	MemoryLimits   *float64 `json:"memoryLimits,omitempty"`
}

var usageTargetKinds = map[string]scoutv1.UsageTargetKind{
	"Pod":                   scoutv1.UsageTargetKind_USAGE_TARGET_KIND_POD,
	"Deployment":            scoutv1.UsageTargetKind_USAGE_TARGET_KIND_DEPLOYMENT,
	"ReplicaSet":            scoutv1.UsageTargetKind_USAGE_TARGET_KIND_REPLICA_SET,
	"StatefulSet":           scoutv1.UsageTargetKind_USAGE_TARGET_KIND_STATEFUL_SET,
	"DaemonSet":             scoutv1.UsageTargetKind_USAGE_TARGET_KIND_DAEMON_SET,
	"Job":                   scoutv1.UsageTargetKind_USAGE_TARGET_KIND_JOB,
	"CronJob":               scoutv1.UsageTargetKind_USAGE_TARGET_KIND_CRON_JOB,
	"Node":                  scoutv1.UsageTargetKind_USAGE_TARGET_KIND_NODE,
	"PersistentVolumeClaim": scoutv1.UsageTargetKind_USAGE_TARGET_KIND_PERSISTENT_VOLUME_CLAIM,
	"Namespace":             scoutv1.UsageTargetKind_USAGE_TARGET_KIND_NAMESPACE,
	"Cluster":               scoutv1.UsageTargetKind_USAGE_TARGET_KIND_CLUSTER,
}

var usageWindows = map[string]scoutv1.UsageWindow{
	"1h":  scoutv1.UsageWindow_USAGE_WINDOW_HOUR,
	"6h":  scoutv1.UsageWindow_USAGE_WINDOW_SIX_HOURS,
	"24h": scoutv1.UsageWindow_USAGE_WINDOW_DAY,
	"7d":  scoutv1.UsageWindow_USAGE_WINDOW_WEEK,
}

var usageMetricNames = map[scoutv1.UsageMetric]string{
	scoutv1.UsageMetric_USAGE_METRIC_CPU:             "cpu",
	scoutv1.UsageMetric_USAGE_METRIC_MEMORY:          "memory",
	scoutv1.UsageMetric_USAGE_METRIC_CPU_REQUESTS:    "cpu_requests",
	scoutv1.UsageMetric_USAGE_METRIC_CPU_LIMITS:      "cpu_limits",
	scoutv1.UsageMetric_USAGE_METRIC_MEMORY_REQUESTS: "memory_requests",
	scoutv1.UsageMetric_USAGE_METRIC_MEMORY_LIMITS:   "memory_limits",
	scoutv1.UsageMetric_USAGE_METRIC_FS_USED:         "fs_used",
	scoutv1.UsageMetric_USAGE_METRIC_FS_CAPACITY:     "fs_capacity",
	scoutv1.UsageMetric_USAGE_METRIC_PVC_USED:        "pvc_used",
	scoutv1.UsageMetric_USAGE_METRIC_PVC_CAPACITY:    "pvc_capacity",

	scoutv1.UsageMetric_USAGE_METRIC_CPU_ALLOCATABLE:    "cpu_allocatable",
	scoutv1.UsageMetric_USAGE_METRIC_MEMORY_ALLOCATABLE: "memory_allocatable",
	scoutv1.UsageMetric_USAGE_METRIC_COST:               "cost",
}

// GetUsageHistory fetches one object's usage history via Scout.
func (b *ScoutBackend) GetUsageHistory(req UsageHistoryRequest) (*UsageHistoryResponse, error) {
	kind, ok := usageTargetKinds[req.Kind]
	if !ok {
		return nil, fmt.Errorf("GetUsageHistory error: kind %q has no usage history", req.Kind)
	}
	window, ok := usageWindows[req.Window]
	if !ok {
		return nil, fmt.Errorf("GetUsageHistory error: window %q is not supported", req.Window)
	}
	resp, err := b.statsClient.GetUsageHistory(b.serverCtx, &scoutv1.GetUsageHistoryRequest{
		ClusterId: req.ClusterID, Kind: kind, Namespace: req.Namespace, Name: req.Name, Window: window,
	})
	if err != nil {
		return nil, fmt.Errorf("GetUsageHistory error: %w", err)
	}
	return convertUsageHistoryResponse(resp), nil
}

func convertUsageHistoryResponse(resp *scoutv1.GetUsageHistoryResponse) *UsageHistoryResponse {
	result := &UsageHistoryResponse{
		Source:            usageSourceName(resp.GetSource()),
		Reason:            resp.GetReason(),
		StepSeconds:       resp.GetStepSeconds(),
		Points:            resp.GetPoints(),
		Series:            convertUsageSeries(resp.GetSeries()),
		RestartsAvailable: resp.GetRestartsAvailable(),
		Restarts:          make([]UsageRestart, 0, len(resp.GetRestarts())),
		RequestsSource:    usageRequestsSourceName(resp.GetRequestsSource()),
		FullInSeconds:     resp.FullInSeconds,
		Partial:           resp.GetPartial(),
		TooLarge:          resp.GetTooLarge(),
		PodsUnknown:       resp.GetPodsUnknown(),
	}
	if start := resp.GetStart(); start != nil {
		result.StartMs = start.AsTime().UnixMilli()
	}
	if since := resp.GetPodsKnownSince(); since != nil {
		ms := since.AsTime().UnixMilli()
		result.PodsKnownSinceMs = &ms
	}
	for _, restart := range resp.GetRestarts() {
		result.Restarts = append(result.Restarts, UsageRestart{
			AtMs: restart.GetAt().AsTime().UnixMilli(), Pod: restart.GetPod(), Container: restart.GetContainer(), OOM: restart.GetOom(),
		})
	}
	if current := resp.GetCurrent(); current != nil {
		result.Current = &UsageResources{
			Pods: current.GetPods(), CPURequests: current.GetCpuRequests(), MemoryRequests: current.GetMemoryRequests(),
			CPULimits: current.CpuLimits, MemoryLimits: current.MemoryLimits,
		}
	}
	return result
}

func convertUsageSeries(series []*scoutv1.UsageSeries) []UsageSeries {
	out := make([]UsageSeries, 0, len(series))
	for _, s := range series {
		metric, known := usageMetricNames[s.GetMetric()]
		if !known {
			continue // a metric of a newer Scout: not drawn
		}
		out = append(out, UsageSeries{Metric: metric, Values: valuesWithGaps(s)})
	}
	return out
}

// valuesWithGaps turns values + gap indexes into values with nil gaps.
func valuesWithGaps(series *scoutv1.UsageSeries) []*float64 {
	values := series.GetValues()
	out := make([]*float64, len(values))
	for i := range values {
		out[i] = &values[i]
	}
	for _, gap := range series.GetGaps() {
		if int(gap) < len(out) {
			out[gap] = nil
		}
	}
	return out
}

func usageRequestsSourceName(source scoutv1.UsageRequestsSource) string {
	switch source {
	case scoutv1.UsageRequestsSource_USAGE_REQUESTS_SOURCE_HISTORY:
		return "history"
	case scoutv1.UsageRequestsSource_USAGE_REQUESTS_SOURCE_CURRENT:
		return "current"
	default:
		return ""
	}
}
