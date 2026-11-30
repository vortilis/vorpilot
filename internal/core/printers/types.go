// Package printers provides server-side table cell extraction for Kubernetes resources.
//
// This package implements functionality similar to kubectl's table printer,
// extracting cell values for display in table format. Cell extractors are
// registered per GVR (Group/Version/Resource) and provide column definitions
// and cell extraction logic.
//
// Architecture:
// - Registry: Thread-safe storage for cell extractors
// - CellExtractor: Interface for resource-specific extraction logic
// - Fallback: Generic extractor for unknown resources (NAME, NAMESPACE, AGE)
// - CRD: jsonPath-based extractor for CRDs with additionalPrinterColumns
//
// Usage:
// 1. Get extractor from registry by GVR
// 2. Call Columns() to get column definitions (sent as TABLE_DEFINITION)
// 3. Call Extract() for each object to get cells and custom_resources
package printers

import "time"

// ColumnDef defines a single column for table display.
// Maps to PrinterColumn proto message in discovery.proto.
type ColumnDef struct {
	// Name is the column header (e.g., "NAME", "READY", "STATUS", "AGE")
	Name string

	// Type is the data type: "string", "integer", "number", "boolean", "date"
	Type string

	// Format is the format hint: "name", "date-time", "int32", etc.
	// Empty string if no specific format.
	Format string

	// Description provides tooltip/help text for the column
	Description string

	// Priority controls display:
	// - 0 = always show (default view, like `kubectl get`)
	// - >0 = show only in wide mode (`kubectl get -o wide`)
	Priority int32
}

// ExtractionResult contains the extracted cells and custom resources for an object.
type ExtractionResult struct {
	// Cells contains the extracted cell values in column order.
	// Order matches the columns returned by CellExtractor.Columns().
	Cells []string

	// CustomResources contains dynamic resource values (GPU, hugepages, etc.)
	// Only populated for pods, empty map for other resources.
	// Keys follow format: "{resource_name}_{req|lim}"
	// Examples: "nvidia.com/gpu_req", "hugepages-2Mi_lim"
	CustomResources map[string]string

	// StructuredData contains labels, timestamps, and resource-specific structured data.
	// Populated for all resources, used when include_table_cells=true AND include_object=false.
	// Base content: {"labels": map[string]any, "creationTimestamp": string, "deletionTimestamp": string}
	// - creationTimestamp: RFC3339 string, always present when metadata has it
	// - deletionTimestamp: RFC3339 string, only present when resource is being deleted
	// Resource-specific additions:
	// - Pod: + "status" (full status object), "nodeName" (from spec.nodeName)
	// - Node: + "taints" (from spec.taints)
	// - Service: + "externalIPs", "selector"
	StructuredData map[string]any

	// CreationTimestamp is the resource creation time in UTC.
	// Extracted from metadata.creationTimestamp.
	// Zero value if not available.
	CreationTimestamp time.Time
}

// CellExtractor defines the interface for extracting table cells from Kubernetes objects.
// Each resource type (deployment, pod, etc.) has its own implementation.
type CellExtractor interface {
	// Columns returns the column definitions for this resource type.
	// The order of columns determines the order of values in cells[].
	// Called once per subscription to send TABLE_DEFINITION.
	Columns() []ColumnDef

	// Extract extracts cell values and custom resources from a Kubernetes object.
	// The object is the unstructured JSON representation (map[string]any).
	// Returns cells in the same order as Columns() and any custom resources.
	//
	// Error handling:
	// - Missing fields: return empty string or "<unknown>"
	// - Parse errors: return "<error>" in the affected cell
	// - Extract should never return an error, always provide fallback values
	Extract(obj map[string]any) ExtractionResult
}

// AddTimestampsToStructuredData adds creationTimestamp and deletionTimestamp
// (RFC3339 strings) from object metadata to structured_data map.
// Creates a new map if data is nil and timestamps exist.
// deletionTimestamp is only added when present (resource being deleted).
func AddTimestampsToStructuredData(data map[string]any, obj map[string]any) map[string]any {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return data
	}
	creationTS, _ := metadata["creationTimestamp"].(string)
	deletionTS, _ := metadata["deletionTimestamp"].(string)
	if creationTS == "" && deletionTS == "" {
		return data
	}
	if data == nil {
		data = make(map[string]any)
	}
	if creationTS != "" {
		data["creationTimestamp"] = creationTS
	}
	if deletionTS != "" {
		data["deletionTimestamp"] = deletionTS
	}
	return data
}
