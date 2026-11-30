// cronjob.go provides cell extractor for Kubernetes CronJobs.
//
// Columns match kubectl get cronjobs output:
// - NAME, SCHEDULE, TIMEZONE, SUSPEND, ACTIVE, LAST SCHEDULE, AGE (default)
// - CONTAINERS, IMAGES, SELECTOR (wide)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"time"

	"k8s.io/apimachinery/pkg/util/duration"

	"vortilis.com/vorpilot/internal/core/printers"
)

// CronJobExtractor extracts cells from batch/v1 CronJob objects.
type CronJobExtractor struct {
	columns []printers.ColumnDef
}

// NewCronJobExtractor creates a new CronJobExtractor.
func NewCronJobExtractor() *CronJobExtractor {
	return &CronJobExtractor{columns: []printers.ColumnDef{
		columnDef("NAME", "string", "name", "Name of the cronjob", 0),
		columnDef("SCHEDULE", "string", "", "Cron schedule expression", 0),
		columnDef("TIMEZONE", "string", "", "Timezone for the schedule", 0),
		columnDef("SUSPEND", "string", "", "Whether the cronjob is suspended", 0),
		columnDef("ACTIVE", "integer", "", "Number of active jobs", 0),
		columnDef("LAST SCHEDULE", "string", "", "Time since last scheduled job", 0),
		columnDef("AGE", "string", "date-time", "Time since creation", 0),
		columnDef("CONTAINERS", "string", "", "Container names", 1),
		columnDef("IMAGES", "string", "", "Container images", 1),
		columnDef("SELECTOR", "string", "", "Label selector", 1),
	}}
}

// Columns returns the column definitions for CronJob.
func (c *CronJobExtractor) Columns() []printers.ColumnDef {
	return c.columns
}

// Extract extracts cell values from a CronJob object.
func (c *CronJobExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(c.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// SCHEDULE
	cells[1] = ExtractString(obj, "spec", "schedule")
	if cells[1] == "" {
		cells[1] = NoneValue
	}

	// TIMEZONE
	cells[2] = c.extractTimezone(obj)

	// SUSPEND
	cells[3] = c.extractSuspend(obj)

	// ACTIVE
	cells[4] = c.extractActive(obj)

	// LAST SCHEDULE
	cells[5] = c.extractLastSchedule(obj)

	// AGE
	cells[6] = ExtractAge(obj)

	// CONTAINERS (wide) - from job template
	cells[7] = c.extractContainerNames(obj)

	// IMAGES (wide) - from job template
	cells[8] = c.extractContainerImages(obj)

	// SELECTOR (wide)
	cells[9] = c.extractSelector(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractTimezone extracts timezone from CronJob spec.
func (c *CronJobExtractor) extractTimezone(obj map[string]any) string {
	tz := ExtractString(obj, "spec", "timeZone")
	if tz == "" {
		return "*" // Default - uses kube-controller-manager timezone
	}
	return tz
}

// extractSuspend extracts suspend status from CronJob spec.
func (c *CronJobExtractor) extractSuspend(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return "False"
	}

	suspended, ok := spec["suspend"].(bool)
	if ok && suspended {
		return "True"
	}
	return "False"
}

// extractActive extracts the count of active jobs.
func (c *CronJobExtractor) extractActive(obj map[string]any) string {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return "0"
	}

	activeJobs, ok := status["active"].([]any)
	if !ok {
		return "0"
	}

	return FormatInt64(int64(len(activeJobs)))
}

// extractLastSchedule extracts time since last scheduled job.
func (c *CronJobExtractor) extractLastSchedule(obj map[string]any) string {
	lastScheduleStr := ExtractString(obj, "status", "lastScheduleTime")
	if lastScheduleStr == "" {
		return NoneValue
	}

	lastSchedule, err := time.Parse(time.RFC3339, lastScheduleStr)
	if err != nil {
		return NoneValue
	}

	return duration.HumanDuration(time.Since(lastSchedule))
}

// extractContainerNames extracts container names from job template.
func (c *CronJobExtractor) extractContainerNames(obj map[string]any) string {
	containers := c.getJobTemplateContainers(obj)
	if len(containers) == 0 {
		return NoneValue
	}

	return extractNamesFromContainers(containers)
}

// extractContainerImages extracts container images from job template.
func (c *CronJobExtractor) extractContainerImages(obj map[string]any) string {
	containers := c.getJobTemplateContainers(obj)
	if len(containers) == 0 {
		return NoneValue
	}

	return extractImagesFromContainers(containers)
}

// getJobTemplateContainers extracts containers from CronJob job template.
// Path: .spec.jobTemplate.spec.template.spec.containers
func (c *CronJobExtractor) getJobTemplateContainers(obj map[string]any) []any {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return nil
	}

	jobTemplate, ok := spec["jobTemplate"].(map[string]any)
	if !ok {
		return nil
	}

	jobSpec, ok := jobTemplate["spec"].(map[string]any)
	if !ok {
		return nil
	}

	template, ok := jobSpec["template"].(map[string]any)
	if !ok {
		return nil
	}

	templateSpec, ok := template["spec"].(map[string]any)
	if !ok {
		return nil
	}

	containers, _ := templateSpec["containers"].([]any)
	return containers
}

// extractSelector extracts selector from job template.
func (c *CronJobExtractor) extractSelector(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	jobTemplate, ok := spec["jobTemplate"].(map[string]any)
	if !ok {
		return NoneValue
	}

	jobSpec, ok := jobTemplate["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	// Jobs use generated selectors, so we need to check the template labels
	selector, ok := jobSpec["selector"].(map[string]any)
	if ok {
		matchLabels, ok := selector["matchLabels"].(map[string]any)
		if ok && len(matchLabels) > 0 {
			return formatLabels(matchLabels)
		}
	}

	return NoneValue
}

// extractNamesFromContainers extracts container names from containers slice.
func extractNamesFromContainers(containers []any) string {
	if len(containers) == 0 {
		return NoneValue
	}

	var names []string
	for _, c := range containers {
		container, ok := c.(map[string]any)
		if !ok {
			continue
		}
		name, ok := container["name"].(string)
		if ok {
			names = append(names, name)
		}
	}

	if len(names) == 0 {
		return NoneValue
	}

	result := names[0]
	for i := 1; i < len(names); i++ {
		result += "," + names[i]
	}
	return result
}

// extractImagesFromContainers extracts container images from containers slice.
func extractImagesFromContainers(containers []any) string {
	if len(containers) == 0 {
		return NoneValue
	}

	var images []string
	for _, c := range containers {
		container, ok := c.(map[string]any)
		if !ok {
			continue
		}
		image, ok := container["image"].(string)
		if ok {
			images = append(images, image)
		}
	}

	if len(images) == 0 {
		return NoneValue
	}

	result := images[0]
	for i := 1; i < len(images); i++ {
		result += "," + images[i]
	}
	return result
}
