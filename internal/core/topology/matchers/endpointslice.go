// Package matchers provides resource relationship discovery implementations.
// This file implements EndpointSliceMatcher for EndpointSlice resources.
// Discovers the owning Service and external endpoints.
package matchers

import (
	"context"

	"vortilis.com/vorpilot/internal/core/topology"
)

// EndpointSliceMatcher discovers relations for EndpointSlice resources.
type EndpointSliceMatcher struct{}

// NewEndpointSliceMatcher creates a new EndpointSliceMatcher.
func NewEndpointSliceMatcher() *EndpointSliceMatcher {
	return &EndpointSliceMatcher{}
}

// Kinds returns the resource kinds this matcher handles.
func (m *EndpointSliceMatcher) Kinds() []string {
	return []string{"EndpointSlice"}
}

// Match finds related resources for an EndpointSlice node.
// Relations:
// - Up: Service (via kubernetes.io/service-name label)
// - Down: External endpoints (if no targetRef)
func (m *EndpointSliceMatcher) Match(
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

	// Get service name from label
	labels := crawler.ParseLabels(node.Object)
	serviceName := labels["kubernetes.io/service-name"]
	if serviceName == "" {
		return result, nil
	}

	// Fetch the owning Service
	service := topology.ResourceRef{ResourceType: "services", Namespace: node.Namespace, Name: serviceName}
	svcNode, err := crawler.GetResource(ctx, service.ResourceType, service.Namespace, service.Name)
	if err != nil {
		result.Errors = append(result.Errors, topology.NotRead(crawler, service, err))
		return result, nil
	}

	if svcNode != nil {
		result.Nodes = append(result.Nodes, svcNode)
		result.Edges = append(result.Edges, &topology.Edge{
			ID:       topology.MakeEdgeID(svcNode.ID, node.ID, topology.RelationSelects),
			Source:   svcNode.ID,
			Target:   node.ID,
			Relation: topology.RelationSelects,
			Style:    topology.StyleForRelation(topology.RelationSelects),
		})
	}

	// Check for external endpoints (no targetRef)
	if opts.IncludeNetwork {
		m.processExternalEndpoints(node, result)
	}

	return result, nil
}

// processExternalEndpoints creates External node for endpoints without targetRef.
func (m *EndpointSliceMatcher) processExternalEndpoints(
	node *topology.Node,
	result *topology.MatchResult,
) {
	endpoints := m.collectManualEndpoints(node)
	if len(endpoints) == 0 {
		return
	}

	// Create External node
	externalNode := &topology.Node{
		ID:        "External/" + node.Namespace + "/" + node.Name + "/manual",
		Name:      "External",
		Kind:      "External",
		Namespace: node.Namespace,
		Group:     topology.GroupExternalManual,
		Summary: map[string]string{
			"endpoints": joinStrings(endpoints, ", "),
			"type":      "Manual",
			"source":    node.Name,
		},
		Object: map[string]any{},
	}

	result.Nodes = append(result.Nodes, externalNode)
	result.Edges = append(result.Edges, &topology.Edge{
		ID:       topology.MakeEdgeID(node.ID, externalNode.ID, topology.RelationRoutes),
		Source:   node.ID,
		Target:   externalNode.ID,
		Relation: topology.RelationRoutes,
		Style:    topology.EdgeDashed,
	})
}

// collectManualEndpoints finds endpoints without targetRef.
func (m *EndpointSliceMatcher) collectManualEndpoints(node *topology.Node) []string {
	epEndpoints, ok := node.Object["endpoints"].([]any)
	if !ok {
		return nil
	}

	var addresses []string
	for _, e := range epEndpoints {
		endpoint, ok := e.(map[string]any)
		if !ok {
			continue
		}

		// External = no targetRef (not backed by a Pod)
		if _, hasTargetRef := endpoint["targetRef"]; hasTargetRef {
			continue
		}

		addrs, ok := endpoint["addresses"].([]any)
		if !ok {
			continue
		}

		for _, a := range addrs {
			if addr, ok := a.(string); ok {
				addresses = append(addresses, addr)
			}
		}
	}

	return addresses
}

// joinStrings joins strings with separator.
func joinStrings(s []string, sep string) string {
	if len(s) == 0 {
		return ""
	}
	result := s[0]
	for i := 1; i < len(s); i++ {
		result += sep + s[i]
	}
	return result
}

// ensure EndpointSliceMatcher implements Matcher interface
var _ topology.Matcher = (*EndpointSliceMatcher)(nil)
