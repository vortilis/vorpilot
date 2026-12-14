// session.go - Exec session methods for container exec via Scout Session API
//
// Provides Wails bindings for exec sessions:
// - CreateExecSession: Create interactive shell in container
// - WatchExecOutput: Stream stdout/stderr via Wails events
// - SendExecInput: Send keystrokes, resize, signals
// - CloseExecSession: Cleanup session
//
// CRITICAL: Uses []int for byte arrays (not []byte) for Wails JSON serialization.
// Go's []byte serializes to base64 string, breaking binary terminal data.
// Pattern from local-shell: pty.go

package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// === Request/Response types for Wails bindings ===

// ExecSessionRequest from frontend
type ExecSessionRequest struct {
	ClusterID   string   `json:"clusterId"`
	Namespace   string   `json:"namespace"`
	PodName     string   `json:"podName"`
	Container   string   `json:"container,omitempty"`
	Command     []string `json:"command"`
	TTY         bool     `json:"tty"`
	InitialRows uint32   `json:"initialRows"`
	InitialCols uint32   `json:"initialCols"`
}

// ExecSessionResponse to frontend
type ExecSessionResponse struct {
	SessionID string `json:"sessionId"`
	Status    string `json:"status"`
	Message   string `json:"message,omitempty"`
}

// ExecOutput to frontend
// CRITICAL: Use []int, NOT []byte for stdout/stderr!
// Go's []byte serializes to base64 in JSON, breaking binary data.
// Same as the local shell's output (ShellManager.readOutput in pty.go).
type ExecOutput struct {
	Stdout    []int           `json:"stdout,omitempty"` // []int for JSON compatibility
	Stderr    []int           `json:"stderr,omitempty"` // []int for JSON compatibility
	Exit      *ExitEvent      `json:"exit,omitempty"`
	Error     *ExecErrorEvent `json:"error,omitempty"`
	State     *SessionState   `json:"state,omitempty"`
	Timestamp string          `json:"timestamp,omitempty"`
}

// ExitEvent details
type ExitEvent struct {
	ExitCode int32  `json:"exitCode"`
	Signal   string `json:"signal,omitempty"`
	Reason   string `json:"reason"`
	Message  string `json:"message,omitempty"`
}

// ExecErrorEvent details
type ExecErrorEvent struct {
	ErrorCode   string `json:"errorCode"`
	Message     string `json:"message"`
	Recoverable bool   `json:"recoverable"`
}

// SessionState change event
type SessionState struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

// SendExecInputRequest from frontend
// CRITICAL: Use []int, NOT []byte for Data!
// Go's []byte expects base64 string in JSON, but JS sends number array.
// TODO: Consider migrating to base64 encoding (like FileChunk.DataBase64)
// to reduce WebKit GC pressure for large payloads.
type SendExecInputRequest struct {
	SessionID string `json:"sessionId"`
	Data      []int  `json:"data,omitempty"` // []int for JSON compatibility!
	Rows      uint32 `json:"rows,omitempty"`
	Cols      uint32 `json:"cols,omitempty"`
	Signal    string `json:"signal,omitempty"`
	// CloseStdin ends the command's input (sessions without a TTY).
	CloseStdin bool `json:"closeStdin,omitempty"`
}

// SendExecInputResponse to frontend
type SendExecInputResponse struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

// CloseExecSessionResponse to frontend
type CloseExecSessionResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message,omitempty"`
}

// === Wails-exposed methods ===

// CreateExecSession creates new exec session in container
func (b *ScoutBackend) CreateExecSession(req ExecSessionRequest) ExecSessionResponse {
	ctx, cancel := context.WithTimeout(b.serverCtx, 30*time.Second)
	defer cancel()

	var initialSize *scoutv1.TerminalSize
	if req.InitialRows > 0 && req.InitialCols > 0 {
		initialSize = &scoutv1.TerminalSize{
			Rows: req.InitialRows,
			Cols: req.InitialCols,
		}
	}

	resp, err := b.sessionClient.CreateExecSession(ctx, &scoutv1.ExecSessionRequest{
		ClusterName: req.ClusterID,
		Namespace:   req.Namespace,
		PodName:     req.PodName,
		Container:   req.Container,
		Command:     req.Command,
		Tty:         req.TTY,
		InitialSize: initialSize,
	})
	if err != nil {
		return ExecSessionResponse{
			Status:  "ERROR",
			Message: err.Error(),
		}
	}

	return ExecSessionResponse{
		SessionID: resp.SessionId,
		Status:    resp.Status,
		Message:   resp.Message,
	}
}

