package ownership

import (
	"strconv"
	"strings"

	"sigs.k8s.io/structured-merge-diff/v6/fieldpath"
	"sigs.k8s.io/structured-merge-diff/v6/value"
)

// Shapes tells how the lists of an object are merged, learned from the paths of
// its managed fields: by key fields, as a set of values, or — when no path goes
// into the list — as one value.
type Shapes map[string]listShape

type listShape struct {
	keys []string // empty: a set of values
}

// ShapesOf learns the lists the sets have paths into.
func ShapesOf(sets ...*fieldpath.Set) Shapes {
	shapes := Shapes{}
	for _, set := range sets {
		for path := range set.All() {
			shapes.learn(path)
		}
	}
	return shapes
}

func (s Shapes) learn(path fieldpath.Path) {
	for i, element := range path {
		switch {
		case element.Key != nil:
			at := shapeKey(path[:i])
			// An item may lack a key field that has no default: the longest wins.
			if len(*element.Key) > len(s[at].keys) {
				names := make([]string, 0, len(*element.Key))
				for _, field := range *element.Key {
					names = append(names, field.Name)
				}
				s[at] = listShape{keys: names}
			}
		case element.Value != nil:
			if _, known := s[shapeKey(path[:i])]; !known {
				s[shapeKey(path[:i])] = listShape{}
			}
		}
	}
}

func (s Shapes) at(path fieldpath.Path) (listShape, bool) {
	shape, ok := s[shapeKey(path)]
	return shape, ok
}

// shapeKey names the list at path whatever items are on the way to it.
func shapeKey(path fieldpath.Path) string {
	var b strings.Builder
	for _, element := range path {
		if element.FieldName != nil {
			b.WriteString(*element.FieldName)
		}
		b.WriteByte(0)
	}
	return b.String()
}

// element is how the shape's list names item; false for an item without any of
// the key fields.
func (s listShape) element(item any) (fieldpath.PathElement, bool) {
	if len(s.keys) == 0 {
		return fieldpath.ValueElement(value.NewValueInterface(item)), true
	}
	fields, ok := item.(map[string]any)
	if !ok {
		return fieldpath.PathElement{}, false
	}
	var key []value.Field
	for _, name := range s.keys {
		if v := fields[name]; v != nil {
			key = append(key, value.Field{Name: name, Value: value.NewValueInterface(v)})
		}
	}
	return fieldpath.KeyElement(key...), len(key) > 0
}

// elements names every item of the list; false when one cannot be named.
func (s listShape) elements(list []any) ([]fieldpath.PathElement, bool) {
	out := make([]fieldpath.PathElement, len(list))
	for i, v := range list {
		var ok bool
		if out[i], ok = s.element(v); !ok {
			return nil, false
		}
	}
	return out, true
}

// indexes finds the items by their names, the first of two equal ones.
func indexes(elements []fieldpath.PathElement) map[string]int {
	out := make(map[string]int, len(elements))
	for i, element := range elements {
		if _, taken := out[element.String()]; !taken {
			out[element.String()] = i
		}
	}
	return out
}

// Complete gives the items of the manifest's lists the key fields the manifest
// leaves to their defaults, as the API server did when it recorded them in
// applied: `containerPort: 80` is the port 80/TCP. Without them an item would
// not be found again in the object. The manifest is changed.
func Complete(manifest map[string]any, applied *fieldpath.Set) {
	complete(manifest, applied)
}

func complete(node any, set *fieldpath.Set) {
	switch node := node.(type) {
	case map[string]any:
		for name, v := range node {
			if child, ok := set.Children.Get(fieldpath.FieldNameElement(name)); ok {
				complete(v, child)
			}
		}
	case []any:
		recorded := itemsOf(set)
		for _, v := range node {
			element, ok := recordedAs(v, recorded, node)
			if !ok {
				continue
			}
			fill(v, element)
			if child, ok := set.Children.Get(element); ok {
				complete(v, child)
			}
		}
	}
}

// itemsOf are the items the set has, themselves or fields of.
func itemsOf(set *fieldpath.Set) []fieldpath.PathElement {
	var items []fieldpath.PathElement
	for element := range set.Members.All() {
		items = append(items, element)
	}
	for element := range set.Children.All() {
		if !set.Members.Has(element) {
			items = append(items, element)
		}
	}
	return items
}

// recordedAs finds the name an item was recorded under: the one all its own key
// fields agree with and no other item of the list has in full.
func recordedAs(v any, recorded []fieldpath.PathElement, list []any) (fieldpath.PathElement, bool) {
	fields, ok := v.(map[string]any)
	if !ok {
		return fieldpath.PathElement{}, false
	}
	var found *fieldpath.PathElement
	for _, element := range recorded {
		if element.Key == nil {
			continue
		}
		if isItem(v, element) {
			return element, true
		}
		if found == nil && agrees(fields, element) && findItem(list, element) < 0 {
			found = &element
		}
	}
	if found == nil {
		return fieldpath.PathElement{}, false
	}
	return *found, true
}

func agrees(fields map[string]any, element fieldpath.PathElement) bool {
	matched := false
	for _, key := range *element.Key {
		v := fields[key.Name]
		if v == nil {
			continue
		}
		if !value.Equals(value.NewValueInterface(v), key.Value) {
			return false
		}
		matched = true
	}
	return matched
}

