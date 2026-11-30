// jobs.go - Job action handlers for Wails frontend
//
// Provides Wails bindings for Job operations (Retrigger).
// Uses Wails runtime.EventsEmit for streaming updates to frontend.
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

// JobActionRequest from frontend
type JobActionRequest struct {
	SessionID        string            `json:"sessionId"` // Unique session ID for event routing and cancel
	ClusterID        string            `json:"clusterId"`
	Namespace        string            `json:"namespace"`
	Action           string            `json:"action"` // RETRIGGER
	Names            []string          `json:"names"`
	RetriggerOptions *RetriggerOptions `json:"retriggerOptions,omitempty"`
}

// RetriggerOptions for RETRIGGER action
type RetriggerOptions struct {
	JobNamePrefix string            `json:"jobNamePrefix,omitempty"`
	Annotations   map[string]string `json:"annotations,omitempty"`
}

// JobStatusUpdate sent to frontend via events
type JobStatusUpdate struct {
	SourceJobName  string    `json:"sourceJobName"`
	Status         string    `json:"status"` // PENDING, IN_PROGRESS, SUCCESS, FAILED
	CreatedJobName string    `json:"createdJobName,omitempty"`
	CreatedJobUid  string    `json:"createdJobUid,omitempty"`
	ErrorMessage   string    `json:"errorMessage,omitempty"`
	Timestamp      time.Time `json:"timestamp,omitempty"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Job Action State
// ─────────────────────────────────────────────────────────────────────────────

// jobActions are the running Job actions by session (file_transfers.go's
// table: a cancel that overtakes its Execute is honoured).
var jobActions = newTransferTable()

// ─────────────────────────────────────────────────────────────────────────────
// Public Methods (Wails bindings)
// ─────────────────────────────────────────────────────────────────────────────

// ExecuteJobAction starts a Job action and streams updates via session-specific events.
// Events emitted (with sessionId suffix):
//   - "job-action-status:{sessionId}": JobStatusUpdate for each Job progress
//   - "job-action-summary:{sessionId}": JobSummary when action completes
//   - "job-action-error:{sessionId}": error message on failure
//
// Calls run in parallel (one per namespace of a selection); the session keeps
// their events and their cancels apart.
func (b *ScoutBackend) ExecuteJobAction(req JobActionRequest) error {
	fmt.Printf("[Jobs] ExecuteJobAction: %s on %v in namespace %s (session: %s)\n",
		req.Action, req.Names, req.Namespace, req.SessionID)

	if req.SessionID == "" {
		return fmt.Errorf("sessionId is required")
	}

	// Convert request to proto
	protoReq := &scoutv1.JobActionRequest{
		ClusterId: req.ClusterID,
		Namespace: req.Namespace,
	}

	// Set action type
	switch req.Action {
	case "RETRIGGER":
		protoReq.Action = scoutv1.JobActionRequest_RETRIGGER
	default:
		return fmt.Errorf("unknown action: %s", req.Action)
	}

	// Set target selector (names)
	if len(req.Names) > 0 {
		protoReq.TargetSelector = &scoutv1.JobActionRequest_Names{
			Names: &scoutv1.ResourceNameList{Names: req.Names},
		}
	} else {
		return fmt.Errorf("no Job names specified")
	}

	// Set retrigger options if present
	if req.RetriggerOptions != nil {
		protoReq.RetriggerOptions = &scoutv1.RetriggerOptions{
			JobNamePrefix: req.RetriggerOptions.JobNamePrefix,
			Annotations:   req.RetriggerOptions.Annotations,
		}
	}

	// Context of this action, cancelled by CancelJobAction (even one that
	// arrived first) and released when its stream ends
	ctx, end, ok := jobActions.start(b.serverCtx, req.SessionID)
	if !ok {
		return fmt.Errorf("job action session %s is already running", req.SessionID)
	}
	if ctx.Err() != nil {
		end()
		return nil // cancelled before it started: nothing to run or report
	}

	// Start streaming in goroutine
	go func() {
		defer end()
		b.streamJobAction(ctx, req.SessionID, protoReq)
	}()

	return nil
}

// CancelJobAction cancels the Job action of one session
func (b *ScoutBackend) CancelJobAction(sessionID string) {
	fmt.Printf("[Jobs] CancelJobAction called for session: %s\n", sessionID)
	jobActions.cancel(sessionID)
}

// ─────────────────────────────────────────────────────────────────────────────
// Internal Methods
// ─────────────────────────────────────────────────────────────────────────────

// streamJobAction handles the gRPC stream and emits events to frontend
func (b *ScoutBackend) streamJobAction(ctx context.Context, sessionID string, req *scoutv1.JobActionRequest) {
	statusEvent := "job-action-status:" + sessionID
	summaryEvent := "job-action-summary:" + sessionID
	errorEvent := "job-action-error:" + sessionID

	stream, err := b.actionClient.ExecuteJobAction(ctx, req)
	if err != nil {
		fmt.Printf("[Jobs] ExecuteJobAction error: %v\n", err)
		runtime.EventsEmit(b.wailsCtx, errorEvent, err.Error())
		return
	}

	summarised := false // without a summary the EOF is an error event (noSummaryMessage)
	for {
		update, err := stream.Recv()
		if err == io.EOF {
			fmt.Printf("[Jobs] Stream completed (session: %s)\n", sessionID)
			if !summarised {
				runtime.EventsEmit(b.wailsCtx, errorEvent, noSummaryMessage)
			}
			return
		}
		if err != nil {
			fmt.Printf("[Jobs] Stream error: %v\n", err)
			runtime.EventsEmit(b.wailsCtx, errorEvent, err.Error())
			return
		}

		// Handle update based on type (oneof)
		switch u := update.Update.(type) {
		case *scoutv1.JobActionUpdate_JobStatus:
			runtime.EventsEmit(b.wailsCtx, statusEvent, jobStatusFromProto(u.JobStatus))

		case *scoutv1.JobActionUpdate_Summary:
			summarised = true
			// Reuse jobSummaryFromProto from nodes.go
			runtime.EventsEmit(b.wailsCtx, summaryEvent, jobSummaryFromProto(u.Summary))
		}
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// Proto Converters
// ─────────────────────────────────────────────────────────────────────────────

func jobStatusFromProto(p *scoutv1.JobStatusUpdate) JobStatusUpdate {
	status := JobStatusUpdate{
		SourceJobName:  p.SourceJobName,
		CreatedJobName: p.CreatedJobName,
		CreatedJobUid:  p.CreatedJobUid,
	}

	// Convert status enum
	switch p.Status {
	case scoutv1.JobStatusUpdate_PENDING:
		status.Status = "PENDING"
	case scoutv1.JobStatusUpdate_IN_PROGRESS:
		status.Status = "IN_PROGRESS"
	case scoutv1.JobStatusUpdate_SUCCESS:
		status.Status = "SUCCESS"
	case scoutv1.JobStatusUpdate_FAILED:
		status.Status = "FAILED"
		status.ErrorMessage = p.ErrorMessage
	}

	if p.Timestamp != nil {
		status.Timestamp = p.Timestamp.AsTime()
	}

	return status
}
