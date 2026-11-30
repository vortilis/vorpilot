// Package operations provides Job retrigger operations.
//
// This file implements JobHandler - coordinator for standalone Job operations:
// - RETRIGGER: Recreate a Job from existing completed/failed Job spec
//
// The handler provides the ability to retrigger standalone Kubernetes Jobs
// by creating new Jobs from existing Job specs with proper cleanup of
// auto-generated fields (selector, controller-uid labels, etc.).
//
// Key differences from CronJob TRIGGER:
// - Source is existing Job (not CronJob template) — contains auto-generated fields
// - Spec cleanup required: selector, manualSelector, controller-uid labels
// - Auto-generated pod template labels must be removed
// - User labels/annotations preserved, system annotations filtered via blocklist
//
// All operations support:
//   - Bulk operations with label/field selectors
//   - Continue-on-error (don't stop on single Job failure), a few Jobs at a time
//     through runBulk (bulk_runner.go); a cancelled caller or a cluster failure
//     stops the operation without a summary (bulkInterrupted)
//   - Streaming progress updates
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
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// JobHandler coordinates operations on standalone Job resources.
// It provides routing to specialized handlers and common Job utilities.
type JobHandler struct {
	handler *OperationHandler
	logger  *logpkg.Logger
	metrics interface{} // Phase10Metrics interface (to avoid import cycle)
}

// NewJobHandler creates a new handler for Job operations.
//
// Parameters:
//   - handler: Base operation handler for Kubernetes client access
//   - logger: Structured logger for operation logging
//   - metrics: Prometheus metrics (optional, can be nil)
func NewJobHandler(handler *OperationHandler, logger *logpkg.Logger, metrics interface{}) *JobHandler {
	return &JobHandler{
		handler: handler,
		logger:  logger,
		metrics: metrics,
	}
}

// Execute performs a Job operation based on the request action type.
//
// Parameters:
//   - req: JobActionRequest with operation details
//   - stream: Server stream for sending progress updates
//
// Returns:
//   - error: gRPC error if operation fails
//
// Routing:
//   - RETRIGGER → executeRetrigger
//
// Error handling:
//   - InvalidArgument: Unknown action type
func (jh *JobHandler) Execute(
	req *pbv1.JobActionRequest,
	stream pbv1.ActionService_ExecuteJobActionServer,
) error {
	ctx := stream.Context()

	jh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": req.ClusterId,
		"namespace":  req.Namespace,
		"action":     req.Action.String(),
	}).Info("Executing Job operation")

	switch req.Action {
	case pbv1.JobActionRequest_RETRIGGER:
		return jh.executeRetrigger(ctx, req, stream)
	default:
		return status.Errorf(codes.InvalidArgument, "unknown action: %v", req.Action)
	}
}

