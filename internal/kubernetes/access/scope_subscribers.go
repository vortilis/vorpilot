// scope_subscribers.go — who follows a Scope: Subscribe callbacks, each on a
// goroutine of its own, and whose they are. A subscriber knows its caller's
// user: a personal layer is followed while one of its user's
// subscribers is, and changes of a layer reach only that user's subscribers.
package access

import (
	"context"
	"sync"
)

// subscriber runs one Subscribe callback on its own goroutine: notifications
// coalesce into one pending kick, calls of one subscriber never overlap, and a
// slow subscriber (a stream send hitting its timeout) holds back no other
// user: the caller it follows for ("" for Scout's own credential and for a
// subscriber without a caller).
type subscriber struct {
	kick     chan struct{}
	done     chan struct{}
	stopOnce sync.Once
	user     string
}

func (sub *subscriber) stop() { sub.stopOnce.Do(func() { close(sub.done) }) }

// Subscribe is SubscribeAs without a caller: it follows the groups set's
// evaluation only.
func (s *Scope) Subscribe(fn func()) (cancel func()) {
	return s.SubscribeAs(context.Background(), fn)
}

// SubscribeAs registers fn, called with no lock held whenever the evaluation,
// a pin, or the personal layer of the caller in ctx changes — on a goroutine
// of its own, never two calls at once; changes that arrive while it runs
// coalesce into one more call. The returned cancel is idempotent and ends the
// goroutine.
//
// Callers read the scope before subscribing; a scope left with no evaluation in
// between (a stale mark, a reset, the idle drop, a result handed out but not
// installed) starts one, whose install calls fn — the answer read is then not
// served on until the TTL. So does the caller's layer.
func (s *Scope) SubscribeAs(ctx context.Context, fn func()) (cancel func()) {
	user := s.subscriberUser(ctx)
	sub := &subscriber{kick: make(chan struct{}, 1), done: make(chan struct{}), user: user}
	s.mu.Lock()
	id := s.nextSubID
	s.nextSubID++
	readAgain := false
	if s.stopped {
		sub.stop()
	} else {
		s.subscribers[id] = sub
		if s.eval == nil && (s.inFlight == nil || s.inFlight.epoch != s.epoch) {
			s.startLocked(context.Background(), false)
		}
		if layer := s.layers[user]; layer != nil {
			readAgain = s.layerUnansweredLocked(layer)
		}
		// Followed now: the deadlines that apply change (scope_retry.go).
		s.scheduleFollowersLocked(user)
	}
	s.mu.Unlock()
	if readAgain {
		notify([]*subscriber{sub})
	}
	go func() {
		for {
			select {
			case <-sub.done:
				return
			case <-sub.kick:
				fn()
			}
		}
	}()
	return func() {
		s.mu.Lock()
		delete(s.subscribers, id)
		s.scheduleFollowersLocked(user)
		s.mu.Unlock()
		sub.stop()
	}
}

// scheduleFollowersLocked re-arms the timers whose deadlines depend on who
// follows: the scope's and user's layer's. Requires s.mu.
func (s *Scope) scheduleFollowersLocked(user string) {
	s.scheduleLocked()
	if layer := s.layers[user]; layer != nil {
		s.scheduleLayerLocked(layer)
	}
}

// subscriberUser is the caller in ctx when it belongs to this scope; "" for
// Scout's own credential, without a caller, or for a caller of another groups
// set.
func (s *Scope) subscriberUser(ctx context.Context) string {
	if s.registry.callers == nil {
		return ""
	}
	key, _, user, ok := s.registry.callers.CallerIdentity(ctx)
	if !ok || key != s.key.identity {
		return ""
	}
	return user
}

func (s *Scope) subscriberList() []*subscriber {
	out := make([]*subscriber, 0, len(s.subscribers))
	for _, sub := range s.subscribers {
		out = append(out, sub)
	}
	return out
}

// subscribersOfLocked returns the subscribers following for user. Requires s.mu.
func (s *Scope) subscribersOfLocked(user string) []*subscriber {
	var out []*subscriber
	for _, sub := range s.subscribers {
		if sub.user == user {
			out = append(out, sub)
		}
	}
	return out
}

// followedLocked reports whether some subscriber follows for user. Requires s.mu.
func (s *Scope) followedLocked(user string) bool {
	for _, sub := range s.subscribers {
		if sub.user == user {
			return true
		}
	}
	return false
}

// notify kicks every subscriber; it never blocks.
func notify(subscribers []*subscriber) {
	for _, sub := range subscribers {
		select {
		case sub.kick <- struct{}{}:
		default: // a call is already pending: it reads the newest state
		}
	}
}