func fill(v any, element fieldpath.PathElement) {
	fields, _ := v.(map[string]any)
	for _, key := range *element.Key {
		if fields[key.Name] == nil {
			fields[key.Name] = key.Value.Unstructured()
		}
	}
}

// CompletePorts is Complete without the API server's record, for Kubernetes' own
// types: the only key field with a default they have is the protocol of a port.
// false: an item lacks another one, and nothing tells which item it is.
func CompletePorts(manifest map[string]any, shapes Shapes) bool {
	return shapes.completePorts(nil, manifest)
}

func (s Shapes) completePorts(path fieldpath.Path, node any) bool {
	switch node := node.(type) {
	case map[string]any:
		for name, v := range node {
			if !s.completePorts(field(path, name), v) {
				return false
			}
		}
	case []any:
		shape, known := s.at(path)
		if !known || len(shape.keys) == 0 {
			return true
		}
		for _, v := range node {
			if !shape.completePort(v) {
				return false
			}
			element, _ := shape.element(v)
			if !s.completePorts(item(path, element), v) {
				return false
			}
		}
	}
	return true
}

func (s listShape) completePort(item any) bool {
	fields, ok := item.(map[string]any)
	if !ok {
		return false
	}
	for _, name := range s.keys {
		if fields[name] != nil {
			continue
		}
		if name != "protocol" {
			return false
		}
		fields[name] = "TCP"
	}
	return true
}

// findItem is the index of the list's item element names, -1 without one.
func findItem(list []any, element fieldpath.PathElement) int {
	if element.Index != nil {
		if *element.Index < len(list) {
			return *element.Index
		}
		return -1
	}
	for i, item := range list {
		if isItem(item, element) {
			return i
		}
	}
	return -1
}

func isItem(item any, element fieldpath.PathElement) bool {
	if element.Value != nil {
		return value.Equals(value.NewValueInterface(item), *element.Value)
	}
	fields, ok := item.(map[string]any)
	if !ok || element.Key == nil {
		return false
	}
	for _, key := range *element.Key {
		v := fields[key.Name]
		if v == nil || !value.Equals(value.NewValueInterface(v), key.Value) {
			return false
		}
	}
	return true
}

// Lookup finds the value at path in an object or a completed manifest. null is
// no value.
func Lookup(object map[string]any, path fieldpath.Path) (any, bool) {
	var node any = object
	for _, element := range path {
		switch parent := node.(type) {
		case map[string]any:
			if element.FieldName == nil {
				return nil, false
			}
			child, ok := parent[*element.FieldName]
			if !ok {
				return nil, false
			}
			node = child
		case []any:
			index := findItem(parent, element)
			if index < 0 {
				return nil, false
			}
			node = parent[index]
		default:
			return nil, false
		}
	}
	return node, node != nil
}

// Shown is what the object has at the manifest's fields: what a user who is
// shown a deploy sees change. Without the status and the fields the API server
// keeps for itself, which change all the time.
func (s Shapes) Shown(object, manifest map[string]any) any {
	return s.shown(nil, object, manifest)
}

func (s Shapes) shown(path fieldpath.Path, node, written any) any {
	switch written := written.(type) {
	case map[string]any:
		fields, ok := node.(map[string]any)
		if !ok {
			return node
		}
		out := map[string]any{}
		for name, v := range written {
			at := field(path, name)
			if there, ok := fields[name]; ok && !isServiceField(at) && !isStatus(at) {
				out[name] = s.shown(at, there, v)
			}
		}
		return out
	case []any:
		items, _ := node.([]any)
		shape, known := s.at(path)
		names, ok := shape.elements(items)
		writtenNames, writtenOK := shape.elements(written)
		if !known || !ok || !writtenOK {
			return node
		}
		at := indexes(names)
		out := map[string]any{}
		for i, name := range writtenNames {
			if index, there := at[name.String()]; there {
				out[name.String()] = s.shown(item(path, name), items[index], written[i])
			}
		}
		return out
	}
	return node
}

// field and item extend a path without sharing its memory.
func field(path fieldpath.Path, name string) fieldpath.Path {
	return item(path, fieldpath.FieldNameElement(name))
}

func item(path fieldpath.Path, element fieldpath.PathElement) fieldpath.Path {
	return append(path[:len(path):len(path)], element)
}

// Render writes a path as people do: spec.containers[name="app"].image,
// metadata.annotations["example.com/a"].
func Render(path fieldpath.Path) string {
	var b strings.Builder
	for i, element := range path {
		switch {
		case element.FieldName != nil && isPlainName(*element.FieldName):
			if i > 0 {
				b.WriteByte('.')
			}
			b.WriteString(*element.FieldName)
		case element.FieldName != nil:
			b.WriteString("[" + strconv.Quote(*element.FieldName) + "]")
		case element.Value != nil:
			b.WriteString("[" + scalar((*element.Value).Unstructured()) + "]")
		default:
			b.WriteString(element.String())
		}
	}
	return b.String()
}

func isPlainName(name string) bool {
	return name != "" && strings.IndexFunc(name, func(r rune) bool {
		return r != '-' && r != '_' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
	}) < 0
}

func scalar(v any) string {
	if text, ok := v.(string); ok {
		return strconv.Quote(text)
	}
	return value.ToString(value.NewValueInterface(v))
}
