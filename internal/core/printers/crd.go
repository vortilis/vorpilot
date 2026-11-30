// crd.go provides jsonPath-based extractor for Custom Resource Definitions.
//
// CRDExtractor uses additionalPrinterColumns from CRD spec to extract cell values.
// It supports jsonPath expressions as defined in Kubernetes CRD spec.
//
// Example CRD additionalPrinterColumns:
//
//	spec:
//	  additionalPrinterColumns:
//	  - name: Status
//	    type: string
//	    jsonPath: .status.phase
//	  - name: Age
//	    type: date
//	    jsonPath: .metadata.creationTimestamp
package printers

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/duration"
	"k8s.io/client-go/util/jsonpath"
)

// Local constants to avoid importing extractors package (prevents import cycle)
const (
	crdErrorValue   = "<error>"
	crdUnknownValue = "<unknown>"
	crdNoneValue    = "<none>"
)

// CRDColumn represents a single additionalPrinterColumn from CRD spec.
type CRDColumn struct {
	Name        string
	Type        string
	Format      string
	Description string
	Priority    int32
	JSONPath    string
}

// CRDExtractor extracts cells using jsonPath expressions from CRD spec.
type CRDExtractor struct {
	columns   []ColumnDef
	jsonPaths []*jsonpath.JSONPath
}

// NewCRDExtractor creates a new CRDExtractor from additionalPrinterColumns.
// Always prepends NAME column and appends AGE column if not present.
func NewCRDExtractor(crdColumns []CRDColumn) (*CRDExtractor, error) {
	// Always start with NAME column
	columns := []ColumnDef{
		{
			Name:        "NAME",
			Type:        "string",
			Format:      "name",
			Description: "Name of the resource",
			Priority:    0,
		},
	}

	// Create jsonPath parsers - nil for NAME (handled specially)
	jsonPaths := []*jsonpath.JSONPath{nil}

	hasAge := false
	for _, col := range crdColumns {
		if col.Name == "NAME" {
			continue // Skip NAME, already added
		}
		if col.Name == "AGE" || col.JSONPath == ".metadata.creationTimestamp" {
			hasAge = true
		}

		columns = append(columns, ColumnDef{
			Name:        col.Name,
			Type:        col.Type,
			Format:      col.Format,
			Description: col.Description,
			Priority:    col.Priority,
		})

		// Parse jsonPath
		jp := jsonpath.New(col.Name)
		// Add { } wrapper for jsonpath library
		path := col.JSONPath
		if !strings.HasPrefix(path, "{") {
			path = "{" + path + "}"
		}
		if err := jp.Parse(path); err != nil {
			return nil, fmt.Errorf("invalid jsonPath %q for column %s: %w", col.JSONPath, col.Name, err)
		}
		jsonPaths = append(jsonPaths, jp)
	}

	// Append AGE if not present
	if !hasAge {
		columns = append(columns, ColumnDef{
			Name:        "AGE",
			Type:        "string",
			Format:      "date-time",
			Description: "Time since creation",
			Priority:    0,
		})
		// nil jsonPath signals to use extractors.ExtractAge
		jsonPaths = append(jsonPaths, nil)
	}

	return &CRDExtractor{
		columns:   columns,
		jsonPaths: jsonPaths,
	}, nil
}

// Columns returns the column definitions.
func (c *CRDExtractor) Columns() []ColumnDef {
	return c.columns
}

// Extract extracts cell values using jsonPath expressions.
func (c *CRDExtractor) Extract(obj map[string]any) ExtractionResult {
	cells := make([]string, len(c.columns))

	for i, col := range c.columns {
		jp := c.jsonPaths[i]

		// Handle special columns
		if col.Name == "NAME" {
			cells[i] = crdExtractName(obj)
			continue
		}
		if col.Name == "AGE" && jp == nil {
			cells[i] = crdExtractAge(obj)
			continue
		}

		// Extract using jsonPath
		cells[i] = c.extractWithJSONPath(jp, obj)
	}

	return ExtractionResult{
		Cells:             cells,
		CustomResources:   nil, // CRD extractor doesn't handle custom resources
		StructuredData:    crdBuildStructuredData(obj),
		CreationTimestamp: crdExtractCreationTimestamp(obj),
	}
}

// extractWithJSONPath extracts a value using a parsed jsonPath.
func (c *CRDExtractor) extractWithJSONPath(jp *jsonpath.JSONPath, obj map[string]any) string {
	if jp == nil {
		return crdUnknownValue
	}

	// Execute jsonPath
	// Note: FindResults returns error when path doesn't match (e.g., missing field)
	// This is expected behavior, not an error - return <unknown>
	results, err := jp.FindResults(obj)
	if err != nil {
		// Path not found → missing field → <unknown>
		return crdUnknownValue
	}

	// Format results
	if len(results) == 0 || len(results[0]) == 0 {
		return crdUnknownValue
	}

	// Get the first result value
	values := make([]string, 0, len(results[0]))
	for _, r := range results[0] {
		values = append(values, formatValue(r))
	}

	if len(values) == 0 {
		return crdUnknownValue
	}
	if len(values) == 1 {
		return values[0]
	}
	return strings.Join(values, ",")
}

