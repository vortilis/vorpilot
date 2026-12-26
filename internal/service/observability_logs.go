// Package service - observability_logs.go
//
// Log-streaming handlers for ObservabilityService:
//   - WatchPodLogs: streams logs from a single pod (optional container
//     selector), with client-disconnect drain to preserve ERROR/RECONNECTED
//     events in flight
//   - WatchControllerLogs: multiplexed log stream across all pods of a
//     controller (Deployment/StatefulSet/DaemonSet/Job/CronJob)
//
// Plus config-mappers:
// - buildStreamConfig: PodLogsRequest → logs.StreamConfig
// - buildControllerStreamConfig: ControllerLogsRequest → logs.ControllerStreamConfig
//
// Both handlers honor req.Options.TimeoutSeconds (0 = no timeout, long-
// running streams) and use GetCallerClientNoTimeout so the HTTP
// layer doesn't impose its own deadline. Both scope their stream to the
// cluster in the StreamGate before the gated client build.
//
// Pure conversion helpers (LogLine → LogEntry, PodPhase/EventType/
// ErrorCode/PodLifecycle mappers) live in observability_logs_convert.go.
package service

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	k8s "k8s.io/client-go/kubernetes"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/core/logs"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// WatchPodLogs streams logs from one pod.
func (s *ObservabilityService) WatchPodLogs(
	req *pbv1.PodLogsRequest,
	stream pbv1.ObservabilityService_WatchPodLogsServer,
) error {
	ctx := stream.Context()
	if err := validatePodLogsRequest(req); err != nil {
		return err
	}

	// Scoped before the gated client build below (the entry check).
	scopeLogStream(ctx, req.ClusterId, "get logs client")

	// Refuse resource access on a not-ready cluster (FailedPrecondition).
	if err := requireClusterReady(ctx, s.clusterManager, req.ClusterId); err != nil {
		return err
	}

	s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster":   req.ClusterId,
		"namespace": req.Namespace,
		"pod":       req.PodName,
		"container": req.Container,
	}).Info("Starting WatchPodLogs stream")

	// DEBUG: log the received options
	if req.Options != nil {
		s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"tail_lines": req.Options.TailLines,
			"follow":     req.Options.Follow,
			"timestamps": req.Options.Timestamps,
			"previous":   req.Options.Previous,
		}).Debug("Log options received")
	} else {
		s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"options": "nil",
		}).Debug("No log options provided")
	}

	streamCtx, cancel := logStreamContext(ctx, req.Options)
	if req.Options != nil && req.Options.TimeoutSeconds > 0 {
		s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"timeout_seconds": req.Options.TimeoutSeconds,
		}).Debug("Using custom timeout for log stream")
	}
	defer cancel()

	// Get the K8s client for the cluster WITHOUT a timeout at the HTTP level
	// The timeout is controlled through the context above
	client, err := s.clusterManager.GetCallerClientNoTimeout(ctx, req.ClusterId)
	if err != nil {
		return logStreamFailure(err, "get logs client", req.ClusterId)
	}

	// Build the streaming config (uses streamCtx, which carries the timeout)
	config := s.buildStreamConfig(req, client, streamCtx)
	config.ClientForAttempt = s.logsClientForCluster(req.ClusterId)
	config.PodClient = s.podClientForCluster(req.ClusterId)

	// Start streaming
	logStream, err := s.podLogger.StreamLogs(streamCtx, config)
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": req.ClusterId,
			"pod":     req.PodName,
			"error":   err.Error(),
		}).Error("Failed to start log stream")
		return logStreamFailure(err, "start pod log stream", req.ClusterId)
	}
	defer logStream.Close()

	return forwardWithin(stream, logSendTimeout, func(sender *logSender) error {
		return s.forwardPodLogs(streamCtx, req, sender, logStream)
	})
}

