// Package topology provides resource dependency graph building.
// It discovers relationships between Kubernetes resources and builds
// a navigable graph for visualization.
package topology

import (
	"context"
	"time"
)

// NodeGroup represents visual grouping category for topology nodes.
type NodeGroup int

const (
	GroupUnspecified NodeGroup = iota
	GroupWorkload
	GroupNetwork
	GroupConfig
	GroupStorage
	GroupIdentity
	GroupScaling
	GroupExternal       // Managed external (LoadBalancer)
	GroupExternalManual // Manual external (Manual endpoints, Headless)
)

// NodeStatus represents health status of a topology node.
type NodeStatus int

const (
	StatusUnspecified NodeStatus = iota
	StatusHealthy
	StatusWarning
	StatusError
	StatusUnknown
)

// RelationType represents the type of relationship between resources.
type RelationType int

const (
	RelationUnspecified  RelationType = iota
	RelationOwns                      // ownerReference (Deployment → RS → Pod)
	RelationSelects                   // label selector (Service → Pod)
	RelationUsesConfig                // mounts/references (Pod → ConfigMap/Secret)
	RelationUsesStorage               // PVC mount (Pod → PVC)
	RelationUsesIdentity              // serviceAccountName (Pod → SA)
	RelationBinds                     // roleRef (RoleBinding → Role)
	RelationRoutes                    // backend (Ingress → Service)
	RelationScales                    // scaleTargetRef (HPA → Deployment)
	RelationProtects                  // selector (PDB → Deployment)
	RelationIsolates                  // podSelector (NetworkPolicy → Pod)
	RelationGrants                    // subjects (RoleBinding → SA)
)

// EdgeStyle represents visual edge style hint.
type EdgeStyle int

const (
	EdgeStyleUnspecified EdgeStyle = iota
	EdgeSolid                      // Hard dependency (owner reference, binding)
	EdgeDashed                     // Soft dependency (selector)
	EdgeBlocked                    // Blocked by NetworkPolicy (red)
)

// Node represents a node in the topology graph (internal type).
type Node struct {
	ID         string            // Unique ID: "Kind/namespace/name" or "Kind//name"
	Kind       string            // Singular: "Deployment", "Service"
	Name       string            // Resource name
	Namespace  string            // Empty for cluster-scoped resources
	APIGroup   string            // "apps", "batch", "" for core
	APIVersion string            // "v1", "v1beta1"
	Group      NodeGroup         // Visual grouping category
	Status     NodeStatus        // Health status
	Summary    map[string]string // Quick info: "replicas"="3/3", "pods"="2 Running"
	Object     map[string]any    // Raw K8s object for parsing
}

// Edge represents a relationship between two nodes in the topology graph.
type Edge struct {
	ID       string       // Unique edge ID
	Source   string       // Source node ID
	Target   string       // Target node ID
	Relation RelationType // Type of relationship
	Style    EdgeStyle    // Visual style hint
	Blocked  bool         // True if NetworkPolicy blocks this connection
}

// Graph represents the internal topology graph structure.
type Graph struct {
	RootID string           // ID of the root node (entry point)
	Nodes  map[string]*Node // All nodes, keyed by node ID
	Edges  []*Edge          // All edges (relationships)
}

// NewGraph creates an empty graph with the given root ID.
func NewGraph(rootID string) *Graph {
	return &Graph{
		RootID: rootID,
		Nodes:  make(map[string]*Node),
		Edges:  make([]*Edge, 0),
	}
}

// AddNode adds a node to the graph if it doesn't exist.
// Returns true if the node was added, false if it already existed.
func (g *Graph) AddNode(node *Node) bool {
	if _, exists := g.Nodes[node.ID]; exists {
		return false
	}
	g.Nodes[node.ID] = node
	return true
}

// AddEdge adds an edge to the graph.
func (g *Graph) AddEdge(edge *Edge) {
	g.Edges = append(g.Edges, edge)
}

// HasNode checks if a node with the given ID exists.
func (g *Graph) HasNode(id string) bool {
	_, exists := g.Nodes[id]
	return exists
}

