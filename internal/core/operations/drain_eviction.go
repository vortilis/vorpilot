// Package operations - drain_eviction.go
//
// Pod eviction mechanics for the DRAIN operation:
//   - filterPodsForEviction: applies DrainOptions rules (skip terminating,
//     mirror pods, DaemonSets, emptyDir volumes) → eviction candidate list
//   - evictPod: Eviction API (respects PDB) → falls back to Delete API on
//     429 (force=true) or 404; direct Delete when disable_eviction=true
//   - deletePod: low-level Delete API (does NOT respect PDB)
//   - waitForPodsDeleted: polls every 2s until all evicted pods are gone
//     or ctx times out
//   - countRemainingPods: counts how many of the original pods still exist
//     on the node (used by waitForPodsDeleted)
//
// Orchestration (executeDrain + drainNode) lives in drain.go.
// Small predicates & proto helpers live in drain_helpers.go.
package operations

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	k8sclient "k8s.io/client-go/kubernetes"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// filterPodsForEviction filters pods list for eviction based on DrainOptions.
//
// Parameters:
//   - pods: List of all pods on the node
//   - opts: DrainOptions controlling filtering
//
// Returns:
//   - []corev1.Pod: Filtered list of pods to evict
//
// Filtering rules:
//   - Skip pods already terminating (DeletionTimestamp != nil)
//   - Skip mirror pods (static pods managed by kubelet)
//   - Skip DaemonSet pods if ignore_daemonsets=true
//   - Skip pods with emptyDir volumes if delete_emptydir_data=false
func (nh *NodeHandler) filterPodsForEviction(
	pods []corev1.Pod,
	opts *pbv1.DrainOptions,
) []corev1.Pod {
	var filtered []corev1.Pod

	for _, pod := range pods {
		// Skip already terminating pods
		if pod.DeletionTimestamp != nil {
			nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"pod":       pod.Name,
				"namespace": pod.Namespace,
			}).Debug("Skipping terminating pod")
			continue
		}

		// Skip mirror pods (static pods)
		if _, isMirror := pod.Annotations[corev1.MirrorPodAnnotationKey]; isMirror {
			nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"pod":       pod.Name,
				"namespace": pod.Namespace,
			}).Debug("Skipping mirror pod (static pod)")
			continue
		}

		// Skip DaemonSet pods if ignore_daemonsets=true
		if opts.IgnoreDaemonsets && isDaemonSetPod(&pod) {
			nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"pod":       pod.Name,
				"namespace": pod.Namespace,
			}).Debug("Skipping DaemonSet pod (ignore_daemonsets=true)")
			continue
		}

		// Check emptyDir volumes
		if !opts.DeleteEmptydirData && hasEmptyDirVolumes(&pod) {
			// Skip pod with emptyDir if delete_emptydir_data=false
			nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"pod":       pod.Name,
				"namespace": pod.Namespace,
			}).Warn("Skipping pod with emptyDir volumes (delete_emptydir_data=false)")
			continue
		}

		// Include pod for eviction
		filtered = append(filtered, pod)
	}

	return filtered
}

// evictPod evicts a single pod using Eviction API or Delete API.
//
// Parameters:
//   - ctx: Context with timeout
//   - clientset: Kubernetes typed clientset
//   - pod: Pod to evict
//   - opts: DrainOptions controlling eviction behavior
//
// Returns:
//   - error: Error if eviction fails
//
// Eviction strategy:
//  1. Try Eviction API (respects PodDisruptionBudget)
//  2. If PDB violation (429 TooManyRequests):
//     - force=true → fallback to delete API
//     - force=false → return error
//  3. If Eviction API not supported (404) → fallback to delete API
//  4. If disable_eviction=true → use delete API directly
//
// Eviction API benefits:
//   - Respects PodDisruptionBudget (maintains availability)
//   - Graceful termination
//   - Returns 429 on PDB violation (safe)
//
// Delete API:
//   - Does NOT respect PDB (can break availability)
//   - Always succeeds (if permissions allow)
//   - Used as fallback or when force=true
func (nh *NodeHandler) evictPod(
	ctx context.Context,
	clientset k8sclient.Interface,
	pod *corev1.Pod,
	opts *pbv1.DrainOptions,
) error {
	if opts.DisableEviction {
		nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"pod":       pod.Name,
			"namespace": pod.Namespace,
		}).Debug("Using delete API (disable_eviction=true)")
		return nh.deletePod(ctx, clientset, pod, opts)
	}
	eviction := &policyv1.Eviction{
		ObjectMeta: metav1.ObjectMeta{Name: pod.Name, Namespace: pod.Namespace},
		DeleteOptions: &metav1.DeleteOptions{
			GracePeriodSeconds: &opts.GracePeriodSeconds,
		},
	}
	if err := clientset.CoreV1().Pods(pod.Namespace).EvictV1(ctx, eviction); err != nil {
		return nh.handleEvictionError(ctx, clientset, pod, opts, err)
	}
	return nil
}

