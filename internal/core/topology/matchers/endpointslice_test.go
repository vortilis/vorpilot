// Package matchers provides unit tests for EndpointSliceMatcher.
// Tests Service lookup via label and External node creation for manual endpoints.
package matchers

import (
	"context"
	"strings"
	"testing"

	"vortilis.com/vorpilot/internal/core/topology"
)

func TestEndpointSliceMatcher_Kinds(t *testing.T) {
	matcher := NewEndpointSliceMatcher()
	kinds := matcher.Kinds()

	if len(kinds) != 1 || kinds[0] != "EndpointSlice" {
		t.Errorf("expected [EndpointSlice], got %v", kinds)
	}
}

func TestEndpointSliceMatcher_FindsOwningService(t *testing.T) {
	matcher := NewEndpointSliceMatcher()

	mockService := &topology.Node{
		ID:        "Service/default/my-svc",
		Kind:      "Service",
		Name:      "my-svc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object:    map[string]any{},
	}

	crawler := &MockCrawler{
		GetResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*topology.Node, error) {
			if resourceType == "services" && namespace == "default" && name == "my-svc" {
				return mockService, nil
			}
			return nil, nil
		},
	}

	node := &topology.Node{
		ID:        "EndpointSlice/default/my-svc-abc",
		Kind:      "EndpointSlice",
		Name:      "my-svc-abc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"metadata": map[string]any{
				"labels": map[string]any{
					"kubernetes.io/service-name": "my-svc",
				},
			},
			"endpoints": []any{
				map[string]any{
					"addresses": []any{"10.0.0.1"},
					"targetRef": map[string]any{"kind": "Pod", "name": "my-pod"},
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

	// Should find Service
	var foundService bool
	for _, n := range result.Nodes {
		if n.Kind == "Service" && n.Name == "my-svc" {
			foundService = true
			break
		}
	}
	if !foundService {
		t.Error("should find owning Service")
	}

	// Should have edge Service → EndpointSlice
	var foundEdge bool
	for _, e := range result.Edges {
		if e.Source == mockService.ID && e.Target == node.ID && e.Relation == topology.RelationSelects {
			foundEdge = true
			break
		}
	}
	if !foundEdge {
		t.Error("should have edge Service → EndpointSlice")
	}
}

func TestEndpointSliceMatcher_NoServiceLabel(t *testing.T) {
	matcher := NewEndpointSliceMatcher()

	crawler := &MockCrawler{}

	node := &topology.Node{
		ID:        "EndpointSlice/default/orphan-eps",
		Kind:      "EndpointSlice",
		Name:      "orphan-eps",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"metadata": map[string]any{
				"labels": map[string]any{
					// No kubernetes.io/service-name label
				},
			},
		},
	}

	opts := topology.BuildOptions{
		IncludeNetwork: true,
	}

	result, err := matcher.Match(context.Background(), node, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(result.Nodes) != 0 {
		t.Errorf("expected no nodes, got %d", len(result.Nodes))
	}
}

func TestEndpointSliceMatcher_ManualEndpoints_CreatesExternalNode(t *testing.T) {
	matcher := NewEndpointSliceMatcher()

	mockService := &topology.Node{
		ID:        "Service/default/external-svc",
		Kind:      "Service",
		Name:      "external-svc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object:    map[string]any{},
	}

	crawler := &MockCrawler{
		GetResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*topology.Node, error) {
			if resourceType == "services" && name == "external-svc" {
				return mockService, nil
			}
			return nil, nil
		},
	}

	node := &topology.Node{
		ID:        "EndpointSlice/default/external-svc-abc",
		Kind:      "EndpointSlice",
		Name:      "external-svc-abc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"metadata": map[string]any{
				"labels": map[string]any{
					"kubernetes.io/service-name": "external-svc",
				},
			},
			"endpoints": []any{
				map[string]any{
					"addresses": []any{"192.168.1.100", "192.168.1.101"},
					// No targetRef = manual endpoint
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
		t.Fatal("should have External node for manual endpoints")
	}
	if externalNode.Group != topology.GroupExternalManual {
		t.Errorf("expected GroupExternalManual, got %v", externalNode.Group)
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

	// Verify edge EndpointSlice → External
	var foundEdge bool
	for _, e := range result.Edges {
		if e.Source == node.ID && e.Target == externalNode.ID && e.Relation == topology.RelationRoutes {
			foundEdge = true
			break
		}
	}
	if !foundEdge {
		t.Error("should have edge EndpointSlice → External")
	}
}

func TestEndpointSliceMatcher_MixedEndpoints(t *testing.T) {
	matcher := NewEndpointSliceMatcher()

	mockService := &topology.Node{
		ID:        "Service/default/mixed-svc",
		Kind:      "Service",
		Name:      "mixed-svc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object:    map[string]any{},
	}

	crawler := &MockCrawler{
		GetResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*topology.Node, error) {
			if resourceType == "services" && name == "mixed-svc" {
				return mockService, nil
			}
			return nil, nil
		},
	}

	node := &topology.Node{
		ID:        "EndpointSlice/default/mixed-svc-abc",
		Kind:      "EndpointSlice",
		Name:      "mixed-svc-abc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"metadata": map[string]any{
				"labels": map[string]any{
					"kubernetes.io/service-name": "mixed-svc",
				},
			},
			"endpoints": []any{
				// Pod-backed endpoint (has targetRef)
				map[string]any{
					"addresses": []any{"10.0.0.1"},
					"targetRef": map[string]any{"kind": "Pod", "name": "my-pod"},
				},
				// Manual endpoint (no targetRef)
				map[string]any{
					"addresses": []any{"192.168.1.50"},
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

	// Should have External node only for manual endpoint
	var externalNode *topology.Node
	for _, n := range result.Nodes {
		if n.Kind == "External" {
			externalNode = n
			break
		}
	}

	if externalNode == nil {
		t.Fatal("should have External node for manual endpoint")
	}

	// Should only contain manual endpoint, not pod-backed
	if strings.Contains(externalNode.Summary["endpoints"], "10.0.0.1") {
		t.Error("should not include pod-backed endpoint in External node")
	}
	if !strings.Contains(externalNode.Summary["endpoints"], "192.168.1.50") {
		t.Error("should include manual endpoint in External node")
	}
}

func TestEndpointSliceMatcher_IncludeNetworkFalse(t *testing.T) {
	matcher := NewEndpointSliceMatcher()

	mockService := &topology.Node{
		ID:        "Service/default/my-svc",
		Kind:      "Service",
		Name:      "my-svc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object:    map[string]any{},
	}

	crawler := &MockCrawler{
		GetResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*topology.Node, error) {
			return mockService, nil
		},
	}

	node := &topology.Node{
		ID:        "EndpointSlice/default/my-svc-abc",
		Kind:      "EndpointSlice",
		Name:      "my-svc-abc",
		Namespace: "default",
		Summary:   make(map[string]string),
		Object: map[string]any{
			"metadata": map[string]any{
				"labels": map[string]any{
					"kubernetes.io/service-name": "my-svc",
				},
			},
			"endpoints": []any{
				map[string]any{
					"addresses": []any{"192.168.1.100"},
					// No targetRef = manual
				},
			},
		},
	}

	opts := topology.BuildOptions{
		IncludeNetwork: false, // Disabled
		CurrentDepth:   0,
	}

	result, err := matcher.Match(context.Background(), node, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find Service but NOT External node
	var foundService, foundExternal bool
	for _, n := range result.Nodes {
		if n.Kind == "Service" {
			foundService = true
		}
		if n.Kind == "External" {
			foundExternal = true
		}
	}

	if !foundService {
		t.Error("should find Service even with IncludeNetwork=false")
	}
	if foundExternal {
		t.Error("should NOT create External node when IncludeNetwork=false")
	}
}
