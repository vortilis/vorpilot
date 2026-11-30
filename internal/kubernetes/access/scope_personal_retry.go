// scope_personal_retry.go — a personal layer's failed reviews and when it
// evaluates again: the rules of scope_retry.go, for a layer.
//
// A layer's personal namespace whose review failed keeps the state the layer
// last knew, under the same bounds as the set's (CarryTTL; no newer binding
// mark of the namespace or of every layer). A layer whose baseline failed
// without a ClusterRoleBinding — a whole failure — and a failed run keep the
// previous result, entry by entry; so does the baseline, by its own age.
//
// The layer's deadlines are the set's, on the layer's timer, with "followed"
// meaning its user follows. A due refresh or retry of a layer with a result
// evaluates it in the background for that result's composition (names, crb,
// truncated) — with the user and groups the layer keeps, so no binding event
// creates or evaluates a layer for someone who is not here; a layer without a
// result only wakes its user's subscribers, whose reads evaluate it.
package access

import (
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"vortilis.com/vorpilot/internal/observability/perf"
)

// stampLayerKnown records when each answered personal namespace, and the
// baseline, were seen. A result whose baseline failed answers nothing it could
// later carry.
func stampLayerKnown(result *personalResult, now time.Time) {
	result.known = make(map[string]knownState, len(result.personal))
	if result.health.whole {
		return
	}
	seen := knownState{seq: result.markSeq, at: now, objectAt: now}
	for _, access := range result.personal {
		if access.State == StateUnknown || result.health.failed[access.Name] {
			continue
		}
		entry := seen
		if result.health.objectFailed[access.Name] {
			entry.objectAt = time.Time{}
		}
		result.known[access.Name] = entry
	}
	if result.baselineKnown {
		result.baselineSeen = seen
	}
}

// layerObjectCarryable: may the object last read at known.objectAt still be
// served in the layer. Requires s.mu.
func (s *Scope) layerObjectCarryable(layer *personalLayer, namespace string, known knownState, now time.Time) bool {
	return !known.objectAt.IsZero() && s.layerCarryable(layer, namespace, knownState{seq: known.seq, at: known.objectAt}, now)
}

// layerCarryable is carryable for a layer: its binding marks, its CarryTTL.
// namespace "" is the baseline, which only a mark of every layer ends.
// Requires s.mu.
func (s *Scope) layerCarryable(layer *personalLayer, namespace string, known knownState, now time.Time) bool {
	if known.at.IsZero() || !now.Before(known.at.Add(s.registry.cfg.CarryTTL)) || layer.globalMarkSeq > known.seq {
		return false
	}
	if namespace == "" {
		return true
	}
	mark, marked := layer.unpin[namespace]
	return !marked || mark <= known.seq
}

// prepareLayerLocked readies a computed result for install, as prepareLocked
// does for the set's: failed personal namespaces carry prev's state, a whole
// failure keeps a derivation of prev (derived=true) — only for the same
// composition, or a read asking for the new one would start a run on every
// read. Requires s.mu.
func (s *Scope) prepareLayerLocked(layer *personalLayer, result *personalResult, now time.Time) (*personalResult, bool) {
	stampLayerKnown(result, now)
	prev := layer.result
	if prev == nil || !prev.matches(result.names, result.crb, result.truncated) {
		return result, false
	}
	if result.health.whole && layer.globalMarkSeq <= prev.markSeq {
		// With nothing left to keep, the new result's states (read without the
		// baseline) say more than a layer that says nothing.
		if kept, anyKnown := s.deriveLayerLocked(layer, prev, now); anyKnown {
			kept.seq = result.seq // this run's answer: keep what was known
			kept.health = evalHealth{whole: true, slow: result.health.slow}
			return kept, true
		}
		return result, false
	}
	if carried := s.carryLayerLocked(layer, result, prev, now); carried > 0 {
		perf.AccessScopeCarriedNamespaces.WithLabelValues("personal").Add(float64(carried))
	}
	return result, false
}

