// daemonset.go provides cell extractor for Kubernetes DaemonSets.
//
// Columns match kubectl get daemonsets output:
// - NAME, DESIRED, CURRENT, READY, UP-TO-DATE, AVAILABLE, NODE SELECTOR, AGE (default)
// - CONTAINERS, IMAGES, SELECTOR (wide)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"sort"
	"strings"

	"vortilis.com/vorpilot/internal/core/printers"
)

// DaemonSetExtractor extracts cells from apps/v1 DaemonSet objects.
type DaemonSetExtractor struct {
	columns []printers.ColumnDef
}

// NewDaemonSetExtractor creates a new DaemonSetExtractor.
func NewDaemonSetExtractor() *DaemonSetExtractor {
	return &DaemonSetExtractor{columns: []printers.ColumnDef{
		columnDef("NAME", "string", "name", "Name of the daemonset", 0),
		columnDef("DESIRED", "integer", "", "Number of desired pods", 0),
		columnDef("CURRENT", "integer", "", "Number of current pods", 0),
		columnDef("READY", "integer", "", "Number of ready pods", 0),
		columnDef("UP-TO-DATE", "integer", "", "Number of up-to-date pods", 0),
		columnDef("AVAILABLE", "integer", "", "Number of available pods", 0),
		columnDef("NODE SELECTOR", "string", "", "Node selector labels", 0),
		columnDef("AGE", "string", "date-time", "Time since creation", 0),
		columnDef("CONTAINERS", "string", "", "Container names", 1),
		columnDef("IMAGES", "string", "", "Container images", 1),
		columnDef("SELECTOR", "string", "", "Label selector", 1),
	}}
}

// Columns returns the column definitions for DaemonSet.
func (d *DaemonSetExtractor) Columns() []printers.ColumnDef {
	return d.columns
}

// Extract extracts cell values from a DaemonSet object.
func (d *DaemonSetExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(d.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// DESIRED
	desired := ExtractInt64(obj, "status", "desiredNumberScheduled")
	cells[1] = FormatInt64(desired)

	// CURRENT
	current := ExtractInt64(obj, "status", "currentNumberScheduled")
	cells[2] = FormatInt64(current)

	// READY
	ready := ExtractInt64(obj, "status", "numberReady")
	cells[3] = FormatInt64(ready)

	// UP-TO-DATE
	upToDate := ExtractInt64(obj, "status", "updatedNumberScheduled")
	cells[4] = FormatInt64(upToDate)

	// AVAILABLE
	available := ExtractInt64(obj, "status", "numberAvailable")
	cells[5] = FormatInt64(available)

	// NODE SELECTOR
	cells[6] = d.extractNodeSelector(obj)

	// AGE
	cells[7] = ExtractAge(obj)

	// CONTAINERS (wide)
	cells[8] = ExtractContainerNames(obj)

	// IMAGES (wide)
	cells[9] = ExtractContainerImages(obj)

	// SELECTOR (wide)
	cells[10] = ExtractSelector(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractNodeSelector extracts node selector from DaemonSet spec.
func (d *DaemonSetExtractor) extractNodeSelector(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	template, ok := spec["template"].(map[string]any)
	if !ok {
		return NoneValue
	}

	templateSpec, ok := template["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	nodeSelector, ok := templateSpec["nodeSelector"].(map[string]any)
	if !ok || len(nodeSelector) == 0 {
		return NoneValue
	}

	// Sort keys for consistent output
	keys := make([]string, 0, len(nodeSelector))
	for k := range nodeSelector {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(nodeSelector))
	for _, k := range keys {
		v, _ := nodeSelector[k].(string)
		parts = append(parts, k+"="+v)
	}

	return strings.Join(parts, ",")
}
