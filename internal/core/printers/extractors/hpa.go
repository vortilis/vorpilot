// hpa.go provides cell extractor for Kubernetes HorizontalPodAutoscalers.
//
// Columns match kubectl get hpa output:
// - NAME, REFERENCE, TARGETS, MINPODS, MAXPODS, REPLICAS, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"fmt"
	"strings"

	"vortilis.com/vorpilot/internal/core/printers"
)

// HPAExtractor extracts cells from autoscaling/v2 HorizontalPodAutoscaler objects.
type HPAExtractor struct {
	columns []printers.ColumnDef
}

// NewHPAExtractor creates a new HPAExtractor.
func NewHPAExtractor() *HPAExtractor {
	return &HPAExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the HPA",
				Priority:    0,
			},
			{
				Name:        "REFERENCE",
				Type:        "string",
				Format:      "",
				Description: "Target reference (Kind/name)",
				Priority:    0,
			},
			{
				Name:        "TARGETS",
				Type:        "string",
				Format:      "",
				Description: "Current/Target metrics",
				Priority:    0,
			},
			{
				Name:        "MINPODS",
				Type:        "string",
				Format:      "",
				Description: "Minimum number of pods",
				Priority:    0,
			},
			{
				Name:        "MAXPODS",
				Type:        "string",
				Format:      "",
				Description: "Maximum number of pods",
				Priority:    0,
			},
			{
				Name:        "REPLICAS",
				Type:        "string",
				Format:      "",
				Description: "Current number of replicas",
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

// Columns returns the column definitions for HPA.
func (h *HPAExtractor) Columns() []printers.ColumnDef {
	return h.columns
}

// Extract extracts cell values from a HorizontalPodAutoscaler object.
func (h *HPAExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(h.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// REFERENCE
	cells[1] = h.extractReference(obj)

	// TARGETS
	cells[2] = h.extractTargets(obj)

	// MINPODS
	cells[3] = h.extractMinPods(obj)

	// MAXPODS
	maxPods := ExtractInt64(obj, "spec", "maxReplicas")
	cells[4] = FormatInt64(maxPods)

	// REPLICAS
	replicas := ExtractInt64(obj, "status", "currentReplicas")
	cells[5] = FormatInt64(replicas)

	// AGE
	cells[6] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractReference extracts scale target reference as "Kind/name".
func (h *HPAExtractor) extractReference(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	scaleTargetRef, ok := spec["scaleTargetRef"].(map[string]any)
	if !ok {
		return NoneValue
	}

	kind, _ := scaleTargetRef["kind"].(string)
	name, _ := scaleTargetRef["name"].(string)

	if kind == "" || name == "" {
		return NoneValue
	}

	return kind + "/" + name
}

// extractMinPods extracts minimum pods (default is 1).
func (h *HPAExtractor) extractMinPods(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return "1"
	}

	minReplicas, ok := spec["minReplicas"]
	if !ok {
		return "1" // Default
	}

	if v, ok := numberValue(minReplicas); ok {
		return FormatInt64(v)
	}

	return "1"
}

// extractTargets extracts metric targets as "current/target" strings.
func (h *HPAExtractor) extractTargets(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return UnknownValue
	}

	status, _ := obj["status"].(map[string]any)

	// Try v2 metrics first
	metrics, ok := spec["metrics"].([]any)
	if ok && len(metrics) > 0 {
		return h.extractV2Targets(metrics, status)
	}

	// Fallback to v1 targetCPUUtilizationPercentage
	targetCPU, ok := spec["targetCPUUtilizationPercentage"]
	if ok {
		return h.extractV1Target(targetCPU, status)
	}

	return UnknownValue
}

// extractV2Targets extracts targets from v2 metrics spec.
func (h *HPAExtractor) extractV2Targets(metrics []any, status map[string]any) string {
	var targets []string

	currentMetrics, _ := status["currentMetrics"].([]any)

	for i, m := range metrics {
		metric, ok := m.(map[string]any)
		if !ok {
			continue
		}

		metricType, _ := metric["type"].(string)
		var target string

		switch metricType {
		case "Resource":
			target = h.extractResourceMetric(metric, currentMetrics, i)
		case "Pods":
			target = h.extractPodsMetric(metric, currentMetrics, i)
		case "Object":
			target = h.extractObjectMetric(metric, currentMetrics, i)
		case "External":
			target = h.extractExternalMetric(metric, currentMetrics, i)
		case "ContainerResource":
			target = h.extractContainerResourceMetric(metric, currentMetrics, i)
		default:
			target = UnknownValue
		}

		targets = append(targets, target)
	}

	if len(targets) == 0 {
		return UnknownValue
	}

	return strings.Join(targets, ", ")
}

// extractResourceMetric extracts Resource type metric (CPU/Memory).
func (h *HPAExtractor) extractResourceMetric(metric map[string]any, currentMetrics []any, index int) string {
	resource, ok := metric["resource"].(map[string]any)
	if !ok {
		return UnknownValue
	}

	name, _ := resource["name"].(string)
	target, _ := resource["target"].(map[string]any)

	targetType, _ := target["type"].(string)
	var targetValue string

	switch targetType {
	case "Utilization":
		if avg, ok := target["averageUtilization"]; ok {
			targetValue = fmt.Sprintf("%v%%", avg)
		}
	case "AverageValue":
		if avg, ok := target["averageValue"].(string); ok {
			targetValue = avg
		}
	case "Value":
		if val, ok := target["value"].(string); ok {
			targetValue = val
		}
	}

	// Get current value from status
	currentValue := h.getCurrentMetricValue(currentMetrics, index, "Resource")

	if currentValue != "" && targetValue != "" {
		return fmt.Sprintf("%s %s/%s", name, currentValue, targetValue)
	}

	if targetValue != "" {
		return fmt.Sprintf("%s <unknown>/%s", name, targetValue)
	}

	return fmt.Sprintf("%s %s", name, UnknownValue)
}

// extractPodsMetric extracts Pods type metric.
func (h *HPAExtractor) extractPodsMetric(metric map[string]any, currentMetrics []any, index int) string {
	pods, ok := metric["pods"].(map[string]any)
	if !ok {
		return UnknownValue
	}

	metricSpec, _ := pods["metric"].(map[string]any)
	name, _ := metricSpec["name"].(string)
	target, _ := pods["target"].(map[string]any)

	var targetValue string
	if avg, ok := target["averageValue"].(string); ok {
		targetValue = avg
	}

	currentValue := h.getCurrentMetricValue(currentMetrics, index, "Pods")

	if currentValue != "" && targetValue != "" {
		return fmt.Sprintf("%s %s/%s", name, currentValue, targetValue)
	}

	if targetValue != "" {
		return fmt.Sprintf("%s <unknown>/%s", name, targetValue)
	}

	return fmt.Sprintf("%s %s", name, UnknownValue)
}

// extractObjectMetric extracts Object type metric.
func (h *HPAExtractor) extractObjectMetric(metric map[string]any, currentMetrics []any, index int) string {
	object, ok := metric["object"].(map[string]any)
	if !ok {
		return UnknownValue
	}

	metricSpec, _ := object["metric"].(map[string]any)
	name, _ := metricSpec["name"].(string)

	return fmt.Sprintf("%s (object)", name)
}

// extractExternalMetric extracts External type metric.
func (h *HPAExtractor) extractExternalMetric(metric map[string]any, currentMetrics []any, index int) string {
	external, ok := metric["external"].(map[string]any)
	if !ok {
		return UnknownValue
	}

	metricSpec, _ := external["metric"].(map[string]any)
	name, _ := metricSpec["name"].(string)

	return fmt.Sprintf("%s (external)", name)
}

// extractContainerResourceMetric extracts ContainerResource type metric.
func (h *HPAExtractor) extractContainerResourceMetric(metric map[string]any, currentMetrics []any, index int) string {
	containerResource, ok := metric["containerResource"].(map[string]any)
	if !ok {
		return UnknownValue
	}

	name, _ := containerResource["name"].(string)
	container, _ := containerResource["container"].(string)

	return fmt.Sprintf("%s/%s", container, name)
}

// getCurrentMetricValue extracts current value from status.currentMetrics.
func (h *HPAExtractor) getCurrentMetricValue(currentMetrics []any, index int, metricType string) string {
	if currentMetrics == nil || index >= len(currentMetrics) {
		return ""
	}

	current, ok := currentMetrics[index].(map[string]any)
	if !ok {
		return ""
	}

	currentType, _ := current["type"].(string)
	if currentType != metricType {
		return ""
	}

	switch metricType {
	case "Resource":
		resource, ok := current["resource"].(map[string]any)
		if !ok {
			return ""
		}
		currentData, _ := resource["current"].(map[string]any)
		if avg, ok := currentData["averageUtilization"]; ok {
			return fmt.Sprintf("%v%%", avg)
		}
		if avg, ok := currentData["averageValue"].(string); ok {
			return avg
		}
	case "Pods":
		pods, ok := current["pods"].(map[string]any)
		if !ok {
			return ""
		}
		currentData, _ := pods["current"].(map[string]any)
		if avg, ok := currentData["averageValue"].(string); ok {
			return avg
		}
	}

	return ""
}

// extractV1Target extracts target from v1 spec (targetCPUUtilizationPercentage).
func (h *HPAExtractor) extractV1Target(targetCPU any, status map[string]any) string {
	var targetValue string
	if v, ok := numberValue(targetCPU); ok {
		targetValue = fmt.Sprintf("%d%%", v)
	}

	// Get current from status
	if status != nil {
		if current, ok := numberValue(status["currentCPUUtilizationPercentage"]); ok {
			return fmt.Sprintf("cpu %d%%/%s", current, targetValue)
		}
	}

	return fmt.Sprintf("cpu <unknown>/%s", targetValue)
}
