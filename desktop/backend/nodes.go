// nodes.go - Node action handlers for Wails frontend
//
// Provides Wails bindings for node operations (Cordon, Uncordon, Drain).
// Uses Wails runtime.EventsEmit for streaming updates to frontend.
package backend

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// ─────────────────────────────────────────────────────────────────────────────
// Request/Response Types (match TypeScript interfaces)
// ─────────────────────────────────────────────────────────────────────────────

// NodeActionRequest from frontend
type NodeActionRequest struct {
	ClusterID     string        `json:"clusterId"`
	Action        string        `json:"action"` // CORDON, UNCORDON, DRAIN
	Names         []string      `json:"names,omitempty"`
	LabelSelector string        `json:"labelSelector,omitempty"`
	FieldSelector string        `json:"fieldSelector,omitempty"`
	DrainOptions  *DrainOptions `json:"drainOptions,omitempty"`
}

// DrainOptions for DRAIN action
type DrainOptions struct {
	IgnoreDaemonsets   bool  `json:"ignoreDaemonsets"`
	DeleteEmptydirData bool  `json:"deleteEmptydirData"`
	Force              bool  `json:"force"`
	GracePeriodSeconds int64 `json:"gracePeriodSeconds"`
	TimeoutSeconds     int64 `json:"timeoutSeconds"`
	DisableEviction    bool  `json:"disableEviction"`
}

// NodeStatusUpdate sent to frontend via events
type NodeStatusUpdate struct {
	NodeName     string    `json:"nodeName"`
	Status       string    `json:"status"` // PENDING, IN_PROGRESS, SUCCESS, FAILED
	PodsToEvict  int32     `json:"podsToEvict"`
	PodsEvicted  int32     `json:"podsEvicted"`
	PodNames     []string  `json:"podNames"` // remaining pods
	ErrorMessage string    `json:"errorMessage,omitempty"`
	Timestamp    time.Time `json:"timestamp,omitempty"`
}

