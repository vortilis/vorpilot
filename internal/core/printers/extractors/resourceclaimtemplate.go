// resourceclaimtemplate.go provides cell extractor for Kubernetes ResourceClaimTemplates.
//
// ResourceClaimTemplate belongs to Dynamic Resource Allocation (DRA; alpha 1.26, GA 1.34).
// It provides a template for creating ResourceClaims.
//
// Columns match kubectl get resourceclaimtemplates output:
// - NAME, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// ResourceClaimTemplateExtractor extracts cells from resource.k8s.io
// ResourceClaimTemplate objects of every version registered in app/printers.go.
type ResourceClaimTemplateExtractor struct {
	columns []printers.ColumnDef
}

// NewResourceClaimTemplateExtractor creates a new ResourceClaimTemplateExtractor.
func NewResourceClaimTemplateExtractor() *ResourceClaimTemplateExtractor {
	return &ResourceClaimTemplateExtractor{columns: nameAgeColumns("Name of the resource claim template")}
}

// Columns returns the column definitions for ResourceClaimTemplate.
func (r *ResourceClaimTemplateExtractor) Columns() []printers.ColumnDef {
	return r.columns
}

// Extract extracts cell values from a ResourceClaimTemplate object.
func (r *ResourceClaimTemplateExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	return extractNameAge(obj)
}