// carryLayerLocked copies into next, for each personal namespace whose review
// failed, the state prev knew, and where only the object could not be read,
// prev's object beside the fresh state. prev is never written. Requires s.mu.
func (s *Scope) carryLayerLocked(layer *personalLayer, next, prev *personalResult, now time.Time) int {
	if len(next.health.failed) == 0 && len(next.health.objectFailed) == 0 {
		return 0
	}
	carried := 0
	for i := range next.personal {
		access := &next.personal[i]
		known, ok := prev.known[access.Name]
		old, listed := prev.personalEntry(access.Name)
		if !ok || !listed {
			continue
		}
		switch {
		case next.health.failed[access.Name] && s.layerCarryable(layer, access.Name, known, now):
			access.State, access.Object = old.State, old.Object
			next.rules[access.Name] = prev.rules[access.Name]
			known.carried = true
			next.known[access.Name] = known
		case next.health.objectFailed[access.Name] && old.Object != nil && s.layerObjectCarryable(layer, access.Name, known, now):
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

// deriveLayerLocked is prev with every entry that may no longer be served
// turned Unknown and an expired baseline dropped: a new object. With nothing
// known left (anyKnown=false) it is a layer that says nothing — the set's
// answer stands everywhere. Requires s.mu.
func (s *Scope) deriveLayerLocked(layer *personalLayer, prev *personalResult, now time.Time) (next *personalResult, anyKnown bool) {
	derived := *prev
	next = &derived
	next.personal = make([]NamespaceAccess, len(prev.personal))
	copy(next.personal, prev.personal)
	next.rules = make(map[string]ruleSet, len(prev.rules))
	next.known = make(map[string]knownState, len(prev.known))
	for i := range next.personal {
		access := &next.personal[i]
		known, ok := prev.known[access.Name]
		if !ok || !s.layerCarryable(layer, access.Name, known, now) {
			access.State, access.Object = StateUnknown, (*unstructured.Unstructured)(nil)
			continue
		}
		if !s.layerObjectCarryable(layer, access.Name, known, now) {
			access.Object = nil
		}
		known.carried = true
		next.known[access.Name] = known
		next.rules[access.Name] = prev.rules[access.Name]
	}
	next.baselineSeen = knownState{}
	if prev.baselineKnown && s.layerCarryable(layer, "", prev.baselineSeen, now) {
		next.baselineSeen = prev.baselineSeen
		next.baselineSeen.carried = true
	} else {
		next.baseline, next.baselineKnown = nil, false
	}
	perf.AccessScopeCarriedNamespaces.WithLabelValues("personal").Add(float64(len(next.known)))
	return next, len(next.known) > 0 || next.baselineKnown
}

// installDerivedLayerLocked serves a derivation of the layer's result: pins,
// clearPinsPending, marks and refreshAt stay — no fresh review happened. True
// when the user's subscribers have something new to read. Requires s.mu.
func (s *Scope) installDerivedLayerLocked(layer *personalLayer, kept *personalResult) bool {
	changed := layer.result == nil || !samePersonal(layer.result, kept)
	if changed {
		s.generation++
	}
	layer.result = kept
	return changed
}

// keepLayerLocked: a failed run keeps the layer's result under the carry
// rules — with nothing known left, as a layer that says nothing, so its user
// reads the set's answer rather than an error. Requires s.mu.
func (s *Scope) keepLayerLocked(layer *personalLayer, now time.Time) bool {
	if layer.result == nil {
		return false
	}
	kept, _ := s.deriveLayerLocked(layer, layer.result, now)
	kept.health = evalHealth{whole: true}
	return s.installDerivedLayerLocked(layer, kept)
}

// noteLayerResultLocked updates the layer's schedule after a run: result
// installed (or kept instead), nil for a failed run (err). Requires s.mu.
func (s *Scope) noteLayerResultLocked(layer *personalLayer, result *personalResult, err error, now time.Time) {
	cfg := s.registry.cfg
	if err != nil {
		layer.retry.noteOutcome(cfg, true, slowFailure(err), now)
	} else {
		layer.retry.noteOutcome(cfg, result.health.partial(), result.health.slow, now)
	}
	if layer.retry.refreshAt.IsZero() {
		layer.retry.refreshAt = now.Add(cfg.RefreshTTL)
	}
	layer.retry.carriedExpiry = time.Time{}
	if layer.result != nil {
		layer.retry.carriedExpiry = layerCarriedExpiry(layer.result, cfg.CarryTTL)
	}
}

// layerCarriedExpiry is the earliest moment a carried entry of result (or its
// carried baseline) stops being served; zero when it carries none.
func layerCarriedExpiry(result *personalResult, carryTTL time.Duration) time.Time {
	at := carriedExpiryOf(&evaluation{known: result.known}, carryTTL)
	if result.baselineSeen.carried {
		if expiry := result.baselineSeen.at.Add(carryTTL); at.IsZero() || expiry.Before(at) {
			at = expiry
		}
	}
	return at
}

// scheduleLayerLocked arms the layer's timer for its earliest applicable
// deadline, or stops it. A no-op once the scope stopped or the layer went.
// Requires s.mu.
func (s *Scope) scheduleLayerLocked(layer *personalLayer) {
	if s.stopped || layer.removed {
		return
	}
	layer.timer = layer.retry.arm(layer.timer, s.followedLocked(layer.user), func() { s.onLayerTimer(layer) })
}

// onLayerTimer acts on the layer's deadlines that have passed, each used up as
// its action starts: a layer its user no longer follows goes once idle (the
// next read builds a new one); a followed one with a result evaluates again in
// the background — a refresh drops its pins with the next result — and one
// without a result wakes its user's subscribers.
func (s *Scope) onLayerTimer(layer *personalLayer) {
	s.mu.Lock()
	if layer.removed || s.stopped {
		s.mu.Unlock()
		return
	}
	now := time.Now()
	passed := func(t time.Time) bool { return !t.IsZero() && !now.Before(t) }
	carriedDue := passed(layer.retry.carriedExpiry)
	if !s.followedLocked(layer.user) {
		if passed(layer.retry.idleAt) || carriedDue {
			s.removeLayerLocked(layer)
		} else {
			s.scheduleLayerLocked(layer)
		}
		s.mu.Unlock()
		return
	}
	wake := false
	if carriedDue {
		wake = s.keepLayerLocked(layer, now)
		layer.retry.carriedExpiry = time.Time{}
		if layer.result != nil {
			layer.retry.carriedExpiry = layerCarriedExpiry(layer.result, s.registry.cfg.CarryTTL)
		}
	}
	if s.takeLayerDeadlineLocked(layer, now, carriedDue) {
		if result := layer.result; result == nil {
			wake = true
		} else if layer.inFlight == nil {
			s.startLayerLocked(layer, result.names, result.crb, result.truncated)
		}
	}
	var subscribers []*subscriber
	if wake {
		subscribers = s.subscribersOfLocked(layer.user)
	}
	s.scheduleLayerLocked(layer)
	s.mu.Unlock()
	notify(subscribers)
}

// takeLayerDeadlineLocked uses up a passed refresh or retry of a followed
// layer (or the carried expiry just acted on); true when the layer should
// evaluate again. A refresh asks the next result to drop the pins. Requires
// s.mu.
func (s *Scope) takeLayerDeadlineLocked(layer *personalLayer, now time.Time, carriedDue bool) bool {
	passed := func(t time.Time) bool { return !t.IsZero() && !now.Before(t) }
	switch {
	case passed(layer.retry.refreshAt):
		// The result stays fresh for readers while the refresh runs, as the
		// set's does; a run in flight counts as the refresh (one run, not two).
		layer.retry.refreshAt = now.Add(s.registry.cfg.RefreshTTL)
		layer.retry.retryAt = time.Time{}
		layer.clearPinsPending = true
		return true
	case passed(layer.retry.retryAt) || carriedDue:
		layer.retry.retryAt = time.Time{}
		return true
	}
	return false
}

// personalEntry is result's entry for a personal namespace.
func (r *personalResult) personalEntry(namespace string) (NamespaceAccess, bool) {
	for _, access := range r.personal {
		if access.Name == namespace {
			return access, true
		}
	}
	return NamespaceAccess{}, false
}
