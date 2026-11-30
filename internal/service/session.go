// Package service - SessionService implementation
//
// SessionService manages interactive sessions (port-forward, exec).
//
// Functionality:
//   - CreatePortForward: embedded port-forward (Desktop); remote — through the
//     RemotePortForwardService an extension installs
//   - AttachPortForward: the local helper's stream, served by that service
//   - Helper APIs: CanPortForward, ListExposedPorts, ResolveServiceEndpoints, ListPortForwardSessions, CloseSession
//
// Mode Detection (determineMode):
// - standalone (Server): always Remote; a forced EMBEDDED is refused
// - embedded (Desktop): forced mode, else local peer (bufconn) → Embedded
//
// Architecture:
// Browser/Desktop → SessionService → SessionManager → PortForwardSession → K8s API
//
// Files (port-forward surface):
//   - session.go          (this file): struct/ctor, CreatePortForward, mode detection,
//     ListPortForwardSessions, CloseSession, RegisterReaperNotifyHook
//   - session_remote.go:   the RemotePortForwardService seam and AttachPortForward
//   - session_pf_targets.go: PortForwardTargets, the creation steps the core
//     shares with the remote service
//   - session_queries.go:  CanPortForward, ListExposedPorts, ResolveServiceEndpoints +
//     private k8s query helpers
//   - session_exec.go:     exec session handlers (a separate API category)
//
// Cluster visibility: sessions record the creator's identity
// (callerOwner) for an extension's visibility closure, CreatePortForward
// re-checks visibility after registration, and a policy not loaded yet is
// Unavailable (visibilityNotLoadedStatus).
package service

