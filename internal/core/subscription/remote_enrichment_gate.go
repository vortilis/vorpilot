// Package subscription - remote_enrichment_gate.go
//
// remoteEnrichmentGate decides whether the subscriptions of a remote cluster
// (one an extension serves through the remote provider) get the background
// enrichers. Those enrichers read the cluster as its base identity — on a
// remote cluster, that connection's own access identity — so they work
// exactly as on a direct cluster once the remote side grants that identity
// read access, and only then. The gate asks the cluster once (may the identity
// list pods across the cluster? — every enricher's informer is cluster-wide
// pods or reads alongside them) and keeps the answer for a TTL:
//   - a remote cluster whose identity may not read is served without
//     enrichment at once, instead of every acquire waiting on refused informers;
//   - once the remote side grants read access, subscriptions opened later than
//     the TTL get enrichment without a Scout restart.
//
// A failed review (connection down, API error) is kept for a tenth of the TTL:
// the subscription is served without enrichment, and the subscriptions and
// reconnects that follow do not each wait out the review timeout again on a
// cluster that is not answering. Concurrent asks for one cluster share a review.
package subscription

import (
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// remoteEnrichmentFailureShare: a failed review is kept for TTL/share.
const remoteEnrichmentFailureShare = 10

type remoteEnrichmentAnswer struct {
	allowed bool
	err     error // the failed review's error; allowed is then false
	expires time.Time
}

type remoteEnrichmentGate struct {
	// review answers for one cluster; nil disables enrichment for remote clusters.
	review func(cluster string) (allowed bool, err error)
	// ttl is read on every store, so it follows a configuration set after
	// the gate was built.
	ttl func() time.Duration
	now func() time.Time

	flight  singleflight.Group
	mu      sync.Mutex
	answers map[string]remoteEnrichmentAnswer
}

func newRemoteEnrichmentGate(review func(string) (bool, error), ttl func() time.Duration) *remoteEnrichmentGate {
	return &remoteEnrichmentGate{review: review, ttl: ttl, now: time.Now, answers: make(map[string]remoteEnrichmentAnswer)}
}

// allowed reports whether cluster's own access identity may serve the
// enrichers; err is the review failure (allowed is then false), also while it
// is cached.
func (g *remoteEnrichmentGate) allowed(cluster string) (bool, error) {
	if g == nil || g.review == nil {
		return false, nil
	}
	if answer, ok := g.cached(cluster); ok {
		return answer.allowed, answer.err
	}
	value, _, _ := g.flight.Do(cluster, func() (any, error) {
		allowed, err := g.review(cluster)
		answer := remoteEnrichmentAnswer{allowed: allowed && err == nil, err: err}
		g.store(cluster, answer)
		return answer, nil
	})
	answer := value.(remoteEnrichmentAnswer)
	return answer.allowed, answer.err
}

func (g *remoteEnrichmentGate) cached(cluster string) (remoteEnrichmentAnswer, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	answer, ok := g.answers[cluster]
	if !ok || !g.now().Before(answer.expires) {
		return remoteEnrichmentAnswer{}, false
	}
	return answer, true
}

// store records an answer — a failure for a share of the TTL — and drops
// expired ones, so clusters that went away do not accumulate.
func (g *remoteEnrichmentGate) store(cluster string, answer remoteEnrichmentAnswer) {
	ttl := g.ttl()
	if answer.err != nil {
		ttl /= remoteEnrichmentFailureShare
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	for name, kept := range g.answers {
		if !now.Before(kept.expires) {
			delete(g.answers, name)
		}
	}
	answer.expires = now.Add(ttl)
	g.answers[cluster] = answer
}
