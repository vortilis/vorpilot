// Package operations - cronjob_suspend.go
//
// SUSPEND/RESUME action implementations for CronJobHandler.
//
// Both actions are one merge patch each — spec.suspend = true/false together
// with the vortilis.com/suspended mark, which tells a CronJob suspended here
// (by this action or by namespace Suspend: namespace Resume brings both back)
// from one its owner suspended in its manifest — and share:
//   - continue-on-error over resolved CronJob names, a few at a time through
//     runBulk (bulk_runner.go); a cancelled caller or a cluster failure stops
//     the operation without a summary (bulkInterrupted)
//   - identical streaming update pattern (PENDING → IN_PROGRESS → SUCCESS/FAILED)
//   - JobSummary emission at end
//
// patchSuspend is the low-level primitive used by both actions (atomic patch,
// idempotent).
package operations

import (
	"context"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// executeSuspend performs SUSPEND operation on target CronJobs.
//
// Parameters:
//   - ctx: Request context for cancellation and timeout support
//   - req: CronJobActionRequest with target selector
//   - stream: Server stream for progress updates
//
// Returns:
//   - error: gRPC error if operation fails completely
//
// Behavior:
//   - Resolves target selector to list of CronJob names
//   - Suspends a few CronJobs at a time, one merge patch each (runBulk)
//   - Sends PENDING → IN_PROGRESS → SUCCESS/FAILED updates for each CronJob
//   - Continue-on-error: one CronJob failure doesn't stop others
//   - Idempotent: suspending already suspended CronJob = success (no-op)
//   - Sends final JobSummary with statistics
//
// Error handling:
//   - NotFound: No CronJobs match selector → gRPC NotFound
//   - CronJob-specific errors: Sent as FAILED status, operation continues
func (ch *CronJobHandler) executeSuspend(
	ctx context.Context,
	req *pbv1.CronJobActionRequest,
	stream pbv1.ActionService_ExecuteCronJobActionServer,
) error {
	return ch.executeSuspendState(ctx, req, stream, cronJobSuspendOperation{
		action:         "SUSPEND",
		suspend:        true,
		failureMessage: "Failed to suspend CronJob",
		successMessage: "CronJob suspended successfully",
	})
}

type cronJobSuspendOperation struct {
	action         string
	suspend        bool
	failureMessage string
	successMessage string
}

func (ch *CronJobHandler) executeSuspendState(
	ctx context.Context,
	req *pbv1.CronJobActionRequest,
	stream pbv1.ActionService_ExecuteCronJobActionServer,
	operation cronJobSuspendOperation,
) error {
	startTime := time.Now()

	// Get dynamic client
	// The operation's own client and request rate (bulk_runner.go)
	client, cleanup, err := ch.handler.bulkDynamicClient(ctx, req.ClusterId)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to get dynamic client: %v", err)
	}
	defer cleanup()

	// Resolve target selector to CronJob names
	cronJobNames, err := ch.getTargetCronJobs(ctx, client, req)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to resolve target CronJobs: %v", err)
	}

	total := len(cronJobNames)
	if total == 0 {
		return status.Error(codes.NotFound, "no cronjobs matched selector")
	}

	ch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":    req.ClusterId,
		"namespace":     req.Namespace,
		"action":        operation.action,
		"cronjob_count": total,
	}).Info("Starting " + operation.action + " operation")

	run := ch.applySuspendState(ctx, client, req, stream, cronJobNames, operation)
	if err := bulkInterrupted(ctx, ch.logger, req.ClusterId, strings.ToLower(operation.action), total,
		run.notStarted, run.stopped); err != nil {
		return err
	}
	successful, failed := run.successful, run.failed

	// Send final summary
	summary := &pbv1.JobSummary{
		TotalTargets:  int32(total),
		Successful:    int32(successful),
		Failed:        int32(failed),
		FailedTargets: run.failedTargets,
		StartedAt:     timestamppb.New(startTime),
		CompletedAt:   timestamppb.Now(),
	}

	if err := stream.Send(&pbv1.CronJobActionUpdate{
		Update: &pbv1.CronJobActionUpdate_Summary{Summary: summary},
	}); err != nil {
		return status.Errorf(codes.Internal, "failed to send summary: %v", err)
	}

	duration := time.Since(startTime)
	ch.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": req.ClusterId,
		"namespace":  req.Namespace,
		"action":     operation.action,
		"total":      total,
		"successful": successful,
		"failed":     failed,
		"duration":   duration.String(),
	}).Info(operation.action + " operation completed")

	return nil
}

