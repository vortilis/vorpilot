// devicetaintrule.go provides cell extractor for Kubernetes DeviceTaintRules.
//
// DeviceTaintRule belongs to Dynamic Resource Allocation (DRA; alpha 1.33). It
// taints the devices it selects, for scheduling and eviction.
//
// Columns match kubectl get devicetaintrules output (1.37):
// - NAME, KEY, VALUE, EFFECT, TIMEADDED, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"time"

	"k8s.io/apimachinery/pkg/util/duration"
	"vortilis.com/vorpilot/internal/core/printers"
)

// DeviceTaintRuleExtractor extracts cells from resource.k8s.io DeviceTaintRule
// objects, v1alpha3 to v1 (the versions are registered in app/printers.go):
// every version keeps the taint in spec.taint.
type DeviceTaintRuleExtractor struct {
	columns []printers.ColumnDef
}

// NewDeviceTaintRuleExtractor creates a new DeviceTaintRuleExtractor.
func NewDeviceTaintRuleExtractor() *DeviceTaintRuleExtractor {
	return &DeviceTaintRuleExtractor{columns: []printers.ColumnDef{
		columnDef("NAME", "string", "name", "Name of the device taint rule", 0),
		columnDef("KEY", "string", "", "Taint key", 0),
		columnDef("VALUE", "string", "", "Taint value", 0),
		columnDef("EFFECT", "string", "", "Taint effect (None, NoSchedule, NoExecute)", 0),
		columnDef("TIMEADDED", "string", "", "Time since the taint was added", 0),
		columnDef("AGE", "string", "date-time", "Time since creation", 0),
	}}
}

// Columns returns the column definitions for DeviceTaintRule.
func (d *DeviceTaintRuleExtractor) Columns() []printers.ColumnDef {
	return d.columns
}

// Extract extracts cell values from a DeviceTaintRule object.
func (d *DeviceTaintRuleExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	return printers.ExtractionResult{
		Cells: []string{
			ExtractName(obj),
			taintField(obj, "key"),
			taintField(obj, "value"),
			taintField(obj, "effect"),
			d.extractTimeAdded(obj),
			ExtractAge(obj),
		},
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// taintField reads spec.taint.<field>.
func taintField(obj map[string]any, field string) string {
	value := ExtractString(obj, "spec", "taint", field)
	if value == "" {
		return NoneValue
	}
	return value
}

// extractTimeAdded: time since spec.taint.timeAdded, set by the API server
// when the taint is created.
func (d *DeviceTaintRuleExtractor) extractTimeAdded(obj map[string]any) string {
	added, err := time.Parse(time.RFC3339, ExtractString(obj, "spec", "taint", "timeAdded"))
	if err != nil {
		return NoneValue
	}
	return duration.HumanDuration(time.Since(added))
}
