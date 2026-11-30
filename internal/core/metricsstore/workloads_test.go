// workloads_test.go — the pod set of an object: a Deployment's ReplicaSets
// (ownership, newest first, the caps, since when the pattern is complete),
// the current pods' requests and limits, CronJob runs, and the fallback to the
// caller's reads where the base identity is refused.
package metricsstore

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

var testLimits = podSetLimits{maxRevisions: 20, maxPatternBytes: 8192}

func controller(kind, name, uid string) []metav1.OwnerReference {
	yes := true
	return []metav1.OwnerReference{{Kind: kind, Name: name, UID: types.UID(uid), Controller: &yes}}
}

func replicaSet(name, uid, ownerUID string, revision string, created time.Time) appsv1.ReplicaSet {
	return appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{
		Namespace: "prod", Name: name, UID: types.UID(uid), CreationTimestamp: metav1.NewTime(created),
		Annotations: map[string]string{revisionAnnotation: revision}, OwnerReferences: controller("Deployment", "web", ownerUID),
	}}
}

// testPod is a pod with one container; an empty quantity is unset.
func testPod(name, phase, cpuRequest, memRequest, cpuLimit, memLimit string) *corev1.Pod {
	list := func(cpu, mem string) corev1.ResourceList {
		out := corev1.ResourceList{}
		if cpu != "" {
			out[corev1.ResourceCPU] = resource.MustParse(cpu)
		}
		if mem != "" {
			out[corev1.ResourceMemory] = resource.MustParse(mem)
		}
		return out
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "prod", Name: name},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Resources: corev1.ResourceRequirements{
			Requests: list(cpuRequest, memRequest), Limits: list(cpuLimit, memLimit),
		}}}},
		Status: corev1.PodStatus{Phase: corev1.PodPhase(phase)},
	}
}

func ownedPod(pod *corev1.Pod, kind, owner, uid string) corev1.Pod {
	pod.OwnerReferences = controller(kind, owner, uid)
	return *pod
}

func TestBuildPodSet_Deployment(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	cluster := &fakeCluster{
		replicaSets: []appsv1.ReplicaSet{
			replicaSet("web-aaa", "rs1", "dep", "3", now.Add(-time.Hour)),
			replicaSet("web-bbb", "rs2", "dep", "2", now.Add(-2*time.Hour)),
			replicaSet("web-ccc", "rs3", "other", "1", now.Add(-3*time.Hour)), // another Deployment's
		},
		pods: []corev1.Pod{
			ownedPod(testPod("web-aaa-x7b2q", "Running", "250m", "128Mi", "500m", "256Mi"), "ReplicaSet", "web-aaa", "rs1"),
			ownedPod(testPod("web-aaa-q2b7x", "Pending", "250m", "128Mi", "500m", "256Mi"), "ReplicaSet", "web-aaa", "rs1"),
			ownedPod(testPod("web-bbb-z9z9z", "Succeeded", "4", "4Gi", "", ""), "ReplicaSet", "web-bbb", "rs2"),
			ownedPod(testPod("web-ccc-x7b2q", "Running", "8", "8Gi", "", ""), "ReplicaSet", "web-ccc", "rs3"),
		},
	}
	target := Target{Kind: TargetDeployment, Namespace: "prod", Name: "web", UID: "dep", Selector: "app=web"}
	set, err := buildPodSet(context.Background(), cluster, nil, target, testLimits, now)
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile("^(?:" + set.pattern + ")$")
	if !re.MatchString("web-aaa-x7b2q") || !re.MatchString("web-bbb-x7b2q") || re.MatchString("web-ccc-x7b2q") {
		t.Fatalf("pattern %q", set.pattern)
	}
	if !set.knownSince.Equal(now.Add(-2 * time.Hour)) {
		t.Fatalf("revision 1 is gone: the pattern is complete only since revision 2, got %v", set.knownSince)
	}
	if cluster.podLists.Load() != 0 {
		t.Fatal("the current pods are read only when a history needs them")
	}
	c := readCurrent(context.Background(), readersOf(cluster, nil), set)
	if c == nil || c.Pods != 2 || c.CPURequests != 0.5 || c.CPULimits != 1 || !c.HasCPULimits || c.MemoryRequests != 256*1024*1024 {
		t.Fatalf("current: %+v", c)
	}

	limited := podSetLimits{maxRevisions: 1, maxPatternBytes: 8192}
	set, _ = buildPodSet(context.Background(), cluster, nil, target, limited, now)
	re = regexp.MustCompile("^(?:" + set.pattern + ")$")
	if !re.MatchString("web-aaa-x7b2q") || re.MatchString("web-bbb-x7b2q") || !set.knownSince.Equal(now.Add(-time.Hour)) {
		t.Fatalf("newest revision only: %q since %v", set.pattern, set.knownSince)
	}
}

