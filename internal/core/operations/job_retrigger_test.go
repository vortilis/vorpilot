// Package operations provides unit tests for Job RETRIGGER operation.
//
// This file tests the RETRIGGER operation implementation:
// - createJobFromExistingJob: Job creation from existing Job spec with cleanup
//
// Test coverage:
// - Spec cleanup: selector=nil, auto-labels removed
// - Tracking labels/annotations added (vortilis.com/ prefix)
// - User labels/annotations preserved
// - System annotations filtered via blocklist
// - ManualSelector edge case
// - Suspend reset
// - Custom annotations merge
// - Empty labels/annotations (no panic)
// - Spec preservation (containers, volumes, etc.)
package operations

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// createTestSourceJob creates a source Job with auto-generated fields
// that simulates what Kubernetes produces after Job creation.
func createTestSourceJob() *batchv1.Job {
	suspend := true
	manualSelector := false
	parallelism := int32(1)
	completions := int32(1)
	backoffLimit := int32(6)

	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "data-migration",
			Namespace: "production",
			UID:       types.UID("abc-123-def-456"),
			Labels: map[string]string{
				// User labels
				"app":     "migration",
				"team":    "platform",
				"version": "v2",
				// Auto-generated labels (should be filtered)
				"batch.kubernetes.io/controller-uid": "abc-123",
				"controller-uid":                     "abc-123",
				"job-name":                           "data-migration",
				"batch.kubernetes.io/job-name":       "data-migration",
			},
			Annotations: map[string]string{
				// User annotations (should be preserved)
				"description":    "Database migration job",
				"my-app/version": "3.2.1",
				// System annotations (should be filtered)
				"kubectl.kubernetes.io/last-applied-configuration": `{"apiVersion":"batch/v1"...}`,
				"batch.kubernetes.io/job-tracking":                 "",
			},
		},
		Spec: batchv1.JobSpec{
			Parallelism:  &parallelism,
			Completions:  &completions,
			BackoffLimit: &backoffLimit,
			Suspend:      &suspend,
			Selector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"batch.kubernetes.io/controller-uid": "abc-123",
				},
			},
			ManualSelector: &manualSelector,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						// User labels in template
						"app": "migration",
						// Auto-generated labels (should be removed from template)
						"batch.kubernetes.io/controller-uid": "abc-123",
						"controller-uid":                     "abc-123",
						"job-name":                           "data-migration",
						"batch.kubernetes.io/job-name":       "data-migration",
					},
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name:    "migrate",
							Image:   "myapp/migration:v2",
							Command: []string{"/bin/migrate"},
							Args:    []string{"--target=production"},
							Resources: corev1.ResourceRequirements{
								Requests: corev1.ResourceList{
									corev1.ResourceCPU:    resource.MustParse("500m"),
									corev1.ResourceMemory: resource.MustParse("256Mi"),
								},
							},
						},
					},
					Volumes: []corev1.Volume{
						{
							Name: "config",
							VolumeSource: corev1.VolumeSource{
								ConfigMap: &corev1.ConfigMapVolumeSource{
									LocalObjectReference: corev1.LocalObjectReference{
										Name: "migration-config",
									},
								},
							},
						},
					},
					RestartPolicy: corev1.RestartPolicyNever,
				},
			},
		},
	}
}

