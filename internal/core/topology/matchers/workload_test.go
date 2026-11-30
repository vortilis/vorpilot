// Package matchers provides unit tests for WorkloadMatcher.
// Tests Service matching with Pod template labels.
package matchers

import (
	"context"
	"testing"

	"vortilis.com/vorpilot/internal/core/topology"
)

func TestWorkloadMatcher_ServiceMatchesPodTemplateLabels(t *testing.T) {
	matcher := NewWorkloadMatcher()

	// Create a Deployment with:
	// - metadata.labels: {"app": "wrong-label"}  (NOT what Service selects)
	// - spec.template.metadata.labels: {"app": "my-app"}  (what Service selects)
	deploymentNode := &topology.Node{
		ID:        "Deployment/default/my-deploy",
		Kind:      "Deployment",
		Name:      "my-deploy",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"metadata": map[string]any{
				"name":      "my-deploy",
				"namespace": "default",
				"labels": map[string]any{
					"app": "wrong-label", // Deployment's own labels
				},
			},
			"spec": map[string]any{
				"replicas": float64(1),
				"selector": map[string]any{
					"matchLabels": map[string]any{
						"app": "my-app",
					},
				},
				"template": map[string]any{
					"metadata": map[string]any{
						"labels": map[string]any{
							"app": "my-app", // Pod template labels - what Service selects
						},
					},
					"spec": map[string]any{
						"containers": []any{
							map[string]any{
								"name":  "main",
								"image": "nginx:latest",
							},
						},
					},
				},
			},
		},
	}

	// Create a Service that selects pods with app=my-app
	mockService := &topology.Node{
		ID:        "Service/default/my-svc",
		Kind:      "Service",
		Name:      "my-svc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"metadata": map[string]any{
				"name":      "my-svc",
				"namespace": "default",
			},
			"spec": map[string]any{
				"selector": map[string]any{
					"app": "my-app", // Matches Pod template labels
				},
				"type": "ClusterIP",
			},
		},
	}

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			results := make(map[string][]*topology.Node)
			for _, req := range requests {
				if req.Key == "services" {
					results["services"] = []*topology.Node{mockService}
				}
			}
			return results, nil
		},
	}

	opts := topology.BuildOptions{
		IncludeNetwork: true,
		CurrentDepth:   0,
		MaxConcurrent:  5,
	}

	result, err := matcher.Match(context.Background(), deploymentNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find the Service because Pod template labels match
	var foundService bool
	for _, n := range result.Nodes {
		if n.Kind == "Service" && n.Name == "my-svc" {
			foundService = true
			break
		}
	}

	if !foundService {
		t.Error("Service should match Deployment via Pod template labels (spec.template.metadata.labels)")
	}

	// Verify edge exists: Service → Deployment
	var foundEdge bool
	for _, e := range result.Edges {
		if e.Source == mockService.ID && e.Target == deploymentNode.ID && e.Relation == topology.RelationSelects {
			foundEdge = true
			break
		}
	}

	if !foundEdge {
		t.Error("should have edge Service → Deployment with RelationSelects")
	}
}

func TestWorkloadMatcher_PodUsesMetadataLabels(t *testing.T) {
	matcher := NewWorkloadMatcher()

	// Pod doesn't have spec.template, so should use metadata.labels
	podNode := &topology.Node{
		ID:        "Pod/default/my-pod",
		Kind:      "Pod",
		Name:      "my-pod",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"metadata": map[string]any{
				"name":      "my-pod",
				"namespace": "default",
				"labels": map[string]any{
					"app": "my-app",
				},
			},
			"spec": map[string]any{
				"containers": []any{
					map[string]any{
						"name":  "main",
						"image": "nginx:latest",
					},
				},
			},
		},
	}

	// Create a Service that selects pods with app=my-app
	mockService := &topology.Node{
		ID:        "Service/default/my-svc",
		Kind:      "Service",
		Name:      "my-svc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"spec": map[string]any{
				"selector": map[string]any{
					"app": "my-app",
				},
			},
		},
	}

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			results := make(map[string][]*topology.Node)
			for _, req := range requests {
				if req.Key == "services" {
					results["services"] = []*topology.Node{mockService}
				}
			}
			return results, nil
		},
	}

	opts := topology.BuildOptions{
		IncludeNetwork: true,
		CurrentDepth:   0,
		MaxConcurrent:  5,
	}

	result, err := matcher.Match(context.Background(), podNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find the Service because Pod metadata.labels match
	var foundService bool
	for _, n := range result.Nodes {
		if n.Kind == "Service" && n.Name == "my-svc" {
			foundService = true
			break
		}
	}

	if !foundService {
		t.Error("Service should match Pod via metadata.labels (fallback)")
	}
}

