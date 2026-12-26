// Package ownership works out what writing a manifest does to an object that
// others write too: which of our earlier fields it drops, which fields stay and
// whose they are, which values the cluster changes.
//
// It only reads objects as the API server returns them, with
// metadata.managedFields: the record of who wrote which field. The requests are
// the caller's (operations/deploy.go).
//
//	fields.go   sets of fields, removing them from an object
//	types.go    what the type of an object tells about its maps
//	document.go finding a field in an object, the shapes of its lists
//	merge.go    a manifest merged into an object without the API server
//	preview.go  the lists shown before a write
package ownership

import (
	"bytes"
	"reflect"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/structured-merge-diff/v6/fieldpath"
)

// Fields is the union of the fields of the entries take accepts. An entry that
// cannot be read counts as empty: the API server writes them itself.
func Fields(obj *unstructured.Unstructured, take func(metav1.ManagedFieldsEntry) bool) *fieldpath.Set {
	all := fieldpath.NewSet()
	for _, entry := range obj.GetManagedFields() {
		if take(entry) {
			all = all.Union(entryFields(entry))
		}
	}
	if obj.GetKind() == "Secret" && obj.GetAPIVersion() == "v1" {
		all = all.Union(secretData(all))
	}
	return all
}

// secretData are the data keys an apply of a Secret's stringData wrote. The API
// server records their owner under the field that was sent and never fixes it.
func secretData(fields *fieldpath.Set) *fieldpath.Set {
	data := fieldpath.NewSet()
	for path := range fields.All() {
		if len(path) == 2 && path[0].FieldName != nil && *path[0].FieldName == "stringData" {
			data.Insert(fieldpath.Path{fieldpath.FieldNameElement("data"), path[1]}.Copy())
		}
	}
	return data
}

func entryFields(entry metav1.ManagedFieldsEntry) *fieldpath.Set {
	set := &fieldpath.Set{}
	if entry.FieldsV1 == nil || set.FromJSON(bytes.NewReader(entry.FieldsV1.GetRawBytes())) != nil {
		return fieldpath.NewSet()
	}
	return set
}

// Surplus is what of own nothing in keep stands for, parents before children.
//
// A field goes with all under it unless something kept is under it. A list item
// we made goes as a whole although others wrote inside it — Set image on a
// container the manifest drops: only holding the item itself keeps it. That is
// how the API server prunes, and the rest of an item without its owner's part
// is seldom a valid one. The key fields of an item are never removed alone.
//
// With blocks, the block a field of ours is in goes when nothing kept is left in
// it, with the defaults the API server put there: a probe less its port is no
// probe, and is refused. Without, only the fields themselves go.
func Surplus(own, keep *fieldpath.Set, blocks bool) []fieldpath.Path {
	held := heldPaths(own, keep)
	candidates := own
	if blocks {
		candidates = withBlocks(own)
	}
	var out []fieldpath.Path
	for path := range candidates.Difference(keep).All() {
		if held.Has(path) || isItemKey(path) || !blocks && isBlock(own, path) {
			continue
		}
		out = append(out, path.Copy())
	}
	slices.SortStableFunc(out, func(a, b fieldpath.Path) int { return len(a) - len(b) })
	return out
}

// IsFilled says path is a map we wrote empty — a default the API server records
// as sent, `resources: {}` — that somebody has filled since, unrecorded: a
// LimitRange or a webhook, when the object was made. What is in it is not ours.
func IsFilled(object map[string]any, own *fieldpath.Set, types Types, path fieldpath.Path) bool {
	if !isWhole(own, path) {
		return false
	}
	v, _ := Lookup(object, path)
	content, _ := v.(map[string]any)
	one, known := types.oneValue(path)
	return len(content) > 0 && known && !one
}

// StillThere lists the lines a manifest dropped that the object has all the
// same after the write: the API server never gives back a port or an address
// of a Service, a webhook adds its label again. Other fields may just be back
// at a default, which looks the same.
func StillThere(live, after *unstructured.Unstructured, own, keep *fieldpath.Set) []string {
	var out []string
	for _, path := range Surplus(own, keep, false) {
		last := path[len(path)-1].FieldName
		if last == nil || isServiceField(path) {
			continue
		}
		kept := live.GetKind() == "Service" && allocatedFields[*last]
		if !kept && !entryMaps[Render(path[:len(path)-1])] {
			continue
		}
		before, was := Lookup(live.Object, path)
		now, is := Lookup(after.Object, path)
		if was && is && reflect.DeepEqual(before, now) {
			out = append(out, Render(path))
		}
	}
	slices.Sort(out)
	return out
}

var allocatedFields = map[string]bool{
	"nodePort": true, "clusterIP": true, "clusterIPs": true, "healthCheckNodePort": true,
}

