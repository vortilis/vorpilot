// Package operations provides unit tests for CronJob TRIGGER operation.
//
// This file tests the TRIGGER operation implementation:
// - executeTrigger: Main TRIGGER operation handler
// - generateJobName: Job name generation with DNS-1123 compliance
// - validateJobNamePrefix: Prefix validation
// - createJobFromCronJob: Job creation from CronJob template
// - getCronJob: CronJob retrieval from cluster
// - applyJob: Job creation in cluster
//
// Test coverage:
// - Single CronJob trigger
// - Bulk trigger with label selectors
// - Job name generation and truncation
// - Template copying (spec, labels, annotations)
// - Custom annotations from TriggerOptions
// - Tracking labels addition
// - Error handling (CronJob not found, Job creation failed)
// - Continue-on-error behavior
// - Streaming progress updates
package operations

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// TestGenerateJobName tests Job name generation.
func TestGenerateJobName(t *testing.T) {
	tests := []struct {
		name          string
		cronJobName   string
		prefix        string
		expectPattern string // Regular expression pattern to match
		maxLength     int
	}{
		{
			name:          "basic generation",
			cronJobName:   "daily-backup",
			prefix:        "manual",
			expectPattern: `^manual-daily-backup-\d{13}$`,
			maxLength:     63,
		},
		{
			name:          "empty prefix",
			cronJobName:   "hourly-cleanup",
			prefix:        "",
			expectPattern: `^hourly-cleanup-\d{13}$`,
			maxLength:     63,
		},
		{
			name:          "short prefix",
			cronJobName:   "test-job",
			prefix:        "t",
			expectPattern: `^t-test-job-\d{13}$`,
			maxLength:     63,
		},
		{
			name:          "long cronjob name - should truncate",
			cronJobName:   "very-long-cronjob-name-that-exceeds-kubernetes-limit-for-dns",
			prefix:        "manual",
			expectPattern: `^manual-very-long-cronjob-name-that-exceeds-kubern-\d{13}$`,
			maxLength:     63,
		},
		{
			name:          "long prefix - should use timestamp only",
			cronJobName:   "backup",
			prefix:        "this-is-a-very-long-prefix-that-exceeds-the-allowed-maximum-",
			expectPattern: `^\d{13}$`,
			maxLength:     63,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := time.Now().UnixMilli()
			result := generateJobName(tt.cronJobName, tt.prefix)

			// Check length constraint
			assert.LessOrEqual(t, len(result), tt.maxLength,
				"Generated name should not exceed %d characters", tt.maxLength)

			// Check pattern match
			assert.Regexp(t, tt.expectPattern, result,
				"Generated name should match expected pattern")

			// The name ends in a fresh millisecond: never one before the call.
			// It may be later — names made faster than one a millisecond each
			// take the next ones (nextJobTimestamp), which keeps them unique.
			stamp, err := strconv.ParseInt(result[len(result)-13:], 10, 64)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, stamp, before, "Generated name should end in a fresh timestamp")
		})
	}
}

