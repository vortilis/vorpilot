// Package session - SessionManager implementation
//
// SessionManager manages the pool of active sessions.
//
// Features:
// - Register/Unregister - add and remove sessions
// - Find/FindByType - generic session lookup
// - FindExec/FindPortForward - type-safe lookup
// - ListAll/Count - list and count sessions
// - ListExecSessions/ListPortForwardSessions - type-safe lists
// - Shutdown - graceful shutdown of all sessions
// - Thread-safe operations via sync.RWMutex
//
// Supported session types:
// - SessionTypeExec - interactive exec in pod containers
// - SessionTypePortForward - port-forward to pods and services
//
// Usage:
//
//	sm := session.NewSessionManager()
//
//	// Generic registration (any Session type)
//	err := sm.Register(portForwardSession)
//	err := sm.Register(execSession)
//
//	// Generic search
//	session, err := sm.Find("session-id-123")
//
//	// Type-safe search
//	execSession, err := sm.FindExec("exec-123")
//	pfSession, err := sm.FindPortForward("pf-456")
//
//	// Type-safe lists
//	allExec := sm.ListExecSessions()
//	allPF := sm.ListPortForwardSessions()
//
//	// Cleanup
//	err = sm.Unregister("session-id-123")
//	err = sm.Shutdown()
package session

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Metric hooks — package-level function pointers invoked on session lifecycle
// events for observability. Written ONCE at app bootstrap
// via SetMetricHooks (from NewDebugServer, the owner of the scraped
// MetricsCollector instance) before any Register/Unregister/reap fires. Go
// memory model guarantees visibility because SetMetricHooks runs synchronously
// inside NewApp, strictly before the gRPC server starts in runWithSignals.
//
// INVARIANT: installed hooks MUST be non-blocking and MUST NOT allocate on
// the steady-state path. They run inside sm.mu.Lock() on Register/Unregister,
// so blocking or allocating calls would serialize every session create/destroy
// in the process. The metrics-package wiring satisfies this: prometheus.*Vec
// .WithLabelValues allocates a curry pair on first call per label tuple then
// caches; cardinality is tiny (2 types, 2 reasons) so warmup completes after
// ≤ 4 events and steady-state is atomic counter updates. Future hooks needing
// heavier work MUST offload to a goroutine or restructure the hook surface.
var (
	observeRegister   = func(sessionType string) {}
	observeUnregister = func(sessionType string, ageSeconds float64) {}
	observeReaped     = func(reason string, n int) {}
)

// SetMetricHooks wires metric hooks from the observability layer. Called ONCE
// at app bootstrap from NewDebugServer. Nil args are ignored (no-op default
// preserved). Not thread-safe relative to Register/Unregister — must be
// invoked before any session lifecycle event can fire. Hooks MUST satisfy the
// non-blocking + non-allocating INVARIANT documented on the package vars above.
func SetMetricHooks(onRegister func(string), onUnregister func(string, float64), onReap func(string, int)) {
	if onRegister != nil {
		observeRegister = onRegister
	}
	if onUnregister != nil {
		observeUnregister = onUnregister
	}
	if onReap != nil {
		observeReaped = onReap
	}
}

