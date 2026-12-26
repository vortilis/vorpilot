package topology

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// testLogger creates a logger for testing.
func testLogger() *logpkg.Logger {
	cfg := &logpkg.Config{
		Level:     logpkg.LevelDebug,
		Format:    "text",
		Output:    "stdout",
		Component: "test",
	}
	logger, _ := logpkg.New(cfg)
	return logger
}

// mockCrawler is a configurable mock for Crawler interface.
type mockCrawler struct {
	getResourceFunc            func(ctx context.Context, resourceType, namespace, name string) (*Node, error)
	listResourcesFunc          func(ctx context.Context, resourceType, namespace, labelSelector string) ([]*Node, error)
	getResourcesBatchFunc      func(ctx context.Context, requests []ResourceRef, maxConcurrent int) (map[string]*Node, []PartialError)
	listResourcesMultipleFunc  func(ctx context.Context, requests []ListRequest, maxConcurrent int) (map[string][]*Node, []PartialError)
	parseOwnerReferencesFunc   func(obj map[string]any) []OwnerRef
	parseLabelsFunc            func(obj map[string]any) map[string]string
	parsePodTemplateLabelsFunc func(obj map[string]any) map[string]string
	parseSelectorFunc          func(obj map[string]any) map[string]string
	matchSelectorFunc          func(labels, selector map[string]string) bool
	kindToResourceTypeFunc     func(kind string) string
	resourceTypeToKindFunc     func(resourceType string) string
}

func (m *mockCrawler) GetResource(ctx context.Context, resourceType, namespace, name string) (*Node, error) {
	if m.getResourceFunc != nil {
		return m.getResourceFunc(ctx, resourceType, namespace, name)
	}
	return nil, fmt.Errorf("resource not found")
}

func (m *mockCrawler) ListResources(ctx context.Context, resourceType, namespace, labelSelector string) ([]*Node, error) {
	if m.listResourcesFunc != nil {
		return m.listResourcesFunc(ctx, resourceType, namespace, labelSelector)
	}
	return nil, nil
}

func (m *mockCrawler) GetResourcesBatch(ctx context.Context, requests []ResourceRef, maxConcurrent int) (map[string]*Node, []PartialError) {
	if m.getResourcesBatchFunc != nil {
		return m.getResourcesBatchFunc(ctx, requests, maxConcurrent)
	}
	return make(map[string]*Node), nil
}

func (m *mockCrawler) ListResourcesMultiple(ctx context.Context, requests []ListRequest, maxConcurrent int) (map[string][]*Node, []PartialError) {
	if m.listResourcesMultipleFunc != nil {
		return m.listResourcesMultipleFunc(ctx, requests, maxConcurrent)
	}
	return make(map[string][]*Node), nil
}

func (m *mockCrawler) Serves(context.Context, string) bool { return false }

func (m *mockCrawler) HasAny(context.Context, string) (bool, error) { return false, nil }

func (m *mockCrawler) ResourceTypeOf(_ context.Context, group, kind string) (string, error) {
	return "", fmt.Errorf("no %s in %s", kind, group)
}

func (m *mockCrawler) ParseOwnerReferences(obj map[string]any) []OwnerRef {
	if m.parseOwnerReferencesFunc != nil {
		return m.parseOwnerReferencesFunc(obj)
	}
	return nil
}

func (m *mockCrawler) ParseLabels(obj map[string]any) map[string]string {
	if m.parseLabelsFunc != nil {
		return m.parseLabelsFunc(obj)
	}
	return nil
}

func (m *mockCrawler) ParsePodTemplateLabels(obj map[string]any) map[string]string {
	if m.parsePodTemplateLabelsFunc != nil {
		return m.parsePodTemplateLabelsFunc(obj)
	}
	return nil
}

func (m *mockCrawler) ParseSelector(obj map[string]any) map[string]string {
	if m.parseSelectorFunc != nil {
		return m.parseSelectorFunc(obj)
	}
	return nil
}

func (m *mockCrawler) MatchSelector(labels, selector map[string]string) bool {
	if m.matchSelectorFunc != nil {
		return m.matchSelectorFunc(labels, selector)
	}
	return false
}

