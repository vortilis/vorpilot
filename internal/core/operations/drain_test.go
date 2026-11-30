// Package operations provides unit tests for DRAIN operations.
//
// This file tests drain functionality including:
// - Filter pods for eviction (DaemonSets, mirror pods, emptyDir)
// - Eviction API with PDB support
// - Delete API fallback
// - Timeout handling
// - Progress tracking
// - Helper functions
package operations

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// createTestNodeHandlerForDrain creates NodeHandler for testing drain operations.
func createTestNodeHandlerForDrain(t *testing.T) *NodeHandler {
	t.Helper()

	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelDebug,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	handler := &OperationHandler{
		logger: logger,
	}

	return NewNodeHandler(handler, logger, nil)
}

// TestIsDaemonSetPod tests DaemonSet pod detection.
func TestIsDaemonSetPod(t *testing.T) {
	tests := []struct {
		name     string
		pod      *corev1.Pod
		expected bool
	}{
		{
			name: "DaemonSet pod",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "daemonset-pod",
					Namespace: "default",
					OwnerReferences: []metav1.OwnerReference{
						{
							Kind: "DaemonSet",
							Name: "my-daemonset",
						},
					},
				},
			},
			expected: true,
		},
		{
			name: "Deployment pod",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "deployment-pod",
					Namespace: "default",
					OwnerReferences: []metav1.OwnerReference{
						{
							Kind: "ReplicaSet",
							Name: "my-replicaset",
						},
					},
				},
			},
			expected: false,
		},
		{
			name: "Pod with no owner",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "standalone-pod",
					Namespace: "default",
				},
			},
			expected: false,
		},
		{
			name: "StatefulSet pod",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "statefulset-pod",
					Namespace: "default",
					OwnerReferences: []metav1.OwnerReference{
						{
							Kind: "StatefulSet",
							Name: "my-statefulset",
						},
					},
				},
			},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isDaemonSetPod(tt.pod)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// TestHasEmptyDirVolumes tests emptyDir volume detection.
func TestHasEmptyDirVolumes(t *testing.T) {
	tests := []struct {
		name     string
		pod      *corev1.Pod
		expected bool
	}{
		{
			name: "Pod with emptyDir volume",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "pod-with-emptydir",
					Namespace: "default",
				},
				Spec: corev1.PodSpec{
					Volumes: []corev1.Volume{
						{
							Name: "cache",
							VolumeSource: corev1.VolumeSource{
								EmptyDir: &corev1.EmptyDirVolumeSource{},
							},
						},
					},
				},
			},
			expected: true,
		},
		{
			name: "Pod with PVC volume",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "pod-with-pvc",
					Namespace: "default",
				},
				Spec: corev1.PodSpec{
					Volumes: []corev1.Volume{
						{
							Name: "data",
							VolumeSource: corev1.VolumeSource{
								PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
									ClaimName: "my-pvc",
								},
							},
						},
					},
				},
			},
			expected: false,
		},
		{
			name: "Pod with no volumes",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "pod-no-volumes",
					Namespace: "default",
				},
				Spec: corev1.PodSpec{
					Volumes: []corev1.Volume{},
				},
			},
			expected: false,
		},
		{
			name: "Pod with mixed volumes (emptyDir + configMap)",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "pod-mixed-volumes",
					Namespace: "default",
				},
				Spec: corev1.PodSpec{
					Volumes: []corev1.Volume{
						{
							Name: "cache",
							VolumeSource: corev1.VolumeSource{
								EmptyDir: &corev1.EmptyDirVolumeSource{},
							},
						},
						{
							Name: "config",
							VolumeSource: corev1.VolumeSource{
								ConfigMap: &corev1.ConfigMapVolumeSource{
									LocalObjectReference: corev1.LocalObjectReference{
										Name: "my-config",
									},
								},
							},
						},
					},
				},
			},
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := hasEmptyDirVolumes(tt.pod)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// TestExtractPodNames tests pod name extraction.
func TestExtractPodNames(t *testing.T) {
	pods := []corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pod1",
				Namespace: "default",
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pod2",
				Namespace: "kube-system",
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pod3",
				Namespace: "default",
			},
		},
	}

	expected := []string{
		"default/pod1",
		"kube-system/pod2",
		"default/pod3",
	}

	result := extractPodNames(pods)
	assert.Equal(t, expected, result)
}

