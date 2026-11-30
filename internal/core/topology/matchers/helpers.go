// Package matchers provides shared helper functions for topology matchers.
// Contains utility functions used by multiple matcher implementations
// to avoid code duplication (DRY principle).
package matchers

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"vortilis.com/vorpilot/internal/core/topology"
)

// selectorMapToString converts a label map to a Kubernetes label selector string.
// Example: {"app": "nginx", "env": "prod"} -> "app=nginx,env=prod"
// Package-level helper reusable by all matchers.
func selectorMapToString(selector map[string]string) string {
	if len(selector) == 0 {
		return ""
	}
	parts := make([]string, 0, len(selector))
	for k, v := range selector {
		parts = append(parts, k+"="+v)
	}
	// Sort for deterministic output (important for cache keys/testing)
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// summarizePods creates summary string from pods list.
// Example: "2 Running, 1 Pending"
func summarizePods(pods []*topology.Node) string {
	counts := make(map[string]int)
	for _, pod := range pods {
		status := getPodPhase(pod.Object)
		counts[status]++
	}

	summary := ""
	for status, count := range counts {
		if summary != "" {
			summary += ", "
		}
		summary += fmt.Sprintf("%d %s", count, status)
	}
	return summary
}

// getPodPhase extracts pod phase from status.
func getPodPhase(obj map[string]any) string {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return "Unknown"
	}
	phase, ok := status["phase"].(string)
	if !ok {
		return "Unknown"
	}
	return phase
}

// climbOwnerChain climbs up ownerReferences to find top-level controller.
// Follows the first ownerReference at each level until no more owners are found.
// Handles cycles via visited set.
func climbOwnerChain(
	ctx context.Context,
	crawler topology.Crawler,
	node *topology.Node,
	opts topology.BuildOptions,
) *topology.Node {
	current := node
	visited := make(map[string]bool)

	for !visited[current.ID] {
		visited[current.ID] = true

		ownerRefs := crawler.ParseOwnerReferences(current.Object)
		if len(ownerRefs) == 0 {
			break
		}

		// Get first owner
		ref := ownerRefs[0]
		owner, err := crawler.GetResource(ctx,
			crawler.KindToResourceType(ref.Kind),
			current.Namespace,
			ref.Name,
		)
		if err != nil {
			break
		}
		current = owner
	}

	return current
}

// matchReverseSpecReference finds root-level resources whose spec field names
// the current node. Cluster-scoped dependencies use this pattern to avoid
// expanding sibling resources when traversed below the graph root.
func matchReverseSpecReference(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
	resourceType string,
	specField string,
	relation topology.RelationType,
) *topology.MatchResult {
	result := &topology.MatchResult{
		Nodes:  make([]*topology.Node, 0),
		Edges:  make([]*topology.Edge, 0),
		Errors: make([]topology.PartialError, 0),
	}
	if opts.CurrentDepth > 0 {
		return result
	}

	resources, err := crawler.ListResources(ctx, resourceType, "", "")
	if err != nil {
		result.Errors = append(result.Errors, topology.PartialError{
			ResourceID: node.ID,
			Message:    err.Error(),
			Code:       topology.ErrorAPIError,
		})
		return result
	}

	for _, resource := range resources {
		if nestedString(resource.Object, "spec", specField) != node.Name {
			continue
		}
		result.Nodes = append(result.Nodes, resource)
		result.Edges = append(result.Edges, &topology.Edge{
			ID:       topology.MakeEdgeID(resource.ID, node.ID, relation),
			Source:   resource.ID,
			Target:   node.ID,
			Relation: relation,
			Style:    topology.StyleForRelation(relation),
		})
	}

	return result
}
