// Package service - observability_logs_convert.go
//
// Pure conversion helpers between internal logs types and protobuf. No
// K8s clients, no streaming logic — just value mapping. Kept separate
// from handlers so they can be unit-tested in isolation.
//
//   - logLineToProtobuf: logs.LogLine → pbv1.LogEntry
//   - convertPodPhase: K8s PodPhase (stringly-typed) → pbv1.PodPhase enum
//   - convertEventType: logs.EventType → pbv1.LogEntry_EventType (includes
//     controller-specific events: POD_ADDED, POD_REMOVED, CONTROLLER_DELETED,
//     and GAP: lines are missing at this place)
//   - convertPodLifecycle: logs.PodLifecycleInfo → pbv1.PodLifecycleInfo
//   - convertErrorCodeForLogs: logs.ErrorCode → pbv1.ErrorCode, extending
//     the generic metrics-codes mapping with log-streaming codes (6-12)
package service

import (
	"google.golang.org/protobuf/types/known/timestamppb"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/logs"
)

// logLineToProtobuf converts the internal LogLine to protobuf.
func (s *ObservabilityService) logLineToProtobuf(line *logs.LogLine) *pbv1.LogEntry {
	return &pbv1.LogEntry{
		Timestamp:        timestamppb.New(line.Timestamp),
		PodName:          line.PodName,
		ContainerName:    line.ContainerName,
		Namespace:        line.Namespace,
		Message:          line.Message,
		Stream:           line.Stream,
		NodeName:         line.NodeName,
		PodPhase:         s.convertPodPhase(line.PodPhase),
		StreamClosed:     line.StreamClosed,                       // EXISTING
		ErrorMessage:     line.ErrorMessage,                       // EXISTING
		EventType:        convertEventType(line.EventType),        // NEW
		ErrorCode:        convertErrorCodeForLogs(line.ErrorCode), // NEW
		ReconnectAttempt: line.ReconnectAttempt,                   // NEW
		LinesMissed:      line.LinesMissed,                        // NEW
		PodLifecycle:     convertPodLifecycle(line.PodLifecycle),  // NEW (2025-11-24)
		FromPrevious:     line.FromPrevious,                       // NEW: previous-instance provenance
		Resumed:          line.Resumed,
	}
}

// convertPodPhase converts the K8s PodPhase to the protobuf enum.
func (s *ObservabilityService) convertPodPhase(phase interface{}) pbv1.PodPhase {
	// Use a type assertion for the conversion
	switch phase {
	case "Pending":
		return pbv1.PodPhase_POD_PHASE_PENDING
	case "Running":
		return pbv1.PodPhase_POD_PHASE_RUNNING
	case "Succeeded":
		return pbv1.PodPhase_POD_PHASE_SUCCEEDED
	case "Failed":
		return pbv1.PodPhase_POD_PHASE_FAILED
	default:
		return pbv1.PodPhase_POD_PHASE_UNKNOWN
	}
}

// convertEventType converts the internal EventType to protobuf.
func convertEventType(eventType logs.EventType) pbv1.LogEntry_EventType {
	switch eventType {
	case logs.EventTypeLog:
		return pbv1.LogEntry_EVENT_TYPE_LOG
	case logs.EventTypeError:
		return pbv1.LogEntry_EVENT_TYPE_ERROR
	case logs.EventTypeReconnected:
		return pbv1.LogEntry_EVENT_TYPE_RECONNECTED
	case logs.EventTypeClosed:
		return pbv1.LogEntry_EVENT_TYPE_CLOSED
	// Controller-specific events (added 2025-11-24)
	case logs.EventTypePodAdded:
		return pbv1.LogEntry_EVENT_TYPE_POD_ADDED
	case logs.EventTypePodRemoved:
		return pbv1.LogEntry_EVENT_TYPE_POD_REMOVED
	case logs.EventTypeControllerDeleted:
		return pbv1.LogEntry_EVENT_TYPE_CONTROLLER_DELETED
	case logs.EventTypeGap:
		return pbv1.LogEntry_EVENT_TYPE_GAP
	default:
		return pbv1.LogEntry_EVENT_TYPE_LOG
	}
}

// convertPodLifecycle converts the internal PodLifecycleInfo to protobuf.
func convertPodLifecycle(info *logs.PodLifecycleInfo) *pbv1.PodLifecycleInfo {
	if info == nil {
		return nil
	}

	return &pbv1.PodLifecycleInfo{
		PodName:   info.PodName,
		Reason:    info.Reason,
		TotalPods: info.TotalPods,
		Timestamp: timestamppb.New(info.Timestamp),
	}
}

// convertErrorCodeForLogs converts the internal ErrorCode to protobuf.
// It extends the existing convertErrorCodeToProto with the log streaming codes.
func convertErrorCodeForLogs(code logs.ErrorCode) pbv1.ErrorCode {
	switch code {
	// Metrics codes (0-5) - reuse the existing logic
	case 0:
		return pbv1.ErrorCode_ERROR_CODE_UNSPECIFIED
	case 4:
		return pbv1.ErrorCode_ERROR_CODE_AUTHENTICATION_FAILED
	case 5:
		return pbv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED

	// Log streaming codes (6-12)
	case logs.ErrorCodePodNotFound:
		return pbv1.ErrorCode_ERROR_CODE_POD_NOT_FOUND
	case logs.ErrorCodePodDeleted:
		return pbv1.ErrorCode_ERROR_CODE_POD_DELETED
	case logs.ErrorCodeContainerNotFound:
		return pbv1.ErrorCode_ERROR_CODE_CONTAINER_NOT_FOUND
	case logs.ErrorCodeContainerTerminated:
		return pbv1.ErrorCode_ERROR_CODE_CONTAINER_TERMINATED
	case logs.ErrorCodeContainerWaiting:
		return pbv1.ErrorCode_ERROR_CODE_CONTAINER_WAITING
	case logs.ErrorCodeStreamInterrupted:
		return pbv1.ErrorCode_ERROR_CODE_STREAM_INTERRUPTED
	case logs.ErrorCodeTimeout:
		return pbv1.ErrorCode_ERROR_CODE_TIMEOUT
	default:
		return pbv1.ErrorCode_ERROR_CODE_UNSPECIFIED
	}
}