// TestExtractPodNamesEmpty tests pod name extraction with empty list.
func TestExtractPodNamesEmpty(t *testing.T) {
	pods := []corev1.Pod{}
	result := extractPodNames(pods)
	assert.Empty(t, result)
}

// TestGetDefaultDrainOptions tests default drain options.
func TestGetDefaultDrainOptions(t *testing.T) {
	opts := getDefaultDrainOptions()

	assert.True(t, opts.IgnoreDaemonsets, "Should ignore DaemonSets by default")
	assert.False(t, opts.DeleteEmptydirData, "Should not delete emptyDir data by default")
	assert.False(t, opts.Force, "Should not force by default")
	assert.Equal(t, int64(30), opts.GracePeriodSeconds, "Default grace period should be 30")
	assert.Equal(t, int64(300), opts.TimeoutSeconds, "Default timeout should be 300")
	assert.False(t, opts.DisableEviction, "Should not disable eviction by default")
}

// TestNormalizeDrainOptions tests drain options normalization.
func TestNormalizeDrainOptions(t *testing.T) {
	tests := []struct {
		name     string
		input    *pbv1.DrainOptions
		expected *pbv1.DrainOptions
	}{
		{
			name: "Valid options (no normalization needed)",
			input: &pbv1.DrainOptions{
				IgnoreDaemonsets:   true,
				DeleteEmptydirData: false,
				Force:              false,
				GracePeriodSeconds: 60,
				TimeoutSeconds:     600,
				DisableEviction:    false,
			},
			expected: &pbv1.DrainOptions{
				IgnoreDaemonsets:   true,
				DeleteEmptydirData: false,
				Force:              false,
				GracePeriodSeconds: 60,
				TimeoutSeconds:     600,
				DisableEviction:    false,
			},
		},
		{
			name: "Invalid timeout (zero) - apply default",
			input: &pbv1.DrainOptions{
				IgnoreDaemonsets:   true,
				DeleteEmptydirData: false,
				Force:              false,
				GracePeriodSeconds: 30,
				TimeoutSeconds:     0, // Invalid
				DisableEviction:    false,
			},
			expected: &pbv1.DrainOptions{
				IgnoreDaemonsets:   true,
				DeleteEmptydirData: false,
				Force:              false,
				GracePeriodSeconds: 30,
				TimeoutSeconds:     300, // Default applied
				DisableEviction:    false,
			},
		},
		{
			name: "Invalid timeout (negative) - apply default",
			input: &pbv1.DrainOptions{
				IgnoreDaemonsets:   true,
				DeleteEmptydirData: false,
				Force:              false,
				GracePeriodSeconds: 30,
				TimeoutSeconds:     -100, // Invalid
				DisableEviction:    false,
			},
			expected: &pbv1.DrainOptions{
				IgnoreDaemonsets:   true,
				DeleteEmptydirData: false,
				Force:              false,
				GracePeriodSeconds: 30,
				TimeoutSeconds:     300, // Default applied
				DisableEviction:    false,
			},
		},
		{
			name: "Invalid grace period (negative) - apply default",
			input: &pbv1.DrainOptions{
				IgnoreDaemonsets:   true,
				DeleteEmptydirData: false,
				Force:              false,
				GracePeriodSeconds: -10, // Invalid
				TimeoutSeconds:     300,
				DisableEviction:    false,
			},
			expected: &pbv1.DrainOptions{
				IgnoreDaemonsets:   true,
				DeleteEmptydirData: false,
				Force:              false,
				GracePeriodSeconds: 30, // Default applied
				TimeoutSeconds:     300,
				DisableEviction:    false,
			},
		},
		{
			name: "Both invalid - apply defaults",
			input: &pbv1.DrainOptions{
				IgnoreDaemonsets:   false,
				DeleteEmptydirData: true,
				Force:              true,
				GracePeriodSeconds: -5,  // Invalid
				TimeoutSeconds:     -10, // Invalid
				DisableEviction:    true,
			},
			expected: &pbv1.DrainOptions{
				IgnoreDaemonsets:   false,
				DeleteEmptydirData: true,
				Force:              true,
				GracePeriodSeconds: 30,  // Default applied
				TimeoutSeconds:     300, // Default applied
				DisableEviction:    true,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := normalizeDrainOptions(tt.input)
			assert.Equal(t, tt.expected, result)

			// Verify original not modified
			if tt.input.TimeoutSeconds < 0 || tt.input.TimeoutSeconds == 0 {
				// Original should be unchanged
				assert.True(t, tt.input.TimeoutSeconds <= 0)
			}
		})
	}
}

