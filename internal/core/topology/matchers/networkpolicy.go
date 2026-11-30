// Package matchers provides resource relationship discovery implementations.
// This file implements NetworkPolicyMatcher for NetworkPolicy resources.
// Discovers target pods via selector and collapses to owning controllers.
package matchers

import (
	"context"
	"fmt"

	"vortilis.com/vorpilot/internal/core/topology"
)

// NetworkPolicyMatcher discovers relations for NetworkPolicy resources.
type NetworkPolicyMatcher struct{}

// NewNetworkPolicyMatcher creates a new NetworkPolicyMatcher.
func NewNetworkPolicyMatcher() *NetworkPolicyMatcher {
	return &NetworkPolicyMatcher{}
}

// Kinds returns the resource kinds this matcher handles.
func (m *NetworkPolicyMatcher) Kinds() []string {
	return []string{"NetworkPolicy"}
}

// Match finds related resources for a NetworkPolicy node.
// Relations:
// - Down: Target pods from podSelector (collapsed)
// - Down (transitive): Controller from pods
func (m *NetworkPolicyMatcher) Match(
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

	// Get podSelector
	selector := m.parsePodSelector(spec)
	if len(selector) == 0 {
		// Empty selector matches all pods in namespace
		return result, nil
	}

	// List pods matching selector
	pods, err := crawler.ListResources(ctx, "pods", node.Namespace, selectorMapToString(selector))
	if err != nil {
		result.Errors = append(result.Errors, topology.PartialError{
			ResourceID: node.ID,
			Message:    err.Error(),
			Code:       topology.ErrorAPIError,
		})
		return result, nil
	}

	if len(pods) == 0 {
		return result, nil
	}

	// Add pods summary to node
	node.Summary["pods"] = summarizePods(pods)

	// Find unique controllers from pod ownerReferences
	ownerSet := make(map[string]topology.ResourceRef)
	for _, pod := range pods {
		ownerRefs := crawler.ParseOwnerReferences(pod.Object)
		for _, ref := range ownerRefs {
			key := fmt.Sprintf("%s/%s/%s", ref.Kind, pod.Namespace, ref.Name)
			if _, exists := ownerSet[key]; !exists {
				ownerSet[key] = topology.ResourceRef{
					ResourceType: crawler.KindToResourceType(ref.Kind),
					Namespace:    pod.Namespace,
					Name:         ref.Name,
				}
			}
		}
	}

	// Fetch controllers in parallel
	if len(ownerSet) > 0 {
		requests := make([]topology.ResourceRef, 0, len(ownerSet))
		for _, ref := range ownerSet {
			requests = append(requests, ref)
		}

		controllers, errors := crawler.GetResourcesBatch(ctx, requests, opts.MaxConcurrent)
		result.Errors = append(result.Errors, errors...)

		// Climb up to find top-level controllers
		for _, ctrl := range controllers {
			topCtrl := climbOwnerChain(ctx, crawler, ctrl, opts)
			result.Nodes = append(result.Nodes, topCtrl)
			result.Edges = append(result.Edges, &topology.Edge{
				ID:       topology.MakeEdgeID(node.ID, topCtrl.ID, topology.RelationIsolates),
				Source:   node.ID,
				Target:   topCtrl.ID,
				Relation: topology.RelationIsolates,
				Style:    topology.StyleForRelation(topology.RelationIsolates),
			})
		}
	}

	return result, nil
}

// getSpec returns the spec from object.
func (m *NetworkPolicyMatcher) getSpec(obj map[string]any) map[string]any {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return nil
	}
	return spec
}

// parsePodSelector extracts podSelector from NetworkPolicy spec.
func (m *NetworkPolicyMatcher) parsePodSelector(spec map[string]any) map[string]string {
	podSelector, ok := spec["podSelector"].(map[string]any)
	if !ok {
		return nil
	}

	matchLabels, ok := podSelector["matchLabels"].(map[string]any)
	if !ok {
		return nil
	}

	result := make(map[string]string)
	for k, v := range matchLabels {
		if strVal, ok := v.(string); ok {
			result[k] = strVal
		}
	}
	return result
}

// ensure NetworkPolicyMatcher implements Matcher interface
var _ topology.Matcher = (*NetworkPolicyMatcher)(nil)