// JobSummary sent when action completes
type JobSummary struct {
	TotalTargets  int32     `json:"totalTargets"`
	Successful    int32     `json:"successful"`
	Failed        int32     `json:"failed"`
	FailedTargets []string  `json:"failedTargets"`
	StartedAt     time.Time `json:"startedAt"`
	CompletedAt   time.Time `json:"completedAt"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Node Action State
// ─────────────────────────────────────────────────────────────────────────────

var (
	nodeActionMu     sync.Mutex
	nodeActionCancel context.CancelFunc
)

// ─────────────────────────────────────────────────────────────────────────────
// Public Methods (Wails bindings)
// ─────────────────────────────────────────────────────────────────────────────

// ExecuteNodeAction starts a node action and streams updates via events.
// Events emitted:
//   - "node-action-status": NodeStatusUpdate for each node progress
//   - "node-action-summary": JobSummary when action completes
//   - "node-action-error": error message on failure
func (b *ScoutBackend) ExecuteNodeAction(req NodeActionRequest) error {
	fmt.Printf("[Nodes] ExecuteNodeAction: %s on %v\n", req.Action, req.Names)

	// Cancel any existing action
	nodeActionMu.Lock()
	if nodeActionCancel != nil {
		nodeActionCancel()
	}
	ctx, cancel := context.WithCancel(b.serverCtx)
	nodeActionCancel = cancel
	nodeActionMu.Unlock()

	// Convert request to proto
	protoReq := &scoutv1.NodeActionRequest{
		ClusterId: req.ClusterID,
	}

	// Set action type
	switch req.Action {
	case "CORDON":
		protoReq.Action = scoutv1.NodeActionRequest_CORDON
	case "UNCORDON":
		protoReq.Action = scoutv1.NodeActionRequest_UNCORDON
	case "DRAIN":
		protoReq.Action = scoutv1.NodeActionRequest_DRAIN
	default:
		return fmt.Errorf("unknown action: %s", req.Action)
	}

	// Set target selector
	if len(req.Names) > 0 {
		protoReq.TargetSelector = &scoutv1.NodeActionRequest_Names{
			Names: &scoutv1.ResourceNameList{Names: req.Names},
		}
	} else if req.LabelSelector != "" {
		protoReq.TargetSelector = &scoutv1.NodeActionRequest_LabelSelector{
			LabelSelector: req.LabelSelector,
		}
	} else if req.FieldSelector != "" {
		protoReq.TargetSelector = &scoutv1.NodeActionRequest_FieldSelector{
			FieldSelector: req.FieldSelector,
		}
	} else {
		return fmt.Errorf("no target selector specified")
	}

	// Set drain options if present
	if req.DrainOptions != nil {
		protoReq.DrainOptions = &scoutv1.DrainOptions{
			IgnoreDaemonsets:   req.DrainOptions.IgnoreDaemonsets,
			DeleteEmptydirData: req.DrainOptions.DeleteEmptydirData,
			Force:              req.DrainOptions.Force,
			GracePeriodSeconds: req.DrainOptions.GracePeriodSeconds,
			TimeoutSeconds:     req.DrainOptions.TimeoutSeconds,
			DisableEviction:    req.DrainOptions.DisableEviction,
		}
	}

	// Start streaming in goroutine
	go b.streamNodeAction(ctx, protoReq)

	return nil
}

// CancelNodeAction cancels any ongoing node action
func (b *ScoutBackend) CancelNodeAction() {
	fmt.Println("[Nodes] CancelNodeAction called")
	nodeActionMu.Lock()
	defer nodeActionMu.Unlock()

	if nodeActionCancel != nil {
		nodeActionCancel()
		nodeActionCancel = nil
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// Internal Methods
// ─────────────────────────────────────────────────────────────────────────────

// streamNodeAction handles the gRPC stream and emits events to frontend
func (b *ScoutBackend) streamNodeAction(ctx context.Context, req *scoutv1.NodeActionRequest) {
	stream, err := b.actionClient.ExecuteNodeAction(ctx, req)
	if err != nil {
		fmt.Printf("[Nodes] ExecuteNodeAction error: %v\n", err)
		runtime.EventsEmit(b.wailsCtx, "node-action-error", err.Error())
		return
	}

	for {
		update, err := stream.Recv()
		if err == io.EOF {
			fmt.Println("[Nodes] Stream completed")
			return
		}
		if err != nil {
			fmt.Printf("[Nodes] Stream error: %v\n", err)
			runtime.EventsEmit(b.wailsCtx, "node-action-error", err.Error())
			return
		}

		// Handle update based on type (oneof)
		switch u := update.Update.(type) {
		case *scoutv1.NodeActionUpdate_NodeStatus:
			status := nodeStatusFromProto(u.NodeStatus)
			runtime.EventsEmit(b.wailsCtx, "node-action-status", status)

		case *scoutv1.NodeActionUpdate_Summary:
			summary := jobSummaryFromProto(u.Summary)
			runtime.EventsEmit(b.wailsCtx, "node-action-summary", summary)
		}
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// Proto Converters
// ─────────────────────────────────────────────────────────────────────────────

func nodeStatusFromProto(p *scoutv1.NodeStatusUpdate) NodeStatusUpdate {
	// Ensure PodNames is never nil (JSON null causes frontend Set() crash)
	podNames := p.PodNames
	if podNames == nil {
		podNames = []string{}
	}

	status := NodeStatusUpdate{
		NodeName:    p.NodeName,
		PodsToEvict: p.PodsToEvict,
		PodsEvicted: p.PodsEvicted,
		PodNames:    podNames,
	}

	// Convert status enum
	switch p.Status {
	case scoutv1.NodeStatusUpdate_PENDING:
		status.Status = "PENDING"
	case scoutv1.NodeStatusUpdate_IN_PROGRESS:
		status.Status = "IN_PROGRESS"
	case scoutv1.NodeStatusUpdate_SUCCESS:
		status.Status = "SUCCESS"
	case scoutv1.NodeStatusUpdate_FAILED:
		status.Status = "FAILED"
		status.ErrorMessage = p.ErrorMessage
	}

	if p.Timestamp != nil {
		status.Timestamp = p.Timestamp.AsTime()
	}

	return status
}

func jobSummaryFromProto(p *scoutv1.JobSummary) JobSummary {
	// Ensure FailedTargets is never nil (JSON null causes frontend spread error)
	failedTargets := p.FailedTargets
	if failedTargets == nil {
		failedTargets = []string{}
	}

	summary := JobSummary{
		TotalTargets:  p.TotalTargets,
		Successful:    p.Successful,
		Failed:        p.Failed,
		FailedTargets: failedTargets,
	}

	if p.StartedAt != nil {
		summary.StartedAt = p.StartedAt.AsTime()
	}
	if p.CompletedAt != nil {
		summary.CompletedAt = p.CompletedAt.AsTime()
	}

	return summary
}
