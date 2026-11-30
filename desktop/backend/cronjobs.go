// cronjobs.go - CronJob action handlers for Wails frontend
//
// Provides Wails bindings for CronJob operations (Trigger, Suspend, Resume).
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

// CronJobActionRequest from frontend
type CronJobActionRequest struct {
	SessionID      string          `json:"sessionId"` // Unique session ID for event routing and cancel
	ClusterID      string          `json:"clusterId"`
	Namespace      string          `json:"namespace"`
	Action         string          `json:"action"` // TRIGGER, SUSPEND, RESUME
	Names          []string        `json:"names"`
	TriggerOptions *TriggerOptions `json:"triggerOptions,omitempty"`
}

// TriggerOptions for TRIGGER action
type TriggerOptions struct {
	JobNamePrefix string            `json:"jobNamePrefix,omitempty"`
	Annotations   map[string]string `json:"annotations,omitempty"`
}

// CronJobStatusUpdate sent to frontend via events
type CronJobStatusUpdate struct {
	CronJobName    string    `json:"cronjobName"`
	Status         string    `json:"status"` // PENDING, IN_PROGRESS, SUCCESS, FAILED
	CreatedJobName string    `json:"createdJobName,omitempty"`
	CreatedJobUid  string    `json:"createdJobUid,omitempty"`
	ErrorMessage   string    `json:"errorMessage,omitempty"`
	Timestamp      time.Time `json:"timestamp,omitempty"`
}

// ─────────────────────────────────────────────────────────────────────────────
// CronJob Action State
// ─────────────────────────────────────────────────────────────────────────────

// cronJobActions are the running CronJob actions by session (file_transfers.go's
// table: a cancel that overtakes its Execute is honoured).
var cronJobActions = newTransferTable()

// ─────────────────────────────────────────────────────────────────────────────
// Public Methods (Wails bindings)
// ─────────────────────────────────────────────────────────────────────────────

// ExecuteCronJobAction starts a CronJob action and streams updates via session-specific events.
// Events emitted (with sessionId suffix):
//   - "cronjob-action-status:{sessionId}": CronJobStatusUpdate for each CronJob progress
//   - "cronjob-action-summary:{sessionId}": JobSummary when action completes
//   - "cronjob-action-error:{sessionId}": error message on failure
//
// Calls run in parallel (one per namespace of a selection); the session keeps
// their events and their cancels apart.
func (b *ScoutBackend) ExecuteCronJobAction(req CronJobActionRequest) error {
	fmt.Printf("[CronJobs] ExecuteCronJobAction: %s on %v in namespace %s (session: %s)\n",
		req.Action, req.Names, req.Namespace, req.SessionID)

	if req.SessionID == "" {
		return fmt.Errorf("sessionId is required")
	}

	// Convert request to proto
	protoReq := &scoutv1.CronJobActionRequest{
		ClusterId: req.ClusterID,
		Namespace: req.Namespace,
	}

	// Set action type
	switch req.Action {
	case "TRIGGER":
		protoReq.Action = scoutv1.CronJobActionRequest_TRIGGER
	case "SUSPEND":
		protoReq.Action = scoutv1.CronJobActionRequest_SUSPEND
	case "RESUME":
		protoReq.Action = scoutv1.CronJobActionRequest_RESUME
	default:
		return fmt.Errorf("unknown action: %s", req.Action)
	}

	// Set target selector (names)
	if len(req.Names) > 0 {
		protoReq.TargetSelector = &scoutv1.CronJobActionRequest_Names{
			Names: &scoutv1.ResourceNameList{Names: req.Names},
		}
	} else {
		return fmt.Errorf("no CronJob names specified")
	}

	// Set trigger options if present
	if req.TriggerOptions != nil {
		protoReq.TriggerOptions = &scoutv1.TriggerOptions{
			JobNamePrefix: req.TriggerOptions.JobNamePrefix,
			Annotations:   req.TriggerOptions.Annotations,
		}
	}

	// Context of this action, cancelled by CancelCronJobAction (even one that
	// arrived first) and released when its stream ends
	ctx, end, ok := cronJobActions.start(b.serverCtx, req.SessionID)
	if !ok {
		return fmt.Errorf("cronjob action session %s is already running", req.SessionID)
	}
	if ctx.Err() != nil {
		end()
		return nil // cancelled before it started: nothing to run or report
	}

	// Start streaming in goroutine
	go func() {
		defer end()
		b.streamCronJobAction(ctx, req.SessionID, protoReq)
	}()

	return nil
}

