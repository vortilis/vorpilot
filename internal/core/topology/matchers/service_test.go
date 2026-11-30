// Package matchers provides unit tests for ServiceMatcher.
// Tests depth check, EndpointSlice support, and External node creation.
package matchers

import (
	"context"
	"strings"
	"testing"

	"vortilis.com/vorpilot/internal/core/topology"
)

func TestServiceMatcher_IngressReverse_OnlyForRoot(t *testing.T) {
	tests := []struct {
		name         string
		currentDepth int
		wantIngress  bool
	}{
		{"depth=0 should list ingresses", 0, true},
		{"depth=1 should skip ingresses", 1, false},
		{"depth=2 should skip ingresses", 2, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			matcher := NewServiceMatcher()
			ingressListCalled := false

			crawler := &MockCrawler{
				ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
					for _, req := range requests {
						if req.Key == "ingresses" {
							ingressListCalled = true
						}
					}
					return map[string][]*topology.Node{}, nil
				},
			}

			node := &topology.Node{
				ID:        "Service/default/my-svc",
				Kind:      "Service",
				Name:      "my-svc",
				Namespace: "default",
				Summary:   make(map[string]string),
				Object: map[string]any{
					"spec": map[string]any{
						"selector": map[string]any{"app": "test"},
					},
				},
			}

			opts := topology.BuildOptions{
				CurrentDepth:   tt.currentDepth,
				IncludeNetwork: true,
			}

			_, err := matcher.Match(context.Background(), node, crawler, opts)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if ingressListCalled != tt.wantIngress {
				t.Errorf("ingress list called = %v, want %v", ingressListCalled, tt.wantIngress)
			}
		})
	}
}

func TestServiceMatcher_IncludesEndpointSlice(t *testing.T) {
	matcher := NewServiceMatcher()

	// Mock EndpointSlice response
	mockEPS := &topology.Node{
		ID:        "EndpointSlice/default/my-svc-abc12",
		Kind:      "EndpointSlice",
		Name:      "my-svc-abc12",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"endpoints": []any{
				map[string]any{
					"addresses": []any{"10.0.0.1", "10.0.0.2"},
					"targetRef": map[string]any{
						"kind": "Pod",
						"name": "my-pod-1",
					},
				},
			},
		},
	}

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			results := make(map[string][]*topology.Node)
			for _, req := range requests {
				if req.Key == "endpointslices" {
					results["endpointslices"] = []*topology.Node{mockEPS}
				}
			}
			return results, nil
		},
	}

	node := &topology.Node{
		ID:        "Service/default/my-svc",
		Kind:      "Service",
		Name:      "my-svc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"spec": map[string]any{},
		},
	}

	opts := topology.BuildOptions{
		IncludeNetwork: true,
		CurrentDepth:   0,
	}

	result, err := matcher.Match(context.Background(), node, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Verify EndpointSlice is in result
	var foundEPS bool
	for _, n := range result.Nodes {
		if n.Kind == "EndpointSlice" {
			foundEPS = true
			if n.Name != "my-svc-abc12" {
				t.Errorf("expected name my-svc-abc12, got %s", n.Name)
			}
		}
	}
	if !foundEPS {
		t.Error("EndpointSlice should be in result nodes")
	}

	// Verify edge Service → EndpointSlice
	var foundEdge bool
	for _, e := range result.Edges {
		if e.Target == mockEPS.ID && e.Relation == topology.RelationSelects {
			foundEdge = true
		}
	}
	if !foundEdge {
		t.Error("should have edge Service → EndpointSlice")
	}
}

