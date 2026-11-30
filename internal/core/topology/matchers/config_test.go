package matchers

import (
	"context"
	"testing"

	"vortilis.com/vorpilot/internal/core/topology"
)

func TestConfigMatcher_Kinds(t *testing.T) {
	m := NewConfigMatcher()
	kinds := m.Kinds()

	expected := []string{"ConfigMap", "Secret"}
	if len(kinds) != len(expected) {
		t.Errorf("expected %d kinds, got %d", len(expected), len(kinds))
	}
}

func TestConfigMatcher_ConfigMap_NoReferences(t *testing.T) {
	m := NewConfigMatcher()
	ctx := context.Background()

	configMapNode := MakeConfigMap("default", "my-config")

	// No workloads reference this ConfigMap
	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			return make(map[string][]*topology.Node), nil
		},
	}

	result, err := m.Match(ctx, configMapNode, crawler, DefaultBuildOptions())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should return empty result
	if len(result.Nodes) != 0 {
		t.Errorf("expected 0 nodes, got %d", len(result.Nodes))
	}
}

func TestConfigMatcher_ConfigMap_WithReference(t *testing.T) {
	m := NewConfigMatcher()
	ctx := context.Background()

	configMapNode := MakeConfigMap("default", "my-config")

	// Deployment that references the ConfigMap via envFrom
	deploymentNode := MakeNode("Deployment", "default", "my-deployment")
	deploymentNode.Object = map[string]any{
		"metadata": map[string]any{
			"name":      "my-deployment",
			"namespace": "default",
		},
		"spec": map[string]any{
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{
							"name":  "main",
							"image": "nginx",
							"envFrom": []any{
								map[string]any{
									"configMapRef": map[string]any{
										"name": "my-config",
									},
								},
							},
						},
					},
				},
			},
		},
	}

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
	}

	result, err := m.Match(ctx, configMapNode, crawler, DefaultBuildOptions())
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
		if edge.Relation != topology.RelationUsesConfig {
			t.Errorf("expected RelationUsesConfig, got %v", edge.Relation)
		}
	}
}

func TestConfigMatcher_Secret_WithReference(t *testing.T) {
	m := NewConfigMatcher()
	ctx := context.Background()

	secretNode := MakeSecret("default", "my-secret")

	// Deployment that references the Secret via volume
	deploymentNode := MakeNode("Deployment", "default", "my-deployment")
	deploymentNode.Object = map[string]any{
		"metadata": map[string]any{
			"name":      "my-deployment",
			"namespace": "default",
		},
		"spec": map[string]any{
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{
							"name":  "main",
							"image": "nginx",
						},
					},
					"volumes": []any{
						map[string]any{
							"name": "secret-volume",
							"secret": map[string]any{
								"secretName": "my-secret",
							},
						},
					},
				},
			},
		},
	}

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
	}

	result, err := m.Match(ctx, secretNode, crawler, DefaultBuildOptions())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find the deployment
	if len(result.Nodes) != 1 {
		t.Errorf("expected 1 node, got %d", len(result.Nodes))
	}
}

func TestConfigMatcher_Secret_ImagePullSecrets(t *testing.T) {
	m := NewConfigMatcher()
	ctx := context.Background()

	secretNode := MakeSecret("default", "registry-secret")

	// Deployment that references the Secret via imagePullSecrets
	deploymentNode := MakeNode("Deployment", "default", "my-deployment")
	deploymentNode.Object = map[string]any{
		"metadata": map[string]any{
			"name":      "my-deployment",
			"namespace": "default",
		},
		"spec": map[string]any{
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{
							"name":  "main",
							"image": "private-registry.io/nginx",
						},
					},
					"imagePullSecrets": []any{
						map[string]any{
							"name": "registry-secret",
						},
					},
				},
			},
		},
	}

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
	}

	result, err := m.Match(ctx, secretNode, crawler, DefaultBuildOptions())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find the deployment via imagePullSecrets
	if len(result.Nodes) != 1 {
		t.Errorf("expected 1 node, got %d", len(result.Nodes))
	}
	if len(result.Edges) != 1 {
		t.Errorf("expected 1 edge, got %d", len(result.Edges))
	}

	// Verify edge
	if len(result.Edges) > 0 {
		edge := result.Edges[0]
		if edge.Relation != topology.RelationUsesConfig {
			t.Errorf("expected RelationUsesConfig, got %v", edge.Relation)
		}
		if edge.Source != deploymentNode.ID {
			t.Errorf("expected source %s, got %s", deploymentNode.ID, edge.Source)
		}
		if edge.Target != secretNode.ID {
			t.Errorf("expected target %s, got %s", secretNode.ID, edge.Target)
		}
	}
}

