// servicecidr.go provides cell extractor for Kubernetes ServiceCIDRs.
//
// ServiceCIDR (alpha 1.29, beta 1.31, GA 1.33) manages Service IP ranges.
//
// Columns match kubectl get servicecidrs output:
// - NAME, CIDRS, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"strings"

	"vortilis.com/vorpilot/internal/core/printers"
)

// ServiceCIDRExtractor extracts cells from networking.k8s.io ServiceCIDR
// objects of every version registered in app/printers.go.
type ServiceCIDRExtractor struct {
	columns []printers.ColumnDef
}

// NewServiceCIDRExtractor creates a new ServiceCIDRExtractor.
func NewServiceCIDRExtractor() *ServiceCIDRExtractor {
	return &ServiceCIDRExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the service CIDR",
				Priority:    0,
			},
			{
				Name:        "CIDRS",
				Type:        "string",
				Format:      "",
				Description: "Service CIDR ranges",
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

// Columns returns the column definitions for ServiceCIDR.
func (s *ServiceCIDRExtractor) Columns() []printers.ColumnDef {
	return s.columns
}

// Extract extracts cell values from a ServiceCIDR object.
func (s *ServiceCIDRExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(s.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// CIDRS
	cells[1] = s.extractCIDRs(obj)

	// AGE
	cells[2] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractCIDRs extracts CIDR ranges from spec.
func (s *ServiceCIDRExtractor) extractCIDRs(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	cidrs, ok := spec["cidrs"].([]any)
	if !ok || len(cidrs) == 0 {
		return NoneValue
	}

	var cidrList []string
	for _, c := range cidrs {
		if cidr, ok := c.(string); ok {
			cidrList = append(cidrList, cidr)
		}
	}

	if len(cidrList) == 0 {
		return NoneValue
	}

	return strings.Join(cidrList, ",")
}
