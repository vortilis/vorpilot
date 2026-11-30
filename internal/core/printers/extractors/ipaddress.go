// ipaddress.go provides cell extractor for Kubernetes IPAddresses.
//
// IPAddress (alpha 1.27, beta 1.31, GA 1.33) tracks IP allocations.
//
// Columns match kubectl get ipaddresses output:
// - NAME, PARENT REF, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// IPAddressExtractor extracts cells from networking.k8s.io IPAddress objects
// of every version registered in app/printers.go.
type IPAddressExtractor struct {
	columns []printers.ColumnDef
}

// NewIPAddressExtractor creates a new IPAddressExtractor.
func NewIPAddressExtractor() *IPAddressExtractor {
	return &IPAddressExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "IP address name (usually the IP itself)",
				Priority:    0,
			},
			{
				Name:        "PARENT REF",
				Type:        "string",
				Format:      "",
				Description: "Parent reference (Service or Gateway)",
				Priority:    0,
			},
			{
				Name:        "AGE",
				Type:        "string",
				Format:      "date-time",
				Description: "Time since creation",
				Priority:    0,
			},
		},
	}
}

// Columns returns the column definitions for IPAddress.
func (i *IPAddressExtractor) Columns() []printers.ColumnDef {
	return i.columns
}

// Extract extracts cell values from an IPAddress object.
func (i *IPAddressExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(i.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// PARENT REF
	cells[1] = i.extractParentRef(obj)

	// AGE
	cells[2] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractParentRef extracts parent reference from spec.
// Format: "Kind.group/namespace/name" or "Kind.group/name" for cluster-scoped
func (i *IPAddressExtractor) extractParentRef(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	parentRef, ok := spec["parentRef"].(map[string]any)
	if !ok {
		return NoneValue
	}

	group, _ := parentRef["group"].(string)
	resource, _ := parentRef["resource"].(string)
	namespace, _ := parentRef["namespace"].(string)
	name, _ := parentRef["name"].(string)

	if resource == "" || name == "" {
		return NoneValue
	}

	// Build reference string
	ref := resource
	if group != "" {
		ref = resource + "." + group
	}

	if namespace != "" {
		return ref + "/" + namespace + "/" + name
	}

	return ref + "/" + name
}