// SessionManager manages the pool of active sessions.
// Thread-safe via sync.RWMutex.
//
// Lifecycle (TTL reaper):
//   - Start(ctx, cfg, logger) launches a single background reaper goroutine
//     that scans sessions every ReaperInterval and Unregisters idle ones.
//     Idempotent; safe with nil cfg/logger (no-op for tests).
//   - Stop() gracefully cancels the reaper and waits for it to drain.
//     Idempotent; safe to call before Start or multiple times. After Stop
//     returns, Start may be called again to launch a fresh reaper.
//   - Shutdown() behavior is unchanged — it closes all live sessions.
type SessionManager struct {
	sessions                      map[string]Session
	mu                            sync.RWMutex
	credentialFences              map[string]*credentialSessionFence
	sessionStarts                 map[string]time.Time
	sessionFenceKeys              map[string]string
	credentialSessionCloseTimeout time.Duration
	// execCloseGrace is the close grace of the exec sessions created for this
	// manager (ConfigureExecCloseGrace, ExecConfig.CloseGrace).
	execCloseGrace time.Duration

	// External sessions (external_sessions.go): IDs published by
	// the extension that owns them, and that owner. shuttingDown refuses new
	// registrations of any kind once Shutdown has begun.
	external        map[string]struct{}
	ext             ExternalSessions
	shuttingDown    bool
	shutdownTimeout time.Duration

	// Reaper lifecycle. All fields are nil/zero until Start() is called.
	// stopMu is a dedicated mutex (NOT sm.mu) protecting reaperCancel and
	// serializing Start/Stop. The reaper goroutine NEVER takes stopMu, only
	// sm.mu — so holding stopMu across reaperWG.Wait() in Stop is safe.
	// reaperCancel itself is the "running" token — nil means not running.
	stopMu       sync.Mutex
	reaperCancel context.CancelFunc // guarded by stopMu; nil when not running
	reaperWG     sync.WaitGroup

	cfg    *config.SessionsConfig
	logger *logpkg.Logger

	// notifyHook preserves the legacy embedded-PF pre-Unregister notification
	// path. External (remote) port-forwards are finalized by
	// their owner and never invoke this hook or its configured drain delay.
	//
	// Reads guarded by sm.mu.RLock() inside the reaper loop (snapshot pattern).
	// Writes via SetNotifyHook under sm.mu.Lock() — same mutex as the sessions
	// map. Acceptable because SetNotifyHook is an app-startup-only write; the
	// reaper's read path contends only with Register/Unregister, which is
	// already the dominant write pattern.
	notifyHook func(s Session, reason string)
}

// NewSessionManager creates a new SessionManager.
func NewSessionManager() *SessionManager {
	return &SessionManager{
		sessions:                      make(map[string]Session),
		credentialFences:              make(map[string]*credentialSessionFence),
		sessionStarts:                 make(map[string]time.Time),
		sessionFenceKeys:              make(map[string]string),
		credentialSessionCloseTimeout: DefaultCredentialSessionCloseTimeout,
		execCloseGrace:                DefaultExecCloseGrace,
		external:                      make(map[string]struct{}),
		shutdownTimeout:               DefaultShutdownTimeout,
	}
}

// DefaultExecCloseGrace is the close grace of exec sessions until
// ConfigureExecCloseGrace sets another.
const DefaultExecCloseGrace = 2 * time.Second

// ConfigureExecCloseGrace sets how long closing a TTY exec session lets its
// shell end on its own before the stream is cut (exec_close.go); zero cuts at
// once, a negative value keeps the current one. Call during construction.
func (sm *SessionManager) ConfigureExecCloseGrace(grace time.Duration) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if grace >= 0 {
		sm.execCloseGrace = grace
	}
}

// ExecCloseGrace is the close grace for a new exec session (ExecConfig.CloseGrace).
func (sm *SessionManager) ExecCloseGrace() time.Duration {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.execCloseGrace
}

// ExecIdleTTL is how long an exec session may go without input or output
// before the reaper closes it (ExecCloseIdle); 0 when the reaper never
// started or closes no exec session.
func (sm *SessionManager) ExecIdleTTL() time.Duration {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	if sm.cfg == nil {
		return 0
	}
	return sm.cfg.ExecIdleTTL
}

// Register adds a new session to the pool.
//
// Returns an error if:
// - A session with this ID already exists
// - Session == nil
//
// Thread-safe.
func (sm *SessionManager) Register(session Session) error {
	return sm.RegisterWithAdmission(session, nil)
}

// RegisterWithAdmission rejects a session whose credential resolution began
// before a rotation, even if construction finishes after the close sweep.
func (sm *SessionManager) RegisterWithAdmission(session Session, admission *SessionAdmission) error {
	if session == nil {
		return fmt.Errorf("session cannot be nil")
	}

	sm.mu.Lock()
	defer sm.mu.Unlock()
	if sm.shuttingDown {
		return ErrShuttingDown
	}
	if err := sm.validateSessionAdmissionLocked(admission); err != nil {
		return err
	}

	sessionID := session.ID()
	if _, exists := sm.sessions[sessionID]; exists {
		return fmt.Errorf("session %s already exists", sessionID)
	}

	sm.sessions[sessionID] = session
	sm.recordSessionAdmissionLocked(sessionID, admission)

	// Observe session registration for metrics. Hook is a
	// fast atomic counter bump per the package-var INVARIANT — safe to invoke
	// while holding sm.mu.Lock().
	observeRegister(string(session.Type()))

	return nil
}

