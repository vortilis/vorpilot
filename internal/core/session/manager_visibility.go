// manager_visibility.go closes sessions whose cluster became invisible to the
// identity that created them (an extension's cluster visibility policy).
//
// Sessions outlive the RPC that created them, so an extension's visibility
// dispatcher cannot rely on request-time checks: on every policy change it
// asks the manager to close the exec sessions whose (cluster, creator) its
// predicate rejects. The manager holds no policy — the predicate decides; this
// file only records the creator identity and closes without blocking the
// dispatcher: removed from the registry and its close begun synchronously
// (input refused, output dropped), the rest of the close — a TTY shell's close
// grace, the cut, the wait for its workers — runs detached, bounded by the
// credential session close timeout. Sessions whose listener runs outside Scout
// are closed by their owner, which records their creators.
//
// Sessions created without an identity (no verified user, system paths) are
// never matched; embedded port-forwards carry none.
package session

import (
	"context"
	"sync"
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// DefaultCredentialSessionCloseTimeout bounds the wait for the workers of a
// session closed on a credential or visibility change, until an extension
// configures its own (ConfigureCredentialSessionCloseTimeout).
const DefaultCredentialSessionCloseTimeout = 5 * time.Second

// Owner is the verified identity a session was created by, as the request's
// context carried it: the user and its groups, unmapped (as the verified
// identity has them, before any caller credential maps them). A predicate
// decides by these alone; what they mean — an administrator, a visibility
// group — is its own policy.
type Owner struct {
	User   string
	Groups []string
}

// clone detaches Groups from the caller's slice (a context's slice must not be
// retained mutable).
func (o Owner) clone() Owner {
	o.Groups = append([]string(nil), o.Groups...)
	return o
}

// SessionScope is what a visibility predicate sees of one session. Groups are
// shared with the session: the predicate must not mutate them.
type SessionScope struct {
	ClusterID string
	Owner     Owner
}

// CloseExecSessionsWhere closes every registered exec session with an owner
// identity whose scope matches, and returns how many it closed.
//
// Never blocks on the sessions: each one is removed from the registry and its
// close begun before the call returns (SendExecInput / WatchExecOutput no
// longer find it, input is refused and output dropped); the rest of the close
// (ExecSession.StopWithContext) runs for all of them at once in a detached
// goroutine, bounded by the credential session close timeout. match runs
// outside the registry lock.
func (sm *SessionManager) CloseExecSessionsWhere(match func(SessionScope) bool) int {
	if sm == nil || match == nil {
		return 0
	}
	sm.mu.RLock()
	candidates := make([]*ExecSession, 0)
	for _, value := range sm.sessions {
		if exec, ok := value.(*ExecSession); ok && exec.owner.User != "" {
			candidates = append(candidates, exec)
		}
	}
	timeout := sm.credentialSessionCloseTimeout
	sm.mu.RUnlock()

	matched := make([]*ExecSession, 0)
	for _, exec := range candidates {
		if match(SessionScope{ClusterID: exec.ClusterName(), Owner: exec.owner}) {
			matched = append(matched, exec)
		}
	}
	if len(matched) == 0 {
		return 0
	}

	closing := make([]*ExecSession, 0, len(matched))
	sm.mu.Lock()
	for _, exec := range matched {
		if !sm.removeExecLocked(exec) {
			continue // closed meanwhile by someone else
		}
		closing = append(closing, exec)
	}
	sm.mu.Unlock()

	for _, exec := range closing {
		exec.beginClose(ExecCloseAccessChanged) // non-blocking: input refused, output dropped
	}
	if len(closing) > 0 {
		go sm.awaitClosedExecs(closing, timeout)
	}
	return len(closing)
}

// WithdrawExec is the bounded close of one exec session from a request path:
// it removes the session from the registry (only if this very session is
// registered under its ID) and stops it, waiting for its workers at most the
// credential session close timeout (ConfigureCredentialSessionCloseTimeout);
// it returns the context error when that wait ran out. The caller blocks for
// up to that timeout, so a remote cluster's executor that ignores cancellation
// cannot hold the request longer. Used by:
//   - CreateExecSession's post-registration visibility re-check (a session
//     found not admissible after registration);
//   - SendExecInput / WatchExecOutput refusing the owner of a session whose
//     cluster became hidden from it;
//   - the end of WatchExecOutput's output stream (client disconnect or
//     StreamGate visibility closure), which ends the session with it.
func (sm *SessionManager) WithdrawExec(exec *ExecSession) error {
	if exec == nil {
		return nil
	}
	sm.mu.Lock()
	removed := sm.removeExecLocked(exec)
	sm.mu.Unlock()
	err := sm.StopRejectedExec(exec)
	if removed {
		observeUnregister(string(exec.Type()), time.Since(exec.CreatedAt()).Seconds())
	}
	return err
}

// removeExecLocked drops exec from the registry if it is the session
// registered under its ID. The caller must hold sm.mu for writing.
func (sm *SessionManager) removeExecLocked(exec *ExecSession) bool {
	current, ok := sm.sessions[exec.ID()]
	if !ok || current != Session(exec) {
		return false
	}
	delete(sm.sessions, exec.ID())
	sm.forgetSessionAdmissionLocked(exec.ID())
	return true
}

// awaitClosedExecs is the detached, bounded tail of CloseExecSessionsWhere.
func (sm *SessionManager) awaitClosedExecs(closing []*ExecSession, timeout time.Duration) {
	if timeout <= 0 {
		timeout = DefaultCredentialSessionCloseTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	sm.stopMu.Lock()
	logger := sm.logger
	sm.stopMu.Unlock()
	errs := stopConcurrently(closing, func(exec *ExecSession) error { return exec.StopWithContext(ctx) })
	for i, exec := range closing {
		if err := errs[i]; err != nil && logger != nil {
			logger.TypedWithFields(logpkg.LogTypeSession, map[string]any{
				"session_id": exec.ID(), "cluster": exec.ClusterName(), "error": err.Error(),
			}).Warn("Exec session closed by a visibility change did not stop in time")
		}
		observeUnregister(string(exec.Type()), time.Since(exec.CreatedAt()).Seconds())
	}
}

// stopConcurrently runs stop for every item at once and returns its errors in
// the items' order. Closing a TTY exec session waits up to its close grace for
// the shell to end; closes run one after another would add those waits up, and
// the last ones would run out of a shared budget and be cut at once.
func stopConcurrently[T any](items []T, stop func(T) error) []error {
	errs := make([]error, len(items))
	var wg sync.WaitGroup
	for i, item := range items {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = stop(item)
		}()
	}
	wg.Wait()
	return errs
}
