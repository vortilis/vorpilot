// Package service - SessionService Exec handlers
//
// Exec handlers for interactive shell sessions in Kubernetes pods.
//
// Methods:
// - CreateExecSession: creates an exec session (unary)
// - SendExecInput: sends input/resize/signal (unary - "dumb pipe")
// - WatchExecOutput: receives output (server-streaming)
// - CloseExecSession: closes the session (unary)
//
// A session is its owner's alone: to any other caller of SendExecInput,
// WatchExecOutput and CloseExecSession it is an unknown one. The first two also
// re-check the visibility of the session's cluster for the owner
// (execSessionAccess; a refusal closes the session, bounded). The session
// records its creator's identity (the visibility closure of
// SessionManager.CloseExecSessionsWhere decides by it), CreateExecSession
// re-checks visibility after registration, and WatchExecOutput is scoped to
// the session's cluster in the StreamGate. The end of WatchExecOutput's stream
// (client disconnect or StreamGate closure) closes the session, bounded by the
// credential session close timeout (WithdrawExec).
package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/remotecommand"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/core/session"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// initialTerminalSize is the size the session's TTY starts with: the
// terminal size queue sends it before any resize (it used to be copied into
// fields the session never read, leaving the TTY 0x0). nil when the request
// names none or a zero dimension: the container keeps its default until the
// first resize.
func initialTerminalSize(size *pbv1.TerminalSize) *remotecommand.TerminalSize {
	if size == nil || size.Rows == 0 || size.Cols == 0 {
		return nil
	}
	return &remotecommand.TerminalSize{Width: terminalDimension(size.Cols), Height: terminalDimension(size.Rows)}
}

// terminalDimension is a terminal's rows or columns as the TTY takes them:
// capped at the uint16 maximum rather than wrapped (65536 would become 0).
func terminalDimension(v uint32) uint16 {
	if v > math.MaxUint16 {
		return math.MaxUint16
	}
	return uint16(v)
}

