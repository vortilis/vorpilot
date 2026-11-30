// scope_retry.go — an evaluation with failed reviews, and when a scope or a
// layer evaluates again.
//
// A review that fails (a transport error, a timeout, a credential window, a
// review slot not reached) is not an answer: the namespace's last known state
// is carried over from the previous evaluation instead of serving it as
// Unknown, which would drop it from open lists. A carried state lives at most
// CarryTTL (2 × RefreshTTL) from when it was seen, and never across a newer
// stale mark of its namespace or of the whole set. An evaluation that could
// not read its baseline or the namespace list keeps the previous evaluation,
// under the same per-entry rules.
//
// Each scope and each layer has explicit deadlines (retrySchedule) on one
// timer, armed for the earliest one that applies to whether it is followed:
// followed → refreshAt (the TTL refresh, pins dropped), retryAt (a fast retry
// of a partial or failed evaluation, pins kept) and carriedExpiry; not
// followed → idleAt (the idle drop) and carriedExpiry. A deadline is used up
// when its action starts, not when a run succeeds, so failing runs never
// follow one another without a pause. Fast retries follow RetryBackoff, at
// most len(RetryBackoff) per RefreshTTL window; after that the TTL refresh is
// the retry. A timeout of the whole evaluation and an authentication failure
// are not retried fast.
package access

