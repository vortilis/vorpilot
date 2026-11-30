// fallback.go provides a generic extractor for unknown resource types.
//
// FallbackExtractor provides basic columns (NAME, AGE) for any Kubernetes
// resource that doesn't have a specific extractor registered.
// This ensures all resources can be displayed in table format.
//
// The NAMESPACE column is disabled: the client always has the namespace via
// the object's metadata.namespace or structured_data, so a dedicated column
// in table cells is redundant. The namespaced parameter is kept in the API
// for backward compatibility, but production passes false.
package printers

import (
	"time"

	"k8s.io/apimachinery/pkg/util/duration"
)

// Local constants for fallback extractor
const (
	fallbackUnknownValue = "<unknown>"
	fallbackNoneValue    = "<none>"
)

// FallbackExtractor extracts basic columns for unknown resources.
// Columns: NAME, AGE
// (NAMESPACE is disabled — see the comment in NewFallbackExtractor)
type FallbackExtractor struct {
	namespaced bool // preserved for API compat; not used in production
	columns    []ColumnDef
}

// NewFallbackExtractor creates a new FallbackExtractor.
//
// The namespaced parameter is kept for API backward compatibility, but the
// NAMESPACE column is disabled: the namespace is redundant in table cells,
// because the client always gets it via the object's metadata.namespace or
// structured_data. When subscribed to one namespace, it is known from the
// request. When subscribed to all namespaces, it is available from each object.
//
// To bring the NAMESPACE column back, uncomment the block below and pass
// namespaced=true from printers.go.
func NewFallbackExtractor(namespaced bool) *FallbackExtractor {
	columns := []ColumnDef{
		{
			Name:        "NAME",
			Type:        "string",
			Format:      "name",
			Description: "Name of the resource",
			Priority:    0,
		},
	}

	// The NAMESPACE column is disabled — the namespace is available via the object's metadata.
	// Uncomment if an explicit NAMESPACE column is needed in the fallback table.
	//
	// if namespaced {
	// 	columns = append(columns, ColumnDef{
	// 		Name:        "NAMESPACE",
	// 		Type:        "string",
	// 		Format:      "",
	// 		Description: "Namespace of the resource",
	// 		Priority:    0,
	// 	})
	// }

	columns = append(columns, ColumnDef{
		Name:        "AGE",
		Type:        "string",
		Format:      "date-time",
		Description: "Time since creation",
		Priority:    0,
	})

	return &FallbackExtractor{
		namespaced: false, // always false — NAMESPACE column disabled
		columns:    columns,
	}
}

// Columns returns the column definitions.
func (f *FallbackExtractor) Columns() []ColumnDef {
	return f.columns
}

// Extract extracts cell values from the object.
func (f *FallbackExtractor) Extract(obj map[string]any) ExtractionResult {
	cells := []string{fallbackExtractName(obj)}

	// NAMESPACE extraction is disabled — see the comment in NewFallbackExtractor.
	// if f.namespaced {
	// 	ns := fallbackExtractNamespace(obj)
	// 	if ns == "" {
	// 		ns = fallbackNoneValue
	// 	}
	// 	cells = append(cells, ns)
	// }

	cells = append(cells, fallbackExtractAge(obj))

	return ExtractionResult{
		Cells:             cells,
		CustomResources:   nil, // Fallback doesn't extract custom resources
		StructuredData:    fallbackBuildStructuredData(obj),
		CreationTimestamp: fallbackExtractCreationTimestamp(obj),
	}
}

// Local helper functions to avoid import cycle

func fallbackExtractName(obj map[string]any) string {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return fallbackUnknownValue
	}
	name, ok := metadata["name"].(string)
	if !ok {
		return fallbackUnknownValue
	}
	return name
}

func fallbackExtractAge(obj map[string]any) string {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return fallbackUnknownValue
	}
	tsStr, ok := metadata["creationTimestamp"].(string)
	if !ok {
		return fallbackUnknownValue
	}
	ts, err := time.Parse(time.RFC3339, tsStr)
	if err != nil {
		return fallbackUnknownValue
	}
	return duration.HumanDuration(time.Since(ts))
}

// fallbackBuildStructuredData builds structured_data map with labels and timestamps.
// Note: Labels converted to map[string]any for structpb compatibility.
// Uses AddTimestampsToStructuredData from same package (import cycle prevents using extractors).
func fallbackBuildStructuredData(obj map[string]any) map[string]any {
	var result map[string]any
	if labels := fallbackExtractLabelsMap(obj); labels != nil {
		result = map[string]any{"labels": fallbackStringMapToAnyMap(labels)}
	}
	return AddTimestampsToStructuredData(result, obj)
}

// fallbackStringMapToAnyMap converts map[string]string to map[string]any.
// Required for structpb.NewStruct compatibility which doesn't support map[string]string.
func fallbackStringMapToAnyMap(m map[string]string) map[string]any {
	if m == nil {
		return nil
	}
	result := make(map[string]any, len(m))
	for k, v := range m {
		result[k] = v
	}
	return result
}

// fallbackExtractLabelsMap extracts labels as map[string]string.
func fallbackExtractLabelsMap(obj map[string]any) map[string]string {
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

// fallbackExtractCreationTimestamp extracts creation timestamp.
func fallbackExtractCreationTimestamp(obj map[string]any) time.Time {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return time.Time{}
	}
	tsStr, ok := metadata["creationTimestamp"].(string)
	if !ok {
		return time.Time{}
	}
	ts, err := time.Parse(time.RFC3339, tsStr)
	if err != nil {
		return time.Time{}
	}
	return ts
}