// CreateExecSession creates a new exec session in a pod's container.
//
// Flow:
//  1. Get the K8s clientset for the cluster
//  2. Get the rest.Config for the cluster
//  3. Build ExecConfig
//  4. Create the ExecSession via session.NewExecSession
//  5. Start session
//  6. Register session in SessionManager
//  7. Return session_id
//
// Error codes:
//   - InvalidArgument: missing required fields
//   - NotFound: cluster not found
//   - Internal: failed to create/start session
func (s *SessionService) CreateExecSession(ctx context.Context, req *pbv1.ExecSessionRequest) (*pbv1.ExecSessionResponse, error) {
	// 1. Validate request
	if req.ClusterName == "" {
		return nil, status.Error(codes.InvalidArgument, "cluster_name is required")
	}
	if req.Namespace == "" {
		return nil, status.Error(codes.InvalidArgument, "namespace is required")
	}
	if req.PodName == "" {
		return nil, status.Error(codes.InvalidArgument, "pod_name is required")
	}
	if len(req.Command) == 0 {
		return nil, status.Error(codes.InvalidArgument, "command is required")
	}
	var admissionFence *session.SessionAdmission
	if s.clusterManager.IsRemoteCluster(req.ClusterName) {
		admissionFence = s.sessionManager.BeginSessionAdmission(req.ClusterName)
	}
	defer admissionFence.Release()

	// 2. Get the K8s clientset for the cluster (as the caller)
	clientset, err := s.clusterManager.GetCallerClient(ctx, req.ClusterName)
	if err != nil {
		return nil, execClientFailure(req.ClusterName, err)
	}

	// 3. Get the rest.Config for the same cluster through the EAGER exec-auth resolver
	// (USER intent: acquireAllowed=true, browser ok, no cooldown
	// gate — a user who explicitly starts an exec session on a LikelyInteractive
	// cluster must get the browser, not ErrAcquireDisallowed). The caller
	// credential is applied inside GetExecRestConfig — do NOT apply it a
	// second time here. On an exec-credential cluster
	// the returned config is non-baked (TLS intact + injector) so the WS/SPDY exec
	// executor builds no longer rebuild from cleared TLS.
	restConfig, err := s.clusterManager.GetExecRestConfig(ctx, req.ClusterName, kubernetes.ExecIntentUser)
	if err != nil {
		return nil, status.Errorf(k8sstatus.Code(err, req.ClusterName, codes.NotFound), "failed to get rest config for cluster %s: %v", req.ClusterName, err)
	}

	// 4. Build ExecConfig
	// IMPORTANT: create a separate context for the session, NOT tied to the gRPC request context!
	// The gRPC request context ends when CreateExecSession returns,
	// but the exec session must live longer (until CloseExecSession or disconnect).
	// Use context.Background() so the session is independent of the gRPC lifecycle.
	sessionCtx := context.Background()

	cfg := &session.ExecConfig{
		ClusterName: req.ClusterName,
		Namespace:   req.Namespace,
		PodName:     req.PodName,
		Container:   req.Container, // Optional, defaults to first container
		Command:     req.Command,
		TTY:         req.Tty,
		Protocol:    req.Protocol, // KEP-4006 WebSocket support (AUTO/WEBSOCKET/SPDY)
		Clientset:   clientset,
		RestConfig:  restConfig,
		Logger:      s.logger,
		Owner:       s.callerOwner(ctx), // the visibility closure decides by it
		Context:     sessionCtx,
		InitialSize: initialTerminalSize(req.InitialSize),
		CloseGrace:  s.sessionManager.ExecCloseGrace(),
	}

	// Log protocol mode
	s.logger.TypedInfof(logpkg.LogTypeSession,
		"Creating exec session with protocol mode: %s (cluster=%s, pod=%s/%s)",
		req.Protocol.String(), req.ClusterName, req.Namespace, req.PodName)

	// 5. Create ExecSession
	// Use sessionCtx (not ctx) to create the session
	execSession, err := session.NewExecSession(sessionCtx, cfg)
	if err != nil {
		return nil, k8sstatus.Errorf(err, req.ClusterName, "failed to create exec session: %v", err)
	}

	// 6. Start session
	if err := execSession.Start(); err != nil {
		return nil, k8sstatus.Errorf(err, req.ClusterName, "failed to start exec session: %v", err)
	}

	// 7. Register session in manager
	if err := s.sessionManager.RegisterWithAdmission(execSession, admissionFence); err != nil {
		if stopErr := s.sessionManager.StopRejectedExec(execSession); stopErr != nil {
			return nil, status.Errorf(codes.Internal, "failed to register session: %v; exec cleanup: %v", err, stopErr)
		}
		if err == session.ErrCredentialRotated {
			return nil, status.Error(codes.Unavailable, "cluster credential changed; retry exec creation")
		}
		return nil, status.Errorf(codes.Internal, "failed to register session: %v", err)
	}

	// 7a. A policy change between the gated client build (step 2) and
	// the registration would leave a session the visibility closure ran too
	// early to see — re-check now that it is registered.
	if err := s.recheckExecAccess(ctx, req.ClusterName, execSession); err != nil {
		return nil, err
	}

	// 8. Return session_id
	return &pbv1.ExecSessionResponse{
		SessionId: execSession.ID(),
		Status:    "READY",
		Message:   fmt.Sprintf("Exec session created successfully in pod %s/%s", req.Namespace, req.PodName),
	}, nil
}

// SendExecInput sends input to an exec session.
//
// Scout works as a "dumb pipe" - data goes straight to the K8s stdin WITHOUT batching.
// Client-side batching is recommended (50ms) but not required.
// Special characters (Enter, Ctrl+C, Tab) are ALWAYS sent immediately.
//
// Supports 4 input types:
//   - Data: keystroke/command bytes
//   - Resize: terminal resize event
//   - Signal: control signal (Ctrl+C, SIGTERM, SIGKILL)
//   - CloseStdin: end of the command's input, the session keeps running
//     (non-TTY only)
//
// Error codes:
//   - InvalidArgument: missing session_id or input
//   - NotFound: session not found
//   - FailedPrecondition: session not active or wrong type; data after
//     CloseStdin; CloseStdin on a TTY session
//   - ResourceExhausted: data or SIGINT over the session's stdin rate limit;
//     nothing was written, the same input may be sent again after up to one
//     second
//   - Internal: failed to send input
func (s *SessionService) SendExecInput(ctx context.Context, req *pbv1.SendInputRequest) (*pbv1.SendInputResponse, error) {
	// 1. Validate request
	if req.SessionId == "" {
		return nil, status.Error(codes.InvalidArgument, "session_id is required")
	}

	// 2. Find exec session
	execSession, err := s.sessionManager.FindExec(req.SessionId)
	if err != nil {
		return nil, execSessionNotFound(req.SessionId)
	}

	// 2a. The caller must own the session and still see its cluster —
	// checked on every input, so a group change or a policy change takes
	// effect on the next keystroke even though the session already exists.
	if err := s.execSessionAccess(ctx, req.SessionId, execSession); err != nil {
		return nil, err
	}

	// 3. Check session is active
	if !execSession.IsActive() {
		return nil, status.Error(codes.FailedPrecondition, "session is not active")
	}

	// 4. Process input based on type
	if err := applyExecInput(execSession, req.Input); err != nil {
		return nil, err
	}

	return &pbv1.SendInputResponse{
		Success: true,
	}, nil
}

