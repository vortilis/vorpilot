// perf_bench_test.go — benchmarks of the paths the compact cache
// touches, comparable from one version to the next without a cluster. A synthetic pod list
// (several containers, env, probes, volumes, managedFields) stands in for a
// cluster; run with -benchmem.
//
//	go test -run '^$' -bench 'Perf' -benchmem ./internal/kubernetes/informer/
package informer

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/scheme"
)

const benchPods = 1000

func benchPod(i int) map[string]interface{} {
	env := make([]interface{}, 0, 16)
	for k := 0; k < 16; k++ {
		env = append(env, map[string]interface{}{"name": fmt.Sprintf("SETTING_%d", k), "value": fmt.Sprintf("value-%d-%d-xxxxxxxxxxxxxxxx", i, k)})
	}
	probe := map[string]interface{}{"httpGet": map[string]interface{}{"path": "/healthz", "port": "http"}, "periodSeconds": int64(10)}
	container := func(name string) map[string]interface{} {
		return map[string]interface{}{
			"name": name, "image": fmt.Sprintf("registry.example/app/%s:1.%d", name, i%7), "env": env,
			"ports":          []interface{}{map[string]interface{}{"name": "http", "containerPort": int64(8080)}},
			"livenessProbe":  probe,
			"readinessProbe": probe,
			"resources": map[string]interface{}{
				"requests": map[string]interface{}{"cpu": "100m", "memory": "256Mi"},
				"limits":   map[string]interface{}{"memory": "512Mi"},
			},
			"volumeMounts": []interface{}{map[string]interface{}{"name": "config", "mountPath": "/etc/app"}},
		}
	}
	return map[string]interface{}{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]interface{}{
			"name": fmt.Sprintf("app-%05d", i), "namespace": fmt.Sprintf("ns-%d", i%10),
			"uid": fmt.Sprintf("%08x-0000-4000-8000-%012x", i, i), "resourceVersion": fmt.Sprint(1000 + i),
			"labels":        map[string]interface{}{"app": fmt.Sprintf("svc-%d", i%90), "tier": "web"},
			"managedFields": []interface{}{map[string]interface{}{"manager": "kube-controller-manager", "operation": "Update", "fieldsV1": map[string]interface{}{"f:spec": map[string]interface{}{"f:containers": map[string]interface{}{}}}}},
		},
		"spec": map[string]interface{}{
			"nodeName":   fmt.Sprintf("node-%03d", i%36),
			"containers": []interface{}{container("app"), container("sidecar")},
			"volumes":    []interface{}{map[string]interface{}{"name": "config", "configMap": map[string]interface{}{"name": "app-config"}}},
		},
		"status": map[string]interface{}{"phase": "Running", "podIP": fmt.Sprintf("10.42.%d.%d", i/250, i%250)},
	}
}

// BenchmarkPerfDecodePodListJSON: what the dynamic client does with a LIST
// response today — JSON into an UnstructuredList (the baseline).
func BenchmarkPerfDecodePodListJSON(b *testing.B) {
	items := make([]interface{}, benchPods)
	for i := range items {
		items[i] = benchPod(i)
	}
	raw, err := json.Marshal(map[string]interface{}{"apiVersion": "v1", "kind": "PodList", "metadata": map[string]interface{}{}, "items": items})
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(raw)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var list unstructured.UnstructuredList
		if err := list.UnmarshalJSON(raw); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkPerfDecodePodListProtobuf: the same LIST in protobuf, decoded and
// converted to the UnstructuredList the reflector gets.
func BenchmarkPerfDecodePodListProtobuf(b *testing.B) {
	list := &corev1.PodList{Items: make([]corev1.Pod, benchPods)}
	for i := range list.Items {
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(benchPod(i), &list.Items[i]); err != nil {
			b.Fatal(err)
		}
	}
	info, _ := runtime.SerializerInfoForMediaType(scheme.Codecs.SupportedMediaTypes(), protobufContentType)
	raw, err := runtime.Encode(scheme.Codecs.EncoderForVersion(info.Serializer, corev1.SchemeGroupVersion), list)
	if err != nil {
		b.Fatal(err)
	}
	decoder := scheme.Codecs.UniversalDeserializer()
	b.SetBytes(int64(len(raw)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		obj, _, err := decoder.Decode(raw, nil, nil)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := toUnstructuredList(obj, corev1.SchemeGroupVersion); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkPerfCacheRead: a full pass over a cache of benchPods pods — typed
// pods for the aggregators against Unstructured copies for subscriptions
// (both decoded from the compact cache).
func BenchmarkPerfCacheRead(b *testing.B) {
	pool, dyn := newReviveTestPool(b)
	for i := 0; i < benchPods; i++ {
		pod := &unstructured.Unstructured{Object: benchPod(i)}
		if _, err := dyn.Resource(podsGVR).Namespace(pod.GetNamespace()).Create(context.Background(), pod, metav1.CreateOptions{}); err != nil {
			b.Fatal(err)
		}
	}
	mi, err := pool.GetOrCreate(context.Background(), reviveTestCluster, "pods", "")
	if err != nil {
		b.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for len(mi.ListCachedKeys()) < benchPods {
		if time.Now().After(deadline) {
			b.Fatal("cache never filled")
		}
		time.Sleep(50 * time.Millisecond)
	}
	b.Run("pod_summaries", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			records := PodSummaries(mi, "")
			for j := range records {
				_, _ = records[j].Summary()
			}
		}
	})
	b.Run("copies", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_ = mi.ListCachedObjects()
		}
	})
}
