// observability.go implements log streaming via Wails events
// Uses Scout ObservabilityService for pod and controller log streams
// Pattern: Go streams logs → Wails EventsEmit → Frontend EventsOn
package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// LogEntry represents log entry for frontend (matches TypeScript LogEntry)
type LogEntry struct {
	Timestamp        string            `json:"timestamp,omitempty"`
	Message          string            `json:"message"`
	ContainerName    string            `json:"containerName,omitempty"`
	PodName          string            `json:"podName,omitempty"`
	Namespace        string            `json:"namespace,omitempty"`
	Stream           string            `json:"stream,omitempty"` // stdout/stderr
	EventType        string            `json:"eventType"`        // LOG, ERROR, CLOSED, etc.
	NodeName         string            `json:"nodeName,omitempty"`
	PodPhase         string            `json:"podPhase,omitempty"`
	StreamClosed     bool              `json:"streamClosed,omitempty"`
	FromPrevious     bool              `json:"fromPrevious,omitempty"` // line from a crashed/previous instance (proto field 16)
	ErrorMessage     string            `json:"errorMessage,omitempty"`
	ErrorCode        string            `json:"errorCode,omitempty"`
	ReconnectAttempt int32             `json:"reconnectAttempt,omitempty"`
	LinesMissed      int64             `json:"linesMissed,omitempty"`
	Resumed          bool              `json:"resumed,omitempty"` // RECONNECTED: only lines not sent before follow
	PodLifecycle     *PodLifecycleInfo `json:"podLifecycle,omitempty"`
}

// PodLifecycleInfo for POD_ADDED/POD_REMOVED events
type PodLifecycleInfo struct {
	PodName   string `json:"podName"`
	Reason    string `json:"reason"` // ScaleUp, RollingUpdate, Deleted, Crashed
	TotalPods int32  `json:"totalPods"`
	Timestamp string `json:"timestamp,omitempty"`
}

// WatchPodLogsRequest from frontend
type WatchPodLogsRequest struct {
	ClusterID       string `json:"clusterId"`
	Namespace       string `json:"namespace"`
	PodName         string `json:"podName"`
	ContainerName   string `json:"containerName,omitempty"`
	TailLines       int32  `json:"tailLines"`
	Follow          bool   `json:"follow"`
	Timestamps      bool   `json:"timestamps"`
	Previous        bool   `json:"previous"`               // legacy proto field 7 — independent of IncludePrevious
	IncludePrevious bool   `json:"includePrevious"`        // smart previous-instance dump (proto field 9)
	SinceTime       string `json:"sinceTime,omitempty"`    // ISO timestamp: where a reopened stream goes on
	SinceSeconds    int64  `json:"sinceSeconds,omitempty"` // the selected time range, measured on the cluster's clock
	TimeoutSeconds  int32  `json:"timeoutSeconds,omitempty"`
	// subId-scoped lifecycle. Both fields mandatory — adapter
	// generates the UUID per call via useSubscriptionLifecycle.register().
	SubscriptionID  string `json:"subscriptionId"`
	ClientSessionID string `json:"clientSessionId"`
}

