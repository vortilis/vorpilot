// validatingadmissionpolicybinding.go provides cell extractor for Kubernetes ValidatingAdmissionPolicyBindings.
//
// ValidatingAdmissionPolicyBinding: alpha 1.26, beta 1.28, GA 1.30.
//
// Columns match kubectl get validatingadmissionpolicybindings output:
// - NAME, POLICYNAME, PARAMREF, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// ValidatingAdmissionPolicyBindingExtractor extracts cells from admissionregistration.k8s.io
// ValidatingAdmissionPolicyBinding objects of every version registered in app/printers.go.
type ValidatingAdmissionPolicyBindingExtractor struct {
	columns []printers.ColumnDef
}

// NewValidatingAdmissionPolicyBindingExtractor creates a new ValidatingAdmissionPolicyBindingExtractor.
func NewValidatingAdmissionPolicyBindingExtractor() *ValidatingAdmissionPolicyBindingExtractor {
	return &ValidatingAdmissionPolicyBindingExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the binding",
				Priority:    0,
			},
			{
				Name:        "POLICYNAME",
				Type:        "string",
				Format:      "",
				Description: "Name of the policy being bound",
				Priority:    0,
			},
			{
				Name:        "PARAMREF",
				Type:        "string",
				Format:      "",
				Description: "Parameter reference",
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

// Columns returns the column definitions for ValidatingAdmissionPolicyBinding.
func (v *ValidatingAdmissionPolicyBindingExtractor) Columns() []printers.ColumnDef {
	return v.columns
}

// Extract extracts cell values from a ValidatingAdmissionPolicyBinding object.
func (v *ValidatingAdmissionPolicyBindingExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(v.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// POLICYNAME
	cells[1] = v.extractPolicyName(obj)

	// PARAMREF
	cells[2] = v.extractParamRef(obj)

	// AGE
	cells[3] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractPolicyName extracts the policy name from spec.
func (v *ValidatingAdmissionPolicyBindingExtractor) extractPolicyName(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	policyName, _ := spec["policyName"].(string)
	if policyName == "" {
		return NoneValue
	}

	return policyName
}

// extractParamRef extracts parameter reference as "namespace/name" or just "name".
func (v *ValidatingAdmissionPolicyBindingExtractor) extractParamRef(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	paramRef, ok := spec["paramRef"].(map[string]any)
	if !ok {
		return NoneValue
	}

	name, _ := paramRef["name"].(string)
	namespace, _ := paramRef["namespace"].(string)

	if name == "" {
		// Check for selector-based param ref
		_, hasSelector := paramRef["selector"].(map[string]any)
		if hasSelector {
			return "<selector>"
		}
		return NoneValue
	}

	if namespace != "" {
		return namespace + "/" + name
	}

	return name
}
