// subscription_source.go holds a subscription's tie to its informer source:
// the handler registration (published by the event-loop goroutine, read by
// Unsubscribe) and the one-shot release of exactly the reference the
// subscription acquired (never a release by a regenerated key).
package subscription

import (
	"sync"

	"k8s.io/client-go/tools/cache"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

// sourceBinding is the source a subscription registered its event handler on,
// with the registration to remove at Unsubscribe and the handler itself — a
// source swap retires it (subscription_swap.go).
type sourceBinding struct {
	source     informer.Source
	reg        cache.ResourceEventHandlerRegistration
	handler    *subscriptionEventHandler
	removeOnce sync.Once
}

// sourceInformer is the bound source as a pooled informer.
func (b *sourceBinding) sourceInformer() (*informer.ManagedInformer, bool) {
	if b == nil {
		return nil, false
	}
	mi, ok := b.source.(*informer.ManagedInformer)
	return mi, ok && mi != nil
}

// remove detaches the handler, once, whoever calls first: Unsubscribe, or the
// event loop that bound it after Unsubscribe had already looked.
func (b *sourceBinding) remove() (err error) {
	if b == nil || b.source == nil || b.reg == nil {
		return nil
	}
	b.removeOnce.Do(func() { err = b.source.RemoveEventHandler(b.reg) })
	return err
}

// releaseOnce runs a release function at most once, from whichever caller
// gets there first (Unsubscribe, the zombie-teardown goroutine, a Subscribe
// that lost the race with Unsubscribe).
type releaseOnce struct {
	once sync.Once
	fn   func()
}

func (r *releaseOnce) run() {
	if r == nil || r.fn == nil {
		return
	}
	r.once.Do(r.fn)
}

// take claims the release without running it: ok when this call got it (no
// one ran or took it before), and the function to drop the reference in its
// own way (a source swap stops the left informer at once).
func (r *releaseOnce) take() (fn func(), ok bool) {
	if r == nil || r.fn == nil {
		return func() {}, false
	}
	r.once.Do(func() { ok = true })
	return r.fn, ok
}

// bindSource publishes the handler registration made on source. When the
// subscription was cancelled meanwhile, Unsubscribe may already have found no
// binding to remove, so the handler is removed here — otherwise it, and the
// subscription it holds, would live as long as a shared informer.
func (s *Subscription) bindSource(source informer.Source, reg cache.ResourceEventHandlerRegistration, handler *subscriptionEventHandler) {
	binding := &sourceBinding{source: source, reg: reg, handler: handler}
	s.binding.Store(binding)
	if s.ctx != nil && s.ctx.Err() != nil {
		_ = binding.remove()
	}
}

// boundSource returns the published registration, or nil before the event
// loop registered its handler.
func (s *Subscription) boundSource() *sourceBinding {
	return s.binding.Load()
}

// setRelease records how to drop the acquired informer reference. When the
// subscription was cancelled meanwhile (Unsubscribe ran before the acquisition
// finished, so it found nothing to release), the reference is dropped at once:
// otherwise nobody would ever release it.
func (s *Subscription) setRelease(fn func()) {
	handle := &releaseOnce{fn: fn}
	s.release.Store(handle)
	if s.ctx != nil && s.ctx.Err() != nil {
		handle.run()
	}
}

// releaseSource drops the acquired informer reference and the hold on the
// cluster's grants; idempotent and safe from concurrent
// callers.
func (s *Subscription) releaseSource() {
	s.release.Load().run()
	s.identity.releaseHold()
}