// WatchPodLogs starts streaming pod logs to frontend via Wails events.
// Each call requires a unique SubscriptionID — events emit to a per-sub
// channel ("scout:podlogs:{subId}") so JS handlers do not need to filter.
func (b *ScoutBackend) WatchPodLogs(req WatchPodLogsRequest) error {
	if req.SubscriptionID == "" {
		return fmt.Errorf("WatchPodLogs: subscriptionId is required")
	}
	if req.ClientSessionID == "" {
		return fmt.Errorf("WatchPodLogs: clientSessionId is required")
	}
	channelName := fmt.Sprintf("scout:podlogs:%s", req.SubscriptionID)
	watchKey := fmt.Sprintf("podlogs:%s", req.SubscriptionID)
	fmt.Printf("[Backend] WatchPodLogs starting for %s\n", watchKey)

	ctx, cancel := context.WithCancel(b.serverCtx)
	done := make(chan struct{})
	if err := b.subs.Register(req.SubscriptionID, req.ClientSessionID, "podlogs", cancel, done); err != nil {
		cancel()
		close(done) // consistency with session.go / files.go Register-failure paths
		return fmt.Errorf("WatchPodLogs: registry register failed: %w", err)
	}

	go func() {
		defer close(done)
		defer b.subs.RemoveOnExit(req.SubscriptionID)

		stream, err := b.observabilityClient.WatchPodLogs(ctx, &scoutv1.PodLogsRequest{
			ClusterId: req.ClusterID,
			Namespace: req.Namespace,
			PodName:   req.PodName,
			Container: req.ContainerName,
			Options:   podLogOptions(req),
		})
		if err != nil {
			if ctx.Err() == nil {
				runtime.EventsEmit(b.wailsCtx, channelName+":error", logWatchEndPayload(err))
			}
			fmt.Printf("[Backend] WatchPodLogs stream error for %s: %v\n", watchKey, err)
			return
		}

		for {
			entry, err := stream.Recv()
			if err != nil {
				if ctx.Err() == nil {
					runtime.EventsEmit(b.wailsCtx, channelName+":error", logWatchEndPayload(err))
				}
				return
			}

			// Per-sub channel — no key filter needed JS-side (channel IS the key).
			runtime.EventsEmit(b.wailsCtx, channelName, map[string]interface{}{
				"entry": mapLogEntry(entry),
			})
		}
	}()

	return nil
}

// StopWatchPodLogs is race-free.
// SubscriptionIDs are UUID-unique per call; the key-collision race of an
// earlier design (same watchKey for Stop+Watch during 60s watchdog
// reconnect) is structurally impossible — Stop targets exactly one
// subscription by ID-equality. See the TestRapidStopWatchCyclesNoEventDrop
// regression guard.
func (b *ScoutBackend) StopWatchPodLogs(subscriptionID string) {
	fmt.Printf("[Backend] StopWatchPodLogs for %s\n", subscriptionID)
	b.subs.CancelBySubID(subscriptionID)
}

// WatchControllerLogsRequest from frontend
type WatchControllerLogsRequest struct {
	ClusterID         string `json:"clusterId"`
	Namespace         string `json:"namespace"`
	ControllerType    string `json:"controllerType"` // Deployment, StatefulSet, DaemonSet
	ControllerName    string `json:"controllerName"`
	TailLines         int32  `json:"tailLines"`
	Follow            bool   `json:"follow"`
	Timestamps        bool   `json:"timestamps"`
	PodNameFilter     string `json:"podNameFilter,omitempty"`
	ContainerFilter   string `json:"containerFilter,omitempty"`
	IncludeTerminated bool   `json:"includeTerminated"`
	IncludePrevious   bool   `json:"includePrevious"`     // smart previous-instance dump (proto field 9)
	SinceTime         string `json:"sinceTime,omitempty"` // see WatchPodLogsRequest
	SinceSeconds      int64  `json:"sinceSeconds,omitempty"`
	TimeoutSeconds    int32  `json:"timeoutSeconds,omitempty"`
	// subId-scoped lifecycle. See WatchPodLogsRequest comment.
	SubscriptionID  string `json:"subscriptionId"`
	ClientSessionID string `json:"clientSessionId"`
}