func TestServiceMatcher_LoadBalancer_CreatesExternalNode(t *testing.T) {
	matcher := NewServiceMatcher()

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			return map[string][]*topology.Node{}, nil
		},
	}

	node := &topology.Node{
		ID:        "Service/default/my-lb-svc",
		Kind:      "Service",
		Name:      "my-lb-svc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"spec": map[string]any{
				"type": "LoadBalancer",
			},
			"status": map[string]any{
				"loadBalancer": map[string]any{
					"ingress": []any{
						map[string]any{"ip": "34.120.10.5"},
						map[string]any{"hostname": "abc.elb.amazonaws.com"},
					},
				},
			},
		},
	}

	opts := topology.BuildOptions{
		IncludeNetwork: true,
		CurrentDepth:   0,
	}

	result, err := matcher.Match(context.Background(), node, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Find External node
	var externalNode *topology.Node
	for _, n := range result.Nodes {
		if n.Kind == "External" {
			externalNode = n
			break
		}
	}

	if externalNode == nil {
		t.Fatal("should have External node")
	}
	if externalNode.Group != topology.GroupExternal {
		t.Errorf("expected GroupExternal, got %v", externalNode.Group)
	}
	if !strings.Contains(externalNode.Summary["endpoints"], "34.120.10.5") {
		t.Errorf("endpoints should contain 34.120.10.5, got %s", externalNode.Summary["endpoints"])
	}
	if !strings.Contains(externalNode.Summary["endpoints"], "abc.elb.amazonaws.com") {
		t.Errorf("endpoints should contain abc.elb.amazonaws.com, got %s", externalNode.Summary["endpoints"])
	}
	if externalNode.Summary["type"] != "LoadBalancer" {
		t.Errorf("expected type=LoadBalancer, got %s", externalNode.Summary["type"])
	}
}

func TestServiceMatcher_ManualEndpoints_CreatesExternalNode(t *testing.T) {
	matcher := NewServiceMatcher()

	// Mock EndpointSlice with manual endpoint (no targetRef)
	mockEPS := &topology.Node{
		ID:        "EndpointSlice/default/external-svc-abc",
		Kind:      "EndpointSlice",
		Name:      "external-svc-abc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"endpoints": []any{
				map[string]any{
					"addresses": []any{"192.168.1.100", "192.168.1.101"},
					// No targetRef = manual/external endpoint
				},
			},
		},
	}

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			return map[string][]*topology.Node{
				"endpointslices": {mockEPS},
			}, nil
		},
	}

	node := &topology.Node{
		ID:        "Service/default/external-svc",
		Kind:      "Service",
		Name:      "external-svc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"spec": map[string]any{
				"type": "ClusterIP",
			},
		},
	}

	opts := topology.BuildOptions{
		IncludeNetwork: true,
		CurrentDepth:   0,
	}

	result, err := matcher.Match(context.Background(), node, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Find External node with GroupExternalManual
	var externalNode *topology.Node
	for _, n := range result.Nodes {
		if n.Kind == "External" && n.Group == topology.GroupExternalManual {
			externalNode = n
			break
		}
	}

	if externalNode == nil {
		t.Fatal("should have External manual node")
	}
	if !strings.Contains(externalNode.Summary["endpoints"], "192.168.1.100") {
		t.Errorf("endpoints should contain 192.168.1.100, got %s", externalNode.Summary["endpoints"])
	}
	if externalNode.Summary["type"] != "Manual" {
		t.Errorf("expected type=Manual, got %s", externalNode.Summary["type"])
	}
	if externalNode.Summary["source"] != "external-svc-abc" {
		t.Errorf("expected source=external-svc-abc, got %s", externalNode.Summary["source"])
	}

	// Verify edge is from EndpointSlice (not Service)
	var foundEdge bool
	for _, e := range result.Edges {
		if e.Source == mockEPS.ID && e.Target == externalNode.ID && e.Relation == topology.RelationRoutes {
			foundEdge = true
		}
	}
	if !foundEdge {
		t.Error("should have edge EndpointSlice → External")
	}
}

func TestServiceMatcher_HeadlessExternal_CreatesExternalNode(t *testing.T) {
	matcher := NewServiceMatcher()

	mockEPS := &topology.Node{
		ID:        "EndpointSlice/default/headless-svc-abc",
		Kind:      "EndpointSlice",
		Name:      "headless-svc-abc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"endpoints": []any{
				map[string]any{
					"addresses": []any{"10.0.0.50"},
					// No targetRef = external
				},
			},
		},
	}

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			return map[string][]*topology.Node{
				"endpointslices": {mockEPS},
			}, nil
		},
	}

	node := &topology.Node{
		ID:        "Service/default/headless-svc",
		Kind:      "Service",
		Name:      "headless-svc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"spec": map[string]any{
				"type":      "ClusterIP",
				"clusterIP": "None", // Headless
			},
		},
	}

	opts := topology.BuildOptions{
		IncludeNetwork: true,
		CurrentDepth:   0,
	}

	result, err := matcher.Match(context.Background(), node, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var externalNode *topology.Node
	for _, n := range result.Nodes {
		if n.Kind == "External" {
			externalNode = n
			break
		}
	}

	if externalNode == nil {
		t.Fatal("should have External node for headless")
	}
	if externalNode.Group != topology.GroupExternalManual {
		t.Errorf("expected GroupExternalManual, got %v", externalNode.Group)
	}
	if externalNode.Summary["type"] != "Headless" {
		t.Errorf("expected type=Headless, got %s", externalNode.Summary["type"])
	}

	// Verify edge is from EndpointSlice (not Service)
	var foundEdge bool
	for _, e := range result.Edges {
		if e.Source == mockEPS.ID && e.Target == externalNode.ID && e.Relation == topology.RelationRoutes {
			foundEdge = true
		}
	}
	if !foundEdge {
		t.Error("should have edge EndpointSlice → External")
	}
}

