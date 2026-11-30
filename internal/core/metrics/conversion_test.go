// Package metrics - conversion_test.go
//
// Characterization tests for per-pod requests/limits summation via
// k8s.io/component-helpers/resource.PodRequests/PodLimits.
// Pins the kubectl-parity values for regular / classic-init / native-sidecar
// (KEP-753) / pod-overhead / mixed multi-resource pods — the accepted cpu/mem
// shift is intentional and documented here.
package metrics

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	resourcehelper "k8s.io/component-helpers/resource"
)

func container(name, cpu, mem string) corev1.Container {
	return corev1.Container{
		Name: name,
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse(cpu),
				corev1.ResourceMemory: resource.MustParse(mem),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse(cpu),
				corev1.ResourceMemory: resource.MustParse(mem),
			},
		},
	}
}

func TestPodRequests_RegularOnly(t *testing.T) {
	pod := &corev1.Pod{Spec: corev1.PodSpec{
		Containers: []corev1.Container{container("a", "100m", "128Mi"), container("b", "200m", "256Mi")},
	}}
	req := resourcehelper.PodRequests(pod, resourcehelper.PodResourcesOptions{})
	assert.Equal(t, "300m", req.Cpu().String())
	assert.Equal(t, "384Mi", req.Memory().String())
}

func TestPodRequests_ClassicInit(t *testing.T) {
	// Classic init (no restartPolicy): PodRequests = max(init-prefix, Σ regular).
	pod := &corev1.Pod{Spec: corev1.PodSpec{
		InitContainers: []corev1.Container{container("init", "500m", "512Mi")},
		Containers:     []corev1.Container{container("app", "200m", "256Mi")},
	}}
	req := resourcehelper.PodRequests(pod, resourcehelper.PodResourcesOptions{})
	assert.Equal(t, "500m", req.Cpu().String())     // max(500m, 200m)
	assert.Equal(t, "512Mi", req.Memory().String()) // max(512Mi, 256Mi)
}

func TestPodRequests_NativeSidecar(t *testing.T) {
	// KEP-753 restartable init (restartPolicy=Always) counts into the running total.
	always := corev1.ContainerRestartPolicyAlways
	sidecar := container("sidecar", "100m", "64Mi")
	sidecar.RestartPolicy = &always
	pod := &corev1.Pod{Spec: corev1.PodSpec{
		InitContainers: []corev1.Container{sidecar},
		Containers:     []corev1.Container{container("app", "200m", "256Mi")},
	}}
	req := resourcehelper.PodRequests(pod, resourcehelper.PodResourcesOptions{})
	assert.Equal(t, "300m", req.Cpu().String())     // 100m sidecar + 200m app
	assert.Equal(t, "320Mi", req.Memory().String()) // 64Mi + 256Mi
}

func TestPodRequests_PodOverhead(t *testing.T) {
	// Pod.Spec.Overhead adds to the total (absent in the old hand-rolled sum).
	pod := &corev1.Pod{Spec: corev1.PodSpec{
		Overhead:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m"), corev1.ResourceMemory: resource.MustParse("32Mi")},
		Containers: []corev1.Container{container("app", "200m", "256Mi")},
	}}
	req := resourcehelper.PodRequests(pod, resourcehelper.PodResourcesOptions{})
	assert.Equal(t, "250m", req.Cpu().String())     // 200m + 50m overhead
	assert.Equal(t, "288Mi", req.Memory().String()) // 256Mi + 32Mi overhead
}

func TestPodRequests_MixedMultiResource(t *testing.T) {
	// Requests carries cpu, memory, ephemeral-storage and nvidia.com/gpu keys.
	pod := &corev1.Pod{Spec: corev1.PodSpec{
		Containers: []corev1.Container{{
			Name: "app",
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:                    resource.MustParse("200m"),
					corev1.ResourceMemory:                 resource.MustParse("256Mi"),
					corev1.ResourceEphemeralStorage:       resource.MustParse("2Gi"),
					corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("1"),
				},
			},
		}},
	}}
	req := resourcehelper.PodRequests(pod, resourcehelper.PodResourcesOptions{})
	assert.Equal(t, "200m", req.Cpu().String())
	// Map-index yields a non-addressable Quantity value; bind to a local for the
	// pointer-receiver String().
	ephemeral := req[corev1.ResourceEphemeralStorage]
	assert.Equal(t, "2Gi", ephemeral.String())
	gpu := req[corev1.ResourceName("nvidia.com/gpu")]
	assert.Equal(t, "1", gpu.String())
	// Accumulation across pods into a node's ResourceList: PodSummary
	// (informer/pod_summary_test.go).
}
