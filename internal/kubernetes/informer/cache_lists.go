// cache_lists.go — listings of a Source for passes over a whole cache:
// pod records for the metrics aggregators'
// recalculations — identity, node and phase read from a compact pod without
// decoding, its summary computed once per version —
// of one namespace or one node; every pod's node and phase for the per-poll
// passes; a namespace-filtered listing that decodes only that namespace; and
// bulk sync snapshots. Every object returned is fresh and owned by the caller,
// a pod summary excepted (immutable, shared). Nothing is decoded under a lock:
// the store slice (or the NamespaceSet member list) is taken under it and
// released first.
package informer

import (
	"sync/atomic"
	"unique"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"vortilis.com/vorpilot/internal/observability/perf"
)

// PodSummaries returns the pod records of src (PodRecord), of one namespace
// when namespace is not "". Objects that are not pods, or that need a decode
// for their record and fail it, are skipped; a compact pod whose bytes do not
// decode is listed and its Summary reports false. The terminated filter, and
// skipping a pod without summary, are the caller's: what counts is metrics
// semantics, not the cache's.
func PodSummaries(src Source, namespace string) []PodRecord {
	switch s := src.(type) {
	case nil:
		return nil
	case *ManagedInformer:
		if s == nil { // a typed nil field passed as a Source
			return nil
		}
		return s.podSummaries(namespace)
	case *NamespaceSetInformer:
		var out []PodRecord
		for _, member := range s.memberSnapshot(namespace) {
			out = append(out, member.podSummaries(namespace)...)
		}
		return out
	}
	return podRecords(ListCachedObjectsIn(src, namespace), "", "")
}

func (mi *ManagedInformer) podSummaries(namespace string) []PodRecord {
	out := podRecords(mi.storeList(), namespace, "")
	mi.countRead(perf.ReadPodSummaries, len(out))
	return out
}

// PodSummariesOnNode returns the pod records of src scheduled on node,
// decoding none of a compact pod with its placement: it is matched by its
// recorded node (whatever its phase), an Unstructured one (kill switch) by
// spec.nodeName read in place, anything else is decoded and then matched. Nil
// for node "". Filters as PodSummaries.
func PodSummariesOnNode(src Source, node string) []PodRecord {
	if node == "" {
		return nil
	}
	switch s := src.(type) {
	case nil:
		return nil
	case *ManagedInformer:
		if s == nil {
			return nil
		}
		return s.podSummariesOnNode(node)
	case *NamespaceSetInformer:
		var out []PodRecord
		for _, member := range s.memberSnapshot("") {
			out = append(out, member.podSummariesOnNode(node)...)
		}
		return out
	}
	return podRecords(src.ListCachedObjects(), "", node)
}

func (mi *ManagedInformer) podSummariesOnNode(node string) []PodRecord {
	out := podRecords(mi.storeList(), "", node)
	mi.countRead(perf.ReadPodSummaries, len(out))
	return out
}

// podRecords builds the records of items — of namespace and on node, for those
// that are not "": what can be matched without decoding is matched first.
// Only an unfiltered listing is sized up front: a node keeps a few percent of
// the cluster's pods, and a slice sized for all of them on every node's
// recalculation would cost more than the decodes it saves.
func podRecords(items []interface{}, namespace, node string) []PodRecord {
	var want unique.Handle[string]
	if node != "" {
		want = unique.Make(node) // compared to each compact pod's interned node
	}
	var out []PodRecord
	if namespace == "" && node == "" {
		out = make([]PodRecord, 0, len(items))
	}
	for _, obj := range items {
		if !inScope(obj, namespace, node, want) {
			continue
		}
		if record, ok := podRecordOf(obj); ok && (node == "" || record.NodeName == node) {
			out = append(out, record)
		}
	}
	return out
}

// inScope rules out, without decoding, an object of another namespace or not
// on node (each filter only when not "").
func inScope(obj interface{}, namespace, node string, want unique.Handle[string]) bool {
	if namespace != "" && objectNamespace(obj) != namespace {
		return false
	}
	return node == "" || mayBeOnNode(obj, node, want)
}