// logStreamFailure is a log stream's startup failure with its k8sstatus code.
// A direct cluster that rejected Scout's credentials says so in the text
// (k8sstatus.ClusterCredentialsRejected): its FailedPrecondition is final for
// the client, while a cluster not ready yet, with the same code, is retried.
func logStreamFailure(err error, operation, clusterID string) error {
	if k8sstatus.CredentialsRejected(err, clusterID) {
		return status.Errorf(codes.FailedPrecondition, "failed to %s: %s: %v",
			operation, k8sstatus.ClusterCredentialsRejected, err)
	}
	return k8sstatus.Errorf(err, clusterID, "failed to %s: %v", operation, err)
}

// scopeLogStream binds a log stream to its cluster in the StreamGate.
// A stream closed by a visibility change answers what the gated client build
// of operation answers for a hidden cluster — the absent-context failure.
func scopeLogStream(ctx context.Context, clusterID, operation string) {
	clusteraccess.ScopeStream(ctx, clusterID, func() error {
		return logStreamFailure(kubernetes.NewAccessRefusedError(clusterID), operation, clusterID)
	})
}

func validatePodLogsRequest(req *pbv1.PodLogsRequest) error {
	if req.ClusterId == "" {
		return status.Error(codes.InvalidArgument, "cluster_id is required")
	}
	if req.Namespace == "" {
		return status.Error(codes.InvalidArgument, "namespace is required")
	}
	if req.PodName == "" {
		return status.Error(codes.InvalidArgument, "pod_name is required")
	}
	return nil
}

func logStreamContext(ctx context.Context, options *pbv1.LogOptions) (context.Context, context.CancelFunc) {
	if options != nil && options.TimeoutSeconds > 0 {
		return context.WithTimeout(ctx, time.Duration(options.TimeoutSeconds)*time.Second)
	}
	return ctx, func() {}
}

func (s *ObservabilityService) forwardPodLogs(
	streamCtx context.Context,
	req *pbv1.PodLogsRequest,
	stream *logSender,
	logStream *logs.LogStream,
) error {
	for {
		select {
		case <-streamCtx.Done():
			s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster": req.ClusterId,
				"pod":     req.PodName,
			}).Info("Log stream cancelled, draining pending events")
			return s.drainPodLogs(streamCtx, req, stream, logStream)

		case line, ok := <-logStream.Output:
			if !ok {
				return streamCtx.Err() // nil when the logs have ended by themselves
			}
			if err := stream.Send(s.logLineToProtobuf(line)); err != nil {
				s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
					"cluster": req.ClusterId,
					"pod":     req.PodName,
					"error":   err.Error(),
				}).Error("Failed to send log entry")
				return status.Errorf(codes.Internal, "failed to send log entry: %v", err)
			}
			if line.EventType == logs.EventTypeClosed && line.ErrorCode == logs.ErrorCodeTimeout {
				// One container was given up while the cluster did not answer. The
				// others may go on for days, and the client opens a stream again
				// only after its end.
				return status.Error(codes.Unavailable, line.ErrorMessage)
			}
		}
	}
}

func (s *ObservabilityService) drainPodLogs(
	streamCtx context.Context,
	req *pbv1.PodLogsRequest,
	stream *logSender,
	logStream *logs.LogStream,
) error {
	drained := 0
	for {
		select {
		case line, ok := <-logStream.Output:
			if !ok {
				s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
					"cluster": req.ClusterId, "drained": drained,
				}).Info("Output channel closed during drain")
				return streamCtx.Err()
			}
			entry := s.logLineToProtobuf(line)
			s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"event_type": entry.EventType.String(),
			}).Info("Draining event")
			if err := stream.Send(entry); err != nil {
				s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
					"error": err.Error(),
				}).Warn("Failed to send event during drain")
				return streamCtx.Err()
			}
			drained++
		default:
			s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"drained": drained,
			}).Info("Drain complete, no more pending events")
			return streamCtx.Err()
		}
	}
}

