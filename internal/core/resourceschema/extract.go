// extract.go picks the schema of one kind out of the components of an
// OpenAPI v3 document and collects the components it references. References
// are not expanded: the answer is the kind schema plus a dictionary of the
// reachable components, which is about half the size of the expanded tree
// (Pod: ~229 KB against ~505 KB) and keeps recursive components finite.
//
// While copying, each node is normalized for the form:
//   - a single-element allOf (how built-in kinds wrap every $ref with its own
//     description and default) is merged into the node, the node's own keys
//     win;
//   - descriptions are cut to maxDescriptionRunes;
//   - the root status is dropped: the form never shows it, and the components
//     reachable only through it are not sent.
package resourceschema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// maxDescriptionRunes is the length a description is cut to; the form shows
// descriptions as one-line hints.
const maxDescriptionRunes = 200

// componentRefPrefix is how OpenAPI v3 documents of Kubernetes reference
// components.
const componentRefPrefix = "#/components/schemas/"

// ErrKindNotFound reports a group-version document without the kind.
var ErrKindNotFound = errors.New("kind not found in the OpenAPI document")

// ErrResponseTooLarge reports a kind whose schema and definitions together
// exceed the configured answer size.
var ErrResponseTooLarge = errors.New("schema of the kind exceeds the response size limit")

// GVK names the kind to extract.
type GVK struct {
	Group   string
	Version string
	Kind    string
}

// Result is the extracted kind schema and the components it reaches, both
// as JSON.
type Result struct {
	Schema      []byte
	Definitions []byte
}

// Extract returns the schema of gvk and the components reachable from it.
// schemas is read only, so one ReadSchemas result may serve several callers.
// maxBytes bounds len(Schema)+len(Definitions).
func Extract(schemas map[string]json.RawMessage, gvk GVK, maxBytes int) (Result, error) {
	name, err := findKind(schemas, gvk)
	if err != nil {
		return Result{}, err
	}
	root, err := decodeNode(schemas[name])
	if err != nil {
		return Result{}, fmt.Errorf("component %s: %w", name, err)
	}
	dropRootStatus(root)

	seen := map[string]bool{}
	var queue []string
	addRef := func(component string) {
		if !seen[component] {
			seen[component] = true
			queue = append(queue, component)
		}
	}
	root = normalize(root, addRef)

	definitions := map[string]any{}
	for len(queue) > 0 {
		component := queue[0]
		queue = queue[1:]
		raw, ok := schemas[component]
		if !ok {
			continue // a dangling reference: the form treats the node as free
		}
		node, err := decodeNode(raw)
		if err != nil {
			return Result{}, fmt.Errorf("component %s: %w", component, err)
		}
		definitions[component] = normalize(node, addRef)
	}

	schemaJSON, err := marshal(root)
	if err != nil {
		return Result{}, err
	}
	definitionsJSON, err := marshal(definitions)
	if err != nil {
		return Result{}, err
	}
	if len(schemaJSON)+len(definitionsJSON) > maxBytes {
		return Result{}, fmt.Errorf("%w: %d bytes, limit %d", ErrResponseTooLarge,
			len(schemaJSON)+len(definitionsJSON), maxBytes)
	}
	return Result{Schema: schemaJSON, Definitions: definitionsJSON}, nil
}

// findKind returns the component whose x-kubernetes-group-version-kind lists
// gvk. Components are tried in name order so the answer does not depend on map
// iteration; most are skipped by a byte search before any parsing.
func findKind(schemas map[string]json.RawMessage, gvk GVK) (string, error) {
	quotedKind, err := json.Marshal(gvk.Kind)
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(schemas))
	for name := range schemas {
		names = append(names, name)
	}
	sort.Strings(names)
	gvkKey := []byte(`"x-kubernetes-group-version-kind"`)
	for _, name := range names {
		raw := schemas[name]
		if !bytes.Contains(raw, quotedKind) || !bytes.Contains(raw, gvkKey) {
			continue
		}
		var probe struct {
			GVK []GVK `json:"x-kubernetes-group-version-kind"`
		}
		if err := json.Unmarshal(raw, &probe); err != nil {
			continue
		}
		for _, candidate := range probe.GVK {
			if candidate == gvk {
				return name, nil
			}
		}
	}
	return "", fmt.Errorf("%w: %s/%s %s", ErrKindNotFound, gvk.Group, gvk.Version, gvk.Kind)
}

