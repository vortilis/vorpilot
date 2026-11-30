// handler_copy.go — what an event handler gets of a stored object. By default
// its own copy: a compact object decoded to Unstructured, a pod
// decoded straight into *corev1.Pod for a TypedPodHandler. A
// StoredObjectHandler takes the immutable compact object itself and decodes
// what it sends, when it sends it: a subscription buffering the
// replay of a synced informer during its initial send holds pointers into the
// cache, not a second decoded copy of the list.
package informer

import (
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/cache"
)

// TypedPodHandler is implemented by event handlers that take pods as
// *corev1.Pod (the metrics aggregators): a compact cached pod is
// decoded straight into the type for them (~5 µs, against ~33 µs to
// Unstructured plus their own conversion back), from a NamespaceSet too.
// They must still accept *unstructured.Unstructured and tombstones
// of either: the kill switch stores it, and a NamespaceSet's synthetic Delete
// of an object it no longer holds carries only its metadata.
type TypedPodHandler interface {
	EventHandler
	WantsTypedPods()
}

// StoredObjectHandler is implemented by event handlers that take a compact
// cached object as it is, shared with the store and every other such handler.
// The contract: never write to it — not through meta.Accessor's
// setters either — and decode it (Decoded, or DecodedShared for a reader that
// only reads) before reading anything but its metadata or handing it on. What
// DecodedShared returns is shared with the other readers of the event:
// it must not be written to either, nested maps and slices
// included. Any other stored form (Unstructured with the kill switch,
// projections) still arrives as the handler's own copy, so the handler must
// accept both. The one handler that hands a compact object on undecoded is a
// NamespaceSet's member forwarder, and only through deliverAdd / deliverUpdate
// / deliverDelete — each consumer gets its own form.
type StoredObjectHandler interface {
	EventHandler
	WantsStoredObjects()
}

// handlerCopy is the object handler gets: its own copy, typed for a
// TypedPodHandler when the stored object is a compact pod; the stored compact
// object itself for a StoredObjectHandler. copied reports a decode or copy
// (scout_event_object_copies_total).
func handlerCopy(handler EventHandler, obj interface{}) (out interface{}, copied bool) {
	if _, stored := handler.(StoredObjectHandler); stored && IsStored(obj) {
		return obj, false
	}
	if _, typed := handler.(TypedPodHandler); typed {
		if pod := typedPodCopy(obj); pod != nil {
			return pod, true
		}
	}
	if obj == nil {
		return nil, false
	}
	return deepCopyObject(obj), true
}

// typedPodCopy decodes a compact pod (or a tombstone of one) into *corev1.Pod;
// nil for anything else.
func typedPodCopy(obj interface{}) interface{} {
	switch o := obj.(type) {
	case *compactObject:
		if o.Kind != "Pod" {
			return nil
		}
		if pod := podFrom(o); pod != nil {
			return pod
		}
	case cache.DeletedFinalStateUnknown:
		if inner := typedPodCopy(o.Obj); inner != nil {
			o.Obj = inner
			return o
		}
	}
	return nil
}

// handlerCopyOf copies an already-copied object (the second half of a resync);
// a stored compact object is immutable and shared as it is.
func handlerCopyOf(obj interface{}) (out interface{}, copied bool) {
	if IsStored(obj) {
		return obj, false
	}
	if o, ok := obj.(runtime.Object); ok {
		return o.DeepCopyObject(), true
	}
	return obj, false
}

// IsStored reports a compact cached object (or a tombstone of one) that a
// StoredObjectHandler received undecoded.
func IsStored(obj interface{}) bool {
	switch o := obj.(type) {
	case *compactObject:
		return true
	case cache.DeletedFinalStateUnknown:
		return IsStored(o.Obj)
	}
	return false
}

// Decoded returns a stored object decoded, owned by the caller (a tombstone
// keeps its wrapper); anything else is returned as it is — it already is the
// handler's own copy. nil when a compact object fails to decode; a tombstone's
// failure leaves its Obj nil.
func Decoded(obj interface{}) interface{} {
	if IsStored(obj) {
		return deepCopyObject(obj)
	}
	return obj
}

// MetaOnly is an Unstructured carrying only a stored object's type and
// identity — enough to delete its row when the object itself fails to decode.
// nil when obj has no metadata.
func MetaOnly(obj interface{}) *unstructured.Unstructured {
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = tombstone.Obj
	}
	accessor, err := meta.Accessor(obj)
	if err != nil {
		return nil
	}
	metadata := map[string]interface{}{
		"name": accessor.GetName(), "uid": string(accessor.GetUID()),
		"resourceVersion": accessor.GetResourceVersion(),
	}
	if namespace := accessor.GetNamespace(); namespace != "" {
		metadata["namespace"] = namespace
	}
	content := map[string]interface{}{"metadata": metadata}
	if typed, ok := obj.(runtime.Object); ok {
		gvk := typed.GetObjectKind().GroupVersionKind()
		content["apiVersion"], content["kind"] = gvk.GroupVersion().String(), gvk.Kind
	}
	return &unstructured.Unstructured{Object: content}
}
