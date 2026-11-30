// Package extractors provides common extraction functions and resource-specific extractors.
//
// Common functions are reused across different resource extractors:
// - ExtractName, ExtractNamespace - basic metadata
// - ExtractAge, ExtractCreationTimestamp - time handling
// - ExtractLabels, ExtractSelector - label formatting
// - ExtractContainers, ExtractImages - container info
//
// All functions follow graceful degradation: return fallback values instead of errors.
package extractors

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/duration"
	"vortilis.com/vorpilot/internal/core/objnum"
	"vortilis.com/vorpilot/internal/core/printers"
)

// ErrorValue is returned when extraction fails
const ErrorValue = "<error>"

// UnknownValue is returned when data is missing
const UnknownValue = "<unknown>"

// NoneValue is returned for empty collections
const NoneValue = "<none>"

func columnDef(name, columnType, format, description string, priority int32) printers.ColumnDef {
	return printers.ColumnDef{
		Name: name, Type: columnType, Format: format, Description: description, Priority: priority,
	}
}

func nameAgeColumns(nameDescription string) []printers.ColumnDef {
	return []printers.ColumnDef{
		columnDef("NAME", "string", "name", nameDescription, 0),
		columnDef("AGE", "string", "date-time", "Time since creation", 0),
	}
}

func extractNameAge(obj map[string]any) printers.ExtractionResult {
	return printers.ExtractionResult{
		Cells:             []string{ExtractName(obj), ExtractAge(obj)},
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

func extractBindingSubjects(obj map[string]any) (users, groups, serviceAccounts string) {
	subjects, ok := obj["subjects"].([]any)
	if !ok || len(subjects) == 0 {
		return NoneValue, NoneValue, NoneValue
	}

	var userList, groupList, serviceAccountList []string
	for _, value := range subjects {
		subject, ok := value.(map[string]any)
		if !ok {
			continue
		}
		name, _ := subject["name"].(string)
		if name == "" {
			continue
		}
		switch kind, _ := subject["kind"].(string); kind {
		case "User":
			userList = append(userList, name)
		case "Group":
			groupList = append(groupList, name)
		case "ServiceAccount":
			namespace, _ := subject["namespace"].(string)
			if namespace != "" {
				name = namespace + "/" + name
			}
			serviceAccountList = append(serviceAccountList, name)
		}
	}

	return joinedOrNone(userList), joinedOrNone(groupList), joinedOrNone(serviceAccountList)
}

func joinedOrNone(values []string) string {
	if len(values) == 0 {
		return NoneValue
	}
	return strings.Join(values, ", ")
}

func addStructuredValue(data map[string]any, key string, value any) map[string]any {
	if data == nil {
		data = map[string]any{}
	}
	data[key] = value
	return data
}

// ExtractName extracts the name from object metadata.
// Returns "<unknown>" if not found.
func ExtractName(obj map[string]any) string {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return UnknownValue
	}
	name, ok := metadata["name"].(string)
	if !ok {
		return UnknownValue
	}
	return name
}

// ExtractNamespace extracts the namespace from object metadata.
// Returns empty string for cluster-scoped resources.
func ExtractNamespace(obj map[string]any) string {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return ""
	}
	ns, _ := metadata["namespace"].(string)
	return ns
}

// ExtractCreationTimestamp extracts and parses the creationTimestamp from object metadata.
// Returns zero time if not found or unparseable.
func ExtractCreationTimestamp(obj map[string]any) time.Time {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return time.Time{}
	}

	tsStr, ok := metadata["creationTimestamp"].(string)
	if !ok {
		return time.Time{}
	}

	// K8s timestamps are in RFC3339 format
	ts, err := time.Parse(time.RFC3339, tsStr)
	if err != nil {
		return time.Time{}
	}
	return ts
}

