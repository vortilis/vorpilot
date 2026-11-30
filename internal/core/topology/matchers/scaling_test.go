package matchers

import (
	"context"
	"fmt"
	"testing"

	"vortilis.com/vorpilot/internal/core/topology"
)

func TestScalingMatcher_Kinds(t *testing.T) {
	m := NewScalingMatcher()
	kinds := m.Kinds()

	expected := []string{"HorizontalPodAutoscaler", "PodDisruptionBudget"}
	if len(kinds) != len(expected) {
		t.Errorf("expected %d kinds, got %d", len(expected), len(kinds))
	}

	for i, k := range expected {
		if kinds[i] != k {
			t.Errorf("expected kind[%d] = %q, got %q", i, k, kinds[i])
		}
	}
}

func TestScalingMatcher_HPA_HappyPath(t *testing.T) {
	m := NewScalingMatcher()
	ctx := context.Background()

	// Create HPA targeting a Deployment
	hpaNode := MakeHPA("default", "my-hpa", "Deployment", "my-deployment")

	// Create mock deployment
	deploymentNode := MakeDeployment("default", "my-deployment", 3, map[string]string{"app": "test"})

	crawler := &MockCrawler{
		GetResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*topology.Node, error) {
			if resourceType == "deployments" && namespace == "default" && name == "my-deployment" {
				return deploymentNode, nil
			}
			return nil, nil
		},
	}

	result, err := m.Match(ctx, hpaNode, crawler, DefaultBuildOptions())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find the deployment
	if len(result.Nodes) != 1 {
		t.Errorf("expected 1 node, got %d", len(result.Nodes))
	}
	if len(result.Edges) != 1 {
		t.Errorf("expected 1 edge, got %d", len(result.Edges))
	}

	// Check edge relation
	if len(result.Edges) > 0 {
		edge := result.Edges[0]
		if edge.Relation != topology.RelationScales {
			t.Errorf("expected RelationScales, got %v", edge.Relation)
		}
		if edge.Source != hpaNode.ID {
			t.Errorf("expected source %q, got %q", hpaNode.ID, edge.Source)
		}
		if edge.Target != deploymentNode.ID {
			t.Errorf("expected target %q, got %q", deploymentNode.ID, edge.Target)
		}
	}

	// No errors expected
	if len(result.Errors) != 0 {
		t.Errorf("expected 0 errors, got %d", len(result.Errors))
	}
}

func TestScalingMatcher_HPA_TargetNotFound(t *testing.T) {
	m := NewScalingMatcher()
	ctx := context.Background()

	hpaNode := MakeHPA("default", "my-hpa", "Deployment", "missing-deployment")

	crawler := &MockCrawler{
		GetResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*topology.Node, error) {
			return nil, fmt.Errorf("not found: %s/%s/%s", resourceType, namespace, name)
		},
	}

	result, err := m.Match(ctx, hpaNode, crawler, DefaultBuildOptions())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have no nodes but have a partial error
	if len(result.Nodes) != 0 {
		t.Errorf("expected 0 nodes, got %d", len(result.Nodes))
	}
	if len(result.Errors) != 1 {
		t.Errorf("expected 1 error, got %d", len(result.Errors))
	}
}

func TestScalingMatcher_HPA_NoScaleTargetRef(t *testing.T) {
	m := NewScalingMatcher()
	ctx := context.Background()

	// HPA without scaleTargetRef
	hpaNode := MakeNode("HorizontalPodAutoscaler", "default", "my-hpa")
	hpaNode.Object = map[string]any{
		"metadata": map[string]any{
			"name":      "my-hpa",
			"namespace": "default",
		},
		"spec": map[string]any{
			// No scaleTargetRef
			"minReplicas": float64(1),
			"maxReplicas": float64(10),
		},
	}

	crawler := &MockCrawler{}

	result, err := m.Match(ctx, hpaNode, crawler, DefaultBuildOptions())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should return empty result
	if len(result.Nodes) != 0 {
		t.Errorf("expected 0 nodes, got %d", len(result.Nodes))
	}
	if len(result.Edges) != 0 {
		t.Errorf("expected 0 edges, got %d", len(result.Edges))
	}
}

func TestScalingMatcher_PDB_HappyPath(t *testing.T) {
	m := NewScalingMatcher()
	ctx := context.Background()

	// Create PDB with selector
	pdbNode := MakeNode("PodDisruptionBudget", "default", "my-pdb")
	pdbNode.Object = map[string]any{
		"metadata": map[string]any{
			"name":      "my-pdb",
			"namespace": "default",
		},
		"spec": map[string]any{
			"selector": map[string]any{
				"matchLabels": map[string]any{
					"app": "test",
				},
			},
			"minAvailable": float64(1),
		},
	}

	// Create matching deployment
	deploymentNode := MakeDeployment("default", "my-deployment", 3, map[string]string{"app": "test"})

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			result := make(map[string][]*topology.Node)
			for _, req := range requests {
				if req.Key == "deployments" {
					result["deployments"] = []*topology.Node{deploymentNode}
				}
			}
			return result, nil
		},
		ParseLabelsFunc: func(obj map[string]any) map[string]string {
			// Return labels that match the PDB selector
			return map[string]string{"app": "test"}
		},
	}

	result, err := m.Match(ctx, pdbNode, crawler, DefaultBuildOptions())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find the deployment
	if len(result.Nodes) != 1 {
		t.Errorf("expected 1 node, got %d", len(result.Nodes))
	}
	if len(result.Edges) != 1 {
		t.Errorf("expected 1 edge, got %d", len(result.Edges))
	}

	// Check edge relation
	if len(result.Edges) > 0 {
		edge := result.Edges[0]
		if edge.Relation != topology.RelationProtects {
			t.Errorf("expected RelationProtects, got %v", edge.Relation)
		}
	}
}

