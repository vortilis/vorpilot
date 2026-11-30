// ingress.go provides cell extractor for Kubernetes Ingresses.
//
// Columns match kubectl get ingresses output:
// - NAME, CLASS, HOSTS, ADDRESS, PORTS, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"fmt"
	"sort"
	"strings"

	"vortilis.com/vorpilot/internal/core/printers"
)

// IngressExtractor extracts cells from networking.k8s.io/v1 Ingress objects.
type IngressExtractor struct {
	columns []printers.ColumnDef
}

// NewIngressExtractor creates a new IngressExtractor.
func NewIngressExtractor() *IngressExtractor {
	return &IngressExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the ingress",
				Priority:    0,
			},
			{
				Name:        "CLASS",
				Type:        "string",
				Format:      "",
				Description: "IngressClass name",
				Priority:    0,
			},
			{
				Name:        "HOSTS",
				Type:        "string",
				Format:      "",
				Description: "Hostnames",
				Priority:    0,
			},
			{
				Name:        "ADDRESS",
				Type:        "string",
				Format:      "",
				Description: "Load balancer addresses",
				Priority:    0,
			},
			{
				Name:        "PORTS",
				Type:        "string",
				Format:      "",
				Description: "Ports (80, 443)",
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

// Columns returns the column definitions for Ingress.
func (i *IngressExtractor) Columns() []printers.ColumnDef {
	return i.columns
}

// Extract extracts cell values from an Ingress object.
func (i *IngressExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(i.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// CLASS
	cells[1] = i.extractClass(obj)

	// HOSTS
	cells[2] = i.extractHosts(obj)

	// ADDRESS
	cells[3] = i.extractAddress(obj)

	// PORTS
	cells[4] = i.extractPorts(obj)

	// AGE
	cells[5] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    i.buildIngressStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractClass extracts the IngressClass name.
func (i *IngressExtractor) extractClass(obj map[string]any) string {
	// Try spec.ingressClassName first (v1)
	className := ExtractString(obj, "spec", "ingressClassName")
	if className != "" {
		return className
	}

	// Fallback to annotation (legacy)
	metadata, ok := obj["metadata"].(map[string]any)
	if ok {
		annotations, ok := metadata["annotations"].(map[string]any)
		if ok {
			if class, ok := annotations["kubernetes.io/ingress.class"].(string); ok {
				return class
			}
		}
	}

	return NoneValue
}

// extractHosts extracts unique hostnames from ingress rules.
func (i *IngressExtractor) extractHosts(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return "*"
	}

	rules, ok := spec["rules"].([]any)
	if !ok || len(rules) == 0 {
		return "*"
	}

	hosts := make(map[string]bool)
	for _, r := range rules {
		rule, ok := r.(map[string]any)
		if !ok {
			continue
		}
		host, ok := rule["host"].(string)
		if ok && host != "" {
			hosts[host] = true
		}
	}

	if len(hosts) == 0 {
		return "*"
	}

	// Sort for consistent output
	hostList := make([]string, 0, len(hosts))
	for h := range hosts {
		hostList = append(hostList, h)
	}
	sort.Strings(hostList)

	return strings.Join(hostList, ",")
}

// extractAddress extracts load balancer addresses.
// Refactored to reuse collectAddresses() (DRY).
func (i *IngressExtractor) extractAddress(obj map[string]any) string {
	addresses := i.collectAddresses(obj)
	if len(addresses) == 0 {
		return ""
	}
	return strings.Join(addresses, ",")
}

// buildIngressStructuredData returns labels + timestamps + addresses + backends + hasTLS.
// Uses BuildStructuredData as base, then adds Ingress-specific fields.
func (i *IngressExtractor) buildIngressStructuredData(obj map[string]any) map[string]any {
	result := BuildStructuredData(obj)

	// Collect addresses from status.loadBalancer.ingress[]
	addresses := i.collectAddresses(obj)
	if len(addresses) > 0 {
		result = addStructuredValue(result, "addresses", StringSliceToAnySlice(addresses))
	}

	spec, _ := obj["spec"].(map[string]any)
	if spec == nil {
		return result
	}

	// hasTLS — present only when true (absent = no TLS).
	// Follows Service pattern: only include non-empty values in structured_data.
	tls, _ := spec["tls"].([]any)
	if len(tls) > 0 {
		result = addStructuredValue(result, "hasTLS", true)
	}

	backends := i.collectIngressBackends(spec)
	if len(backends) > 0 {
		result = addStructuredValue(result, "backends", backends)
	}

	return result
}

func (i *IngressExtractor) collectIngressBackends(spec map[string]any) []any {
	var backends []any
	if defaultBackend, ok := spec["defaultBackend"].(map[string]any); ok {
		if entry := i.extractBackendEntry("", defaultBackend); entry != nil {
			backends = append(backends, entry)
		}
	}
	rules, _ := spec["rules"].([]any)
	for _, rule := range rules {
		backends = append(backends, i.extractRuleBackends(rule)...)
	}
	return backends
}

func (i *IngressExtractor) extractRuleBackends(value any) []any {
	rule, _ := value.(map[string]any)
	http, _ := rule["http"].(map[string]any)
	if http == nil {
		return nil
	}
	host, _ := rule["host"].(string)
	paths, _ := http["paths"].([]any)
	backends := make([]any, 0, len(paths))
	for _, value := range paths {
		path, _ := value.(map[string]any)
		backend, _ := path["backend"].(map[string]any)
		if backend == nil {
			continue
		}
		if entry := i.extractBackendEntry(host, backend); entry != nil {
			backends = append(backends, entry)
		}
	}
	return backends
}

// collectAddresses collects LB addresses from status.loadBalancer.ingress[].
// Returns nil if no addresses (not empty slice).
func (i *IngressExtractor) collectAddresses(obj map[string]any) []string {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return nil
	}
	loadBalancer, ok := status["loadBalancer"].(map[string]any)
	if !ok {
		return nil
	}
	ingress, ok := loadBalancer["ingress"].([]any)
	if !ok || len(ingress) == 0 {
		return nil
	}

	var addresses []string
	for _, ing := range ingress {
		entry, ok := ing.(map[string]any)
		if !ok {
			continue
		}
		if ip, ok := entry["ip"].(string); ok && ip != "" {
			addresses = append(addresses, ip)
		} else if hostname, ok := entry["hostname"].(string); ok && hostname != "" {
			addresses = append(addresses, hostname)
		}
	}
	return addresses
}

// extractBackendEntry builds a backend map from a backend spec.
// Port is always normalized to string for stable frontend typing.
// Returns nil if service name is empty.
func (i *IngressExtractor) extractBackendEntry(host string, backend map[string]any) map[string]any {
	service, _ := backend["service"].(map[string]any)
	if service == nil {
		return nil
	}
	name, _ := service["name"].(string)
	if name == "" {
		return nil
	}
	port, _ := service["port"].(map[string]any)
	return map[string]any{
		"host":        host,
		"serviceName": name,
		"servicePort": extractPortAsString(port),
	}
}

// extractPortAsString extracts port value as string.
// Handles both port.number (float64 from JSON) and port.name (string).
// Returns "" if neither is set.
func extractPortAsString(port map[string]any) string {
	if port == nil {
		return ""
	}
	// Try port.name first (named port)
	if name, ok := port["name"].(string); ok && name != "" {
		return name
	}
	// Try port.number (numeric port)
	if num, ok := numberValue(port["number"]); ok {
		return fmt.Sprintf("%d", num)
	}
	return ""
}

// extractPorts extracts ports based on TLS configuration.
func (i *IngressExtractor) extractPorts(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return "80"
	}

	tls, ok := spec["tls"].([]any)
	if ok && len(tls) > 0 {
		return "80, 443"
	}

	return "80"
}