func (nh *NodeHandler) handleEvictionError(
	ctx context.Context,
	clientset k8sclient.Interface,
	pod *corev1.Pod,
	opts *pbv1.DrainOptions,
	err error,
) error {
	if apierrors.IsTooManyRequests(err) {
		nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"pod": pod.Name, "namespace": pod.Namespace, "force": opts.Force,
		}).Warn("PodDisruptionBudget violation")
		if !opts.Force {
			return fmt.Errorf("PodDisruptionBudget violation: %w", err)
		}
		nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"pod": pod.Name, "namespace": pod.Namespace,
		}).Warn("Force mode: ignoring PDB, using delete API")
		return nh.deletePod(ctx, clientset, pod, opts)
	}
	if apierrors.IsNotFound(err) {
		nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"pod": pod.Name, "namespace": pod.Namespace,
		}).Debug("Eviction API not supported, using delete API")
		return nh.deletePod(ctx, clientset, pod, opts)
	}
	return fmt.Errorf("eviction failed: %w", err)
}

// deletePod deletes a pod using Delete API (fallback, does NOT respect PDB).
//
// Parameters:
//   - ctx: Context with timeout
//   - clientset: Kubernetes typed clientset
//   - pod: Pod to delete
//   - opts: DrainOptions containing grace period
//
// Returns:
//   - error: Error if delete fails
//
// Warning:
//   - Does NOT respect PodDisruptionBudget
//   - Can break application availability
//   - Use only as fallback or when force=true
func (nh *NodeHandler) deletePod(
	ctx context.Context,
	clientset k8sclient.Interface,
	pod *corev1.Pod,
	opts *pbv1.DrainOptions,
) error {
	deleteOptions := metav1.DeleteOptions{
		GracePeriodSeconds: &opts.GracePeriodSeconds,
	}

	err := clientset.CoreV1().Pods(pod.Namespace).Delete(
		ctx, pod.Name, deleteOptions)
	if err != nil {
		return fmt.Errorf("delete failed: %w", err)
	}

	return nil
}

// waitForPodsDeleted waits for all evicted pods to be deleted.
//
// Parameters:
//   - ctx: Context with timeout
//   - clientset: Kubernetes typed clientset
//   - nodeName: Name of node being drained
//   - pods: List of pods that were evicted
//
// Returns:
//   - error: Error if timeout exceeded or API fails
//
// Behavior:
//   - Polls every 2 seconds
//   - Checks if any of the evicted pods still exist on the node
//   - Returns when all pods are deleted or context timeout
//   - If pods list is empty, returns immediately (nothing to wait for)
func (nh *NodeHandler) waitForPodsDeleted(
	ctx context.Context,
	clientset k8sclient.Interface,
	nodeName string,
	pods []corev1.Pod,
) error {
	// If no pods to wait for, return immediately
	if len(pods) == 0 {
		return nil
	}

	// Create map of pod names for fast lookup
	podNames := make(map[string]bool)
	for _, pod := range pods {
		key := pod.Namespace + "/" + pod.Name
		podNames[key] = true
	}

	// Poll every 2 seconds
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("timeout waiting for pods deletion: %w", ctx.Err())

		case <-ticker.C:
			// Check if all pods are gone
			remaining, err := nh.countRemainingPods(ctx, clientset, nodeName, podNames)
			if err != nil {
				// Log error but continue (best effort)
				nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
					"node_name": nodeName,
					"error":     err.Error(),
				}).Warn("Failed to count remaining pods, retrying")
				continue
			}

			if remaining == 0 {
				// All pods deleted, success
				return nil
			}

			// Log progress
			nh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"node_name": nodeName,
				"remaining": remaining,
			}).Debug("Waiting for pods deletion")
		}
	}
}

// countRemainingPods counts how many of the original pods still exist on the node.
//
// Parameters:
//   - ctx: Context with timeout
//   - clientset: Kubernetes typed clientset
//   - nodeName: Name of node
//   - originalPodNames: Map of original pod names (namespace/name → true)
//
// Returns:
//   - int: Count of pods still remaining
//   - error: Error if API fails
func (nh *NodeHandler) countRemainingPods(
	ctx context.Context,
	clientset k8sclient.Interface,
	nodeName string,
	originalPodNames map[string]bool,
) (int, error) {
	fieldSelector := fields.SelectorFromSet(fields.Set{
		"spec.nodeName": nodeName,
	})

	podList, err := clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{
		FieldSelector: fieldSelector.String(),
	})
	if err != nil {
		return len(originalPodNames), fmt.Errorf("failed to list pods: %w", err)
	}

	// Count how many original pods still exist
	count := 0
	for _, pod := range podList.Items {
		key := pod.Namespace + "/" + pod.Name
		if originalPodNames[key] {
			count++
		}
	}

	return count, nil
}