// executeRetrigger performs RETRIGGER operation on target Jobs.
//
// For each target Job:
//  1. PENDING status
//  2. IN_PROGRESS status
//  3. getJob → createJobFromExistingJob → applyJob
//  4. SUCCESS (with created_job_name, created_job_uid) or FAILED (with error)
//
// Final: JobSummary with total, successful, failed, failed_targets, timestamps
func (jh *JobHandler) executeRetrigger(
	ctx context.Context,
	req *pbv1.JobActionRequest,
	stream pbv1.ActionService_ExecuteJobActionServer,
) error {
	startTime := time.Now()

	// Validate and set default RetriggerOptions
	retriggerOpts := req.RetriggerOptions
	if retriggerOpts == nil {
		retriggerOpts = &pbv1.RetriggerOptions{
			JobNamePrefix: "retry",
		}
	}
	if retriggerOpts.JobNamePrefix == "" {
		retriggerOpts.JobNamePrefix = "retry"
	}

	// Validate job name prefix
	if err := validateJobNamePrefix(retriggerOpts.JobNamePrefix, 45); err != nil {
		return status.Errorf(codes.InvalidArgument, "invalid job_name_prefix: %v", err)
	}

	// Get dynamic client
	// The operation's own client and request rate (bulk_runner.go)
	client, cleanup, err := jh.handler.bulkDynamicClient(ctx, req.ClusterId)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to get dynamic client: %v", err)
	}
	defer cleanup()

	// Resolve target selector to Job names
	jobNames, err := jh.getTargetJobs(ctx, client, req)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to resolve target Jobs: %v", err)
	}

	total := len(jobNames)
	if total == 0 {
		return status.Error(codes.NotFound, "no jobs matched selector")
	}

	jh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": req.ClusterId,
		"namespace":  req.Namespace,
		"action":     "RETRIGGER",
		"job_count":  total,
	}).Info("Starting RETRIGGER operation")

	successful, failed, failedTargets, notStarted, stopped := jh.retriggerJobs(ctx, client, req, stream, jobNames, retriggerOpts)
	if err := bulkInterrupted(ctx, jh.logger, req.ClusterId, "retrigger", total, notStarted, stopped); err != nil {
		return err
	}

	// Send final summary
	summary := &pbv1.JobSummary{
		TotalTargets:  int32(total),
		Successful:    int32(successful),
		Failed:        int32(failed),
		FailedTargets: failedTargets,
		StartedAt:     timestamppb.New(startTime),
		CompletedAt:   timestamppb.Now(),
	}

	if err := stream.Send(&pbv1.JobActionUpdate{
		Update: &pbv1.JobActionUpdate_Summary{Summary: summary},
	}); err != nil {
		return status.Errorf(codes.Internal, "failed to send summary: %v", err)
	}

	duration := time.Since(startTime)
	jh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": req.ClusterId,
		"namespace":  req.Namespace,
		"action":     "RETRIGGER",
		"total":      total,
		"successful": successful,
		"failed":     failed,
		"duration":   duration.String(),
	}).Info("RETRIGGER operation completed")

	return nil
}

func (jh *JobHandler) retriggerJobs(
	ctx context.Context,
	client dynamic.Interface,
	req *pbv1.JobActionRequest,
	stream pbv1.ActionService_ExecuteJobActionServer,
	jobNames []string,
	retriggerOpts *pbv1.RetriggerOptions,
) (successful, failed int, failedTargets []string, notStarted int, stopped error) {
	// A few Jobs at a time through runBulk (bulk_runner.go): no new one after
	// the caller cancels or a cluster failure stops the operation. The errors
	// wrap their cause (%w) so clusterFailure can read it.
	notStarted, stopped = runBulk(ctx, jobNames, jh.handler.bulk.workerCount(),
		func(ctx context.Context, jobName string) (createdJobRef, error) {
			sourceJob, err := jh.getJob(ctx, client, req.Namespace, jobName)
			if err != nil {
				return createdJobRef{}, err // already "failed to get job: …"
			}
			created, err := createJobWithFreshName(ctx, client, req.Namespace, func() (*batchv1.Job, error) {
				newJob, err := createJobFromExistingJob(sourceJob, retriggerOpts.JobNamePrefix, retriggerOpts.Annotations)
				if err != nil {
					return nil, fmt.Errorf("failed to create job from spec: %w", err)
				}
				return newJob, nil
			})
			if err != nil {
				return createdJobRef{}, err // already "failed to create Job: …", naming it
			}
			return createdJobRef{name: created.Name, uid: string(created.UID)}, nil
		},
		bulkHooks[createdJobRef]{
			stops: func(err error) bool { return clusterFailure(err, req.ClusterId) },
			begin: func(jobName string) { jh.sendJobStartUpdates(stream, jobName) },
			end: func(jobName string, created createdJobRef, err error) {
				fields := map[string]any{
					"cluster_id": req.ClusterId,
					"namespace":  req.Namespace,
					"job_name":   jobName,
				}
				if err != nil {
					fields["error"] = err.Error()
					jh.logger.TypedWithFields(logpkg.LogTypeKubernetes, fields).Error("Failed to retrigger Job")
					jh.sendJobUpdate(stream, jobName, pbv1.JobStatusUpdate_FAILED, err.Error())
					failed++
					failedTargets = append(failedTargets, jobName)
					return
				}
				fields["created_job_name"], fields["created_job_uid"] = created.name, created.uid
				jh.logger.TypedWithFields(logpkg.LogTypeKubernetes, fields).Info("Job retriggered successfully")
				jh.sendJobUpdateWithCreated(stream, jobName, pbv1.JobStatusUpdate_SUCCESS,
					created.name, created.uid, "")
				successful++
			},
		})
	return successful, failed, failedTargets, notStarted, stopped
}