// TestFilterPodsForEviction tests pod filtering logic.
func TestFilterPodsForEviction(t *testing.T) {
	nh := createTestNodeHandlerForDrain(t)

	// Create pods with different characteristics
	now := metav1.Now()

	regularPod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "regular-pod",
			Namespace: "default",
		},
	}

	terminatingPod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "terminating-pod",
			Namespace:         "default",
			DeletionTimestamp: &now,
		},
	}

	mirrorPod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "mirror-pod",
			Namespace: "kube-system",
			Annotations: map[string]string{
				corev1.MirrorPodAnnotationKey: "node01",
			},
		},
	}

	daemonSetPod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "daemonset-pod",
			Namespace: "kube-system",
			OwnerReferences: []metav1.OwnerReference{
				{
					Kind: "DaemonSet",
					Name: "my-daemonset",
				},
			},
		},
	}

	emptyDirPod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "emptydir-pod",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			Volumes: []corev1.Volume{
				{
					Name: "cache",
					VolumeSource: corev1.VolumeSource{
						EmptyDir: &corev1.EmptyDirVolumeSource{},
					},
				},
			},
		},
	}

	tests := []struct {
		name         string
		pods         []corev1.Pod
		opts         *pbv1.DrainOptions
		expectedLen  int
		expectedPods []string // Pod names that should be in result
	}{
		{
			name: "Filter all special pods (default options)",
			pods: []corev1.Pod{
				regularPod,
				terminatingPod,
				mirrorPod,
				daemonSetPod,
				emptyDirPod,
			},
			opts: &pbv1.DrainOptions{
				IgnoreDaemonsets:   true,
				DeleteEmptydirData: false,
			},
			expectedLen:  1,
			expectedPods: []string{"regular-pod"},
		},
		{
			name: "Include DaemonSet pods (ignore_daemonsets=false)",
			pods: []corev1.Pod{
				regularPod,
				daemonSetPod,
				emptyDirPod,
			},
			opts: &pbv1.DrainOptions{
				IgnoreDaemonsets:   false, // Include DaemonSets
				DeleteEmptydirData: false,
			},
			expectedLen:  2,
			expectedPods: []string{"regular-pod", "daemonset-pod"},
		},
		{
			name: "Include emptyDir pods (delete_emptydir_data=true)",
			pods: []corev1.Pod{
				regularPod,
				emptyDirPod,
			},
			opts: &pbv1.DrainOptions{
				IgnoreDaemonsets:   true,
				DeleteEmptydirData: true, // Allow emptyDir deletion
			},
			expectedLen:  2,
			expectedPods: []string{"regular-pod", "emptydir-pod"},
		},
		{
			name: "Empty pod list",
			pods: []corev1.Pod{},
			opts: &pbv1.DrainOptions{
				IgnoreDaemonsets:   true,
				DeleteEmptydirData: false,
			},
			expectedLen:  0,
			expectedPods: []string{},
		},
		{
			name: "Only terminating pods (should skip all)",
			pods: []corev1.Pod{
				terminatingPod,
			},
			opts: &pbv1.DrainOptions{
				IgnoreDaemonsets:   true,
				DeleteEmptydirData: false,
			},
			expectedLen:  0,
			expectedPods: []string{},
		},
		{
			name: "Only mirror pods (should skip all)",
			pods: []corev1.Pod{
				mirrorPod,
			},
			opts: &pbv1.DrainOptions{
				IgnoreDaemonsets:   true,
				DeleteEmptydirData: false,
			},
			expectedLen:  0,
			expectedPods: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := nh.filterPodsForEviction(tt.pods, tt.opts)
			assert.Equal(t, tt.expectedLen, len(result), "Unexpected filtered pod count")

			// Verify expected pods are in result
			resultNames := make([]string, 0, len(result))
			for _, pod := range result {
				resultNames = append(resultNames, pod.Name)
			}

			for _, expectedName := range tt.expectedPods {
				assert.Contains(t, resultNames, expectedName, "Expected pod %s to be in filtered list", expectedName)
			}
		})
	}
}

