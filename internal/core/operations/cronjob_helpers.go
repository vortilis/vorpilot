// Package operations - cronjob_helpers.go
//
// Shared helpers used by all CronJob action implementations:
//   - sendCronJobUpdate: emit a CronJobStatusUpdate on the stream (PENDING/
//     IN_PROGRESS/SUCCESS/FAILED). Send failures are logged but non-fatal.
//   - getTargetCronJobs: resolve label/field/names selectors to a list of
//     CronJob names (shared by SUSPEND/RESUME/TRIGGER)
//   - getCronJobGVR: canonical GroupVersionResource for batch/v1 CronJobs
package operations

import (
	"context"
	"fmt"

	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// sendCronJobUpdate sends a status update for a single CronJob to the stream.
//
// Parameters:
//   - stream: Server stream for sending updates
//   - name: CronJob name
//   - status: Operation status (PENDING, IN_PROGRESS, SUCCESS, FAILED)
//   - errorMsg: Error message (only for FAILED status)
//
// This is a helper method that handles the boilerplate of creating and
// sending CronJobStatusUpdate messages. Errors during send are logged
// but don't interrupt the operation.
func (ch *CronJobHandler) sendCronJobUpdate(
	stream pbv1.ActionService_ExecuteCronJobActionServer,
	name string,
	status pbv1.CronJobStatusUpdate_Status,
	errorMsg string,
) {
	update := &pbv1.CronJobStatusUpdate{
		CronjobName: name,
		Status:      status,
		Timestamp:   timestamppb.Now(),
	}

	if errorMsg != "" {
		update.ErrorMessage = errorMsg
	}

	if err := stream.Send(&pbv1.CronJobActionUpdate{
		Update: &pbv1.CronJobActionUpdate_CronjobStatus{
			CronjobStatus: update,
		},
	}); err != nil {
		ch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cronjob_name": name,
			"error":        err.Error(),
		}).Warn("Failed to send CronJob status update")
	}
}

// getTargetCronJobs resolves target selector to list of CronJob names.
//
// Parameters:
//   - ctx: Request context for cancellation and timeout support
//   - client: Dynamic Kubernetes client
//   - req: CronJobActionRequest with target selector
//
// Returns:
//   - []string: List of CronJob names matching selector
//   - error: Error if selector resolution fails
//
// Supports three selector types:
//   - label_selector: Kubernetes label selector (e.g., "type=backup,env=prod")
//   - field_selector: Kubernetes field selector (future use)
//   - names: Explicit list of CronJob names
//
// Error handling:
//   - Empty selector: Returns error
//   - Invalid selector: Returns Kubernetes API error
//   - No matches: Returns empty list (caller handles NotFound)
func (ch *CronJobHandler) getTargetCronJobs(
	ctx context.Context,
	client dynamic.Interface,
	req *pbv1.CronJobActionRequest,
) ([]string, error) {
	var selection targetSelection
	switch selector := req.TargetSelector.(type) {
	case *pbv1.CronJobActionRequest_LabelSelector:
		selection = targetSelection{kind: targetByLabel, selector: selector.LabelSelector}
	case *pbv1.CronJobActionRequest_FieldSelector:
		selection = targetSelection{kind: targetByField, selector: selector.FieldSelector}
	case *pbv1.CronJobActionRequest_Names:
		if selector.Names != nil {
			selection = targetSelection{kind: targetByName, names: selector.Names.Names}
		} else {
			selection = targetSelection{kind: targetByName}
		}
	default:
		return nil, fmt.Errorf("no target selector provided")
	}
	return resolveTargetNames(ctx, client, ch.getCronJobGVR(), req.Namespace, "cronjobs", selection)
}

// getCronJobGVR returns the GroupVersionResource for CronJobs.
//
// Returns:
//   - schema.GroupVersionResource: batch/v1 CronJobs
//
// CronJobs are in batch/v1 API group (GA since Kubernetes 1.21).
func (ch *CronJobHandler) getCronJobGVR() schema.GroupVersionResource {
	return schema.GroupVersionResource{
		Group:    "batch",
		Version:  "v1",
		Resource: "cronjobs",
	}
}