// CancelCronJobAction cancels the CronJob action of one session
func (b *ScoutBackend) CancelCronJobAction(sessionID string) {
	fmt.Printf("[CronJobs] CancelCronJobAction called for session: %s\n", sessionID)
	cronJobActions.cancel(sessionID)
}

// ─────────────────────────────────────────────────────────────────────────────
// Internal Methods
// ─────────────────────────────────────────────────────────────────────────────

// streamCronJobAction handles the gRPC stream and emits events to frontend
func (b *ScoutBackend) streamCronJobAction(ctx context.Context, sessionID string, req *scoutv1.CronJobActionRequest) {
	statusEvent := "cronjob-action-status:" + sessionID
	summaryEvent := "cronjob-action-summary:" + sessionID
	errorEvent := "cronjob-action-error:" + sessionID

	stream, err := b.actionClient.ExecuteCronJobAction(ctx, req)
	if err != nil {
		fmt.Printf("[CronJobs] ExecuteCronJobAction error: %v\n", err)
		runtime.EventsEmit(b.wailsCtx, errorEvent, err.Error())
		return
	}

	summarised := false // without a summary the EOF is an error event (noSummaryMessage)
	for {
		update, err := stream.Recv()
		if err == io.EOF {
			fmt.Printf("[CronJobs] Stream completed (session: %s)\n", sessionID)
			if !summarised {
				runtime.EventsEmit(b.wailsCtx, errorEvent, noSummaryMessage)
			}
			return
		}
		if err != nil {
			fmt.Printf("[CronJobs] Stream error: %v\n", err)
			runtime.EventsEmit(b.wailsCtx, errorEvent, err.Error())
			return
		}

		// Handle update based on type (oneof)
		switch u := update.Update.(type) {
		case *scoutv1.CronJobActionUpdate_CronjobStatus:
			runtime.EventsEmit(b.wailsCtx, statusEvent, cronJobStatusFromProto(u.CronjobStatus))

		case *scoutv1.CronJobActionUpdate_Summary:
			summarised = true
			// Reuse jobSummaryFromProto from nodes.go
			runtime.EventsEmit(b.wailsCtx, summaryEvent, jobSummaryFromProto(u.Summary))
		}
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// Proto Converters
// ─────────────────────────────────────────────────────────────────────────────

func cronJobStatusFromProto(p *scoutv1.CronJobStatusUpdate) CronJobStatusUpdate {
	status := CronJobStatusUpdate{
		CronJobName:    p.CronjobName,
		CreatedJobName: p.CreatedJobName,
		CreatedJobUid:  p.CreatedJobUid,
	}

	// Convert status enum
	switch p.Status {
	case scoutv1.CronJobStatusUpdate_PENDING:
		status.Status = "PENDING"
	case scoutv1.CronJobStatusUpdate_IN_PROGRESS:
		status.Status = "IN_PROGRESS"
	case scoutv1.CronJobStatusUpdate_SUCCESS:
		status.Status = "SUCCESS"
	case scoutv1.CronJobStatusUpdate_FAILED:
		status.Status = "FAILED"
		status.ErrorMessage = p.ErrorMessage
	}

	if p.Timestamp != nil {
		status.Timestamp = p.Timestamp.AsTime()
	}

	return status
}