// WatchControllerLogs starts streaming aggregated controller logs.
// Scout aggregates logs from all pods matching controller's label selector.
// Per-sub channel "scout:controllerlogs:{subId}" — mirrors WatchPodLogs.
func (b *ScoutBackend) WatchControllerLogs(req WatchControllerLogsRequest) error {
	if req.SubscriptionID == "" {
		return fmt.Errorf("WatchControllerLogs: subscriptionId is required")
	}
	if req.ClientSessionID == "" {
		return fmt.Errorf("WatchControllerLogs: clientSessionId is required")
	}
	channelName := fmt.Sprintf("scout:controllerlogs:%s", req.SubscriptionID)
	watchKey := fmt.Sprintf("controllerlogs:%s", req.SubscriptionID)
	fmt.Printf("[Backend] WatchControllerLogs starting for %s\n", watchKey)

	ctx, cancel := context.WithCancel(b.serverCtx)
	done := make(chan struct{})
	if err := b.subs.Register(req.SubscriptionID, req.ClientSessionID, "controllerlogs", cancel, done); err != nil {
		cancel()
		close(done)
		return fmt.Errorf("WatchControllerLogs: registry register failed: %w", err)
	}

	go func() {
		defer close(done)
		defer b.subs.RemoveOnExit(req.SubscriptionID)

		stream, err := b.observabilityClient.WatchControllerLogs(ctx, &scoutv1.ControllerLogsRequest{
			ClusterId:         req.ClusterID,
			Namespace:         req.Namespace,
			ControllerType:    req.ControllerType,
			ControllerName:    req.ControllerName,
			Options:           controllerLogOptions(req),
			PodNameFilter:     req.PodNameFilter,
			ContainerFilter:   req.ContainerFilter,
			IncludeTerminated: req.IncludeTerminated,
		})
		if err != nil {
			if ctx.Err() == nil {
				runtime.EventsEmit(b.wailsCtx, channelName+":error", logWatchEndPayload(err))
			}
			fmt.Printf("[Backend] WatchControllerLogs stream error for %s: %v\n", watchKey, err)
			return
		}

		for {
			entry, err := stream.Recv()
			if err != nil {
				if ctx.Err() == nil {
					runtime.EventsEmit(b.wailsCtx, channelName+":error", logWatchEndPayload(err))
				}
				return
			}

			// Per-sub channel — Entry still includes podName to identify which
			// pod the log came from (aggregated controller stream invariant).
			runtime.EventsEmit(b.wailsCtx, channelName, map[string]interface{}{
				"entry": mapLogEntry(entry),
			})
		}
	}()

	return nil
}

func logWatchEndPayload(err error) map[string]any {
	return map[string]any{
		"error":  err.Error(),
		"code":   status.Code(err).String(),
		"closed": errors.Is(err, io.EOF),
	}
}

func podLogOptions(req WatchPodLogsRequest) *scoutv1.LogOptions {
	options := &scoutv1.LogOptions{
		TailLines: req.TailLines, Follow: req.Follow, Timestamps: req.Timestamps,
		Previous: req.Previous, IncludePrevious: req.IncludePrevious, TimeoutSeconds: req.TimeoutSeconds,
		SinceSeconds: req.SinceSeconds,
	}
	if t, err := time.Parse(time.RFC3339Nano, req.SinceTime); err == nil {
		options.SinceTime = timestamppb.New(t)
	}
	return options
}

func controllerLogOptions(req WatchControllerLogsRequest) *scoutv1.LogOptions {
	options := &scoutv1.LogOptions{
		TailLines: req.TailLines, Follow: req.Follow, Timestamps: req.Timestamps,
		IncludePrevious: req.IncludePrevious, TimeoutSeconds: req.TimeoutSeconds,
		SinceSeconds: req.SinceSeconds,
	}
	if t, err := time.Parse(time.RFC3339Nano, req.SinceTime); err == nil {
		options.SinceTime = timestamppb.New(t)
	}
	return options
}

// StopWatchControllerLogs — subId-scoped cancel. Same race-free
// rationale as StopWatchPodLogs above (subIds are UUID-unique per call so the
// key-collision race is structurally impossible).
func (b *ScoutBackend) StopWatchControllerLogs(subscriptionID string) {
	fmt.Printf("[Backend] StopWatchControllerLogs for %s\n", subscriptionID)
	b.subs.CancelBySubID(subscriptionID)
}

// === Helper functions ===

