// storageversion.go provides cell extractor for Kubernetes StorageVersions.
//
// StorageVersion is an internal.apiserver.k8s.io resource that tracks the storage
// version of API resources. Used for storage version migration.
//
// Columns match kubectl get storageverions output:
// - NAME, COMMONENCODINGVERSION, STORAGEVERSIONS, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"strings"

	"vortilis.com/vorpilot/internal/core/printers"
)

// StorageVersionExtractor extracts cells from internal.apiserver.k8s.io/v1alpha1
// StorageVersion objects.
type StorageVersionExtractor struct {
	columns []printers.ColumnDef
}

// NewStorageVersionExtractor creates a new StorageVersionExtractor.
func NewStorageVersionExtractor() *StorageVersionExtractor {
	return &StorageVersionExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the storage version resource",
				Priority:    0,
			},
			{
				Name:        "COMMONENCODINGVERSION",
				Type:        "string",
				Format:      "",
				Description: "Common encoding version across all servers",
				Priority:    0,
			},
			{
				Name:        "STORAGEVERSIONS",
				Type:        "string",
				Format:      "",
				Description: "Storage versions by API server",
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

// Columns returns the column definitions for StorageVersion.
func (s *StorageVersionExtractor) Columns() []printers.ColumnDef {
	return s.columns
}

// Extract extracts cell values from a StorageVersion object.
func (s *StorageVersionExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(s.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// COMMONENCODINGVERSION
	cells[1] = s.extractCommonEncodingVersion(obj)

	// STORAGEVERSIONS
	cells[2] = s.extractStorageVersions(obj)

	// AGE
	cells[3] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractCommonEncodingVersion extracts the common encoding version from status.
func (s *StorageVersionExtractor) extractCommonEncodingVersion(obj map[string]any) string {
	version := ExtractString(obj, "status", "commonEncodingVersion")
	if version == "" {
		return NoneValue
	}
	return version
}

// extractStorageVersions extracts storage versions from status.
func (s *StorageVersionExtractor) extractStorageVersions(obj map[string]any) string {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return NoneValue
	}

	svs, ok := status["storageVersions"].([]any)
	if !ok || len(svs) == 0 {
		return NoneValue
	}

	versions := make([]string, 0, len(svs))
	for _, sv := range svs {
		svMap, ok := sv.(map[string]any)
		if !ok {
			continue
		}

		version, _ := svMap["encodingVersion"].(string)
		if version != "" {
			// Deduplicate
			found := false
			for _, v := range versions {
				if v == version {
					found = true
					break
				}
			}
			if !found {
				versions = append(versions, version)
			}
		}
	}

	if len(versions) == 0 {
		return NoneValue
	}
	return strings.Join(versions, ",")
}
