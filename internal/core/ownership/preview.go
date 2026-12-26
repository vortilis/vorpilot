package ownership

import (
	"reflect"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/structured-merge-diff/v6/fieldpath"
	"sigs.k8s.io/structured-merge-diff/v6/value"
)

// LastApplied is the annotation `kubectl apply` keeps its last manifest in. It
// is the writers' own record, never a line of a preview.
const LastApplied = "kubectl.kubernetes.io/last-applied-configuration"

// Loss is what an object loses by a write.
type Loss struct {
	Removed  []string
	Lists    []ListChange
	Replicas *ReplicasChange
	// Changed are values nobody asked to change: not in the manifest, not ours.
	Changed []string
}

// ListChange is a list written as a whole that gets shorter.
type ListChange struct {
	Path     string
	From, To int
}

// ReplicasChange is spec.replicas going back to its default.
type ReplicasChange struct{ From, To int64 }

// LossOf compares the object now with the object after. A comparison and not a
// list of the fields we let go: a default the API server puts back is no loss.
// mine are the fields we have written, in any way of writing.
func LossOf(live, after, manifest map[string]any, mine *fieldpath.Set, shapes Shapes) Loss {
	var loss Loss
	var report func(d difference)
	report = func(d difference) {
		if _, written := Lookup(manifest, d.path); written {
			// A new value of the manifest's; Overridden reports a lost one.
			switch from := d.from.(type) {
			case map[string]any:
				if d.gone { // `data: {}` in the manifest: the keys go
					shapes.compareAt(d.path, from, map[string]any{}, report)
				}
			case []any:
				to, _ := d.to.([]any)
				loss.addInList(d.path, from, to)
			}
			return
		}
		switch {
		case d.gone:
			loss.Removed = append(loss.Removed, Render(d.path))
		case !Covers(mine, d.path) || entryMaps[Render(d.path[:len(d.path)-1])]:
			// An entry of the user's has no default to go back to: a webhook
			// writes it anew each time, and its write may be recorded as ours.
			loss.Changed = append(loss.Changed, Render(d.path))
		default:
			from, fromInt := d.from.(int64)
			to, toInt := d.to.(int64)
			if fromInt && toInt && Render(d.path) == "spec.replicas" {
				loss.Replicas = &ReplicasChange{From: from, To: to}
				return
			}
			loss.Removed = append(loss.Removed, Render(d.path)+": back to its default")
		}
	}
	shapes.compareAt(nil, live, after, report)
	slices.Sort(loss.Removed)
	loss.Removed = slices.Compact(loss.Removed) // an item the list had twice
	slices.Sort(loss.Changed)
	slices.SortFunc(loss.Lists, func(a, b ListChange) int { return strings.Compare(a.Path, b.Path) })
	return loss
}

// addInList adds what a list written as a whole loses: a rule less one of its
// verbs is as easy to miss as a rule less. Items there on both sides are left
// out, whatever their place; the others are compared in their order.
func (l *Loss) addInList(path fieldpath.Path, from, to []any) {
	rest := slices.Clone(to)
	var changed []int
	for i, v := range from {
		if same := slices.IndexFunc(rest, func(other any) bool { return reflect.DeepEqual(v, other) }); same >= 0 {
			rest = slices.Delete(rest, same, same+1)
		} else {
			changed = append(changed, i)
		}
	}
	if len(changed) > len(rest) {
		l.Lists = append(l.Lists, ListChange{Path: Render(path), From: len(from), To: len(to)})
		return
	}
	for n, i := range changed {
		l.addInside(item(path, fieldpath.IndexElement(i)), from[i], rest[n])
	}
}

// addInside is addInList for a value of such a list: it is the manifest's with
// all in it, so whatever goes was dropped there. A value for another is no loss.
func (l *Loss) addInside(path fieldpath.Path, from, to any) {
	switch from := from.(type) {
	case map[string]any:
		fields, ok := to.(map[string]any)
		for name, v := range from {
			switch at := field(path, name); {
			case !ok || v == nil:
			case fields[name] == nil:
				l.Removed = append(l.Removed, Render(at))
			default:
				l.addInside(at, v, fields[name])
			}
		}
	case []any:
		if list, ok := to.([]any); ok {
			l.addInList(path, from, list)
		}
	}
}

// Kept are the fields one manager holds; Manager is empty when nobody does.
type Kept struct {
	Manager string
	Paths   []string
}