func (jh *JobHandler) sendJobStartUpdates(
	stream pbv1.ActionService_ExecuteJobActionServer,
	jobName string,
) {
	jh.sendJobUpdate(stream, jobName, pbv1.JobStatusUpdate_PENDING, "")
	jh.sendJobUpdate(stream, jobName, pbv1.JobStatusUpdate_IN_PROGRESS, "")
}

// getTargetJobs resolves target selector to list of Job names.
//
// Supports three selector types:
//   - label_selector: Kubernetes label selector
//   - field_selector: Kubernetes field selector
//   - names: Explicit list of Job names
func (jh *JobHandler) getTargetJobs(
	ctx context.Context,
	client dynamic.Interface,
	req *pbv1.JobActionRequest,
) ([]string, error) {
	var selection targetSelection
	switch selector := req.TargetSelector.(type) {
	case *pbv1.JobActionRequest_LabelSelector:
		selection = targetSelection{kind: targetByLabel, selector: selector.LabelSelector}
	case *pbv1.JobActionRequest_FieldSelector:
		selection = targetSelection{kind: targetByField, selector: selector.FieldSelector}
	case *pbv1.JobActionRequest_Names:
		if selector.Names != nil {
			selection = targetSelection{kind: targetByName, names: selector.Names.Names}
		} else {
			selection = targetSelection{kind: targetByName}
		}
	default:
		return nil, fmt.Errorf("no target selector provided")
	}
	return resolveTargetNames(ctx, client, jh.getJobGVR(), req.Namespace, "jobs", selection)
}

// getJobGVR returns the GroupVersionResource for Jobs.
func (jh *JobHandler) getJobGVR() schema.GroupVersionResource {
	return schema.GroupVersionResource{
		Group:    "batch",
		Version:  "v1",
		Resource: "jobs",
	}
}

// getJob retrieves a Job from the cluster.
func (jh *JobHandler) getJob(
	ctx context.Context,
	client dynamic.Interface,
	namespace string,
	name string,
) (*batchv1.Job, error) {
	gvr := jh.getJobGVR()

	obj, err := client.Resource(gvr).
		Namespace(namespace).
		Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to get job: %w", err)
	}

	var job batchv1.Job
	err = runtime.DefaultUnstructuredConverter.FromUnstructured(
		obj.Object, &job)
	if err != nil {
		return nil, fmt.Errorf("failed to convert to Job: %w", err)
	}

	return &job, nil
}

// sendJobUpdate sends a status update for a single Job to the stream.
func (jh *JobHandler) sendJobUpdate(
	stream pbv1.ActionService_ExecuteJobActionServer,
	name string,
	statusVal pbv1.JobStatusUpdate_Status,
	errorMsg string,
) {
	update := &pbv1.JobStatusUpdate{
		SourceJobName: name,
		Status:        statusVal,
		Timestamp:     timestamppb.Now(),
	}

	if errorMsg != "" {
		update.ErrorMessage = errorMsg
	}

	if err := stream.Send(&pbv1.JobActionUpdate{
		Update: &pbv1.JobActionUpdate_JobStatus{
			JobStatus: update,
		},
	}); err != nil {
		jh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"job_name": name,
			"error":    err.Error(),
		}).Warn("Failed to send Job status update")
	}
}