func TestServiceMatcher_ExternalName_NoExternalNode(t *testing.T) {
	matcher := NewServiceMatcher()

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			return map[string][]*topology.Node{}, nil
		},
	}

	node := &topology.Node{
		ID:        "Service/default/external-name-svc",
		Kind:      "Service",
		Name:      "external-name-svc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"spec": map[string]any{
				"type":         "ExternalName",
				"externalName": "example.com",
			},
		},
	}

	opts := topology.BuildOptions{
		IncludeNetwork: true,
		CurrentDepth:   0,
	}

	result, err := matcher.Match(context.Background(), node, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should NOT have External node (ExternalName goes to summary only)
	for _, n := range result.Nodes {
		if n.Kind == "External" {
			t.Error("ExternalName service should not create External node")
		}
	}

	// Verify externalName is in summary
	if node.Summary["externalName"] != "example.com" {
		t.Errorf("expected externalName=example.com in summary, got %s", node.Summary["externalName"])
	}
}

func TestServiceMatcher_FindsWorkloadWithoutPods(t *testing.T) {
	matcher := NewServiceMatcher()

	// Deployment with matching selector but no pods
	mockDeployment := &topology.Node{
		ID:        "Deployment/default/my-deploy",
		Kind:      "Deployment",
		Name:      "my-deploy",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"spec": map[string]any{
				"selector": map[string]any{
					"matchLabels": map[string]any{
						"app": "my-app",
					},
				},
				"template": map[string]any{
					"metadata": map[string]any{
						"labels": map[string]any{
							"app": "my-app",
						},
					},
				},
			},
		},
	}

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			results := make(map[string][]*topology.Node)
			for _, req := range requests {
				switch req.Key {
				case "pods":
					// No pods!
					results["pods"] = []*topology.Node{}
				case "deployments":
					results["deployments"] = []*topology.Node{mockDeployment}
				case "statefulsets":
					results["statefulsets"] = []*topology.Node{}
				case "daemonsets":
					results["daemonsets"] = []*topology.Node{}
				case "endpointslices":
					results["endpointslices"] = []*topology.Node{}
				}
			}
			return results, nil
		},
	}

	node := &topology.Node{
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
				"type": "ClusterIP",
			},
		},
	}

	opts := topology.BuildOptions{
		IncludeNetwork: true,
		CurrentDepth:   0,
		MaxConcurrent:  5,
	}

	result, err := matcher.Match(context.Background(), node, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find Deployment via selector matching (fallback)
	var foundDeployment bool
	for _, n := range result.Nodes {
		if n.Kind == "Deployment" && n.Name == "my-deploy" {
			foundDeployment = true
			break
		}
	}

	if !foundDeployment {
		t.Error("should find Deployment via selector matching when no pods exist")
	}

	// Verify edge exists with dashed style (potential connection)
	var foundEdge bool
	for _, e := range result.Edges {
		if e.Source == node.ID && e.Target == mockDeployment.ID {
			foundEdge = true
			if e.Style != topology.EdgeDashed {
				t.Errorf("expected EdgeDashed for potential connection, got %v", e.Style)
			}
			break
		}
	}

	if !foundEdge {
		t.Error("should have edge Service → Deployment")
	}
}