func (ch *CronJobHandler) applySuspendState(
	ctx context.Context,
	client dynamic.Interface,
	req *pbv1.CronJobActionRequest,
	stream pbv1.ActionService_ExecuteCronJobActionServer,
	cronJobNames []string,
	operation cronJobSuspendOperation,
) (run cronJobRunResult) {
	// A few CronJobs at a time through runBulk (bulk_runner.go): no new one
	// after the caller cancels or a cluster failure stops the operation.
	run.notStarted, run.stopped = runBulk(ctx, cronJobNames, ch.handler.bulk.workerCount(),
		func(ctx context.Context, cronJobName string) (struct{}, error) {
			return struct{}{}, ch.patchSuspend(ctx, client, req.Namespace, cronJobName, operation.suspend)
		},
		bulkHooks[struct{}]{
			stops: func(err error) bool { return clusterFailure(err, req.ClusterId) },
			begin: func(cronJobName string) {
				ch.sendCronJobUpdate(stream, cronJobName, pbv1.CronJobStatusUpdate_PENDING, "")
				ch.sendCronJobUpdate(stream, cronJobName, pbv1.CronJobStatusUpdate_IN_PROGRESS, "")
			},
			end: func(cronJobName string, _ struct{}, err error) {
				fields := map[string]any{
					"cluster_id":   req.ClusterId,
					"namespace":    req.Namespace,
					"cronjob_name": cronJobName,
				}
				if err != nil {
					fields["error"] = err.Error()
					ch.logger.TypedWithFields(logpkg.LogTypeKubernetes, fields).Error(operation.failureMessage)
					ch.sendCronJobUpdate(stream, cronJobName, pbv1.CronJobStatusUpdate_FAILED, err.Error())
					run.failed++
					run.failedTargets = append(run.failedTargets, cronJobName)
					return // Continue-on-error
				}
				ch.logger.TypedWithFields(logpkg.LogTypeKubernetes, fields).Info(operation.successMessage)
				ch.sendCronJobUpdate(stream, cronJobName, pbv1.CronJobStatusUpdate_SUCCESS, "")
				run.successful++
			},
		})
	return run
}

// cronJobRunResult counts one CronJob bulk run; notStarted are the CronJobs
// left untouched by a cancelled caller or by stopped, the cluster failure
// that ended the operation (clusterFailure).
type cronJobRunResult struct {
	successful, failed, notStarted int
	failedTargets                  []string
	stopped                        error
}

// executeResume performs RESUME operation on target CronJobs.
//
// Parameters:
//   - ctx: Request context for cancellation and timeout support
//   - req: CronJobActionRequest with target selector
//   - stream: Server stream for progress updates
//
// Returns:
//   - error: gRPC error if operation fails completely
//
// Behavior:
//   - Resolves target selector to list of CronJob names
//   - Resumes a few CronJobs at a time, one merge patch each (runBulk)
//   - Sends PENDING → IN_PROGRESS → SUCCESS/FAILED updates for each CronJob
//   - Continue-on-error: one CronJob failure doesn't stop others
//   - Idempotent: resuming already running CronJob = success (no-op)
//   - Sends final JobSummary with statistics
//
// Error handling:
//   - NotFound: No CronJobs match selector → gRPC NotFound
//   - CronJob-specific errors: Sent as FAILED status, operation continues
func (ch *CronJobHandler) executeResume(
	ctx context.Context,
	req *pbv1.CronJobActionRequest,
	stream pbv1.ActionService_ExecuteCronJobActionServer,
) error {
	return ch.executeSuspendState(ctx, req, stream, cronJobSuspendOperation{
		action:         "RESUME",
		suspend:        false,
		failureMessage: "Failed to resume CronJob",
		successMessage: "CronJob resumed successfully",
	})
}

// patchSuspend sets a single CronJob's spec.suspend and its mark in one merge
// patch.
//
// Parameters:
//   - ctx: Request context for cancellation and timeout support
//   - client: Dynamic Kubernetes client
//   - namespace: Namespace of the CronJob
//   - name: Name of the CronJob
//   - suspend: New value for spec.suspend (true = suspend, false = resume)
//
// Returns:
//   - error: Error if patch fails
//
// Behavior:
//   - Suspend: spec.suspend=true and annotation vortilis.com/suspended="true"
//     (namespace Resume compares it with "true")
//   - Resume: spec.suspend=false, the mark and the vortilis.com/suspended-at
//     earlier versions also wrote removed (null deletes; an absent key is no
//     error, as it would be for a JSON Patch remove)
//   - Idempotent: can be called multiple times with same value
//
// Error handling:
//   - NotFound: CronJob doesn't exist
//   - PermissionDenied: Insufficient RBAC permissions
//   - Invalid: CronJob resource is invalid
func (ch *CronJobHandler) patchSuspend(
	ctx context.Context,
	client dynamic.Interface,
	namespace string,
	name string,
	suspend bool,
) error {
	gvr := ch.getCronJobGVR()

	patchData := fmt.Sprintf(`{"metadata":{"annotations":{%q:null,%q:null}},"spec":{"suspend":false}}`,
		AnnotationSuspended, AnnotationSuspendedAt)
	if suspend {
		patchData = fmt.Sprintf(`{"metadata":{"annotations":{%q:"true"}},"spec":{"suspend":true}}`,
			AnnotationSuspended)
	}

	_, err := client.Resource(gvr).
		Namespace(namespace).
		Patch(
			ctx,
			name,
			types.MergePatchType,
			[]byte(patchData),
			metav1.PatchOptions{FieldManager: ActionFieldManager},
		)

	if err != nil {
		return fmt.Errorf("failed to patch cronjob: %w", err)
	}

	return nil
}
