// Package topology provides resource dependency graph building.
// This file implements TopologyBuilder - the main orchestrator for graph building.
package topology

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sort"
	"sync"

	"golang.org/x/sync/errgroup"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// TopologyBuilder orchestrates graph building from a root resource.
// It uses matchers to find related resources and builds a complete graph.
// Uses errgroup for parallel processing of nodes at each depth level.
type TopologyBuilder struct {
	crawler       Crawler
	matchers      *MatcherRegistry
	logger        *logpkg.Logger
	maxConcurrent int
}

// NewTopologyBuilder creates a builder with the given dependencies.
// The crawler parameter implements the Crawler interface for K8s API access.
func NewTopologyBuilder(
	crawler Crawler,
	matcherRegistry *MatcherRegistry,
	logger *logpkg.Logger,
	maxConcurrent int,
) *TopologyBuilder {
	return &TopologyBuilder{
		crawler:       crawler,
		matchers:      matcherRegistry,
		logger:        logger,
		maxConcurrent: maxConcurrent,
	}
}

// BuildResult contains graph and any partial errors.
type BuildResult struct {
	Graph  *Graph
	Errors []PartialError
}

type levelProcessor struct {
	builder     *TopologyBuilder
	graph       *Graph
	graphMu     *sync.RWMutex
	opts        BuildOptions
	depth       int
	errors      *[]PartialError
	errorsMu    *sync.Mutex
	visited     map[string]bool
	visitedMu   *sync.RWMutex
	nextLevel   []*Node
	nextLevelMu sync.Mutex
}

func (p *levelProcessor) process(ctx context.Context, node *Node) {
	matcher := p.builder.matchers.GetMatcher(node.Kind)
	if matcher == nil {
		return
	}
	matchOpts := p.opts
	matchOpts.CurrentDepth = p.depth
	result, err := matcher.Match(ctx, node, p.builder.crawler, matchOpts)
	if err != nil {
		p.appendErrors(PartialError{
			ResourceID: node.ID, Message: fmt.Sprintf("matcher error: %v", err), Code: ErrorAPIError,
		})
		return
	}
	p.appendErrors(result.Errors...)
	p.addNodes(result.Nodes)
	p.addEdges(result.Edges)
}

func (p *levelProcessor) appendErrors(partialErrors ...PartialError) {
	if len(partialErrors) == 0 {
		return
	}
	p.errorsMu.Lock()
	*p.errors = append(*p.errors, partialErrors...)
	p.errorsMu.Unlock()
}

func (p *levelProcessor) addNodes(nodes []*Node) {
	for _, node := range nodes {
		p.visitedMu.RLock()
		alreadyVisited := p.visited[node.ID]
		p.visitedMu.RUnlock()
		if alreadyVisited {
			continue
		}
		added, limitReached := p.addNodeWithinLimit(node)
		if limitReached {
			break
		}
		if added {
			p.visitedMu.Lock()
			p.visited[node.ID] = true
			p.visitedMu.Unlock()
			p.nextLevelMu.Lock()
			p.nextLevel = append(p.nextLevel, node)
			p.nextLevelMu.Unlock()
		}
	}
}

func (p *levelProcessor) addNodeWithinLimit(node *Node) (added, limitReached bool) {
	p.graphMu.Lock()
	defer p.graphMu.Unlock()

	if p.graph.HasNode(node.ID) {
		return false, false
	}
	if p.graph.NodeCount() >= p.opts.MaxNodes {
		p.graph.Truncated = true
		return false, true
	}

	return p.graph.AddNode(node), false
}

func (p *levelProcessor) addEdges(edges []*Edge) {
	p.graphMu.Lock()
	defer p.graphMu.Unlock()
	for _, edge := range edges {
		if p.graph.HasNode(edge.Source) && p.graph.HasNode(edge.Target) {
			p.graph.AddEdge(edge)
		}
	}
}