func TestServiceMatcher_NoFallbackWhenPodsExist(t *testing.T) {
	matcher := NewServiceMatcher()

	mockPod := &topology.Node{
		ID:        "Pod/default/my-pod-abc",
		Kind:      "Pod",
		Name:      "my-pod-abc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"metadata": map[string]any{
				"ownerReferences": []any{
					map[string]any{
						"kind": "ReplicaSet",
						"name": "my-deploy-abc",
						"uid":  "test-uid",
					},
				},
			},
		},
	}

	mockRS := &topology.Node{
		ID:        "ReplicaSet/default/my-deploy-abc",
		Kind:      "ReplicaSet",
		Name:      "my-deploy-abc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"metadata": map[string]any{
				"ownerReferences": []any{
					map[string]any{
						"kind": "Deployment",
						"name": "my-deploy",
						"uid":  "test-uid-2",
					},
				},
			},
		},
	}

	mockDeployment := &topology.Node{
		ID:        "Deployment/default/my-deploy",
		Kind:      "Deployment",
		Name:      "my-deploy",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object:    map[string]any{},
	}

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			results := make(map[string][]*topology.Node)
			for _, req := range requests {
				switch req.Key {
				case "pods":
					results["pods"] = []*topology.Node{mockPod}
				case "endpointslices":
					results["endpointslices"] = []*topology.Node{}
				}
			}
			return results, nil
		},
		GetResourcesBatchFunc: func(ctx context.Context, requests []topology.ResourceRef, maxConcurrent int) (map[string]*topology.Node, []topology.PartialError) {
			results := make(map[string]*topology.Node)
			for _, req := range requests {
				if req.ResourceType == "replicasets" && req.Name == "my-deploy-abc" {
					results["ReplicaSet/default/my-deploy-abc"] = mockRS
				}
			}
			return results, nil
		},
		GetResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*topology.Node, error) {
			if resourceType == "deployments" && name == "my-deploy" {
				return mockDeployment, nil
			}
			return nil, nil
		},
	}

	node := &topology.Node{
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
				"type": "ClusterIP",
			},
		},
	}

	opts := topology.BuildOptions{
		IncludeNetwork: true,
		CurrentDepth:   0,
		MaxConcurrent:  5,
	}

	result, err := matcher.Match(context.Background(), node, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find Deployment via pods → ownerReferences
	var foundDeployment bool
	for _, n := range result.Nodes {
		if n.Kind == "Deployment" && n.Name == "my-deploy" {
			foundDeployment = true
			break
		}
	}

	if !foundDeployment {
		t.Error("should find Deployment via pod ownerReferences")
	}

	// Verify edge exists (style is dashed per StyleForRelation design)
	var foundEdge bool
	for _, e := range result.Edges {
		if e.Source == node.ID && e.Target == mockDeployment.ID && e.Relation == topology.RelationSelects {
			foundEdge = true
			break
		}
	}
	if !foundEdge {
		t.Error("should have edge Service → Deployment")
	}
}

// ===================================================================
// Webhook Reverse Search Tests
// ===================================================================

func TestServiceMatcher_WebhookReverse_FindsValidatingWebhook(t *testing.T) {
	matcher := NewServiceMatcher()

	// Service that webhook points to
	svcNode := MakeService("kube-system", "webhook-svc", map[string]string{"app": "webhook"})

	// ValidatingWebhookConfiguration pointing to this service
	webhookNode := MakeValidatingWebhookConfiguration("my-webhook", "webhook-svc", "kube-system")

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			results := make(map[string][]*topology.Node)
			for _, req := range requests {
				if req.Key == "validatingwebhooks" {
					results["validatingwebhooks"] = []*topology.Node{webhookNode}
				}
			}
			return results, nil
		},
	}

	opts := DefaultBuildOptions()
	opts.CurrentDepth = 0

	result, err := matcher.Match(context.Background(), svcNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find the webhook
	var foundWebhook bool
	for _, n := range result.Nodes {
		if n.Kind == "ValidatingWebhookConfiguration" && n.Name == "my-webhook" {
			foundWebhook = true
			break
		}
	}
	if !foundWebhook {
		t.Error("expected to find ValidatingWebhookConfiguration, but did not")
	}

	// Check edge: Webhook → Service with RelationRoutes
	var foundEdge bool
	for _, e := range result.Edges {
		if e.Source == webhookNode.ID && e.Target == svcNode.ID && e.Relation == topology.RelationRoutes {
			foundEdge = true
			break
		}
	}
	if !foundEdge {
		t.Error("expected edge Webhook → Service with RelationRoutes")
	}
}