// ExtractAge extracts the age as human-readable duration.
// Uses kubernetes duration formatting (e.g., "5d", "2h", "30m", "5s").
// Returns "<unknown>" if creation timestamp not found.
func ExtractAge(obj map[string]any) string {
	ts := ExtractCreationTimestamp(obj)
	if ts.IsZero() {
		return UnknownValue
	}
	return duration.HumanDuration(time.Since(ts))
}

// ExtractAgeFrom calculates age from a given reference time.
// Useful for testing with fixed time.
func ExtractAgeFrom(obj map[string]any, now time.Time) string {
	ts := ExtractCreationTimestamp(obj)
	if ts.IsZero() {
		return UnknownValue
	}
	return duration.HumanDuration(now.Sub(ts))
}

// ExtractLabels extracts labels as a comma-separated string.
// Format: "key1=value1,key2=value2" (sorted by key for consistency)
// Returns "<none>" if no labels.
func ExtractLabels(obj map[string]any) string {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return NoneValue
	}

	labels, ok := metadata["labels"].(map[string]any)
	if !ok || len(labels) == 0 {
		return NoneValue
	}

	// Sort keys for consistent output
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(labels))
	for _, k := range keys {
		v, _ := labels[k].(string)
		parts = append(parts, k+"="+v)
	}

	return strings.Join(parts, ",")
}

// ExtractLabelsMap extracts labels as map[string]string for structured_data.
// Unlike ExtractLabels() which returns formatted string for cells,
// this returns the raw map for JSON serialization in structured_data.
// Returns nil if no labels (not empty map).
func ExtractLabelsMap(obj map[string]any) map[string]string {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return nil
	}

	labels, ok := metadata["labels"].(map[string]any)
	if !ok || len(labels) == 0 {
		return nil
	}

	result := make(map[string]string, len(labels))
	for k, v := range labels {
		if s, ok := v.(string); ok {
			result[k] = s
		}
	}

	if len(result) == 0 {
		return nil
	}
	return result
}

// StringMapToAnyMap converts map[string]string to map[string]any.
// Required for structpb.NewStruct compatibility which doesn't support map[string]string.
func StringMapToAnyMap(m map[string]string) map[string]any {
	if m == nil {
		return nil
	}
	result := make(map[string]any, len(m))
	for k, v := range m {
		result[k] = v
	}
	return result
}

// StringSliceToAnySlice converts []string to []any.
// Required for structpb.NewStruct compatibility which doesn't support []string.
//
// IMPORTANT: Always use this helper when adding string slices to structured_data.
// structpb.NewStruct() will SILENTLY FAIL if it encounters []string,
// causing the entire structured_data to be nil!
//
// Example:
//
//	result["externalIPs"] = StringSliceToAnySlice(ips)  // Correct
//	result["externalIPs"] = ips                         // WRONG - will break all structured_data
func StringSliceToAnySlice(s []string) []any {
	if s == nil {
		return nil
	}
	result := make([]any, len(s))
	for i, v := range s {
		result[i] = v
	}
	return result
}

// BuildStructuredData builds structured_data map with labels and timestamps.
// Uses ExtractLabelsMap (not ExtractLabels) for map output.
// Adds creationTimestamp and deletionTimestamp (RFC3339 strings) from metadata.
// Returns nil if no labels and no timestamps.
// Note: Labels are converted to map[string]any for structpb compatibility.
func BuildStructuredData(obj map[string]any) map[string]any {
	var result map[string]any
	if labels := ExtractLabelsMap(obj); labels != nil {
		result = map[string]any{"labels": StringMapToAnyMap(labels)}
	}
	return printers.AddTimestampsToStructuredData(result, obj)
}

// ExtractSelector extracts a label selector as a comma-separated string.
// Handles both matchLabels and raw selector strings.
// Returns "<none>" if no selector.
func ExtractSelector(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	// Try .spec.selector.matchLabels first (Deployment, ReplicaSet, etc.)
	selector, ok := spec["selector"].(map[string]any)
	if ok {
		matchLabels, ok := selector["matchLabels"].(map[string]any)
		if ok && len(matchLabels) > 0 {
			return formatLabels(matchLabels)
		}
	}

	// Try .spec.selector as string (older style)
	selectorStr, ok := spec["selector"].(string)
	if ok {
		return selectorStr
	}

	return NoneValue
}

