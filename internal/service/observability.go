// Package service - observability.go
//
// ObservabilityService — gRPC service for log and K8s-event streaming.
//
// This file contains the struct, constructor, events-API handlers, and
// the shared clientset getter. Log-streaming handlers + config builders
// live in observability_logs.go; pure conversion helpers in
// observability_logs_convert.go.
//
// Events handlers:
//   - WatchResourceEvents: events for a specific resource (kind/name)
//   - WatchControllerEvents: controller events + optional child pod events
//   - WatchNamespaceEvents: all events in a namespace (or all namespaces)
//     with optional Filter (kinds, type)
//
// Every events stream is scoped to its cluster in the StreamGate
// before its entry checks, so a policy change that hides the cluster closes it
// with the answer of an absent cluster.
package service

import (
	"context"
	"fmt"

	k8s "k8s.io/client-go/kubernetes"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/events"
	"vortilis.com/vorpilot/internal/core/logs"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ObservabilityService implements the gRPC service for logs and events.
type ObservabilityService struct {
	pbv1.UnimplementedObservabilityServiceServer

	clusterManager   *kubernetes.ClusterManager
	logger           *logpkg.Logger
	podLogger        *logs.PodLogger
	controllerLogger *logs.ControllerLogger
	eventsConfig     *config.EventsConfig
	logsConfig       config.LogsConfig
	eventsRecorder   events.Recorder // optional — nil when metrics disabled
}

// NewObservabilityService creates a new ObservabilityService.
func NewObservabilityService(
	clusterManager *kubernetes.ClusterManager,
	logger *logpkg.Logger,
	eventsConfig *config.EventsConfig,
	logsConfig config.LogsConfig,
	eventsRecorder events.Recorder,
) *ObservabilityService {
	return &ObservabilityService{
		clusterManager:   clusterManager,
		logger:           logger,
		podLogger:        logs.NewPodLogger(logsConfig, logger),
		controllerLogger: logs.NewControllerLogger(logsConfig, logger),
		eventsConfig:     eventsConfig,
		logsConfig:       logsConfig,
		eventsRecorder:   eventsRecorder,
	}
}

// ============================================================================
// Events API Implementation
// ============================================================================

// WatchResourceEvents streams the events of one resource.
func (s *ObservabilityService) WatchResourceEvents(
	req *pbv1.ResourceEventsRequest,
	stream pbv1.ObservabilityService_WatchResourceEventsServer,
) error {
	ctx := stream.Context()

	s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":   req.ClusterId,
		"namespace": req.Namespace,
		"kind":      req.Kind,
		"name":      req.Name,
	}).Info("Starting WatchResourceEvents stream")

	scopeEventsStream(ctx, req.ClusterId) // before the entry checks

	// Refuse resource access on a not-ready cluster (FailedPrecondition).
	if err := requireClusterReady(ctx, s.clusterManager, req.ClusterId); err != nil {
		return err
	}

	// Get the clientset for the cluster
	clientset, err := s.getClientset(ctx, req.ClusterId)
	if err != nil {
		return clientsetFailure(req.ClusterId, err)
	}

	// Create the watcher
	watcher := events.NewResourceWatcher(clientset, req.Namespace, nil, s.logger, s.eventsConfig, s.eventsRecorder)
	watcher.SetCredentialMayRotate(s.clusterManager.IsRemoteCluster(req.ClusterId))
	watcher.SetClientForAttempt(func(ctx context.Context) (*k8s.Clientset, error) {
		return s.getClientset(ctx, req.ClusterId)
	})

	// Function that sends events to the stream
	streamFunc := func(entry *pbv1.EventEntry) error {
		return stream.Send(entry)
	}

	// Start the watch
	if err := watcher.WatchResourceEvents(ctx, req, streamFunc); err != nil {
		if ctx.Err() != nil {
			// Context cancelled - normal completion
			return nil
		}
		s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": req.ClusterId,
			"error":   err.Error(),
		}).Error("WatchResourceEvents error")
		return k8sstatus.Errorf(err, req.ClusterId, "watch error: %v", err)
	}

	return nil
}

