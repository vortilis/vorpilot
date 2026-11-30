// Package service - action_workload_node.go
//
// Compute-resource operations for ActionService:
//   - ExecuteWorkloadAction: SCALE, RESTART, SET_IMAGE, SET_ENV, SUSPEND,
//     RESUME on Deployment, StatefulSet, DaemonSet, ReplicaSet
//   - ExecuteNodeAction: CORDON, UNCORDON, DRAIN on cluster Nodes
//
// Both endpoints use streaming updates with continue-on-error semantics and
// delegate execution to dedicated core handlers (WorkloadHandler, NodeHandler).
package service

import (
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ExecuteWorkloadAction executes workload-specific operations (SCALE, RESTART, SET_IMAGE, SET_ENV,
// SUSPEND, RESUME).
//
// Parameters:
//   - req: WorkloadActionRequest with operation details
//   - stream: Server stream for sending progress updates
//
// Returns:
//   - error: gRPC error with appropriate status code
//
// Request validation:
//   - cluster_id: Required, non-empty
//   - namespace: Required, non-empty
//   - workload_type: Required (DEPLOYMENT, STATEFULSET, DAEMONSET, REPLICASET)
//   - action: Required (SCALE, RESTART, SET_IMAGE, SET_ENV, SUSPEND, RESUME)
//   - target_selector: Required (one of label_selector, field_selector, names)
//   - params: Required based on action type
//
// Streaming updates:
//   - WorkloadStatusUpdate: Progress for each workload (PENDING → IN_PROGRESS → SUCCESS/FAILED)
//   - JobSummary: Final summary with statistics and failed targets
//
// Error handling:
//   - InvalidArgument: Missing or invalid required fields
//   - NotFound: No workloads matched selector
//   - Internal: Kubernetes API errors or handler failures
//   - Unimplemented: Action not yet implemented (RESTART, SET_IMAGE, SET_ENV in Week 1)
//
// The operation uses continue-on-error approach:
// Failed workloads don't abort the entire operation.
// Final JobSummary shows success/failure statistics.
func (s *ActionService) ExecuteWorkloadAction(
	req *pbv1.WorkloadActionRequest,
	stream pbv1.ActionService_ExecuteWorkloadActionServer,
) error {
	// Log request
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":    req.ClusterId,
		"namespace":     req.Namespace,
		"workload_type": req.WorkloadType.String(),
		"action":        req.Action.String(),
	}).Info("ExecuteWorkloadAction request received")

	// Check if workload handler is available
	if s.workloadHandler == nil {
		s.logger.TypedError(logpkg.LogTypeGRPC, "Workload handler not initialized")
		return status.Error(codes.Internal, "workload operations not available")
	}

	// Validate request
	if err := s.validateWorkloadActionRequest(req); err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"error": err.Error(),
		}).Error("Invalid workload action request")
		return err
	}

	// Delegate to workload handler
	err := s.workloadHandler.Execute(req, stream)
	if err != nil {
		s.logActionEnd("Workload", map[string]any{
			"cluster_id":    req.ClusterId,
			"namespace":     req.Namespace,
			"workload_type": req.WorkloadType.String(),
			"action":        req.Action.String(),
		}, err)
		return err
	}

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":    req.ClusterId,
		"namespace":     req.Namespace,
		"workload_type": req.WorkloadType.String(),
		"action":        req.Action.String(),
	}).Info("ExecuteWorkloadAction completed successfully")

	return nil
}

// validateWorkloadActionRequest validates WorkloadActionRequest required fields.
// Returns gRPC error if validation fails.
func (s *ActionService) validateWorkloadActionRequest(req *pbv1.WorkloadActionRequest) error {
	// Validate cluster_id
	if req.ClusterId == "" {
		return status.Error(codes.InvalidArgument, "cluster_id is required")
	}

	// Validate namespace
	if req.Namespace == "" {
		return status.Error(codes.InvalidArgument, "namespace is required")
	}

	// Validate target_selector (at least one selector must be specified)
	if req.TargetSelector == nil {
		return status.Error(codes.InvalidArgument,
			"target selector required (label_selector, field_selector, or names)")
	}

	// Validate names list if specified
	if names := req.GetNames(); names != nil {
		if len(names.Names) == 0 {
			return status.Error(codes.InvalidArgument, "names list cannot be empty")
		}
	}

	return validateWorkloadActionParams(req)
}