// formatLabels formats a labels map as "key1=value1,key2=value2"
func formatLabels(labels map[string]any) string {
	if len(labels) == 0 {
		return NoneValue
	}

	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(labels))
	for _, k := range keys {
		v, _ := labels[k].(string)
		parts = append(parts, k+"="+v)
	}

	return strings.Join(parts, ",")
}

// ExtractContainerNames extracts container names from pod spec.
// Returns comma-separated list of container names.
// Works with both Pod objects and objects with .spec.template.spec.containers
func ExtractContainerNames(obj map[string]any) string {
	containers := getContainers(obj)
	if len(containers) == 0 {
		return NoneValue
	}

	names := make([]string, 0, len(containers))
	for _, c := range containers {
		container, ok := c.(map[string]any)
		if !ok {
			continue
		}
		name, ok := container["name"].(string)
		if ok {
			names = append(names, name)
		}
	}

	if len(names) == 0 {
		return NoneValue
	}
	return strings.Join(names, ",")
}

// ExtractContainerImages extracts container images from pod spec.
// Returns comma-separated list of images.
func ExtractContainerImages(obj map[string]any) string {
	containers := getContainers(obj)
	if len(containers) == 0 {
		return NoneValue
	}

	images := make([]string, 0, len(containers))
	for _, c := range containers {
		container, ok := c.(map[string]any)
		if !ok {
			continue
		}
		image, ok := container["image"].(string)
		if ok {
			images = append(images, image)
		}
	}

	if len(images) == 0 {
		return NoneValue
	}
	return strings.Join(images, ",")
}

// getContainers extracts containers array from object.
// Tries both Pod structure (.spec.containers) and
// workload structure (.spec.template.spec.containers).
func getContainers(obj map[string]any) []any {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return nil
	}

	// Try direct .spec.containers (Pod)
	containers, ok := spec["containers"].([]any)
	if ok {
		return containers
	}

	// Try .spec.template.spec.containers (Deployment, ReplicaSet, etc.)
	template, ok := spec["template"].(map[string]any)
	if !ok {
		return nil
	}
	templateSpec, ok := template["spec"].(map[string]any)
	if !ok {
		return nil
	}
	containers, _ = templateSpec["containers"].([]any)
	return containers
}

// numberValue / numberText read an integer field in both shapes it arrives in
// (int64 from informers, float64 from JSON) — objnum, shared with the
// subscription enrichers and the topology matchers.
func numberValue(v any) (int64, bool) { return objnum.Int64(v) }

func numberText(v any) (string, bool) { return objnum.Text(v) }

// ExtractInt64 extracts an int64 value from a nested path.
// Returns 0 if not found. Handles every number shape numberValue does.
func ExtractInt64(obj map[string]any, keys ...string) int64 {
	current := obj
	for i, key := range keys {
		if i == len(keys)-1 {
			// Last key - extract value
			n, _ := numberValue(current[key])
			return n
		}
		// Navigate to nested map
		next, ok := current[key].(map[string]any)
		if !ok {
			return 0
		}
		current = next
	}
	return 0
}

// ExtractString extracts a string value from a nested path.
// Returns empty string if not found.
func ExtractString(obj map[string]any, keys ...string) string {
	current := obj
	for i, key := range keys {
		if i == len(keys)-1 {
			// Last key - extract value
			s, _ := current[key].(string)
			return s
		}
		// Navigate to nested map
		next, ok := current[key].(map[string]any)
		if !ok {
			return ""
		}
		current = next
	}
	return ""
}

// FormatInt64 formats an int64 as string.
func FormatInt64(n int64) string {
	return fmt.Sprintf("%d", n)
}

// FormatReplicas formats replica counts as "ready/desired".
func FormatReplicas(ready, desired int64) string {
	return fmt.Sprintf("%d/%d", ready, desired)
}