// Unregister removes a session from the pool and stops it.
//
// Steps:
// 1. Find the session by ID
// 2. Call session.Stop()
// 3. Remove it from the map
//
// Returns an error if:
// - The session is not found
// - session.Stop() returned an error
//
// An external session is refused with ErrExternalSession: only its
// owner closes it.
//
// Thread-safe.
func (sm *SessionManager) Unregister(sessionID string) error {
	return sm.unregisterWithContext(context.Background(), sessionID, false, ExecCloseRequested)
}

// unregisterWithContext removes a session and stops it; an exec session's
// close begins for cause (ignored for other sessions). bounded bounds an exec
// session's stop by ctx (StopWithContext).
func (sm *SessionManager) unregisterWithContext(ctx context.Context, sessionID string, bounded bool, cause ExecCloseCause) error {
	sm.mu.Lock()
	if _, external := sm.external[sessionID]; external {
		sm.mu.Unlock()
		return ErrExternalSession
	}
	session, exists := sm.sessions[sessionID]
	if !exists {
		sm.mu.Unlock()
		return fmt.Errorf("session %s not found", sessionID)
	}
	delete(sm.sessions, sessionID)
	sm.forgetSessionAdmissionLocked(sessionID)
	sm.mu.Unlock()

	// Blocking cleanup is deliberately outside the registry mutex.
	exec, isExec := session.(*ExecSession)
	if isExec {
		// The first cause is kept: the stop's own (ExecCloseRequested) comes after.
		exec.beginClose(cause)
	}
	var stopErr error
	if isExec && bounded {
		stopErr = exec.StopWithContext(ctx)
	} else {
		stopErr = session.Stop()
	}
	// Observe session unregister for metrics. Age computed
	// via interface probe so the session pkg doesn't require CreatedAt on the
	// Session interface itself. Nil-safe: missing accessor or zero time falls
	// back to ageSeconds=0. Hook is a fast atomic counter update per the
	// package-var INVARIANT — safe under sm.mu.Lock().
	var ageSeconds float64
	if hc, ok := session.(interface{ CreatedAt() time.Time }); ok {
		if t := hc.CreatedAt(); !t.IsZero() {
			ageSeconds = time.Since(t).Seconds()
		}
	}
	observeUnregister(string(session.Type()), ageSeconds)
	if stopErr != nil {
		return fmt.Errorf("failed to stop session %s: %w", sessionID, stopErr)
	}

	return nil
}

// Find looks up a session by ID.
//
// Returns:
// - the Session and nil if found
// - nil and an error if not found
//
// Thread-safe (uses RLock).
func (sm *SessionManager) Find(sessionID string) (Session, error) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	session, exists := sm.sessions[sessionID]
	if !exists {
		return nil, fmt.Errorf("session %s not found", sessionID)
	}

	return session, nil
}

// FindByType finds all sessions of the given type.
//
// Returns a slice of sessions (may be empty).
//
// Thread-safe (uses RLock).
func (sm *SessionManager) FindByType(sessionType SessionType) []Session {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	var result []Session
	for _, session := range sm.sessions {
		if session.Type() == sessionType {
			result = append(result, session)
		}
	}

	return result
}

// ListAll returns all active sessions.
//
// Returns a slice of all sessions (may be empty).
//
// Thread-safe (uses RLock).
func (sm *SessionManager) ListAll() []Session {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	sessions := make([]Session, 0, len(sm.sessions))
	for _, session := range sm.sessions {
		sessions = append(sessions, session)
	}

	return sessions
}

// Count returns the number of active sessions.
//
// Thread-safe (uses RLock).
func (sm *SessionManager) Count() int {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	return len(sm.sessions)
}

// CountByType returns the number of sessions of the given type.
//
// Thread-safe (uses RLock).
func (sm *SessionManager) CountByType(sessionType SessionType) int {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	count := 0
	for _, session := range sm.sessions {
		if session.Type() == sessionType {
			count++
		}
	}

	return count
}

