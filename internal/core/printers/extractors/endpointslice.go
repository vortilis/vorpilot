// endpointslice.go provides cell extractor for Kubernetes EndpointSlices.
//
// EndpointSlice represents a subset of endpoints for a Service, providing
// a scalable alternative to Endpoints for large services.
//
// Columns match kubectl get endpointslices output:
// - NAME, ADDRESSTYPE, PORTS, ENDPOINTS, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"strings"

	"vortilis.com/vorpilot/internal/core/printers"
)

// EndpointSliceExtractor extracts cells from discovery.k8s.io/v1 EndpointSlice objects.
type EndpointSliceExtractor struct {
	columns []printers.ColumnDef
}

// NewEndpointSliceExtractor creates a new EndpointSliceExtractor.
func NewEndpointSliceExtractor() *EndpointSliceExtractor {
	return &EndpointSliceExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the endpoint slice",
				Priority:    0,
			},
			{
				Name:        "ADDRESSTYPE",
				Type:        "string",
				Format:      "",
				Description: "Type of addresses (IPv4, IPv6, FQDN)",
				Priority:    0,
			},
			{
				Name:        "PORTS",
				Type:        "string",
				Format:      "",
				Description: "Ports (max 3 shown)",
				Priority:    0,
			},
			{
				Name:        "ENDPOINTS",
				Type:        "string",
				Format:      "",
				Description: "Endpoint addresses (max 3 shown)",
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

// Columns returns the column definitions for EndpointSlice.
func (e *EndpointSliceExtractor) Columns() []printers.ColumnDef {
	return e.columns
}

// Extract extracts cell values from an EndpointSlice object.
func (e *EndpointSliceExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(e.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// ADDRESSTYPE
	cells[1] = e.extractAddressType(obj)

	// PORTS
	cells[2] = e.extractPorts(obj)

	// ENDPOINTS
	cells[3] = e.extractEndpoints(obj)

	// AGE
	cells[4] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractAddressType extracts the address type.
func (e *EndpointSliceExtractor) extractAddressType(obj map[string]any) string {
	addrType, _ := obj["addressType"].(string)
	if addrType == "" {
		return NoneValue
	}
	return addrType
}

// extractPorts extracts and formats ports (max 3 shown).
func (e *EndpointSliceExtractor) extractPorts(obj map[string]any) string {
	ports, ok := obj["ports"].([]any)
	if !ok || len(ports) == 0 {
		return NoneValue
	}

	const maxPorts = 3
	portStrs := make([]string, 0, len(ports))

	for i, p := range ports {
		if i >= maxPorts {
			remaining := len(ports) - maxPorts
			portStrs = append(portStrs, FormatInt64(int64(remaining))+" more...")
			break
		}

		port, ok := p.(map[string]any)
		if !ok {
			continue
		}

		portNum, _ := numberValue(port["port"])
		protocol, _ := port["protocol"].(string)
		name, _ := port["name"].(string)

		var portStr string
		if name != "" {
			portStr = name + "/" + FormatInt64(portNum)
		} else {
			portStr = FormatInt64(portNum)
		}

		if protocol != "" && protocol != "TCP" {
			portStr += "/" + protocol
		}

		portStrs = append(portStrs, portStr)
	}

	if len(portStrs) == 0 {
		return NoneValue
	}
	return strings.Join(portStrs, ",")
}

// extractEndpoints extracts and formats endpoint addresses (max 3 shown).
func (e *EndpointSliceExtractor) extractEndpoints(obj map[string]any) string {
	endpoints, ok := obj["endpoints"].([]any)
	if !ok || len(endpoints) == 0 {
		return NoneValue
	}

	const maxEndpoints = 3
	addrStrs := make([]string, 0, maxEndpoints)
	totalAddrs := 0

	for _, ep := range endpoints {
		endpoint, ok := ep.(map[string]any)
		if !ok {
			continue
		}

		addresses, ok := endpoint["addresses"].([]any)
		if !ok {
			continue
		}
		totalAddrs += len(addresses)

		for _, addr := range addresses {
			if len(addrStrs) >= maxEndpoints {
				break
			}
			if addrStr, ok := addr.(string); ok {
				addrStrs = append(addrStrs, addrStr)
			}
		}
	}

	if len(addrStrs) == 0 {
		return NoneValue
	}

	result := strings.Join(addrStrs, ",")
	if totalAddrs > maxEndpoints {
		remaining := totalAddrs - maxEndpoints
		result += " + " + FormatInt64(int64(remaining)) + " more..."
	}

	return result
}
