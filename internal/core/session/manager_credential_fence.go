// manager_credential_fence.go fences sessions constructed across a remote
// cluster's credential rotation.
package session

import (
	"context"
	"errors"
	"sync"
	"time"
)

func (sm *SessionManager) ConfigureCredentialSessionCloseTimeout(timeout time.Duration) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.credentialSessionCloseTimeout = timeout
}

// CredentialSessionCloseTimeout is the bound of an exec / port-forward close
// tail after a credential change or a visibility closure.
func (sm *SessionManager) CredentialSessionCloseTimeout() time.Duration {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.credentialSessionCloseTimeout
}

// StopRejectedExec bounds rollback when a rotated credential invalidates an
// exec that has already started but has not yet entered the registry.
func (sm *SessionManager) StopRejectedExec(exec *ExecSession) error {
	sm.mu.RLock()
	timeout := sm.credentialSessionCloseTimeout
	sm.mu.RUnlock()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return exec.StopWithContext(ctx)
}

var ErrCredentialRotated = errors.New("cluster credential rotated during session creation")

// SessionAdmission starts before credential-bearing clients are resolved. Its
// Release must run after registration or failure, including request cancellation.
type SessionAdmission struct {
	manager   *SessionManager
	cluster   string
	startedAt time.Time
	released  bool // guarded by manager.mu
	once      sync.Once
}

type credentialSessionFence struct {
	cutoff       time.Time
	fenced       bool
	constructing int
	active       int
}

func (sm *SessionManager) BeginSessionAdmission(cluster string) *SessionAdmission {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	state := sm.credentialFences[cluster]
	if state == nil {
		state = &credentialSessionFence{}
		sm.credentialFences[cluster] = state
	}
	state.constructing++
	return &SessionAdmission{manager: sm, cluster: cluster, startedAt: time.Now()}
}

func (admission *SessionAdmission) Release() {
	if admission == nil {
		return
	}
	admission.once.Do(func() {
		sm := admission.manager
		sm.mu.Lock()
		defer sm.mu.Unlock()
		admission.released = true
		if state := sm.credentialFences[admission.cluster]; state != nil {
			state.constructing--
			sm.pruneCredentialFenceLocked(admission.cluster, state)
		}
	})
}

// FenceClusterSessions runs synchronously in the invalidation callback. The
// timestamp is taken under the same lock as Begin/Register, so even requests
// in the publish-to-callback gap are captured. New registrations stay blocked
// until the worker has invalidated pooled clients.
func (sm *SessionManager) FenceClusterSessions(cluster string) time.Time {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	cutoff := time.Now()
	state := sm.credentialFences[cluster]
	if state == nil {
		state = &credentialSessionFence{}
		sm.credentialFences[cluster] = state
	}
	if !cutoff.After(state.cutoff) {
		cutoff = state.cutoff.Add(time.Nanosecond)
	}
	state.cutoff = cutoff
	state.fenced = true
	return cutoff
}

// ReleaseClusterSessionFence permits post-rotation requests only after old
// pooled clients are gone. A newer invalidation cannot be cleared by an older
// reconcile pass.
func (sm *SessionManager) ReleaseClusterSessionFence(cluster string, cutoff time.Time) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	state := sm.credentialFences[cluster]
	if state == nil || !state.cutoff.Equal(cutoff) {
		return
	}
	state.fenced = false
	sm.pruneCredentialFenceLocked(cluster, state)
}

func (sm *SessionManager) validateSessionAdmissionLocked(admission *SessionAdmission) error {
	if admission == nil {
		return nil
	}
	if admission.manager != sm || admission.released {
		return ErrCredentialRotated
	}
	state := sm.credentialFences[admission.cluster]
	if state == nil || state.fenced || (!state.cutoff.IsZero() && !admission.startedAt.After(state.cutoff)) {
		return ErrCredentialRotated
	}
	return nil
}

// sessionAdmissionRevokedLocked reports whether a credential rotation already
// covers a registered session — the same test validateSessionAdmissionLocked
// applies at registration — while its finalization is still on the way. A
// session registered without a fence (not a remote cluster) is never revoked
// here. The caller must hold sm.mu.
func (sm *SessionManager) sessionAdmissionRevokedLocked(id string) bool {
	cluster, ok := sm.sessionFenceKeys[id]
	if !ok {
		return false
	}
	state := sm.credentialFences[cluster]
	return state == nil || state.fenced || (!state.cutoff.IsZero() && !sm.sessionStarts[id].After(state.cutoff))
}

func (sm *SessionManager) recordSessionAdmissionLocked(id string, admission *SessionAdmission) {
	if admission == nil {
		return
	}
	sm.sessionStarts[id] = admission.startedAt
	sm.sessionFenceKeys[id] = admission.cluster
	sm.credentialFences[admission.cluster].active++
}

func (sm *SessionManager) forgetSessionAdmissionLocked(id string) {
	cluster, ok := sm.sessionFenceKeys[id]
	if !ok {
		return
	}
	delete(sm.sessionStarts, id)
	delete(sm.sessionFenceKeys, id)
	if state := sm.credentialFences[cluster]; state != nil {
		state.active--
		sm.pruneCredentialFenceLocked(cluster, state)
	}
}

func (sm *SessionManager) pruneCredentialFenceLocked(cluster string, state *credentialSessionFence) {
	if !state.fenced && state.constructing == 0 && state.active == 0 {
		delete(sm.credentialFences, cluster)
	}
}