// NodeCount returns the number of nodes in the graph.
func (g *Graph) NodeCount() int {
	return len(g.Nodes)
}

// PartialError represents an error encountered during graph building.
// These are non-fatal errors (e.g., 403 on a related resource).
type PartialError struct {
	ResourceID string    // Resource that caused the error
	Message    string    // Error message
	Code       ErrorCode // Error code for client handling
}

// ErrorCode represents error types for partial failures.
type ErrorCode int

const (
	ErrorUnknown   ErrorCode = iota
	ErrorNotFound            // 404 - resource doesn't exist
	ErrorForbidden           // 403 - no permission to read
	ErrorTimeout             // Request timeout
	ErrorAPIError            // 5xx from K8s API
)

// BuildOptions contains options for graph building.
type BuildOptions struct {
	MaxDepth             int           // Max traversal depth (default: 2, max: 3)
	MaxNodes             int           // Max nodes in graph (default: 200, max: 500)
	MaxConcurrent        int           // Max parallel K8s API requests (from config)
	Timeout              time.Duration // Max execution time
	IncludePods          bool          // Include individual pods (default: false, collapsed)
	IncludeRBAC          bool          // Include Bindings → Roles chain (SA always included)
	IncludeNetwork       bool          // Include Service, Ingress
	IncludeStorage       bool          // Include PVC, PV, StorageClass
	IncludeConfig        bool          // Include ConfigMaps, Secrets
	IncludeScaling       bool          // Include HPA, PDB
	CheckNetworkPolicies bool          // Check NetworkPolicy blocks (expensive)
	CurrentDepth         int           // Current traversal depth (0 = root). Set by builder, used by matchers.
}

// DefaultBuildOptions returns sensible default options.
func DefaultBuildOptions() BuildOptions {
	return BuildOptions{
		MaxDepth:             2,
		MaxNodes:             200,
		MaxConcurrent:        10,
		Timeout:              30 * time.Second,
		IncludePods:          false,
		IncludeRBAC:          true,
		IncludeNetwork:       true,
		IncludeStorage:       true,
		IncludeConfig:        true,
		IncludeScaling:       true,
		CheckNetworkPolicies: false,
	}
}

// MakeNodeID creates a node ID from kind, namespace, and name.
// For cluster-scoped resources (namespace=""), returns "Kind//name".
// For namespaced resources, returns "Kind/namespace/name".
func MakeNodeID(kind, namespace, name string) string {
	if namespace == "" {
		return kind + "//" + name
	}
	return kind + "/" + namespace + "/" + name
}

// MakeEdgeID creates a unique edge ID from source, target, and relation.
func MakeEdgeID(source, target string, relation RelationType) string {
	return source + "->" + target + ":" + relationToString(relation)
}

// relationToString converts RelationType to string for edge ID generation.
func relationToString(r RelationType) string {
	switch r {
	case RelationOwns:
		return "owns"
	case RelationSelects:
		return "selects"
	case RelationUsesConfig:
		return "uses-config"
	case RelationUsesStorage:
		return "uses-storage"
	case RelationUsesIdentity:
		return "uses-identity"
	case RelationBinds:
		return "binds"
	case RelationRoutes:
		return "routes"
	case RelationScales:
		return "scales"
	case RelationProtects:
		return "protects"
	case RelationIsolates:
		return "isolates"
	case RelationGrants:
		return "grants"
	default:
		return "unknown"
	}
}

// StyleForRelation returns the appropriate edge style for a relation type.
func StyleForRelation(r RelationType) EdgeStyle {
	switch r {
	case RelationOwns, RelationBinds, RelationGrants:
		return EdgeSolid // Hard dependencies
	case RelationSelects, RelationUsesConfig, RelationUsesStorage,
		RelationUsesIdentity, RelationRoutes, RelationScales,
		RelationProtects, RelationIsolates:
		return EdgeDashed // Soft dependencies
	default:
		return EdgeStyleUnspecified
	}
}