// mayBeOnNode rules out, without decoding, an object that is not on node:
// a compact pod by its recorded node, an Unstructured by spec.nodeName read in
// place, a typed pod by its field; anything else may be.
func mayBeOnNode(obj interface{}, node string, want unique.Handle[string]) bool {
	switch o := obj.(type) {
	case *compactObject:
		return !o.hasPlacement() || o.node == want
	case *unstructured.Unstructured:
		nodeName, _, _ := unstructured.NestedString(o.Object, "spec", "nodeName")
		return nodeName == node
	case *corev1.Pod:
		return o.Spec.NodeName == node
	}
	return true
}

// PodPlacement is what the per-poll metrics passes read of a pod.
type PodPlacement struct {
	NodeName string
	Phase    corev1.PodPhase
}

// PodPlacements maps "namespace/name" to node and phase for every cached pod of
// src, once per poll. A compact pod's placement is read without decoding;
// one without it, or whose phase this build does not know, is
// decoded typed; an Unstructured one (kill switch) has its two fields read in
// place. A compact pod whose bytes do not decode is still listed from its
// placement (its pod record's Summary reports false) — unless its phase needs
// the decode.
func PodPlacements(src Source) map[string]PodPlacement {
	var items []interface{}
	switch s := src.(type) {
	case nil:
		return nil
	case *ManagedInformer:
		if s == nil {
			return nil
		}
		items = s.snapshotPodItems()
	case *NamespaceSetInformer:
		for _, member := range s.memberSnapshot("") {
			items = append(items, member.snapshotPodItems()...)
		}
	default:
		items = src.ListCachedObjects()
	}
	out := make(map[string]PodPlacement, len(items))
	for _, obj := range items {
		switch o := obj.(type) {
		case *compactObject:
			if phase, ok := o.podPhase.phase(); ok {
				out[o.Namespace+"/"+o.Name] = PodPlacement{NodeName: o.nodeName(), Phase: phase}
				continue
			}
		case *unstructured.Unstructured:
			nodeName, _, _ := unstructured.NestedString(o.Object, "spec", "nodeName")
			phase, _, _ := unstructured.NestedString(o.Object, "status", "phase")
			out[o.GetNamespace()+"/"+o.GetName()] = PodPlacement{NodeName: nodeName, Phase: corev1.PodPhase(phase)}
			continue
		}
		if pod := podFrom(obj); pod != nil {
			out[pod.Namespace+"/"+pod.Name] = PodPlacement{NodeName: pod.Spec.NodeName, Phase: pod.Status.Phase}
		}
	}
	return out
}

// snapshotPodItems counts a placements pass: metadata only, nothing decoded
// for a compact pod (pod_placements).
func (mi *ManagedInformer) snapshotPodItems() []interface{} {
	items := mi.storeList()
	mi.countRead(perf.ReadPodPlacements, len(items))
	return items
}

// ListCachedObjectsIn is ListCachedObjects for one namespace ("" — all): a
// ManagedInformer filters before decoding, a NamespaceSet asks that member only.
func ListCachedObjectsIn(src Source, namespace string) []interface{} {
	if namespace == "" {
		return src.ListCachedObjects()
	}
	switch s := src.(type) {
	case *ManagedInformer:
		if s == nil {
			return nil
		}
		return s.listCachedObjectsIn(namespace)
	case *NamespaceSetInformer:
		var out []interface{}
		for _, member := range s.memberSnapshot(namespace) {
			out = append(out, member.listCachedObjectsIn(namespace)...)
		}
		return out
	}
	var out []interface{}
	for _, obj := range src.ListCachedObjects() {
		if objectNamespace(obj) == namespace {
			out = append(out, obj)
		}
	}
	return out
}

func (mi *ManagedInformer) listCachedObjectsIn(namespace string) []interface{} {
	var out []interface{}
	for _, obj := range mi.storeList() {
		if objectNamespace(obj) != namespace {
			continue
		}
		if copied := deepCopyObject(obj); copied != nil {
			out = append(out, copied)
		}
	}
	mi.countRead(perf.ReadListCopies, len(out))
	return out
}

