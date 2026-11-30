// source.go defines Source — the read side an informer consumer works with
// (subscriptions, metrics aggregators), so a consumer can be served by one
// pooled ManagedInformer or by a set of them behind one face.
package informer

import "k8s.io/client-go/tools/cache"

// Source is what a consumer needs from an informer: sync and error state,
// removable event handlers, and reads of the cache. *ManagedInformer is the
// single-informer implementation.
//
// Every read returns objects the caller's own informer listed — the identity
// rule: a consumer reads only what its Source holds.
type Source interface {
	// HasSynced reports whether the cache finished its initial list.
	HasSynced() bool
	// IsInError reports whether the source is in an error episode (see the
	// ErrorAwareEventHandler contract).
	IsInError() bool
	// AddEventHandlerWithRegistration registers handler; client-go replays the
	// objects already cached as Add. ErrorAware handlers registered during an
	// error episode get a catch-up OnError.
	AddEventHandlerWithRegistration(handler EventHandler) (cache.ResourceEventHandlerRegistration, error)
	// RemoveEventHandler detaches a handler by the registration returned above.
	RemoveEventHandler(registration cache.ResourceEventHandlerRegistration) error
	// ListCachedObjects returns deep copies of every cached object.
	ListCachedObjects() []interface{}
	// GetCachedObject returns a copy of the cached object at key
	// ("namespace/name", or "name" for cluster-scoped kinds), owned by the
	// caller (a compact cache decodes, every implementation copies).
	GetCachedObject(key string) (interface{}, bool)
	// Exists reports whether key is cached, decoding and copying nothing — for
	// per-event "is it still there" checks.
	Exists(key string) bool
	// GetCachedFieldByKey deep-copies one nested field of the object at key.
	GetCachedFieldByKey(key string, fields ...string) (any, bool, error)
}

var _ Source = (*ManagedInformer)(nil)
