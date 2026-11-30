// Package matchers provides resource relationship discovery implementations.
// This file implements ScalingMatcher for HPA and PDB resources.
// Discovers target workloads via scaleTargetRef (HPA) or selector (PDB).
package matchers

import (
	"context"
	"strings"

	"vortilis.com/vorpilot/internal/core/objnum"
	"vortilis.com/vorpilot/internal/core/topology"
)

// ScalingMatcher discovers relations for scaling resources.
// Handles: HorizontalPodAutoscaler, PodDisruptionBudget
type ScalingMatcher struct{}

// NewScalingMatcher creates a new ScalingMatcher.
func NewScalingMatcher() *ScalingMatcher {
	return &ScalingMatcher{}
}

// Kinds returns the resource kinds this matcher handles.
func (m *ScalingMatcher) Kinds() []string {
	return []string{"HorizontalPodAutoscaler", "PodDisruptionBudget"}
}

// Match finds related resources for a scaling node.
func (m *ScalingMatcher) Match(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
) (*topology.MatchResult, error) {
	switch node.Kind {
	case "HorizontalPodAutoscaler":
		return m.matchHPA(ctx, node, crawler, opts)
	case "PodDisruptionBudget":
		return m.matchPDB(ctx, node, crawler, opts)
	default:
		return &topology.MatchResult{}, nil
	}
}

// matchHPA finds relations for HorizontalPodAutoscaler.
// Relations:
// - Down: Target workload from scaleTargetRef
func (m *ScalingMatcher) matchHPA(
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

	// Parse scaleTargetRef
	scaleTargetRef, ok := spec["scaleTargetRef"].(map[string]any)
	if !ok {
		return result, nil
	}

	kind, _ := scaleTargetRef["kind"].(string)
	name, _ := scaleTargetRef["name"].(string)
	if kind == "" || name == "" {
		return result, nil
	}

	// Get target workload
	resourceType := crawler.KindToResourceType(kind)
	target, err := crawler.GetResource(ctx, resourceType, node.Namespace, name)
	if err != nil {
		result.Errors = append(result.Errors, topology.PartialError{
			ResourceID: topology.MakeNodeID(kind, node.Namespace, name),
			Message:    err.Error(),
			Code:       topology.ErrorNotFound,
		})
		return result, nil
	}

	result.Nodes = append(result.Nodes, target)
	result.Edges = append(result.Edges, &topology.Edge{
		ID:       topology.MakeEdgeID(node.ID, target.ID, topology.RelationScales),
		Source:   node.ID,
		Target:   target.ID,
		Relation: topology.RelationScales,
		Style:    topology.StyleForRelation(topology.RelationScales),
	})

	// Add HPA summary
	m.addHPASummary(node, spec)

	return result, nil
}

// matchPDB finds relations for PodDisruptionBudget.
// Relations:
// - Down: Target workloads from selector
func (m *ScalingMatcher) matchPDB(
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

	// Parse selector
	selector := m.parseSelector(spec)
	if len(selector) == 0 {
		return result, nil
	}

	// List workloads in parallel and filter by selector
	listRequests := []topology.ListRequest{
		{Key: "deployments", ResourceType: "deployments", Namespace: node.Namespace},
		{Key: "statefulsets", ResourceType: "statefulsets", Namespace: node.Namespace},
		{Key: "daemonsets", ResourceType: "daemonsets", Namespace: node.Namespace},
	}

	results, errors := crawler.ListResourcesMultiple(ctx, listRequests, opts.MaxConcurrent)
	result.Errors = append(result.Errors, errors...)

	// Filter workloads by selector
	for _, workloads := range results {
		for _, workload := range workloads {
			workloadLabels := crawler.ParseLabels(workload.Object)
			// Check if workload labels match PDB selector (simplified check)
			if m.matchesSelector(workloadLabels, selector) {
				result.Nodes = append(result.Nodes, workload)
				result.Edges = append(result.Edges, &topology.Edge{
					ID:       topology.MakeEdgeID(node.ID, workload.ID, topology.RelationProtects),
					Source:   node.ID,
					Target:   workload.ID,
					Relation: topology.RelationProtects,
					Style:    topology.StyleForRelation(topology.RelationProtects),
				})
			}
		}
	}

	// Add PDB summary
	m.addPDBSummary(node, spec)

	return result, nil
}

// getSpec returns the spec from object.
func (m *ScalingMatcher) getSpec(obj map[string]any) map[string]any {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return nil
	}
	return spec
}

// parseSelector extracts selector from PDB spec.
func (m *ScalingMatcher) parseSelector(spec map[string]any) map[string]string {
	selector, ok := spec["selector"].(map[string]any)
	if !ok {
		return nil
	}

	matchLabels, ok := selector["matchLabels"].(map[string]any)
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

// matchesSelector checks if labels match selector.
// This is a simplified check - PDB selector may use matchExpressions too.
func (m *ScalingMatcher) matchesSelector(labels, selector map[string]string) bool {
	if len(selector) == 0 {
		return false
	}

	for key, val := range selector {
		if labels[key] != val {
			return false
		}
	}
	return true
}

// addHPASummary adds summary info to HPA node.
func (m *ScalingMatcher) addHPASummary(node *topology.Node, spec map[string]any) {
	// Min/Max replicas
	// Numbers are int64 from the informer, float64 from JSON.
	if minReplicas, ok := objnum.Text(spec["minReplicas"]); ok {
		node.Summary["minReplicas"] = minReplicas
	}
	if maxReplicas, ok := objnum.Text(spec["maxReplicas"]); ok {
		node.Summary["maxReplicas"] = maxReplicas
	}

	// Current replicas from status
	if status, ok := node.Object["status"].(map[string]any); ok {
		if currentReplicas, ok := objnum.Text(status["currentReplicas"]); ok {
			node.Summary["currentReplicas"] = currentReplicas
		}
	}

	// Metrics summary
	metrics, ok := spec["metrics"].([]any)
	if ok && len(metrics) > 0 {
		var metricTypes []string
		for _, m := range metrics {
			metric, ok := m.(map[string]any)
			if !ok {
				continue
			}
			if metricType, ok := metric["type"].(string); ok {
				metricTypes = append(metricTypes, metricType)
			}
		}
		if len(metricTypes) > 0 {
			node.Summary["metrics"] = strings.Join(metricTypes, ", ")
		}
	}
}

// addPDBSummary adds summary info to PDB node.
func (m *ScalingMatcher) addPDBSummary(node *topology.Node, spec map[string]any) {
	// minAvailable or maxUnavailable
	// An IntOrString: a number (int64 from the informer, float64 from JSON)
	// or a percentage.
	intOrString := func(v any) (string, bool) {
		if s, ok := v.(string); ok {
			return s, true
		}
		return objnum.Text(v)
	}
	if minAvailable, ok := intOrString(spec["minAvailable"]); ok {
		node.Summary["minAvailable"] = minAvailable
	}
	if maxUnavailable, ok := intOrString(spec["maxUnavailable"]); ok {
		node.Summary["maxUnavailable"] = maxUnavailable
	}

	// Status
	if status, ok := node.Object["status"].(map[string]any); ok {
		if disruptionsAllowed, ok := objnum.Text(status["disruptionsAllowed"]); ok {
			node.Summary["disruptionsAllowed"] = disruptionsAllowed
		}
	}
}

// ensure ScalingMatcher implements Matcher interface
var _ topology.Matcher = (*ScalingMatcher)(nil)