// sendJobUpdateWithCreated sends a status update with created job information.
func (jh *JobHandler) sendJobUpdateWithCreated(
	stream pbv1.ActionService_ExecuteJobActionServer,
	name string,
	statusVal pbv1.JobStatusUpdate_Status,
	createdJobName string,
	createdJobUID string,
	errorMsg string,
) {
	update := &pbv1.JobStatusUpdate{
		SourceJobName:  name,
		Status:         statusVal,
		CreatedJobName: createdJobName,
		CreatedJobUid:  createdJobUID,
		Timestamp:      timestamppb.Now(),
	}

	if errorMsg != "" {
		update.ErrorMessage = errorMsg
	}

	if err := stream.Send(&pbv1.JobActionUpdate{
		Update: &pbv1.JobActionUpdate_JobStatus{
			JobStatus: update,
		},
	}); err != nil {
		jh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"job_name": name,
			"error":    err.Error(),
		}).Warn("Failed to send Job status update")
	}
}

// createJobFromExistingJob creates a new Job from an existing Job spec.
//
// Critical cleanup operations:
//  1. Deep copy spec from source
//  2. Clear auto-generated selector (spec.selector = nil, spec.manualSelector = nil)
//  3. Remove auto-generated pod template labels (controller-uid, job-name)
//  4. Unsuspend (spec.suspend = false)
//  5. Copy user labels (skip auto-generated)
//  6. Add tracking labels with vortilis.com/ prefix
//  7. Copy non-system annotations + add custom + add tracking
//
// ownerReferences are NOT copied (new Job is independent).
func createJobFromExistingJob(
	sourceJob *batchv1.Job,
	prefix string,
	customAnnotations map[string]string,
) (*batchv1.Job, error) {
	// Generate unique job name
	jobName := generateJobName(sourceJob.Name, prefix)

	// Create Job struct with clean metadata
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        jobName,
			Namespace:   sourceJob.Namespace,
			Labels:      make(map[string]string),
			Annotations: make(map[string]string),
		},
	}

	// 1. Deep copy spec from source
	job.Spec = *sourceJob.Spec.DeepCopy()

	// 2. Clear auto-generated selector fields
	// Kubernetes auto-generates spec.selector and adds controller-uid labels
	// when creating Jobs. These MUST be cleared so Kubernetes generates new ones.
	job.Spec.Selector = nil
	job.Spec.ManualSelector = nil

	// 3. Remove auto-generated labels from pod template
	if job.Spec.Template.Labels != nil {
		delete(job.Spec.Template.Labels, "batch.kubernetes.io/controller-uid")
		delete(job.Spec.Template.Labels, "controller-uid")
		delete(job.Spec.Template.Labels, "job-name")
		delete(job.Spec.Template.Labels, "batch.kubernetes.io/job-name")
	}

	// 4. Unsuspend the Job
	suspend := false
	job.Spec.Suspend = &suspend

	// 5. Copy user labels from source (skip auto-generated)
	autoLabels := map[string]bool{
		"batch.kubernetes.io/controller-uid": true,
		"controller-uid":                     true,
		"job-name":                           true,
		"batch.kubernetes.io/job-name":       true,
	}
	for k, v := range sourceJob.Labels {
		if !autoLabels[k] {
			job.Labels[k] = v
		}
	}

	// 6. Add tracking labels (vortilis.com/ prefix)
	job.Labels[AnnSourceJob] = sourceJob.Name
	job.Labels[AnnTriggeredBy] = TriggeredByValue
	job.Labels[AnnTriggerTimestamp] = fmt.Sprintf("%d", time.Now().Unix())

	// 7. Copy non-system annotations from source
	for k, v := range sourceJob.Annotations {
		if !isSystemAnnotation(k) {
			job.Annotations[k] = v
		}
	}

	// Add custom annotations from RetriggerOptions
	for k, v := range customAnnotations {
		job.Annotations[k] = v
	}

	// Add vortilis.com tracking annotations
	job.Annotations[AnnRetriggered] = "true"
	job.Annotations[AnnRetriggerTime] = time.Now().UTC().Format(time.RFC3339)
	job.Annotations[AnnSourceJob] = sourceJob.Name
	job.Annotations[AnnSourceJobUID] = string(sourceJob.UID)

	return job, nil
}
