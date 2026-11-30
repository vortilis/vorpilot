// workloads.go - Workload action handlers for Wails frontend
//
// Provides Wails bindings for Workload operations (Scale, Restart, SetImage,
// SetEnv, Suspend, Resume).
// Uses session-specific Wails events for streaming updates to frontend.
// This allows multiple parallel operations without event collision.
package backend

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// ─────────────────────────────────────────────────────────────────────────────
// Request/Response Types (match TypeScript interfaces)
// ─────────────────────────────────────────────────────────────────────────────

// WorkloadActionRequest from frontend
type WorkloadActionRequest struct {
	SessionID      string          `json:"sessionId"` // Unique session ID for event routing
	ClusterID      string          `json:"clusterId"`
	Namespace      string          `json:"namespace"`
	WorkloadType   string          `json:"workloadType"` // DEPLOYMENT, STATEFULSET, DAEMONSET, REPLICASET
	Action         string          `json:"action"`       // SCALE, RESTART, SET_IMAGE, SET_ENV, SUSPEND, RESUME
	Names          []string        `json:"names"`
	ScaleParams    *ScaleParams    `json:"scaleParams,omitempty"`
	SetImageParams *SetImageParams `json:"setImageParams,omitempty"`
	SetEnvParams   *SetEnvParams   `json:"setEnvParams,omitempty"`
	SuspendParams  *SuspendParams  `json:"suspendParams,omitempty"`
	ResumeParams   *ResumeParams   `json:"resumeParams,omitempty"`
}

// ScaleParams for SCALE action
type ScaleParams struct {
	Replicas int32 `json:"replicas"`
}

// SuspendParams for SUSPEND action (optional)
type SuspendParams struct {
	// RequireRecord fails a workload whose count cannot be recorded instead of
	// scaling it to 0 unrecorded (namespace Suspend)
	RequireRecord bool `json:"requireRecord,omitempty"`
}

// ResumeParams for RESUME action (optional)
type ResumeParams struct {
	// DefaultReplicas for a workload at 0 with nothing recorded; nil leaves it
	DefaultReplicas *int32 `json:"defaultReplicas,omitempty"`
}

// SetImageParams for SET_IMAGE action
type SetImageParams struct {
	ContainerName string `json:"containerName"`
	Image         string `json:"image"`
}

// SetEnvParams for SET_ENV action
type SetEnvParams struct {
	ContainerName string   `json:"containerName"`
	EnvVars       []EnvVar `json:"envVars"`
	RemoveVars    []string `json:"removeVars"`
}