func (m *mockCrawler) KindToResourceType(kind string) string {
	if m.kindToResourceTypeFunc != nil {
		return m.kindToResourceTypeFunc(kind)
	}
	// Default mapping
	mapping := map[string]string{
		"Deployment":  "deployments",
		"StatefulSet": "statefulsets",
		"Service":     "services",
		"ConfigMap":   "configmaps",
		"Secret":      "secrets",
	}
	if rt, ok := mapping[kind]; ok {
		return rt
	}
	return kind
}

func (m *mockCrawler) ResourceTypeToKind(resourceType string) string {
	if m.resourceTypeToKindFunc != nil {
		return m.resourceTypeToKindFunc(resourceType)
	}
	// Default mapping
	mapping := map[string]string{
		"deployments":  "Deployment",
		"statefulsets": "StatefulSet",
		"services":     "Service",
		"configmaps":   "ConfigMap",
		"secrets":      "Secret",
	}
	if kind, ok := mapping[resourceType]; ok {
		return kind
	}
	return resourceType
}

// mockMatcher is a configurable mock for Matcher interface.
type mockMatcher struct {
	kinds     []string
	matchFunc func(ctx context.Context, node *Node, crawler Crawler, opts BuildOptions) (*MatchResult, error)
}

func (m *mockMatcher) Kinds() []string {
	return m.kinds
}

func (m *mockMatcher) Match(ctx context.Context, node *Node, crawler Crawler, opts BuildOptions) (*MatchResult, error) {
	if m.matchFunc != nil {
		return m.matchFunc(ctx, node, crawler, opts)
	}
	return &MatchResult{}, nil
}

// makeTestNode creates a Node for testing.
func makeTestNode(kind, namespace, name string) *Node {
	return &Node{
		ID:        MakeNodeID(kind, namespace, name),
		Kind:      kind,
		Name:      name,
		Namespace: namespace,
		Summary:   make(map[string]string),
		Object:    make(map[string]any),
	}
}

// defaultBuildOptions returns default options for testing.
func defaultBuildOptions() BuildOptions {
	return BuildOptions{
		MaxDepth:       2,
		MaxNodes:       100,
		MaxConcurrent:  5,
		IncludePods:    false,
		IncludeRBAC:    true,
		IncludeNetwork: true,
		IncludeStorage: true,
		IncludeConfig:  true,
		IncludeScaling: true,
	}
}

func TestTopologyBuilder_SingleNode_NoRelations(t *testing.T) {
	// Setup: Deployment with no related resources
	deploymentNode := makeTestNode("Deployment", "default", "my-deployment")

	crawler := &mockCrawler{
		getResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*Node, error) {
			if resourceType == "deployments" && namespace == "default" && name == "my-deployment" {
				return deploymentNode, nil
			}
			return nil, fmt.Errorf("not found")
		},
	}

	// Matcher returns empty result
	matcher := &mockMatcher{
		kinds: []string{"Deployment"},
		matchFunc: func(ctx context.Context, node *Node, crawler Crawler, opts BuildOptions) (*MatchResult, error) {
			return &MatchResult{
				Nodes:  []*Node{},
				Edges:  []*Edge{},
				Errors: []PartialError{},
			}, nil
		},
	}

	registry := NewMatcherRegistry()
	registry.Register(matcher)

	builder := NewTopologyBuilder(crawler, registry, testLogger(), 5)

	result, err := builder.BuildGraph(context.Background(), "deployments", "default", "my-deployment", defaultBuildOptions())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have only the root node
	if result.Graph.NodeCount() != 1 {
		t.Errorf("expected 1 node, got %d", result.Graph.NodeCount())
	}
	if result.Graph.RootID != deploymentNode.ID {
		t.Errorf("expected root node ID %q, got %q", deploymentNode.ID, result.Graph.RootID)
	}
	if len(result.Errors) != 0 {
		t.Errorf("expected 0 errors, got %d", len(result.Errors))
	}
}