// SetNotifyHook wires the legacy embedded-PF idle-timeout callback used by the
// reaper. Remote port-forward terminal frames belong to the
// owner of external sessions.
//
// Uses sm.mu (same mutex guarding the sessions map) — acceptable because
// this is an app-startup-only write; the reaper's RLock read path contends
// only with Register/Unregister, which is already the dominant pattern.
func (sm *SessionManager) SetNotifyHook(fn func(s Session, reason string)) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.notifyHook = fn
}

// CloseSessionsForCluster closes all sessions of a cluster (the kubeconfig
// context is gone; exec sessions: ExecCloseClusterRemoved). External sessions
// are handed to their owner's finalizer, which runs on its own; the call does
// not wait for it.
func (sm *SessionManager) CloseSessionsForCluster(clusterName string) error {
	return sm.closeSessionsForClusterBefore(context.Background(), clusterName, time.Time{},
		FinalizeReasonUserClose, ExecCloseClusterRemoved, false)
}

// CloseSessionsForChangedCluster closes all sessions of a cluster whose
// server, CA or credentials in the kubeconfig changed (exec sessions:
// ExecCloseClusterChanged); otherwise as CloseSessionsForCluster.
func (sm *SessionManager) CloseSessionsForChangedCluster(clusterName string) error {
	return sm.closeSessionsForClusterBefore(context.Background(), clusterName, time.Time{},
		FinalizeReasonUserClose, ExecCloseClusterChanged, false)
}

// CloseSessionsForClusterBefore closes sessions whose credential resolution
// began no later than an invalidation (exec sessions:
// ExecCloseCredentialsChanged). A zero cutoff closes all sessions.
func (sm *SessionManager) CloseSessionsForClusterBefore(clusterName string, cutoff time.Time) error {
	return sm.closeSessionsForClusterBefore(context.Background(), clusterName, cutoff,
		FinalizeReasonCredentialRotation, ExecCloseCredentialsChanged, false)
}

// CloseSessionsForClusterBeforeContext bounds exec teardown during credential
// reconciliation, so a stalled remote stream cannot block the lifecycle worker.
func (sm *SessionManager) CloseSessionsForClusterBeforeContext(ctx context.Context, clusterName string, cutoff time.Time) error {
	return sm.closeSessionsForClusterBefore(ctx, clusterName, cutoff,
		FinalizeReasonCredentialRotation, ExecCloseCredentialsChanged, true)
}

func (sm *SessionManager) closeSessionsForClusterBefore(ctx context.Context, clusterName string, cutoff time.Time,
	externalReason FinalizeReason, execCause ExecCloseCause, bounded bool) error {
	sm.mu.Lock()

	// Find the cluster's sessions
	type closingSession struct {
		id       string
		external bool
		exec     bool
	}
	toClose := make([]closingSession, 0)

	for id, session := range sm.sessions {
		// Type assertion to get the cluster name
		var sessionClusterName string
		var createdAt time.Time
		var isExec bool
		switch s := session.(type) {
		case *PortForwardSession:
			sessionClusterName = s.GetClusterName()
			createdAt = s.CreatedAt()
		case *ExecSession:
			sessionClusterName = s.GetClusterName()
			createdAt = s.CreatedAt()
			isExec = true
		default:
			continue
		}

		if startedAt, ok := sm.sessionStarts[id]; ok {
			createdAt = startedAt
		}
		if sessionClusterName == clusterName && (cutoff.IsZero() || !createdAt.After(cutoff)) {
			_, external := sm.external[id]
			toClose = append(toClose, closingSession{id: id, external: external, exec: isExec})
		}
	}

	sm.mu.Unlock()

	// Close WITHOUT the lock
	var closeErr error
	var execIDs []string
	for _, target := range toClose {
		if target.external {
			// The owner withdraws the session from the registry and rejects new
			// work synchronously; the transport and authority drain is its own
			// bounded finalizer's, never the caller's.
			sm.finalizeExternal(target.id, externalReason)
			continue
		}
		if target.exec {
			execIDs = append(execIDs, target.id)
			continue
		}
		// Use Unregister, which already includes Stop()
		if err := sm.unregisterWithContext(ctx, target.id, bounded, execCause); err != nil {
			closeErr = errors.Join(closeErr, fmt.Errorf("close session %s: %w", target.id, err))
		}
	}
	// At once: each TTY session may wait its close grace for the shell.
	for i, err := range stopConcurrently(execIDs, func(id string) error {
		return sm.unregisterWithContext(ctx, id, bounded, execCause)
	}) {
		if err != nil {
			closeErr = errors.Join(closeErr, fmt.Errorf("close session %s: %w", execIDs[i], err))
		}
	}

	// Note: logging could be added if a logger is passed to SessionManager
	// logger.TypedInfof(logpkg.LogTypeSystem,
	//     "Closed %d sessions for cluster: %s", len(toClose), clusterName)

	return closeErr
}

