// Package topology provides proto conversion functions for topology types.
// Converts between internal Go types and protobuf messages.
package topology

import (
	"sort"
	"time"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/netpolicy"
)

// ToProto converts internal Graph to proto TopologyGraph.
func (g *Graph) ToProto() *pbv1.TopologyGraph {
	if g == nil {
		return nil
	}

	// Convert nodes map to slice (sorted by ID for deterministic output)
	nodes := make([]*pbv1.TopologyNode, 0, len(g.Nodes))
	for _, node := range g.Nodes {
		nodes = append(nodes, node.ToProto())
	}
	// Sort by ID for deterministic order
	sort.Slice(nodes, func(i, j int) bool {
		return nodes[i].Id < nodes[j].Id
	})

	// Convert edges
	edges := make([]*pbv1.TopologyEdge, 0, len(g.Edges))
	for _, edge := range g.Edges {
		edges = append(edges, edge.ToProto())
	}

	return &pbv1.TopologyGraph{
		RootId:    g.RootID,
		Nodes:     nodes,
		Edges:     edges,
		Truncated: g.Truncated,
	}
}

// ToProto converts internal Node to proto TopologyNode.
func (n *Node) ToProto() *pbv1.TopologyNode {
	if n == nil {
		return nil
	}

	return &pbv1.TopologyNode{
		Id:         n.ID,
		Kind:       n.Kind,
		Name:       n.Name,
		Namespace:  n.Namespace,
		ApiGroup:   n.APIGroup,
		ApiVersion: n.APIVersion,
		Group:      nodeGroupToProto(n.Group),
		Status:     nodeStatusToProto(n.Status),
		Summary:    n.Summary,
	}
}

// ToProto converts internal Edge to proto TopologyEdge.
func (e *Edge) ToProto() *pbv1.TopologyEdge {
	if e == nil {
		return nil
	}

	return &pbv1.TopologyEdge{
		Id:        e.ID,
		Source:    e.Source,
		Target:    e.Target,
		Relation:  relationToProto(e.Relation),
		Style:     edgeStyleToProto(e.Style),
		IsBlocked: e.Blocked,
		Access:    accessToProto(e.Access),
	}
}

func accessToProto(access *netpolicy.Access) *pbv1.TopologyAccess {
	if access == nil {
		return nil
	}
	out := &pbv1.TopologyAccess{
		State: accessStateToProto(access.State), Varies: access.Varies, Policies: access.Policies,
	}
	for _, port := range access.Ports {
		out.Ports = append(out.Ports, &pbv1.TopologyPortAccess{
			Port: port.Port, State: accessStateToProto(port.State), AllowedFrom: port.From,
		})
	}
	return out
}

func accessStateToProto(state netpolicy.State) pbv1.TopologyAccessState {
	switch state {
	case netpolicy.Open:
		return pbv1.TopologyAccessState_TOPOLOGY_ACCESS_STATE_OPEN
	case netpolicy.Limited:
		return pbv1.TopologyAccessState_TOPOLOGY_ACCESS_STATE_LIMITED
	case netpolicy.Closed:
		return pbv1.TopologyAccessState_TOPOLOGY_ACCESS_STATE_CLOSED
	case netpolicy.NoPort:
		return pbv1.TopologyAccessState_TOPOLOGY_ACCESS_STATE_NO_PORT
	}
	return pbv1.TopologyAccessState_TOPOLOGY_ACCESS_STATE_UNSPECIFIED
}

// ToProto converts the check of the NetworkPolicies; nil when there was none.
func (c *PolicyCheck) ToProto() *pbv1.TopologyPolicyCheck {
	if c == nil {
		return nil
	}
	return &pbv1.TopologyPolicyCheck{Failures: c.Failures, Ignored: c.Ignored}
}

// ToProto converts internal PartialError to proto TopologyError.
func (e *PartialError) ToProto() *pbv1.TopologyError {
	return &pbv1.TopologyError{
		ResourceId: e.ResourceID,
		Message:    e.Message,
		Code:       errorCodeToProto(e.Code),
	}
}

