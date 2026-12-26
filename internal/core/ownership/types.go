package ownership

import (
	"sync"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/managedfields"
	"k8s.io/client-go/applyconfigurations"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/structured-merge-diff/v6/fieldpath"
	"sigs.k8s.io/structured-merge-diff/v6/schema"
)

// Types is what is known about the type of an object: everything of one of
// Kubernetes' own, the metadata of a custom resource.
//
// The managed fields do not tell a map written as one value (a node selector)
// from one that was empty when it was written and that somebody has filled since
// (the resources of a container, by a LimitRange): both are recorded as a leaf.
type Types struct {
	schema *schema.Schema
	root   schema.TypeRef
}

// builtin reads the schema of Kubernetes' own types, once and when first asked.
var builtin = sync.OnceValue(func() managedfields.TypeConverter {
	return applyconfigurations.NewTypeConverter(scheme.Scheme)
})

// TypesOf finds the type of an object as the API server returned it.
func TypesOf(object *unstructured.Unstructured) Types {
	if !scheme.Scheme.Recognizes(object.GroupVersionKind()) {
		return Types{}
	}
	typed, err := builtin().ObjectToTyped(object)
	if err != nil {
		return Types{} // a field newer than this client
	}
	return Types{schema: typed.Schema(), root: typed.TypeRef()}
}

// oneValue says the map at path is written as one value; known is false when
// the type does not tell.
func (t Types) oneValue(path fieldpath.Path) (one, known bool) {
	if t.schema == nil {
		// Every object's metadata is of one type, and has no such map.
		return false, len(path) > 1 && path[0].FieldName != nil && *path[0].FieldName == "metadata"
	}
	ref := t.root
	for _, element := range path {
		atom, ok := t.schema.Resolve(ref)
		if !ok {
			return false, false
		}
		switch {
		case element.FieldName == nil && atom.List != nil:
			ref = atom.List.ElementType
		case element.FieldName == nil || atom.Map == nil:
			return false, false
		default:
			ref = atom.Map.ElementType
			if known, ok := atom.FindField(*element.FieldName); ok {
				ref = known.Type
			}
		}
	}
	atom, ok := t.schema.Resolve(ref)
	if !ok || atom.Map == nil {
		return false, false
	}
	return atom.Map.ElementRelationship == schema.Atomic, true
}

// SameOwners says two records name the same fields for the same managers,
// whenever they were written.
func SameOwners(a, b []metav1.ManagedFieldsEntry) bool {
	if len(a) != len(b) {
		return false
	}
	type owner struct {
		manager, subresource, version string
		operation                     metav1.ManagedFieldsOperationType
	}
	ownerOf := func(e metav1.ManagedFieldsEntry) owner {
		return owner{e.Manager, e.Subresource, e.APIVersion, e.Operation}
	}
	fields := map[owner]*fieldpath.Set{}
	for _, entry := range a {
		fields[ownerOf(entry)] = entryFields(entry)
	}
	for _, entry := range b {
		if known := fields[ownerOf(entry)]; known == nil || !known.Equals(entryFields(entry)) {
			return false
		}
	}
	return true
}
