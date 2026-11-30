// shared_decode.go — one decode of a stored object for every reader of the
// same event. client-go runs each handler on its own listener
// goroutine, so the subscriptions of one informer each decoded the same
// compact object for the same event: N subscriptions, N copies of a ~64 KB
// Unstructured. The decode is remembered on the compact object itself, weakly:
// readers that come while one of them still holds the result get it, and once
// the last lets go the GC frees it — the cache keeps only a ~40 B memo.
//
// Only for readers that never write to what they get (StoredObjectHandler's
// contract): the result is shared with the other subscriptions.
package informer

import (
	"sync"
	"weak"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/cache"
)

// decodeMemo is one decode of a compact object. ref and failed are written
// inside once.Do and read only after it returns — Once orders them.
type decodeMemo struct {
	once   sync.Once
	ref    weak.Pointer[unstructured.Unstructured]
	failed bool
}

// memoDecode is the memo's decode; a test replaces it with one that panics.
var memoDecode = (*compactObject).unstructured

// SharedDecode is what DecodedShared gives a reader.
type SharedDecode struct {
	// Object is the decoded object, shared and read-only, a tombstone keeping
	// its wrapper; nil (a tombstone's Obj nil) when the object fails to decode.
	Object interface{}
	// Decoded: this call decoded it; otherwise it got another reader's decode
	// (or, with Object nil, another reader's failure).
	Decoded bool
	// Collected: the remembered decode had been collected, and this call
	// replaced it.
	Collected bool
}

// Failed reports a decode that failed: no object, or a tombstone without one.
func (d SharedDecode) Failed() bool {
	if tombstone, ok := d.Object.(cache.DeletedFinalStateUnknown); ok {
		return tombstone.Obj == nil
	}
	return d.Object == nil
}

// DecodedShared decodes a stored object (or a tombstone of one) for a reader
// that only reads it, sharing one decode with every other reader that comes
// while the decode is alive. Anything else is returned as it is.
func DecodedShared(obj interface{}) SharedDecode {
	switch o := obj.(type) {
	case *compactObject:
		u, decoded, collected := o.sharedUnstructured()
		out := SharedDecode{Decoded: decoded, Collected: collected}
		if u != nil {
			out.Object = u
		}
		return out
	case cache.DeletedFinalStateUnknown:
		if !IsStored(o.Obj) {
			return SharedDecode{Object: obj}
		}
		inner := DecodedShared(o.Obj)
		o.Obj = inner.Object
		inner.Object = o
		return inner
	}
	return SharedDecode{Object: obj}
}

// sharedUnstructured is the decode every concurrent reader shares. A failure
// is remembered too: the bytes decode the same way every time, so nobody
// retries them. When the remembered decode has been collected, the memo is
// replaced once; a reader that loses even the replacement's decode to the GC
// decodes alone — never a loop.
func (c *compactObject) sharedUnstructured() (u *unstructured.Unstructured, decoded, collected bool) {
	memo := c.memo.Load()
	if memo == nil {
		fresh := &decodeMemo{}
		if c.memo.CompareAndSwap(nil, fresh) {
			memo = fresh
		} else {
			memo = c.memo.Load()
		}
	}
	if u, decoded, alive := memo.get(c); alive {
		return u, decoded, false
	}
	fresh := &decodeMemo{}
	if c.memo.CompareAndSwap(memo, fresh) {
		collected = true
		memo = fresh
	} else {
		memo = c.memo.Load()
	}
	if u, decoded, alive := memo.get(c); alive {
		return u, decoded, collected
	}
	u, err := memoDecode(c)
	if err != nil {
		return nil, true, collected
	}
	return u, true, collected
}

// get returns the memo's decode, decoding it if no one has: decoded when this
// call did — the decoder keeps its strong reference, so the GC cannot take the
// result before it returns. alive is false only when the decode succeeded and
// has since been collected. failed is set before decoding and cleared on
// success, so a panicking decode leaves the memo failed rather than empty.
func (m *decodeMemo) get(c *compactObject) (u *unstructured.Unstructured, decoded, alive bool) {
	m.once.Do(func() {
		decoded = true
		m.failed = true
		if result, err := memoDecode(c); err == nil {
			m.ref, m.failed = weak.Make(result), false
			u = result
		}
	})
	if decoded {
		return u, true, true
	}
	if m.failed {
		return nil, false, true
	}
	if u = m.ref.Value(); u != nil {
		return u, false, true
	}
	return nil, false, false
}