func TestConfigMatcher_IncludeConfigFalse(t *testing.T) {
	m := NewConfigMatcher()
	ctx := context.Background()

	configMapNode := MakeConfigMap("default", "my-config")

	crawler := &MockCrawler{}

	opts := DefaultBuildOptions()
	opts.IncludeConfig = false

	result, err := m.Match(ctx, configMapNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should return empty when IncludeConfig is false
	if len(result.Nodes) != 0 {
		t.Errorf("expected 0 nodes, got %d", len(result.Nodes))
	}
}

func TestConfigMatcher_SkipsReverseForNonRoot(t *testing.T) {
	m := NewConfigMatcher()
	ctx := context.Background()

	configMapNode := MakeConfigMap("default", "my-config")

	listCalled := false
	crawler := &MockCrawler{
		ListResourcesMultipleFunc: func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
			listCalled = true
			return make(map[string][]*topology.Node), nil
		},
	}

	// Test at depth > 0 (non-root)
	opts := DefaultBuildOptions()
	opts.CurrentDepth = 1

	result, err := m.Match(ctx, configMapNode, crawler, opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should skip reverse search at depth > 0
	if listCalled {
		t.Error("ListResourcesMultiple should not be called at depth > 0")
	}
	if len(result.Nodes) != 0 {
		t.Errorf("expected 0 nodes at depth > 0, got %d", len(result.Nodes))
	}
}

func TestEnrichSecretSummary_Opaque(t *testing.T) {
	node := MakeSecret("default", "my-secret")
	EnrichSecretSummary(node)

	if node.Summary["secretType"] != "Opaque" {
		t.Errorf("expected secretType Opaque, got %s", node.Summary["secretType"])
	}
}

func TestEnrichSecretSummary_TLS(t *testing.T) {
	node := MakeTLSSecret("default", "tls-secret")
	EnrichSecretSummary(node)

	if node.Summary["secretType"] != "TLSCertificate" {
		t.Errorf("expected secretType TLSCertificate, got %s", node.Summary["secretType"])
	}
	if node.Summary["keyCount"] != "2" {
		t.Errorf("expected keyCount 2, got %s", node.Summary["keyCount"])
	}
}

func TestEnrichSecretSummary_ServiceAccountToken(t *testing.T) {
	node := MakeServiceAccountTokenSecret("default", "token-secret", "my-sa")
	EnrichSecretSummary(node)

	if node.Summary["secretType"] != "ServiceAccountToken" {
		t.Errorf("expected secretType ServiceAccountToken, got %s", node.Summary["secretType"])
	}
	if node.Group != topology.GroupIdentity {
		t.Errorf("expected GroupIdentity, got %v", node.Group)
	}
}

func TestEnrichSecretSummary_DockerConfig(t *testing.T) {
	node := MakeSecretWithType("default", "docker-secret", "kubernetes.io/dockerconfigjson")
	EnrichSecretSummary(node)

	if node.Summary["secretType"] != "ImagePullSecret" {
		t.Errorf("expected secretType ImagePullSecret, got %s", node.Summary["secretType"])
	}
}

func TestEnrichSecretSummary_KeyCount(t *testing.T) {
	node := MakeSecret("default", "multi-key")
	node.Object["data"] = map[string]any{"k1": "v1", "k2": "v2", "k3": "v3"}
	EnrichSecretSummary(node)

	if node.Summary["keyCount"] != "3" {
		t.Errorf("expected keyCount 3, got %s", node.Summary["keyCount"])
	}
}

func TestEnrichSecretSummary_Immutable(t *testing.T) {
	node := MakeSecret("default", "immutable-secret")
	node.Object["immutable"] = true
	EnrichSecretSummary(node)

	if node.Summary["immutable"] != "true" {
		t.Errorf("expected immutable true, got %s", node.Summary["immutable"])
	}
}

func TestEnrichConfigMapSummary(t *testing.T) {
	node := MakeConfigMap("default", "my-cm")
	node.Object["data"] = map[string]any{"key1": "val1", "key2": "val2"}
	node.Object["binaryData"] = map[string]any{"bin1": "YmluYXJ5"}
	node.Object["immutable"] = true
	EnrichConfigMapSummary(node)

	if node.Summary["keyCount"] != "3" {
		t.Errorf("expected keyCount 3, got %s", node.Summary["keyCount"])
	}
	if node.Summary["immutable"] != "true" {
		t.Errorf("expected immutable true, got %s", node.Summary["immutable"])
	}
}
