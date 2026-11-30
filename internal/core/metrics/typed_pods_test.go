// typed_pods_test.go — the aggregators read pods as *corev1.Pod
// (typed delivery — from a NamespaceSet too) and as
// Unstructured (kill switch, a set's metadata-only tombstone). Both forms must
// give the same spec metrics, owner and key, including init containers,
// sidecars and tombstones.
package metrics

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/cache"
)

func typedTestPod() *corev1.Pod {
	always := corev1.ContainerRestartPolicyAlways
	controller := true
	req := func(cpu, mem string) corev1.ResourceRequirements {
		return corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(mem)},
			Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("1Gi")},
		}
	}
	return &corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name: "web-7d9f-abc", Namespace: "team-a",
			Labels: map[string]string{"pod-template-hash": "7d9f"},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "web-7d9f", UID: "rs", Controller: &controller,
			}},
		},
		Spec: corev1.PodSpec{
			NodeName:   "node-1",
			Containers: []corev1.Container{{Name: "app", Resources: req("100m", "128Mi")}, {Name: "side", Resources: req("50m", "64Mi")}},
			InitContainers: []corev1.Container{
				{Name: "migrate", Resources: req("200m", "256Mi")},
				{Name: "proxy", RestartPolicy: &always, Resources: req("10m", "32Mi")},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
}

func unstructuredOf(t *testing.T, pod *corev1.Pod) *unstructured.Unstructured {
	t.Helper()
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(pod)
	if err != nil {
		t.Fatalf("ToUnstructured: %v", err)
	}
	return &unstructured.Unstructured{Object: content}
}

func TestTypedPod_SpecMetricsMatchUnstructured(t *testing.T) {
	logger := newTestLogger(t)
	pod := typedTestPod()
	typed, err := extractPodSpecMetrics(pod, logger)
	if err != nil {
		t.Fatalf("typed: %v", err)
	}
	fromMap, err := extractPodSpecMetrics(unstructuredOf(t, pod), logger)
	if err != nil {
		t.Fatalf("unstructured: %v", err)
	}
	for name, pair := range map[string][2]resource.Quantity{
		"cpu requests":      {typed.CPURequests, fromMap.CPURequests},
		"memory requests":   {typed.MemoryRequests, fromMap.MemoryRequests},
		"cpu limits":        {typed.CPULimits, fromMap.CPULimits},
		"memory limits":     {typed.MemoryLimits, fromMap.MemoryLimits},
		"init cpu requests": {typed.InitCPURequests, fromMap.InitCPURequests},
		"init mem requests": {typed.InitMemoryRequests, fromMap.InitMemoryRequests},
	} {
		if pair[0].Cmp(pair[1]) != 0 {
			t.Errorf("%s: typed %s, unstructured %s", name, pair[0].String(), pair[1].String())
		}
	}
	// 100m + 50m regular + 10m sidecar; 200m init.
	if typed.CPURequests.String() != "160m" || typed.InitCPURequests.String() != "200m" {
		t.Fatalf("sums: cpu %s init %s", typed.CPURequests.String(), typed.InitCPURequests.String())
	}
	if typed.Namespace != fromMap.Namespace || typed.Name != fromMap.Name || typed.NodeName != fromMap.NodeName || typed.Phase != fromMap.Phase {
		t.Fatalf("identity: %+v vs %+v", typed, fromMap)
	}
}

func TestTypedPod_OwnerAndKeyMatchUnstructured(t *testing.T) {
	pod := typedTestPod()
	u := unstructuredOf(t, pod)
	if got, want := resolveWorkloadOwner(pod), resolveWorkloadOwner(u); got != want || got != "team-a/Deployment/web" {
		t.Fatalf("owner: typed %q, unstructured %q", got, want)
	}
	if got := podKeyFromObj(pod); got != "team-a/web-7d9f-abc" || got != podKeyFromObj(u) {
		t.Fatalf("key: %q", got)
	}
	if got := podKeyFromObj(cache.DeletedFinalStateUnknown{Obj: pod}); got != "" {
		t.Fatalf("a tombstone is unwrapped by the handler, not by podKeyFromObj: %q", got)
	}
	if got := podKeyFromObj(unwrapTombstone(cache.DeletedFinalStateUnknown{Obj: pod})); got != "team-a/web-7d9f-abc" {
		t.Fatalf("unwrapped tombstone key: %q", got)
	}
}

func TestPodEventHandler_AcceptsTypedTombstone(t *testing.T) {
	h := &podEventHandler{}
	pod, err := h.convertToPod(cache.DeletedFinalStateUnknown{Key: "team-a/web", Obj: typedTestPod()})
	if err != nil || pod.Name != "web-7d9f-abc" {
		t.Fatalf("typed tombstone: %v %v", pod, err)
	}
}
