// compact_object.go — the cached form of an object: its wire bytes — protobuf
// for built-in types, compact JSON for
// the rest — plus the metadata the reflector and the store read (name,
// namespace, uid, resourceVersion) and, for a pod, its node and phase
// (pod_placement.go). Without managedFields, and for a list
// entry without what a list never shows (list_trim.go). A pod costs ~5 KB
// here against ~64 KB as Unstructured. Every reader gets a freshly decoded
// object (materialize) except a StoredObjectHandler, which takes the cached
// object itself and must never write to it, and whose live decode
// of an event is shared with the other such readers (shared_decode.go).
package informer

import (
	"encoding/json"
	"fmt"
	"sync/atomic"
	"unique"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utiljson "k8s.io/apimachinery/pkg/util/json"
	"k8s.io/client-go/kubernetes/scheme"
)

type compactFormat uint8

const (
	compactProtobuf compactFormat = iota + 1
	compactJSON
)

func (f compactFormat) String() string {
	if f == compactProtobuf {
		return "protobuf"
	}
	return "json"
}

// compactObject is immutable once built — except memo, which only
// DecodedShared changes, and a pod's summary, set once on first use
// (pod_summary.go); both atomically. DeepCopyObject shares raw. client-go's
// debug KUBE_CACHE_MUTATION_DETECTOR therefore reports the first live decode
// of a cached object as a cache mutation (it compares the stored object with
// a DeepCopy taken earlier, memo empty): Scout cannot run with it.
//
// Field order matters: podPhase sits in the padding after format,
// so a pod's placement grows no object's size class — 320 bytes on 64-bit with
// the summary pointer, class 320 with nothing to spare
// (TestCompactObject_SizeClass).
type compactObject struct {
	metav1.TypeMeta
	metav1.ObjectMeta
	format compactFormat
	// podPhase and node: a pod's placement (pod_placement.go); phaseNone for
	// any other object, whose node is the zero Handle and must not be read.
	podPhase podPhaseCode
	raw      []byte
	node     unique.Handle[string]
	// memo: the decode readers of one event share (shared_decode.go).
	memo atomic.Pointer[decodeMemo]
	// summary: a pod's, for the metrics aggregators (pod_summary.go,
	// nil until first read.
	summary atomic.Pointer[PodSummary]
}

// DeepCopyObject copies field by field: memo is the original's own, and
// reading the struct whole would race DecodedShared. The summary — immutable,
// of the same bytes — is shared.
func (c *compactObject) DeepCopyObject() runtime.Object {
	out := &compactObject{
		TypeMeta: c.TypeMeta, ObjectMeta: c.ObjectMeta, format: c.format,
		podPhase: c.podPhase, raw: c.raw, node: c.node,
	}
	out.summary.Store(c.summary.Load())
	return out
}

type protoMarshaler interface{ Marshal() ([]byte, error) }
type protoUnmarshaler interface{ Unmarshal([]byte) error }

// compactMeta copies the metadata the store and reflector need.
func compactMeta(accessor metav1.Object) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name: accessor.GetName(), Namespace: accessor.GetNamespace(),
		UID: accessor.GetUID(), ResourceVersion: accessor.GetResourceVersion(),
	}
}

// compactFromTyped encodes a freshly decoded typed object (ours alone) as
// protobuf, managedFields dropped first.
func compactFromTyped(obj runtime.Object, gvk schema.GroupVersionKind) (*compactObject, error) {
	accessor, err := meta.Accessor(obj)
	if err != nil {
		return nil, &unconvertibleError{err}
	}
	accessor.SetManagedFields(nil)
	marshaler, ok := obj.(protoMarshaler)
	if !ok {
		return nil, &unconvertibleError{fmt.Errorf("%T has no protobuf encoding", obj)}
	}
	raw, err := marshaler.Marshal()
	if err != nil {
		return nil, &unconvertibleError{err}
	}
	c := &compactObject{
		TypeMeta:   metav1.TypeMeta{APIVersion: gvk.GroupVersion().String(), Kind: gvk.Kind},
		ObjectMeta: compactMeta(accessor), format: compactProtobuf, raw: raw,
	}
	placeTyped(c, obj)
	return c, nil
}