// WatchControllerEvents streams controller events with pod aggregation.
func (s *ObservabilityService) WatchControllerEvents(
	req *pbv1.ControllerEventsRequest,
	stream pbv1.ObservabilityService_WatchControllerEventsServer,
) error {
	ctx := stream.Context()

	s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":         req.ClusterId,
		"namespace":       req.Namespace,
		"controller_kind": req.ControllerKind,
		"controller_name": req.ControllerName,
		"include_pods":    req.IncludePods,
	}).Info("Starting WatchControllerEvents stream")

	scopeEventsStream(ctx, req.ClusterId) // before the entry checks

	// Refuse resource access on a not-ready cluster (FailedPrecondition).
	if err := requireClusterReady(ctx, s.clusterManager, req.ClusterId); err != nil {
		return err
	}

	// Get the clientset for the cluster
	clientset, err := s.getClientset(ctx, req.ClusterId)
	if err != nil {
		return clientsetFailure(req.ClusterId, err)
	}

	// Create the watcher
	watcher := events.NewControllerWatcher(clientset)
	watcher.SetClientForAttempt(func(ctx context.Context) (*k8s.Clientset, error) {
		return s.getClientset(ctx, req.ClusterId)
	}, s.eventsConfig.GetMaxAttemptsForAPI("CONTROLLER_EVENTS"))
	watcher.SetRetryPolicy(s.clusterManager.IsRemoteCluster(req.ClusterId), s.eventsConfig.ReconnectTimeout)

	// Function that sends events to the stream
	streamFunc := func(entry *pbv1.EventEntry) error {
		return stream.Send(entry)
	}

	// Start the watch
	if err := watcher.WatchControllerEvents(ctx, req, streamFunc); err != nil {
		if ctx.Err() != nil {
			// Context cancelled - normal completion
			return nil
		}
		s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": req.ClusterId,
			"error":   err.Error(),
		}).Error("WatchControllerEvents error")
		return k8sstatus.Errorf(err, req.ClusterId, "watch error: %v", err)
	}

	return nil
}

// WatchNamespaceEvents streams all events of a namespace, with filtering.
func (s *ObservabilityService) WatchNamespaceEvents(
	req *pbv1.NamespaceEventsRequest,
	stream pbv1.ObservabilityService_WatchNamespaceEventsServer,
) error {
	ctx := stream.Context()

	logFields := map[string]any{
		"cluster":        req.ClusterId,
		"namespace":      req.Namespace,
		"all_namespaces": req.AllNamespaces,
	}

	if req.Filter != nil {
		if len(req.Filter.Kinds) > 0 {
			logFields["filter_kinds"] = req.Filter.Kinds
		}
		if req.Filter.Type != "" {
			logFields["filter_type"] = req.Filter.Type
		}
	}

	s.logger.TypedWithFields(logpkg.LogTypeKubernetes, logFields).Info("Starting WatchNamespaceEvents stream")

	scopeEventsStream(ctx, req.ClusterId) // before the entry checks

	// Refuse resource access on a not-ready cluster (FailedPrecondition).
	if err := requireClusterReady(ctx, s.clusterManager, req.ClusterId); err != nil {
		return err
	}

	// Get the clientset for the cluster
	clientset, err := s.getClientset(ctx, req.ClusterId)
	if err != nil {
		return clientsetFailure(req.ClusterId, err)
	}

	// Create the watcher
	watcher := events.NewNamespaceWatcher(clientset, s.logger, s.eventsConfig, s.eventsRecorder)
	watcher.SetCredentialMayRotate(s.clusterManager.IsRemoteCluster(req.ClusterId))
	watcher.SetClientForAttempt(func(ctx context.Context) (*k8s.Clientset, error) {
		return s.getClientset(ctx, req.ClusterId)
	})

	// Function that sends events to the stream
	streamFunc := func(entry *pbv1.EventEntry) error {
		return stream.Send(entry)
	}

	// Start the watch
	if err := watcher.WatchNamespaceEvents(ctx, req, streamFunc); err != nil {
		if ctx.Err() != nil {
			// Context cancelled - normal completion
			return nil
		}
		s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": req.ClusterId,
			"error":   err.Error(),
		}).Error("WatchNamespaceEvents error")
		return k8sstatus.Errorf(err, req.ClusterId, "watch error: %v", err)
	}

	return nil
}

// getClientset returns the K8s clientset for the given cluster.
// It uses the NO TIMEOUT version for streaming operations (watch events).
func (s *ObservabilityService) getClientset(ctx context.Context, clusterID string) (*k8s.Clientset, error) {
	if clusterID == "" {
		return nil, fmt.Errorf("cluster_id is required")
	}

	// Get the clientset WITHOUT a timeout for streaming operations (with impersonation)
	// An events watch can run indefinitely
	clientset, err := s.clusterManager.GetCallerClientNoTimeout(ctx, clusterID)
	if err != nil {
		return nil, clientsetError(clusterID, err)
	}

	return clientset, nil
}

func clientsetError(clusterID string, err error) error {
	return fmt.Errorf("failed to get clientset for cluster %s: %w", clusterID, err)
}

// clientsetFailure is the status of an events stream whose clientset could not
// be built.
func clientsetFailure(clusterID string, err error) error {
	return k8sstatus.Errorf(err, clusterID, "failed to get clientset: %v", err)
}

// scopeEventsStream binds an events stream to its cluster in the StreamGate
// before the handler's gated clientset build. A stream closed by a
// visibility change answers what that build answers for a hidden cluster —
// the absent-context failure.
func scopeEventsStream(ctx context.Context, clusterID string) {
	clusteraccess.ScopeStream(ctx, clusterID, func() error {
		return clientsetFailure(clusterID, clientsetError(clusterID, kubernetes.NewAccessRefusedError(clusterID)))
	})
}