func TestServiceMatcher_WebhookReverse_FindsMutatingWebhook(t *testing.T) {
	matcher := NewServiceMatcher()

	svcNode := MakeService("default", "mutating-svc", map[string]string{"app": "mutating"})
	webhookNode := MakeMutatingWebhookConfiguration("mutating-webhook", "mutating-svc", "default")

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			results := make(map[string][]*topology.Node)
			for _, req := range requests {
				if req.Key == "mutatingwebhooks" {
					results["mutatingwebhooks"] = []*topology.Node{webhookNode}
				}
			}
			return results, nil
		},
	}

	opts := DefaultBuildOptions()
	opts.CurrentDepth = 0

	result, err := matcher.Match(context.Background(), svcNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find the mutating webhook
	var foundWebhook bool
	for _, n := range result.Nodes {
		if n.Kind == "MutatingWebhookConfiguration" && n.Name == "mutating-webhook" {
			foundWebhook = true
			break
		}
	}
	if !foundWebhook {
		t.Error("expected to find MutatingWebhookConfiguration, but did not")
	}
}

func TestServiceMatcher_WebhookReverse_DifferentNamespace_NotMatched(t *testing.T) {
	matcher := NewServiceMatcher()

	// Service in "default" namespace
	svcNode := MakeService("default", "webhook-svc", map[string]string{"app": "webhook"})

	// Webhook pointing to same name but different namespace (kube-system)
	webhookNode := MakeValidatingWebhookConfiguration("my-webhook", "webhook-svc", "kube-system")

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			results := make(map[string][]*topology.Node)
			for _, req := range requests {
				if req.Key == "validatingwebhooks" {
					results["validatingwebhooks"] = []*topology.Node{webhookNode}
				}
			}
			return results, nil
		},
	}

	opts := DefaultBuildOptions()
	opts.CurrentDepth = 0

	result, err := matcher.Match(context.Background(), svcNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should NOT find the webhook (different namespace)
	for _, n := range result.Nodes {
		if n.Kind == "ValidatingWebhookConfiguration" {
			t.Errorf("should not match webhook with different namespace, got %s", n.Name)
		}
	}
}

func TestServiceMatcher_WebhookReverse_OnlyForRootNode(t *testing.T) {
	matcher := NewServiceMatcher()

	svcNode := MakeService("default", "webhook-svc", nil)
	webhookNode := MakeValidatingWebhookConfiguration("my-webhook", "webhook-svc", "default")

	webhookListCalled := false
	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			results := make(map[string][]*topology.Node)
			for _, req := range requests {
				if req.Key == "validatingwebhooks" || req.Key == "mutatingwebhooks" {
					webhookListCalled = true
					results[req.Key] = []*topology.Node{webhookNode}
				}
			}
			return results, nil
		},
	}

	// Test at depth > 0 (non-root)
	opts := DefaultBuildOptions()
	opts.CurrentDepth = 1

	_, err := matcher.Match(context.Background(), svcNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if webhookListCalled {
		t.Error("webhook list should not be called at depth > 0")
	}
}

func TestServiceMatcher_WebhookReverse_URLWebhook_Skipped(t *testing.T) {
	matcher := NewServiceMatcher()

	svcNode := MakeService("default", "some-svc", nil)

	// Webhook with URL (external) - should be skipped
	urlWebhook := MakeNode("ValidatingWebhookConfiguration", "", "url-webhook")
	urlWebhook.Object = map[string]any{
		"metadata": map[string]any{"name": "url-webhook"},
		"webhooks": []any{
			map[string]any{
				"name": "webhook1",
				"clientConfig": map[string]any{
					"url": "https://external.example.com/validate",
				},
			},
		},
	}

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			results := make(map[string][]*topology.Node)
			for _, req := range requests {
				if req.Key == "validatingwebhooks" {
					results["validatingwebhooks"] = []*topology.Node{urlWebhook}
				}
			}
			return results, nil
		},
	}

	opts := DefaultBuildOptions()
	opts.CurrentDepth = 0

	result, err := matcher.Match(context.Background(), svcNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// URL-based webhook should not be matched
	for _, n := range result.Nodes {
		if n.Kind == "ValidatingWebhookConfiguration" {
			t.Error("URL-based webhook should not be matched")
		}
	}
}