// mapLogEntry converts proto LogEntry to frontend struct
func mapLogEntry(entry *scoutv1.LogEntry) LogEntry {
	var timestamp string
	if entry.Timestamp != nil {
		timestamp = entry.Timestamp.AsTime().Format(time.RFC3339Nano)
	}

	return LogEntry{
		Timestamp:        timestamp,
		Message:          entry.Message,
		ContainerName:    entry.ContainerName,
		PodName:          entry.PodName,
		Namespace:        entry.Namespace,
		Stream:           entry.Stream,
		EventType:        mapLogEventType(entry.EventType),
		NodeName:         entry.NodeName,
		PodPhase:         mapPodPhase(entry.PodPhase),
		StreamClosed:     entry.StreamClosed,
		FromPrevious:     entry.FromPrevious, // parity with web mapLogEntry
		ErrorMessage:     entry.ErrorMessage,
		ErrorCode:        mapErrorCode(entry.ErrorCode),
		ReconnectAttempt: entry.ReconnectAttempt,
		LinesMissed:      entry.LinesMissed,
		Resumed:          entry.Resumed,
		PodLifecycle:     mapPodLifecycle(entry.PodLifecycle),
	}
}

// mapLogEventType converts proto EventType enum to string
func mapLogEventType(eventType scoutv1.LogEntry_EventType) string {
	switch eventType {
	case scoutv1.LogEntry_EVENT_TYPE_LOG:
		return "LOG"
	case scoutv1.LogEntry_EVENT_TYPE_ERROR:
		return "ERROR"
	case scoutv1.LogEntry_EVENT_TYPE_RECONNECTED:
		return "RECONNECTED"
	case scoutv1.LogEntry_EVENT_TYPE_CLOSED:
		return "CLOSED"
	case scoutv1.LogEntry_EVENT_TYPE_POD_ADDED:
		return "POD_ADDED"
	case scoutv1.LogEntry_EVENT_TYPE_POD_REMOVED:
		return "POD_REMOVED"
	case scoutv1.LogEntry_EVENT_TYPE_CONTROLLER_DELETED:
		return "CONTROLLER_DELETED"
	case scoutv1.LogEntry_EVENT_TYPE_GAP:
		return "GAP"
	default:
		return "LOG"
	}
}

// mapPodPhase converts proto PodPhase enum to string
func mapPodPhase(phase scoutv1.PodPhase) string {
	switch phase {
	case scoutv1.PodPhase_POD_PHASE_PENDING:
		return "Pending"
	case scoutv1.PodPhase_POD_PHASE_RUNNING:
		return "Running"
	case scoutv1.PodPhase_POD_PHASE_SUCCEEDED:
		return "Succeeded"
	case scoutv1.PodPhase_POD_PHASE_FAILED:
		return "Failed"
	case scoutv1.PodPhase_POD_PHASE_UNKNOWN:
		return "Unknown"
	default:
		return "Unknown"
	}
}

// mapErrorCode converts proto ErrorCode enum to string
func mapErrorCode(code scoutv1.ErrorCode) string {
	switch code {
	case scoutv1.ErrorCode_ERROR_CODE_UNSPECIFIED:
		return ""
	case scoutv1.ErrorCode_ERROR_CODE_METRICS_SERVER_UNAVAILABLE:
		return "METRICS_UNAVAILABLE"
	case scoutv1.ErrorCode_ERROR_CODE_METRICS_API_ERROR:
		return "METRICS_API_ERROR"
	case scoutv1.ErrorCode_ERROR_CODE_CLUSTER_UNAVAILABLE:
		return "CLUSTER_UNAVAILABLE"
	case scoutv1.ErrorCode_ERROR_CODE_AUTHENTICATION_FAILED:
		return "AUTHENTICATION_FAILED"
	case scoutv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED:
		return "PERMISSION_DENIED"
	case scoutv1.ErrorCode_ERROR_CODE_POD_NOT_FOUND:
		return "POD_NOT_FOUND"
	case scoutv1.ErrorCode_ERROR_CODE_POD_DELETED:
		return "POD_DELETED"
	case scoutv1.ErrorCode_ERROR_CODE_CONTAINER_NOT_FOUND:
		return "CONTAINER_NOT_FOUND"
	case scoutv1.ErrorCode_ERROR_CODE_CONTAINER_TERMINATED:
		return "CONTAINER_TERMINATED"
	case scoutv1.ErrorCode_ERROR_CODE_CONTAINER_WAITING:
		return "CONTAINER_WAITING"
	case scoutv1.ErrorCode_ERROR_CODE_STREAM_INTERRUPTED:
		return "STREAM_INTERRUPTED"
	case scoutv1.ErrorCode_ERROR_CODE_TIMEOUT:
		return "TIMEOUT"
	case scoutv1.ErrorCode_ERROR_CODE_WATCH_CLOSED:
		return "WATCH_CLOSED"
	case scoutv1.ErrorCode_ERROR_CODE_RESOURCE_VERSION_TOO_OLD:
		return "RESOURCE_VERSION_TOO_OLD"
	case scoutv1.ErrorCode_ERROR_CODE_API_ERROR:
		return "API_ERROR"
	default:
		return ""
	}
}

