// job.go provides cell extractor for Kubernetes Jobs.
//
// Columns match kubectl get jobs output:
// - NAME, STATUS (COMPLETIONS), DURATION, AGE (default)
// - CONTAINERS, IMAGES, SELECTOR (wide)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/util/duration"

	"vortilis.com/vorpilot/internal/core/printers"
)

// JobExtractor extracts cells from batch/v1 Job objects.
type JobExtractor struct {
	columns []printers.ColumnDef
}

// NewJobExtractor creates a new JobExtractor.
func NewJobExtractor() *JobExtractor {
	return &JobExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the job",
				Priority:    0,
			},
			{
				Name:        "STATUS",
				Type:        "string",
				Format:      "",
				Description: "Job status (Complete/Failed/Running/Suspended)",
				Priority:    0,
			},
			{
				Name:        "COMPLETIONS",
				Type:        "string",
				Format:      "",
				Description: "Number of succeeded pods / desired completions",
				Priority:    0,
			},
			{
				Name:        "DURATION",
				Type:        "string",
				Format:      "",
				Description: "Time to complete the job",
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
				Name:        "CONTAINERS",
				Type:        "string",
				Format:      "",
				Description: "Container names",
				Priority:    1,
			},
			{
				Name:        "IMAGES",
				Type:        "string",
				Format:      "",
				Description: "Container images",
				Priority:    1,
			},
			{
				Name:        "SELECTOR",
				Type:        "string",
				Format:      "",
				Description: "Label selector",
				Priority:    1,
			},
		},
	}
}

// Columns returns the column definitions for Job.
func (j *JobExtractor) Columns() []printers.ColumnDef {
	return j.columns
}

// Extract extracts cell values from a Job object.
func (j *JobExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(j.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// STATUS
	cells[1] = j.extractStatus(obj)

	// COMPLETIONS
	cells[2] = j.extractCompletions(obj)

	// DURATION
	cells[3] = j.extractDuration(obj)

	// AGE
	cells[4] = ExtractAge(obj)

	// CONTAINERS (wide)
	cells[5] = ExtractContainerNames(obj)

	// IMAGES (wide)
	cells[6] = ExtractContainerImages(obj)

	// SELECTOR (wide)
	cells[7] = ExtractSelector(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractStatus extracts job status from conditions.
func (j *JobExtractor) extractStatus(obj map[string]any) string {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return "Pending"
	}

	// Check conditions for Complete or Failed
	conditions, ok := status["conditions"].([]any)
	if ok {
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
			case "Complete":
				return "Complete"
			case "Failed":
				return "Failed"
			case "Suspended":
				return "Suspended"
			}
		}
	}

	// Check if suspended via spec
	spec, ok := obj["spec"].(map[string]any)
	if ok {
		if suspended, ok := spec["suspend"].(bool); ok && suspended {
			return "Suspended"
		}
	}

	// Check for active pods
	active := ExtractInt64(obj, "status", "active")
	if active > 0 {
		return "Running"
	}

	return "Pending"
}

// extractCompletions extracts completion status as "succeeded/completions".
func (j *JobExtractor) extractCompletions(obj map[string]any) string {
	// Get desired completions (default to 1)
	completions := ExtractInt64(obj, "spec", "completions")
	if completions == 0 {
		// Check parallelism for work queue style jobs
		parallelism := ExtractInt64(obj, "spec", "parallelism")
		if parallelism > 0 {
			completions = 1 // Work queue jobs run until succeeded
		} else {
			completions = 1 // Default
		}
	}

	succeeded := ExtractInt64(obj, "status", "succeeded")

	return fmt.Sprintf("%d/%d", succeeded, completions)
}

// extractDuration extracts job duration.
func (j *JobExtractor) extractDuration(obj map[string]any) string {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return NoneValue
	}

	startTimeStr, _ := status["startTime"].(string)
	if startTimeStr == "" {
		return NoneValue
	}

	startTime, err := time.Parse(time.RFC3339, startTimeStr)
	if err != nil {
		return NoneValue
	}

	// Check for completion time
	completionTimeStr, _ := status["completionTime"].(string)
	if completionTimeStr != "" {
		completionTime, err := time.Parse(time.RFC3339, completionTimeStr)
		if err == nil {
			return duration.HumanDuration(completionTime.Sub(startTime))
		}
	}

	// Job still running - duration since start
	return duration.HumanDuration(time.Since(startTime))
}