import (
	"context"
	"errors"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"vortilis.com/vorpilot/internal/observability/perf"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// knownState: when a namespace's state was last seen — the stale count its
// run started at and the time it was installed. A carried entry keeps the
// values of the evaluation that saw it.
type knownState struct {
	seq     int64
	at      time.Time
	carried bool
	// objectAt: when the namespace's object was last read — kept apart, as a
	// failed GET alone carries only the object (the rules answered).
	objectAt time.Time
}

// evalHealth is what failed in an evaluation. Written while it is computed
// (failed under inspectAll's lock), read-only once it is installed.
type evalHealth struct {
	// failed: candidates whose review failed — not an answer.
	failed map[string]bool
	// objectFailed: candidates whose rules answered but whose object could not
	// be read — the state is an answer, the object is not.
	objectFailed map[string]bool
	// whole: the baseline review or the namespace list failed, so states the
	// view derives from them are not answers either.
	whole bool
	// slow: the evaluation's deadline ran out, or a review failed on
	// authentication — not retried fast.
	slow bool
}

func (h *evalHealth) partial() bool { return h.whole || len(h.failed) > 0 || len(h.objectFailed) > 0 }

// objectFailure: the namespace's rules answered, only its GET failed.
type objectFailure struct{ err error }

func (f objectFailure) Error() string { return "namespace object: " + f.err.Error() }
func (f objectFailure) Unwrap() error { return f.err }

// recordFailure marks namespace failed by err (only its object, for an
// objectFailure). Requires the caller's lock on the evaluation (inspectAll's
// resultsMu).
func (h *evalHealth) recordFailure(namespace string, err error) {
	if authFailure(err) {
		h.slow = true
	}
	var object objectFailure
	if errors.As(err, &object) {
		if h.objectFailed == nil {
			h.objectFailed = make(map[string]bool)
		}
		h.objectFailed[namespace] = true
		return
	}
	if h.failed == nil {
		h.failed = make(map[string]bool)
	}
	h.failed[namespace] = true
}

// errEvaluationSlow marks an evaluation that answered for none of the
// namespaces because it ran out of time or a review was refused: a retry soon
// would fail the same way (slowFailure).
var errEvaluationSlow = errors.New("the reviews ran out of time or were refused")

// incompleteError is errEvaluationIncomplete for an evaluation with health,
// keeping whether it was slow.
func incompleteError(health evalHealth) error {
	if health.slow {
		return fmt.Errorf("%w: %w", errEvaluationIncomplete, errEvaluationSlow)
	}
	return errEvaluationIncomplete
}

// authFailure: retrying soon cannot help (a refused or expired sign-in).
func authFailure(err error) bool {
	return err != nil && (apierrors.IsUnauthorized(err) || apierrors.IsForbidden(err))
}

// retrySchedule holds the deadlines of a scope or a layer. Guarded by Scope.mu.
type retrySchedule struct {
	refreshAt     time.Time
	retryAt       time.Time
	carriedExpiry time.Time
	idleAt        time.Time
	// windowStart / fastUsed: the RefreshTTL window of fast retries and how
	// many it has used.
	windowStart time.Time
	fastUsed    int
}

// next is the earliest deadline that applies; zero when none does.
func (r *retrySchedule) next(followed bool) time.Time {
	var at time.Time
	pick := func(t time.Time) {
		if !t.IsZero() && (at.IsZero() || t.Before(at)) {
			at = t
		}
	}
	pick(r.carriedExpiry)
	if followed {
		pick(r.refreshAt)
		pick(r.retryAt)
	} else {
		pick(r.idleAt)
	}
	return at
}

// noteOutcome sets retryAt after a result: none for a clean one, the next
// backoff step for a partial or failed one while the window has steps left.
func (r *retrySchedule) noteOutcome(cfg Config, partial, slow bool, now time.Time) {
	r.retryAt = time.Time{}
	if !partial || slow {
		return
	}
	if r.windowStart.IsZero() || !now.Before(r.windowStart.Add(cfg.RefreshTTL)) {
		r.windowStart, r.fastUsed = now, 0
	}
	if r.fastUsed < len(cfg.RetryBackoff) {
		r.retryAt = now.Add(cfg.RetryBackoff[r.fastUsed])
		r.fastUsed++
	}
}

// carriedExpiryOf is the earliest moment a carried entry of eval stops being
// served; zero when it carries none.
func carriedExpiryOf(eval *evaluation, carryTTL time.Duration) time.Time {
	var at time.Time
	if eval.keptWhole {
		at = eval.seenAt.Add(carryTTL)
	}
	for _, known := range eval.known {
		if !known.carried {
			continue
		}
		if expiry := known.at.Add(carryTTL); at.IsZero() || expiry.Before(at) {
			at = expiry
		}
	}
	return at
}

// prepareLocked readies a computed evaluation for install. It stamps what
// was seen, carries the last known state of failed namespaces from s.eval and,
// when the evaluation could not read its baseline or the namespace list,
// returns a derivation of s.eval to keep instead (derived=true). Runs before
// unpinCoveredLocked, which would drop the marks it checks. Requires s.mu.
func (s *Scope) prepareLocked(run *evalRun, eval *evaluation, now time.Time) (prepared *evaluation, derived bool) {
	stampKnown(eval, run.staleSeq, now)
	prev := s.eval
	if prev == nil || eval.view.Problem != "" {
		return eval, false
	}
	if eval.health.whole && s.globalMarkSeq <= prev.runSeq {
		if kept := s.deriveLocked(prev, now); kept != nil {
			kept.health = evalHealth{whole: true, slow: eval.health.slow}
			return kept, true
		}
		return eval, false
	}
	if carried := s.carryLocked(eval, prev, now); carried > 0 {
		perf.AccessScopeCarriedNamespaces.WithLabelValues("group").Add(float64(carried))
	}
	return eval, false
}

// stampKnown records, in a computed evaluation, when each answered namespace
// was seen. An evaluation built without its baseline or list answers nothing
// it could later carry.
func stampKnown(eval *evaluation, runSeq int64, now time.Time) {
	eval.runSeq, eval.seenAt = runSeq, now
	eval.known = make(map[string]knownState, len(eval.view.Namespaces))
	if eval.health.whole {
		return
	}
	for _, access := range eval.view.Namespaces {
		if access.State == StateUnknown || eval.health.failed[access.Name] {
			continue
		}
		seen := knownState{seq: runSeq, at: now, objectAt: now}
		if eval.health.objectFailed[access.Name] {
			seen.objectAt = time.Time{}
		}
		eval.known[access.Name] = seen
	}
}

// keepPreviousLocked: a failed run keeps the current evaluation, as a
// derivation under the carry rules — what may no longer be served turns
// Unknown, and with nothing left to keep the evaluation goes. True when
// subscribers have something new to read. Requires s.mu.
func (s *Scope) keepPreviousLocked(now time.Time) bool {
	if s.eval == nil {
		return false
	}
	kept := s.deriveLocked(s.eval, now)
	if kept == nil {
		s.eval = nil
		s.generation++
		return true
	}
	kept.health = evalHealth{whole: true}
	return s.installDerivedLocked(kept)
}

// carryable reports whether a state seen as known may still be served for
// namespace at now: not older than CarryTTL, no newer stale mark of the
// namespace or of the whole set. Requires s.mu.
func (s *Scope) carryable(namespace string, known knownState, now time.Time) bool {
	if !now.Before(known.at.Add(s.registry.cfg.CarryTTL)) || s.globalMarkSeq > known.seq {
		return false
	}
	mark, marked := s.unpin[namespace]
	return !marked || mark <= known.seq
}

// objectCarryable: may the object last read at known.objectAt still be
// served — the carry rules, by the object's own age. Requires s.mu.
func (s *Scope) objectCarryable(namespace string, known knownState, now time.Time) bool {
	return !known.objectAt.IsZero() && s.carryable(namespace, knownState{seq: known.seq, at: known.objectAt}, now)
}

// carryLocked copies into next, for each namespace whose review failed, the
// state prev knew — keeping next's own decorations (Shared, FromContext,
// Hinted) — and, where only the object could not be read, prev's object
// beside the fresh state. prev is never written: it is read without the lock.
// Returns how many were carried. Requires s.mu.
func (s *Scope) carryLocked(next, prev *evaluation, now time.Time) int {
	if len(next.health.failed) == 0 && len(next.health.objectFailed) == 0 {
		return 0
	}
	byName := make(map[string]NamespaceAccess, len(prev.view.Namespaces))
	for _, access := range prev.view.Namespaces {
		byName[access.Name] = access
	}
	carried := 0
	for i := range next.view.Namespaces {
		access := &next.view.Namespaces[i]
		known, ok := prev.known[access.Name]
		old, listed := byName[access.Name]
		if !ok || !listed {
			continue
		}
		switch {
		case next.health.failed[access.Name] && s.carryable(access.Name, known, now):
			access.State, access.Object = old.State, old.Object
			next.rules[access.Name] = prev.rules[access.Name]
			next.incomplete[access.Name] = prev.incomplete[access.Name]
			known.carried = true
			next.known[access.Name] = known
		case next.health.objectFailed[access.Name] && old.Object != nil && s.objectCarryable(access.Name, known, now):
			fresh, answered := next.known[access.Name]
			if !answered {
				continue
			}
			access.Object = old.Object
			fresh.objectAt = known.objectAt
			next.known[access.Name] = fresh
		default:
			continue
		}
		carried++
	}
	return carried
}

// deriveLocked is prev with every entry that may no longer be served turned
// Unknown (CarryTTL, newer marks; an object by its own age): a new object,
// prev is never written. An evaluation with nothing to judge entry by entry —
// no candidates, a Problem, one built without its baseline — is kept whole for
// as long as one entry would be. nil when nothing is left to keep. Counted in
// AccessScopeCarriedNamespaces. Requires s.mu.
func (s *Scope) deriveLocked(prev *evaluation, now time.Time) *evaluation {
	next := newEvaluation(prev.view, len(prev.view.Namespaces))
	next.view.Namespaces = make([]NamespaceAccess, len(prev.view.Namespaces))
	next.runSeq, next.seenAt = prev.runSeq, prev.seenAt
	next.known = make(map[string]knownState, len(prev.known))
	copy(next.view.Namespaces, prev.view.Namespaces)
	if len(prev.known) == 0 {
		if !s.wholeCarryable(prev, now) {
			return nil
		}
		for name, rules := range prev.rules {
			next.rules[name] = rules
			next.incomplete[name] = prev.incomplete[name]
		}
		next.keptWhole = true
		return next
	}
	for i := range next.view.Namespaces {
		access := &next.view.Namespaces[i]
		known, ok := prev.known[access.Name]
		if !ok || !s.carryable(access.Name, known, now) {
			access.State, access.Object = StateUnknown, (*unstructured.Unstructured)(nil)
			continue
		}
		if !s.objectCarryable(access.Name, known, now) {
			access.Object = nil
		}
		known.carried = true
		next.known[access.Name] = known
		next.rules[access.Name] = prev.rules[access.Name]
		next.incomplete[access.Name] = prev.incomplete[access.Name]
	}
	if len(next.known) == 0 {
		return nil
	}
	perf.AccessScopeCarriedNamespaces.WithLabelValues("group").Add(float64(len(next.known)))
	return next
}

// wholeCarryable: may an evaluation kept whole (nothing known entry by entry)
// still be served — not older than CarryTTL, no newer mark of every
// namespace. Requires s.mu.
func (s *Scope) wholeCarryable(eval *evaluation, now time.Time) bool {
	return !eval.seenAt.IsZero() && now.Before(eval.seenAt.Add(s.registry.cfg.CarryTTL)) && s.globalMarkSeq <= eval.runSeq
}

// installDerivedLocked serves a derivation of the current evaluation: no
// fresh review happened, so pins and clearPinsPending stay, no stale mark is
// covered and refreshAt does not move. True when subscribers have something
// new to read. Requires s.mu.
func (s *Scope) installDerivedLocked(eval *evaluation) bool {
	changed := s.eval == nil || !sameView(s.eval.view, eval.view)
	if changed {
		s.generation++
	}
	eval.view.Generation = s.generation
	s.eval = eval
	return changed
}

// noteResultLocked updates the schedule after a run landed: eval installed (or
// kept instead), nil for a failed run (err). carriedExpiry always follows the
// evaluation now served, so a later install never loses an earlier expiry.
// Requires s.mu.
func (s *Scope) noteResultLocked(eval *evaluation, err error, now time.Time) {
	cfg := s.registry.cfg
	if err != nil {
		s.retry.noteOutcome(cfg, true, slowFailure(err), now)
	} else {
		s.retry.noteOutcome(cfg, eval.health.partial(), eval.health.slow, now)
		if eval.health.partial() {
			s.logPartialLocked(eval, now)
		}
	}
	if s.retry.refreshAt.IsZero() {
		// Nothing installed yet: the TTL refresh is the retry once the fast
		// ones run out, as the TTL was before.
		s.retry.refreshAt = now.Add(cfg.RefreshTTL)
	}
	s.retry.carriedExpiry = time.Time{}
	if s.eval != nil {
		s.retry.carriedExpiry = carriedExpiryOf(s.eval, cfg.CarryTTL)
	}
}

// slowFailure: a failed run that a retry soon would not fix — a refused
// sign-in, or the evaluation's own deadline.
func slowFailure(err error) bool {
	return authFailure(err) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errEvaluationSlow)
}