// WatchExecOutput starts streaming exec output via Wails events
// Emits events: scout:exec:output, scout:exec:error
//
// Exec routes through b.subs (the unified subscription
// registry), not a legacy watchers map. Wire signature is
// unchanged (sessionId remains the request param) — we register under
// `"exec:" + sessionId` as the subId. The clientSessionID is synthesized
// because exec predates the subId pattern and does not participate in
// Layer-2 supersession (the sessionId is already unique per-call from
// CreateExecSession). Heartbeat / reaper coverage still applies.
func (b *ScoutBackend) WatchExecOutput(sessionId string) error {
	subID := "exec:" + sessionId

	ctx, cancel := context.WithCancel(b.serverCtx)
	done := make(chan struct{})
	if err := b.subs.Register(subID, "exec-internal", "exec", cancel, done); err != nil {
		cancel()
		close(done)
		return fmt.Errorf("WatchExecOutput: registry register failed: %w", err)
	}

	go func() {
		defer close(done)
		defer b.subs.RemoveOnExit(subID)
		defer cancel()

		stream, err := b.sessionClient.WatchExecOutput(ctx, &scoutv1.WatchOutputRequest{
			SessionId: sessionId,
		})
		if err != nil {
			runtime.EventsEmit(b.wailsCtx, "scout:exec:error", map[string]string{
				"sessionId": sessionId,
				"error":     err.Error(),
			})
			return
		}

		sawTerminal := false
		for {
			output, err := stream.Recv()
			if err != nil {
				if ctx.Err() == nil && execStreamEndIsError(err, sawTerminal) {
					runtime.EventsEmit(b.wailsCtx, "scout:exec:error", map[string]string{
						"sessionId": sessionId,
						"error":     err.Error(),
					})
				}
				return
			}
			if isTerminalExecOutput(output) {
				sawTerminal = true
			}

			// Build output event
			evt := ExecOutput{}
			if output.Timestamp != nil {
				evt.Timestamp = output.Timestamp.AsTime().Format(time.RFC3339Nano)
			}

			switch o := output.Output.(type) {
			case *scoutv1.ExecOutput_Stdout:
				// CRITICAL: Convert []byte to []int for Wails JSON serialization
				evt.Stdout = bytesToInts(o.Stdout)
			case *scoutv1.ExecOutput_Stderr:
				evt.Stderr = bytesToInts(o.Stderr)
			case *scoutv1.ExecOutput_Exit:
				evt.Exit = &ExitEvent{
					ExitCode: o.Exit.ExitCode,
					Signal:   o.Exit.Signal,
					Reason:   mapExitReason(o.Exit.Reason),
					Message:  o.Exit.Message,
				}
			case *scoutv1.ExecOutput_Error:
				evt.Error = &ExecErrorEvent{
					ErrorCode:   mapExecErrorCode(o.Error.ErrorCode),
					Message:     o.Error.Message,
					Recoverable: o.Error.Recoverable,
				}
			case *scoutv1.ExecOutput_State:
				evt.State = &SessionState{
					Status:  mapSessionStatus(o.State.Status),
					Message: o.State.Message,
				}
			}

			runtime.EventsEmit(b.wailsCtx, "scout:exec:output", map[string]interface{}{
				"sessionId": sessionId,
				"output":    evt,
			})
		}
	}()

	return nil
}

// execStreamEndIsError reports whether the end of an exec output stream is a
// failure the UI must see. Scout ends the stream right after its terminal
// ExitEvent or ErrorEvent, so io.EOF after one is the normal end:
// emitting it as scout:exec:error turned a clean shell exit into an "EOF"
// error. EOF without a terminal event is still an unexpected end.
func execStreamEndIsError(err error, sawTerminal bool) bool {
	return !sawTerminal || !errors.Is(err, io.EOF)
}

// isTerminalExecOutput reports Scout's last event of an exec output stream:
// the ExitEvent or the ErrorEvent.
func isTerminalExecOutput(output *scoutv1.ExecOutput) bool {
	return output.GetExit() != nil || output.GetError() != nil
}

// StopWatchExecOutput stops watching exec output.
// It delegates to the unified subscription registry — see WatchExecOutput
// comment for the subId convention.
func (b *ScoutBackend) StopWatchExecOutput(sessionId string) {
	b.subs.CancelBySubID("exec:" + sessionId)
}