// KeptBy lists what stays of the object although the manifest lacks it. bare is
// the object as the manifest alone would make it: what differs is what others
// add. Without it (nil: the API server refused such an object) the owners'
// records are listed, defaults they sent included.
func KeptBy(after *unstructured.Unstructured, bare, manifest map[string]any, manager string, shapes Shapes) []Kept {
	owners := ownersBut(after, manager)
	paths := map[string]fieldpath.Path{}
	stays := func(path fieldpath.Path) {
		if _, written := Lookup(manifest, path); !written {
			paths[Render(path)] = path
		}
	}
	if bare != nil {
		shapes.compareAt(nil, after.Object, bare, func(d difference) { stays(d.path) })
		return groupByOwner(paths, owners)
	}
	for _, fields := range owners {
		for path := range fields.Leaves().All() {
			top := topOf(path, manifest)
			if _, there := Lookup(after.Object, top); there && !isServiceField(top) {
				stays(top)
			}
		}
	}
	return groupByOwner(paths, owners)
}

// ownersBut are the fields of every manager but one. What controllers report
// in status is nobody's wish.
func ownersBut(object *unstructured.Unstructured, manager string) map[string]*fieldpath.Set {
	owners := map[string]*fieldpath.Set{}
	for _, entry := range object.GetManagedFields() {
		if entry.Manager == manager || entry.Subresource == "status" || owners[entry.Manager] != nil {
			continue
		}
		owners[entry.Manager] = Fields(object, func(e metav1.ManagedFieldsEntry) bool {
			return e.Manager == entry.Manager && e.Subresource != "status"
		})
	}
	return owners
}

func groupByOwner(paths map[string]fieldpath.Path, owners map[string]*fieldpath.Set) []Kept {
	groups := map[string][]string{}
	for name, path := range paths {
		held := false
		for manager, fields := range owners {
			if Covers(fields, path) {
				held = true
				groups[manager] = append(groups[manager], name)
			}
		}
		// A finalizer nobody is recorded for is the API server's own protection.
		if !held && !strings.HasPrefix(name, "metadata.finalizers") {
			groups[""] = append(groups[""], name)
		}
	}
	out := make([]Kept, 0, len(groups))
	for manager, list := range groups {
		slices.Sort(list)
		out = append(out, Kept{Manager: manager, Paths: list})
	}
	slices.SortFunc(out, func(a, b Kept) int { return strings.Compare(a.Manager, b.Manager) })
	return out
}

// topOf shortens a path into a list item the manifest lacks to the item: a
// container of others is one line, not one per field.
func topOf(path fieldpath.Path, manifest map[string]any) fieldpath.Path {
	for n := 1; n < len(path); n++ {
		if path[n-1].FieldName == nil {
			if _, written := Lookup(manifest, path[:n]); !written {
				return path[:n]
			}
		}
	}
	return path
}

// Overridden are the manifest's values the object does not have after the
// write: a webhook or a controller's defaulting changed them.
func Overridden(manifest, after map[string]any, shapes Shapes) []string {
	var out []string
	for name, v := range manifest {
		if name != "apiVersion" && name != "kind" && name != "status" {
			shapes.overridden(fieldpath.Path{fieldpath.FieldNameElement(name)}, v, after[name], &out)
		}
	}
	slices.Sort(out)
	return out
}

func (s Shapes) overridden(path fieldpath.Path, want, got any, out *[]string) {
	if isServiceField(path) || isEmpty(want) && (isEmpty(got) || isCollection(want)) {
		return
	}
	switch want := want.(type) {
	case map[string]any:
		if got, ok := got.(map[string]any); ok {
			for name, v := range want {
				s.overridden(field(path, name), v, got[name], out)
			}
			return
		}
	case []any:
		if got, ok := got.([]any); ok && s.overriddenList(path, want, got, out) {
			return
		}
	default:
		if sameScalar(want, got) || isBase64InLines(path, want, got) {
			return
		}
	}
	*out = append(*out, Render(path))
}

// overriddenList is false when the lists cannot be told apart item by item.
func (s Shapes) overriddenList(path fieldpath.Path, want, got []any, out *[]string) bool {
	shape, known := s.at(path)
	if !known {
		if len(want) != len(got) {
			return false
		}
		for i, v := range want {
			s.overridden(item(path, fieldpath.IndexElement(i)), v, got[i], out)
		}
		return true
	}
	names, ok := shape.elements(want)
	gotNames, gotOK := shape.elements(got)
	if !ok || !gotOK {
		return false
	}
	inGot := indexes(gotNames)
	for i, v := range want {
		index, there := inGot[names[i].String()]
		if !there {
			*out = append(*out, Render(item(path, names[i])))
			continue
		}
		s.overridden(item(path, names[i]), v, got[index], out)
	}
	return true
}

