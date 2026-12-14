// Package session — manager_reaper.go
//
// Central TTL reaper for SessionManager. Single background
// goroutine. Scans registered sessions on every tick and Unregisters those
// exceeding their idle TTL (exec) or idle TTL AND probe-grace (port-forward,
// when auto-close enabled).
//
// Concurrency:
//   - reapLoop takes NO locks besides what reapOnce takes.
//   - reapOnce uses a snapshot-then-act pattern (matches CloseSessionsForCluster):
//     collect candidate IDs under sm.mu.RLock, then call Unregister (which
//     acquires sm.mu.Lock) OUTSIDE the RLock.
//   - reapLoop NEVER takes stopMu (only sm.mu); this invariant is what makes
//     Stop's stopMu-held reaperWG.Wait() deadlock-free.
//
// Scope: no typed ERROR event — clients see a session disappear.
//
// Legacy embedded PF notification remains
// hook+drain based. External (remote) PF bypasses that path: the reaper hands
// it to its owner's finalizer, whose attachment writer owns the
// bounded terminal notification. Exec sessions close as any close does — a
// TTY shell gets the close grace to end (exec_close.go) — and a sweep closes
// all of them at once, so the graces do not add up while Stop waits for the
// sweep.
package session

import (
	"context"
	"strings"
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// reapReason labels why a session was reaped. Attached to log lines so
// operators can distinguish "idle timeout" from "probe grace exceeded".
type reapReason string

const (
	reapReasonIdleTimeout         reapReason = "idle_timeout"
	reapReasonHealthGraceExceeded reapReason = "health_grace_exceeded"
)

// reapCandidate bundles a session with its reap reason for atomic logging.
type reapCandidate struct {
	id       string
	session  Session
	reason   reapReason
	external bool // finalized by the owner of external sessions
}

// reapLoop is the single background goroutine launched by Start(). It exits
// cleanly on ctx.Done() (Stop() or parent cancellation). Passes ctx to
// reapOnce so the drain-sleep between notify and Unregister can
// short-circuit on SIGTERM.
func (sm *SessionManager) reapLoop(ctx context.Context) {
	defer sm.reaperWG.Done()

	ticker := time.NewTicker(sm.cfg.ReaperInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sm.reapOnce(ctx)
		}
	}
}

// reapOnce executes a single reap sweep. Unexported so tests can call
// directly without ticker timing.
//
// Snapshot-then-act: collectReapCandidates takes only sm.mu.RLock; Unregister
// (which takes sm.mu.Lock + session.Stop) happens AFTER the RLock is
// released. This matches the CloseSessionsForCluster precedent.
//
// For PF candidates, invoke sm.notifyHook OUTSIDE sm.mu
// (snapshot hook + drainDelay under a single RLock, release, then call). On
// ctx.Done during the drain the sweep aborts mid-loop — any remaining
// candidates will be force-closed by SessionManager.Shutdown() on SIGTERM,
// so partial progress is safe.
func (sm *SessionManager) reapOnce(ctx context.Context) {
	candidates := sm.collectReapCandidates(time.Now())
	if len(candidates) == 0 {
		return
	}

	// Snapshot legacy embedded-PF notification settings. Both the hook and the
	// external owner's finalizer are invoked only after releasing sm.mu.
	sm.mu.RLock()
	hook := sm.notifyHook
	var drainDelay time.Duration
	if sm.cfg != nil {
		drainDelay = sm.cfg.ReapDrainDelay
	}
	sm.mu.RUnlock()

	reapedByReason := make(map[reapReason]int, 2)

	var execs []reapCandidate
	for _, c := range candidates {
		if _, isExec := c.session.(*ExecSession); isExec && !c.external {
			execs = append(execs, c)
			continue
		}
		reaped, keepGoing := sm.reapCandidate(ctx, c, hook, drainDelay)
		if !keepGoing {
			return
		}
		if reaped {
			reapedByReason[c.reason]++
		}
	}
	// At once: each TTY session may wait its close grace for the shell.
	unregistered := stopConcurrently(execs, func(c reapCandidate) error {
		return sm.unregisterWithContext(context.Background(), c.id, false, ExecCloseIdle)
	})
	for i, err := range unregistered {
		if sm.reaped(execs[i], err) {
			reapedByReason[execs[i].reason]++
		}
	}

	for reason, n := range reapedByReason {
		sm.logger.TypedInfof(logpkg.LogTypeSession,
			"session-reaper: reaped %d sessions (reason=%s)", n, reason)
		// Observe reap counts for metrics. Hook is a fast
		// atomic counter add per the package-var INVARIANT.
		observeReaped(string(reason), n)
	}
}