// CacheSnapshot is a source's stored objects at one moment, undecoded: a bulk
// sync records every object's identity from the metadata a compact object
// keeps, and decodes an object only when it needs it (Object) — when sending
// it, and before that once more to evaluate a label or field selector. Sources
// without a store (NamespaceListSource, deniedSource) snapshot their copies.
type CacheSnapshot struct {
	items  []interface{}
	stored bool // items are store objects: Object must decode or copy
}

// TakeSnapshot snapshots src; nothing is decoded. Counted as a copying listing
// (every object a bulk sync sends is decoded).
func TakeSnapshot(src Source) CacheSnapshot {
	switch s := src.(type) {
	case nil:
		return CacheSnapshot{}
	case *ManagedInformer:
		if s == nil {
			return CacheSnapshot{}
		}
		return CacheSnapshot{items: s.snapshotItems(), stored: true}
	case *NamespaceSetInformer:
		var items []interface{}
		for _, member := range s.memberSnapshot("") {
			items = append(items, member.snapshotItems()...)
		}
		return CacheSnapshot{items: items, stored: true}
	}
	return CacheSnapshot{items: src.ListCachedObjects()}
}

func (mi *ManagedInformer) snapshotItems() []interface{} {
	items := mi.storeList()
	mi.countRead(perf.ReadListCopies, len(items))
	return items
}

// Len is the number of objects in the snapshot.
func (c CacheSnapshot) Len() int { return len(c.items) }

// Missing reports a source without a cache yet (as ListCachedObjects' nil).
func (c CacheSnapshot) Missing() bool { return c.items == nil }

// Meta returns the identity of object i without decoding it.
func (c CacheSnapshot) Meta(i int) (uid, resourceVersion, namespace, name string) {
	accessor, err := meta.Accessor(c.items[i])
	if err != nil {
		return "", "", "", ""
	}
	return string(accessor.GetUID()), accessor.GetResourceVersion(), accessor.GetNamespace(), accessor.GetName()
}

// Object returns object i decoded (or copied), owned by the caller; nil when a
// stored object fails to decode.
func (c CacheSnapshot) Object(i int) interface{} {
	if c.stored {
		return deepCopyObject(c.items[i])
	}
	return c.items[i]
}

// memberSnapshot returns the members serving namespace ("" — all), taken under
// membersMu and released before anyone reads them.
func (s *NamespaceSetInformer) memberSnapshot(namespace string) []*ManagedInformer {
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	if namespace != "" {
		if member, ok := s.members[namespace]; ok {
			return []*ManagedInformer{member.mi}
		}
		return nil
	}
	out := make([]*ManagedInformer, 0, len(s.members))
	for _, member := range s.members {
		out = append(out, member.mi)
	}
	return out
}

func objectNamespace(obj interface{}) string {
	if accessor, err := meta.Accessor(obj); err == nil {
		return accessor.GetNamespace()
	}
	return ""
}

// typedPodDecodes counts compact pods decoded typed, for tests proving that a
// path decodes none (TypedPodDecodesForTest).
var typedPodDecodes atomic.Int64

// podFrom decodes a stored or copied object into a fresh Pod. An empty kind
// passes: the caller listed a pods source.
func podFrom(obj interface{}) *corev1.Pod {
	pod := &corev1.Pod{}
	switch o := obj.(type) {
	case *compactObject:
		if !podKind(o.Kind) {
			return nil
		}
		typedPodDecodes.Add(1)
		if o.decodeInto(pod) != nil {
			return nil
		}
	case *unstructured.Unstructured:
		if !podKind(o.GetKind()) || runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, pod) != nil {
			return nil
		}
	case *corev1.Pod:
		return o.DeepCopy()
	default:
		return nil
	}
	return pod
}

func podKind(kind string) bool { return kind == "" || kind == "Pod" }