// SendExecInput sends input to exec session
func (b *ScoutBackend) SendExecInput(req SendExecInputRequest) SendExecInputResponse {
	ctx, cancel := context.WithTimeout(b.serverCtx, 5*time.Second)
	defer cancel()

	protoReq := &scoutv1.SendInputRequest{
		SessionId: req.SessionID,
	}

	// Determine input type (oneof)
	if len(req.Data) > 0 {
		// Convert []int back to []byte for proto
		protoReq.Input = &scoutv1.SendInputRequest_Data{Data: intsToBytes(req.Data)}
	} else if req.Rows > 0 && req.Cols > 0 {
		protoReq.Input = &scoutv1.SendInputRequest_Resize{
			Resize: &scoutv1.TerminalSize{
				Rows: req.Rows,
				Cols: req.Cols,
			},
		}
	} else if req.Signal != "" {
		var sig scoutv1.ControlSignal_Signal
		switch req.Signal {
		case "SIGINT":
			sig = scoutv1.ControlSignal_SIGINT
		case "SIGTERM":
			sig = scoutv1.ControlSignal_SIGTERM
		case "SIGKILL":
			sig = scoutv1.ControlSignal_SIGKILL
		default:
			return SendExecInputResponse{
				Success: false,
				Error:   "unknown signal: " + req.Signal,
			}
		}
		protoReq.Input = &scoutv1.SendInputRequest_Signal{
			Signal: &scoutv1.ControlSignal{Signal: sig},
		}
	} else if req.CloseStdin {
		protoReq.Input = &scoutv1.SendInputRequest_CloseStdin{CloseStdin: &scoutv1.CloseStdin{}}
	} else {
		return SendExecInputResponse{
			Success: false,
			Error:   "no input provided",
		}
	}

	resp, err := b.sessionClient.SendExecInput(ctx, protoReq)
	if err != nil {
		return SendExecInputResponse{
			Success: false,
			Error:   err.Error(),
		}
	}

	return SendExecInputResponse{
		Success: resp.Success,
		Error:   resp.Error,
	}
}

// CloseExecSession closes exec session
func (b *ScoutBackend) CloseExecSession(sessionId string) CloseExecSessionResponse {
	// Scout unregisters the session when its output watch is cancelled. Close
	// the session first, then stop the watch even if Close fails or times out.
	defer b.StopWatchExecOutput(sessionId)

	ctx, cancel := context.WithTimeout(b.serverCtx, 5*time.Second)
	defer cancel()

	resp, err := b.sessionClient.CloseExecSession(ctx, &scoutv1.CloseExecSessionRequest{
		SessionId: sessionId,
	})
	if err != nil {
		return CloseExecSessionResponse{
			Success: false,
			Message: err.Error(),
		}
	}

	return CloseExecSessionResponse{
		Success: resp.Success,
		Message: resp.Message,
	}
}

// === Helper functions ===

// bytesToInts converts []byte to []int for Wails JSON serialization.
// Go's []byte serializes as base64 string, []int as number array.
// This is CRITICAL for binary terminal output to work correctly.
// Same as the local shell's output (ShellManager.readOutput in pty.go).
func bytesToInts(b []byte) []int {
	result := make([]int, len(b))
	for i, v := range b {
		result[i] = int(v)
	}
	return result
}

// intsToBytes converts []int to []byte for proto.
// Inverse of bytesToInts.
func intsToBytes(ints []int) []byte {
	result := make([]byte, len(ints))
	for i, v := range ints {
		result[i] = byte(v)
	}
	return result
}

func mapExitReason(reason scoutv1.ExitReason) string {
	switch reason {
	case scoutv1.ExitReason_EXIT_REASON_NORMAL:
		return "NORMAL"
	case scoutv1.ExitReason_EXIT_REASON_SIGNAL:
		return "SIGNAL"
	case scoutv1.ExitReason_EXIT_REASON_OOM:
		return "OOM"
	case scoutv1.ExitReason_EXIT_REASON_CONTAINER_CRASHED:
		return "CONTAINER_CRASHED"
	case scoutv1.ExitReason_EXIT_REASON_POD_DELETED:
		return "POD_DELETED"
	case scoutv1.ExitReason_EXIT_REASON_CONNECTION_LOST:
		return "CONNECTION_LOST"
	case scoutv1.ExitReason_EXIT_REASON_SESSION_CLOSED:
		return "SESSION_CLOSED"
	default:
		return "NORMAL"
	}
}

func mapExecErrorCode(code scoutv1.ErrorCode) string {
	switch code {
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
	case scoutv1.ErrorCode_ERROR_CODE_API_ERROR:
		return "API_ERROR"
	default:
		return "API_ERROR"
	}
}

func mapSessionStatus(status scoutv1.SessionStatus) string {
	switch status {
	case scoutv1.SessionStatus_SESSION_STATUS_STARTING:
		return "STARTING"
	case scoutv1.SessionStatus_SESSION_STATUS_RUNNING:
		return "RUNNING"
	case scoutv1.SessionStatus_SESSION_STATUS_TERMINATED:
		return "TERMINATED"
	case scoutv1.SessionStatus_SESSION_STATUS_LOST:
		return "LOST"
	default:
		return "RUNNING"
	}
}
