// endpoints.go provides cell extractor for Kubernetes Endpoints.
//
// Columns match kubectl get endpoints output:
// - NAME, ENDPOINTS, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"fmt"
	"strings"

	"vortilis.com/vorpilot/internal/core/printers"
)

const maxEndpointsToShow = 3

// EndpointsExtractor extracts cells from core/v1 Endpoints objects.
type EndpointsExtractor struct {
	columns []printers.ColumnDef
}

// NewEndpointsExtractor creates a new EndpointsExtractor.
func NewEndpointsExtractor() *EndpointsExtractor {
	return &EndpointsExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the endpoints",
				Priority:    0,
			},
			{
				Name:        "ENDPOINTS",
				Type:        "string",
				Format:      "",
				Description: "Endpoint addresses (IP:port)",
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

// Columns returns the column definitions for Endpoints.
func (e *EndpointsExtractor) Columns() []printers.ColumnDef {
	return e.columns
}

// Extract extracts cell values from an Endpoints object.
func (e *EndpointsExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(e.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// ENDPOINTS
	cells[1] = e.extractEndpoints(obj)

	// AGE
	cells[2] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractEndpoints extracts endpoint addresses as IP:port list.
func (e *EndpointsExtractor) extractEndpoints(obj map[string]any) string {
	subsets, ok := obj["subsets"].([]any)
	if !ok || len(subsets) == 0 {
		return NoneValue
	}

	var endpoints []string
	total := 0

	for _, subset := range subsets {
		remaining := maxEndpointsToShow - len(endpoints)
		values, count := endpointsFromSubset(subset, remaining)
		total += count
		endpoints = append(endpoints, values...)
	}

	if len(endpoints) == 0 {
		return NoneValue
	}

	result := strings.Join(endpoints, ",")
	if total > maxEndpointsToShow {
		result += fmt.Sprintf(" + %d more...", total-maxEndpointsToShow)
	}

	return result
}

func endpointsFromSubset(value any, limit int) ([]string, int) {
	subset, ok := value.(map[string]any)
	if !ok {
		return nil, 0
	}
	addresses, ok := subset["addresses"].([]any)
	if !ok {
		return nil, 0
	}
	ports, _ := subset["ports"].([]any)
	result := make([]string, 0, limit)
	total := 0
	for _, value := range addresses {
		values, count := endpointsForAddress(value, ports, limit-len(result))
		result = append(result, values...)
		total += count
	}
	return result, total
}

func endpointsForAddress(value any, ports []any, limit int) ([]string, int) {
	address, ok := value.(map[string]any)
	if !ok {
		return nil, 0
	}
	ip, _ := address["ip"].(string)
	if ip == "" {
		return nil, 0
	}
	if len(ports) == 0 {
		if limit > 0 {
			return []string{ip}, 1
		}
		return nil, 1
	}
	result := make([]string, 0, limit)
	total := 0
	for _, value := range ports {
		port, ok := value.(map[string]any)
		if !ok {
			continue
		}
		total++
		portNumber, _ := numberValue(port["port"])
		if len(result) < limit {
			result = append(result, fmt.Sprintf("%s:%d", ip, portNumber))
		}
	}
	return result, total
}