// PartialErrorsToProto converts a slice of PartialErrors to proto TopologyErrors.
func PartialErrorsToProto(errors []PartialError) []*pbv1.TopologyError {
	if len(errors) == 0 {
		return nil
	}

	result := make([]*pbv1.TopologyError, 0, len(errors))
	for _, e := range errors {
		result = append(result, e.ToProto())
	}
	return result
}

// BuildOptionsFromProto creates BuildOptions from proto TopologyOptions.
// Applies config limits and defaults where proto values are not set.
func BuildOptionsFromProto(opts *pbv1.TopologyOptions, cfg *config.TopologyConfig) BuildOptions {
	result := DefaultBuildOptions()

	// Apply config defaults
	result.MaxConcurrent = cfg.MaxConcurrentRequests

	if opts == nil {
		// Apply config defaults for depth, nodes, timeout
		result.MaxDepth = cfg.DefaultMaxDepth
		result.MaxNodes = cfg.DefaultMaxNodes
		result.Timeout = cfg.DefaultTimeout()
		return result
	}

	// MaxDepth: clamp to config limits
	if opts.MaxDepth > 0 {
		result.MaxDepth = cfg.ClampDepth(int(opts.MaxDepth))
	} else {
		result.MaxDepth = cfg.DefaultMaxDepth
	}

	// MaxNodes: clamp to config limits
	if opts.MaxNodes > 0 {
		result.MaxNodes = cfg.ClampNodes(int(opts.MaxNodes))
	} else {
		result.MaxNodes = cfg.DefaultMaxNodes
	}

	// Timeout: clamp to config limits
	if opts.TimeoutSeconds > 0 {
		result.Timeout = cfg.ClampTimeout(time.Duration(opts.TimeoutSeconds) * time.Second)
	} else {
		result.Timeout = cfg.DefaultTimeout()
	}

	// Boolean options (proto defaults to false, but we want true defaults for include_*)
	// One left out cannot be told from one that is off, so a number that is set is
	// the signal that the options were provided: then all of them off is a choice
	if opts.MaxDepth > 0 || opts.MaxNodes > 0 || opts.TimeoutSeconds > 0 {
		// Options were explicitly provided, use proto values
		result.IncludePods = opts.IncludePods
		result.IncludeRBAC = opts.IncludeRbac
		result.IncludeNetwork = opts.IncludeNetwork
		result.IncludeStorage = opts.IncludeStorage
		result.IncludeConfig = opts.IncludeConfig
		result.IncludeScaling = opts.IncludeScaling
		result.CheckNetworkPolicies = opts.CheckNetworkPolicies
	}
	// else: use DefaultBuildOptions() which has sensible defaults

	return result
}

// nodeGroupToProto converts internal NodeGroup to proto TopologyNodeGroup.
func nodeGroupToProto(g NodeGroup) pbv1.TopologyNodeGroup {
	switch g {
	case GroupWorkload:
		return pbv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_WORKLOAD
	case GroupNetwork:
		return pbv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_NETWORK
	case GroupConfig:
		return pbv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_CONFIG
	case GroupStorage:
		return pbv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_STORAGE
	case GroupIdentity:
		return pbv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_IDENTITY
	case GroupScaling:
		return pbv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_SCALING
	case GroupExternal:
		return pbv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_EXTERNAL
	case GroupExternalManual:
		return pbv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_EXTERNAL_MANUAL
	default:
		return pbv1.TopologyNodeGroup_TOPOLOGY_NODE_GROUP_UNSPECIFIED
	}
}

