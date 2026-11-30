// Package metrics - change_detection_test.go
//
// Augmented coverage for the change-detection seam:
// resourcesChanged / resourceListsEqual compare the whole-pod
// PodRequests/PodLimits ResourceLists, so init-container, native-sidecar
// (KEP-753), Pod.Spec.Overhead and non-cpu/mem resource edits are all detected
// — a previously-latent bug.
package metrics

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// gpuContainer builds a container that also requests a non-cpu/mem resource.
func gpuContainer(name, cpu, mem, gpu string) corev1.Container {
	c := container(name, cpu, mem)
	c.Resources.Requests[corev1.ResourceName("nvidia.com/gpu")] = resource.MustParse(gpu)
	c.Resources.Limits[corev1.ResourceName("nvidia.com/gpu")] = resource.MustParse(gpu)
	return c
}

func TestResourceListsEqual(t *testing.T) {
	base := corev1.ResourceList{
		corev1.ResourceCPU:    resource.MustParse("200m"),
		corev1.ResourceMemory: resource.MustParse("256Mi"),
	}

	t.Run("identical", func(t *testing.T) {
		other := corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("200m"),
			corev1.ResourceMemory: resource.MustParse("256Mi"),
		}
		assert.True(t, resourceListsEqual(base, other))
	})
	t.Run("value differs", func(t *testing.T) {
		other := corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("201m"),
			corev1.ResourceMemory: resource.MustParse("256Mi"),
		}
		assert.False(t, resourceListsEqual(base, other))
	})
	t.Run("keyset size differs", func(t *testing.T) {
		other := corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m")}
		assert.False(t, resourceListsEqual(base, other))
	})
	t.Run("same size, different key", func(t *testing.T) {
		other := corev1.ResourceList{
			corev1.ResourceCPU:              resource.MustParse("200m"),
			corev1.ResourceEphemeralStorage: resource.MustParse("256Mi"),
		}
		assert.False(t, resourceListsEqual(base, other))
	})
	t.Run("equal quantities, different scale", func(t *testing.T) {
		// 1024Mi == 1Gi — Cmp-based equality is value-, not string-based.
		a := corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1024Mi")}
		b := corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1Gi")}
		assert.True(t, resourceListsEqual(a, b))
	})
}

func TestResourcesChanged(t *testing.T) {
	t.Run("no change", func(t *testing.T) {
		p := &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{container("app", "200m", "256Mi")}}}
		assert.False(t, resourcesChanged(p, p.DeepCopy()))
	})

	t.Run("regular container cpu change", func(t *testing.T) {
		oldPod := &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{container("app", "200m", "256Mi")}}}
		newPod := &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{container("app", "300m", "256Mi")}}}
		assert.True(t, resourcesChanged(oldPod, newPod))
	})

	// Classic-init edit ABOVE the running total — invisible to a regular-only
	// comparison, the previously-latent bug.
	t.Run("classic-init only change", func(t *testing.T) {
		oldPod := &corev1.Pod{Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{container("init", "500m", "512Mi")},
			Containers:     []corev1.Container{container("app", "200m", "256Mi")},
		}}
		newPod := &corev1.Pod{Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{container("init", "800m", "512Mi")},
			Containers:     []corev1.Container{container("app", "200m", "256Mi")},
		}}
		assert.True(t, resourcesChanged(oldPod, newPod))
	})

	t.Run("native-sidecar only change", func(t *testing.T) {
		always := corev1.ContainerRestartPolicyAlways
		mk := func(cpu string) *corev1.Pod {
			sc := container("sidecar", cpu, "64Mi")
			sc.RestartPolicy = &always
			return &corev1.Pod{Spec: corev1.PodSpec{
				InitContainers: []corev1.Container{sc},
				Containers:     []corev1.Container{container("app", "200m", "256Mi")},
			}}
		}
		assert.True(t, resourcesChanged(mk("100m"), mk("150m")))
	})

	t.Run("pod-overhead only change", func(t *testing.T) {
		mk := func(cpu string) *corev1.Pod {
			return &corev1.Pod{Spec: corev1.PodSpec{
				Overhead:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu)},
				Containers: []corev1.Container{container("app", "200m", "256Mi")},
			}}
		}
		assert.True(t, resourcesChanged(mk("50m"), mk("75m")))
	})

	// A non-cpu/mem resource edit (gpu) with cpu/mem untouched — the second
	// previously-latent arm of the same bug.
	t.Run("non-cpu/mem resource only change", func(t *testing.T) {
		oldPod := &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{gpuContainer("app", "200m", "256Mi", "1")}}}
		newPod := &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{gpuContainer("app", "200m", "256Mi", "2")}}}
		assert.True(t, resourcesChanged(oldPod, newPod))
	})

	// Limits-only edit (requests identical) — the second ResourceList arm.
	t.Run("limits-only change", func(t *testing.T) {
		oldPod := &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "app",
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m")},
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("400m")},
			},
		}}}}
		newPod := &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "app",
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m")},
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("500m")},
			},
		}}}}
		assert.True(t, resourcesChanged(oldPod, newPod))
	})
}
