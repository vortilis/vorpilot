// external_sessions.go is the extension point for sessions the manager
// publishes but does not run: remote port-forward, whose records,
// wire protocol and authority live outside the open core. The manager stays
// the single owner of the registry invariants — admission fences, ID
// uniqueness, shutdown, reaper candidates, closing by cluster and credential
// rotation; the owner of external sessions publishes and withdraws them here
// and finalizes them when the manager asks.
//
// Lock order: the owner's own locks come before sm.mu (it may call
// PublishExternal / UnpublishExternal / ExternalAdmissionLive while holding
// them); the manager never calls ExternalSessions while holding sm.mu.
package session

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var (
	// ErrShuttingDown means the session manager has stopped admitting work.
	ErrShuttingDown = errors.New("port-forward session manager is shutting down")
	// ErrExternalSession refuses Unregister of an external session: only its
	// owner closes it, with the owner check of that path.
	ErrExternalSession = errors.New("session is owned by an extension and cannot be unregistered directly")
)

// FinalizeReason records why the single idempotent terminal path of an
// external session started. The manager's own reasons are below
// FinalizeReasonExtension; an owner of external sessions declares reasons of
// its own from FinalizeReasonExtension up, so the two never collide.
type FinalizeReason uint8

const (
	// FinalizeReasonUserClose: closed on request — by its user, or because its
	// kubeconfig context is gone or changed (CloseSessionsForCluster,
	// CloseSessionsForChangedCluster).
	FinalizeReasonUserClose FinalizeReason = iota + 1
	// FinalizeReasonReaper: the reaper found it stale.
	FinalizeReasonReaper
	// FinalizeReasonShutdown: the manager is shutting down.
	FinalizeReasonShutdown
	// FinalizeReasonCredentialRotation: its cluster's credential was
	// invalidated (CloseSessionsForClusterBefore*).
	FinalizeReasonCredentialRotation
)

// FinalizeReasonExtension is the first reason an owner of external sessions
// may declare for itself.
const FinalizeReasonExtension FinalizeReason = 64

// FinalizeResult describes one finalization attempt. Done is the stable channel
// shared by all repeated attempts and closes after owned goroutines exit.
// Attach handlers must return immediately when HandlerMustReturn is true and
// must not wait on Done: grpc-go must first tear down the base stream so a
// transport-owned Recv or Send can unblock.
type FinalizeResult struct {
	Started           bool
	HandlerMustReturn bool
	Done              <-chan struct{}
}

// ExternalSessions owns the sessions published with PublishExternal. The
// manager calls it only outside sm.mu.
type ExternalSessions interface {
	// Finalize starts the session's terminal path; idempotent and non-blocking.
	// A repeated call returns the same Done.
	Finalize(id string, reason FinalizeReason) FinalizeResult
	// Shutdown finalizes every external session and waits for them until ctx
	// ends; the session manager passes its shutdown budget, which it then
	// shares with its own sessions.
	Shutdown(ctx context.Context) error
}

// DefaultShutdownTimeout bounds Shutdown (the owner of external sessions, then
// the manager's own sessions) when ConfigureShutdownTimeout was not called.
const DefaultShutdownTimeout = 10 * time.Second

// SetExternalSessions installs the owner of external sessions. It must run
// during application construction, before sessions are served; it refuses a
// second owner and a manager that already holds external sessions.
func (sm *SessionManager) SetExternalSessions(ext ExternalSessions) error {
	if ext == nil {
		return fmt.Errorf("external session owner is required")
	}
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if sm.ext != nil {
		return fmt.Errorf("external session owner is already set")
	}
	if len(sm.external) != 0 {
		return fmt.Errorf("cannot set the external session owner with external sessions published")
	}
	sm.ext = ext
	return nil
}

// ConfigureShutdownTimeout sets the bound of Shutdown, shared by the owner of
// external sessions and the manager's own sessions; zero keeps the current
// one. Not synchronised with Shutdown: call during construction.
func (sm *SessionManager) ConfigureShutdownTimeout(timeout time.Duration) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if timeout > 0 {
		sm.shutdownTimeout = timeout
	}
}

// PublishExternal registers an external session: refused while shutting down,
// when the admission fence was overtaken by a credential rotation, or when the
// ID is taken. After it returns nil the session is visible to the registry's
// paths (reaper, closing by cluster, rotation), which finalize it through the
// owner. The owner may hold its own lock across this call.
func (sm *SessionManager) PublishExternal(pfs *PortForwardSession, admission *SessionAdmission) error {
	if pfs == nil {
		return fmt.Errorf("external session is required")
	}
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if sm.ext == nil {
		return fmt.Errorf("external sessions are not enabled")
	}
	if sm.shuttingDown {
		return ErrShuttingDown
	}
	if err := sm.validateSessionAdmissionLocked(admission); err != nil {
		return err
	}
	id := pfs.ID()
	if _, exists := sm.sessions[id]; exists {
		return fmt.Errorf("session %s already exists", id)
	}
	sm.sessions[id] = pfs
	sm.external[id] = struct{}{}
	sm.recordSessionAdmissionLocked(id, admission)
	observeRegister(string(pfs.Type()))
	return nil
}

// UnpublishExternal withdraws an external session from the registry and
// reports whether it was published. It is the only path that removes an
// external ID; the owner calls it when the session enters its terminal path,
// before forgetting its own record.
func (sm *SessionManager) UnpublishExternal(id string) bool {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if _, ok := sm.external[id]; !ok {
		return false
	}
	value := sm.sessions[id]
	delete(sm.sessions, id)
	delete(sm.external, id)
	sm.forgetSessionAdmissionLocked(id)
	var age float64
	if pfs, ok := value.(*PortForwardSession); ok && !pfs.CreatedAt().IsZero() {
		age = time.Since(pfs.CreatedAt()).Seconds()
	}
	observeUnregister(string(SessionTypePortForward), age)
	return true
}

// ExternalAdmissionLive reports whether a published external session may still
// be handed out: the manager is not shutting down and no credential rotation
// already covers it (its finalization may still be on the way).
func (sm *SessionManager) ExternalAdmissionLive(id string) bool {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	if _, ok := sm.external[id]; !ok {
		return false
	}
	return !sm.shuttingDown && !sm.sessionAdmissionRevokedLocked(id)
}

// IsExternal reports whether id is a published external session.
func (sm *SessionManager) IsExternal(id string) bool {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	_, ok := sm.external[id]
	return ok
}

// isExternalLocked: the caller holds sm.mu.
func (sm *SessionManager) isExternalLocked(id string) bool {
	_, ok := sm.external[id]
	return ok
}

// finalizeExternal hands an external session to its owner's terminal path.
// The caller must not hold sm.mu.
func (sm *SessionManager) finalizeExternal(id string, reason FinalizeReason) FinalizeResult {
	sm.mu.RLock()
	ext := sm.ext
	sm.mu.RUnlock()
	if ext == nil {
		return FinalizeResult{}
	}
	return ext.Finalize(id, reason)
}