// formatValue converts a reflect.Value to string for display.
func formatValue(v reflect.Value) string {
	if !v.IsValid() {
		return crdUnknownValue
	}

	// Handle interface values
	if v.Kind() == reflect.Interface {
		v = v.Elem()
		if !v.IsValid() {
			return crdUnknownValue
		}
	}

	switch v.Kind() {
	case reflect.String:
		return v.String()
	case reflect.Bool:
		if v.Bool() {
			return "True"
		}
		return "False"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return fmt.Sprintf("%d", v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return fmt.Sprintf("%d", v.Uint())
	case reflect.Float32, reflect.Float64:
		return fmt.Sprintf("%g", v.Float())
	case reflect.Slice, reflect.Array:
		if v.Len() == 0 {
			return crdNoneValue
		}
		items := make([]string, v.Len())
		for i := 0; i < v.Len(); i++ {
			items[i] = formatValue(v.Index(i))
		}
		return strings.Join(items, ",")
	case reflect.Map:
		if v.Len() == 0 {
			return crdNoneValue
		}
		return fmt.Sprintf("%v", v.Interface())
	default:
		return fmt.Sprintf("%v", v.Interface())
	}
}

// Local helper functions to avoid importing extractors package (prevents import cycle)

// crdExtractName extracts the name from object metadata.
func crdExtractName(obj map[string]any) string {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return crdUnknownValue
	}
	name, ok := metadata["name"].(string)
	if !ok {
		return crdUnknownValue
	}
	return name
}

// crdExtractAge extracts the age as human-readable duration.
func crdExtractAge(obj map[string]any) string {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return crdUnknownValue
	}
	tsStr, ok := metadata["creationTimestamp"].(string)
	if !ok {
		return crdUnknownValue
	}
	ts, err := time.Parse(time.RFC3339, tsStr)
	if err != nil {
		return crdUnknownValue
	}
	return duration.HumanDuration(time.Since(ts))
}

// crdBuildStructuredData builds structured_data map with labels and timestamps.
// Note: Labels converted to map[string]any for structpb compatibility.
// Uses AddTimestampsToStructuredData from same package (import cycle prevents using extractors).
func crdBuildStructuredData(obj map[string]any) map[string]any {
	var result map[string]any
	if labels := crdExtractLabelsMap(obj); labels != nil {
		result = map[string]any{"labels": crdStringMapToAnyMap(labels)}
	}
	return AddTimestampsToStructuredData(result, obj)
}

// crdStringMapToAnyMap converts map[string]string to map[string]any.
// Required for structpb.NewStruct compatibility which doesn't support map[string]string.
func crdStringMapToAnyMap(m map[string]string) map[string]any {
	if m == nil {
		return nil
	}
	result := make(map[string]any, len(m))
	for k, v := range m {
		result[k] = v
	}
	return result
}

// crdExtractLabelsMap extracts labels as map[string]string.
func crdExtractLabelsMap(obj map[string]any) map[string]string {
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

// crdExtractCreationTimestamp extracts creation timestamp.
func crdExtractCreationTimestamp(obj map[string]any) time.Time {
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

// ParseCRDColumnsFromSpec parses additionalPrinterColumns from a CRD spec map.
// This is typically obtained from the CRD resource.
func ParseCRDColumnsFromSpec(crdSpec map[string]any) ([]CRDColumn, error) {
	// Try to get additionalPrinterColumns from versions[0].additionalPrinterColumns
	// or from the deprecated spec.additionalPrinterColumns
	var rawColumns []any

	// First try spec.versions[].additionalPrinterColumns (v1 CRDs)
	versions, ok := crdSpec["versions"].([]any)
	if ok && len(versions) > 0 {
		// Use the first version (typically the storage version)
		for _, v := range versions {
			version, ok := v.(map[string]any)
			if !ok {
				continue
			}
			cols, ok := version["additionalPrinterColumns"].([]any)
			if ok && len(cols) > 0 {
				rawColumns = cols
				break
			}
		}
	}

	// Fallback to deprecated spec.additionalPrinterColumns (v1beta1 CRDs)
	if rawColumns == nil {
		rawColumns, _ = crdSpec["additionalPrinterColumns"].([]any)
	}

	if len(rawColumns) == 0 {
		return nil, nil // No columns defined, will use fallback
	}

	columns := make([]CRDColumn, 0, len(rawColumns))
	for _, raw := range rawColumns {
		colMap, ok := raw.(map[string]any)
		if !ok {
			continue
		}

		col := CRDColumn{
			Name:        getString(colMap, "name"),
			Type:        getString(colMap, "type"),
			Format:      getString(colMap, "format"),
			Description: getString(colMap, "description"),
			Priority:    getInt32(colMap, "priority"),
			JSONPath:    getString(colMap, "jsonPath"),
		}

		if col.Name == "" || col.JSONPath == "" {
			continue // Skip invalid columns
		}

		columns = append(columns, col)
	}

	return columns, nil
}

func getString(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func getInt32(m map[string]any, key string) int32 {
	switch v := m[key].(type) {
	case int32:
		return v
	case int64:
		return int32(v)
	case int:
		return int32(v)
	case float64:
		return int32(v)
	default:
		return 0
	}
}