// WatchControllerLogs streams logs from all pods of a controller.
func (s *ObservabilityService) WatchControllerLogs(
	req *pbv1.ControllerLogsRequest,
	stream pbv1.ObservabilityService_WatchControllerLogsServer,
) error {
	ctx := stream.Context()
	if err := validateControllerLogsRequest(req); err != nil {
		return err
	}

	// Scoped before the gated client build below (the entry check).
	scopeLogStream(ctx, req.ClusterId, "get controller logs client")

	s.logControllerWatchStart(req)

	streamCtx, cancel := logStreamContext(ctx, req.Options)
	if req.Options != nil && req.Options.TimeoutSeconds > 0 {
		s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"timeout_seconds": req.Options.TimeoutSeconds,
		}).Debug("Using custom timeout for controller log stream")
	}
	defer cancel()

	client, err := s.clusterManager.GetCallerClientNoTimeout(ctx, req.ClusterId)
	if err != nil {
		return logStreamFailure(err, "get controller logs client", req.ClusterId)
	}

	config := s.buildControllerStreamConfig(req, client, streamCtx)
	config.ClientForAttempt = s.logsClientForCluster(req.ClusterId)
	config.LogOptions.ClientForAttempt = config.ClientForAttempt
	config.LogOptions.PodClient = s.podClientForCluster(req.ClusterId)

	multiStream, err := s.controllerLogger.StreamLogs(streamCtx, config)
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster":    req.ClusterId,
			"controller": req.ControllerName,
			"error":      err.Error(),
		}).Error("Failed to start controller log stream")
		return logStreamFailure(err, "start controller log stream", req.ClusterId)
	}
	defer multiStream.Close()
	return forwardWithin(stream, logSendTimeout, func(sender *logSender) error {
		return s.forwardControllerLogs(streamCtx, req, sender, multiStream)
	})
}

func (s *ObservabilityService) forwardControllerLogs(
	streamCtx context.Context,
	req *pbv1.ControllerLogsRequest,
	stream *logSender,
	multiStream *logs.MultiLogStream,
) error {
	for {
		select {
		case <-streamCtx.Done():
			s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"cluster":    req.ClusterId,
				"controller": req.ControllerName,
			}).Info("Controller log stream cancelled (timeout or client disconnect)")
			return streamCtx.Err()

		case line, ok := <-multiStream.Output:
			if !ok {
				return streamCtx.Err() // nil when the logs have ended by themselves
			}
			if err := s.sendControllerLogLine(stream, line, req.ClusterId); err != nil {
				return err
			}

		case err := <-multiStream.Error:
			return logStreamFailure(err, "watch controller pods", req.ClusterId)
		}
	}
}

func (s *ObservabilityService) sendControllerLogLine(
	stream *logSender,
	line *logs.LogLine,
	clusterID string,
) error {
	if err := stream.Send(s.logLineToProtobuf(line)); err != nil {
		return status.Errorf(codes.Internal, "failed to send log entry: %v", err)
	}
	if line.EventType != logs.EventTypeClosed {
		return nil
	}
	switch line.ErrorCode {
	case logs.ErrorCodeTimeout, logs.ErrorCodeStreamInterrupted:
		return status.Errorf(codes.Unavailable, "controller pod %s log stream ended: %s", line.PodName, line.ErrorMessage)
	case logs.ErrorCodeAuthenticationFailed:
		// The cluster rejected Scout's credentials, not the caller's session.
		return status.Errorf(k8sstatus.UnauthorizedCode(clusterID), "controller pod %s log access failed: %s", line.PodName, line.ErrorMessage)
	case logs.ErrorCodePermissionDenied:
		return status.Errorf(codes.PermissionDenied, "controller pod %s log access denied: %s", line.PodName, line.ErrorMessage)
	default:
		return nil // One pod ended normally; other pods may continue streaming.
	}
}

func (s *ObservabilityService) logsClientForCluster(clusterID string) func(context.Context) (k8s.Interface, error) {
	return func(ctx context.Context) (k8s.Interface, error) {
		return s.clusterManager.GetCallerClientNoTimeout(ctx, clusterID)
	}
}

// podClientForCluster is for the short requests of a pod: with a timeout the
// connection is shared, without one every client opens its own.
func (s *ObservabilityService) podClientForCluster(clusterID string) func(context.Context) (k8s.Interface, error) {
	return func(ctx context.Context) (k8s.Interface, error) {
		return s.clusterManager.GetCallerClientWithTimeout(ctx, clusterID, 10*time.Second)
	}
}

