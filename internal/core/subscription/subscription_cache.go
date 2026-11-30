// subscription_cache.go reads a subscription's own informer cache — the
// objects its caller's informer listed, i.e. what the caller
// may see. Metrics and endpoint fan-out deliver through it: a
// fan-out triggered by data Scout reads with its own credential (the metrics
// aggregators, metrics-server, the endpoint enricher) reaches a subscription
// only for objects this cache holds, and carries the object from this cache.
package subscription

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

// cacheView is how fan-out sees a subscription's own cache: the lookup of its
// informer source — a function, so the cache a revive swaps in, or the member
// a namespace set routes the key to, is always the one read.
type cacheView struct {
	lookup func(key string) (any, bool)
	// exists answers "is key cached" without decoding (a compact
	// cache decodes on lookup); nil — fall back to lookup (test views).
	exists func(key string) bool
}

// cacheViewOf is the view of an informer source's cache.
func cacheViewOf(source informer.Source) *cacheView {
	return &cacheView{lookup: source.GetCachedObject, exists: source.Exists}
}

// cachedObject returns key ("namespace/name", or "name" for cluster-scoped
// kinds) from this subscription's own informer cache, or nil when the cache is
// not published yet, does not hold the object, or holds a non-Unstructured one.
// Safe from any goroutine: ownCache is atomic and the source read-locks its
// cache.
func (s *Subscription) cachedObject(key string) *unstructured.Unstructured {
	object, ok := s.cachedValue(key)
	if !ok {
		return nil
	}
	resource, _ := object.(*unstructured.Unstructured)
	return resource
}

// cacheHolds reports whether this subscription's own informer cache holds key.
// It runs per pod metric on every poll: it reads the key only.
func (s *Subscription) cacheHolds(key string) bool {
	view := s.ownCache.Load()
	if view == nil {
		return false
	}
	if view.exists != nil {
		return view.exists(key)
	}
	_, ok := s.cachedValue(key)
	return ok
}

func (s *Subscription) cachedValue(key string) (any, bool) {
	view := s.ownCache.Load()
	if view == nil || view.lookup == nil {
		return nil, false
	}
	return view.lookup(key)
}