// applyExecInput hands one SendExecInput input to the session and returns the
// gRPC status error of a refusal.
func applyExecInput(execSession *session.ExecSession, in any) error {
	switch input := in.(type) {
	case *pbv1.SendInputRequest_Data:
		// Send data to stdin (dumb pipe - no batching)
		return sendExecData(execSession, input.Data)

	case *pbv1.SendInputRequest_CloseStdin:
		// End of the command's input; output and the exit event keep flowing.
		return closeExecStdin(execSession)

	case *pbv1.SendInputRequest_Resize:
		// Resize terminal
		if input.Resize == nil {
			return status.Error(codes.InvalidArgument, "resize data is required")
		}
		if err := execSession.Resize(terminalDimension(input.Resize.Rows), terminalDimension(input.Resize.Cols)); err != nil {
			return status.Errorf(codes.Internal, "failed to resize terminal: %v", err)
		}

	case *pbv1.SendInputRequest_Signal:
		// Send control signal
		// Note: Signals are sent by terminating the stdin stream, which K8s interprets as signal
		// For now, we just close the session
		if input.Signal != nil && input.Signal.Signal == pbv1.ControlSignal_SIGINT {
			// Send Ctrl+C as raw bytes (0x03)
			if err := execSession.SendInput([]byte{0x03}); err != nil {
				return stdinRefusal(execSession, err, "failed to send signal")
			}
		}

	default:
		return status.Error(codes.InvalidArgument, "invalid input type: must specify data, resize, signal, or close_stdin")
	}
	return nil
}

// sendExecData writes data to the command's stdin.
func sendExecData(execSession *session.ExecSession, data []byte) error {
	if err := execSession.SendInput(data); err != nil {
		return stdinRefusal(execSession, err, "failed to send input")
	}
	return nil
}

