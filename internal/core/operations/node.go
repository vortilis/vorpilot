// Package operations provides node-specific operations.
//
// This file implements NodeHandler - coordinator for node operations:
// - CORDON: Mark node as unschedulable (Week 1)
// - UNCORDON: Remove unschedulable from node (Week 1)
// - DRAIN: Safely evict all pods from node (Week 2)
//
// The handler routes requests to specialized operation implementations
// and provides common functionality for node management.
//
// All operations support bulk mode with selectors and streaming progress.
package operations

import (
	"context"
	"fmt"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sclient "k8s.io/client-go/kubernetes"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// NodeHandler coordinates operations on node resources.
// It provides routing to specialized handlers and common node utilities.
type NodeHandler struct {
	handler        *OperationHandler
	clusterManager *kubernetes.ClusterManager
	logger         *logpkg.Logger
	metrics        interface{} // Phase9Metrics interface (to avoid import cycle)
}

// NewNodeHandler creates a new handler for node operations.
//
// Parameters:
//   - handler: Base operation handler for Kubernetes client access
//   - logger: Structured logger for operation logging
//   - metrics: Prometheus metrics (optional, can be nil)
//
// The handler delegates to the base handler for client management
// and provides node-specific operation routing.
func NewNodeHandler(handler *OperationHandler, logger *logpkg.Logger, metrics interface{}) *NodeHandler {
	return &NodeHandler{
		handler:        handler,
		clusterManager: handler.clusterManager,
		logger:         logger,
		metrics:        metrics,
	}
}

// Execute performs a node operation based on the request action type.
//
// Parameters:
//   - req: NodeActionRequest with operation details
//   - stream: Server stream for sending progress updates
//
// Returns:
//   - error: gRPC error if operation fails
//
// Routing:
//   - CORDON → executeCordon (Week 1)
//   - UNCORDON → executeUncordon (Week 1)
//   - DRAIN → executeDrain (Week 2)
//
// Error handling:
//   - InvalidArgument: Missing or invalid required fields
//   - NotFound: Node not found
//   - Internal: Kubernetes API errors
func (nh *NodeHandler) Execute(
	req *pbv1.NodeActionRequest,
	stream pbv1.ActionService_ExecuteNodeActionServer,
) error {
	// Log request
	nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": req.ClusterId,
		"action":     req.Action.String(),
	}).Info("Executing node operation")

	// Validate basic parameters
	if err := nh.validateRequest(req); err != nil {
		return err
	}

	// Route to specific operation
	switch req.Action {
	case pbv1.NodeActionRequest_CORDON:
		return nh.executeCordon(req, stream)
	case pbv1.NodeActionRequest_UNCORDON:
		return nh.executeUncordon(req, stream)
	case pbv1.NodeActionRequest_DRAIN:
		return nh.executeDrain(req, stream)
	default:
		return status.Errorf(codes.InvalidArgument, "unknown action: %v", req.Action)
	}
}

// validateRequest validates common request parameters.
func (nh *NodeHandler) validateRequest(req *pbv1.NodeActionRequest) error {
	if req.ClusterId == "" {
		return status.Error(codes.InvalidArgument, "cluster_id is required")
	}

	// Require at least one selector
	hasSelector := req.GetLabelSelector() != "" ||
		req.GetFieldSelector() != "" ||
		req.GetNames() != nil

	if !hasSelector {
		return status.Error(codes.InvalidArgument,
			"target selector required (label_selector, field_selector, or names)")
	}

	return nil
}

// nodeActionContext is the context a node action builds its client and
// selects its nodes with: the request's values — the
// OIDC identity, so impersonation is stamped into the client's rest.Config
// and the cluster visibility gate judges the caller instead of a system call —
// without the request's cancellation or deadline.
//
// Why detached: a node action must not stop halfway. The Desktop backend
// cancels the running node action when the user starts another one, and the
// gRPC-Web client aborts the stream after 60 s without an update; a drain cut
// at that point leaves a node cordoned with part of its pods evicted. The
// whole action used to run on context.Background(), so cancellation never
// reached it; detaching keeps exactly that lifetime (Desktop and Server CE
// carry no identity and behave as before). The per-node calls (cordon /
// uncordon Get / Update, drain cordon / list / evict / delete / wait) keep
// their own detached contexts: impersonation is fixed in the client at build
// time, so they need no request values.
func nodeActionContext(stream pbv1.ActionService_ExecuteNodeActionServer) context.Context {
	return context.WithoutCancel(stream.Context())
}

// getTargetNodes resolves target selector to list of node names.
//
// Parameters:
//   - ctx: the node action context (nodeActionContext): identity, no cancellation
//   - clientset: Kubernetes typed clientset
//   - req: NodeActionRequest with target selector
//
// Returns:
//   - []string: List of node names
//   - error: Error if selector resolution fails
//
// Supported selectors:
//   - label_selector: Kubernetes label selector (e.g., "node-role.kubernetes.io/worker=true")
//   - field_selector: Kubernetes field selector (e.g., "spec.unschedulable=false")
//   - names: Direct list of node names
func (nh *NodeHandler) getTargetNodes(
	ctx context.Context,
	clientset k8sclient.Interface,
	req *pbv1.NodeActionRequest,
) ([]string, error) {
	selector := req.TargetSelector

	switch sel := selector.(type) {
	case *pbv1.NodeActionRequest_LabelSelector:
		// List nodes by label selector
		listOpts := metav1.ListOptions{
			LabelSelector: sel.LabelSelector,
		}
		nodes, err := clientset.CoreV1().Nodes().List(ctx, listOpts)
		if err != nil {
			return nil, fmt.Errorf("failed to list nodes with label selector: %w", err)
		}

		names := make([]string, 0, len(nodes.Items))
		for _, node := range nodes.Items {
			names = append(names, node.Name)
		}
		return names, nil

	case *pbv1.NodeActionRequest_FieldSelector:
		// List nodes by field selector
		listOpts := metav1.ListOptions{
			FieldSelector: sel.FieldSelector,
		}
		nodes, err := clientset.CoreV1().Nodes().List(ctx, listOpts)
		if err != nil {
			return nil, fmt.Errorf("failed to list nodes with field selector: %w", err)
		}

		names := make([]string, 0, len(nodes.Items))
		for _, node := range nodes.Items {
			names = append(names, node.Name)
		}
		return names, nil

	case *pbv1.NodeActionRequest_Names:
		// Direct list of node names
		if sel.Names == nil || len(sel.Names.Names) == 0 {
			return nil, fmt.Errorf("names list is empty")
		}

		// Return names without validation (lazy approach)
		// Validation will happen during per-node processing in cordonNode/uncordonNode
		// This enables continue-on-error behavior: non-existent nodes will be marked
		// as FAILED in streaming updates, but won't abort the entire operation.
		return sel.Names.Names, nil

	default:
		return nil, fmt.Errorf("unknown selector type")
	}
}