func (s *ObservabilityService) logControllerWatchStart(req *pbv1.ControllerLogsRequest) {
	s.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": req.ClusterId, "namespace": req.Namespace,
		"controller_type": req.ControllerType, "controller_name": req.ControllerName,
	}).Info("Starting WatchControllerLogs stream")
}

func validateControllerLogsRequest(req *pbv1.ControllerLogsRequest) error {
	if req.ClusterId == "" {
		return status.Error(codes.InvalidArgument, "cluster_id is required")
	}
	if req.Namespace == "" {
		return status.Error(codes.InvalidArgument, "namespace is required")
	}
	if req.ControllerType == "" {
		return status.Error(codes.InvalidArgument, "controller_type is required")
	}
	if req.ControllerName == "" {
		return status.Error(codes.InvalidArgument, "controller_name is required")
	}
	return nil
}

// buildStreamConfig creates a StreamConfig from the protobuf request.
func (s *ObservabilityService) buildStreamConfig(
	req *pbv1.PodLogsRequest,
	client k8s.Interface,
	ctx context.Context,
) logs.StreamConfig {
	config := logs.StreamConfig{
		Client:              client,
		CredentialMayRotate: s.clusterManager.IsRemoteCluster(req.ClusterId),
		ClusterID:           req.ClusterId,
		Namespace:           req.Namespace,
		PodName:             req.PodName,
		Container:           req.Container,
		Follow:              true,
		Context:             ctx,
	}

	if req.Options != nil {
		config.TailLines = int64(req.Options.TailLines)
		config.Follow = req.Options.Follow
		config.Previous = req.Options.Previous
		config.IncludePrevious = req.Options.IncludePrevious // smart-previous lane (pod entry point)

		if req.Options.SinceTime != nil {
			t := req.Options.SinceTime.AsTime()
			config.SinceTime = &t
		}

		if req.Options.SinceSeconds > 0 {
			config.SinceSeconds = &req.Options.SinceSeconds
		}

		if req.Options.LimitBytes > 0 {
			config.LimitBytes = &req.Options.LimitBytes
		}
	}

	return config
}

// buildControllerStreamConfig creates a ControllerStreamConfig from the protobuf request.
func (s *ObservabilityService) buildControllerStreamConfig(
	req *pbv1.ControllerLogsRequest,
	client k8s.Interface,
	ctx context.Context,
) logs.ControllerStreamConfig {
	// Base log options
	logOptions := logs.StreamConfig{
		Client:              client,
		CredentialMayRotate: s.clusterManager.IsRemoteCluster(req.ClusterId),
		ClusterID:           req.ClusterId,
		Namespace:           req.Namespace,
		Follow:              true,
		Context:             ctx,
	}

	if req.Options != nil {
		logOptions.TailLines = int64(req.Options.TailLines)
		logOptions.Follow = req.Options.Follow
		logOptions.Previous = req.Options.Previous
		logOptions.IncludePrevious = req.Options.IncludePrevious // smart-previous lane (controller entry point)

		if req.Options.SinceTime != nil {
			t := req.Options.SinceTime.AsTime()
			logOptions.SinceTime = &t
		}

		if req.Options.SinceSeconds > 0 {
			logOptions.SinceSeconds = &req.Options.SinceSeconds
		}

		if req.Options.LimitBytes > 0 {
			logOptions.LimitBytes = &req.Options.LimitBytes
		}
	}

	config := logs.ControllerStreamConfig{
		Client:              client,
		CredentialMayRotate: logOptions.CredentialMayRotate,
		ClusterID:           req.ClusterId,
		Namespace:           req.Namespace,
		ControllerType:      req.ControllerType,
		ControllerName:      req.ControllerName,
		LogOptions:          logOptions,
		PodNameFilter:       req.PodNameFilter,
		ContainerFilter:     req.ContainerFilter,
		IncludeTerminated:   req.IncludeTerminated,
		Context:             ctx,
		// PodWatcherResyncPeriod: 0 = use default 30s
		// TODO: Pass from s.config.Lifecycle.ControllerLogs.PodWatcherResyncPeriod when config is added to ObservabilityService
	}

	return config
}