func TestBuildPodSet_FirstRevisionIsComplete(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	cluster := &fakeCluster{replicaSets: []appsv1.ReplicaSet{replicaSet("web-aaa", "rs1", "dep", "1", now)}}
	set, _ := buildPodSet(context.Background(), cluster, nil,
		Target{Kind: TargetDeployment, Namespace: "prod", Name: "web", UID: "dep"}, testLimits, now)
	if !set.knownSince.IsZero() {
		t.Fatal("a Deployment with its first ReplicaSet kept has its whole history named")
	}
}

func TestBuildPodSet_LimitsOnlyWhenEveryContainerHasOne(t *testing.T) {
	sum := &Resources{}
	addPodResources(sum, testPod("a", "Running", "1", "1Gi", "2", "2Gi"), false)
	addPodResources(sum, testPod("b", "Running", "1", "1Gi", "", "2Gi"), false)
	if sum.HasCPULimits || !sum.HasMemLimits || sum.MemoryLimits != 4*1024*1024*1024 {
		t.Fatalf("%+v", sum)
	}
	always := corev1.ContainerRestartPolicyAlways
	pod := testPod("c", "Running", "1", "", "", "")
	pod.Spec.InitContainers = []corev1.Container{
		{Name: "proxy", RestartPolicy: &always, Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")}}},
		{Name: "migrate", Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")}}},
	}
	sidecar := &Resources{}
	addPodResources(sidecar, pod, false)
	if sidecar.CPURequests != 1.1 {
		t.Fatalf("a native sidecar counts, a one-off init container does not: %+v", sidecar)
	}
}

func TestBuildPodSet_FallbackWhereRefused(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "replicasets"}, "", errors.New("rbac"))
	base := &fakeCluster{rsErr: forbidden, podsErr: forbidden}
	fallback := &fakeCluster{replicaSets: []appsv1.ReplicaSet{replicaSet("web-aaa", "rs1", "dep", "1", now)}}
	target := Target{Kind: TargetDeployment, Namespace: "prod", Name: "web", UID: "dep"}
	set, err := buildPodSet(context.Background(), base, fallback, target, testLimits, now)
	if err != nil || set.pattern == "" || readCurrent(context.Background(), readersOf(base, fallback), set) == nil || fallback.podLists.Load() != 1 {
		t.Fatalf("the caller's reads stand in for a refused base identity: %+v, %v", set, err)
	}
	refused := &fakeCluster{rsErr: forbidden}
	set, err = buildPodSet(context.Background(), base, refused, target, testLimits, now)
	if err != nil || set.pattern != "" || !set.unknown || readCurrent(context.Background(), readersOf(base, refused), set) != nil {
		t.Fatalf("refused to both: nothing named, nothing counted: %+v, %v", set, err)
	}
	if _, err := buildPodSet(context.Background(), &fakeCluster{rsErr: errors.New("timeout")}, nil, target, testLimits, now); err == nil {
		t.Fatal("a failure other than a refusal fails the pod set")
	}
}

func TestBuildPodSet_CronJobRuns(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	cluster := &fakeCluster{pods: []corev1.Pod{
		ownedPod(testPod("backup-29362045-x7b2q", "Running", "1", "", "", ""), "Job", "backup-29362045", "j1"),
		ownedPod(testPod("backup-29362044-x7b2q", "Running", "3", "", "", ""), "Job", "backup-29362044", "j0"),
	}}
	target := Target{Kind: TargetCronJob, Namespace: "prod", Name: "backup", ActiveJobs: []string{"backup-29362045"}}
	set, _ := buildPodSet(context.Background(), cluster, nil, target, testLimits, now)
	current := readCurrent(context.Background(), readersOf(cluster, nil), set)
	if current == nil || current.Pods != 1 || current.CPURequests != 1 {
		t.Fatalf("only active runs count now: %+v", current)
	}
	if !regexp.MustCompile("^(?:" + set.pattern + ")$").MatchString("backup-29362044-x7b2q") {
		t.Fatal("every run is in the history")
	}
	idle := Target{Kind: TargetCronJob, Namespace: "prod", Name: "backup"}
	set, _ = buildPodSet(context.Background(), cluster, nil, idle, testLimits, now)
	if current := readCurrent(context.Background(), readersOf(cluster, nil), set); current == nil || current.Pods != 0 {
		t.Fatal("no active run: no current pods, known")
	}
}