func isCollection(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return true
	}
	return false
}

func isEmpty(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case map[string]any:
		return len(v) == 0
	case []any:
		return len(v) == 0
	default:
		return reflect.ValueOf(v).IsZero()
	}
}

// isBase64InLines: the API server joins the lines of a certificate.
func isBase64InLines(path fieldpath.Path, want, got any) bool {
	name := path[len(path)-1].FieldName
	text, ok := want.(string)
	return ok && name != nil && *name == "caBundle" && strings.NewReplacer("\r", "", "\n", "").Replace(text) == got
}

// sameScalar: the API server rewrites a quantity (1024Mi is 1Gi).
func sameScalar(a, b any) bool {
	if value.Equals(value.NewValueInterface(a), value.NewValueInterface(b)) {
		return true
	}
	x, okX := quantity(a)
	y, okY := quantity(b)
	return okX && okY && x.Cmp(y) == 0
}

func quantity(v any) (resource.Quantity, bool) {
	text, ok := v.(string)
	if !ok {
		if text = value.ToString(value.NewValueInterface(v)); isCollection(v) || v == nil {
			return resource.Quantity{}, false
		}
	}
	q, err := resource.ParseQuantity(text)
	return q, err == nil
}

// difference is one field of the old object the new one lacks or has another
// value of.
type difference struct {
	path     fieldpath.Path
	from, to any
	gone     bool
}

// compareAt reports where the new value has less than the old, or something
// else; what it has more is no difference here.
func (s Shapes) compareAt(path fieldpath.Path, from, to any, report func(difference)) {
	if from == nil || isServiceField(path) || reflect.DeepEqual(from, to) {
		return
	}
	switch from := from.(type) {
	case map[string]any:
		if to, ok := to.(map[string]any); ok {
			for name, v := range from {
				s.compareChild(field(path, name), v, to[name], report)
			}
			return
		}
	case []any:
		if to, ok := to.([]any); ok && s.compareLists(path, from, to, report) {
			return
		}
	default:
		if value.Equals(value.NewValueInterface(from), value.NewValueInterface(to)) {
			return
		}
	}
	report(difference{path: path, from: from, to: to})
}

func (s Shapes) compareChild(path fieldpath.Path, from, to any, report func(difference)) {
	if to != nil {
		s.compareAt(path, from, to, report)
		return
	}
	if from == nil || isServiceField(path) {
		return
	}
	// The user's own entries and the items of a list go one by one: their names
	// tell more than the name of the whole.
	switch from := from.(type) {
	case map[string]any:
		if entryMaps[Render(path)] {
			s.compareAt(path, from, map[string]any{}, report)
			return
		}
	case []any:
		if s.compareLists(path, from, nil, report) {
			return
		}
	}
	report(difference{path: path, from: from, gone: true})
}

func (s Shapes) compareLists(path fieldpath.Path, from, to []any, report func(difference)) bool {
	shape, known := s.at(path)
	if !known {
		return false
	}
	names, ok := shape.elements(from)
	toNames, toOK := shape.elements(to)
	if !ok || !toOK {
		return false
	}
	inTo := indexes(toNames)
	for i, element := range names {
		var other any
		if index, there := inTo[element.String()]; there {
			other = to[index]
		}
		s.compareChild(item(path, element), from[i], other, report)
	}
	return true
}

// serviceFields the API server and kubectl keep for themselves.
var serviceFields = map[string]bool{
	"managedFields": true, "resourceVersion": true, "generation": true,
	"creationTimestamp": true, "uid": true, "selfLink": true,
}

// serviceAnnotations count the versions of a workload for its controller.
var serviceAnnotations = map[string]bool{
	LastApplied:                                 true,
	"deployment.kubernetes.io/revision":         true,
	"deprecated.daemonset.template.generation":  true,
	"deployment.kubernetes.io/desired-replicas": true,
	"deployment.kubernetes.io/max-replicas":     true,
	"deployment.kubernetes.io/revision-history": true,
}

func isServiceField(path fieldpath.Path) bool {
	if len(path) < 2 || path[0].FieldName == nil || *path[0].FieldName != "metadata" || path[1].FieldName == nil {
		return false
	}
	if len(path) == 3 && path[2].FieldName != nil {
		return *path[1].FieldName == "annotations" && serviceAnnotations[*path[2].FieldName]
	}
	return len(path) == 2 && serviceFields[*path[1].FieldName]
}

// entryMaps hold the user's own entries.
var entryMaps = map[string]bool{
	"data": true, "binaryData": true, "metadata.labels": true, "metadata.annotations": true,
}
