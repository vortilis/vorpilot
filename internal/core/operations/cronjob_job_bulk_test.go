// Package operations - cronjob_job_bulk_test.go: CronJob suspend/trigger and
// Job retrigger run their targets through runBulk — a target's own error
// fails only it, a cluster failure stops the operation, a cancelled caller
// starts nothing more, and a SUCCESS names the Job it created.
package operations

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"
	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

type cronJobStream struct{ updates []*pbv1.CronJobActionUpdate }

func (s *cronJobStream) Send(u *pbv1.CronJobActionUpdate) error {
	s.updates = append(s.updates, u)
	return nil
}
func (s *cronJobStream) Context() context.Context     { return context.Background() }
func (s *cronJobStream) SetHeader(metadata.MD) error  { return nil }
func (s *cronJobStream) SendHeader(metadata.MD) error { return nil }
func (s *cronJobStream) SetTrailer(metadata.MD)       {}
func (s *cronJobStream) SendMsg(any) error            { return nil }
func (s *cronJobStream) RecvMsg(any) error            { return nil }

type jobStream struct{ updates []*pbv1.JobActionUpdate }

func (s *jobStream) Send(u *pbv1.JobActionUpdate) error {
	s.updates = append(s.updates, u)
	return nil
}
func (s *jobStream) Context() context.Context     { return context.Background() }
func (s *jobStream) SetHeader(metadata.MD) error  { return nil }
func (s *jobStream) SendHeader(metadata.MD) error { return nil }
func (s *jobStream) SetTrailer(metadata.MD)       {}
func (s *jobStream) SendMsg(any) error            { return nil }
func (s *jobStream) RecvMsg(any) error            { return nil }

func batchObject(kind, name string, spec map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "batch/v1", "kind": kind,
		"metadata": map[string]any{"name": name, "namespace": "default"},
		"spec":     spec,
	}}
}

func jobTemplate() map[string]any {
	return map[string]any{"template": map[string]any{"spec": map[string]any{
		"restartPolicy": "Never",
		"containers":    []any{map[string]any{"name": "c", "image": "busybox"}},
	}}}
}

func batchClient(objects ...runtime.Object) *dynamicfake.FakeDynamicClient {
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Group: "batch", Version: "v1", Resource: "jobs"}:     "JobList",
		{Group: "batch", Version: "v1", Resource: "cronjobs"}: "CronJobList",
	}, objects...)
}

func cronJobFinal(updates []*pbv1.CronJobActionUpdate) map[string]*pbv1.CronJobStatusUpdate {
	final := map[string]*pbv1.CronJobStatusUpdate{}
	for _, u := range updates {
		if s := u.GetCronjobStatus(); s != nil {
			final[s.CronjobName] = s
		}
	}
	return final
}

func TestCronJobSuspend_TargetErrorKeepsGoing(t *testing.T) {
	ch := NewCronJobHandler(createTestWorkloadHandler(t).handler, createTestWorkloadHandler(t).logger, nil)
	client := batchClient(batchObject("CronJob", "a", map[string]any{"schedule": "* * * * *"}),
		batchObject("CronJob", "c", map[string]any{"schedule": "* * * * *"}))
	stream := &cronJobStream{}

	run := ch.applySuspendState(context.Background(), client,
		&pbv1.CronJobActionRequest{ClusterId: "c", Namespace: "default"}, stream, []string{"a", "missing", "c"},
		cronJobSuspendOperation{action: "SUSPEND", suspend: true, failureMessage: "f", successMessage: "s"})

	require.NoError(t, run.stopped)
	assert.Equal(t, 2, run.successful)
	assert.Equal(t, 1, run.failed)
	assert.Equal(t, []string{"missing"}, run.failedTargets)
	assert.Zero(t, run.notStarted)
	final := cronJobFinal(stream.updates)
	assert.Equal(t, pbv1.CronJobStatusUpdate_FAILED, final["missing"].Status)
	assert.Equal(t, pbv1.CronJobStatusUpdate_SUCCESS, final["a"].Status)
}

func TestCronJobTrigger_ClusterFailureStopsAndSuccessNamesTheJob(t *testing.T) {
	ch := NewCronJobHandler(oneAtATime(t), createTestWorkloadHandler(t).logger, nil)
	tmpl := map[string]any{"schedule": "* * * * *", "jobTemplate": map[string]any{"spec": jobTemplate()}}
	req := &pbv1.CronJobActionRequest{ClusterId: "c", Namespace: "default"}
	opts := &pbv1.TriggerOptions{JobNamePrefix: "manual"}

	// Created: the SUCCESS update names the Job.
	stream := &cronJobStream{}
	run := ch.triggerCronJobs(context.Background(), batchClient(batchObject("CronJob", "nightly", tmpl)),
		req, stream, []string{"nightly"}, opts)
	require.NoError(t, run.stopped)
	assert.Equal(t, 1, run.successful)
	assert.Contains(t, cronJobFinal(stream.updates)["nightly"].CreatedJobName, "manual-nightly")

	// Unreachable: the first failure stops the rest.
	client := batchClient()
	client.PrependReactor("get", "cronjobs", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, &url.Error{Op: "Get", URL: "https://x", Err: errors.New("dial timeout")}
	})
	run = ch.triggerCronJobs(context.Background(), client, req, &cronJobStream{}, []string{"a", "b", "c"}, opts)
	require.Error(t, run.stopped)
	assert.Equal(t, 1, run.failed)
	assert.Equal(t, 2, run.notStarted)
}