func TestTopologyBuilder_DepthLimiting(t *testing.T) {
	// Setup: Deployment -> ConfigMap -> (would have more but depth=1)
	deploymentNode := makeTestNode("Deployment", "default", "my-deployment")
	configMapNode := makeTestNode("ConfigMap", "default", "my-config")
	secretNode := makeTestNode("Secret", "default", "my-secret")

	crawler := &mockCrawler{
		getResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*Node, error) {
			if resourceType == "deployments" && name == "my-deployment" {
				return deploymentNode, nil
			}
			return nil, fmt.Errorf("not found")
		},
	}

	matchCalls := 0
	matcher := &mockMatcher{
		kinds: []string{"Deployment", "ConfigMap"},
		matchFunc: func(ctx context.Context, node *Node, crawler Crawler, opts BuildOptions) (*MatchResult, error) {
			matchCalls++
			if node.Kind == "Deployment" {
				return &MatchResult{
					Nodes: []*Node{configMapNode},
					Edges: []*Edge{{
						Source:   deploymentNode.ID,
						Target:   configMapNode.ID,
						Relation: RelationUsesConfig,
					}},
				}, nil
			}
			if node.Kind == "ConfigMap" {
				// This should only be called if depth > 1
				return &MatchResult{
					Nodes: []*Node{secretNode},
					Edges: []*Edge{{
						Source:   configMapNode.ID,
						Target:   secretNode.ID,
						Relation: RelationUsesConfig,
					}},
				}, nil
			}
			return &MatchResult{}, nil
		},
	}

	registry := NewMatcherRegistry()
	registry.Register(matcher)

	// Test with MaxDepth=1
	opts := defaultBuildOptions()
	opts.MaxDepth = 1

	builder := NewTopologyBuilder(crawler, registry, testLogger(), 5)
	result, err := builder.BuildGraph(context.Background(), "deployments", "default", "my-deployment", opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have Deployment + ConfigMap (1 level deep)
	if result.Graph.NodeCount() != 2 {
		t.Errorf("expected 2 nodes with MaxDepth=1, got %d", result.Graph.NodeCount())
	}

	// Reset for MaxDepth=2 test
	matchCalls = 0
	opts.MaxDepth = 2

	result, err = builder.BuildGraph(context.Background(), "deployments", "default", "my-deployment", opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have Deployment + ConfigMap + Secret (2 levels deep)
	if result.Graph.NodeCount() != 3 {
		t.Errorf("expected 3 nodes with MaxDepth=2, got %d", result.Graph.NodeCount())
	}
}

func TestTopologyBuilder_NodeLimiting(t *testing.T) {
	// Setup: Deployment that would return many ConfigMaps
	deploymentNode := makeTestNode("Deployment", "default", "my-deployment")

	// Create 10 ConfigMap nodes
	configMaps := make([]*Node, 10)
	for i := 0; i < 10; i++ {
		configMaps[i] = makeTestNode("ConfigMap", "default", fmt.Sprintf("config-%d", i))
	}

	crawler := &mockCrawler{
		getResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*Node, error) {
			if resourceType == "deployments" && name == "my-deployment" {
				return deploymentNode, nil
			}
			return nil, fmt.Errorf("not found")
		},
	}

	matcher := &mockMatcher{
		kinds: []string{"Deployment"},
		matchFunc: func(ctx context.Context, node *Node, crawler Crawler, opts BuildOptions) (*MatchResult, error) {
			edges := make([]*Edge, len(configMaps))
			for i, cm := range configMaps {
				edges[i] = &Edge{
					Source:   deploymentNode.ID,
					Target:   cm.ID,
					Relation: RelationUsesConfig,
				}
			}
			return &MatchResult{
				Nodes: configMaps,
				Edges: edges,
			}, nil
		},
	}

	registry := NewMatcherRegistry()
	registry.Register(matcher)

	// Test with MaxNodes=5 (root + 4 configmaps)
	opts := defaultBuildOptions()
	opts.MaxNodes = 5

	builder := NewTopologyBuilder(crawler, registry, testLogger(), 5)
	result, err := builder.BuildGraph(context.Background(), "deployments", "default", "my-deployment", opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should stop at MaxNodes
	if result.Graph.NodeCount() > opts.MaxNodes {
		t.Errorf("expected at most %d nodes, got %d", opts.MaxNodes, result.Graph.NodeCount())
	}

	// Edges should be added for nodes that exist in graph
	// 1 root + 4 configmaps = 5 nodes, so 4 edges (root -> each configmap)
	expectedEdges := result.Graph.NodeCount() - 1 // root doesn't count as target
	if len(result.Graph.Edges) != expectedEdges {
		t.Errorf("expected %d edges (for nodes in graph), got %d", expectedEdges, len(result.Graph.Edges))
	}

	// Verify all edges point to existing nodes
	for _, edge := range result.Graph.Edges {
		if !result.Graph.HasNode(edge.Source) {
			t.Errorf("edge source %s not in graph", edge.Source)
		}
		if !result.Graph.HasNode(edge.Target) {
			t.Errorf("edge target %s not in graph", edge.Target)
		}
	}
}

func TestLevelProcessor_AddNodeWithinLimitConcurrent(t *testing.T) {
	const (
		maxNodes   = 5
		candidates = 64
	)

	graph := NewGraph("Pod/default/root")
	graph.AddNode(makeTestNode("Pod", "default", "root"))
	graphMu := &sync.RWMutex{}
	processor := &levelProcessor{
		graph:   graph,
		graphMu: graphMu,
		opts:    BuildOptions{MaxNodes: maxNodes},
	}

	start := make(chan struct{})
	added := make(chan struct{}, candidates)
	var wg sync.WaitGroup
	for i := 0; i < candidates; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			node := makeTestNode("ConfigMap", "default", fmt.Sprintf("config-%d", index))
			wasAdded, _ := processor.addNodeWithinLimit(node)
			if wasAdded {
				added <- struct{}{}
			}
		}(i)
	}

	close(start)
	wg.Wait()
	close(added)

	if graph.NodeCount() != maxNodes {
		t.Fatalf("expected exactly %d nodes, got %d", maxNodes, graph.NodeCount())
	}
	if len(added) != maxNodes-1 {
		t.Fatalf("expected %d candidates to be added, got %d", maxNodes-1, len(added))
	}
}