// BuildGraph builds topology graph starting from root resource.
// Uses BFS with parallel processing at each depth level.
//
// Algorithm:
//  1. Fetch root resource
//  2. For each depth level (0 to max_depth):
//     a. Process all nodes at current level in parallel
//     b. For each node, run matching matcher
//     c. Collect newly discovered nodes
//  3. Stop when max_depth reached or max_nodes exceeded
//
// Thread safety:
//   - Graph nodes map protected by RWMutex
//   - Graph edges slice protected by Mutex
//   - Errors slice protected by Mutex
//   - Visited set protected by RWMutex
func (b *TopologyBuilder) BuildGraph(
	ctx context.Context,
	resourceType, namespace, name string,
	opts BuildOptions,
) (*BuildResult, error) {
	// Validate entry point is in whitelist
	kind := b.crawler.ResourceTypeToKind(resourceType)
	if !isValidEntryPoint(kind) {
		return nil, fmt.Errorf("resource kind %q is not a valid entry point for topology graph", kind)
	}

	// Create timeout context if specified
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	// Within this build nothing is read twice
	build := *b
	build.crawler = newReadOnce(b.crawler)
	b = &build

	// Fetch root resource
	rootNode, err := b.crawler.GetResource(ctx, resourceType, namespace, name)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch root resource: %w", err)
	}

	// Initialize graph
	graph := NewGraph(rootNode.ID)
	graph.AddNode(rootNode)
	opts.RootGroup = rootNode.Group

	// Thread-safe collections
	var graphMu sync.RWMutex
	var errors []PartialError
	var errorsMu sync.Mutex

	// Visited set to prevent cycles
	visited := make(map[string]bool)
	var visitedMu sync.RWMutex
	visited[rootNode.ID] = true

	// BFS: process level by level
	currentLevel := []*Node{rootNode}

	for depth := 0; depth < opts.MaxDepth && len(currentLevel) > 0; depth++ {
		// Check context cancellation
		if ctx.Err() != nil {
			break
		}

		// Check max nodes limit
		graphMu.RLock()
		nodeCount := graph.NodeCount()
		graphMu.RUnlock()
		if nodeCount >= opts.MaxNodes {
			b.logger.TypedDebugf(logpkg.LogTypeGRPC,
				"Topology: max nodes reached (%d), stopping at depth %d", nodeCount, depth)
			graph.Truncated = true
			break
		}

		// Process all nodes at current level in parallel
		nextLevel := b.processLevel(
			ctx, graph, &graphMu, currentLevel, depth, opts,
			&errors, &errorsMu, visited, &visitedMu,
		)

		currentLevel = nextLevel
	}
	leaveNearestOwners(graph)
	// Whichever level the time ran out on, the graph is not whole
	if ctx.Err() != nil {
		errors = append(errors, PartialError{
			ResourceID: "context",
			Message:    "context cancelled or timeout",
			Code:       ErrorTimeout,
		})
	}
	if opts.CheckNetworkPolicies {
		checkAccess(ctx, graph, b.crawler, opts)
	}

	return &BuildResult{
		Graph:  graph,
		Errors: distinct(errors),
	}, nil
}

// leaveNearestOwners takes away the line from an owner that is also there through
// one of its own: a pod at its CronJob, when the Job between them is on the graph.
func leaveNearestOwners(graph *Graph) {
	owners := map[string][]string{}
	for _, edge := range graph.Edges {
		if edge.Relation == RelationOwns {
			owners[edge.Target] = append(owners[edge.Target], edge.Source)
		}
	}
	graph.Edges = slices.DeleteFunc(graph.Edges, func(edge *Edge) bool {
		return edge.Relation == RelationOwns && slices.ContainsFunc(owners[edge.Target], func(between string) bool {
			return between != edge.Source && slices.Contains(owners[between], edge.Source)
		})
	})
}