import (
	"context"
	"errors"
	"fmt"
	"net"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/session"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// SessionService implements pbv1.SessionServiceServer.
type SessionService struct {
	pbv1.UnimplementedSessionServiceServer

	sessionManager *session.SessionManager
	clusterManager *kubernetes.ClusterManager
	logger         *logpkg.Logger
	// remote serves remote port-forward (an extension's); nil — no
	// extension provides it — answers remote Create and Attach with
	// FailedPrecondition. Set once by SetRemotePortForward during wiring.
	remote RemotePortForwardService
	// embedded is the operating mode (Desktop); false — standalone — refuses
	// embedded port-forward (determineMode). Set once by SetEmbedded during
	// wiring; the zero value is the closed direction.
	embedded bool
}

// SetEmbedded tells the service it runs in embedded mode (Desktop, bufconn),
// where port-forward listens locally; standalone (the default) offers only
// remote port-forward. NOT synchronised: call before the server serves.
func (s *SessionService) SetEmbedded(embedded bool) {
	if s == nil {
		return
	}
	s.embedded = embedded
}

// callerOwner is the verified identity of the caller in ctx as a session
// owner. Empty User for a caller without a verified identity (never matched
// by the visibility closure).
func (s *SessionService) callerOwner(ctx context.Context) session.Owner {
	return session.Owner{User: identity.UserFromContext(ctx), Groups: identity.GroupsFromContext(ctx)}
}

// NewSessionService creates a new SessionService.
func NewSessionService(
	sessionManager *session.SessionManager,
	clusterManager *kubernetes.ClusterManager,
	logger *logpkg.Logger,
) *SessionService {
	return &SessionService{
		sessionManager: sessionManager,
		clusterManager: clusterManager,
		logger:         logger,
	}
}

// CreatePortForward creates a port-forward session.
//
// The mode comes from determineMode: embedded (Desktop) listens on a local TCP
// port here; remote is the RemotePortForwardService's, refused without one.
//
// Supports:
// - Port-forward to pods (req.PodName)
// - Port-forward to services (req.Service.ServiceName) with a multi-pod selector
func (s *SessionService) CreatePortForward(ctx context.Context, req *pbv1.PortForwardRequest) (*pbv1.PortForwardResponse, error) {
	mode, err := s.determineMode(ctx, req.ForceMode)
	if err != nil {
		return nil, err
	}
	if mode == session.ModeRemote {
		if s.remote == nil {
			return nil, remotePortForwardUnavailable()
		}
		return s.remote.CreatePortForward(ctx, req)
	}

	targets := s.PortForwardTargets()
	admissionFence := targets.BeginAdmission(req.ClusterName)
	defer admissionFence.Release()
	pfs, err := targets.NewSession(ctx, req, mode)
	if err != nil {
		return nil, err
	}
	if err := pfs.Start(); err != nil {
		return nil, fmt.Errorf("failed to start port-forward: %w", err)
	}
	if err := s.sessionManager.RegisterWithAdmission(pfs, admissionFence); err != nil {
		_ = pfs.Stop()
		if errors.Is(err, session.ErrCredentialRotated) {
			return nil, CredentialRotatedStatus()
		}
		return nil, fmt.Errorf("failed to register session: %w", err)
	}
	// A policy change between the gated client build and the
	// registration would leave a session the visibility closure ran too early
	// to see — re-check now that it is registered.
	if err := targets.CheckAccess(ctx, req.ClusterName); err != nil {
		if unregisterErr := s.sessionManager.Unregister(pfs.ID()); unregisterErr != nil {
			s.logger.TypedWithFields(logpkg.LogTypeSession, map[string]any{
				"session_id": pfs.ID(), "cluster": req.ClusterName, "error": unregisterErr.Error(),
			}).Warn("Failed to close a port-forward refused after registration")
		}
		return nil, err
	}
	return &pbv1.PortForwardResponse{SessionId: pfs.ID(), Result: &pbv1.PortForwardResponse_Local{Local: &pbv1.LocalPortForward{
		LocalPort: pfs.LocalPort(), Status: "ACTIVE",
		Message: fmt.Sprintf("Port-forward active on localhost:%d", pfs.LocalPort()),
	}}}, nil
}

// CredentialRotatedStatus is CreatePortForward's answer when a remote
// cluster's credential rotated between the admission fence and registration.
func CredentialRotatedStatus() error {
	return status.Error(codes.Unavailable, "cluster credential changed; retry port-forward creation")
}

// determineMode determines the port-forward mode.
//
// Standalone (Server) — the operating mode decides, not the peer:
// a forced EMBEDDED is PermissionDenied and AUTO is Remote. An embedded
// session listens on the hub's own pod, outside every remote-session control
// (ownership, limits, authority), and a peer address cannot tell a local caller
// from a proxy that connects over loopback (a mesh sidecar, kubectl
// port-forward to the pod). The browser always asks for REMOTE.
//
// Embedded (Desktop, bufconn):
// 1. If forceMode is set (not AUTO) - use the forced mode
// 2. Otherwise - detect automatically from the peer address:
//   - no peer (bufconn) or loopback → Embedded
//   - Otherwise → Remote
//
// Embedded mode: the gRPC client runs locally (desktop app), Scout creates a TCP listener
// Remote mode: the gRPC client runs remotely (browser over gRPC-Web), a local helper is needed
func (s *SessionService) determineMode(ctx context.Context, forceMode pbv1.PortForwardMode) (session.Mode, error) {
	if !s.embedded {
		if forceMode == pbv1.PortForwardMode_EMBEDDED {
			return "", status.Error(codes.PermissionDenied, "embedded port-forward is not available on a server")
		}
		return session.ModeRemote, nil
	}
	// 1. Check the forced mode
	switch forceMode {
	case pbv1.PortForwardMode_EMBEDDED:
		return session.ModeEmbedded, nil
	case pbv1.PortForwardMode_REMOTE:
		return session.ModeRemote, nil
	case pbv1.PortForwardMode_AUTO:
		// Continue with auto-detection
	default:
		// Unknown mode → fallback to auto-detection
	}

	// 2. Automatic detection from the peer address
	if callerIsLocal(ctx) {
		return session.ModeEmbedded, nil
	}
	return session.ModeRemote, nil
}

// callerIsLocal reports whether the caller is in this process or on this
// host: no peer, a peer address that is not host:port (bufconn), or a
// loopback host.
func callerIsLocal(ctx context.Context) bool {
	p, ok := peer.FromContext(ctx)
	if !ok || p.Addr == nil {
		return true
	}
	host, _, err := net.SplitHostPort(p.Addr.String())
	if err != nil {
		return true
	}
	return isLocalhost(host)
}

// isLocalhost reports whether the address is localhost (all of loopback: 127/8, ::1).
func isLocalhost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// RegisterReaperNotifyHook preserves the legacy embedded-PF notification hook.
// Remote wire-v2 reaps bypass this adapter: the session manager hands them to
// their owner, whose attachment writer emits the bounded terminal frame.
//
// The closure filters for *PortForwardSession (exec remains abrupt-close) and
// forwards to the optional compatibility callback.
//
// No-op when sm is nil so startup code doesn't need to guard.
func (s *SessionService) RegisterReaperNotifyHook(sm *session.SessionManager) {
	if sm == nil {
		return
	}
	sm.SetNotifyHook(func(sess session.Session, reason string) {
		pfs, ok := sess.(*session.PortForwardSession)
		if !ok {
			return // exec → abrupt close by design
		}
		pfs.CallErrorNotifier(reason)
	})
}

// ListPortForwardSessions returns the list of active port-forward sessions:
// the embedded ones of this process, then the caller's remote ones.
func (s *SessionService) ListPortForwardSessions(ctx context.Context, req *pbv1.ListPortForwardSessionsRequest) (*pbv1.ListPortForwardSessionsResponse, error) {
	var remote []*pbv1.PortForwardSessionInfo
	if s.remote != nil {
		var err error
		if remote, err = s.remote.ListPortForwardSessions(ctx, req); err != nil {
			return nil, err
		}
	}
	targets := s.PortForwardTargets()
	embedded := s.sessionManager.ListPortForwardSessions()
	pbSessions := make([]*pbv1.PortForwardSessionInfo, 0, len(embedded)+len(remote))
	for _, pfs := range embedded {
		if targets.Matches(pfs, req) {
			pbSessions = append(pbSessions, targets.SessionInfo(pfs))
		}
	}
	pbSessions = append(pbSessions, remote...)
	return &pbv1.ListPortForwardSessionsResponse{Sessions: pbSessions}, nil
}

// CloseSession closes a port-forward session. The remote service answers
// first for what it owns (with its owner check); the rest are this process's
// embedded sessions.
func (s *SessionService) CloseSession(ctx context.Context, req *pbv1.CloseSessionRequest) (*pbv1.CloseSessionResponse, error) {
	if s.remote != nil {
		if response, handled, err := s.remote.CloseSession(ctx, req); handled {
			return response, err
		}
	}
	if err := s.closeEmbeddedPortForward(req.SessionId); err != nil {
		return &pbv1.CloseSessionResponse{
			Success: false,
			Message: fmt.Sprintf("Failed to close session: %v", err),
		}, nil
	}
	return &pbv1.CloseSessionResponse{
		Success: true,
		Message: fmt.Sprintf("Session %s closed successfully", req.SessionId),
	}, nil
}

// closeEmbeddedPortForward checks the type before any mutation. An external
// session never gets here: Unregister refuses it (session.ErrExternalSession).
func (s *SessionService) closeEmbeddedPortForward(sessionID string) error {
	value, err := s.sessionManager.Find(sessionID)
	if err != nil {
		return err
	}
	if _, ok := value.(*session.PortForwardSession); !ok {
		return fmt.Errorf("session %s is not a port-forward session", sessionID)
	}
	return s.sessionManager.Unregister(sessionID)
}