// MatchResult represents discovered relations from a single match operation.
type MatchResult struct {
	// Newly discovered nodes to add to graph
	Nodes []*Node

	// Edges from source node to discovered nodes
	Edges []*Edge

	// Partial errors encountered during matching
	Errors []PartialError
}

// Crawler interface abstracts K8s API access for matchers.
// This allows unit testing with mock implementations.
type Crawler interface {
	// GetResource fetches a single resource by type, namespace, and name.
	GetResource(ctx context.Context, resourceType, namespace, name string) (*Node, error)

	// ListResources lists resources with optional label selector.
	ListResources(ctx context.Context, resourceType, namespace, labelSelector string) ([]*Node, error)

	// GetResourcesBatch fetches multiple resources in parallel.
	// Returns map keyed by "resourceType/namespace/name".
	GetResourcesBatch(ctx context.Context, requests []ResourceRef, maxConcurrent int) (map[string]*Node, []PartialError)

	// ListResourcesMultiple lists resources for multiple requests in parallel.
	ListResourcesMultiple(ctx context.Context, requests []ListRequest, maxConcurrent int) (map[string][]*Node, []PartialError)

	// ParseOwnerReferences extracts owner references from object metadata.
	ParseOwnerReferences(obj map[string]any) []OwnerRef

	// ParseLabels extracts labels from object metadata.
	ParseLabels(obj map[string]any) map[string]string

	// ParsePodTemplateLabels extracts labels from spec.template.metadata.labels.
	// Used for workloads (Deployment, StatefulSet, etc.) to get Pod labels
	// that Services use for selector matching.
	ParsePodTemplateLabels(obj map[string]any) map[string]string

	// ParseSelector extracts spec.selector.matchLabels from object.
	ParseSelector(obj map[string]any) map[string]string

	// MatchSelector checks if labels match selector.
	MatchSelector(labels, selector map[string]string) bool

	// KindToResourceType converts Kind to resource type (e.g., "Deployment" -> "deployments").
	KindToResourceType(kind string) string

	// ResourceTypeToKind converts resource type to Kind (e.g., "deployments" -> "Deployment").
	ResourceTypeToKind(resourceType string) string
}

// Matcher interface for discovering related resources.
// Each matcher handles specific resource kinds and finds their relations.
// Implementations are in the matchers subpackage.
type Matcher interface {
	// Kinds returns the resource kinds this matcher can process.
	// Examples: ["Deployment", "StatefulSet", "DaemonSet"]
	Kinds() []string

	// Match finds related resources for the given node.
	// The crawler is used for K8s API access.
	// Options control what relations to include.
	Match(
		ctx context.Context,
		node *Node,
		crawler Crawler,
		opts BuildOptions,
	) (*MatchResult, error)
}

// MatcherRegistry holds all registered matchers.
type MatcherRegistry struct {
	matchers map[string]Matcher // kind → matcher
}

// NewMatcherRegistry creates an empty registry.
func NewMatcherRegistry() *MatcherRegistry {
	return &MatcherRegistry{
		matchers: make(map[string]Matcher),
	}
}

// Register adds a matcher to the registry.
// The matcher will be called for all kinds it supports.
func (r *MatcherRegistry) Register(m Matcher) {
	for _, kind := range m.Kinds() {
		r.matchers[kind] = m
	}
}

// GetMatcher returns the matcher for a given kind.
// Returns nil if no matcher is registered for the kind.
func (r *MatcherRegistry) GetMatcher(kind string) Matcher {
	return r.matchers[kind]
}

// HasMatcher checks if a matcher is registered for the kind.
func (r *MatcherRegistry) HasMatcher(kind string) bool {
	_, ok := r.matchers[kind]
	return ok
}

// RegisteredKinds returns all kinds that have registered matchers.
func (r *MatcherRegistry) RegisteredKinds() []string {
	kinds := make([]string, 0, len(r.matchers))
	for kind := range r.matchers {
		kinds = append(kinds, kind)
	}
	return kinds
}
