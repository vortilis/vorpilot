// Package backend provides Wails bindings for Scout Topology API.
//
// GetTopology fetches resource dependency graph from Scout Discovery service,
// enabling visualization of K8s resource relationships in the frontend.
package backend

import (
	"fmt"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// topologyRequests are the graphs being built (file_transfers.go's table).
var topologyRequests = newTransferTable()

// TopologyRequest from frontend (matches types.ts GetTopologyRequest)
type TopologyRequest struct {
	RequestID    string           `json:"requestId"` // of its own for each, for CancelTopology
	ClusterID    string           `json:"clusterId"`
	Namespace    string           `json:"namespace"`
	ResourceType string           `json:"resourceType"`
	Name         string           `json:"name"`
	Options      *TopologyOptions `json:"options,omitempty"` // Pointer - can be nil!
}

// TopologyOptions (matches types.ts TopologyOptions)
type TopologyOptions struct {
	MaxDepth             int  `json:"maxDepth"`
	IncludePods          bool `json:"includePods"`
	IncludeRbac          bool `json:"includeRbac"`
	IncludeNetwork       bool `json:"includeNetwork"`
	IncludeStorage       bool `json:"includeStorage"`
	IncludeConfig        bool `json:"includeConfig"`
	IncludeScaling       bool `json:"includeScaling"`
	CheckNetworkPolicies bool `json:"checkNetworkPolicies"`
	TimeoutSeconds       int  `json:"timeoutSeconds"`
	MaxNodes             int  `json:"maxNodes"`
}

// TopologyResponse (matches types.ts GetTopologyResponse)
type TopologyResponse struct {
	Graph       *TopologyGraph       `json:"graph"` // null when error
	Errors      []TopologyError      `json:"errors"`
	PolicyCheck *TopologyPolicyCheck `json:"policyCheck,omitempty"` // absent unless asked for
}

// TopologyPolicyCheck (matches types.ts TopologyPolicyCheck)
type TopologyPolicyCheck struct {
	Failures []string `json:"failures"`
	Ignored  []string `json:"ignored"`
}

// TopologyGraph (matches types.ts TopologyGraph)
type TopologyGraph struct {
	RootID    string         `json:"rootId"`
	Nodes     []TopologyNode `json:"nodes"`
	Edges     []TopologyEdge `json:"edges"`
	Truncated bool           `json:"truncated"` // maxNodes was reached
}

// TopologyNode (matches types.ts TopologyNode)
type TopologyNode struct {
	ID         string            `json:"id"`
	Kind       string            `json:"kind"`
	Name       string            `json:"name"`
	Namespace  string            `json:"namespace"`
	ApiGroup   string            `json:"apiGroup"`
	ApiVersion string            `json:"apiVersion"`
	Group      string            `json:"group"`  // "WORKLOAD", "NETWORK", etc.
	Status     string            `json:"status"` // "HEALTHY", "WARNING", etc.
	Summary    map[string]string `json:"summary"`
}

// TopologyEdge (matches types.ts TopologyEdge)
type TopologyEdge struct {
	ID        string `json:"id"`
	Source    string `json:"source"`
	Target    string `json:"target"`
	Relation  string `json:"relation"` // "OWNS", "SELECTS", etc.
	Style     string `json:"style"`    // "SOLID", "DASHED", "BLOCKED"
	IsBlocked bool   `json:"isBlocked"`

	Access *TopologyAccess `json:"access,omitempty"` // absent: not checked, or nothing limits it
}

// TopologyAccess (matches types.ts TopologyAccess)
type TopologyAccess struct {
	State    string               `json:"state"` // "OPEN", "LIMITED", "CLOSED", "NO_PORT"
	Ports    []TopologyPortAccess `json:"ports"`
	Varies   bool                 `json:"varies"`
	Policies []string             `json:"policies"`
}

// TopologyPortAccess (matches types.ts TopologyPortAccess)
type TopologyPortAccess struct {
	Port        string   `json:"port"`
	State       string   `json:"state"`
	AllowedFrom []string `json:"allowedFrom"`
}

// TopologyError (matches types.ts TopologyError)
type TopologyError struct {
	ResourceID string `json:"resourceId"`
	Message    string `json:"message"`
	Code       string `json:"code"` // "NOT_FOUND", "FORBIDDEN", etc.
}

// GetTopology fetches resource dependency graph from Scout Discovery service
func (b *ScoutBackend) GetTopology(req TopologyRequest) (*TopologyResponse, error) {
	fmt.Printf("[Backend] GetTopology: %s/%s/%s\n", req.ResourceType, req.Namespace, req.Name)
	fmt.Printf("[Backend] GetTopology options: %+v\n", req.Options)

	ctx, end, ok := topologyRequests.start(b.serverCtx, req.RequestID)
	defer end()
	if !ok {
		return nil, fmt.Errorf("topology request %s is already running", req.RequestID)
	}

	// Build proto request
	protoReq := &scoutv1.GetTopologyRequest{
		Resource: &scoutv1.ResourceIdentifier{
			ClusterId:    req.ClusterID,
			Namespace:    req.Namespace,
			ResourceType: req.ResourceType,
			Name:         req.Name,
		},
	}

	// Add options if provided
	if req.Options != nil {
		protoReq.Options = &scoutv1.TopologyOptions{
			MaxDepth:             int32(req.Options.MaxDepth),
			IncludePods:          req.Options.IncludePods,
			IncludeRbac:          req.Options.IncludeRbac,
			IncludeNetwork:       req.Options.IncludeNetwork,
			IncludeStorage:       req.Options.IncludeStorage,
			IncludeConfig:        req.Options.IncludeConfig,
			IncludeScaling:       req.Options.IncludeScaling,
			CheckNetworkPolicies: req.Options.CheckNetworkPolicies,
			TimeoutSeconds:       int32(req.Options.TimeoutSeconds),
			MaxNodes:             int32(req.Options.MaxNodes),
		}
	}

	// Debug: log proto request
	fmt.Printf("[Backend] GetTopology proto request: resource=%+v, options=%+v\n", protoReq.Resource, protoReq.Options)

	// Call gRPC
	resp, err := b.discoveryClient.GetTopology(ctx, protoReq)
	if err != nil {
		fmt.Printf("[Backend] GetTopology error: %v\n", err)
		return nil, fmt.Errorf("topology error: %w", err)
	}

	// Convert proto to frontend types
	result := convertTopologyResponse(resp)

	nodeCount := 0
	edgeCount := 0
	if result.Graph != nil {
		nodeCount = len(result.Graph.Nodes)
		edgeCount = len(result.Graph.Edges)
	}
	fmt.Printf("[Backend] GetTopology result: nodes=%d, edges=%d, errors=%d\n",
		nodeCount, edgeCount, len(result.Errors))

	return result, nil
}

// CancelTopology stops a graph nobody waits for any more: the options were
// changed, or its page was left.
func (b *ScoutBackend) CancelTopology(requestID string) {
	topologyRequests.cancel(requestID)
}

// convertTopologyResponse converts proto response to frontend types
func convertTopologyResponse(resp *scoutv1.GetTopologyResponse) *TopologyResponse {
	result := &TopologyResponse{
		Errors: make([]TopologyError, 0, len(resp.Errors)),
	}

	// Convert graph
	if resp.Graph != nil {
		result.Graph = &TopologyGraph{
			RootID: resp.Graph.RootId,
			Nodes:  make([]TopologyNode, 0, len(resp.Graph.Nodes)),
			Edges:  make([]TopologyEdge, 0, len(resp.Graph.Edges)),

			Truncated: resp.Graph.Truncated,
		}

		for _, n := range resp.Graph.Nodes {
			result.Graph.Nodes = append(result.Graph.Nodes, TopologyNode{
				ID:         n.Id,
				Kind:       n.Kind,
				Name:       n.Name,
				Namespace:  n.Namespace,
				ApiGroup:   n.ApiGroup,
				ApiVersion: n.ApiVersion,
				Group:      nodeGroupToString(n.Group),
				Status:     nodeStatusToString(n.Status),
				Summary:    n.Summary,
			})
		}

		for _, e := range resp.Graph.Edges {
			result.Graph.Edges = append(result.Graph.Edges, TopologyEdge{
				ID:        e.Id,
				Source:    e.Source,
				Target:    e.Target,
				Relation:  relationToString(e.Relation),
				Style:     edgeStyleToString(e.Style),
				IsBlocked: e.IsBlocked,
				Access:    convertTopologyAccess(e.Access),
			})
		}
	}

	// Convert errors
	for _, e := range resp.Errors {
		result.Errors = append(result.Errors, TopologyError{
			ResourceID: e.ResourceId,
			Message:    e.Message,
			Code:       errorCodeToString(e.Code),
		})
	}

	if check := resp.PolicyCheck; check != nil {
		result.PolicyCheck = &TopologyPolicyCheck{Failures: listOf(check.Failures), Ignored: listOf(check.Ignored)}
	}

	return result
}

func convertTopologyAccess(access *scoutv1.TopologyAccess) *TopologyAccess {
	if access == nil {
		return nil
	}
	result := &TopologyAccess{
		State: accessStateToString(access.State), Varies: access.Varies, Policies: listOf(access.Policies),
		Ports: make([]TopologyPortAccess, 0, len(access.Ports)),
	}
	for _, p := range access.Ports {
		result.Ports = append(result.Ports, TopologyPortAccess{
			Port: p.Port, State: accessStateToString(p.State), AllowedFrom: listOf(p.AllowedFrom),
		})
	}
	return result
}

// listOf keeps an empty list a list in JSON.
func listOf(items []string) []string {
	return append([]string{}, items...)
}

func accessStateToString(s scoutv1.TopologyAccessState) string {
	switch s {
	case scoutv1.TopologyAccessState_TOPOLOGY_ACCESS_STATE_LIMITED:
		return "LIMITED"
	case scoutv1.TopologyAccessState_TOPOLOGY_ACCESS_STATE_CLOSED:
		return "CLOSED"
	case scoutv1.TopologyAccessState_TOPOLOGY_ACCESS_STATE_NO_PORT:
		return "NO_PORT"
	default:
		return "OPEN"
	}
}

// nodeGroupToString converts proto enum to frontend string
func nodeGroupToString(g scoutv1.TopologyNodeGroup) string {
	switch g {
	case scoutv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_WORKLOAD:
		return "WORKLOAD"
	case scoutv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_NETWORK:
		return "NETWORK"
	case scoutv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_CONFIG:
		return "CONFIG"
	case scoutv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_STORAGE:
		return "STORAGE"
	case scoutv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_IDENTITY:
		return "IDENTITY"
	case scoutv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_SCALING:
		return "SCALING"
	case scoutv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_EXTERNAL:
		return "EXTERNAL"
	case scoutv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_EXTERNAL_MANUAL:
		return "EXTERNAL_MANUAL"
	default:
		return "UNSPECIFIED"
	}
}

// nodeStatusToString converts proto enum to frontend string
func nodeStatusToString(s scoutv1.TopologyNodeStatus) string {
	switch s {
	case scoutv1.TopologyNodeStatus_TOPOLOGY_NODE_STATUS_HEALTHY:
		return "HEALTHY"
	case scoutv1.TopologyNodeStatus_TOPOLOGY_NODE_STATUS_WARNING:
		return "WARNING"
	case scoutv1.TopologyNodeStatus_TOPOLOGY_NODE_STATUS_ERROR:
		return "ERROR"
	case scoutv1.TopologyNodeStatus_TOPOLOGY_NODE_STATUS_UNKNOWN:
		return "UNKNOWN"
	default:
		return "UNSPECIFIED"
	}
}

// relationToString converts proto enum to frontend string
func relationToString(r scoutv1.TopologyRelation) string {
	switch r {
	case scoutv1.TopologyRelation_TOPOLOGY_RELATION_OWNS:
		return "OWNS"
	case scoutv1.TopologyRelation_TOPOLOGY_RELATION_SELECTS:
		return "SELECTS"
	case scoutv1.TopologyRelation_TOPOLOGY_RELATION_USES_CONFIG:
		return "USES_CONFIG"
	case scoutv1.TopologyRelation_TOPOLOGY_RELATION_USES_STORAGE:
		return "USES_STORAGE"
	case scoutv1.TopologyRelation_TOPOLOGY_RELATION_USES_IDENTITY:
		return "USES_IDENTITY"
	case scoutv1.TopologyRelation_TOPOLOGY_RELATION_BINDS:
		return "BINDS"
	case scoutv1.TopologyRelation_TOPOLOGY_RELATION_ROUTES:
		return "ROUTES"
	case scoutv1.TopologyRelation_TOPOLOGY_RELATION_SCALES:
		return "SCALES"
	case scoutv1.TopologyRelation_TOPOLOGY_RELATION_PROTECTS:
		return "PROTECTS"
	case scoutv1.TopologyRelation_TOPOLOGY_RELATION_ISOLATES:
		return "ISOLATES"
	case scoutv1.TopologyRelation_TOPOLOGY_RELATION_GRANTS:
		return "GRANTS"
	case scoutv1.TopologyRelation_TOPOLOGY_RELATION_ALLOWED:
		return "ALLOWED"
	default:
		return "UNSPECIFIED"
	}
}

// edgeStyleToString converts proto enum to frontend string
func edgeStyleToString(s scoutv1.TopologyEdgeStyle) string {
	switch s {
	case scoutv1.TopologyEdgeStyle_TOPOLOGY_EDGE_STYLE_SOLID:
		return "SOLID"
	case scoutv1.TopologyEdgeStyle_TOPOLOGY_EDGE_STYLE_DASHED:
		return "DASHED"
	case scoutv1.TopologyEdgeStyle_TOPOLOGY_EDGE_STYLE_BLOCKED:
		return "BLOCKED"
	default:
		return "UNSPECIFIED"
	}
}

// errorCodeToString converts proto enum to frontend string
func errorCodeToString(c scoutv1.TopologyErrorCode) string {
	switch c {
	case scoutv1.TopologyErrorCode_TOPOLOGY_ERROR_CODE_NOT_FOUND:
		return "NOT_FOUND"
	case scoutv1.TopologyErrorCode_TOPOLOGY_ERROR_CODE_FORBIDDEN:
		return "FORBIDDEN"
	case scoutv1.TopologyErrorCode_TOPOLOGY_ERROR_CODE_TIMEOUT:
		return "TIMEOUT"
	case scoutv1.TopologyErrorCode_TOPOLOGY_ERROR_CODE_API_ERROR:
		return "API_ERROR"
	default:
		return "UNSPECIFIED"
	}
}