// Shutdown stops all sessions and clears the pool.
//
// Order (one time limit for everything — shutdownTimeout,
// SCOUT_SESSION_SHUTDOWN_TIMEOUT, ConfigureShutdownTimeout):
//  1. Stops accepting sessions: Register and PublishExternal return
//     ErrShuttingDown.
//  2. Hands external sessions to their owner (ExternalSessions.Shutdown) with
//     the context of this limit; only the owner withdraws them from publication.
//  3. Stops its own sessions (exec with the same context) and removes them from
//     the pool; leaves alone external IDs that are still published.
//
// Returns nil or an error listing the problems. Thread-safe.
func (sm *SessionManager) Shutdown() error {
	sm.mu.Lock()
	sm.shuttingDown = true
	ext := sm.ext
	timeout := sm.shutdownTimeout
	sm.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var shutdownErrors []error
	// External sessions first, by their owner, within the same budget; nothing
	// can be published any more, and what was published is in its records.
	if ext != nil {
		if err := ext.Shutdown(ctx); err != nil {
			shutdownErrors = append(shutdownErrors, err)
		}
	}

	sm.mu.Lock()
	remaining := make(map[string]Session, len(sm.sessions))
	for id, value := range sm.sessions {
		// Only UnpublishExternal removes an external ID.
		if _, external := sm.external[id]; external {
			continue
		}
		remaining[id] = value
		delete(sm.sessions, id)
		sm.forgetSessionAdmissionLocked(id)
	}
	sm.mu.Unlock()
	execs := make([]*ExecSession, 0, len(remaining))
	for id, value := range remaining {
		if exec, ok := value.(*ExecSession); ok {
			exec.beginClose(ExecCloseShutdown)
			execs = append(execs, exec)
			continue
		}
		if err := value.Stop(); err != nil {
			shutdownErrors = append(shutdownErrors, fmt.Errorf("failed to stop session %s: %w", id, err))
		}
	}
	// At once: each TTY session may wait its close grace for the shell.
	for i, err := range stopConcurrently(execs, func(exec *ExecSession) error { return exec.StopWithContext(ctx) }) {
		if err != nil {
			shutdownErrors = append(shutdownErrors, fmt.Errorf("failed to stop session %s: %w", execs[i].ID(), err))
		}
	}

	if len(shutdownErrors) > 0 {
		return fmt.Errorf("shutdown completed with %d errors: %v", len(shutdownErrors), shutdownErrors)
	}

	return nil
}

// ===================================================================
// TYPE-SAFE HELPER METHODS
// ===================================================================

// FindExec finds an exec session by ID and returns a typed *ExecSession.
//
// Returns:
// - *ExecSession and nil if found and the type matches
// - nil and an error if not found or the type is wrong
//
// Thread-safe (uses RLock).
func (sm *SessionManager) FindExec(sessionID string) (*ExecSession, error) {
	session, err := sm.Find(sessionID)
	if err != nil {
		return nil, err
	}

	execSession, ok := session.(*ExecSession)
	if !ok {
		return nil, fmt.Errorf("session %s is not an exec session (type: %s)", sessionID, session.Type())
	}

	return execSession, nil
}