// EnvVar represents an environment variable
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// WorkloadStatusUpdate sent to frontend via session-specific events
type WorkloadStatusUpdate struct {
	WorkloadName    string    `json:"workloadName"`
	Status          string    `json:"status"` // PENDING, IN_PROGRESS, SUCCESS, FAILED
	CurrentReplicas int32     `json:"currentReplicas,omitempty"`
	TargetReplicas  int32     `json:"targetReplicas,omitempty"`
	ErrorMessage    string    `json:"errorMessage,omitempty"`
	Timestamp       time.Time `json:"timestamp,omitempty"`
	// Note and Change come with a SUCCESS: a remark for the row ("already at
	// 0"…) and what it changed — APPLIED, NONE or UNRECORDED
	Note   string `json:"note,omitempty"`
	Change string `json:"change,omitempty"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Workload Action State
// ─────────────────────────────────────────────────────────────────────────────

// workloadActions are the running workload actions by session (file_transfers.go's
// table: a cancel that overtakes its Execute is honoured).
var workloadActions = newTransferTable()

// ─────────────────────────────────────────────────────────────────────────────
// Public Methods (Wails bindings)
// ─────────────────────────────────────────────────────────────────────────────

// ExecuteWorkloadAction starts a Workload action and streams updates via session-specific events.
// Events emitted (with sessionId suffix):
//   - "workload-action-status:{sessionId}": WorkloadStatusUpdate for each workload progress
//   - "workload-action-summary:{sessionId}": JobSummary when action completes
//   - "workload-action-error:{sessionId}": error message on failure
//
// SessionID allows multiple parallel operations without event collision.
func (b *ScoutBackend) ExecuteWorkloadAction(req WorkloadActionRequest) error {
	fmt.Printf("[Workloads] ExecuteWorkloadAction: %s on %v in namespace %s (session: %s)\n",
		req.Action, req.Names, req.Namespace, req.SessionID)

	if req.SessionID == "" {
		return fmt.Errorf("sessionId is required")
	}

	// Context of this action, cancelled by CancelWorkloadAction (even one that
	// arrived first) and released when it ends
	ctx, end, ok := workloadActions.start(b.serverCtx, req.SessionID)
	defer end()
	if !ok {
		return fmt.Errorf("workload action session %s is already running", req.SessionID)
	}
	if ctx.Err() != nil {
		return nil // cancelled before it started: nothing to run or report
	}

	// Convert request to proto
	protoReq, err := b.buildWorkloadProtoRequest(req)
	if err != nil {
		return err
	}

	// Start streaming (blocking - runs in Wails goroutine pool)
	b.streamWorkloadAction(ctx, req.SessionID, protoReq)

	return nil
}

// CancelWorkloadAction cancels a specific workload action by sessionId
func (b *ScoutBackend) CancelWorkloadAction(sessionID string) {
	fmt.Printf("[Workloads] CancelWorkloadAction called for session: %s\n", sessionID)
	workloadActions.cancel(sessionID)
}

// ─────────────────────────────────────────────────────────────────────────────
// Internal Methods
// ─────────────────────────────────────────────────────────────────────────────

// workloadTypes and workloadActionTypes are the frontend's names of the proto values.
var (
	workloadTypes = map[string]scoutv1.WorkloadType{
		"DEPLOYMENT":  scoutv1.WorkloadType_DEPLOYMENT,
		"STATEFULSET": scoutv1.WorkloadType_STATEFULSET,
		"DAEMONSET":   scoutv1.WorkloadType_DAEMONSET,
		"REPLICASET":  scoutv1.WorkloadType_REPLICASET,
	}
	workloadActionTypes = map[string]scoutv1.WorkloadActionType{
		"SCALE":     scoutv1.WorkloadActionType_SCALE,
		"RESTART":   scoutv1.WorkloadActionType_RESTART,
		"SET_IMAGE": scoutv1.WorkloadActionType_SET_IMAGE,
		"SET_ENV":   scoutv1.WorkloadActionType_SET_ENV,
		"SUSPEND":   scoutv1.WorkloadActionType_SUSPEND,
		"RESUME":    scoutv1.WorkloadActionType_RESUME,
	}
)

// buildWorkloadProtoRequest converts WorkloadActionRequest to proto
func (b *ScoutBackend) buildWorkloadProtoRequest(req WorkloadActionRequest) (*scoutv1.WorkloadActionRequest, error) {
	workloadType, ok := workloadTypes[req.WorkloadType]
	if !ok {
		return nil, fmt.Errorf("unknown workload type: %s", req.WorkloadType)
	}
	action, ok := workloadActionTypes[req.Action]
	if !ok {
		return nil, fmt.Errorf("unknown action: %s", req.Action)
	}
	if len(req.Names) == 0 {
		return nil, fmt.Errorf("no workload names specified")
	}
	protoReq := &scoutv1.WorkloadActionRequest{
		ClusterId:      req.ClusterID,
		Namespace:      req.Namespace,
		WorkloadType:   workloadType,
		Action:         action,
		TargetSelector: &scoutv1.WorkloadActionRequest_Names{Names: &scoutv1.ResourceNameList{Names: req.Names}},
	}
	setWorkloadParams(protoReq, req)
	return protoReq, nil
}

// setWorkloadParams sets the request's action parameters, if it has any
// (RESTART has none, SUSPEND and RESUME may have none: valid).
func setWorkloadParams(protoReq *scoutv1.WorkloadActionRequest, req WorkloadActionRequest) {
	if req.ScaleParams != nil {
		protoReq.Params = &scoutv1.WorkloadActionRequest_Scale{
			Scale: &scoutv1.ScaleParams{
				Replicas: req.ScaleParams.Replicas,
			},
		}
	} else if req.SetImageParams != nil {
		protoReq.Params = &scoutv1.WorkloadActionRequest_Image{
			Image: &scoutv1.SetImageParams{
				ContainerName: req.SetImageParams.ContainerName,
				Image:         req.SetImageParams.Image,
			},
		}
	} else if req.SetEnvParams != nil {
		envVars := make([]*scoutv1.EnvVar, len(req.SetEnvParams.EnvVars))
		for i, ev := range req.SetEnvParams.EnvVars {
			envVars[i] = &scoutv1.EnvVar{
				Name:  ev.Name,
				Value: ev.Value,
			}
		}
		protoReq.Params = &scoutv1.WorkloadActionRequest_Env{
			Env: &scoutv1.SetEnvParams{
				ContainerName: req.SetEnvParams.ContainerName,
				EnvVars:       envVars,
				RemoveVars:    req.SetEnvParams.RemoveVars,
			},
		}
	} else if req.SuspendParams != nil {
		protoReq.Params = &scoutv1.WorkloadActionRequest_Suspend{
			Suspend: &scoutv1.SuspendParams{RequireRecord: req.SuspendParams.RequireRecord},
		}
	} else if req.ResumeParams != nil {
		protoReq.Params = &scoutv1.WorkloadActionRequest_Resume{
			Resume: &scoutv1.ResumeParams{DefaultReplicas: req.ResumeParams.DefaultReplicas},
		}
	}
}

// streamWorkloadAction handles the gRPC stream and emits session-specific events
func (b *ScoutBackend) streamWorkloadAction(ctx context.Context, sessionID string, req *scoutv1.WorkloadActionRequest) {
	statusEvent := fmt.Sprintf("workload-action-status:%s", sessionID)
	summaryEvent := fmt.Sprintf("workload-action-summary:%s", sessionID)
	errorEvent := fmt.Sprintf("workload-action-error:%s", sessionID)

	stream, err := b.actionClient.ExecuteWorkloadAction(ctx, req)
	if err != nil {
		fmt.Printf("[Workloads] ExecuteWorkloadAction error: %v\n", err)
		runtime.EventsEmit(b.wailsCtx, errorEvent, err.Error())
		return
	}

	summarised := false // without a summary the EOF is an error event (noSummaryMessage)
	for {
		update, err := stream.Recv()
		if err == io.EOF {
			fmt.Printf("[Workloads] Stream completed (session: %s)\n", sessionID)
			if !summarised {
				runtime.EventsEmit(b.wailsCtx, errorEvent, noSummaryMessage)
			}
			return
		}
		if err != nil {
			fmt.Printf("[Workloads] Stream error: %v\n", err)
			runtime.EventsEmit(b.wailsCtx, errorEvent, err.Error())
			return
		}

		// Handle update based on type (oneof)
		switch u := update.Update.(type) {
		case *scoutv1.WorkloadActionUpdate_WorkloadStatus:
			status := workloadStatusFromProto(u.WorkloadStatus)
			runtime.EventsEmit(b.wailsCtx, statusEvent, status)

		case *scoutv1.WorkloadActionUpdate_Summary:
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

func workloadStatusFromProto(p *scoutv1.WorkloadStatusUpdate) WorkloadStatusUpdate {
	status := WorkloadStatusUpdate{
		WorkloadName:    p.WorkloadName,
		CurrentReplicas: p.CurrentReplicas,
		TargetReplicas:  p.TargetReplicas,
	}

	// Convert status enum
	switch p.Status {
	case scoutv1.WorkloadStatusUpdate_PENDING:
		status.Status = "PENDING"
	case scoutv1.WorkloadStatusUpdate_IN_PROGRESS:
		status.Status = "IN_PROGRESS"
	case scoutv1.WorkloadStatusUpdate_SUCCESS:
		status.Status = "SUCCESS"
		status.Note = p.Note
		status.Change = strings.TrimPrefix(p.Change.String(), "CHANGE_")
	case scoutv1.WorkloadStatusUpdate_FAILED:
		status.Status = "FAILED"
		status.ErrorMessage = p.ErrorMessage
	}

	if p.Timestamp != nil {
		status.Timestamp = p.Timestamp.AsTime()
	}

	return status
}