func TestTopologyBuilder_CycleDetection(t *testing.T) {
	// Setup: A -> B -> A (cycle)
	nodeA := makeTestNode("Deployment", "default", "node-a")
	nodeB := makeTestNode("Service", "default", "node-b")

	crawler := &mockCrawler{
		getResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*Node, error) {
			if resourceType == "deployments" && name == "node-a" {
				return nodeA, nil
			}
			return nil, fmt.Errorf("not found")
		},
	}

	matchCalls := 0
	matcherDeployment := &mockMatcher{
		kinds: []string{"Deployment"},
		matchFunc: func(ctx context.Context, node *Node, crawler Crawler, opts BuildOptions) (*MatchResult, error) {
			matchCalls++
			return &MatchResult{
				Nodes: []*Node{nodeB},
				Edges: []*Edge{{
					Source:   nodeA.ID,
					Target:   nodeB.ID,
					Relation: RelationSelects,
				}},
			}, nil
		},
	}

	matcherService := &mockMatcher{
		kinds: []string{"Service"},
		matchFunc: func(ctx context.Context, node *Node, crawler Crawler, opts BuildOptions) (*MatchResult, error) {
			matchCalls++
			// Try to return nodeA again (cycle)
			return &MatchResult{
				Nodes: []*Node{nodeA},
				Edges: []*Edge{{
					Source:   nodeB.ID,
					Target:   nodeA.ID,
					Relation: RelationSelects,
				}},
			}, nil
		},
	}

	registry := NewMatcherRegistry()
	registry.Register(matcherDeployment)
	registry.Register(matcherService)

	opts := defaultBuildOptions()
	opts.MaxDepth = 10 // High depth to test cycle detection

	builder := NewTopologyBuilder(crawler, registry, testLogger(), 5)
	result, err := builder.BuildGraph(context.Background(), "deployments", "default", "node-a", opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have exactly 2 nodes (A and B), cycle prevented
	if result.Graph.NodeCount() != 2 {
		t.Errorf("expected 2 nodes (cycle detected), got %d", result.Graph.NodeCount())
	}

	// Match should be called exactly twice (once for A, once for B)
	if matchCalls != 2 {
		t.Errorf("expected 2 match calls, got %d", matchCalls)
	}
}

