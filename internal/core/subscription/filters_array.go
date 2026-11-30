// Package subscription — array traversal support in field selectors.
//
// This file extends the field selector system of filters.go with the field[]
// syntax for traversing arrays in Kubernetes objects (ownerReferences, containers, volumes).
//
// The main file filters.go holds the scalar model (getObjectFieldValue → string).
// This file adds the multi-value model (getObjectFieldValues → []string)
// and evaluateArrayFieldRule with ANY/NONE match semantics.
//
// Dispatch: evaluateFieldRule (filters.go) checks strings.Contains(rule.Field, "[]")
// and calls evaluateArrayFieldRule for paths with [].
package subscription

import (
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// maxArrayTraversalDepth limits the recursion depth for nested [].
// An array inside an array hardly ever occurs in K8s objects (max depth: 2).
const maxArrayTraversalDepth = 4

// getObjectFieldValues extracts all values at a path, with array support.
// For paths without [] it returns a one-element slice.
// For paths with [] it returns the values from all array elements.
func getObjectFieldValues(obj any, fieldPath string) []string {
	if obj == nil {
		return nil
	}
	pathParts := strings.Split(fieldPath, ".")
	var results []string
	collectFieldValues(obj, pathParts, &results, 0)
	return results
}

// collectFieldValues recursively collects all values at a path.
// It supports the field[] syntax for traversing arrays.
// depth counts the [] levels passed, as a guard against deep recursion.
func collectFieldValues(current any, pathParts []string, results *[]string, depth int) {
	if depth > maxArrayTraversalDepth {
		return
	}

	if len(pathParts) == 0 {
		// Composite types (map, slice) are not added as values —
		// convertToString would return junk like "map[name:... kind:...]"
		switch current.(type) {
		case map[string]any, []any:
			return
		}
		if s := convertToString(current); s != "" {
			*results = append(*results, s)
		}
		return
	}

	if unstruct, ok := current.(*unstructured.Unstructured); ok {
		current = unstruct.Object
	}
	part := pathParts[0]
	remaining := pathParts[1:]
	if strings.HasSuffix(part, "[]") {
		for _, elem := range arrayField(current, strings.TrimSuffix(part, "[]")) {
			collectFieldValues(elem, remaining, results, depth+1)
		}
		return
	}
	if value, exists := scalarField(current, part); exists {
		collectFieldValues(value, remaining, results, depth)
	}
}

func arrayField(current any, field string) []any {
	object, ok := current.(map[string]any)
	if !ok {
		return nil
	}
	items, _ := object[field].([]any)
	return items
}

func scalarField(current any, field string) (any, bool) {
	if object, ok := current.(map[string]any); ok {
		value, exists := object[field]
		return value, exists
	}
	value := getFieldValueByReflection(current, field)
	return value, value != ""
}

// evaluateArrayFieldRule checks a rule for paths with [] (arrays).
// Semantics: = / in → existential (ANY match), != / notin → universal (NONE match).
func (rf *ResourceFilters) evaluateArrayFieldRule(obj any, rule FieldRule) bool {
	values := getObjectFieldValues(obj, rule.Field)

	switch FieldOperator(rule.Operator) {
	case FieldEquals, FieldEqualsEq:
		return anyStringMatches(values, func(value string) bool { return value == rule.Value })

	case FieldNotEquals:
		return !anyStringMatches(values, func(value string) bool { return value == rule.Value })

	case FieldIn:
		return anyStringMatches(values, func(value string) bool { return stringInSlice(value, rule.Values) })

	case FieldNotIn:
		return !anyStringMatches(values, func(value string) bool { return stringInSlice(value, rule.Values) })

	default:
		return false
	}
}

func anyStringMatches(values []string, matches func(string) bool) bool {
	for _, value := range values {
		if matches(value) {
			return true
		}
	}
	return false
}
