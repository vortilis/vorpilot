// rolebinding.go provides cell extractor for Kubernetes RoleBindings.
//
// Columns match kubectl get rolebindings output:
// - NAME, ROLE, AGE (default)
// - USERS, GROUPS, SERVICEACCOUNTS (wide)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import "vortilis.com/vorpilot/internal/core/printers"

// RoleBindingExtractor extracts cells from rbac.authorization.k8s.io/v1 RoleBinding objects.
type RoleBindingExtractor struct {
	columns []printers.ColumnDef
}

// NewRoleBindingExtractor creates a new RoleBindingExtractor.
func NewRoleBindingExtractor() *RoleBindingExtractor {
	return &RoleBindingExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the role binding",
				Priority:    0,
			},
			{
				Name:        "ROLE",
				Type:        "string",
				Format:      "",
				Description: "Role reference (Role/name or ClusterRole/name)",
				Priority:    0,
			},
			{
				Name:        "AGE",
				Type:        "string",
				Format:      "date-time",
				Description: "Time since creation",
				Priority:    0,
			},
			// Wide columns (priority > 0)
			{
				Name:        "USERS",
				Type:        "string",
				Format:      "",
				Description: "User subjects",
				Priority:    1,
			},
			{
				Name:        "GROUPS",
				Type:        "string",
				Format:      "",
				Description: "Group subjects",
				Priority:    1,
			},
			{
				Name:        "SERVICEACCOUNTS",
				Type:        "string",
				Format:      "",
				Description: "ServiceAccount subjects",
				Priority:    1,
			},
		},
	}
}

// Columns returns the column definitions for RoleBinding.
func (r *RoleBindingExtractor) Columns() []printers.ColumnDef {
	return r.columns
}

// Extract extracts cell values from a RoleBinding object.
func (r *RoleBindingExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(r.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// ROLE
	cells[1] = r.extractRole(obj)

	// AGE
	cells[2] = ExtractAge(obj)

	// USERS, GROUPS, SERVICEACCOUNTS (wide)
	users, groups, serviceAccounts := extractBindingSubjects(obj)
	cells[3] = users
	cells[4] = groups
	cells[5] = serviceAccounts

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractRole extracts role reference as "Kind/name".
func (r *RoleBindingExtractor) extractRole(obj map[string]any) string {
	roleRef, ok := obj["roleRef"].(map[string]any)
	if !ok {
		return NoneValue
	}

	kind, _ := roleRef["kind"].(string)
	name, _ := roleRef["name"].(string)

	if kind == "" || name == "" {
		return NoneValue
	}

	return kind + "/" + name
}