// compactFromUnstructured encodes an object the reflector decoded from JSON.
// The transform owns it until it returns, so dropping managedFields in place
// races nothing.
func compactFromUnstructured(u *unstructured.Unstructured) (*compactObject, error) {
	u.SetManagedFields(nil)
	raw, err := json.Marshal(u.Object)
	if err != nil {
		return nil, err
	}
	c := &compactObject{
		TypeMeta:   metav1.TypeMeta{APIVersion: u.GetAPIVersion(), Kind: u.GetKind()},
		ObjectMeta: compactMeta(u), format: compactJSON, raw: raw,
	}
	placeUnstructured(c, u)
	return c, nil
}

// cachedForm is the informer transform: what the store keeps of an object the
// reflector queued. A projection entry keeps its projected Unstructured, so a
// compact object (protobuf path) is decoded for it first — deciding here, not
// in the client, keeps that right across SwapClusterCredential, which builds
// the client anew. Otherwise: compact with the compact cache, else the
// Unstructured minus managedFields. trim (a list entry) drops first
// what a list never shows from an Unstructured; a compact object arrives
// already trimmed by the protobuf client. Anything else (tombstones) passes.
// Every form keeps metadata.resourceVersion: a handler that declines resyncs
// sees an update only when it changes (handler_options.go).
func cachedForm(obj interface{}, projection func(*unstructured.Unstructured) *unstructured.Unstructured, compact, trim bool) (interface{}, error) {
	switch o := obj.(type) {
	case *compactObject:
		if projection == nil {
			return o, nil
		}
		u, err := o.unstructured()
		if err != nil {
			return nil, err
		}
		return projection(u), nil
	case *unstructured.Unstructured:
		if projection != nil {
			return projection(o), nil
		}
		if trim {
			trimForList(o)
		}
		if compact {
			return compactFromUnstructured(o)
		}
		o.SetManagedFields(nil)
		return o, nil
	}
	return obj, nil
}

// decodeInto decodes into an object of the stored kind's Go type (a typed
// reader such as podFrom, which the pod summary decodes with); JSON works for
// any type, protobuf only for that one.
func (c *compactObject) decodeInto(into runtime.Object) error {
	if c.format == compactJSON {
		return json.Unmarshal(c.raw, into)
	}
	unmarshaler, ok := into.(protoUnmarshaler)
	if !ok {
		return fmt.Errorf("%T has no protobuf decoding", into)
	}
	return unmarshaler.Unmarshal(c.raw)
}

// typed decodes a protobuf-stored object into its Go type from the scheme.
func (c *compactObject) typed() (runtime.Object, error) {
	obj, err := scheme.Scheme.New(c.GroupVersionKind())
	if err != nil {
		return nil, err
	}
	if err := c.decodeInto(obj); err != nil {
		return nil, err
	}
	return obj, nil
}

// unstructuredDecodes counts decodes to Unstructured, for tests proving that a
// path decodes nothing (DecodesForTest).
var unstructuredDecodes atomic.Int64

// unstructured decodes into the Unstructured every reader received before
// the compact cache: same apiVersion/kind/metadata, no managedFields.
func (c *compactObject) unstructured() (*unstructured.Unstructured, error) {
	unstructuredDecodes.Add(1)
	if c.format == compactJSON {
		// utiljson keeps integers int64, as Unstructured's own decoding does, and
		// needs no kind in the object.
		content := map[string]interface{}{}
		if err := utiljson.Unmarshal(c.raw, &content); err != nil {
			return nil, err
		}
		return &unstructured.Unstructured{Object: content}, nil
	}
	obj, err := c.typed()
	if err != nil {
		return nil, err
	}
	return toUnstructured(obj, c.GroupVersionKind().GroupVersion())
}
