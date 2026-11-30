// Package matchers provides resource relationship discovery implementations.
// This file implements IngressMatcher for Ingress and IngressClass resources.
// Discovers backend Services, TLS secrets, and IngressClass references.
package matchers

import (
	"context"

	"vortilis.com/vorpilot/internal/core/topology"
)

// IngressMatcher discovers relations for Ingress and IngressClass resources.
type IngressMatcher struct{}

// NewIngressMatcher creates a new IngressMatcher.
func NewIngressMatcher() *IngressMatcher {
	return &IngressMatcher{}
}

// Kinds returns the resource kinds this matcher handles.
func (m *IngressMatcher) Kinds() []string {
	return []string{"Ingress", "IngressClass"}
}

// Match finds related resources for an Ingress or IngressClass node.
func (m *IngressMatcher) Match(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
) (*topology.MatchResult, error) {
	switch node.Kind {
	case "Ingress":
		return m.matchIngress(ctx, node, crawler, opts)
	case "IngressClass":
		return m.matchIngressClass(ctx, node, crawler, opts)
	default:
		return &topology.MatchResult{}, nil
	}
}

// matchIngress finds relations for Ingress.
// Relations:
// - Down: backend services from rules
// - Down: default backend service (if present)
// - Side: TLS secrets
// - Side: IngressClass
func (m *IngressMatcher) matchIngress(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
) (*topology.MatchResult, error) {
	result := &topology.MatchResult{
		Nodes:  make([]*topology.Node, 0),
		Edges:  make([]*topology.Edge, 0),
		Errors: make([]topology.PartialError, 0),
	}

	spec := m.getSpec(node.Object)
	if spec == nil {
		return result, nil
	}

	getRequests := m.ingressResourceRefs(node, spec, opts)

	// Execute batch GET
	if len(getRequests) > 0 {
		nodes, errors := crawler.GetResourcesBatch(ctx, getRequests, opts.MaxConcurrent)
		result.Errors = append(result.Errors, errors...)

		m.appendIngressResources(node, nodes, result)
	}

	// Add load balancer IP to summary
	m.addLoadBalancerSummary(node)

	return result, nil
}

// matchIngressClass finds relations for IngressClass.
// Relations:
// - Up (reverse): Ingresses using this class
func (m *IngressMatcher) matchIngressClass(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
) (*topology.MatchResult, error) {
	return matchReverseSpecReference(
		ctx, node, crawler, opts, "ingresses", "ingressClassName", topology.RelationUsesConfig,
	), nil
}

func (m *IngressMatcher) ingressResourceRefs(
	node *topology.Node,
	spec map[string]any,
	opts topology.BuildOptions,
) []topology.ResourceRef {
	var refs []topology.ResourceRef
	if opts.IncludeNetwork {
		for name := range m.backendServiceNames(spec) {
			refs = append(refs, topology.ResourceRef{
				ResourceType: "services", Namespace: node.Namespace, Name: name,
			})
		}
	}
	if opts.IncludeConfig {
		for name := range m.tlsSecretNames(spec) {
			refs = append(refs, topology.ResourceRef{
				ResourceType: "secrets", Namespace: node.Namespace, Name: name,
			})
		}
	}
	if ingressClassName, _ := spec["ingressClassName"].(string); ingressClassName != "" {
		refs = append(refs, topology.ResourceRef{
			ResourceType: "ingressclasses", Name: ingressClassName,
		})
	}
	return refs
}

func (m *IngressMatcher) backendServiceNames(spec map[string]any) map[string]bool {
	serviceNames := make(map[string]bool)
	if defaultBackend, ok := spec["defaultBackend"].(map[string]any); ok {
		if name := m.parseBackendServiceName(defaultBackend); name != "" {
			serviceNames[name] = true
		}
	}
	for _, rule := range objectMaps(spec["rules"]) {
		for _, path := range objectMaps(nestedValue(rule, "http", "paths")) {
			backend, _ := path["backend"].(map[string]any)
			if name := m.parseBackendServiceName(backend); name != "" {
				serviceNames[name] = true
			}
		}
	}
	return serviceNames
}

func (m *IngressMatcher) tlsSecretNames(spec map[string]any) map[string]bool {
	secretNames := make(map[string]bool)
	for _, tlsEntry := range objectMaps(spec["tls"]) {
		if name, _ := tlsEntry["secretName"].(string); name != "" {
			secretNames[name] = true
		}
	}
	return secretNames
}

func (m *IngressMatcher) appendIngressResources(
	node *topology.Node,
	resources map[string]*topology.Node,
	result *topology.MatchResult,
) {
	for _, resource := range resources {
		result.Nodes = append(result.Nodes, resource)
		relation := topology.RelationUsesConfig
		switch resource.Kind {
		case "Service":
			relation = topology.RelationRoutes
		case "Secret":
			EnrichSecretSummary(resource)
		}
		result.Edges = append(result.Edges, &topology.Edge{
			ID:       topology.MakeEdgeID(node.ID, resource.ID, relation),
			Source:   node.ID,
			Target:   resource.ID,
			Relation: relation,
			Style:    topology.StyleForRelation(relation),
		})
	}
}

// getSpec returns the spec from object.
func (m *IngressMatcher) getSpec(obj map[string]any) map[string]any {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return nil
	}
	return spec
}

// parseBackendServiceName extracts service name from backend.
func (m *IngressMatcher) parseBackendServiceName(backend map[string]any) string {
	service, ok := backend["service"].(map[string]any)
	if !ok {
		return ""
	}
	name, _ := service["name"].(string)
	return name
}

// addLoadBalancerSummary adds LB IP to ingress summary.
func (m *IngressMatcher) addLoadBalancerSummary(node *topology.Node) {
	status, ok := node.Object["status"].(map[string]any)
	if !ok {
		return
	}
	loadBalancer, ok := status["loadBalancer"].(map[string]any)
	if !ok {
		return
	}
	ingress, ok := loadBalancer["ingress"].([]any)
	if !ok || len(ingress) == 0 {
		return
	}

	// Get first ingress entry
	first, ok := ingress[0].(map[string]any)
	if !ok {
		return
	}

	if ip, ok := first["ip"].(string); ok && ip != "" {
		node.Summary["loadBalancerIP"] = ip
	} else if hostname, ok := first["hostname"].(string); ok && hostname != "" {
		node.Summary["loadBalancerHostname"] = hostname
	}
}

// ensure IngressMatcher implements Matcher interface
var _ topology.Matcher = (*IngressMatcher)(nil)
