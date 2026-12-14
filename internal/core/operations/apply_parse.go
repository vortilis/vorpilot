// apply_parse.go — the manifest of an ApplyManifest request into the objects
// to apply.
//
// The text is read the way `kubectl apply -f` reads a file:
// k8s.io/apimachinery's YAMLOrJSONDecoder takes JSON (one object or a stream
// of them), YAML in any style — a flow mapping starts with "{" too, so the
// first character says nothing about the format — several documents, a
// separator followed by spaces or a comment, and CRLF line ends. A separator
// followed by anything else is an error, as in kubectl. Empty documents (a
// separator alone, only comments) are skipped.
//
// A List — kind "List", or any "*List" kind with an items array — and a JSON
// array stand for their items, each applied as its own object; a list inside
// a list too. Every object must name its apiVersion and kind.
//
// Errors name the document as a person counts them: the Nth document that has
// content, and the item within a list.
package operations

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	utiljson "k8s.io/apimachinery/pkg/util/json"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
)

// manifestSniffBytes is how far the decoder looks for a leading "{" before
// trying JSON (kubectl's value); a failed JSON attempt falls back to YAML.
const manifestSniffBytes = 4096

// parseManifest returns the objects of a manifest in their order, lists
// expanded. An empty result is not an error here; the caller refuses it.
func parseManifest(manifest string) ([]*unstructured.Unstructured, error) {
	decoder := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(manifest), manifestSniffBytes)
	var objects []*unstructured.Unstructured
	documents := 0
	for {
		var raw runtime.RawExtension
		if err := decoder.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				return objects, nil
			}
			return nil, fmt.Errorf("document %d: %w", documents+1, err)
		}
		content := bytes.TrimSpace(raw.Raw)
		if len(content) == 0 || bytes.Equal(content, []byte("null")) {
			continue
		}
		documents++
		var value interface{}
		if err := utiljson.Unmarshal(content, &value); err != nil {
			return nil, fmt.Errorf("document %d: %w", documents, err)
		}
		found, err := manifestObjects(value, fmt.Sprintf("document %d", documents))
		if err != nil {
			return nil, err
		}
		objects = append(objects, found...)
	}
}

// manifestObjects turns one decoded value into the objects it stands for:
// itself, or the items of an array or a List. where names it in errors.
func manifestObjects(value interface{}, where string) ([]*unstructured.Unstructured, error) {
	if items, ok := value.([]interface{}); ok {
		return listObjects(items, where)
	}
	object, ok := value.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("%s: not a Kubernetes object", where)
	}
	if items, ok := manifestListItems(object); ok {
		return listObjects(items, where)
	}
	var missing []string
	if s, _ := object["apiVersion"].(string); s == "" {
		missing = append(missing, "apiVersion")
	}
	if s, _ := object["kind"].(string); s == "" {
		missing = append(missing, "kind")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%s: missing %s", where, strings.Join(missing, " and "))
	}
	return []*unstructured.Unstructured{{Object: object}}, nil
}

// listObjects expands the items of a list, in order.
func listObjects(items []interface{}, where string) ([]*unstructured.Unstructured, error) {
	var objects []*unstructured.Unstructured
	for i, item := range items {
		found, err := manifestObjects(item, fmt.Sprintf("%s, item %d", where, i+1))
		if err != nil {
			return nil, err
		}
		objects = append(objects, found...)
	}
	return objects, nil
}

// manifestListItems reports whether an object is a list and returns its
// items. kind "List" is one even without items: an empty list, Scout's choice
// (kubectl sends it to the API, which has no such type). Another "*List" kind
// only with an items array, so that a resource whose kind merely ends in
// "List" is applied as itself. Items must name their apiVersion and kind;
// unlike kubectl, a typed list's items do not inherit them from the list.
func manifestListItems(object map[string]interface{}) ([]interface{}, bool) {
	kind, _ := object["kind"].(string)
	if !strings.HasSuffix(kind, "List") {
		return nil, false
	}
	items, isArray := object["items"].([]interface{})
	if kind == "List" && object["items"] == nil {
		return nil, true
	}
	return items, isArray
}