// logPartialLocked: one line per partial evaluation, at most once per
// RefreshTTL per scope. Requires s.mu.
func (s *Scope) logPartialLocked(eval *evaluation, now time.Time) {
	if !s.partialLoggedAt.IsZero() && now.Before(s.partialLoggedAt.Add(s.registry.cfg.RefreshTTL)) {
		return
	}
	s.partialLoggedAt = now
	carried := 0
	for _, known := range eval.known {
		if known.carried {
			carried++
		}
	}
	s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": s.clusterID, "failed": len(eval.health.failed), "carried": carried,
		"baseline_or_list_failed": eval.health.whole, "next_retry": s.retry.retryAt,
	}).Warn("Access scope: some reviews failed; known states carried over, retrying")
}

// scheduleLocked arms the scope's timer for its earliest applicable deadline,
// or stops it. A no-op once stopped. Requires s.mu.
func (s *Scope) scheduleLocked() {
	if s.stopped {
		return
	}
	s.timer = s.retry.arm(s.timer, len(s.subscribers) > 0, s.onTimer)
}

// arm replaces timer with one for the earliest deadline that applies, nil when
// none does. A retry that came due while nobody followed is dropped: there was
// nobody to retry for.
func (r *retrySchedule) arm(timer *time.Timer, followed bool, fire func()) *time.Timer {
	if timer != nil {
		timer.Stop()
	}
	if !followed && !r.retryAt.IsZero() && !time.Now().Before(r.retryAt) {
		r.retryAt = time.Time{}
	}
	at := r.next(followed)
	if at.IsZero() {
		return nil
	}
	return time.AfterFunc(time.Until(at), fire)
}

