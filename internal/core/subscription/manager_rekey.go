// manager_rekey.go — open subscriptions follow binding changes.
// When the bindings of a scope start naming another group of a caller (or the
// caller), the informer of the caller's identity widens; the subscription
// moves to it without closing the stream (subscription_swap.go). A narrower
// identity is left alone: the wider informer reads the same, and the next
// subscription takes the narrower key. Full identities never move.
//
// The access registry reports changes on an index's debounce goroutine; the
// work runs on goroutines of its own, a few at a time, one per subscription
// at a time (a change during a run makes it run once more).
package subscription

import (
	"context"
	"errors"
	"time"

	"vortilis.com/vorpilot/internal/kubernetes/access"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/observability/perf"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Results of a rekey — the result label of scout_subscription_rekeys_total
// (a namespace set counts its own moves as member_swapped).
const (
	rekeySwapped    = "swapped"
	rekeyKept       = "kept"
	rekeySuperseded = "superseded"
)

const (
	// rekeyWorkers bounds the subscriptions moved at once: a ClusterRoleBinding
	// change may widen every subscription of a cluster, each with a LIST.
	rekeyWorkers = 4
	// rekeyBackoffStart / rekeyBackoffMax pace the retries of a move that
	// could not be made now (the authorizer has not seen the binding yet, the
	// new informer did not sync).
	rekeyBackoffStart = time.Second
	rekeyBackoffMax   = 15 * time.Second
	// rekeySyncWait bounds the wait for the new informer's first list.
	rekeySyncWait = 30 * time.Second
)

// errRekeyNotReady: the new informer is in error — retried with backoff.
var errRekeyNotReady = errors.New("the informer of the new identity is in error")

func countRekey(result string) { perf.SubscriptionRekeys.WithLabelValues(result).Inc() }

// rekeyTarget is what a single-source subscription reads: the scope of its
// identity and, for a detail page, the object.
type rekeyTarget struct {
	namespace  string
	objectName string
}

// subjectsChanged (the registry's listener) starts a rekey of every open
// subscription of clusterID in the changed scope. It must not block.
func (sm *SubscriptionManager) subjectsChanged(clusterID string, change access.SubjectsChange) {
	namespaces := make(map[string]bool, len(change.Namespaces))
	for _, namespace := range change.Namespaces {
		namespaces[namespace] = true
	}
	sm.mutex.RLock()
	var affected []*Subscription
	for _, subscription := range sm.subscriptions {
		if subscription.clusterName != clusterID || subscription.ctx.Err() != nil {
			continue
		}
		if change.All || change.ClusterWide || subscription.touchesNamespaces(namespaces) {
			affected = append(affected, subscription)
		}
	}
	sm.mutex.RUnlock()
	for _, subscription := range affected {
		sm.scheduleRekey(subscription)
	}
}

// touchesNamespaces: the subscription reads one of namespaces — its own
// scope, or a member of its namespace set.
func (s *Subscription) touchesNamespaces(namespaces map[string]bool) bool {
	if target := s.rekeyTarget.Load(); target != nil && target.namespace != "" && namespaces[target.namespace] {
		return true
	}
	if set := s.namespaceSet.Load(); set != nil {
		for _, namespace := range set.Namespaces() {
			if namespaces[namespace] {
				return true
			}
		}
	}
	return false
}

// scheduleRekey runs rekeySubscription for subscription, one run at a time;
// a request during a run makes it run once more.
func (sm *SubscriptionManager) scheduleRekey(subscription *Subscription) {
	subscription.rekeyAgain.Store(true)
	if !subscription.rekeyRunning.CompareAndSwap(false, true) {
		return
	}
	go func() {
		for {
			for subscription.ctx.Err() == nil && subscription.rekeyAgain.Swap(false) {
				sm.rekeySubscription(subscription)
			}
			subscription.rekeyRunning.Store(false)
			if subscription.ctx.Err() != nil || !subscription.rekeyAgain.Load() ||
				!subscription.rekeyRunning.CompareAndSwap(false, true) {
				return
			}
		}
	}()
}

// rekeySubscription moves subscription to the informer of its widened
// identity, retrying with backoff within MaxErrorDuration.
func (sm *SubscriptionManager) rekeySubscription(subscription *Subscription) {
	if set := subscription.namespaceSet.Load(); set != nil {
		set.Rekey()
		return
	}
	target := subscription.rekeyTarget.Load()
	if target == nil {
		return // a source that does not move: Scout's own, full, failed, denied
	}
	deadline := time.Now().Add(sm.lifecycleConfig.Subscription.MaxErrorDuration)
	backoff := rekeyBackoffStart
	for subscription.ctx.Err() == nil {
		// A slot only for the attempt, never for the backoff: subscriptions
		// waiting for the authorizer must not hold up the others.
		sm.rekeySlots <- struct{}{}
		done := sm.tryRekey(subscription, target)
		<-sm.rekeySlots
		if done || time.Now().Add(backoff).After(deadline) {
			if !done {
				countRekey(rekeyKept)
			}
			return
		}
		select {
		case <-subscription.ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, rekeyBackoffMax)
	}
}

// tryRekey makes one attempt; true when nothing more is to be done (moved, or
// no move is needed).
func (sm *SubscriptionManager) tryRekey(subscription *Subscription, target *rekeyTarget) bool {
	current, _ := subscription.identity.currentIdentity()
	next, decision, err := sm.resolveIdentity(subscription.ctx, subscription.identity, target.namespace)
	if err != nil {
		return false
	}
	if !current.WidenedBy(next) {
		subscription.identity.setCurrent(current, decision.Generation)
		return true
	}
	mi, err := sm.acquireRekeyed(subscription, target, next)
	if err != nil {
		sm.logger.TypedWithFields(logpkg.LogTypeSubscription, map[string]any{
			"subscription_id": subscription.subscriptionID, "error": err.Error(),
		}).Debug("Informer identity change: the new informer is not ready; retrying")
		return false
	}
	if subscription.offerSwap(&sourceSwap{manager: sm, source: mi, identity: next, generation: decision.Generation}) {
		countRekey(rekeySuperseded)
	}
	return true
}

// acquireRekeyed takes the informer of identity for target and waits for its
// first list; one in error (the authorizer may not know the binding yet) is
// given back.
func (sm *SubscriptionManager) acquireRekeyed(subscription *Subscription, target *rekeyTarget, identity informer.Identity) (*informer.ManagedInformer, error) {
	caller := subscription.identity.callerContext(subscription.ctx)
	var mi *informer.ManagedInformer
	var err error
	if target.objectName != "" {
		mi, err = sm.informerPool.GetOrCreateObjectAs(caller, subscription.clusterName, subscription.resourceType,
			target.namespace, target.objectName, identity)
	} else {
		mi, err = sm.informerPool.GetOrCreateAs(caller, subscription.clusterName, subscription.resourceType,
			target.namespace, identity)
	}
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(subscription.ctx, rekeySyncWait)
	defer cancel()
	for !mi.HasSynced() || mi.IsInError() {
		if mi.IsInError() {
			_ = sm.informerPool.ReleaseInformerNow(mi)
			return nil, errRekeyNotReady
		}
		select {
		case <-ctx.Done():
			_ = sm.informerPool.ReleaseInformerNow(mi)
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return mi, nil
}

// checkRekeyRace: the bindings moved between computing the subscription's
// identity and recording it — recompute (review 2 of the plan, P2-2).
func (sm *SubscriptionManager) checkRekeyRace(subscription *Subscription, generation access.SubjectsGeneration) {
	registry := sm.callerRegistry()
	if registry == nil {
		return
	}
	if registry.SubjectsGenerationOf(subscription.clusterName) != generation {
		sm.scheduleRekey(subscription)
	}
}
