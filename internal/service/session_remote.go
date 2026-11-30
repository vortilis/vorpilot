// session_remote.go is SessionService's seam for remote port-forward
// the service an extension installs serves remote Create, the local
// helper's AttachPortForward, and the caller's remote sessions in List and
// Close. Without it — no extension provides one — remote Create and Attach are
// FailedPrecondition and List / Close see only embedded sessions.
package service

import (
	"context"
	"fmt"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// RemotePortForwardService serves remote port-forward.
//
//   - CreatePortForward is called for a request whose mode is remote.
//   - ListPortForwardSessions returns the caller's remote sessions matching
//     req; an error fails the whole List.
//   - CloseSession answers handled=false for an ID it does not own, which
//     SessionService then closes as an embedded session; with handled=true
//     its response or error is the RPC's answer.
type RemotePortForwardService interface {
	CreatePortForward(ctx context.Context, req *pbv1.PortForwardRequest) (*pbv1.PortForwardResponse, error)
	AttachPortForward(stream pbv1.SessionService_AttachPortForwardServer) error
	ListPortForwardSessions(ctx context.Context, req *pbv1.ListPortForwardSessionsRequest) ([]*pbv1.PortForwardSessionInfo, error)
	CloseSession(ctx context.Context, req *pbv1.CloseSessionRequest) (response *pbv1.CloseSessionResponse, handled bool, err error)
}

// SetRemotePortForward installs the remote port-forward service; it refuses
// nil and a second one. NOT synchronised: call during application
// construction, before the server serves.
func (s *SessionService) SetRemotePortForward(remote RemotePortForwardService) error {
	if s == nil {
		return fmt.Errorf("session service is not initialized")
	}
	if remote == nil {
		return fmt.Errorf("remote port-forward service is required")
	}
	if s.remote != nil {
		return fmt.Errorf("remote port-forward service is already set")
	}
	s.remote = remote
	return nil
}

// AttachPortForward is the local helper's stream to a remote session; the
// remote port-forward service authenticates and serves it.
func (s *SessionService) AttachPortForward(stream pbv1.SessionService_AttachPortForwardServer) error {
	if s.remote == nil {
		return remotePortForwardUnavailable()
	}
	return s.remote.AttachPortForward(stream)
}

// remotePortForwardUnavailable is the answer to remote Create and Attach
// without a remote port-forward service — the free core and an
// extension's process that did not enable it.
func remotePortForwardUnavailable() error {
	return status.Error(codes.FailedPrecondition, "remote port-forward is not available in this edition")
}
