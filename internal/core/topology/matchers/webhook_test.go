package matchers

import (
	"context"
	"testing"

	"vortilis.com/vorpilot/internal/core/topology"
)

func TestWebhookMatcher_Kinds(t *testing.T) {
	m := NewWebhookMatcher()
	kinds := m.Kinds()

	expected := []string{"ValidatingWebhookConfiguration", "MutatingWebhookConfiguration"}
	if len(kinds) != len(expected) {
		t.Errorf("expected %d kinds, got %d", len(expected), len(kinds))
	}
	for i, k := range expected {
		if kinds[i] != k {
			t.Errorf("expected kind %s at index %d, got %s", k, i, kinds[i])
		}
	}
}

func TestWebhookMatcher_ValidatingWebhook_FindsService(t *testing.T) {
	m := NewWebhookMatcher()
	ctx := context.Background()

	webhookNode := MakeValidatingWebhookConfiguration("my-webhook", "webhook-svc", "kube-system")
	serviceNode := MakeService("kube-system", "webhook-svc", map[string]string{"app": "webhook"})

	crawler := &MockCrawler{
		GetResourcesBatchFunc: func(ctx context.Context, requests []topology.ResourceRef, maxConcurrent int) (map[string]*topology.Node, []topology.PartialError) {
			result := make(map[string]*topology.Node)
			for _, req := range requests {
				if req.ResourceType == "services" && req.Name == "webhook-svc" && req.Namespace == "kube-system" {
					result[serviceNode.ID] = serviceNode
				}
			}
			return result, nil
		},
	}

	opts := DefaultBuildOptions()
	result, err := m.Match(ctx, webhookNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find the service
	if len(result.Nodes) != 1 {
		t.Errorf("expected 1 node, got %d", len(result.Nodes))
	}
	if len(result.Edges) != 1 {
		t.Errorf("expected 1 edge, got %d", len(result.Edges))
	}

	// Check edge relation
	if len(result.Edges) > 0 {
		edge := result.Edges[0]
		if edge.Relation != topology.RelationRoutes {
			t.Errorf("expected RelationRoutes, got %v", edge.Relation)
		}
	}
}

func TestWebhookMatcher_MutatingWebhook_MultipleServices(t *testing.T) {
	m := NewWebhookMatcher()
	ctx := context.Background()

	// Create webhook with multiple webhooks pointing to different services
	webhookNode := MakeNode("MutatingWebhookConfiguration", "", "multi-webhook")
	webhookNode.Object = map[string]any{
		"metadata": map[string]any{
			"name": "multi-webhook",
		},
		"webhooks": []any{
			map[string]any{
				"name": "webhook1",
				"clientConfig": map[string]any{
					"service": map[string]any{
						"name":      "svc1",
						"namespace": "ns1",
						"port":      float64(443),
					},
				},
				"failurePolicy": "Fail",
			},
			map[string]any{
				"name": "webhook2",
				"clientConfig": map[string]any{
					"service": map[string]any{
						"name":      "svc2",
						"namespace": "ns2",
						"port":      float64(8443),
					},
				},
				"failurePolicy": "Ignore",
			},
		},
	}

	svc1 := MakeService("ns1", "svc1", nil)
	svc2 := MakeService("ns2", "svc2", nil)

	crawler := &MockCrawler{
		GetResourcesBatchFunc: func(ctx context.Context, requests []topology.ResourceRef, maxConcurrent int) (map[string]*topology.Node, []topology.PartialError) {
			result := make(map[string]*topology.Node)
			for _, req := range requests {
				if req.Name == "svc1" && req.Namespace == "ns1" {
					result[svc1.ID] = svc1
				}
				if req.Name == "svc2" && req.Namespace == "ns2" {
					result[svc2.ID] = svc2
				}
			}
			return result, nil
		},
	}

	opts := DefaultBuildOptions()
	result, err := m.Match(ctx, webhookNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find both services
	if len(result.Nodes) != 2 {
		t.Errorf("expected 2 nodes, got %d", len(result.Nodes))
	}
	if len(result.Edges) != 2 {
		t.Errorf("expected 2 edges, got %d", len(result.Edges))
	}
}

func TestWebhookMatcher_ExternalURL_NoService(t *testing.T) {
	m := NewWebhookMatcher()
	ctx := context.Background()

	// Create webhook with URL-based clientConfig (external)
	webhookNode := MakeNode("ValidatingWebhookConfiguration", "", "external-webhook")
	webhookNode.Object = map[string]any{
		"metadata": map[string]any{
			"name": "external-webhook",
		},
		"webhooks": []any{
			map[string]any{
				"name": "webhook1",
				"clientConfig": map[string]any{
					"url": "https://external-webhook.example.com/validate",
				},
				"failurePolicy": "Fail",
			},
		},
	}

	batchCalled := false
	crawler := &MockCrawler{
		GetResourcesBatchFunc: func(ctx context.Context, requests []topology.ResourceRef, maxConcurrent int) (map[string]*topology.Node, []topology.PartialError) {
			batchCalled = true
			return make(map[string]*topology.Node), nil
		},
	}

	opts := DefaultBuildOptions()
	result, err := m.Match(ctx, webhookNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should not find any services
	if len(result.Nodes) != 0 {
		t.Errorf("expected 0 nodes, got %d", len(result.Nodes))
	}
	if batchCalled {
		t.Error("GetResourcesBatch should not be called for URL-based webhooks")
	}
}

func TestWebhookMatcher_MixedURLAndService(t *testing.T) {
	m := NewWebhookMatcher()
	ctx := context.Background()

	// Create webhook with both URL and service webhooks
	webhookNode := MakeNode("ValidatingWebhookConfiguration", "", "mixed-webhook")
	webhookNode.Object = map[string]any{
		"metadata": map[string]any{
			"name": "mixed-webhook",
		},
		"webhooks": []any{
			map[string]any{
				"name": "url-webhook",
				"clientConfig": map[string]any{
					"url": "https://external.example.com/validate",
				},
				"failurePolicy": "Fail",
			},
			map[string]any{
				"name": "service-webhook",
				"clientConfig": map[string]any{
					"service": map[string]any{
						"name":      "internal-svc",
						"namespace": "default",
						"port":      float64(443),
					},
				},
				"failurePolicy": "Ignore",
			},
		},
	}

	svc := MakeService("default", "internal-svc", nil)

	crawler := &MockCrawler{
		GetResourcesBatchFunc: func(ctx context.Context, requests []topology.ResourceRef, maxConcurrent int) (map[string]*topology.Node, []topology.PartialError) {
			result := make(map[string]*topology.Node)
			for _, req := range requests {
				if req.Name == "internal-svc" && req.Namespace == "default" {
					result[svc.ID] = svc
				}
			}
			return result, nil
		},
	}

	opts := DefaultBuildOptions()
	result, err := m.Match(ctx, webhookNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find only the service-based webhook
	if len(result.Nodes) != 1 {
		t.Errorf("expected 1 node, got %d", len(result.Nodes))
	}
}

func TestWebhookMatcher_Summary_Fields(t *testing.T) {
	m := NewWebhookMatcher()
	ctx := context.Background()

	webhookNode := MakeNode("ValidatingWebhookConfiguration", "", "summary-webhook")
	webhookNode.Object = map[string]any{
		"metadata": map[string]any{
			"name": "summary-webhook",
		},
		"webhooks": []any{
			map[string]any{
				"name":          "webhook1",
				"failurePolicy": "Fail",
				"clientConfig": map[string]any{
					"url": "https://example.com/validate",
				},
				"rules": []any{
					map[string]any{
						"resources":  []any{"pods", "deployments"},
						"operations": []any{"CREATE"},
					},
				},
			},
			map[string]any{
				"name":          "webhook2",
				"failurePolicy": "Fail",
				"clientConfig": map[string]any{
					"url": "https://example.com/validate2",
				},
				"rules": []any{
					map[string]any{
						"resources":  []any{"secrets"},
						"operations": []any{"CREATE", "UPDATE"},
					},
				},
			},
		},
	}

	crawler := &MockCrawler{}

	opts := DefaultBuildOptions()
	_, err := m.Match(ctx, webhookNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Check summary fields
	if webhookNode.Summary["webhookCount"] != "2" {
		t.Errorf("expected webhookCount 2, got %s", webhookNode.Summary["webhookCount"])
	}
	if webhookNode.Summary["failurePolicy"] != "Fail" {
		t.Errorf("expected failurePolicy Fail, got %s", webhookNode.Summary["failurePolicy"])
	}
	// Rules should be sorted and joined
	expectedRules := "deployments,pods,secrets"
	if webhookNode.Summary["rules"] != expectedRules {
		t.Errorf("expected rules %s, got %s", expectedRules, webhookNode.Summary["rules"])
	}
}

func TestWebhookMatcher_ServiceNotFound_PartialError(t *testing.T) {
	m := NewWebhookMatcher()
	ctx := context.Background()

	webhookNode := MakeValidatingWebhookConfiguration("my-webhook", "missing-svc", "default")

	crawler := &MockCrawler{
		GetResourcesBatchFunc: func(ctx context.Context, requests []topology.ResourceRef, maxConcurrent int) (map[string]*topology.Node, []topology.PartialError) {
			// Return partial error for missing service
			return make(map[string]*topology.Node), []topology.PartialError{
				{
					ResourceID: "Service/default/missing-svc",
					Message:    "service not found",
					Code:       topology.ErrorNotFound,
				},
			}
		},
	}

	opts := DefaultBuildOptions()
	result, err := m.Match(ctx, webhookNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have no nodes but have error
	if len(result.Nodes) != 0 {
		t.Errorf("expected 0 nodes, got %d", len(result.Nodes))
	}
	if len(result.Errors) != 1 {
		t.Errorf("expected 1 error, got %d", len(result.Errors))
	}
}
