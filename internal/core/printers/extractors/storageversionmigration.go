// storageversionmigration.go provides cell extractor for Kubernetes StorageVersionMigrations.
//
// StorageVersionMigration is a storagemigration.k8s.io resource that tracks the status
// of storage version migrations for API resources.
//
// Columns match kubectl get storageversionmigrations output:
// - NAME, RESOURCE, STATUS, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// StorageVersionMigrationExtractor extracts cells from storagemigration.k8s.io
// StorageVersionMigration objects, v1alpha1 to v1 (the versions are registered
// in app/printers.go).
type StorageVersionMigrationExtractor struct {
	columns []printers.ColumnDef
}

// NewStorageVersionMigrationExtractor creates a new StorageVersionMigrationExtractor.
func NewStorageVersionMigrationExtractor() *StorageVersionMigrationExtractor {
	return &StorageVersionMigrationExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the migration",
				Priority:    0,
			},
			{
				Name:        "RESOURCE",
				Type:        "string",
				Format:      "",
				Description: "Resource being migrated",
				Priority:    0,
			},
			{
				Name:        "STATUS",
				Type:        "string",
				Format:      "",
				Description: "Migration status (Running/Succeeded/Failed)",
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

// Columns returns the column definitions for StorageVersionMigration.
func (s *StorageVersionMigrationExtractor) Columns() []printers.ColumnDef {
	return s.columns
}

// Extract extracts cell values from a StorageVersionMigration object.
func (s *StorageVersionMigrationExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(s.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// RESOURCE
	cells[1] = s.extractResource(obj)

	// STATUS
	cells[2] = s.extractStatus(obj)

	// AGE
	cells[3] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractResource extracts the resource being migrated: v1alpha1 names a
// group/version/resource, v1beta1 and v1 a GroupResource, printed as kubectl
// prints it ("resource.group").
func (s *StorageVersionMigrationExtractor) extractResource(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	resource, ok := spec["resource"].(map[string]any)
	if !ok {
		return NoneValue
	}

	group, _ := resource["group"].(string)
	version, _ := resource["version"].(string)
	res, _ := resource["resource"].(string)

	if res == "" {
		return NoneValue
	}

	// Format as group/version/resource or just resource
	if group != "" && version != "" {
		return group + "/" + version + "/" + res
	}
	if version != "" {
		return version + "/" + res
	}
	if group != "" {
		return res + "." + group
	}
	return res
}

// extractStatus extracts the migration status from conditions.
func (s *StorageVersionMigrationExtractor) extractStatus(obj map[string]any) string {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return "Pending"
	}

	conditions, ok := status["conditions"].([]any)
	if !ok || len(conditions) == 0 {
		return "Running"
	}

	// Look for terminal conditions
	for _, cond := range conditions {
		condition, ok := cond.(map[string]any)
		if !ok {
			continue
		}

		condType, _ := condition["type"].(string)
		condStatus, _ := condition["status"].(string)

		if condStatus != "True" {
			continue
		}

		switch condType {
		case "Succeeded":
			return "Succeeded"
		case "Failed":
			return "Failed"
		case "Running":
			return "Running"
		}
	}

	return "Running"
}