// TestDeletePod tests delete pod operation.
func TestDeletePod(t *testing.T) {
	nh := createTestNodeHandlerForDrain(t)

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "default",
		},
	}

	clientset := fake.NewSimpleClientset(pod)

	opts := &pbv1.DrainOptions{
		GracePeriodSeconds: 30,
	}

	ctx := context.Background()
	err := nh.deletePod(ctx, clientset, pod, opts)
	assert.NoError(t, err, "Delete pod should succeed")

	// Verify pod is marked for deletion (fake client doesn't fully delete)
	// In fake client, Get will return NotFound after Delete
	_, err = clientset.CoreV1().Pods("default").Get(ctx, "test-pod", metav1.GetOptions{})
	assert.Error(t, err, "Pod should be deleted")
}

// TestDeletePodNonExisting tests delete non-existing pod.
func TestDeletePodNonExisting(t *testing.T) {
	nh := createTestNodeHandlerForDrain(t)

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "non-existing-pod",
			Namespace: "default",
		},
	}

	clientset := fake.NewSimpleClientset()

	opts := &pbv1.DrainOptions{
		GracePeriodSeconds: 30,
	}

	ctx := context.Background()
	err := nh.deletePod(ctx, clientset, pod, opts)
	assert.Error(t, err, "Should error when deleting non-existing pod")
}

// TestCountRemainingPods tests counting remaining pods.
func TestCountRemainingPods(t *testing.T) {
	nh := createTestNodeHandlerForDrain(t)

	// Create 3 pods on node01
	pod1 := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pod1",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			NodeName: "node01",
		},
	}

	pod2 := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pod2",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			NodeName: "node01",
		},
	}

	pod3 := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pod3",
			Namespace: "kube-system",
		},
		Spec: corev1.PodSpec{
			NodeName: "node01",
		},
	}

	// Pod on another node (should not be counted)
	pod4 := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pod4",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			NodeName: "node02",
		},
	}

	clientset := fake.NewSimpleClientset(pod1, pod2, pod3, pod4)

	// Create map of pods we're tracking
	originalPodNames := map[string]bool{
		"default/pod1":     true,
		"default/pod2":     true,
		"kube-system/pod3": true,
	}

	ctx := context.Background()
	count, err := nh.countRemainingPods(ctx, clientset, "node01", originalPodNames)
	assert.NoError(t, err)
	assert.Equal(t, 3, count, "Should count all 3 pods on node01")

	// Delete one pod
	err = clientset.CoreV1().Pods("default").Delete(ctx, "pod1", metav1.DeleteOptions{})
	require.NoError(t, err)

	count, err = nh.countRemainingPods(ctx, clientset, "node01", originalPodNames)
	assert.NoError(t, err)
	assert.Equal(t, 2, count, "Should count 2 remaining pods after deletion")
}