// nodeStatusToProto converts internal NodeStatus to proto TopologyNodeStatus.
func nodeStatusToProto(s NodeStatus) pbv1.TopologyNodeStatus {
	switch s {
	case StatusHealthy:
		return pbv1.TopologyNodeStatus_TOPOLOGY_NODE_STATUS_HEALTHY
	case StatusWarning:
		return pbv1.TopologyNodeStatus_TOPOLOGY_NODE_STATUS_WARNING
	case StatusError:
		return pbv1.TopologyNodeStatus_TOPOLOGY_NODE_STATUS_ERROR
	case StatusUnknown:
		return pbv1.TopologyNodeStatus_TOPOLOGY_NODE_STATUS_UNKNOWN
	default:
		return pbv1.TopologyNodeStatus_TOPOLOGY_NODE_STATUS_UNSPECIFIED
	}
}

// relationToProto converts internal RelationType to proto TopologyRelation.
func relationToProto(r RelationType) pbv1.TopologyRelation {
	switch r {
	case RelationOwns:
		return pbv1.TopologyRelation_TOPOLOGY_RELATION_OWNS
	case RelationSelects:
		return pbv1.TopologyRelation_TOPOLOGY_RELATION_SELECTS
	case RelationUsesConfig:
		return pbv1.TopologyRelation_TOPOLOGY_RELATION_USES_CONFIG
	case RelationUsesStorage:
		return pbv1.TopologyRelation_TOPOLOGY_RELATION_USES_STORAGE
	case RelationUsesIdentity:
		return pbv1.TopologyRelation_TOPOLOGY_RELATION_USES_IDENTITY
	case RelationBinds:
		return pbv1.TopologyRelation_TOPOLOGY_RELATION_BINDS
	case RelationRoutes:
		return pbv1.TopologyRelation_TOPOLOGY_RELATION_ROUTES
	case RelationScales:
		return pbv1.TopologyRelation_TOPOLOGY_RELATION_SCALES
	case RelationProtects:
		return pbv1.TopologyRelation_TOPOLOGY_RELATION_PROTECTS
	case RelationIsolates:
		return pbv1.TopologyRelation_TOPOLOGY_RELATION_ISOLATES
	case RelationGrants:
		return pbv1.TopologyRelation_TOPOLOGY_RELATION_GRANTS
	case RelationAllowed:
		return pbv1.TopologyRelation_TOPOLOGY_RELATION_ALLOWED
	default:
		return pbv1.TopologyRelation_TOPOLOGY_RELATION_UNSPECIFIED
	}
}

// edgeStyleToProto converts internal EdgeStyle to proto TopologyEdgeStyle.
func edgeStyleToProto(s EdgeStyle) pbv1.TopologyEdgeStyle {
	switch s {
	case EdgeSolid:
		return pbv1.TopologyEdgeStyle_TOPOLOGY_EDGE_STYLE_SOLID
	case EdgeDashed:
		return pbv1.TopologyEdgeStyle_TOPOLOGY_EDGE_STYLE_DASHED
	case EdgeBlocked:
		return pbv1.TopologyEdgeStyle_TOPOLOGY_EDGE_STYLE_BLOCKED
	default:
		return pbv1.TopologyEdgeStyle_TOPOLOGY_EDGE_STYLE_UNSPECIFIED
	}
}

// errorCodeToProto converts internal ErrorCode to proto TopologyErrorCode.
func errorCodeToProto(c ErrorCode) pbv1.TopologyErrorCode {
	switch c {
	case ErrorNotFound:
		return pbv1.TopologyErrorCode_TOPOLOGY_ERROR_CODE_NOT_FOUND
	case ErrorForbidden:
		return pbv1.TopologyErrorCode_TOPOLOGY_ERROR_CODE_FORBIDDEN
	case ErrorTimeout:
		return pbv1.TopologyErrorCode_TOPOLOGY_ERROR_CODE_TIMEOUT
	case ErrorAPIError:
		return pbv1.TopologyErrorCode_TOPOLOGY_ERROR_CODE_API_ERROR
	default:
		return pbv1.TopologyErrorCode_TOPOLOGY_ERROR_CODE_UNSPECIFIED
	}
}