// stdinRefusal maps a refused stdin write. Input after CloseStdin and a
// command that ended meanwhile (its executor fails a write still waiting in
// the pipe) are FailedPrecondition; input over the rate limit is
// ResourceExhausted — nothing was written, a retry after the one-second window
// is safe; anything else is Internal.
func stdinRefusal(execSession *session.ExecSession, err error, what string) error {
	if errors.Is(err, session.ErrStdinClosed) {
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	if errors.Is(err, session.ErrInputRateLimited) {
		return status.Error(codes.ResourceExhausted, err.Error())
	}
	if !execSession.IsActive() {
		return status.Error(codes.FailedPrecondition, "session is not active")
	}
	return status.Errorf(codes.Internal, "%s: %v", what, err)
}

// closeExecStdin ends the command's input; a TTY session or one
// that ended meanwhile is FailedPrecondition.
func closeExecStdin(execSession *session.ExecSession) error {
	if err := execSession.CloseStdin(); err != nil {
		if errors.Is(err, session.ErrStdinCloseTTY) || !execSession.IsActive() {
			return status.Error(codes.FailedPrecondition, err.Error())
		}
		return status.Errorf(codes.Internal, "failed to close stdin: %v", err)
	}
	return nil
}

// WatchExecOutput receives output from an exec session (server-streaming).
//
// The stream sends:
//   - STDOUT events (command output)
//   - STDERR events (errors, non-TTY mode only)
//   - then exactly one of: EXIT (the process ended — its own exit code,
//     non-zero included; or Scout closed the session: SESSION_CLOSED and why)
//     or ERROR (the session failed: the stream broke, the status was lost, the
//     exec could not start)
//
// The stream closes when:
//   - The process ended (EXIT event)
//   - The session was closed (CloseExecSession, or by Scout: idle, shutdown,
//     cluster removed or changed, credentials changed; a TTY shell is first
//     asked to end within the close grace, and its output is no longer sent)
//   - A session error occurred (ERROR event)
//   - Client disconnect or the StreamGate closed the stream — the session
//     closes together with the stream, and the wait is bounded (WithdrawExec)
//
// Error codes:
//   - InvalidArgument: missing session_id
//   - NotFound: session not found
//   - FailedPrecondition: wrong session type
func (s *SessionService) WatchExecOutput(req *pbv1.WatchOutputRequest, stream pbv1.SessionService_WatchExecOutputServer) error {
	ctx := stream.Context()

	// 1. Validate request
	if req.SessionId == "" {
		return status.Error(codes.InvalidArgument, "session_id is required")
	}

	// 2. Find exec session
	execSession, err := s.sessionManager.FindExec(req.SessionId)
	if err != nil {
		return execSessionNotFound(req.SessionId)
	}

	// 2a. The caller must own the session and see its cluster. The
	// stream is scoped first, so a policy change racing the check closes it
	// (StreamGate) with the same unknown-session answer.
	sessionID := req.SessionId
	clusteraccess.ScopeStream(ctx, execSession.ClusterName(), func() error { return execSessionNotFound(sessionID) })
	if err := s.execSessionAccess(ctx, req.SessionId, execSession); err != nil {
		return err
	}

	// 3. Get output channel
	outputChan := execSession.OutputChan()

	// 4. Stream output until completion or disconnect
	for {
		select {
		case msg, ok := <-outputChan:
			if !ok {
				return nil
			}
			pbOutput, terminal := s.buildExecOutput(ctx, execSession, msg)
			if err := stream.Send(pbOutput); err != nil {
				return status.Errorf(codes.Internal, "failed to send output: %v", err)
			}
			if terminal {
				return nil
			}

		case <-ctx.Done():
			// The output stream ended (client disconnect, or a StreamGate
			// visibility closure that may run before the dispatcher's
			// CloseExecSessionsWhere): the session ends with it, so its
			// goroutines and pipes do not leak. WithdrawExec, not Unregister:
			// the wait is bounded by the credential session close timeout, so
			// a remote cluster's executor that ignores cancellation cannot hold
			// the handler; it withdraws only this very session.
			s.withdrawExecOnStreamEnd(sessionID, execSession)
			return status.Error(codes.Canceled, "client disconnected")
		}
	}
}

// withdrawExecOnStreamEnd closes the exec session whose output stream ended,
// bounded (WithdrawExec); a stop that does not finish in time is logged.
func (s *SessionService) withdrawExecOnStreamEnd(sessionID string, execSession *session.ExecSession) {
	if err := s.sessionManager.WithdrawExec(execSession); err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeSession, map[string]any{
			"session_id": sessionID, "cluster": execSession.ClusterName(), "error": err.Error(),
		}).Warn("Exec session whose output stream ended did not stop in time")
	}
}

// execSessionNotFound is the answer for an unknown exec session ID. Somebody
// else's session and one on a cluster hidden from the caller get the very same
// answer.
func execSessionNotFound(sessionID string) error {
	return status.Errorf(codes.NotFound, "session not found: %s", sessionID)
}

// execSessionAccess decides whether the caller may use an existing exec
// session. A terminal runs with its owner's rights, so it is its owner's alone
// (the verified user recorded at creation, whatever its groups): to anyone
// else, an administrator included, it is an unknown session. For the owner the
// cluster visibility gate applies too: a hidden cluster answers like an unknown
// session, and the session is closed. The close is WithdrawExec, bounded by the
// credential session close timeout (ConfigureCredentialSessionCloseTimeout), so
// a remote cluster's executor that ignores cancellation cannot hold the handler
// longer than that. A policy not loaded yet is transient: the session stays
// and the caller gets Unavailable (k8sstatus).
func (s *SessionService) execSessionAccess(ctx context.Context, sessionID string, execSession *session.ExecSession) error {
	if !isExecSessionOwner(ctx, execSession) {
		return execSessionNotFound(sessionID)
	}
	clusterID := execSession.ClusterName()
	refusal := s.clusterManager.CheckAccess(ctx, clusterID)
	if refusal == nil {
		return nil
	}
	if errors.Is(refusal, clusteraccess.ErrVisibilityNotLoaded) {
		return k8sstatus.Errorf(refusal, clusterID, "exec session %s: %v", sessionID, refusal)
	}
	if err := s.sessionManager.WithdrawExec(execSession); err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeSession, map[string]any{
			"session_id": sessionID, "cluster": clusterID, "error": err.Error(),
		}).Warn("Exec session of a cluster hidden from its owner did not stop in time")
	}
	return execSessionNotFound(sessionID)
}

