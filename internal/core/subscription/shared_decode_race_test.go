// shared_decode_race_test.go — the live decode of an event is
// shared by every subscription of the informer, so the whole send path must
// only read it. Subscriptions in every send mode send one shared object at
// once — the stream (object, cells, structured data with the endpoints
// enrichment, JSON), the _scout_metrics injection into objectToMap's copy,
// filters, copies. A write is caught twice: as a race under -race, and as a
// difference from the snapshot taken before.
package subscription

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/printers"
	"vortilis.com/vorpilot/internal/core/printers/extractors"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

func sharedRacePod() runtime.Object {
	container := corev1.Container{
		Name: "app", Image: "app:1",
		Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 8080}},
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("64Mi")},
			Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")},
		},
	}
	return &corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name: "p", Namespace: "default", UID: "uid-p", ResourceVersion: "5",
			Labels: map[string]string{"app": "a", "tier": "web"}, Annotations: map[string]string{"note": "x"},
		},
		Spec: corev1.PodSpec{NodeName: "n", InitContainers: []corev1.Container{container}, Containers: []corev1.Container{container, container}},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning, PodIP: "10.0.0.1", PodIPs: []corev1.PodIP{{IP: "10.0.0.1"}},
			Conditions:        []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "app", Ready: true, RestartCount: 2}, {Name: "app", Ready: false}},
		},
	}
}

func sharedRaceNode() runtime.Object {
	return &corev1.Node{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Node"},
		ObjectMeta: metav1.ObjectMeta{
			Name: "n", UID: "uid-n", ResourceVersion: "5",
			Labels: map[string]string{"node-role.kubernetes.io/control-plane": "", "node-role.kubernetes.io/worker": ""},
		},
		Spec: corev1.NodeSpec{Taints: []corev1.Taint{{Key: "k", Effect: corev1.TaintEffectNoSchedule}}},
		Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
			Addresses:  []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "192.168.0.1"}},
			Capacity:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4"), corev1.ResourcePods: resource.MustParse("110")},
			NodeInfo:   corev1.NodeSystemInfo{KubeletVersion: "v1.35.0", OSImage: "linux", ContainerRuntimeVersion: "containerd://2"},
		},
	}
}

func sharedRaceService() runtime.Object {
	return &corev1.Service{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
		ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: "default", UID: "uid-s", ResourceVersion: "5"},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeClusterIP, ClusterIP: "10.1.0.1", Selector: map[string]string{"app": "a", "b": "c"},
			Ports: []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromInt32(8080)}, {Port: 443}},
		},
	}
}

func sharedRaceDeployment() runtime.Object {
	replicas := int32(3)
	return &appsv1.Deployment{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "default", UID: "uid-d", ResourceVersion: "5"},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "a"}},
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "app:1"}}}},
		},
		Status: appsv1.DeploymentStatus{
			Replicas: 3, ReadyReplicas: 2, UpdatedReplicas: 3, AvailableReplicas: 2,
			Conditions: []appsv1.DeploymentCondition{{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionTrue}},
		},
	}
}

// sharedDecodeOf stores obj as the compact cache does and returns the shared
// live decode every subscription of the informer gets.
func sharedDecodeOf(t *testing.T, obj runtime.Object) *unstructured.Unstructured {
	t.Helper()
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	require.NoError(t, err)
	u := &unstructured.Unstructured{Object: content}
	mi := informer.NewTestManagedInformer([]interface{}{u})
	key := u.GetName()
	if u.GetNamespace() != "" {
		key = u.GetNamespace() + "/" + key
	}
	stored, ok := mi.StoredObjectForTest(key)
	require.True(t, ok)
	shared := informer.DecodedShared(stored)
	require.False(t, shared.Failed())
	return shared.Object.(*unstructured.Unstructured)
}

func TestSharedDecode_TheSendPathOnlyReads(t *testing.T) {
	for _, tc := range []struct {
		resource  string
		obj       runtime.Object
		extractor printers.CellExtractor
	}{
		{"pods", sharedRacePod(), extractors.NewPodExtractor()},
		{"nodes", sharedRaceNode(), extractors.NewNodeExtractor()},
		{"services", sharedRaceService(), extractors.NewServiceExtractor()},
		{"deployments", sharedRaceDeployment(), extractors.NewDeploymentExtractor()},
	} {
		t.Run(tc.resource, func(t *testing.T) {
			sm := setupBatchTestManager(t)
			// The services' endpoints enrichment, from a filled cache: the other
			// structured-data enrichers copy the same way.
			sm.endpointEnricher = &EndpointEnricher{
				cache:      map[endpointKey][]EndpointAddress{{"test-cluster", "default", "s"}: {{IP: "10.0.0.1", Port: 8080, Ready: true}}},
				sliceCache: map[endpointKey][]namedSlice{},
			}
			shared := sharedDecodeOf(t, tc.obj)
			snapshot := shared.DeepCopy()
			filters := makeFilters(t, "app=a", "")
			errs := make([]error, 8)
			var wg sync.WaitGroup
			for i := range errs {
				stream := &MockServerStream{ctx: context.Background()}
				sub := createCycleTestSubscription(stream)
				t.Cleanup(sub.cancel)
				sub.resourceType, sub.cellExtractor, sub.hasEndpointEnricher = tc.resource, tc.extractor, true
				sub.includeTableCells, sub.includeObject, sub.preferJsonEncoding = i%4 != 0, i%2 == 0, i%3 == 0
				wg.Add(1)
				go func() {
					defer wg.Done()
					event := ResourceEvent{Type: "MODIFIED", Object: shared}
					errs[i] = sm.sendEventToStream(sub, event)
					update := &pbv1.ResourceUpdate{UsageMetrics: &pbv1.PodUsageMetrics{CpuTotal: "1", MemoryTotal: "2"}}
					sm.populateTableCells(sub, update, sm.objectToMap(shared), false)
					filters.MatchesEvent(event)
					sm.extractUIDAndRV(shared)
					_ = shared.DeepCopyObject()
				}()
			}
			wg.Wait()
			for _, err := range errs {
				require.NoError(t, err)
			}
			// A write shows without -race too: the object differs from its snapshot.
			require.Equal(t, snapshot.Object, shared.Object, "the send path wrote to the shared object")
		})
	}
}
