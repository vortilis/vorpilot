// Package matchers provides shared helper functions for topology matchers.
// Contains utility functions used by multiple matcher implementations
// to avoid code duplication (DRY principle).
package matchers

import (
	"context"
	"fmt"
	"sort"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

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

// labelSelector is a matchLabels/matchExpressions selector as a list takes it;
// "" when it is empty or absent.
func labelSelector(value any) (string, error) {
	object, _ := value.(map[string]any)
	parsed := &metav1.LabelSelector{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object, parsed); err != nil {
		return "", err
	}
	selector, err := metav1.LabelSelectorAsSelector(parsed)
	if err != nil {
		return "", err
	}
	return selector.String(), nil
}

// summarizePods creates summary string from pods list.
// Example: "2 Running, 1 Pending"
func summarizePods(pods []*topology.Node) string {
	counts := make(map[string]int)
	for _, pod := range pods {
		status := getPodPhase(pod.Object)
		counts[status]++
	}

	parts := make([]string, 0, len(counts))
	for status, count := range counts {
		parts = append(parts, fmt.Sprintf("%d %s", count, status))
	}
	sort.Sort(sort.Reverse(sort.StringSlice(parts)))
	return strings.Join(parts, ", ")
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
		result.Errors = append(result.Errors, topology.NotListed(resourceType, "", err))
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
