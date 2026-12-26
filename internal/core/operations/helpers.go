// Package operations provides shared helper functions for Kubernetes operations.
//
// This file contains shared utilities used by multiple operation handlers
// (CronJobHandler, JobHandler) for Job creation and naming:
//
// - generateJobName: Generate unique Job names from source name and prefix
// - validateJobNamePrefix: Validate Job name prefix against DNS-1123
// - applyJob: Create a Job in the cluster using dynamic client
// - isSystemAnnotation: Check if annotation key matches system prefix blocklist
//
// These functions were extracted from cronjob.go to enable reuse across
// CronJob TRIGGER and Job RETRIGGER operations.
package operations

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

type targetSelectorKind int

const (
	targetByLabel targetSelectorKind = iota
	targetByField
	targetByName
)

type targetSelection struct {
	kind     targetSelectorKind
	selector string
	names    []string
}

func resolveTargetNames(
	ctx context.Context,
	client dynamic.Interface,
	gvr schema.GroupVersionResource,
	namespace string,
	resourceName string,
	selection targetSelection,
) ([]string, error) {
	if selection.kind == targetByName {
		if len(selection.names) == 0 {
			return nil, fmt.Errorf("names list is empty")
		}
		return selection.names, nil
	}
	listOptions := metav1.ListOptions{}
	if selection.kind == targetByLabel {
		listOptions.LabelSelector = selection.selector
	} else {
		listOptions.FieldSelector = selection.selector
	}
	list, err := client.Resource(gvr).Namespace(namespace).List(ctx, listOptions)
	if err != nil {
		return nil, fmt.Errorf("failed to list %s: %w", resourceName, err)
	}
	names := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		names = append(names, item.GetName())
	}
	return names, nil
}

// generateJobName generates a unique Job name from source name and prefix.
//
// Parameters:
//   - sourceName: Name of the source resource (CronJob or Job)
//   - prefix: Prefix to add (e.g., "manual", "retry", "test")
//
// Returns:
//   - string: Generated Job name
//
// Format: {prefix}-{source-name}-{timestamp-millis}
//
// Example:
//   - Source: "daily-backup", Prefix: "manual" → "manual-daily-backup-1698765432123"
//   - Source: "hourly-cleanup", Prefix: "retry" → "retry-hourly-cleanup-1698765433456"
//
// The timestamp is in milliseconds and never repeats within this process
// (nextJobTimestamp): a bulk trigger creates Jobs a few at a time, and two
// names truncated alike in one millisecond would collide. A name another
// replica took is retried by createJobWithFreshName.
// Names are truncated to 63 characters (Kubernetes DNS-1123 limit) if needed.
func generateJobName(sourceName, prefix string) string {
	// Timestamp in Unix milliseconds format (13 digits for uniqueness)
	timestamp := nextJobTimestamp()

	var jobName string

	// If prefix is empty, don't add it
	if prefix == "" {
		// Format: source-name + "-" + timestamp
		jobName = fmt.Sprintf("%s-%d", sourceName, timestamp)
	} else {
		// Format: prefix + "-" + source-name + "-" + timestamp
		jobName = fmt.Sprintf("%s-%s-%d", prefix, sourceName, timestamp)
	}

	if len(jobName) <= 63 {
		return jobName
	}
	return truncatedJobName(sourceName, prefix, timestamp)
}

// lastJobTimestamp is the last millisecond a Job name of this process took.
var lastJobTimestamp atomic.Int64

// nextJobTimestamp is the current Unix millisecond, or one past the last one
// a Job name of this process took, whichever is later.
func nextJobTimestamp() int64 {
	for {
		last := lastJobTimestamp.Load()
		now := time.Now().UnixMilli()
		if now <= last {
			now = last + 1
		}
		if lastJobTimestamp.CompareAndSwap(last, now) {
			return now
		}
	}
}

// jobNameAttempts bounds createJobWithFreshName: a name taken by another
// replica in the same millisecond is rare, three in a row is not a race.
const jobNameAttempts = 3

// createJobWithFreshName creates the Job build returns, building it again
// with a fresh name when the API answers AlreadyExists (another Scout replica
// took the name in the same millisecond).
func createJobWithFreshName(
	ctx context.Context,
	client dynamic.Interface,
	namespace string,
	build func() (*batchv1.Job, error),
) (*batchv1.Job, error) {
	var err error
	for range jobNameAttempts {
		var job *batchv1.Job
		if job, err = build(); err != nil {
			return nil, err
		}
		var created *batchv1.Job
		if created, err = applyJob(ctx, client, namespace, job); !apierrors.IsAlreadyExists(err) {
			return created, err
		}
	}
	return nil, err
}