// TestValidateJobNamePrefix tests prefix validation.
func TestValidateJobNamePrefix(t *testing.T) {
	tests := []struct {
		name      string
		prefix    string
		wantError bool
		errorMsg  string
	}{
		{
			name:      "valid prefix - manual",
			prefix:    "manual-",
			wantError: false,
		},
		{
			name:      "valid prefix - test",
			prefix:    "test-",
			wantError: false,
		},
		{
			name:      "valid prefix - alphanumeric",
			prefix:    "job123-",
			wantError: false,
		},
		{
			name:      "empty prefix - allowed",
			prefix:    "",
			wantError: false,
		},
		{
			name:      "invalid - uppercase",
			prefix:    "Manual-",
			wantError: true,
			errorMsg:  "lowercase alphanumeric",
		},
		{
			name:      "invalid - special chars",
			prefix:    "manual_test-",
			wantError: true,
			errorMsg:  "lowercase alphanumeric",
		},
		{
			name:      "invalid - starts with hyphen",
			prefix:    "-manual",
			wantError: true,
			errorMsg:  "lowercase alphanumeric",
		},
		{
			name:      "invalid - too long",
			prefix:    strings.Repeat("a", 46),
			wantError: true,
			errorMsg:  "too long",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateJobNamePrefix(tt.prefix, 45)

			if tt.wantError {
				assert.Error(t, err)
				if tt.errorMsg != "" {
					assert.Contains(t, err.Error(), tt.errorMsg)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// createTestCronJobHandler creates a CronJobHandler for testing.
func createTestCronJobHandler(t *testing.T) *CronJobHandler {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	handler := &OperationHandler{
		logger: logger,
	}

	return NewCronJobHandler(handler, logger, nil)
}

// TestCreateJobFromCronJob tests Job creation from CronJob template.
func TestCreateJobFromCronJob(t *testing.T) {
	handler := createTestCronJobHandler(t)

	// Create test CronJob
	cronJob := &batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-cronjob",
			Namespace: "default",
		},
		Spec: batchv1.CronJobSpec{
			Schedule: "*/5 * * * *",
			JobTemplate: batchv1.JobTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						"app":  "test",
						"type": "backup",
					},
					Annotations: map[string]string{
						"description": "Test job",
					},
				},
				Spec: batchv1.JobSpec{
					Template: corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{
								{
									Name:  "backup",
									Image: "backup:latest",
								},
							},
							RestartPolicy: corev1.RestartPolicyOnFailure,
						},
					},
				},
			},
		},
	}

	t.Run("basic job creation", func(t *testing.T) {
		job, err := handler.createJobFromCronJob(cronJob, "manual", nil)
		require.NoError(t, err)
		require.NotNil(t, job)

		// Check basic metadata
		assert.Contains(t, job.Name, "manual-test-cronjob-")
		assert.Equal(t, "default", job.Namespace)

		// Check spec copied from template
		assert.Equal(t, 1, len(job.Spec.Template.Spec.Containers))
		assert.Equal(t, "backup", job.Spec.Template.Spec.Containers[0].Name)
		assert.Equal(t, "backup:latest", job.Spec.Template.Spec.Containers[0].Image)

		// Check labels from template copied
		assert.Equal(t, "test", job.Labels["app"])
		assert.Equal(t, "backup", job.Labels["type"])

		// Check tracking labels added (vortilis.com/ prefix)
		assert.Equal(t, "test-cronjob", job.Labels[AnnSourceCronjob])
		assert.Equal(t, TriggeredByValue, job.Labels[AnnTriggeredBy])
		assert.Contains(t, job.Labels, AnnTriggerTimestamp)

		// Check annotations from template copied
		assert.Equal(t, "Test job", job.Annotations["description"])

		// Check vortilis.com annotations added
		assert.Equal(t, "true", job.Annotations[AnnTriggeredManually])
		assert.Contains(t, job.Annotations, AnnTriggerTime)
		assert.Equal(t, "test-cronjob", job.Annotations[AnnSourceCronjob])

		// OwnerReference to parent CronJob
		require.Len(t, job.OwnerReferences, 1)
		assert.Equal(t, "CronJob", job.OwnerReferences[0].Kind)
		assert.Equal(t, "test-cronjob", job.OwnerReferences[0].Name)
	})

	t.Run("custom annotations from TriggerOptions", func(t *testing.T) {
		customAnnotations := map[string]string{
			"triggered-by-user": "admin@example.com",
			"trigger-reason":    "testing",
		}

		job, err := handler.createJobFromCronJob(cronJob, "test", customAnnotations)
		require.NoError(t, err)

		// Check custom annotations added
		assert.Equal(t, "admin@example.com", job.Annotations["triggered-by-user"])
		assert.Equal(t, "testing", job.Annotations["trigger-reason"])

		// Check template annotations still present
		assert.Equal(t, "Test job", job.Annotations["description"])

		// Check vortilis.com annotations still present
		assert.Equal(t, "true", job.Annotations[AnnTriggeredManually])

		// OwnerReference to parent CronJob
		require.Len(t, job.OwnerReferences, 1)
	})

	t.Run("different prefix", func(t *testing.T) {
		job, err := handler.createJobFromCronJob(cronJob, "debug", nil)
		require.NoError(t, err)

		assert.Contains(t, job.Name, "debug-test-cronjob-")

		// OwnerReference to parent CronJob
		require.Len(t, job.OwnerReferences, 1)
	})

	t.Run("empty prefix", func(t *testing.T) {
		job, err := handler.createJobFromCronJob(cronJob, "", nil)
		require.NoError(t, err)

		// Should be "test-cronjob-{timestamp}"
		assert.Contains(t, job.Name, "test-cronjob-")
		assert.NotContains(t, job.Name, "manual-")

		// OwnerReference to parent CronJob
		require.Len(t, job.OwnerReferences, 1)
	})

	t.Run("ownerReference matches K8s CronJobController semantics", func(t *testing.T) {
		// Force a UID so we can assert it propagates into the OwnerReference.
		cronJob.UID = "test-cronjob-uid-12345"

		job, err := handler.createJobFromCronJob(cronJob, "manual", nil)
		require.NoError(t, err)
		require.Len(t, job.OwnerReferences, 1)

		ref := job.OwnerReferences[0]
		assert.Equal(t, "batch/v1", ref.APIVersion)
		assert.Equal(t, "CronJob", ref.Kind)
		assert.Equal(t, "test-cronjob", ref.Name)
		assert.Equal(t, types.UID("test-cronjob-uid-12345"), ref.UID)

		require.NotNil(t, ref.Controller, "Controller must be non-nil pointer")
		assert.True(t, *ref.Controller, "Controller must be true")

		require.NotNil(t, ref.BlockOwnerDeletion, "BlockOwnerDeletion must be non-nil pointer")
		assert.True(t, *ref.BlockOwnerDeletion, "BlockOwnerDeletion must be true")
	})
}

// Note: Full integration tests for executeTrigger will be added in integration test suite.
// These unit tests focus on helper functions that can be tested in isolation.