// onTimer acts on the deadlines that have passed — each is used up as its
// action starts — and arms the timer for the next one.
func (s *Scope) onTimer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	now := time.Now()
	passed := func(t time.Time) bool { return !t.IsZero() && !now.Before(t) }
	carriedDue := passed(s.retry.carriedExpiry)
	if len(s.subscribers) == 0 {
		if passed(s.retry.idleAt) || carriedDue {
			// Nobody listens: drop the evaluation and the pins it carried instead of
			// refreshing; the next use evaluates afresh. Hints live in the Registry.
			s.eval = nil
			s.pinned = make(map[gvrKey]struct{})
			s.retry.idleAt, s.retry.carriedExpiry, s.retry.refreshAt = time.Time{}, time.Time{}, time.Time{}
		}
		s.scheduleLocked()
		return
	}
	var subscribers []*subscriber
	if carriedDue {
		// What expired turns Unknown now; the run below looks again.
		if s.keepPreviousLocked(now) {
			subscribers = s.subscriberList()
		}
		s.retry.carriedExpiry = time.Time{}
		if s.eval != nil {
			s.retry.carriedExpiry = carriedExpiryOf(s.eval, s.registry.cfg.CarryTTL)
		}
	}
	refreshDue := passed(s.retry.refreshAt)
	retryDue := passed(s.retry.retryAt)
	switch {
	case refreshDue:
		s.retry.refreshAt = now.Add(s.registry.cfg.RefreshTTL)
		s.retry.retryAt = time.Time{}
		// The pins go with the next installed run — this one, or the one in
		// flight — even if this one fails or is overtaken.
		s.clearPinsPending = true
		if s.inFlight == nil {
			s.startLocked(context.Background(), true)
		}
	case retryDue || carriedDue:
		s.retry.retryAt = time.Time{}
		if s.inFlight == nil {
			s.startLocked(context.Background(), false)
		}
	}
	s.scheduleLocked()
	if len(subscribers) > 0 {
		go notify(subscribers)
	}
}