// FindPortForward finds a port-forward session by ID and returns a typed *PortForwardSession.
//
// Returns:
// - *PortForwardSession and nil if found and the type matches
// - nil and an error if not found or the type is wrong
//
// Thread-safe (uses RLock).
func (sm *SessionManager) FindPortForward(sessionID string) (*PortForwardSession, error) {
	session, err := sm.Find(sessionID)
	if err != nil {
		return nil, err
	}

	pfSession, ok := session.(*PortForwardSession)
	if !ok {
		return nil, fmt.Errorf("session %s is not a port-forward session (type: %s)", sessionID, session.Type())
	}

	return pfSession, nil
}

// ListExecSessions returns all exec sessions.
//
// Returns a slice of *ExecSession (may be empty).
//
// Thread-safe (uses RLock).
func (sm *SessionManager) ListExecSessions() []*ExecSession {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	var result []*ExecSession
	for _, session := range sm.sessions {
		if execSession, ok := session.(*ExecSession); ok {
			result = append(result, execSession)
		}
	}

	return result
}

// ListPortForwardSessions returns the port-forward sessions the manager runs
// itself; the owner returns the external ones.
//
// Returns a slice of *PortForwardSession (may be empty).
//
// Thread-safe (uses RLock).
func (sm *SessionManager) ListPortForwardSessions() []*PortForwardSession {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	var result []*PortForwardSession
	for id, session := range sm.sessions {
		if _, external := sm.external[id]; external {
			continue
		}
		if pfSession, ok := session.(*PortForwardSession); ok {
			result = append(result, pfSession)
		}
	}

	return result
}

// ===================================================================
// REAPER LIFECYCLE
// ===================================================================

// Start launches the background reaper goroutine. Idempotent:
//   - Second call while reaper is running: silent no-op.
//   - Call with nil cfg or nil logger: silent no-op (supports tests that
//     construct a bare SessionManager via NewSessionManager() and never
//     call Start).
//   - Call after a previous Stop: launches a new reaper (re-startable).
//
// Contract:
//   - Reaper is cancelled when either Stop() is called or the passed-in
//     ctx is cancelled (e.g. SIGTERM via runWithSignals).
//   - Safe under concurrent callers; first caller wins via stopMu.
//   - Serializes with any concurrent Stop() — if a Stop is in its Wait()
//     phase, this Start will block on stopMu until that Wait returns,
//     preventing a WaitGroup Add-vs-Wait race on reaperWG.
func (sm *SessionManager) Start(ctx context.Context, cfg *config.SessionsConfig, logger *logpkg.Logger) {
	if cfg == nil || logger == nil {
		return
	}

	sm.stopMu.Lock()
	defer sm.stopMu.Unlock()

	if sm.reaperCancel != nil {
		// Already running — no-op.
		return
	}
	// Under mu as well: ExecIdleTTL reads it from the callers' goroutines.
	sm.mu.Lock()
	sm.cfg = cfg
	sm.mu.Unlock()
	sm.logger = logger

	reaperCtx, cancel := context.WithCancel(ctx)
	sm.reaperCancel = cancel
	sm.reaperWG.Add(1)

	go sm.reapLoop(reaperCtx)

	logger.TypedInfof(logpkg.LogTypeSession,
		"SessionManager reaper started (interval=%s, exec-ttl=%s, pf-ttl=%s, pf-autoclose=%t)",
		cfg.ReaperInterval, cfg.ExecIdleTTL, cfg.PfIdleTTL, cfg.PfAutoCloseEnabled)
}

// Stop stops the reaper. Does NOT close sessions (Shutdown does that).
// Idempotent — safe to call multiple times, safe to call even if Start
// was never called, safe under concurrent callers.
//
// After Stop returns, Start can be called again to launch a fresh reaper
// (re-startable; useful in tests).
//
// Holds stopMu across cancel + Wait. This is deadlock-free because the
// reaper goroutine NEVER acquires stopMu — it only takes sm.mu (for
// collectReapCandidates RLock + Unregister Lock). Holding stopMu here
// blocks concurrent Start calls until Wait returns, which is what we want
// (prevents WaitGroup Add-vs-Wait race).
func (sm *SessionManager) Stop() {
	sm.stopMu.Lock()
	defer sm.stopMu.Unlock()

	if sm.reaperCancel == nil {
		return
	}
	cancel := sm.reaperCancel
	sm.reaperCancel = nil
	cancel()
	sm.reaperWG.Wait()
}