func validateWorkloadActionParams(req *pbv1.WorkloadActionRequest) error {
	switch req.Action {
	case pbv1.WorkloadActionType_SCALE:
		if req.GetScale() == nil {
			return status.Error(codes.InvalidArgument, "scale params required for SCALE action")
		}
		if req.GetScale().Replicas < 0 {
			return status.Errorf(codes.InvalidArgument,
				"replicas must be >= 0, got: %d", req.GetScale().Replicas)
		}

	case pbv1.WorkloadActionType_RESTART, pbv1.WorkloadActionType_SUSPEND:
		// RESTART takes no params; SuspendParams are optional (require_record
		// defaults to false). No additional validation needed

	case pbv1.WorkloadActionType_SET_IMAGE:
		if req.GetImage() == nil {
			return status.Error(codes.InvalidArgument, "image params required for SET_IMAGE action")
		}
		if req.GetImage().ContainerName == "" {
			return status.Error(codes.InvalidArgument, "container_name is required for SET_IMAGE action")
		}
		if req.GetImage().Image == "" {
			return status.Error(codes.InvalidArgument, "image is required for SET_IMAGE action")
		}

	case pbv1.WorkloadActionType_SET_ENV:
		if req.GetEnv() == nil {
			return status.Error(codes.InvalidArgument, "env params required for SET_ENV action")
		}
		if req.GetEnv().ContainerName == "" {
			return status.Error(codes.InvalidArgument, "container_name is required for SET_ENV action")
		}
		// Validate at least one env operation (add or remove)
		if len(req.GetEnv().EnvVars) == 0 && len(req.GetEnv().RemoveVars) == 0 {
			return status.Error(codes.InvalidArgument,
				"at least one env variable operation required (add or remove)")
		}

	case pbv1.WorkloadActionType_RESUME:
		return validateResumeParams(req.GetResume())

	default:
		return status.Errorf(codes.InvalidArgument, "unknown action type: %v", req.Action)
	}

	return nil
}

// validateResumeParams checks RESUME's optional params: an unset default
// leaves a workload with nothing recorded as it is, a set one is >= 0.
func validateResumeParams(p *pbv1.ResumeParams) error {
	if p != nil && p.DefaultReplicas != nil && p.GetDefaultReplicas() < 0 {
		return status.Errorf(codes.InvalidArgument, "default_replicas must be >= 0, got: %d", p.GetDefaultReplicas())
	}
	return nil
}

// ExecuteNodeAction executes node-specific operations (CORDON, UNCORDON, DRAIN).
//
// Parameters:
//   - req: NodeActionRequest with operation details
//   - stream: Server stream for sending progress updates
//
// Returns:
//   - error: gRPC error with appropriate status code
//
// Request validation:
//   - cluster_id: Required, non-empty
//   - action: Required (CORDON, UNCORDON, DRAIN)
//   - target_selector: Required (one of label_selector, field_selector, names)
//   - drain_options: Optional, used only for DRAIN action
//
// Streaming updates:
//   - NodeStatusUpdate: Progress for each node (PENDING → IN_PROGRESS → SUCCESS/FAILED)
//   - JobSummary: Final summary with statistics and failed targets
//
// Error handling:
//   - InvalidArgument: Missing or invalid required fields
//   - NotFound: No nodes matched selector
//   - Internal: Kubernetes API errors or handler failures
//   - Unimplemented: DRAIN action (Week 2 implementation)
//
// The operation uses continue-on-error approach:
// Failed nodes don't abort the entire operation.
// Final JobSummary shows success/failure statistics.
func (s *ActionService) ExecuteNodeAction(
	req *pbv1.NodeActionRequest,
	stream pbv1.ActionService_ExecuteNodeActionServer,
) error {
	// Log request
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": req.ClusterId,
		"action":     req.Action.String(),
	}).Info("ExecuteNodeAction request received")

	// Check if node handler is available
	if s.nodeHandler == nil {
		s.logger.TypedError(logpkg.LogTypeGRPC, "Node handler not initialized")
		return status.Error(codes.Internal, "node operations not available")
	}

	// Validate request
	if err := s.validateNodeActionRequest(req); err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"error": err.Error(),
		}).Error("Invalid node action request")
		return err
	}

	// Delegate to node handler
	err := s.nodeHandler.Execute(req, stream)
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id": req.ClusterId,
			"action":     req.Action.String(),
			"error":      err.Error(),
		}).Error("Node action failed")
		return err
	}

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": req.ClusterId,
		"action":     req.Action.String(),
	}).Info("ExecuteNodeAction completed successfully")

	return nil
}

// validateNodeActionRequest validates NodeActionRequest required fields.
// Returns gRPC error if validation fails.
func (s *ActionService) validateNodeActionRequest(req *pbv1.NodeActionRequest) error {
	// Validate cluster_id
	if req.ClusterId == "" {
		return status.Error(codes.InvalidArgument, "cluster_id is required")
	}

	// Validate target_selector (at least one selector must be specified)
	if req.TargetSelector == nil {
		return status.Error(codes.InvalidArgument,
			"target selector required (label_selector, field_selector, or names)")
	}

	// Validate names list if specified
	if names := req.GetNames(); names != nil {
		if len(names.Names) == 0 {
			return status.Error(codes.InvalidArgument, "names list cannot be empty")
		}
	}

	// Action-specific validation
	switch req.Action {
	case pbv1.NodeActionRequest_CORDON:
		// CORDON doesn't require additional params
		// No additional validation needed

	case pbv1.NodeActionRequest_UNCORDON:
		// UNCORDON doesn't require additional params
		// No additional validation needed

	case pbv1.NodeActionRequest_DRAIN:
		// DRAIN requires drain_options (Week 2 implementation)
		// For now, just log a warning if options are missing
		if req.DrainOptions == nil {
			s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
				"cluster_id": req.ClusterId,
			}).Warn("DRAIN action without drain_options - using defaults")
		}

	default:
		return status.Errorf(codes.InvalidArgument, "unknown action type: %v", req.Action)
	}

	return nil
}