func (sm *SessionManager) reapCandidate(
	ctx context.Context,
	c reapCandidate,
	hook func(Session, string),
	drainDelay time.Duration,
) (bool, bool) {
	if c.external {
		result := sm.finalizeExternal(c.id, FinalizeReasonReaper)
		return result.Started, true
	}
	if c.session.Type() == SessionTypePortForward && hook != nil {
		hook(c.session, string(c.reason))
		if drainDelay > 0 {
			select {
			case <-time.After(drainDelay):
			case <-ctx.Done():
				return false, false
			}
		}
	}
	return sm.reaped(c, sm.Unregister(c.id)), true
}

// reaped reports whether the sweep's Unregister of c closed it. A session
// closed meanwhile (not found) is a benign race; any other error is logged.
func (sm *SessionManager) reaped(c reapCandidate, err error) bool {
	if err == nil {
		return true
	}
	if !strings.Contains(err.Error(), "not found") {
		sm.logger.TypedErrorf(logpkg.LogTypeSession,
			"session-reaper: failed to unregister %s (type=%s, reason=%s): %v",
			c.id, c.session.Type(), c.reason, err)
	}
	return false
}

// collectReapCandidates snapshots the session map under RLock and returns
// the list of sessions currently eligible for reap.
//
// A type switch is used (rather than adding reap-eligibility to the Session
// interface) because reap rules depend on per-type config fields
// (ExecIdleTTL vs PfIdleTTL+PfAutoCloseEnabled+PfHealthGraceProbes) which
// don't generalize cleanly behind a single interface method without leaking
// config types into the session package. This matches the type-switch
// pattern at CloseSessionsForCluster.
func (sm *SessionManager) collectReapCandidates(now time.Time) []reapCandidate {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	out := make([]reapCandidate, 0, 8)
	for id, s := range sm.sessions {
		switch sess := s.(type) {
		case *ExecSession:
			if candidate, ok := sm.execReapCandidate(id, sess, now); ok {
				out = append(out, candidate)
			}
		case *PortForwardSession:
			if candidate, ok := sm.portForwardReapCandidate(id, sess); ok {
				out = append(out, candidate)
			}
		}
	}
	return out
}

func (sm *SessionManager) execReapCandidate(id string, sess *ExecSession, now time.Time) (reapCandidate, bool) {
	if sm.cfg.ExecIdleTTL <= 0 || now.Sub(sess.LastActivity()) <= sm.cfg.ExecIdleTTL {
		return reapCandidate{}, false
	}
	return reapCandidate{id: id, session: sess, reason: reapReasonIdleTimeout}, true
}

func (sm *SessionManager) portForwardReapCandidate(id string, sess *PortForwardSession) (reapCandidate, bool) {
	if !sm.cfg.PfAutoCloseEnabled || sm.cfg.PfIdleTTL <= 0 {
		return reapCandidate{}, false
	}
	if !sess.IsReapEligible(sm.cfg.PfIdleTTL, int64(sm.cfg.PfHealthGraceProbes)) {
		return reapCandidate{}, false
	}
	reason := reapReasonIdleTimeout
	if sm.cfg.PfHealthGraceProbes > 0 && sess.ConsecutiveProbeErrors() >= int64(sm.cfg.PfHealthGraceProbes) {
		reason = reapReasonHealthGraceExceeded
	}
	return reapCandidate{
		id: id, session: sess, reason: reason, external: sm.isExternalLocked(id),
	}, true
}