// TestCreateJobFromExistingJob tests basic Job creation from existing Job spec.
func TestCreateJobFromExistingJob(t *testing.T) {
	sourceJob := createTestSourceJob()

	job, err := createJobFromExistingJob(sourceJob, "retry", nil)
	require.NoError(t, err)
	require.NotNil(t, job)

	// Check basic metadata
	assert.Contains(t, job.Name, "retry-data-migration-")
	assert.Equal(t, "production", job.Namespace)

	// Check selector cleared
	assert.Nil(t, job.Spec.Selector, "selector must be nil for Kubernetes to auto-generate")
	assert.Nil(t, job.Spec.ManualSelector, "manualSelector must be nil")

	// Check auto-generated labels removed from pod template
	assert.NotContains(t, job.Spec.Template.Labels, "batch.kubernetes.io/controller-uid")
	assert.NotContains(t, job.Spec.Template.Labels, "controller-uid")
	assert.NotContains(t, job.Spec.Template.Labels, "job-name")
	assert.NotContains(t, job.Spec.Template.Labels, "batch.kubernetes.io/job-name")

	// Check user labels in template preserved
	assert.Equal(t, "migration", job.Spec.Template.Labels["app"])

	// Check auto-generated labels removed from Job metadata
	assert.NotContains(t, job.Labels, "batch.kubernetes.io/controller-uid")
	assert.NotContains(t, job.Labels, "controller-uid")
	assert.NotContains(t, job.Labels, "job-name")
	assert.NotContains(t, job.Labels, "batch.kubernetes.io/job-name")

	// Check user labels preserved in Job metadata
	assert.Equal(t, "migration", job.Labels["app"])
	assert.Equal(t, "platform", job.Labels["team"])
	assert.Equal(t, "v2", job.Labels["version"])

	// Check tracking labels (vortilis.com/ prefix)
	assert.Equal(t, "data-migration", job.Labels[AnnSourceJob])
	assert.Equal(t, TriggeredByValue, job.Labels[AnnTriggeredBy])
	assert.Contains(t, job.Labels, AnnTriggerTimestamp)

	// Check tracking annotations
	assert.Equal(t, "true", job.Annotations[AnnRetriggered])
	assert.Contains(t, job.Annotations, AnnRetriggerTime)
	assert.Equal(t, "data-migration", job.Annotations[AnnSourceJob])
	assert.Equal(t, "abc-123-def-456", job.Annotations[AnnSourceJobUID])

	// Check unsuspended
	require.NotNil(t, job.Spec.Suspend)
	assert.False(t, *job.Spec.Suspend, "new Job must be unsuspended")
}

// TestCreateJobFromExistingJob_WithManualSelector tests edge case with manualSelector: true.
func TestCreateJobFromExistingJob_WithManualSelector(t *testing.T) {
	sourceJob := createTestSourceJob()
	manualSelector := true
	sourceJob.Spec.ManualSelector = &manualSelector

	job, err := createJobFromExistingJob(sourceJob, "retry", nil)
	require.NoError(t, err)

	// ManualSelector must be cleared
	assert.Nil(t, job.Spec.ManualSelector, "manualSelector must be nil even if source had true")
	assert.Nil(t, job.Spec.Selector, "selector must be nil")
}

// TestCreateJobFromExistingJob_PreservesSpec tests that important spec fields are preserved.
func TestCreateJobFromExistingJob_PreservesSpec(t *testing.T) {
	sourceJob := createTestSourceJob()

	job, err := createJobFromExistingJob(sourceJob, "retry", nil)
	require.NoError(t, err)

	// Check containers preserved
	require.Len(t, job.Spec.Template.Spec.Containers, 1)
	container := job.Spec.Template.Spec.Containers[0]
	assert.Equal(t, "migrate", container.Name)
	assert.Equal(t, "myapp/migration:v2", container.Image)
	assert.Equal(t, []string{"/bin/migrate"}, container.Command)
	assert.Equal(t, []string{"--target=production"}, container.Args)

	// Check resources preserved
	assert.Equal(t, resource.MustParse("500m"), container.Resources.Requests[corev1.ResourceCPU])
	assert.Equal(t, resource.MustParse("256Mi"), container.Resources.Requests[corev1.ResourceMemory])

	// Check volumes preserved
	require.Len(t, job.Spec.Template.Spec.Volumes, 1)
	assert.Equal(t, "config", job.Spec.Template.Spec.Volumes[0].Name)
	assert.Equal(t, "migration-config", job.Spec.Template.Spec.Volumes[0].ConfigMap.Name)

	// Check restartPolicy
	assert.Equal(t, corev1.RestartPolicyNever, job.Spec.Template.Spec.RestartPolicy)

	// Check parallelism, completions, backoffLimit preserved
	require.NotNil(t, job.Spec.Parallelism)
	assert.Equal(t, int32(1), *job.Spec.Parallelism)
	require.NotNil(t, job.Spec.Completions)
	assert.Equal(t, int32(1), *job.Spec.Completions)
	require.NotNil(t, job.Spec.BackoffLimit)
	assert.Equal(t, int32(6), *job.Spec.BackoffLimit)
}