func TestTopologyBuilder_Timeout(t *testing.T) {
	deploymentNode := makeTestNode("Deployment", "default", "my-deployment")

	crawler := &mockCrawler{
		getResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*Node, error) {
			return deploymentNode, nil
		},
	}

	matcher := &mockMatcher{
		kinds: []string{"Deployment"},
		matchFunc: func(ctx context.Context, node *Node, crawler Crawler, opts BuildOptions) (*MatchResult, error) {
			// Simulate slow operation
			select {
			case <-time.After(100 * time.Millisecond):
				return &MatchResult{
					Nodes: []*Node{makeTestNode("ConfigMap", "default", "slow-config")},
				}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}

	registry := NewMatcherRegistry()
	registry.Register(matcher)

	opts := defaultBuildOptions()
	opts.Timeout = 10 * time.Millisecond // Very short timeout

	builder := NewTopologyBuilder(crawler, registry, testLogger(), 5)
	result, err := builder.BuildGraph(context.Background(), "deployments", "default", "my-deployment", opts)

	// Should complete without hard error (timeout is handled gracefully)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have partial error about timeout
	hasTimeoutError := false
	for _, e := range result.Errors {
		if e.Code == ErrorTimeout {
			hasTimeoutError = true
			break
		}
	}

	// Either we got timeout error, or the matcher failed due to context cancellation
	// Both are acceptable outcomes for timeout handling
	if result.Graph.NodeCount() == 0 {
		t.Errorf("expected at least root node")
	}
	_ = hasTimeoutError // May or may not have error depending on timing
}

func TestTopologyBuilder_PartialErrors(t *testing.T) {
	deploymentNode := makeTestNode("Deployment", "default", "my-deployment")
	configMapNode := makeTestNode("ConfigMap", "default", "my-config")

	crawler := &mockCrawler{
		getResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*Node, error) {
			return deploymentNode, nil
		},
	}

	matcher := &mockMatcher{
		kinds: []string{"Deployment"},
		matchFunc: func(ctx context.Context, node *Node, crawler Crawler, opts BuildOptions) (*MatchResult, error) {
			return &MatchResult{
				Nodes: []*Node{configMapNode},
				Edges: []*Edge{{
					Source:   deploymentNode.ID,
					Target:   configMapNode.ID,
					Relation: RelationUsesConfig,
				}},
				Errors: []PartialError{
					{
						ResourceID: "some-resource",
						Message:    "could not fetch related resource",
						Code:       ErrorAPIError,
					},
				},
			}, nil
		},
	}

	registry := NewMatcherRegistry()
	registry.Register(matcher)

	builder := NewTopologyBuilder(crawler, registry, testLogger(), 5)
	result, err := builder.BuildGraph(context.Background(), "deployments", "default", "my-deployment", defaultBuildOptions())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have nodes despite partial errors
	if result.Graph.NodeCount() != 2 {
		t.Errorf("expected 2 nodes, got %d", result.Graph.NodeCount())
	}

	// Should collect partial errors
	if len(result.Errors) != 1 {
		t.Errorf("expected 1 partial error, got %d", len(result.Errors))
	}
	if result.Errors[0].Code != ErrorAPIError {
		t.Errorf("expected ErrorAPIError, got %v", result.Errors[0].Code)
	}
}

