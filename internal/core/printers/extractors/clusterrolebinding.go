// clusterrolebinding.go provides cell extractor for Kubernetes ClusterRoleBindings.
//
// Columns match kubectl get clusterrolebindings output:
// - NAME, CLUSTERROLE, AGE (default)
// - USERS, GROUPS, SERVICEACCOUNTS (wide)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import "vortilis.com/vorpilot/internal/core/printers"

// ClusterRoleBindingExtractor extracts cells from rbac.authorization.k8s.io/v1 ClusterRoleBinding objects.
type ClusterRoleBindingExtractor struct {
	columns []printers.ColumnDef
}

// NewClusterRoleBindingExtractor creates a new ClusterRoleBindingExtractor.
func NewClusterRoleBindingExtractor() *ClusterRoleBindingExtractor {
	return &ClusterRoleBindingExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the cluster role binding",
				Priority:    0,
			},
			{
				Name:        "CLUSTERROLE",
				Type:        "string",
				Format:      "",
				Description: "ClusterRole reference",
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

// Columns returns the column definitions for ClusterRoleBinding.
func (c *ClusterRoleBindingExtractor) Columns() []printers.ColumnDef {
	return c.columns
}

// Extract extracts cell values from a ClusterRoleBinding object.
func (c *ClusterRoleBindingExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(c.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// CLUSTERROLE
	cells[1] = c.extractClusterRole(obj)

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

// extractClusterRole extracts cluster role name from roleRef.
func (c *ClusterRoleBindingExtractor) extractClusterRole(obj map[string]any) string {
	roleRef, ok := obj["roleRef"].(map[string]any)
	if !ok {
		return NoneValue
	}

	name, _ := roleRef["name"].(string)
	if name == "" {
		return NoneValue
	}

	return name
}
