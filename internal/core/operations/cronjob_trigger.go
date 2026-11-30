// Package operations - cronjob_trigger.go
//
// TRIGGER action for CronJobHandler: manually create a Job from a CronJob's
// jobTemplate. Unlike SUSPEND/RESUME (JSON-Patch on existing resource),
// TRIGGER creates a NEW Job that carries an OwnerReference back to the parent
// CronJob (Controller:true, BlockOwnerDeletion:true), mirroring the K8s
// CronJobController. Cascade GC applies on CronJob deletion — same behaviour
// as scheduled runs.
//
// Flow per CronJob:
//  1. Resolve selector → list of CronJob names
//  2. Fetch CronJob spec (getCronJob)
//  3. Clone jobTemplate → Job with unique name prefix+timestamp
//     (createJobFromCronJob), apply tracking labels/annotations and any
//     custom annotations from TriggerOptions
//  4. Create Job via dynamic client (applyJob, defined elsewhere in pkg)
//
// sendCronJobUpdateWithJob is the TRIGGER-specific variant of the streaming
// update emitter that includes created Job name+UID in the message.
package operations

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// executeTrigger performs TRIGGER operation on target CronJobs.
//
// Parameters:
//   - ctx: Request context for cancellation and timeout support
//   - req: CronJobActionRequest with target selector and trigger options
//   - stream: Server stream for progress updates
//
// Returns:
//   - error: gRPC error if operation fails completely
//
// Behavior:
//   - Resolves target selector to list of CronJob names
//   - For each CronJob:
//   - Gets CronJob spec from cluster
//   - Creates Job from CronJob.spec.jobTemplate
//   - Generates unique Job name (prefix + cronjob-name + timestamp)
//   - Applies custom annotations from TriggerOptions
//   - Creates Job in cluster
//   - Sends PENDING → IN_PROGRESS → SUCCESS/FAILED updates for each CronJob
//   - Continue-on-error: one CronJob failure doesn't stop others
//   - Sends final JobSummary with statistics
//
// Error handling:
//   - NotFound: No CronJobs match selector → gRPC NotFound
//   - CronJob-specific errors: Sent as FAILED status, operation continues
func (ch *CronJobHandler) executeTrigger(
	ctx context.Context,
	req *pbv1.CronJobActionRequest,
	stream pbv1.ActionService_ExecuteCronJobActionServer,
) error {
	startTime := time.Now()

	// Validate and set default TriggerOptions
	triggerOpts := req.TriggerOptions
	if triggerOpts == nil {
		triggerOpts = &pbv1.TriggerOptions{
			JobNamePrefix: "manual", // Default prefix (dash added automatically)
		}
	}

	// Validate job name prefix
	if err := validateJobNamePrefix(triggerOpts.JobNamePrefix, 45); err != nil {
		return status.Errorf(codes.InvalidArgument, "invalid job_name_prefix: %v", err)
	}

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
		"action":        "TRIGGER",
		"cronjob_count": total,
	}).Info("Starting TRIGGER operation")

	run := ch.triggerCronJobs(ctx, client, req, stream, cronJobNames, triggerOpts)
	if err := bulkInterrupted(ctx, ch.logger, req.ClusterId, "trigger", total, run.notStarted, run.stopped); err != nil {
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
		"action":     "TRIGGER",
		"total":      total,
		"successful": successful,
		"failed":     failed,
		"duration":   duration.String(),
	}).Info("TRIGGER operation completed")

	return nil
}

func (ch *CronJobHandler) triggerCronJobs(
	ctx context.Context,
	client dynamic.Interface,
	req *pbv1.CronJobActionRequest,
	stream pbv1.ActionService_ExecuteCronJobActionServer,
	cronJobNames []string,
	triggerOpts *pbv1.TriggerOptions,
) (run cronJobRunResult) {
	// A few CronJobs at a time through runBulk (bulk_runner.go): no new one
	// after the caller cancels or a cluster failure stops the operation. The
	// errors wrap their cause (%w) so clusterFailure can read it.
	run.notStarted, run.stopped = runBulk(ctx, cronJobNames, ch.handler.bulk.workerCount(),
		func(ctx context.Context, cronJobName string) (createdJobRef, error) {
			cronJob, err := ch.getCronJob(ctx, client, req.Namespace, cronJobName)
			if err != nil {
				return createdJobRef{}, err // already "failed to get cronjob: …"
			}
			created, err := createJobWithFreshName(ctx, client, req.Namespace, func() (*batchv1.Job, error) {
				job, err := ch.createJobFromCronJob(cronJob, triggerOpts.JobNamePrefix, triggerOpts.Annotations)
				if err != nil {
					return nil, fmt.Errorf("failed to create job from template: %w", err)
				}
				return job, nil
			})
			if err != nil {
				return createdJobRef{}, err // already "failed to create Job: …", naming it
			}
			return createdJobRef{name: created.Name, uid: string(created.UID)}, nil
		},
		bulkHooks[createdJobRef]{
			stops: func(err error) bool { return clusterFailure(err, req.ClusterId) },
			begin: func(cronJobName string) {
				ch.sendCronJobUpdate(stream, cronJobName, pbv1.CronJobStatusUpdate_PENDING, "")
				ch.sendCronJobUpdate(stream, cronJobName, pbv1.CronJobStatusUpdate_IN_PROGRESS, "")
			},
			end: func(cronJobName string, created createdJobRef, err error) {
				fields := map[string]any{
					"cluster_id":   req.ClusterId,
					"namespace":    req.Namespace,
					"cronjob_name": cronJobName,
				}
				if err != nil {
					fields["error"] = err.Error()
					ch.logger.TypedWithFields(logpkg.LogTypeKubernetes, fields).Error("Failed to trigger Job from CronJob")
					ch.sendCronJobUpdate(stream, cronJobName, pbv1.CronJobStatusUpdate_FAILED, err.Error())
					run.failed++
					run.failedTargets = append(run.failedTargets, cronJobName)
					return
				}
				fields["created_job_name"], fields["created_job_uid"] = created.name, created.uid
				ch.logger.TypedWithFields(logpkg.LogTypeKubernetes, fields).Info("Job triggered successfully from CronJob")
				ch.sendCronJobUpdateWithJob(stream, cronJobName, pbv1.CronJobStatusUpdate_SUCCESS,
					created.name, created.uid, "")
				run.successful++
			},
		})
	return run
}