// distinct leaves one of the errors that say the same, in a stable order: a list
// refused once is refused to every matcher that asks for it.
func distinct(errors []PartialError) []PartialError {
	slices.SortFunc(errors, func(a, b PartialError) int {
		return cmp.Or(cmp.Compare(a.ResourceID, b.ResourceID), cmp.Compare(a.Message, b.Message), cmp.Compare(a.Code, b.Code))
	})
	return slices.Compact(errors)
}

// processLevel processes all nodes at current depth in parallel.
// Uses errgroup with semaphore for concurrency control.
// Returns newly discovered nodes for the next level.
func (b *TopologyBuilder) processLevel(
	ctx context.Context,
	graph *Graph,
	graphMu *sync.RWMutex,
	nodes []*Node,
	currentDepth int,
	opts BuildOptions,
	errors *[]PartialError,
	errorsMu *sync.Mutex,
	visited map[string]bool,
	visitedMu *sync.RWMutex,
) []*Node {
	maxConcurrent := opts.MaxConcurrent
	if maxConcurrent <= 0 {
		maxConcurrent = b.maxConcurrent
	}

	g, ctx := errgroup.WithContext(ctx)
	sem := make(chan struct{}, maxConcurrent)
	processor := &levelProcessor{
		builder: b, graph: graph, graphMu: graphMu, opts: opts, depth: currentDepth,
		errors: errors, errorsMu: errorsMu, visited: visited, visitedMu: visitedMu,
	}

	for _, node := range nodes {
		g.Go(func() error {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return ctx.Err()
			}
			processor.process(ctx, node)
			return nil
		})
	}

	// Wait for all goroutines to complete
	_ = g.Wait()

	return processor.nextLevel
}

// allowedEntryPoints defines which resource kinds can be graph entry points.
// This is a package-level variable to avoid recreating on each call.
var allowedEntryPoints = map[string]bool{
	// Workloads
	"Deployment":  true,
	"StatefulSet": true,
	"DaemonSet":   true,
	"ReplicaSet":  true,
	"CronJob":     true,
	"Job":         true,
	"Pod":         true,
	// Network
	"Service":       true,
	"Ingress":       true,
	"IngressClass":  true,
	"NetworkPolicy": true,
	"EndpointSlice": true,
	"GatewayClass":  true,
	"Gateway":       true,
	"ListenerSet":   true,
	"HTTPRoute":     true,
	"GRPCRoute":     true,
	"TLSRoute":      true,
	"TCPRoute":      true,
	"UDPRoute":      true,
	// Config
	"ConfigMap": true,
	"Secret":    true,
	// Storage
	"PersistentVolumeClaim": true,
	"PersistentVolume":      true,
	"StorageClass":          true,
	// Identity/RBAC
	"ServiceAccount":     true,
	"Role":               true,
	"ClusterRole":        true,
	"RoleBinding":        true,
	"ClusterRoleBinding": true,
	// Scaling
	"HorizontalPodAutoscaler": true,
	"PodDisruptionBudget":     true,
	// Webhook resources
	"ValidatingWebhookConfiguration": true,
	"MutatingWebhookConfiguration":   true,
}

// IsValidEntryPoint checks if the kind is a valid entry point for topology graph.
// Entry points are resources from which graph traversal can start.
func IsValidEntryPoint(kind string) bool {
	return allowedEntryPoints[kind]
}

// GetAllowedEntryPoints returns a sorted list of all allowed entry point kinds.
// Useful for error messages to show users what kinds are supported.
func GetAllowedEntryPoints() []string {
	kinds := make([]string, 0, len(allowedEntryPoints))
	for kind := range allowedEntryPoints {
		kinds = append(kinds, kind)
	}
	// Sort for consistent output
	sort.Strings(kinds)
	return kinds
}

// isValidEntryPoint is an internal alias for IsValidEntryPoint.
// Kept for backward compatibility within the package.
func isValidEntryPoint(kind string) bool {
	return IsValidEntryPoint(kind)
}