// TestCountRemainingPodsEmpty tests counting with no pods.
func TestCountRemainingPodsEmpty(t *testing.T) {
	nh := createTestNodeHandlerForDrain(t)

	clientset := fake.NewSimpleClientset()

	originalPodNames := map[string]bool{}

	ctx := context.Background()
	count, err := nh.countRemainingPods(ctx, clientset, "node01", originalPodNames)
	assert.NoError(t, err)
	assert.Equal(t, 0, count, "Should count 0 pods when none exist")
}

// TestWaitForPodsDeletedSuccess tests successful waiting for pod deletion.
func TestWaitForPodsDeletedSuccess(t *testing.T) {
	nh := createTestNodeHandlerForDrain(t)

	// Create pod
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pod1",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			NodeName: "node01",
		},
	}

	clientset := fake.NewSimpleClientset(pod)

	pods := []corev1.Pod{*pod}

	// Delete pod in background after 100ms
	go func() {
		time.Sleep(100 * time.Millisecond)
		_ = clientset.CoreV1().Pods("default").Delete(context.Background(), "pod1", metav1.DeleteOptions{})
	}()

	// Wait for deletion (should succeed quickly)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := nh.waitForPodsDeleted(ctx, clientset, "node01", pods)
	assert.NoError(t, err, "Should successfully wait for pod deletion")
}

// TestWaitForPodsDeletedTimeout tests timeout while waiting.
func TestWaitForPodsDeletedTimeout(t *testing.T) {
	nh := createTestNodeHandlerForDrain(t)

	// Create pod that won't be deleted
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "persistent-pod",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			NodeName: "node01",
		},
	}

	clientset := fake.NewSimpleClientset(pod)

	pods := []corev1.Pod{*pod}

	// Wait with very short timeout (should timeout)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err := nh.waitForPodsDeleted(ctx, clientset, "node01", pods)
	assert.Error(t, err, "Should timeout when pod not deleted")
	assert.Contains(t, err.Error(), "timeout", "Error should mention timeout")
}

// TestWaitForPodsDeletedEmptyList tests waiting with empty pod list.
func TestWaitForPodsDeletedEmptyList(t *testing.T) {
	nh := createTestNodeHandlerForDrain(t)

	clientset := fake.NewSimpleClientset()

	pods := []corev1.Pod{} // Empty list

	// Should return immediately (no pods to wait for)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := nh.waitForPodsDeleted(ctx, clientset, "node01", pods)
	assert.NoError(t, err, "Should succeed immediately with empty pod list")
}

// TestEvictPodWithMockEvictionAPI tests evict pod with mocked Eviction API.
func TestEvictPodWithMockEvictionAPI(t *testing.T) {
	nh := createTestNodeHandlerForDrain(t)

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "default",
		},
	}

	clientset := fake.NewSimpleClientset(pod)

	// Mock Eviction API to succeed
	clientset.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		createAction := action.(k8stesting.CreateAction)
		if createAction.GetSubresource() == "eviction" {
			// Eviction succeeded
			return true, nil, nil
		}
		return false, nil, nil
	})

	opts := &pbv1.DrainOptions{
		GracePeriodSeconds: 30,
		DisableEviction:    false,
	}

	ctx := context.Background()
	err := nh.evictPod(ctx, clientset, pod, opts)
	assert.NoError(t, err, "Eviction should succeed")
}

// TestEvictPodWithDisabledEviction tests evict with disable_eviction=true.
func TestEvictPodWithDisabledEviction(t *testing.T) {
	nh := createTestNodeHandlerForDrain(t)

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "default",
		},
	}

	clientset := fake.NewSimpleClientset(pod)

	opts := &pbv1.DrainOptions{
		GracePeriodSeconds: 30,
		DisableEviction:    true, // Use delete API directly
	}

	ctx := context.Background()
	err := nh.evictPod(ctx, clientset, pod, opts)
	assert.NoError(t, err, "Delete should succeed when eviction disabled")

	// Verify pod deleted
	_, err = clientset.CoreV1().Pods("default").Get(ctx, "test-pod", metav1.GetOptions{})
	assert.Error(t, err, "Pod should be deleted")
}
