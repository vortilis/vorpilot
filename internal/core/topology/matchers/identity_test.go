package matchers

import (
	"context"
	"testing"

	"vortilis.com/vorpilot/internal/core/topology"
)

func TestIdentityMatcher_Kinds(t *testing.T) {
	m := NewIdentityMatcher()
	kinds := m.Kinds()

	expected := []string{"ServiceAccount", "Role", "ClusterRole", "RoleBinding", "ClusterRoleBinding"}
	if len(kinds) != len(expected) {
		t.Errorf("expected %d kinds, got %d", len(expected), len(kinds))
	}
}

func TestIdentityMatcher_ServiceAccount_FindsTokenSecrets(t *testing.T) {
	m := NewIdentityMatcher()
	ctx := context.Background()

	saNode := MakeNode("ServiceAccount", "default", "my-sa")
	saNode.Object = map[string]any{
		"metadata": map[string]any{
			"name":      "my-sa",
			"namespace": "default",
		},
	}

	tokenSecret := MakeServiceAccountTokenSecret("default", "my-sa-token", "my-sa")

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			return make(map[string][]*topology.Node), nil
		},
		ListResourcesFunc: func(ctx context.Context, resourceType, namespace, labelSelector string) ([]*topology.Node, error) {
			if resourceType == "secrets" {
				return []*topology.Node{tokenSecret}, nil
			}
			return nil, nil
		},
	}

	opts := DefaultBuildOptions()
	opts.CurrentDepth = 0

	result, err := m.Match(ctx, saNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find the token secret
	found := false
	for _, node := range result.Nodes {
		if node.Kind == "Secret" && node.Name == "my-sa-token" {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected to find token secret, but did not")
	}
}

func TestIdentityMatcher_ServiceAccount_TokenSecret_Enriched(t *testing.T) {
	m := NewIdentityMatcher()
	ctx := context.Background()

	saNode := MakeNode("ServiceAccount", "default", "my-sa")
	saNode.Object = map[string]any{
		"metadata": map[string]any{
			"name":      "my-sa",
			"namespace": "default",
		},
	}

	tokenSecret := MakeServiceAccountTokenSecret("default", "my-sa-token", "my-sa")

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			return make(map[string][]*topology.Node), nil
		},
		ListResourcesFunc: func(ctx context.Context, resourceType, namespace, labelSelector string) ([]*topology.Node, error) {
			if resourceType == "secrets" {
				return []*topology.Node{tokenSecret}, nil
			}
			return nil, nil
		},
	}

	opts := DefaultBuildOptions()
	opts.CurrentDepth = 0

	result, err := m.Match(ctx, saNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Find the secret and check it's enriched
	for _, node := range result.Nodes {
		if node.Kind == "Secret" {
			if node.Summary["secretType"] != "ServiceAccountToken" {
				t.Errorf("expected secretType ServiceAccountToken, got %s", node.Summary["secretType"])
			}
			if node.Group != topology.GroupIdentity {
				t.Errorf("expected GroupIdentity, got %v", node.Group)
			}
			return
		}
	}
	t.Error("secret not found in result")
}

func TestIdentityMatcher_ServiceAccount_NoTokenSecrets(t *testing.T) {
	m := NewIdentityMatcher()
	ctx := context.Background()

	saNode := MakeNode("ServiceAccount", "default", "my-sa")
	saNode.Object = map[string]any{
		"metadata": map[string]any{
			"name":      "my-sa",
			"namespace": "default",
		},
	}

	// No secrets at all
	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			return make(map[string][]*topology.Node), nil
		},
		ListResourcesFunc: func(ctx context.Context, resourceType, namespace, labelSelector string) ([]*topology.Node, error) {
			return nil, nil
		},
	}

	opts := DefaultBuildOptions()
	opts.CurrentDepth = 0

	result, err := m.Match(ctx, saNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have no secret nodes
	for _, node := range result.Nodes {
		if node.Kind == "Secret" {
			t.Error("expected no secrets, but found one")
		}
	}
}

func TestIdentityMatcher_ServiceAccount_IncludeConfigFalse_SkipsSecrets(t *testing.T) {
	m := NewIdentityMatcher()
	ctx := context.Background()

	saNode := MakeNode("ServiceAccount", "default", "my-sa")
	saNode.Object = map[string]any{
		"metadata": map[string]any{
			"name":      "my-sa",
			"namespace": "default",
		},
	}

	listSecretsCalled := false
	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			return make(map[string][]*topology.Node), nil
		},
		ListResourcesFunc: func(ctx context.Context, resourceType, namespace, labelSelector string) ([]*topology.Node, error) {
			if resourceType == "secrets" {
				listSecretsCalled = true
			}
			return nil, nil
		},
	}

	opts := DefaultBuildOptions()
	opts.CurrentDepth = 0
	opts.IncludeConfig = false

	_, err := m.Match(ctx, saNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if listSecretsCalled {
		t.Error("secrets should not be listed when IncludeConfig is false")
	}
}

func TestIdentityMatcher_ServiceAccount_RelationOwns(t *testing.T) {
	m := NewIdentityMatcher()
	ctx := context.Background()

	saNode := MakeNode("ServiceAccount", "default", "my-sa")
	saNode.Object = map[string]any{
		"metadata": map[string]any{
			"name":      "my-sa",
			"namespace": "default",
		},
	}

	tokenSecret := MakeServiceAccountTokenSecret("default", "my-sa-token", "my-sa")

	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			return make(map[string][]*topology.Node), nil
		},
		ListResourcesFunc: func(ctx context.Context, resourceType, namespace, labelSelector string) ([]*topology.Node, error) {
			if resourceType == "secrets" {
				return []*topology.Node{tokenSecret}, nil
			}
			return nil, nil
		},
	}

	opts := DefaultBuildOptions()
	opts.CurrentDepth = 0

	result, err := m.Match(ctx, saNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Check edge relation is RelationOwns
	for _, edge := range result.Edges {
		if edge.Target == tokenSecret.ID {
			if edge.Relation != topology.RelationOwns {
				t.Errorf("expected RelationOwns, got %v", edge.Relation)
			}
			if edge.Source != saNode.ID {
				t.Errorf("expected source %s, got %s", saNode.ID, edge.Source)
			}
			return
		}
	}
	t.Error("edge to secret not found")
}
