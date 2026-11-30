// event.go provides cell extractor for Kubernetes Events.
//
// Columns match kubectl get events output:
// - LAST SEEN, TYPE, REASON, OBJECT, MESSAGE (default)
// - SUBOBJECT, SOURCE, FIRST SEEN, COUNT, NAME (wide)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/util/duration"
	"vortilis.com/vorpilot/internal/core/printers"
)

// EventExtractor extracts cells from core/v1 Event objects.
type EventExtractor struct {
	columns []printers.ColumnDef
}

// NewEventExtractor creates a new EventExtractor.
func NewEventExtractor() *EventExtractor {
	return &EventExtractor{columns: []printers.ColumnDef{
		columnDef("LAST SEEN", "string", "date-time", "Time since last occurrence", 0),
		columnDef("TYPE", "string", "", "Event type (Normal, Warning)", 0),
		columnDef("REASON", "string", "", "Event reason", 0),
		columnDef("OBJECT", "string", "", "Involved object (kind/name)", 0),
		columnDef("MESSAGE", "string", "", "Event message", 0),
		columnDef("SUBOBJECT", "string", "", "Subobject path", 1),
		columnDef("SOURCE", "string", "", "Event source component/host", 1),
		columnDef("FIRST SEEN", "string", "date-time", "Time since first occurrence", 1),
		columnDef("COUNT", "integer", "", "Number of occurrences", 1),
		columnDef("NAME", "string", "name", "Event name", 1),
	}}
}

// Columns returns the column definitions for Event.
func (e *EventExtractor) Columns() []printers.ColumnDef {
	return e.columns
}

// Extract extracts cell values from an Event object.
func (e *EventExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(e.columns))

	// LAST SEEN
	cells[0] = e.extractLastSeen(obj)

	// TYPE
	eventType, _ := obj["type"].(string)
	if eventType == "" {
		eventType = "Normal"
	}
	cells[1] = eventType

	// REASON
	reason, _ := obj["reason"].(string)
	if reason == "" {
		reason = UnknownValue
	}
	cells[2] = reason

	// OBJECT (kind/name)
	cells[3] = e.extractInvolvedObject(obj)

	// MESSAGE
	message, _ := obj["message"].(string)
	if message == "" {
		message = NoneValue
	}
	cells[4] = message

	// SUBOBJECT (wide)
	cells[5] = e.extractSubobject(obj)

	// SOURCE (wide)
	cells[6] = e.extractSource(obj)

	// FIRST SEEN (wide)
	cells[7] = e.extractFirstSeen(obj)

	// COUNT (wide)
	count := ExtractInt64(obj, "count")
	if count == 0 {
		count = 1
	}
	cells[8] = FormatInt64(count)

	// NAME (wide)
	cells[9] = ExtractName(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractLastSeen extracts the last seen timestamp.
func (e *EventExtractor) extractLastSeen(obj map[string]any) string {
	// Try lastTimestamp first
	if lastTS := ExtractString(obj, "lastTimestamp"); lastTS != "" {
		if t, err := time.Parse(time.RFC3339, lastTS); err == nil {
			return duration.HumanDuration(time.Since(t))
		}
	}

	// Try eventTime (new events API)
	if eventTime := ExtractString(obj, "eventTime"); eventTime != "" {
		if t, err := time.Parse(time.RFC3339, eventTime); err == nil {
			return duration.HumanDuration(time.Since(t))
		}
	}

	// Fall back to metadata.creationTimestamp
	return ExtractAge(obj)
}

// extractFirstSeen extracts the first seen timestamp.
func (e *EventExtractor) extractFirstSeen(obj map[string]any) string {
	if firstTS := ExtractString(obj, "firstTimestamp"); firstTS != "" {
		if t, err := time.Parse(time.RFC3339, firstTS); err == nil {
			return duration.HumanDuration(time.Since(t))
		}
	}

	// Fall back to metadata.creationTimestamp
	return ExtractAge(obj)
}

// extractInvolvedObject extracts the involved object as kind/name.
func (e *EventExtractor) extractInvolvedObject(obj map[string]any) string {
	involvedObject, ok := obj["involvedObject"].(map[string]any)
	if !ok {
		return UnknownValue
	}

	kind, _ := involvedObject["kind"].(string)
	name, _ := involvedObject["name"].(string)

	if kind == "" || name == "" {
		return UnknownValue
	}

	return fmt.Sprintf("%s/%s", kind, name)
}

// extractSubobject extracts the subobject path (e.g., container name).
func (e *EventExtractor) extractSubobject(obj map[string]any) string {
	involvedObject, ok := obj["involvedObject"].(map[string]any)
	if !ok {
		return NoneValue
	}

	fieldPath, _ := involvedObject["fieldPath"].(string)
	if fieldPath == "" {
		return NoneValue
	}

	return fieldPath
}

// extractSource extracts the event source as component/host.
func (e *EventExtractor) extractSource(obj map[string]any) string {
	source, ok := obj["source"].(map[string]any)
	if !ok {
		// Try reportingController (new events API)
		controller := ExtractString(obj, "reportingController")
		if controller != "" {
			return controller
		}
		return NoneValue
	}

	component, _ := source["component"].(string)
	host, _ := source["host"].(string)

	if component == "" && host == "" {
		return NoneValue
	}

	if host == "" {
		return component
	}

	if component == "" {
		return host
	}

	return fmt.Sprintf("%s, %s", component, host)
}