// decodeNode parses one component keeping numbers as written: a maximum of
// 2^63-1 must not turn into a float.
func decodeNode(raw json.RawMessage) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var node map[string]any
	if err := dec.Decode(&node); err != nil {
		return nil, err
	}
	return node, nil
}

// dropRootStatus removes status from the root properties and required list.
func dropRootStatus(root map[string]any) {
	if properties, ok := root["properties"].(map[string]any); ok {
		delete(properties, "status")
	}
	if required, ok := root["required"].([]any); ok {
		kept := required[:0]
		for _, field := range required {
			if field != "status" {
				kept = append(kept, field)
			}
		}
		root["required"] = kept
	}
}

// normalize rewrites node in place (merging a single-element allOf may return
// a new map) and reports every component it references to addRef. Only schema
// positions are walked, so values such as default or example are copied as
// they are.
func normalize(node map[string]any, addRef func(string)) map[string]any {
	node = mergeSingleAllOf(node)
	if description, ok := node["description"].(string); ok {
		node["description"] = trimDescription(description)
	}
	if ref, ok := node["$ref"].(string); ok {
		if component, ok := componentName(ref); ok {
			addRef(component)
		}
	}
	normalizeChildren(node, addRef)
	return node
}

// normalizeChildren normalizes the subschemas of node in place.
func normalizeChildren(node map[string]any, addRef func(string)) {
	for _, key := range []string{"properties", "patternProperties"} {
		if children, ok := node[key].(map[string]any); ok {
			for name, child := range children {
				children[name] = normalizeAny(child, addRef)
			}
		}
	}
	for _, key := range []string{"items", "additionalProperties", "not"} {
		if child, ok := node[key]; ok {
			node[key] = normalizeAny(child, addRef)
		}
	}
	for _, key := range []string{"allOf", "oneOf", "anyOf", "prefixItems"} {
		if list, ok := node[key].([]any); ok {
			for i, child := range list {
				list[i] = normalizeAny(child, addRef)
			}
		}
	}
}

// normalizeAny normalizes a subschema and leaves anything else (a boolean
// additionalProperties, say) as it is.
func normalizeAny(value any, addRef func(string)) any {
	if schema, ok := value.(map[string]any); ok {
		return normalize(schema, addRef)
	}
	return value
}

// mergeSingleAllOf folds {"allOf":[X], k: v...} into X with the node's own
// keys on top, repeatedly, since X may carry its own single allOf.
func mergeSingleAllOf(node map[string]any) map[string]any {
	for {
		list, ok := node["allOf"].([]any)
		if !ok || len(list) != 1 {
			return node
		}
		inner, ok := list[0].(map[string]any)
		if !ok {
			return node
		}
		merged := make(map[string]any, len(inner)+len(node))
		for key, value := range inner {
			merged[key] = value
		}
		for key, value := range node {
			if key != "allOf" {
				merged[key] = value
			}
		}
		node = merged
	}
}

// componentName returns the component a $ref points to, unescaping the JSON
// pointer; a reference elsewhere is not followed.
func componentName(ref string) (string, bool) {
	if !strings.HasPrefix(ref, componentRefPrefix) {
		return "", false
	}
	name := strings.TrimPrefix(ref, componentRefPrefix)
	name = strings.ReplaceAll(name, "~1", "/")
	name = strings.ReplaceAll(name, "~0", "~")
	return name, name != ""
}

func trimDescription(description string) string {
	if utf8.RuneCountInString(description) <= maxDescriptionRunes {
		return description
	}
	runes := []rune(description)
	return strings.TrimRight(string(runes[:maxDescriptionRunes]), " \n") + "…"
}

// marshal encodes without HTML escaping: descriptions are full of "<" and
// ">", and < would only make the answer longer.
func marshal(value any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}
