// bulk.go - Bulk action handlers for Wails frontend
//
// Provides Wails bindings for Bulk operations (Delete, Label).
// Uses session-specific Wails events for streaming updates to frontend.
// This allows multiple parallel operations without event collision.
package backend

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// ─────────────────────────────────────────────────────────────────────────────
// Request/Response Types (match TypeScript interfaces)
// ─────────────────────────────────────────────────────────────────────────────

// BulkActionRequest from frontend
type BulkActionRequest struct {
	SessionID    string        `json:"sessionId"` // Unique session ID for event routing
	ClusterID    string        `json:"clusterId"`
	Namespace    string        `json:"namespace"`
	ResourceType string        `json:"resourceType"`
	ActionType   string        `json:"actionType"` // DELETE, LABEL
	Names        []string      `json:"names"`
	DeleteParams *DeleteParams `json:"deleteParams,omitempty"`
	LabelParams  *LabelParams  `json:"labelParams,omitempty"`
}

// DeleteParams for DELETE action
type DeleteParams struct {
	Force              bool  `json:"force,omitempty"`
	GracePeriodSeconds int64 `json:"gracePeriodSeconds,omitempty"`
}

// LabelParams for LABEL action
type LabelParams struct {
	Labels       map[string]string `json:"labels,omitempty"`
	RemoveLabels []string          `json:"removeLabels,omitempty"`
}