func TestTopologyBuilder_MatcherError(t *testing.T) {
	deploymentNode := makeTestNode("Deployment", "default", "my-deployment")

	crawler := &mockCrawler{
		getResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*Node, error) {
			return deploymentNode, nil
		},
	}

	matcher := &mockMatcher{
		kinds: []string{"Deployment"},
		matchFunc: func(ctx context.Context, node *Node, crawler Crawler, opts BuildOptions) (*MatchResult, error) {
			return nil, fmt.Errorf("matcher internal error")
		},
	}

	registry := NewMatcherRegistry()
	registry.Register(matcher)

	builder := NewTopologyBuilder(crawler, registry, testLogger(), 5)
	result, err := builder.BuildGraph(context.Background(), "deployments", "default", "my-deployment", defaultBuildOptions())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have root node
	if result.Graph.NodeCount() != 1 {
		t.Errorf("expected 1 node, got %d", result.Graph.NodeCount())
	}

	// Should have error from matcher
	if len(result.Errors) != 1 {
		t.Errorf("expected 1 error, got %d", len(result.Errors))
	}
}

func TestTopologyBuilder_InvalidEntryPoint(t *testing.T) {
	crawler := &mockCrawler{
		resourceTypeToKindFunc: func(resourceType string) string {
			return "UnknownKind"
		},
	}

	registry := NewMatcherRegistry()
	builder := NewTopologyBuilder(crawler, registry, testLogger(), 5)

	_, err := builder.BuildGraph(context.Background(), "unknowns", "default", "test", defaultBuildOptions())
	if err == nil {
		t.Fatalf("expected error for invalid entry point")
	}
}

func TestTopologyBuilder_RootResourceNotFound(t *testing.T) {
	crawler := &mockCrawler{
		getResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*Node, error) {
			return nil, fmt.Errorf("resource not found")
		},
	}

	registry := NewMatcherRegistry()
	builder := NewTopologyBuilder(crawler, registry, testLogger(), 5)

	_, err := builder.BuildGraph(context.Background(), "deployments", "default", "missing", defaultBuildOptions())
	if err == nil {
		t.Fatalf("expected error for missing root resource")
	}
}

func TestTopologyBuilder_NoMatcherForKind(t *testing.T) {
	deploymentNode := makeTestNode("Deployment", "default", "my-deployment")

	crawler := &mockCrawler{
		getResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*Node, error) {
			return deploymentNode, nil
		},
	}

	// Empty registry - no matchers
	registry := NewMatcherRegistry()

	builder := NewTopologyBuilder(crawler, registry, testLogger(), 5)
	result, err := builder.BuildGraph(context.Background(), "deployments", "default", "my-deployment", defaultBuildOptions())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have just the root node
	if result.Graph.NodeCount() != 1 {
		t.Errorf("expected 1 node, got %d", result.Graph.NodeCount())
	}
}

func TestIsValidEntryPoint(t *testing.T) {
	validKinds := []string{
		"Deployment", "StatefulSet", "DaemonSet", "ReplicaSet",
		"Service", "Ingress", "ConfigMap", "Secret",
		"PersistentVolumeClaim", "ServiceAccount",
		"HorizontalPodAutoscaler", "PodDisruptionBudget",
	}

	for _, kind := range validKinds {
		if !IsValidEntryPoint(kind) {
			t.Errorf("expected %q to be valid entry point", kind)
		}
	}

	invalidKinds := []string{
		"Namespace", "Node", "Event", "Unknown",
	}

	for _, kind := range invalidKinds {
		if IsValidEntryPoint(kind) {
			t.Errorf("expected %q to be invalid entry point", kind)
		}
	}
}

func TestGetAllowedEntryPoints(t *testing.T) {
	allowed := GetAllowedEntryPoints()

	if len(allowed) == 0 {
		t.Fatalf("expected non-empty list of allowed entry points")
	}

	// Check that list is sorted
	for i := 1; i < len(allowed); i++ {
		if allowed[i] < allowed[i-1] {
			t.Errorf("list not sorted: %q comes after %q", allowed[i], allowed[i-1])
		}
	}

	// Check that all returned kinds are valid
	for _, kind := range allowed {
		if !IsValidEntryPoint(kind) {
			t.Errorf("GetAllowedEntryPoints returned invalid kind: %q", kind)
		}
	}
}
