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

	// List pods matching selector; an empty one is of the whole namespace
	selector, err := labelSelector(spec["podSelector"])
	if err != nil {
		result.Errors = append(result.Errors, topology.PartialError{
			ResourceID: node.ID,
			Message:    fmt.Sprintf("the policy's podSelector: %v", err),
			Code:       topology.ErrorAPIError,
		})
		return result, nil
	}
	pods, err := crawler.ListResources(ctx, "pods", node.Namespace, selector)
	if err != nil {
		result.Errors = append(result.Errors, topology.NotListed("pods", node.Namespace, err))
		return result, nil
	}
	if len(pods) == 0 {
		return result, nil
	}

	// Add pods summary to node
	node.Summary["pods"] = summarizePods(pods)

	controllers, errors := topology.TopOwners(ctx, crawler, pods, opts.MaxConcurrent)
	result.Errors = append(result.Errors, errors...)
	for _, controller := range controllers {
		appendRelatedNode(result, controller, node.ID, controller.ID, topology.RelationIsolates)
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

// ensure NetworkPolicyMatcher implements Matcher interface
var _ topology.Matcher = (*NetworkPolicyMatcher)(nil)