func TestServiceMatcher_FindWorkloadsBySelector_PodBasedFallback(t *testing.T) {
	matcher := NewServiceMatcher()

	// Service selects on {app: my-app, sidecar: injected}
	// Deployment template has only {app: my-app}
	// But actual pods have both labels
	svcNode := MakeService("default", "my-svc",
		map[string]string{"app": "my-app", "sidecar": "injected"})

	deployment := MakeDeployment("default", "my-deploy", 1,
		map[string]string{"app": "my-app"})

	podWithExtraLabel := MakePod("default", "my-deploy-xyz",
		"ReplicaSet", "my-deploy-xyz",
		map[string]string{"app": "my-app", "sidecar": "injected"})

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context,
			requests []topology.ListRequest, maxConcurrent int,
		) (map[string][]*topology.Node, []topology.PartialError) {
			results := make(map[string][]*topology.Node)
			for _, req := range requests {
				switch req.Key {
				case "pods":
					// No pods via direct selector (triggers fallback path)
					results["pods"] = nil
				case "deployments":
					results["deployments"] = []*topology.Node{deployment}
				case "statefulsets":
					results["statefulsets"] = nil
				case "daemonsets":
					results["daemonsets"] = nil
				case "endpointslices":
					results["endpointslices"] = nil
				}
			}
			return results, nil
		},
		ListResourcesFunc: func(ctx context.Context,
			resourceType, namespace, labelSelector string,
		) ([]*topology.Node, error) {
			// Return pods with injected label when queried by workload selector
			if resourceType == "pods" {
				return []*topology.Node{podWithExtraLabel}, nil
			}
			return nil, nil
		},
	}

	opts := topology.BuildOptions{
		IncludeNetwork: true,
		MaxConcurrent:  5,
	}

	result, err := matcher.Match(context.Background(), svcNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find the Deployment via pod-based fallback
	var foundDeployment bool
	for _, n := range result.Nodes {
		if n.Kind == "Deployment" && n.Name == "my-deploy" {
			foundDeployment = true
			break
		}
	}
	if !foundDeployment {
		t.Error("Deployment should be matched via pod-based fallback in findWorkloadsBySelector")
	}

	// Verify edge style is EdgeDashed (potential connection, same as existing fallback)
	var foundEdge bool
	for _, e := range result.Edges {
		if e.Source == svcNode.ID && e.Target == deployment.ID {
			foundEdge = true
			if e.Style != topology.EdgeDashed {
				t.Errorf("expected EdgeDashed for fallback connection, got %v", e.Style)
			}
			break
		}
	}
	if !foundEdge {
		t.Error("should have edge Service -> Deployment")
	}
}

func TestServiceMatcher_FindWorkloadsBySelector_PodBasedFallback_TemplateNil(t *testing.T) {
	matcher := NewServiceMatcher()

	// Service selects on {app: my-app}
	// Workload has no template labels (nil) but has selector and running pods
	svcNode := MakeService("default", "my-svc",
		map[string]string{"app": "my-app"})

	// Manually build deployment with selector but without template labels
	deploymentNoTemplate := MakeNode("Deployment", "default", "broken-deploy")
	deploymentNoTemplate.Object = map[string]any{
		"metadata": map[string]any{
			"name":      "broken-deploy",
			"namespace": "default",
		},
		"spec": map[string]any{
			"selector": map[string]any{
				"matchLabels": map[string]any{"app": "my-app"},
			},
		},
	}

	podNode := MakePod("default", "broken-deploy-abc",
		"ReplicaSet", "broken-deploy-abc",
		map[string]string{"app": "my-app"})

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context,
			requests []topology.ListRequest, maxConcurrent int,
		) (map[string][]*topology.Node, []topology.PartialError) {
			results := make(map[string][]*topology.Node)
			for _, req := range requests {
				switch req.Key {
				case "pods":
					results["pods"] = nil
				case "deployments":
					results["deployments"] = []*topology.Node{deploymentNoTemplate}
				case "statefulsets":
					results["statefulsets"] = nil
				case "daemonsets":
					results["daemonsets"] = nil
				case "endpointslices":
					results["endpointslices"] = nil
				}
			}
			return results, nil
		},
		ListResourcesFunc: func(ctx context.Context,
			resourceType, namespace, labelSelector string,
		) ([]*topology.Node, error) {
			if resourceType == "pods" {
				return []*topology.Node{podNode}, nil
			}
			return nil, nil
		},
	}

	opts := topology.BuildOptions{
		IncludeNetwork: true,
		MaxConcurrent:  5,
	}

	result, err := matcher.Match(context.Background(), svcNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find deployment via pod-based fallback even though template labels are nil
	var foundDeployment bool
	for _, n := range result.Nodes {
		if n.Kind == "Deployment" && n.Name == "broken-deploy" {
			foundDeployment = true
			break
		}
	}
	if !foundDeployment {
		t.Error("Deployment with nil template labels should be matched via pod-based fallback")
	}
}
