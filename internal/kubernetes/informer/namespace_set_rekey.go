// namespace_set_rekey.go — a member moves to the informer of its namespace's
// new identity in place: the bindings now name
// another group of the caller there (or the caller). No detach/attach — the
// rows of the namespace never leave the client, and a member whose new
// informer cannot be read now stays as it is.
//
// The new informer is first a candidate: acquired, not registered, outside
// members (reads still go to the old member), out of the error episode. A
// goroutine waits for its first list off run, and reports back to run with an
// operation; run alone promotes it: registers its forwarder (the replay of its
// cache reaches consumers, which drop what they already have by version),
// detaches the old member, sends a Delete only for what the old member
// delivered and the candidate does not hold, and gives the old informer back.
// The member hooks are not called: the namespace is served throughout.
package informer

import (
	"time"

	"vortilis.com/vorpilot/internal/observability/perf"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

const (
	// rekeyCandidateWait bounds the wait for a candidate's first list.
	rekeyCandidateWait = 30 * time.Second
	// rekeyRetryStart / rekeyRetryMax / rekeyRetries pace a member whose
	// candidate could not be promoted (not synced, refused — the authorizer
	// may not know the new binding yet).
	rekeyRetryStart = time.Second
	rekeyRetryMax   = 15 * time.Second
	rekeyRetries    = 8
)

// candidate is a member's informer of the new identity, waiting for run.
type candidate struct {
	namespace string
	identity  Identity
	mi        *ManagedInformer
	// replaces: the member it was taken for; run promotes it only while that
	// member is still the namespace's.
	replaces *setMember
	ready    bool
}

// Rekey asks the set to move each member whose namespace's identity widened
// (IdentityFor; Identity.WidenedBy). Asynchronous; nil-safe.
func (s *NamespaceSetInformer) Rekey() {
	if s == nil || s.opts.IdentityFor == nil {
		return
	}
	s.opsMu.Lock()
	s.pendingRekey = true
	s.opsMu.Unlock()
	s.signal()
}

// takeRekeyOps returns and clears the pending rekey request and the
// candidates their waiters reported.
func (s *NamespaceSetInformer) takeRekeyOps() (rekey bool, reported []*candidate) {
	s.opsMu.Lock()
	defer s.opsMu.Unlock()
	rekey, reported = s.pendingRekey, s.reported
	s.pendingRekey, s.reported = false, nil
	return rekey, reported
}

// report hands a waited-for candidate back to run; after teardown nobody
// will take it, so it is given back here.
func (s *NamespaceSetInformer) report(c *candidate) {
	s.opsMu.Lock()
	if s.tornDown {
		s.opsMu.Unlock()
		_ = s.pool.ReleaseInformerNow(c.mi)
		return
	}
	s.reported = append(s.reported, c)
	s.opsMu.Unlock()
	s.signal()
}

// runRekey (run) promotes the reported candidates, then starts one for each
// member whose identity widened.
func (s *NamespaceSetInformer) runRekey() {
	rekey, reported := s.takeRekeyOps()
	for _, c := range reported {
		s.promote(c)
	}
	if !rekey {
		return
	}
	for _, namespace := range s.Namespaces() {
		s.startCandidate(namespace)
	}
}

// startCandidate (run) takes the informer of namespace's identity when it
// widens the member's, and waits for it off run.
func (s *NamespaceSetInformer) startCandidate(namespace string) {
	if s.closed.Load() {
		return
	}
	s.membersMu.RLock()
	member := s.members[namespace]
	s.membersMu.RUnlock()
	if member == nil || s.rekeying[namespace] {
		return
	}
	next, err := s.opts.IdentityFor(namespace)
	if err != nil || !member.identity.WidenedBy(next) {
		delete(s.rekeyAttempts, namespace)
		return
	}
	mi, err := s.pool.GetOrCreateAs(s.memberCtx(), s.opts.ClusterName, s.opts.ResourceType, namespace, next)
	if err != nil {
		s.retryLater(namespace)
		return
	}
	s.rekeying[namespace] = true
	c := &candidate{namespace: namespace, identity: next, mi: mi, replaces: member}
	go s.awaitCandidate(c)
}

// awaitCandidate waits for c's first list, then reports it to run.
func (s *NamespaceSetInformer) awaitCandidate(c *candidate) {
	deadline := time.After(rekeyCandidateWait)
	for !s.closed.Load() {
		if c.mi.IsInError() {
			break
		}
		if c.mi.HasSynced() {
			c.ready = true
			break
		}
		select {
		case <-deadline:
			s.report(c)
			return
		case <-s.done:
			s.report(c)
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
	s.report(c)
}

// promote (run) makes c the member of its namespace, or gives it back.
func (s *NamespaceSetInformer) promote(c *candidate) {
	delete(s.rekeying, c.namespace)
	s.membersMu.RLock()
	current := s.members[c.namespace]
	s.membersMu.RUnlock()
	if !c.ready || s.closed.Load() || current != c.replaces || c.mi.IsInError() {
		_ = s.pool.ReleaseInformerNow(c.mi)
		if current == c.replaces && !s.closed.Load() {
			s.retryLater(c.namespace)
		}
		return
	}
	member := &setMember{namespace: c.namespace, mi: c.mi, perf: c.mi.perfCounters(), identity: c.identity, sent: make(map[string]sentRef)}
	forwarder := &memberForwarder{set: s, member: member}
	forwarder.replaying.Store(true)
	reg, err := c.mi.AddEventHandlerWithRegistration(forwarder)
	forwarder.replaying.Store(false)
	if err != nil {
		_ = s.pool.ReleaseInformerNow(c.mi)
		s.retryLater(c.namespace)
		return
	}
	member.reg = reg
	delete(s.rekeyAttempts, c.namespace)
	// The keys alone: a member's objects are keyed namespace/name, as sent is
	// (no decode of the new member's cache).
	held := make(map[string]struct{})
	for _, key := range c.mi.ListCachedKeys() {
		held[key] = struct{}{}
	}
	s.membersMu.Lock()
	s.members[c.namespace] = member
	s.membersMu.Unlock()
	s.handOver(c.replaces, member, held)
	if c.replaces.reg != nil {
		_ = c.replaces.mi.RemoveEventHandler(c.replaces.reg)
	}
	_ = s.pool.ReleaseInformerNow(c.replaces.mi)
	perf.SubscriptionRekeys.WithLabelValues("member_swapped").Inc()
	s.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{
		"cluster": s.opts.ClusterName, "resourceType": s.opts.ResourceType, "kind": string(c.identity.Kind),
	}).Info("Namespace set: member moved to the informer of its new identity")
}

// handOver (run) stops the old member's delivery and deletes, for the
// consumers, what it delivered and the new member's cache does not hold.
func (s *NamespaceSetInformer) handOver(old, next *setMember, held map[string]struct{}) {
	s.fwdMu.Lock()
	defer s.fwdMu.Unlock()
	old.detached = true
	for key, ref := range old.sent {
		if _, still := held[key]; still {
			continue
		}
		if _, sent := next.sent[key]; sent {
			continue
		}
		s.deliverDeleteToAll(old, ref.tombstone())
	}
	old.sent = nil
	s.updateEpisode()
}

// retryLater (run) asks for namespace's rekey again after a backoff, a
// bounded number of times; the count resets once the member moves or needs
// no move.
func (s *NamespaceSetInformer) retryLater(namespace string) {
	attempt := s.rekeyAttempts[namespace]
	if attempt >= rekeyRetries {
		delete(s.rekeyAttempts, namespace)
		return
	}
	s.rekeyAttempts[namespace] = attempt + 1
	delay := rekeyRetryStart << attempt
	if delay > rekeyRetryMax {
		delay = rekeyRetryMax
	}
	time.AfterFunc(delay, s.Rekey)
}

// releaseReported (teardown) gives back the candidates run will never
// promote; later reports release their own (report).
func (s *NamespaceSetInformer) releaseReported() {
	s.opsMu.Lock()
	s.tornDown = true
	reported := s.reported
	s.reported = nil
	s.opsMu.Unlock()
	for _, c := range reported {
		_ = s.pool.ReleaseInformerNow(c.mi)
	}
}