// mapPodLifecycle converts proto PodLifecycleInfo to frontend struct
func mapPodLifecycle(pl *scoutv1.PodLifecycleInfo) *PodLifecycleInfo {
	if pl == nil {
		return nil
	}
	var timestamp string
	if pl.Timestamp != nil {
		timestamp = pl.Timestamp.AsTime().Format(time.RFC3339)
	}
	return &PodLifecycleInfo{
		PodName:   pl.PodName,
		Reason:    pl.Reason,
		TotalPods: pl.TotalPods,
		Timestamp: timestamp,
	}
}

// EventEntryFrontend represents event entry for frontend (matches TypeScript EventEntry)
type EventEntryFrontend struct {
	StreamEventType         string `json:"streamEventType"`
	UID                     string `json:"uid,omitempty"`  // K8s metadata.uid, primary dedup key
	Name                    string `json:"name,omitempty"` // K8s metadata.name (Event resource name, not involvedObject name)
	Type                    string `json:"type"`
	Reason                  string `json:"reason"`
	Message                 string `json:"message"`
	EventTime               string `json:"eventTime,omitempty"` // K8s Events v1 API primary timestamp (RFC3339)
	FirstTimestamp          string `json:"firstTimestamp,omitempty"`
	LastTimestamp           string `json:"lastTimestamp,omitempty"`
	Count                   int32  `json:"count"`
	Source                  string `json:"source,omitempty"`
	InvolvedObjectKind      string `json:"involvedObjectKind,omitempty"`
	InvolvedObjectName      string `json:"involvedObjectName,omitempty"`
	InvolvedObjectNamespace string `json:"involvedObjectNamespace,omitempty"`
}

// WatchNamespaceEventsRequest from frontend
type WatchNamespaceEventsRequest struct {
	ClusterID    string   `json:"clusterId"`
	Namespace    string   `json:"namespace"`              // empty = all namespaces (allNamespaces=true)
	Types        []string `json:"types,omitempty"`        // e.g., ["Warning"]
	SinceMinutes int      `json:"sinceMinutes,omitempty"` // 0 = no limit, >0 = last N minutes
	// subId-scoped lifecycle. See WatchPodLogsRequest comment.
	SubscriptionID  string `json:"subscriptionId"`
	ClientSessionID string `json:"clientSessionId"`
}