// BulkStatusUpdate sent to frontend via session-specific events
type BulkStatusUpdate struct {
	ResourceName string    `json:"resourceName"`
	Status       string    `json:"status"` // PENDING, IN_PROGRESS, SUCCESS, FAILED
	ErrorMessage string    `json:"errorMessage,omitempty"`
	Timestamp    time.Time `json:"timestamp,omitempty"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Bulk Action State
// ─────────────────────────────────────────────────────────────────────────────

// bulkActions are the running bulk actions by session (file_transfers.go's
// table: a cancel that overtakes its Execute is honoured).
var bulkActions = newTransferTable()

// noSummaryMessage is the error event of an action stream (bulk, workload,
// Job, CronJob) that ended without its summary.
const noSummaryMessage = "the action ended without a summary"

// ─────────────────────────────────────────────────────────────────────────────
// Public Methods (Wails bindings)
// ─────────────────────────────────────────────────────────────────────────────

// ExecuteBulkAction starts a Bulk action and streams updates via session-specific events.
// Events emitted (with sessionId suffix):
//   - "bulk-action-status:{sessionId}": BulkStatusUpdate for each resource progress
//   - "bulk-action-summary:{sessionId}": JobSummary when action completes
//   - "bulk-action-error:{sessionId}": error message on failure
//
// SessionID allows multiple parallel operations without event collision.
func (b *ScoutBackend) ExecuteBulkAction(req BulkActionRequest) error {
	fmt.Printf("[Bulk] ExecuteBulkAction: %s on %d resources in namespace %s (session: %s)\n",
		req.ActionType, len(req.Names), req.Namespace, req.SessionID)

	if req.SessionID == "" {
		return fmt.Errorf("sessionId is required")
	}

	// Context of this action, cancelled by CancelBulkAction (even one that
	// arrived first) and released when it ends
	ctx, end, ok := bulkActions.start(b.serverCtx, req.SessionID)
	defer end()
	if !ok {
		return fmt.Errorf("bulk action session %s is already running", req.SessionID)
	}
	if ctx.Err() != nil {
		return nil // cancelled before it started: nothing to run or report
	}

	// Convert request to proto
	protoReq, err := b.buildBulkProtoRequest(req)
	if err != nil {
		return err
	}

	// Start streaming (blocking - runs in Wails goroutine pool)
	b.streamBulkAction(ctx, req.SessionID, protoReq)

	return nil
}

// CancelBulkAction cancels a specific bulk action by sessionId
func (b *ScoutBackend) CancelBulkAction(sessionID string) {
	fmt.Printf("[Bulk] CancelBulkAction called for session: %s\n", sessionID)
	bulkActions.cancel(sessionID)
}

// ─────────────────────────────────────────────────────────────────────────────
// Internal Methods
// ─────────────────────────────────────────────────────────────────────────────

// buildBulkProtoRequest converts BulkActionRequest to proto
func (b *ScoutBackend) buildBulkProtoRequest(req BulkActionRequest) (*scoutv1.BulkActionRequest, error) {
	protoReq := &scoutv1.BulkActionRequest{
		ClusterId:    req.ClusterID,
		Namespace:    req.Namespace,
		ResourceType: req.ResourceType,
	}

	// Set action type
	switch req.ActionType {
	case "DELETE":
		protoReq.Action = scoutv1.BulkActionRequest_DELETE
	case "LABEL":
		protoReq.Action = scoutv1.BulkActionRequest_LABEL
	default:
		return nil, fmt.Errorf("unknown action type: %s", req.ActionType)
	}

	// Set target selector (names)
	if len(req.Names) > 0 {
		protoReq.TargetSelector = &scoutv1.BulkActionRequest_Names{
			Names: &scoutv1.ResourceNameList{Names: req.Names},
		}
	} else {
		return nil, fmt.Errorf("no resource names specified")
	}

	// Set action-specific params
	if req.DeleteParams != nil {
		protoReq.DeleteParams = &scoutv1.DeleteParams{
			Force:              req.DeleteParams.Force,
			GracePeriodSeconds: req.DeleteParams.GracePeriodSeconds,
		}
	}

	if req.LabelParams != nil {
		protoReq.LabelParams = &scoutv1.LabelParams{
			Labels:       req.LabelParams.Labels,
			RemoveLabels: req.LabelParams.RemoveLabels,
		}
	}

	return protoReq, nil
}

// streamBulkAction handles the gRPC stream and emits session-specific events
func (b *ScoutBackend) streamBulkAction(ctx context.Context, sessionID string, req *scoutv1.BulkActionRequest) {
	statusEvent := fmt.Sprintf("bulk-action-status:%s", sessionID)
	summaryEvent := fmt.Sprintf("bulk-action-summary:%s", sessionID)
	errorEvent := fmt.Sprintf("bulk-action-error:%s", sessionID)

	stream, err := b.actionClient.ExecuteBulkAction(ctx, req)
	if err != nil {
		fmt.Printf("[Bulk] ExecuteBulkAction error: %v\n", err)
		runtime.EventsEmit(b.wailsCtx, errorEvent, err.Error())
		return
	}

	// A stream that ends without a summary must still end the frontend's
	// wait: it settles on a summary or an error event, nothing else.
	summarised := false
	for {
		update, err := stream.Recv()
		if err == io.EOF {
			fmt.Printf("[Bulk] Stream completed (session: %s)\n", sessionID)
			if !summarised {
				runtime.EventsEmit(b.wailsCtx, errorEvent, noSummaryMessage)
			}
			return
		}
		if err != nil {
			fmt.Printf("[Bulk] Stream error: %v\n", err)
			runtime.EventsEmit(b.wailsCtx, errorEvent, err.Error())
			return
		}

		// Handle update based on type (oneof)
		switch u := update.Update.(type) {
		case *scoutv1.BulkActionUpdate_TargetStatus:
			status := bulkStatusFromProto(u.TargetStatus)
			runtime.EventsEmit(b.wailsCtx, statusEvent, status)

		case *scoutv1.BulkActionUpdate_Summary:
			summarised = true
			// Reuse jobSummaryFromProto from nodes.go
			summary := jobSummaryFromProto(u.Summary)
			runtime.EventsEmit(b.wailsCtx, summaryEvent, summary)
		}
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// Proto Converters
// ─────────────────────────────────────────────────────────────────────────────

func bulkStatusFromProto(p *scoutv1.TargetStatusUpdate) BulkStatusUpdate {
	status := BulkStatusUpdate{
		ResourceName: p.ResourceName,
	}

	// Convert status enum
	switch p.Status {
	case scoutv1.TargetStatusUpdate_PENDING:
		status.Status = "PENDING"
	case scoutv1.TargetStatusUpdate_IN_PROGRESS:
		status.Status = "IN_PROGRESS"
	case scoutv1.TargetStatusUpdate_SUCCESS:
		status.Status = "SUCCESS"
	case scoutv1.TargetStatusUpdate_FAILED:
		status.Status = "FAILED"
		status.ErrorMessage = p.ErrorMessage
	}

	if p.Timestamp != nil {
		status.Timestamp = p.Timestamp.AsTime()
	}

	return status
}