// isExecSessionOwner reports whether the caller in ctx is the verified user that
// created execSession (the same identity source as callerOwner). Where Scout
// knows no users (Desktop, Server CE) both are empty and match: there the
// session's random ID alone keeps it apart.
func isExecSessionOwner(ctx context.Context, execSession *session.ExecSession) bool {
	return execSession.Owner().User == identity.UserFromContext(ctx)
}

// execClientFailure is CreateExecSession's answer when the clientset of the
// cluster cannot be built — for an absent kubeconfig context, and so for a
// cluster hidden from the caller, NotFound.
func execClientFailure(clusterID string, err error) error {
	return status.Errorf(k8sstatus.Code(err, clusterID, codes.NotFound), "failed to get k8s client for cluster %s: %v", clusterID, err)
}

// recheckExecAccess is the post-registration visibility re-check of
// CreateExecSession. A refused session is withdrawn (bounded stop) and the RPC
// answers what the gated client build would have answered (execClientFailure).
func (s *SessionService) recheckExecAccess(ctx context.Context, clusterID string, execSession *session.ExecSession) error {
	refusal := s.clusterManager.CheckAccess(ctx, clusterID)
	if refusal == nil {
		return nil
	}
	if err := s.sessionManager.WithdrawExec(execSession); err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeSession, map[string]any{
			"session_id": execSession.ID(), "cluster": clusterID, "error": err.Error(),
		}).Warn("Exec session refused after registration did not stop in time")
	}
	return execClientFailure(clusterID, refusal)
}

func (s *SessionService) buildExecOutput(
	ctx context.Context,
	execSession *session.ExecSession,
	msg *session.ExecOutputMessage,
) (*pbv1.ExecOutput, bool) {
	output := &pbv1.ExecOutput{Timestamp: timestamppb.Now()}
	terminal := msg.Type == session.ExecOutputExit || msg.Type == session.ExecOutputError
	if exit := s.execClosedExit(execSession, msg); terminal && exit != nil {
		output.Output = &pbv1.ExecOutput_Exit{Exit: exit}
		return output, true
	}
	switch msg.Type {
	case session.ExecOutputStdout:
		output.Output = &pbv1.ExecOutput_Stdout{Stdout: msg.Data}
	case session.ExecOutputStderr:
		output.Output = &pbv1.ExecOutput_Stderr{Stderr: msg.Data}
	case session.ExecOutputExit:
		reason, message := pbv1.ExitReason_EXIT_REASON_UNSPECIFIED, ""
		// Once the session is closing its exit interests no one but for the
		// above: no pod lookup.
		if !msg.Closing && !execSession.Closing() {
			exitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			reason, message = s.classifyExitReason(msg.ExitCode, execSession, exitCtx)
		}
		output.Output = &pbv1.ExecOutput_Exit{Exit: &pbv1.ExitEvent{
			ExitCode: msg.ExitCode, Reason: reason, Message: message,
		}}
	case session.ExecOutputError:
		message := ""
		if msg.Error != nil {
			message = msg.Error.Error()
		}
		output.Output = &pbv1.ExecOutput_Error{Error: &pbv1.ErrorEvent{
			ErrorCode: pbv1.ErrorCode_ERROR_CODE_UNSPECIFIED,
			Message:   message, Recoverable: s.isRecoverableExecError(msg.Error),
		}}
	}
	return output, terminal
}

