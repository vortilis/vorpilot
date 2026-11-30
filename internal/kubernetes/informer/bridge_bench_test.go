// bridge_bench_test.go — the exact cost of each object the event
// path builds, in bytes and allocations per object, so that the objects
// counted by scout_event_object_copies_total before and after a change turn
// into bytes:
//
//   - unstructured: a subscription's decode of a stored pod (stage send);
//   - shared_first / shared_hit: the shared live decode — the first reader's
//     (decode plus memo) and every other's;
//   - typed_resync: what a TypedPodHandler's resync costs (typed decode plus
//     DeepCopy, stage resync twice).
//
// Every iteration reads a fresh compact object, as every event does. The pods
// are SCOUT_BENCH_PODS — a `kubectl get pods -o json` list, kept outside the
// repository (the pods that change under the measured load) — or one synthetic
// pod without it:
//
//	SCOUT_BENCH_PODS=/path/pods.json go test ./internal/kubernetes/informer/ -bench=EventObject -benchmem -run='^$' -count=10
package informer

import (
	"encoding/json"
	"os"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type benchHandler struct{}

func (benchHandler) OnAdd(interface{})                 {}
func (benchHandler) OnUpdate(interface{}, interface{}) {}
func (benchHandler) OnDelete(interface{})              {}

type benchTypedHandler struct{ benchHandler }

func (benchTypedHandler) WantsTypedPods() {}

// bridgeBenchPod is a realistic pod: two containers with requests, limits, env
// and ports, owner reference, labels and a status.
func bridgeBenchPod() *corev1.Pod {
	container := func(name string) corev1.Container {
		return corev1.Container{
			Name: name, Image: "registry.example.com/app/" + name + ":1.2.3",
			Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 8080}},
			Env:   []corev1.EnvVar{{Name: "MODE", Value: "production"}, {Name: "LOG", Value: "info"}},
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("128Mi")},
				Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("256Mi")},
			},
		}
	}
	controller := true
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "svc-0-58c5b8d4d-7knj7", Namespace: "data", UID: "0b6f2a7e-1c4d-4f4a-9d6e-3f2c1a0b9e8d", ResourceVersion: "100",
			Labels: map[string]string{"app": "svc-0", "pod-template-hash": "58c5b8d4d", "tier": "web"},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "ReplicaSet",
				Name: "svc-0-58c5b8d4d", UID: "6a1f3c2e-8b7d-4e5f-a1c2-9d8e7f6a5b4c", Controller: &controller}},
		},
		Spec:   corev1.PodSpec{NodeName: "real-200-server-0", Containers: []corev1.Container{container("app"), container("sidecar")}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.42.0.17", HostIP: "192.168.97.3"},
	}
}

// eventBenchPods are the compact pods the benchmarks read: SCOUT_BENCH_PODS,
// or the synthetic pod.
func eventBenchPods(b *testing.B) []*compactObject {
	b.Helper()
	pods := []corev1.Pod{*bridgeBenchPod()}
	if path := os.Getenv("SCOUT_BENCH_PODS"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			b.Fatal(err)
		}
		var list corev1.PodList
		if err := json.Unmarshal(raw, &list); err != nil {
			b.Fatal(err)
		}
		if len(list.Items) == 0 {
			b.Fatalf("%s holds no pods", path)
		}
		pods = list.Items
	}
	out := make([]*compactObject, len(pods))
	for i := range pods {
		c, err := toCompact(&pods[i], corev1.SchemeGroupVersion, true)
		if err != nil {
			b.Fatal(err)
		}
		out[i] = c
	}
	b.ReportMetric(float64(len(out)), "pods")
	return out
}

// freshCopies are n fresh compact objects cycling through pods, built before
// the timer: an event's object has no memo yet.
func freshCopies(pods []*compactObject, n int) []*compactObject {
	out := make([]*compactObject, n)
	for i := range out {
		out[i] = pods[i%len(pods)].DeepCopyObject().(*compactObject)
	}
	return out
}

var benchSink interface{}

func BenchmarkEventObject(b *testing.B) {
	pods := eventBenchPods(b)
	b.Run("unstructured", func(b *testing.B) {
		objects := freshCopies(pods, b.N)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			benchSink, _ = objects[i].unstructured()
		}
	})
	b.Run("shared_first", func(b *testing.B) {
		objects := freshCopies(pods, b.N)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			benchSink = DecodedShared(objects[i]).Object
		}
	})
	b.Run("shared_hit", func(b *testing.B) {
		objects := freshCopies(pods, len(pods))
		held := make([]interface{}, len(objects))
		for i, c := range objects {
			held[i] = DecodedShared(c).Object
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			benchSink = DecodedShared(objects[i%len(objects)]).Object
		}
		b.StopTimer()
		benchSink = held
	})
	b.Run("typed_resync", func(b *testing.B) {
		objects := freshCopies(pods, b.N)
		handler := benchTypedHandler{}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			first, _ := handlerCopy(handler, objects[i])
			benchSink, _ = handlerCopyOf(first)
		}
	})
}