// TestCreateJobFromExistingJob_AnnotationFiltering tests system annotation filtering.
func TestCreateJobFromExistingJob_AnnotationFiltering(t *testing.T) {
	sourceJob := createTestSourceJob()

	job, err := createJobFromExistingJob(sourceJob, "retry", nil)
	require.NoError(t, err)

	// System annotations should be filtered
	assert.NotContains(t, job.Annotations, "kubectl.kubernetes.io/last-applied-configuration")
	assert.NotContains(t, job.Annotations, "batch.kubernetes.io/job-tracking")

	// User annotations should be preserved
	assert.Equal(t, "Database migration job", job.Annotations["description"])
	assert.Equal(t, "3.2.1", job.Annotations["my-app/version"])
}

// TestCreateJobFromExistingJob_CustomAnnotationsMerge tests custom annotation merging.
func TestCreateJobFromExistingJob_CustomAnnotationsMerge(t *testing.T) {
	sourceJob := createTestSourceJob()

	customAnnotations := map[string]string{
		"triggered-by-user": "admin@example.com",
		"trigger-reason":    "hotfix-deployment",
	}

	job, err := createJobFromExistingJob(sourceJob, "retry", customAnnotations)
	require.NoError(t, err)

	// Custom annotations added
	assert.Equal(t, "admin@example.com", job.Annotations["triggered-by-user"])
	assert.Equal(t, "hotfix-deployment", job.Annotations["trigger-reason"])

	// User annotations from source still present
	assert.Equal(t, "Database migration job", job.Annotations["description"])

	// VorPilot tracking annotations still present (not overwritten by custom)
	assert.Equal(t, "true", job.Annotations[AnnRetriggered])
	assert.Contains(t, job.Annotations, AnnRetriggerTime)
}

// TestCreateJobFromExistingJob_EmptyLabels tests with source Job having no labels/annotations.
func TestCreateJobFromExistingJob_EmptyLabels(t *testing.T) {
	sourceJob := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "simple-job",
			Namespace: "default",
			UID:       types.UID("simple-uid"),
			// No labels, no annotations
		},
		Spec: batchv1.JobSpec{
			Template: corev1.PodTemplateSpec{
				// No labels in template either
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name:  "worker",
							Image: "worker:latest",
						},
					},
					RestartPolicy: corev1.RestartPolicyNever,
				},
			},
		},
	}

	job, err := createJobFromExistingJob(sourceJob, "retry", nil)
	require.NoError(t, err)
	require.NotNil(t, job)

	// Should not panic, tracking labels should still be added
	assert.Equal(t, "simple-job", job.Labels[AnnSourceJob])
	assert.Equal(t, TriggeredByValue, job.Labels[AnnTriggeredBy])

	// Tracking annotations should be present
	assert.Equal(t, "true", job.Annotations[AnnRetriggered])
	assert.Equal(t, "simple-uid", job.Annotations[AnnSourceJobUID])
}

// TestCreateJobFromExistingJob_SuspendReset tests that suspended source creates unsuspended Job.
func TestCreateJobFromExistingJob_SuspendReset(t *testing.T) {
	sourceJob := createTestSourceJob()
	// Explicitly set suspend to true
	suspend := true
	sourceJob.Spec.Suspend = &suspend

	job, err := createJobFromExistingJob(sourceJob, "retry", nil)
	require.NoError(t, err)

	require.NotNil(t, job.Spec.Suspend)
	assert.False(t, *job.Spec.Suspend, "retriggered Job must always be unsuspended")
}

// TestCreateJobFromExistingJob_OwnerReferencesNotCopied verifies ownerReferences are not copied.
func TestCreateJobFromExistingJob_OwnerReferencesNotCopied(t *testing.T) {
	sourceJob := createTestSourceJob()
	sourceJob.OwnerReferences = []metav1.OwnerReference{
		{
			APIVersion: "batch/v1",
			Kind:       "CronJob",
			Name:       "parent-cronjob",
			UID:        types.UID("parent-uid"),
		},
	}

	job, err := createJobFromExistingJob(sourceJob, "retry", nil)
	require.NoError(t, err)

	// ownerReferences should NOT be copied (new Job is independent)
	assert.Empty(t, job.OwnerReferences, "ownerReferences must not be copied")
}