// CloseExecSession closes an exec session of the caller.
//
// Sequence:
//  1. Find session; somebody else's is answered like an unknown one
//  2. Unregister (calls Stop() automatically)
//  3. Return success
//
// Error codes:
//   - InvalidArgument: missing session_id
//
// A session that is not there is not an error: success=false with a message.
func (s *SessionService) CloseExecSession(ctx context.Context, req *pbv1.CloseExecSessionRequest) (*pbv1.CloseExecSessionResponse, error) {
	// 1. Validate request
	if req.SessionId == "" {
		return nil, status.Error(codes.InvalidArgument, "session_id is required")
	}

	// 2. Only the owner closes it; whether somebody else's exists is not told
	execSession, err := s.sessionManager.FindExec(req.SessionId)
	if err != nil || !isExecSessionOwner(ctx, execSession) {
		return &pbv1.CloseExecSessionResponse{
			Success: false,
			Message: "Failed to close session: session not found: " + req.SessionId,
		}, nil
	}

	// 3. Unregister session (will call Stop() automatically)
	if err := s.sessionManager.Unregister(req.SessionId); err != nil {
		return &pbv1.CloseExecSessionResponse{
			Success: false,
			Message: fmt.Sprintf("Failed to close session: %v", err),
		}, nil
	}

	return &pbv1.CloseExecSessionResponse{
		Success: true,
		Message: fmt.Sprintf("Session %s closed successfully", req.SessionId),
	}, nil
}

// ============= Exec Exit Classification Helpers =============

// execClosedExit is the end of a terminal session Scout closed: SESSION_CLOSED
// and why, whatever ended its stream — its shell's answer to the close keys
// (130 for ^C), or the cut of a shell that ignored them (the close's own
// error, code -1: no code, and never read as a success). nil for the rest:
// a command that ended by itself before the close began (msg says so, not
// the session as it is now), a close its client asked for, and a session
// without a TTY — a program reads its result (the file browser), and an end
// that is not the command's own must stay a failure to it.
func (s *SessionService) execClosedExit(execSession *session.ExecSession, msg *session.ExecOutputMessage) *pbv1.ExitEvent {
	if !msg.Closing || !execSession.TTY() {
		return nil
	}
	text := s.execCloseMessage(msg.CloseCause)
	if text == "" {
		return nil
	}
	code := msg.ExitCode
	if msg.Type == session.ExecOutputError {
		code = -1
	}
	return &pbv1.ExitEvent{ExitCode: code, Reason: pbv1.ExitReason_EXIT_REASON_SESSION_CLOSED, Message: text}
}

// execCloseMessage is the line a client is shown when Scout closed its
// session for cause; "" for a close the client asked for itself.
func (s *SessionService) execCloseMessage(cause session.ExecCloseCause) string {
	switch cause {
	case session.ExecCloseIdle:
		return "Session closed after " + idleSpan(s.sessionManager.ExecIdleTTL()) + " without activity"
	case session.ExecCloseShutdown:
		return "Session closed: the server is shutting down"
	case session.ExecCloseClusterRemoved:
		return "Session closed: the cluster was removed"
	case session.ExecCloseClusterChanged:
		return "Session closed: the cluster's connection settings changed"
	case session.ExecCloseCredentialsChanged:
		return "Session closed: the cluster's credentials changed"
	case session.ExecCloseAccessChanged:
		return "Session closed: your access to the cluster changed"
	default:
		return ""
	}
}