// withBlocks adds the named fields on the way to each field, short of the top
// ones and of the maps of the user's own entries, where an entry nobody is
// recorded for is still somebody's.
func withBlocks(own *fieldpath.Set) *fieldpath.Set {
	out := own.Copy()
	for path := range own.All() {
		for n := 2; n < len(path); n++ {
			if block := path[:n]; block[n-1].FieldName != nil && !entryMaps[Render(block)] {
				out.Insert(block.Copy())
			}
		}
	}
	return out
}

// WithoutStatus is the set less the status: what controllers report is never a
// line a manifest dropped.
func WithoutStatus(set *fieldpath.Set) *fieldpath.Set {
	out := fieldpath.NewSet()
	for path := range set.All() {
		if !isStatus(path) {
			out.Insert(path.Copy())
		}
	}
	return out
}

func isStatus(path fieldpath.Path) bool {
	return len(path) > 0 && path[0].FieldName != nil && *path[0].FieldName == "status"
}

// Unheld says some field of fields is in none of the sets.
func Unheld(fields *fieldpath.Set, sets ...*fieldpath.Set) bool {
	found := false
	for path := range fields.All() { // the library panics when left early
		found = found || !slices.ContainsFunc(sets, func(set *fieldpath.Set) bool { return Covers(set, path) })
	}
	return found
}

// heldPaths are the paths something kept is at or under, short of a list item
// of ours that goes as a whole.
func heldPaths(own, keep *fieldpath.Set) *fieldpath.Set {
	held := fieldpath.NewSet()
	for path := range keep.All() {
		for n := len(path); n > 0; n-- {
			prefix := path[:n]
			if prefix[n-1].FieldName == nil && own.Has(prefix) && !keep.Has(prefix) {
				break
			}
			held.Insert(prefix.Copy())
		}
	}
	return held
}

// isItemKey says path is a field its list item is found by.
func isItemKey(path fieldpath.Path) bool {
	if len(path) < 2 {
		return false
	}
	field, item := path[len(path)-1], path[len(path)-2]
	if field.FieldName == nil || item.Key == nil {
		return false
	}
	for _, key := range *item.Key {
		if key.Name == *field.FieldName {
			return true
		}
	}
	return false
}

// Remove drops paths from the object, in place.
func Remove(object map[string]any, paths []fieldpath.Path) {
	for _, path := range paths {
		removePath(object, path)
	}
}

func removePath(value any, path fieldpath.Path) any {
	if len(path) == 0 {
		return value
	}
	element, last := path[0], len(path) == 1
	switch node := value.(type) {
	case map[string]any:
		if element.FieldName == nil {
			return value
		}
		child, ok := node[*element.FieldName]
		switch {
		case ok && last:
			delete(node, *element.FieldName)
		case ok:
			node[*element.FieldName] = removePath(child, path[1:])
		}
		return node
	case []any:
		if last { // every one: a list may have an item twice
			return slices.DeleteFunc(slices.Clone(node), func(v any) bool { return isItem(v, element) })
		}
		index := findItem(node, element)
		if index < 0 {
			return value
		}
		node[index] = removePath(node[index], path[1:])
		return node
	}
	return value
}

// WithoutFields returns the entry less the fields drop names, and false when
// nothing is left of it.
func WithoutFields(
	entry metav1.ManagedFieldsEntry, drop func(fieldpath.Path) bool,
) (metav1.ManagedFieldsEntry, bool, error) {
	fields := entryFields(entry)
	left := fieldpath.NewSet()
	for path := range fields.All() {
		if !drop(path) {
			left.Insert(path.Copy())
		}
	}
	if left.Empty() {
		return entry, false, nil
	}
	raw, err := left.ToJSON()
	if err != nil {
		return entry, false, err
	}
	entry.FieldsV1 = metav1.NewFieldsV1(string(raw))
	return entry, true, nil
}

// isWhole says the map at path is owned as one value: it is in the set and
// nothing in it is.
func isWhole(set *fieldpath.Set, path fieldpath.Path) bool {
	return set.Has(path) && !hasInside(set, path) && path[len(path)-1].FieldName != nil
}

// isBlock says path is a field with others of the set in it.
func isBlock(set *fieldpath.Set, path fieldpath.Path) bool {
	return hasInside(set, path) && path[len(path)-1].FieldName != nil
}

func hasInside(set *fieldpath.Set, path fieldpath.Path) bool {
	for _, element := range path {
		child, deeper := set.Children.Get(element)
		if !deeper {
			return false
		}
		set = child
	}
	return len(path) > 0 && !set.Empty()
}

// Covers says the set holds path, something under it, or a value path is inside
// of: a map or a list written as a whole is one field.
func Covers(set *fieldpath.Set, path fieldpath.Path) bool {
	for i, element := range path {
		child, deeper := set.Children.Get(element)
		if i == len(path)-1 {
			return deeper || set.Members.Has(element)
		}
		if !deeper {
			return set.Members.Has(element)
		}
		set = child
	}
	return false
}