func truncatedJobName(sourceName, prefix string, timestamp int64) string {
	const timestampLen = 14 // "-" + 13 digits
	if prefix == "" {
		return formatJobNameWithinLimit(sourceName, "", 63-timestampLen, timestamp)
	}
	maxSourceLen := 63 - len(prefix) - 1 - timestampLen
	return formatJobNameWithinLimit(sourceName, prefix, maxSourceLen, timestamp)
}

func formatJobNameWithinLimit(sourceName, prefix string, maxSourceLen int, timestamp int64) string {
	if maxSourceLen <= 0 {
		return fmt.Sprintf("%d", timestamp)
	}
	if len(sourceName) > maxSourceLen {
		sourceName = sourceName[:maxSourceLen]
	}
	if prefix == "" {
		return fmt.Sprintf("%s-%d", sourceName, timestamp)
	}
	return fmt.Sprintf("%s-%s-%d", prefix, sourceName, timestamp)
}

// validateJobNamePrefix validates the Job name prefix.
//
// Parameters:
//   - prefix: The prefix to validate
//   - maxLen: Maximum allowed prefix length (45 for both Job and CronJob)
//
// Returns:
//   - error: Validation error, or nil if valid
//
// Validation rules:
//   - Empty prefix is allowed
//   - Must match DNS-1123 subdomain format
//   - Only lowercase alphanumeric characters and hyphens
//   - Must start with alphanumeric character
//   - Maximum length controlled by maxLen parameter
func validateJobNamePrefix(prefix string, maxLen int) error {
	if prefix == "" {
		return nil // Empty prefix is allowed
	}

	// Check length
	if len(prefix) > maxLen {
		return fmt.Errorf("prefix too long (max %d chars), got %d", maxLen, len(prefix))
	}

	// DNS-1123 subdomain format validation (relaxed for prefixes)
	// Pattern: [a-z0-9]([-a-z0-9]*)?
	// We allow trailing hyphen in prefix since it will be followed by source name
	matched := regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*)?$`).MatchString(prefix)
	if !matched {
		return fmt.Errorf("prefix must start with lowercase alphanumeric and contain only lowercase alphanumeric and hyphens")
	}

	return nil
}

// applyJob creates a Job in the cluster using dynamic client.
//
// Parameters:
//   - ctx: Request context for cancellation and timeout support
//   - client: Dynamic Kubernetes client
//   - namespace: Namespace where to create the Job
//   - job: Job object to create
//
// Returns:
//   - *batchv1.Job: The created Job with server-generated fields (UID, etc.)
//   - error: Error if creation fails
//
// Error handling:
//   - AlreadyExists: Job with same name already exists (duplicate)
//   - Invalid: Job spec is invalid
//   - Forbidden: Insufficient RBAC permissions
func applyJob(
	ctx context.Context,
	client dynamic.Interface,
	namespace string,
	job *batchv1.Job,
) (*batchv1.Job, error) {
	gvr := schema.GroupVersionResource{
		Group:    "batch",
		Version:  "v1",
		Resource: "jobs",
	}

	// Convert Job to unstructured
	unstructuredJob, err := runtime.DefaultUnstructuredConverter.ToUnstructured(job)
	if err != nil {
		return nil, fmt.Errorf("failed to convert Job to unstructured: %w", err)
	}

	obj := &unstructured.Unstructured{Object: unstructuredJob}

	// Create Job in cluster
	created, err := client.Resource(gvr).
		Namespace(namespace).
		Create(ctx, obj, metav1.CreateOptions{FieldManager: ActionFieldManager})
	if err != nil {
		return nil, fmt.Errorf("failed to create Job: %w", err)
	}

	// Convert back to typed Job
	var createdJob batchv1.Job
	err = runtime.DefaultUnstructuredConverter.FromUnstructured(
		created.Object, &createdJob)
	if err != nil {
		return nil, fmt.Errorf("failed to convert created Job: %w", err)
	}

	return &createdJob, nil
}

// systemAnnotationPrefixes defines annotation prefixes to filter when copying
// annotations from source resources. These are auto-generated by Kubernetes
// controllers, kubectl, and Helm — they should not be copied to new Jobs.
var systemAnnotationPrefixes = []string{
	"kubectl.kubernetes.io/",
	"batch.kubernetes.io/",
	"helm.sh/",
	"meta.helm.sh/",
	"kubernetes.io/",
}

// isSystemAnnotation checks if annotation key matches any system prefix.
//
// Parameters:
//   - key: Annotation key to check
//
// Returns:
//   - bool: true if the key starts with any system annotation prefix
func isSystemAnnotation(key string) bool {
	for _, prefix := range systemAnnotationPrefixes {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}