// idleSpan words an idle TTL: whole minutes and hours as such ("30 minutes",
// "1 hour"), anything else as Go prints it ("1m30s"); "a while" when unknown.
func idleSpan(ttl time.Duration) string {
	plural := func(n int64, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	switch {
	case ttl <= 0:
		return "a while"
	case ttl%time.Hour == 0:
		return plural(int64(ttl/time.Hour), "hour")
	case ttl%time.Minute == 0:
		return plural(int64(ttl/time.Minute), "minute")
	default:
		return ttl.String()
	}
}

// classifyExitReason classifies why an exec process ended.
//
// Used in WatchExecOutput for enhanced exit classification.
//
// Classification priorities:
//  1. Exit code 137 → check pod status for OOMKilled
//  2. Exit code 143 → SIGTERM
//  3. Exit code 0 → Normal exit
//  4. Check that the pod exists (pod deleted?)
//  5. Fallback: Non-zero exit code
//
// Parameters:
//   - exitCode: the process exit code
//   - execSession: the exec session, for access to pod info
//   - ctx: context with a timeout (5s recommended)
//
// Returns:
//   - ExitReason: the classified exit reason
//   - message: a human-readable description
func (s *SessionService) classifyExitReason(
	exitCode int32,
	execSession *session.ExecSession,
	ctx context.Context,
) (pbv1.ExitReason, string) {
	// Priority 1: Exit code 137 = likely OOMKilled or SIGKILL
	if exitCode == 137 {
		return classifyExit137(ctx, execSession)
	}

	// Priority 2: Exit code 143 = SIGTERM
	if exitCode == 143 {
		return pbv1.ExitReason_EXIT_REASON_SIGNAL,
			"Process terminated by SIGTERM (exit code 143)"
	}

	// Priority 3: Exit code 0 = Normal exit
	if exitCode == 0 {
		return pbv1.ExitReason_EXIT_REASON_NORMAL,
			"Process exited normally"
	}

	// Priority 4: Check pod existence (5s timeout). Only an answer that the
	// pod is gone says so: a refused or failed read says nothing about it.
	podCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	pod, err := execSession.GetPod(podCtx)
	if apierrors.IsNotFound(err) {
		return pbv1.ExitReason_EXIT_REASON_POD_DELETED,
			fmt.Sprintf("Pod was deleted (exit code %d)", exitCode)
	}

	// Check if pod is being deleted
	if err == nil && pod != nil && pod.DeletionTimestamp != nil {
		return pbv1.ExitReason_EXIT_REASON_POD_DELETED,
			fmt.Sprintf("Pod is being deleted (exit code %d)", exitCode)
	}

	// Fallback: Non-zero exit code
	return pbv1.ExitReason_EXIT_REASON_UNSPECIFIED,
		fmt.Sprintf("Process exited with non-zero code %d", exitCode)
}

func classifyExit137(
	ctx context.Context,
	execSession *session.ExecSession,
) (pbv1.ExitReason, string) {
	podCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	pod, err := execSession.GetPod(podCtx)
	if err == nil && pod != nil {
		containerName := execSession.GetContainerName()
		for _, containerStatus := range pod.Status.ContainerStatuses {
			if containerStatus.Name == containerName && containerStatus.State.Terminated != nil &&
				containerStatus.State.Terminated.Reason == "OOMKilled" {
				return pbv1.ExitReason_EXIT_REASON_OOM, "Container was OOMKilled (out of memory)"
			}
		}
		// A debug container takes its terminals with it when it ends. By the
		// container's kind, not its state: the kubelet reports the end later
		// than the stream does.
		for i := range pod.Spec.EphemeralContainers {
			if pod.Spec.EphemeralContainers[i].Name == containerName {
				return pbv1.ExitReason_EXIT_REASON_SIGNAL,
					"Process killed: the debug container may have ended, because its time is over or its target container restarted"
			}
		}
	}
	return pbv1.ExitReason_EXIT_REASON_SIGNAL,
		"Process killed (likely OOMKilled or SIGKILL, exit code 137)"
}

// isRecoverableExecError reports whether an exec error is recoverable.
//
// Used to classify SESSION_STATUS_LOST vs SESSION_STATUS_TERMINATED.
//
// Recoverable errors (transient):
//   - Network errors (connection refused, reset)
//   - Timeout errors
//   - Temporary API errors
//
// Non-recoverable errors:
//   - Pod not found
//   - Container not found
//   - Permission denied
//   - Resource exhausted
//
// Parameters:
//   - err: the error to classify
//
// Returns:
//   - true if the error is transient and a retry is possible
//   - false if the error needs user intervention
func (s *SessionService) isRecoverableExecError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, kubernetes.ErrExecStatusMissing) {
		// The stream is over. Older Desktop builds
		// keep a session whose error is "recoverable" in the connected state,
		// so the lost connection stays non-recoverable for them: it ends the
		// session and offers Reconnect. Current clients end the session on any
		// ErrorEvent and do not depend on this value.
		return false
	}

	errMsg := strings.ToLower(err.Error())
	return containsAnyString(errMsg, []string{
		"connection refused", "connection reset", "network", "dial",
		"timeout", "deadline exceeded", "temporary", "unavailable",
	})
}

func containsAnyString(value string, candidates []string) bool {
	for _, candidate := range candidates {
		if strings.Contains(value, candidate) {
			return true
		}
	}
	return false
}