// WatchNamespaceEvents starts streaming namespace events to frontend via Wails events.
// Per-sub channel "scout:namespace-events:{subId}" — mirrors WatchPodLogs.
func (b *ScoutBackend) WatchNamespaceEvents(req WatchNamespaceEventsRequest) error {
	if req.SubscriptionID == "" {
		return fmt.Errorf("WatchNamespaceEvents: subscriptionId is required")
	}
	if req.ClientSessionID == "" {
		return fmt.Errorf("WatchNamespaceEvents: clientSessionId is required")
	}
	channelName := fmt.Sprintf("scout:namespace-events:%s", req.SubscriptionID)
	watchKey := fmt.Sprintf("namespace-events:%s", req.SubscriptionID)
	fmt.Printf("[Backend] WatchNamespaceEvents starting for %s\n", watchKey)

	ctx, cancel := context.WithCancel(b.serverCtx)
	done := make(chan struct{})
	if err := b.subs.Register(req.SubscriptionID, req.ClientSessionID, "namespace-events", cancel, done); err != nil {
		cancel()
		close(done)
		return fmt.Errorf("WatchNamespaceEvents: registry register failed: %w", err)
	}

	go func() {
		defer close(done)
		defer b.subs.RemoveOnExit(req.SubscriptionID)

		// Build filter from request.
		// ⚠️ Limitation: proto NamespaceEventFilter.Type accepts single string.
		// If req.Types has multiple elements, only the first is used.
		// For Cluster Dashboard this is fine — always ["Warning"].
		var filter *scoutv1.NamespaceEventFilter
		if len(req.Types) > 0 {
			if len(req.Types) > 1 {
				fmt.Printf("[Backend] WatchNamespaceEvents: warning — only first type used, got %v\n", req.Types)
			}
			filter = &scoutv1.NamespaceEventFilter{
				Type: req.Types[0],
			}
		}

		grpcReq := &scoutv1.NamespaceEventsRequest{
			ClusterId:     req.ClusterID,
			Namespace:     req.Namespace,
			Filter:        filter,
			Follow:        true,
			AllNamespaces: req.Namespace == "",
		}
		if req.SinceMinutes > 0 {
			grpcReq.Since = timestamppb.New(time.Now().Add(-time.Duration(req.SinceMinutes) * time.Minute))
		}

		stream, err := b.observabilityClient.WatchNamespaceEvents(ctx, grpcReq)
		if err != nil {
			if ctx.Err() == nil {
				runtime.EventsEmit(b.wailsCtx, channelName+":error", map[string]string{
					"error": err.Error(),
				})
			}
			fmt.Printf("[Backend] WatchNamespaceEvents stream error for %s: %v\n", watchKey, err)
			return
		}

		for {
			entry, err := stream.Recv()
			if err != nil {
				if ctx.Err() == nil {
					runtime.EventsEmit(b.wailsCtx, channelName+":error", map[string]string{
						"error": err.Error(),
					})
				}
				return
			}

			// Per-sub channel — no key filter needed JS-side (channel IS the key).
			runtime.EventsEmit(b.wailsCtx, channelName, map[string]interface{}{
				"entry": mapEventEntryToFrontend(entry),
			})
		}
	}()

	return nil
}

// StopWatchNamespaceEvents — subId-scoped cancel. Same race-free
// rationale as StopWatchPodLogs above (subIds are UUID-unique per call so the
// key-collision race is structurally impossible).
func (b *ScoutBackend) StopWatchNamespaceEvents(subscriptionID string) {
	fmt.Printf("[Backend] StopWatchNamespaceEvents for %s\n", subscriptionID)
	b.subs.CancelBySubID(subscriptionID)
}

// mapEventEntryToFrontend converts proto EventEntry to frontend struct
func mapEventEntryToFrontend(entry *scoutv1.EventEntry) EventEntryFrontend {
	result := EventEntryFrontend{
		StreamEventType: eventStreamTypeToFrontend(entry.GetStreamEventType()),
		UID:             entry.GetUid(),
		Name:            entry.GetName(),
		Type:            entry.GetType(),
		Reason:          entry.GetReason(),
		Message:         entry.GetMessage(),
		Count:           entry.GetCount(),
	}
	if entry.GetEventTime() != nil {
		result.EventTime = entry.GetEventTime().AsTime().Format(time.RFC3339)
	}
	if entry.GetFirstTimestamp() != nil {
		result.FirstTimestamp = entry.GetFirstTimestamp().AsTime().Format(time.RFC3339)
	}
	if entry.GetLastTimestamp() != nil {
		result.LastTimestamp = entry.GetLastTimestamp().AsTime().Format(time.RFC3339)
	}
	if src := entry.GetSource(); src != nil {
		result.Source = src.GetComponent()
	}
	if obj := entry.GetInvolvedObject(); obj != nil {
		result.InvolvedObjectKind = obj.GetKind()
		result.InvolvedObjectName = obj.GetName()
		result.InvolvedObjectNamespace = obj.GetNamespace()
	}
	return result
}

