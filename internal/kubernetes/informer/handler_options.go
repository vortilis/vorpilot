// handler_options.go — what a handler asks client-go for at registration.
// A handler that gains nothing from the periodic resync — the
// stored object delivered again as old and new — declines it: from the first
// resync check after its registration, client-go sends it neither the resync
// nor a relist's Replaced update with an unchanged resourceVersion, and an
// informer none of whose handlers wants a resync skips the pass altogether
// (each resync of a pod handler decoded and copied every cached pod,
// scout_event_object_copies_total{stage="resync"}).
package informer

import (
	"time"

	"k8s.io/client-go/tools/cache"
	"k8s.io/utils/ptr"
)

// ResyncDecliner is implemented by event handlers that may decline the resync.
// DeclinesResync is asked once per registration (revive and a subscription's
// source swap register again and ask again), so its answer must not change
// over the handler's life. Declining is for handlers whose OnUpdate(x, x)
// changes nothing and that need no periodic repair of state they lose
// elsewhere: what the resync redelivers is then only ever wasted work. A
// decliner still gets an update with an unchanged resourceVersion now and
// then — client-go starts every listener as syncing until its first resync
// check (up to the resync period after each registration: a subscription, a
// swap, a revive) — so OnUpdate(x, x) must stay a no-op.
//
// The contract this relies on: every stored form keeps
// metadata.resourceVersion (compactMeta, a projection, trimForList). client-go
// treats an update whose old and new share a resourceVersion as a resync and
// withholds it from such handlers, so a form without it would hide every real
// update from them.
type ResyncDecliner interface {
	EventHandler
	DeclinesResync() bool
}

// handlerOptions is what handler is registered with: the informer's default
// resync unless it declines.
func handlerOptions(handler EventHandler) cache.HandlerOptions {
	if decliner, ok := handler.(ResyncDecliner); ok && decliner.DeclinesResync() {
		return cache.HandlerOptions{ResyncPeriod: ptr.To(time.Duration(0))}
	}
	return cache.HandlerOptions{}
}

// attachHandler registers handler's bridge on inner, the one place the four
// registration paths (AddEventHandler, AddEventHandlerWithRegistration and
// both halves of revive) go through, so they cannot ask for different options.
func (mi *ManagedInformer) attachHandler(inner cache.SharedIndexInformer, handler EventHandler, dispatch *dispatchGeneration) (cache.ResourceEventHandlerRegistration, error) {
	return inner.AddEventHandlerWithOptions(bridgeForGeneration(handler, dispatch, mi.perfCounters()), handlerOptions(handler))
}