func TestWorkloadMatcher_PodBasedReverseMatch(t *testing.T) {
	matcher := NewWorkloadMatcher()

	// Deployment with template labels: {app: my-app}
	// Service selects on {app: my-app, istio.io/rev: default}
	// Pods have both labels because Istio webhook injects istio.io/rev
	deploymentNode := MakeDeployment("default", "my-deploy", 1,
		map[string]string{"app": "my-app"})

	svcWithInjectedLabel := MakeService("default", "my-svc",
		map[string]string{"app": "my-app", "istio.io/rev": "default"})

	podWithInjectedLabel := MakePod("default", "my-deploy-abc12",
		"ReplicaSet", "my-deploy-abc12",
		map[string]string{
			"app":               "my-app",
			"istio.io/rev":      "default",
			"pod-template-hash": "abc12",
		})

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context,
			requests []topology.ListRequest, maxConcurrent int,
		) (map[string][]*topology.Node, []topology.PartialError) {
			results := make(map[string][]*topology.Node)
			for _, req := range requests {
				if req.Key == "services" {
					results["services"] = []*topology.Node{svcWithInjectedLabel}
				}
			}
			return results, nil
		},
		ListResourcesFunc: func(ctx context.Context,
			resourceType, namespace, labelSelector string,
		) ([]*topology.Node, error) {
			if resourceType == "pods" {
				return []*topology.Node{podWithInjectedLabel}, nil
			}
			return nil, nil
		},
	}

	opts := topology.BuildOptions{
		IncludeNetwork: true,
		IncludeConfig:  true,
		MaxConcurrent:  5,
	}

	result, err := matcher.Match(context.Background(), deploymentNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Service should be matched via pod-based second pass
	var foundService bool
	for _, n := range result.Nodes {
		if n.Kind == "Service" && n.Name == "my-svc" {
			foundService = true
			break
		}
	}
	if !foundService {
		t.Error("Service with injected-label selector should match via pod-based reverse check")
	}

	// Verify the edge is correct
	var foundEdge bool
	for _, e := range result.Edges {
		if e.Source == svcWithInjectedLabel.ID && e.Target == deploymentNode.ID &&
			e.Relation == topology.RelationSelects {
			foundEdge = true
			break
		}
	}
	if !foundEdge {
		t.Error("should have edge Service -> Deployment with RelationSelects from second pass")
	}
}

func TestWorkloadMatcher_PodBasedReverseMatch_NoUnmatchedSkipsPodList(t *testing.T) {
	matcher := NewWorkloadMatcher()

	// Deployment and Service with matching template labels (no injection)
	deploymentNode := MakeDeployment("default", "my-deploy", 1,
		map[string]string{"app": "my-app"})

	svcMatching := MakeService("default", "my-svc",
		map[string]string{"app": "my-app"})

	podListCalled := false
	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context,
			requests []topology.ListRequest, maxConcurrent int,
		) (map[string][]*topology.Node, []topology.PartialError) {
			results := make(map[string][]*topology.Node)
			for _, req := range requests {
				if req.Key == "services" {
					results["services"] = []*topology.Node{svcMatching}
				}
			}
			return results, nil
		},
		ListResourcesFunc: func(ctx context.Context,
			resourceType, namespace, labelSelector string,
		) ([]*topology.Node, error) {
			if resourceType == "pods" {
				podListCalled = true
			}
			return nil, nil
		},
	}

	opts := topology.BuildOptions{
		IncludeNetwork: true,
		IncludeConfig:  true,
		MaxConcurrent:  5,
	}

	_, err := matcher.Match(context.Background(), deploymentNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if podListCalled {
		t.Error("pod LIST should NOT be called when all services matched via template labels")
	}
}

func TestWorkloadMatcher_PodBasedReverseMatch_PodKindSkipped(t *testing.T) {
	matcher := NewWorkloadMatcher()

	// Pod node -- second pass should not trigger for Pod kind
	podNode := MakePod("default", "my-pod", "ReplicaSet", "my-deploy-abc",
		map[string]string{"app": "my-app"})

	svcUnmatched := MakeService("default", "my-svc",
		map[string]string{"app": "my-app", "extra": "label"})

	podListCalled := false
	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context,
			requests []topology.ListRequest, maxConcurrent int,
		) (map[string][]*topology.Node, []topology.PartialError) {
			results := make(map[string][]*topology.Node)
			for _, req := range requests {
				if req.Key == "services" {
					results["services"] = []*topology.Node{svcUnmatched}
				}
			}
			return results, nil
		},
		ListResourcesFunc: func(ctx context.Context,
			resourceType, namespace, labelSelector string,
		) ([]*topology.Node, error) {
			if resourceType == "pods" {
				podListCalled = true
			}
			return nil, nil
		},
	}

	opts := topology.BuildOptions{
		IncludeNetwork: true,
		IncludeConfig:  true,
		MaxConcurrent:  5,
	}

	_, err := matcher.Match(context.Background(), podNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if podListCalled {
		t.Error("pod LIST should NOT be called for Pod kind nodes (they use metadata.labels directly)")
	}
}
