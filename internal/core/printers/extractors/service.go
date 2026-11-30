// service.go provides cell extractor for Kubernetes Services.
//
// Columns match kubectl get services output:
// - NAME, TYPE, CLUSTER-IP, EXTERNAL-IP, PORT(S), AGE (default)
// - SELECTOR (wide)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"fmt"
	"sort"
	"strings"

	"vortilis.com/vorpilot/internal/core/printers"
)

// ServiceExtractor extracts cells from core/v1 Service objects.
type ServiceExtractor struct {
	columns []printers.ColumnDef
}

// NewServiceExtractor creates a new ServiceExtractor.
func NewServiceExtractor() *ServiceExtractor {
	return &ServiceExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the service",
				Priority:    0,
			},
			{
				Name:        "TYPE",
				Type:        "string",
				Format:      "",
				Description: "Service type (ClusterIP, NodePort, LoadBalancer, ExternalName)",
				Priority:    0,
			},
			{
				Name:        "CLUSTER-IP",
				Type:        "string",
				Format:      "",
				Description: "Cluster-internal IP address",
				Priority:    0,
			},
			{
				Name:        "EXTERNAL-IP",
				Type:        "string",
				Format:      "",
				Description: "External IP addresses",
				Priority:    0,
			},
			{
				Name:        "PORT(S)",
				Type:        "string",
				Format:      "",
				Description: "Service ports",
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
				Name:        "SELECTOR",
				Type:        "string",
				Format:      "",
				Description: "Pod selector labels",
				Priority:    1,
			},
		},
	}
}

// Columns returns the column definitions for Service.
func (s *ServiceExtractor) Columns() []printers.ColumnDef {
	return s.columns
}

// Extract extracts cell values from a Service object.
func (s *ServiceExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(s.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// TYPE
	svcType := ExtractString(obj, "spec", "type")
	if svcType == "" {
		svcType = "ClusterIP" // Default
	}
	cells[1] = svcType

	// CLUSTER-IP
	clusterIP := ExtractString(obj, "spec", "clusterIP")
	if clusterIP == "" {
		clusterIP = NoneValue
	}
	cells[2] = clusterIP

	// EXTERNAL-IP
	cells[3] = s.extractExternalIP(obj, svcType)

	// PORT(S)
	cells[4] = s.extractPorts(obj, svcType)

	// AGE
	cells[5] = ExtractAge(obj)

	// SELECTOR (wide)
	cells[6] = s.extractServiceSelector(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    s.buildServiceStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// buildServiceStructuredData returns labels + timestamps + externalIPs + selector.
// Uses BuildStructuredData as base (labels + timestamps), then adds resource-specific fields.
func (s *ServiceExtractor) buildServiceStructuredData(obj map[string]any) map[string]any {
	result := BuildStructuredData(obj) // labels + timestamps

	spec, _ := obj["spec"].(map[string]any)
	externalIPs := append(serviceExternalIPs(spec), loadBalancerAddresses(obj)...)

	if len(externalIPs) > 0 {
		result = addStructuredValue(result, "externalIPs", StringSliceToAnySlice(externalIPs))
	}

	selector := serviceSelector(spec)
	if len(selector) > 0 {
		result = addStructuredValue(result, "selector", StringMapToAnyMap(selector))
	}

	return result
}

// extractExternalIP extracts external IP addresses from Service.
func (s *ServiceExtractor) extractExternalIP(obj map[string]any, svcType string) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	// Handle ExternalName type
	if svcType == "ExternalName" {
		externalName, _ := spec["externalName"].(string)
		if externalName != "" {
			return externalName
		}
		return NoneValue
	}

	ips := serviceExternalIPs(spec)

	if svcType == "LoadBalancer" {
		ips = append(ips, loadBalancerAddresses(obj)...)
		if len(ips) == 0 {
			return "<pending>"
		}
	}

	if len(ips) == 0 {
		return NoneValue
	}

	return strings.Join(ips, ",")
}

func serviceExternalIPs(spec map[string]any) []string {
	values, _ := spec["externalIPs"].([]any)
	ips := make([]string, 0, len(values))
	for _, value := range values {
		if ip, ok := value.(string); ok {
			ips = append(ips, ip)
		}
	}
	return ips
}

func loadBalancerAddresses(obj map[string]any) []string {
	status, _ := obj["status"].(map[string]any)
	loadBalancer, _ := status["loadBalancer"].(map[string]any)
	ingress, _ := loadBalancer["ingress"].([]any)
	addresses := make([]string, 0, len(ingress))
	for _, value := range ingress {
		entry, _ := value.(map[string]any)
		if ip, _ := entry["ip"].(string); ip != "" {
			addresses = append(addresses, ip)
			continue
		}
		if hostname, _ := entry["hostname"].(string); hostname != "" {
			addresses = append(addresses, hostname)
		}
	}
	return addresses
}

func serviceSelector(spec map[string]any) map[string]string {
	selector, _ := spec["selector"].(map[string]any)
	result := make(map[string]string, len(selector))
	for key, value := range selector {
		if text, ok := value.(string); ok {
			result[key] = text
		}
	}
	return result
}

// extractPorts extracts port specifications from Service.
func (s *ServiceExtractor) extractPorts(obj map[string]any, svcType string) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	ports, ok := spec["ports"].([]any)
	if !ok || len(ports) == 0 {
		return NoneValue
	}

	var portStrs []string
	for _, p := range ports {
		port, ok := p.(map[string]any)
		if !ok {
			continue
		}

		// Get port number
		portNum, _ := numberValue(port["port"])
		protocol, _ := port["protocol"].(string)
		if protocol == "" {
			protocol = "TCP"
		}

		// For NodePort, show port:nodePort/protocol
		if svcType == "NodePort" || svcType == "LoadBalancer" {
			nodePort, hasNodePort := numberValue(port["nodePort"])
			if hasNodePort && nodePort > 0 {
				portStrs = append(portStrs, fmt.Sprintf("%d:%d/%s", portNum, nodePort, protocol))
				continue
			}
		}

		portStrs = append(portStrs, fmt.Sprintf("%d/%s", portNum, protocol))
	}

	if len(portStrs) == 0 {
		return NoneValue
	}

	return strings.Join(portStrs, ",")
}

// extractServiceSelector extracts selector from Service spec.
func (s *ServiceExtractor) extractServiceSelector(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	selector, ok := spec["selector"].(map[string]any)
	if !ok || len(selector) == 0 {
		return NoneValue
	}

	// Sort keys for consistent output
	keys := make([]string, 0, len(selector))
	for k := range selector {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(selector))
	for _, k := range keys {
		v, _ := selector[k].(string)
		parts = append(parts, k+"="+v)
	}

	return strings.Join(parts, ",")
}
