// Package operations provides streaming progress reporting for bulk operations.
//
// ProgressStreamer provides helper methods for sending real-time updates
// to gRPC clients during long-running bulk operations (DELETE, LABEL).
//
// Memory efficiency:
// - Updates are sent immediately without buffering
// - No accumulation of all updates in memory
// - Stream-based approach allows handling large numbers of resources
//
// Error handling:
// - Graceful handling of stream errors
// - Logging of failed update sends
// - Continue-on-error approach (failed update doesn't abort operation)
package operations

import (
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// BulkActionStream represents a gRPC streaming interface for sending bulk action updates.
// This interface abstracts the generated gRPC server stream for testing purposes.
type BulkActionStream interface {
	Send(*pbv1.BulkActionUpdate) error
}

// ProgressStreamer handles streaming progress updates for bulk operations.
// It provides helper methods for sending target status updates and job summaries.
type ProgressStreamer struct {
	stream BulkActionStream
	logger *logpkg.Logger
}

// NewProgressStreamer creates a new progress streamer for bulk operations.
//
// Parameters:
//   - stream: gRPC stream for sending updates
//   - logger: Structured logger for error logging
func NewProgressStreamer(stream BulkActionStream, logger *logpkg.Logger) *ProgressStreamer {
	return &ProgressStreamer{
		stream: stream,
		logger: logger,
	}
}

// SendTargetStatus sends a status update for a single resource in bulk operation.
// This method is called for each resource to provide real-time progress updates.
//
// Parameters:
//   - resourceName: Name of the Kubernetes resource
//   - status: Current status (PENDING, IN_PROGRESS, SUCCESS, FAILED)
//   - errorMsg: Error message (empty if status is not FAILED)
//
// Returns:
//   - error: Error if send fails (caller may choose to continue or abort)
//
// Memory efficiency:
// - Updates are sent immediately without accumulation
// - Small memory footprint per update (~100 bytes)
//
// Error handling:
// - Logs errors but doesn't panic
// - Caller decides whether to abort operation on send failure
func (ps *ProgressStreamer) SendTargetStatus(
	resourceName string,
	status pbv1.TargetStatusUpdate_Status,
	errorMsg string,
) error {
	update := &pbv1.BulkActionUpdate{
		Update: &pbv1.BulkActionUpdate_TargetStatus{
			TargetStatus: &pbv1.TargetStatusUpdate{
				ResourceName: resourceName,
				Status:       status,
				ErrorMessage: errorMsg,
				Timestamp:    timestamppb.Now(),
			},
		},
	}

	err := ps.stream.Send(update)
	if err != nil {
		ps.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"resource_name": resourceName,
			"status":        status.String(),
			"error":         err.Error(),
		}).Error("Failed to send target status update")
		return err
	}

	ps.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"resource_name": resourceName,
		"status":        status.String(),
	}).Debug("Sent target status update")

	return nil
}

// SendJobSummary sends a final summary of the bulk operation.
// This should be called once after all resources have been processed.
//
// Parameters:
//   - totalTargets: Total number of resources targeted by the operation
//   - successful: Number of successfully processed resources
//   - failed: Number of failed resources
//   - startedAt: Time when operation started
//   - failedTargets: Names of resources that failed (for debugging)
//
// Returns:
//   - error: Error if send fails
//
// The summary provides:
// - Success rate (successful/total)
// - Duration of operation (completedAt - startedAt)
// - List of failed resource names for debugging
func (ps *ProgressStreamer) SendJobSummary(
	totalTargets int32,
	successful int32,
	failed int32,
	startedAt time.Time,
	failedTargets []string,
) error {
	summary := &pbv1.BulkActionUpdate{
		Update: &pbv1.BulkActionUpdate_Summary{
			Summary: &pbv1.JobSummary{
				TotalTargets:  totalTargets,
				Successful:    successful,
				Failed:        failed,
				StartedAt:     timestamppb.New(startedAt),
				CompletedAt:   timestamppb.Now(),
				FailedTargets: failedTargets,
			},
		},
	}

	err := ps.stream.Send(summary)
	if err != nil {
		ps.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"total_targets": totalTargets,
			"successful":    successful,
			"failed":        failed,
			"error":         err.Error(),
		}).Error("Failed to send job summary")
		return err
	}

	duration := time.Since(startedAt)
	ps.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"total_targets": totalTargets,
		"successful":    successful,
		"failed":        failed,
		"duration_ms":   duration.Milliseconds(),
	}).Info("Sent job summary")

	return nil
}