// TestCronJobTrigger_LongNamesInOneMillisecondDoNotCollide: four workers
// create Jobs at once; two CronJobs whose names truncate alike still get two
// Jobs (nextJobTimestamp never repeats a millisecond in this process).
func TestCronJobTrigger_LongNamesInOneMillisecondDoNotCollide(t *testing.T) {
	ch := NewCronJobHandler(createTestWorkloadHandler(t).handler, createTestWorkloadHandler(t).logger, nil)
	tmpl := map[string]any{"schedule": "* * * * *", "jobTemplate": map[string]any{"spec": jobTemplate()}}
	long := "a-very-long-cronjob-name-that-the-job-name-truncates-"
	names := []string{long + "one", long + "two", long + "three", long + "four"}
	var objects []runtime.Object
	for _, n := range names {
		objects = append(objects, batchObject("CronJob", n, tmpl))
	}

	run := ch.triggerCronJobs(context.Background(), batchClient(objects...),
		&pbv1.CronJobActionRequest{ClusterId: "c", Namespace: "default"}, &cronJobStream{}, names,
		&pbv1.TriggerOptions{JobNamePrefix: "manual"})

	require.NoError(t, run.stopped)
	assert.Equal(t, 4, run.successful, "failed: %v", run.failedTargets)
}

// Few calls on purpose: each one called within the same millisecond moves the
// shared clock a millisecond ahead, and other tests compare names with now.
func TestNextJobTimestamp_NeverRepeats(t *testing.T) {
	seen := map[int64]bool{}
	for range 10 {
		ts := nextJobTimestamp()
		assert.False(t, seen[ts], "timestamp %d given twice", ts)
		seen[ts] = true
	}
}

// TestCreateJobWithFreshName_RetriesAlreadyExists: a name another replica
// took is built again with a fresh one.
func TestCreateJobWithFreshName_RetriesAlreadyExists(t *testing.T) {
	client := batchClient()
	attempts := 0
	client.PrependReactor("create", "jobs", func(a k8stesting.Action) (bool, runtime.Object, error) {
		attempts++
		if attempts == 1 {
			return true, nil, apierrors.NewAlreadyExists(schema.GroupResource{Group: "batch", Resource: "jobs"}, "taken")
		}
		return false, nil, nil
	})
	built := 0
	created, err := createJobWithFreshName(context.Background(), client, "default", func() (*batchv1.Job, error) {
		built++
		job := &batchv1.Job{}
		job.Name = generateJobName("nightly", "manual")
		job.Namespace = "default"
		return job, nil
	})
	require.NoError(t, err)
	assert.Equal(t, 2, built)
	assert.Contains(t, created.Name, "manual-nightly-")
}

func TestJobRetrigger_CancelStartsNothingAndSuccessNamesTheJob(t *testing.T) {
	jh := NewJobHandler(createTestWorkloadHandler(t).handler, createTestWorkloadHandler(t).logger, nil)
	req := &pbv1.JobActionRequest{ClusterId: "c", Namespace: "default"}
	opts := &pbv1.RetriggerOptions{JobNamePrefix: "retry"}
	client := batchClient(batchObject("Job", "migrate", jobTemplate()))

	stream := &jobStream{}
	successful, failed, failedTargets, _, stopped := jh.retriggerJobs(context.Background(), client, req, stream,
		[]string{"migrate", "gone"}, opts)
	require.NoError(t, stopped)
	assert.Equal(t, 1, successful)
	assert.Equal(t, 1, failed)
	assert.Equal(t, []string{"gone"}, failedTargets)
	var created string
	for _, u := range stream.updates {
		if s := u.GetJobStatus(); s != nil && s.SourceJobName == "migrate" && s.Status == pbv1.JobStatusUpdate_SUCCESS {
			created = s.CreatedJobName
		}
	}
	assert.Contains(t, created, "retry-migrate")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, _, notStarted, _ := jh.retriggerJobs(ctx, client, req, &jobStream{}, []string{"migrate", "x"}, opts)
	assert.Equal(t, 2, notStarted)
}