func TestScalingMatcher_PDB_NoMatchingWorkloads(t *testing.T) {
	m := NewScalingMatcher()
	ctx := context.Background()

	pdbNode := MakeNode("PodDisruptionBudget", "default", "my-pdb")
	pdbNode.Object = map[string]any{
		"metadata": map[string]any{
			"name":      "my-pdb",
			"namespace": "default",
		},
		"spec": map[string]any{
			"selector": map[string]any{
				"matchLabels": map[string]any{
					"app": "nonexistent",
				},
			},
		},
	}

	// Deployment with different labels
	deploymentNode := MakeDeployment("default", "my-deployment", 3, map[string]string{"app": "other"})

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			result := make(map[string][]*topology.Node)
			result["deployments"] = []*topology.Node{deploymentNode}
			return result, nil
		},
		ParseLabelsFunc: func(obj map[string]any) map[string]string {
			return map[string]string{"app": "other"}
		},
	}

	result, err := m.Match(ctx, pdbNode, crawler, DefaultBuildOptions())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have no nodes (no match)
	if len(result.Nodes) != 0 {
		t.Errorf("expected 0 nodes, got %d", len(result.Nodes))
	}
}

func TestScalingMatcher_UnknownKind(t *testing.T) {
	m := NewScalingMatcher()
	ctx := context.Background()

	unknownNode := MakeNode("UnknownResource", "default", "test")
	crawler := &MockCrawler{}

	result, err := m.Match(ctx, unknownNode, crawler, DefaultBuildOptions())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should return empty result for unknown kind
	if len(result.Nodes) != 0 {
		t.Errorf("expected 0 nodes, got %d", len(result.Nodes))
	}
}

func TestScalingMatcher_HPA_Summary(t *testing.T) {
	m := NewScalingMatcher()
	ctx := context.Background()

	// Create HPA with metrics
	hpaNode := MakeNode("HorizontalPodAutoscaler", "default", "my-hpa")
	hpaNode.Object = map[string]any{
		"metadata": map[string]any{
			"name":      "my-hpa",
			"namespace": "default",
		},
		"spec": map[string]any{
			"scaleTargetRef": map[string]any{
				"apiVersion": "apps/v1",
				"kind":       "Deployment",
				"name":       "my-deployment",
			},
			"minReplicas": float64(2),
			"maxReplicas": float64(10),
			"metrics": []any{
				map[string]any{
					"type": "Resource",
				},
			},
		},
		"status": map[string]any{
			"currentReplicas": float64(5),
		},
	}

	deploymentNode := MakeDeployment("default", "my-deployment", 3, nil)

	crawler := &MockCrawler{
		GetResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*topology.Node, error) {
			return deploymentNode, nil
		},
	}

	_, err := m.Match(ctx, hpaNode, crawler, DefaultBuildOptions())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Check that summary was added
	if hpaNode.Summary["minReplicas"] != "2" {
		t.Errorf("expected minReplicas=2, got %q", hpaNode.Summary["minReplicas"])
	}
	if hpaNode.Summary["maxReplicas"] != "10" {
		t.Errorf("expected maxReplicas=10, got %q", hpaNode.Summary["maxReplicas"])
	}
	if hpaNode.Summary["currentReplicas"] != "5" {
		t.Errorf("expected currentReplicas=5, got %q", hpaNode.Summary["currentReplicas"])
	}
	if hpaNode.Summary["metrics"] != "Resource" {
		t.Errorf("expected metrics=Resource, got %q", hpaNode.Summary["metrics"])
	}
}

// Topology nodes take the informer's object, whose integers are
// int64; the summaries were silently missing for them.
func TestScalingSummaries_ReadInformerInt64(t *testing.T) {
	m := &ScalingMatcher{}
	hpa := MakeNode("HorizontalPodAutoscaler", "default", "hpa")
	hpa.Object = map[string]any{"status": map[string]any{"currentReplicas": int64(5)}}
	m.addHPASummary(hpa, map[string]any{"minReplicas": int64(2), "maxReplicas": int64(10)})
	for key, want := range map[string]string{"minReplicas": "2", "maxReplicas": "10", "currentReplicas": "5"} {
		if got := hpa.Summary[key]; got != want {
			t.Errorf("HPA %s = %q, want %q", key, got, want)
		}
	}

	pdb := MakeNode("PodDisruptionBudget", "default", "pdb")
	pdb.Object = map[string]any{"status": map[string]any{"disruptionsAllowed": int64(1)}}
	m.addPDBSummary(pdb, map[string]any{"minAvailable": int64(2), "maxUnavailable": "50%"})
	for key, want := range map[string]string{"minAvailable": "2", "maxUnavailable": "50%", "disruptionsAllowed": "1"} {
		if got := pdb.Summary[key]; got != want {
			t.Errorf("PDB %s = %q, want %q", key, got, want)
		}
	}
}