// createdJobRef is the Job a trigger or retrigger created, for its SUCCESS update.
type createdJobRef struct {
	name, uid string
}

// sendCronJobUpdateWithJob sends a status update with created job information.
//
// Parameters:
//   - stream: Server stream for sending updates
//   - name: CronJob name
//   - status: Operation status
//   - createdJobName: Name of created Job (for TRIGGER operation)
//   - createdJobUID: UID of created Job (for TRIGGER operation)
//   - errorMsg: Error message (only for FAILED status)
//
// This is a helper method specifically for TRIGGER operation that includes
// the created Job name and UID in the status update.
func (ch *CronJobHandler) sendCronJobUpdateWithJob(
	stream pbv1.ActionService_ExecuteCronJobActionServer,
	name string,
	status pbv1.CronJobStatusUpdate_Status,
	createdJobName string,
	createdJobUID string,
	errorMsg string,
) {
	update := &pbv1.CronJobStatusUpdate{
		CronjobName:    name,
		Status:         status,
		CreatedJobName: createdJobName,
		CreatedJobUid:  createdJobUID,
		Timestamp:      timestamppb.Now(),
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

// getCronJob retrieves a CronJob from the cluster.
//
// Parameters:
//   - ctx: Request context for cancellation and timeout support
//   - client: Dynamic Kubernetes client
//   - namespace: Namespace of the CronJob
//   - name: Name of the CronJob
//
// Returns:
//   - *batchv1.CronJob: The CronJob object
//   - error: Error if get or conversion fails
//
// This method retrieves the CronJob using the dynamic client and converts
// it to a typed batchv1.CronJob object.
func (ch *CronJobHandler) getCronJob(
	ctx context.Context,
	client dynamic.Interface,
	namespace string,
	name string,
) (*batchv1.CronJob, error) {
	gvr := ch.getCronJobGVR()

	// Get CronJob from cluster
	obj, err := client.Resource(gvr).
		Namespace(namespace).
		Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to get cronjob: %w", err)
	}

	// Convert unstructured to typed CronJob
	var cronJob batchv1.CronJob
	err = runtime.DefaultUnstructuredConverter.FromUnstructured(
		obj.Object, &cronJob)
	if err != nil {
		return nil, fmt.Errorf("failed to convert to CronJob: %w", err)
	}

	return &cronJob, nil
}

// createJobFromCronJob creates a Job object from a CronJob template.
//
// Parameters:
//   - cronJob: Source CronJob
//   - jobNamePrefix: Prefix for the Job name
//   - customAnnotations: Custom annotations to add to the Job
//
// Returns:
//   - *batchv1.Job: The created Job object
//   - error: Error if creation fails
//
// Behavior:
//   - Generates unique Job name: {prefix}{cronjob-name}-{timestamp}
//   - Copies spec from CronJob.spec.jobTemplate.spec
//   - Copies labels and annotations from jobTemplate.metadata
//   - Adds tracking labels: cronjob-name, triggered-by, trigger-timestamp
//   - Adds custom annotations from TriggerOptions
//   - Adds vortilis.com annotations for tracking
//   - Adds OwnerReference to parent CronJob (Controller:true, BlockOwnerDeletion:true)
func (ch *CronJobHandler) createJobFromCronJob(
	cronJob *batchv1.CronJob,
	jobNamePrefix string,
	customAnnotations map[string]string,
) (*batchv1.Job, error) {
	// Generate unique job name
	jobName := generateJobName(cronJob.Name, jobNamePrefix)

	// Create Job from template
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        jobName,
			Namespace:   cronJob.Namespace,
			Labels:      make(map[string]string),
			Annotations: make(map[string]string),
		},
		Spec: cronJob.Spec.JobTemplate.Spec,
	}

	// Copy labels from template
	for k, v := range cronJob.Spec.JobTemplate.Labels {
		job.Labels[k] = v
	}

	// Add tracking labels (vortilis.com/ prefix for consistency)
	job.Labels[AnnSourceCronjob] = cronJob.Name
	job.Labels[AnnTriggeredBy] = TriggeredByValue
	job.Labels[AnnTriggerTimestamp] = fmt.Sprintf("%d", time.Now().Unix())

	// Copy annotations from template
	for k, v := range cronJob.Spec.JobTemplate.Annotations {
		job.Annotations[k] = v
	}

	// Add custom annotations from TriggerOptions
	for k, v := range customAnnotations {
		job.Annotations[k] = v
	}

	// Add vortilis.com annotations
	job.Annotations[AnnTriggeredManually] = "true"
	job.Annotations[AnnTriggerTime] = time.Now().UTC().Format(time.RFC3339)
	job.Annotations[AnnSourceCronjob] = cronJob.Name

	// OwnerReference mirrors K8s CronJobController:
	// Controller:true + BlockOwnerDeletion:true → cascade GC on CronJob delete.
	job.OwnerReferences = []metav1.OwnerReference{
		*metav1.NewControllerRef(cronJob, batchv1.SchemeGroupVersion.WithKind("CronJob")),
	}
	return job, nil
}
