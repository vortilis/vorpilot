package ownership

import (
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/structured-merge-diff/v6/fieldpath"
)

// Merge writes the manifest over the object as an apply would: maps field by
// field, lists by their shape, anything else as a whole. The managed fields of
// both tell how each is merged. Neither is changed.
//
// The API server's own merge, a dry-run, is not written back instead: it holds
// what the server makes up for a dry-run — a node port, a cluster IP — and what
// webhooks add, which all would become values somebody asked for.
func Merge(object, manifest map[string]any, objectFields, manifestFields *fieldpath.Set, types Types) map[string]any {
	m := merger{
		objectFields: objectFields, fields: objectFields.Union(manifestFields),
		shapes: ShapesOf(objectFields, manifestFields), types: types,
	}
	merged, _ := m.merge(nil, object, manifest).(map[string]any)
	return merged
}

type merger struct {
	objectFields, fields *fieldpath.Set
	shapes               Shapes
	types                Types
}

// isOneValue says the map at path is written as a whole, as a selector is. The
// managed fields have to tell where the type does not; an empty map of the
// manifest is recorded the same way, and says nothing: then the object's own
// record has to.
func (m merger) isOneValue(path fieldpath.Path, written map[string]any) bool {
	if one, known := m.types.oneValue(path); known {
		return one
	}
	return isWhole(m.fields, path) && (len(written) > 0 || isWhole(m.objectFields, path))
}

func (m merger) merge(path fieldpath.Path, old, written any) any {
	switch written := written.(type) {
	case map[string]any:
		base, ok := old.(map[string]any)
		if !ok || m.isOneValue(path, written) {
			return runtime.DeepCopyJSONValue(written)
		}
		out := runtime.DeepCopyJSON(base)
		for name, v := range written {
			if v == nil && isCollection(base[name]) && !isEmpty(base[name]) {
				continue // what is left in it, our surplus gone, is of others
			}
			out[name] = m.merge(field(path, name), base[name], v)
		}
		return out
	case []any:
		base, ok := old.([]any)
		shape, known := m.shapes.at(path)
		if ok && known {
			if out, ok := m.mergeList(path, shape, base, written); ok {
				return out
			}
		}
	}
	return runtime.DeepCopyJSONValue(written)
}

// mergeList keeps the manifest's order and leaves the items only the object has
// where they stand: an init container others put first must stay first. false:
// an item names no key.
func (m merger) mergeList(path fieldpath.Path, shape listShape, old, written []any) ([]any, bool) {
	oldNames, oldOK := shape.elements(old)
	names, ok := shape.elements(written)
	if !ok || !oldOK {
		return nil, false
	}
	inOld, inWritten := indexes(oldNames), indexes(names)
	out := make([]any, 0, len(old)+len(written))
	next := 0
	// take adds the manifest's items up to and with index, each over its own.
	take := func(index int) {
		for ; next <= index; next++ {
			var base any
			if i, there := inOld[names[next].String()]; there {
				base = old[i]
			}
			out = append(out, m.merge(item(path, names[next]), base, written[next]))
		}
	}
	for i, existing := range old {
		if index, there := inWritten[oldNames[i].String()]; there {
			take(index)
		} else {
			out = append(out, runtime.DeepCopyJSONValue(existing))
		}
	}
	take(len(written) - 1)
	return out, true
}