func eventStreamTypeToFrontend(eventType scoutv1.EventEntry_StreamEventType) string {
	switch eventType {
	case scoutv1.EventEntry_STREAM_EVENT_TYPE_EVENT:
		return "EVENT"
	case scoutv1.EventEntry_STREAM_EVENT_TYPE_ERROR:
		return "ERROR"
	case scoutv1.EventEntry_STREAM_EVENT_TYPE_RECONNECTED:
		return "RECONNECTED"
	default:
		return "UNSPECIFIED"
	}
}

// WatchResourceEventsRequest from frontend
type WatchResourceEventsRequest struct {
	ClusterID string `json:"clusterId"`
	Namespace string `json:"namespace"` // empty for cluster-scoped resources (Node, PV, etc.)
	Kind      string `json:"kind"`      // Required: Pod, Node, Service, Deployment, etc.
	Name      string `json:"name"`      // Optional: empty = all resources of this kind
	// subId-scoped lifecycle. See WatchPodLogsRequest comment.
	SubscriptionID  string `json:"subscriptionId"`
	ClientSessionID string `json:"clientSessionId"`
}

// WatchResourceEvents starts streaming events for a specific resource to frontend via Wails events.
// Per-sub channel "scout:resource-events:{subId}" — mirrors WatchPodLogs.
// Reuses mapEventEntryToFrontend() for proto → frontend conversion.
func (b *ScoutBackend) WatchResourceEvents(req WatchResourceEventsRequest) error {
	if req.SubscriptionID == "" {
		return fmt.Errorf("WatchResourceEvents: subscriptionId is required")
	}
	if req.ClientSessionID == "" {
		return fmt.Errorf("WatchResourceEvents: clientSessionId is required")
	}
	channelName := fmt.Sprintf("scout:resource-events:%s", req.SubscriptionID)
	watchKey := fmt.Sprintf("resource-events:%s", req.SubscriptionID)
	fmt.Printf("[Backend] WatchResourceEvents starting for %s\n", watchKey)

	ctx, cancel := context.WithCancel(b.serverCtx)
	done := make(chan struct{})
	if err := b.subs.Register(req.SubscriptionID, req.ClientSessionID, "resource-events", cancel, done); err != nil {
		cancel()
		close(done)
		return fmt.Errorf("WatchResourceEvents: registry register failed: %w", err)
	}

	go func() {
		defer close(done)
		defer b.subs.RemoveOnExit(req.SubscriptionID)

		grpcReq := &scoutv1.ResourceEventsRequest{
			ClusterId: req.ClusterID,
			Namespace: req.Namespace,
			Kind:      req.Kind,
			Name:      req.Name,
			Follow:    true,
		}

		stream, err := b.observabilityClient.WatchResourceEvents(ctx, grpcReq)
		if err != nil {
			if ctx.Err() == nil {
				runtime.EventsEmit(b.wailsCtx, channelName+":error", map[string]string{
					"error": err.Error(),
				})
			}
			fmt.Printf("[Backend] WatchResourceEvents stream error for %s: %v\n", watchKey, err)
			return
		}

		for {
			entry, err := stream.Recv()
			if err != nil {
				if ctx.Err() == nil {
					runtime.EventsEmit(b.wailsCtx, channelName+":error", map[string]string{
						"error": err.Error(),
					})
				}
				return
			}

			// Per-sub channel — no key filter needed JS-side (channel IS the key).
			runtime.EventsEmit(b.wailsCtx, channelName, map[string]interface{}{
				"entry": mapEventEntryToFrontend(entry),
			})
		}
	}()

	return nil
}

// StopWatchResourceEvents — subId-scoped cancel. Same race-free
// rationale as StopWatchPodLogs above (subIds are UUID-unique per call so the
// key-collision race is structurally impossible).
func (b *ScoutBackend) StopWatchResourceEvents(subscriptionID string) {
	fmt.Printf("[Backend] StopWatchResourceEvents for %s\n", subscriptionID)
	b.subs.CancelBySubID(subscriptionID)
}
