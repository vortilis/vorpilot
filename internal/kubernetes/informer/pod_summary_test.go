// pod_summary_test.go — a pod's summary gives exactly what the
// recalculations computed from the decoded pod, against independent oracles
// (component-helpers on the decoded pod for a node; a frozen copy of the
// former per-pod sums for namespaces and workloads), in the same order of
// addition — a Quantity's text depends on it; summing never changes a
// summary; it is computed once per compact pod, also under racing first
// reads, a failed decode included; the gauge counts the pods holding one.
package informer

import (
	"reflect"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	resourcehelper "k8s.io/component-helpers/resource"

	"vortilis.com/vorpilot/internal/observability/perf"
)

func summaryPod(name string, mutate func(*corev1.Pod)) *corev1.Pod {
	controller := true
	pod := &corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "team", UID: types.UID("uid-" + name), ResourceVersion: "7",
			Labels: map[string]string{"pod-template-hash": "5d8f"},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "ReplicaSet",
				Name: "web-5d8f", UID: "rs", Controller: &controller}},
		},
		Spec:   corev1.PodSpec{NodeName: "node-1"},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	mutate(pod)
	return pod
}

func requirements(requests, limits map[corev1.ResourceName]string) corev1.ResourceRequirements {
	out := corev1.ResourceRequirements{}
	if len(requests) > 0 {
		out.Requests = corev1.ResourceList{}
		for name, value := range requests {
			out.Requests[name] = resource.MustParse(value)
		}
	}
	if len(limits) > 0 {
		out.Limits = corev1.ResourceList{}
		for name, value := range limits {
			out.Limits[name] = resource.MustParse(value)
		}
	}
	return out
}

func cpuMem(cpu, memory string) map[corev1.ResourceName]string {
	return map[corev1.ResourceName]string{corev1.ResourceCPU: cpu, corev1.ResourceMemory: memory}
}

// summaryFixtures cover what PodRequests/PodLimits and the request sums fold:
// init (classic and native sidecar), overhead, pod-level resources, extended
// resources and hugepages, limits only, nothing at all, an in-place resize
// (status differs from spec), Dec-form quantities and mixed formats across
// pods.
func summaryFixtures() []*corev1.Pod {
	always := corev1.ContainerRestartPolicyAlways
	return []*corev1.Pod{
		summaryPod("plain", func(p *corev1.Pod) {
			p.Spec.Containers = []corev1.Container{
				{Name: "a", Resources: requirements(cpuMem("100m", "128Mi"), cpuMem("200m", "256Mi"))},
				{Name: "b", Resources: requirements(cpuMem("50m", "64Mi"), nil)},
			}
		}),
		summaryPod("init-max", func(p *corev1.Pod) {
			p.Spec.Containers = []corev1.Container{{Name: "a", Resources: requirements(cpuMem("100m", "64Mi"), nil)}}
			p.Spec.InitContainers = []corev1.Container{{Name: "i", Resources: requirements(cpuMem("1", "1Gi"), cpuMem("2", "2Gi"))}}
		}),
		summaryPod("sidecar", func(p *corev1.Pod) {
			p.Spec.Containers = []corev1.Container{{Name: "a", Resources: requirements(cpuMem("100m", "64Mi"), nil)}}
			p.Spec.InitContainers = []corev1.Container{
				{Name: "side", RestartPolicy: &always, Resources: requirements(cpuMem("30m", "32Mi"), cpuMem("60m", "64Mi"))},
				{Name: "init", Resources: requirements(cpuMem("500m", "16Mi"), nil)},
			}
		}),
		summaryPod("overhead", func(p *corev1.Pod) {
			p.Spec.Containers = []corev1.Container{{Name: "a", Resources: requirements(cpuMem("100m", "64Mi"), cpuMem("100m", "64Mi"))}}
			p.Spec.Overhead = corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("250m"), corev1.ResourceMemory: resource.MustParse("120Mi")}
		}),
		summaryPod("pod-level", func(p *corev1.Pod) {
			p.Spec.Containers = []corev1.Container{{Name: "a", Resources: requirements(cpuMem("100m", "64Mi"), nil)}}
			podLevel := requirements(cpuMem("1", "1Gi"), cpuMem("2", "2Gi"))
			p.Spec.Resources = &podLevel
		}),
		summaryPod("extended", func(p *corev1.Pod) {
			p.Spec.Containers = []corev1.Container{{Name: "a", Resources: requirements(
				map[corev1.ResourceName]string{corev1.ResourceCPU: "100m", "nvidia.com/gpu": "1", "hugepages-2Mi": "64Mi", corev1.ResourceEphemeralStorage: "2Gi"},
				map[corev1.ResourceName]string{"nvidia.com/gpu": "1", "hugepages-2Mi": "64Mi"})}}
		}),
		summaryPod("limits-only", func(p *corev1.Pod) {
			p.Spec.Containers = []corev1.Container{{Name: "a", Resources: requirements(nil, cpuMem("300m", "300Mi"))}}
		}),
		summaryPod("nothing", func(p *corev1.Pod) {
			p.Spec.Containers = []corev1.Container{{Name: "a"}}
		}),
		summaryPod("resized", func(p *corev1.Pod) {
			p.Spec.Containers = []corev1.Container{{Name: "a", Resources: requirements(cpuMem("400m", "400Mi"), nil)}}
			allocated := requirements(cpuMem("100m", "100Mi"), nil)
			p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "a", Resources: &allocated,
				AllocatedResources: allocated.Requests}}
		}),
		summaryPod("dec-form", func(p *corev1.Pod) {
			p.Spec.Containers = []corev1.Container{{Name: "a", Resources: requirements(cpuMem("0.5", "1.5Gi"), cpuMem("1.5", "2.5Gi"))}}
		}),
		summaryPod("decimal-si", func(p *corev1.Pod) {
			p.Spec.Containers = []corev1.Container{{Name: "a", Resources: requirements(cpuMem("1", "1G"), cpuMem("2", "2G"))}}
		}),
		summaryPod("standalone", func(p *corev1.Pod) {
			p.OwnerReferences = nil
			p.Spec.Containers = []corev1.Container{{Name: "a", Resources: requirements(cpuMem("10m", "10Mi"), nil)}}
		}),
	}
}

// frozenRequestSums is the former podSpecMetricsFromPod's request sums,
// written out independently of PodRequestSums.
func frozenRequestSums(pod *corev1.Pod) (cpu, memory, initCPU, initMemory resource.Quantity) {
	cpu, memory = *resource.NewQuantity(0, resource.DecimalSI), *resource.NewQuantity(0, resource.BinarySI)
	initCPU, initMemory = *resource.NewQuantity(0, resource.DecimalSI), *resource.NewQuantity(0, resource.BinarySI)
	for _, c := range pod.Spec.Containers {
		if q, ok := c.Resources.Requests[corev1.ResourceCPU]; ok {
			cpu.Add(q)
		}
		if q, ok := c.Resources.Requests[corev1.ResourceMemory]; ok {
			memory.Add(q)
		}
	}
	for _, c := range pod.Spec.InitContainers {
		toCPU, toMemory := &initCPU, &initMemory
		if c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			toCPU, toMemory = &cpu, &memory
		}
		if q, ok := c.Resources.Requests[corev1.ResourceCPU]; ok {
			toCPU.Add(q)
		}
		if q, ok := c.Resources.Requests[corev1.ResourceMemory]; ok {
			toMemory.Add(q)
		}
	}
	return cpu, memory, initCPU, initMemory
}

// oracleAddInto is the former node aggregation's addInto.
func oracleAddInto(dst, src corev1.ResourceList) {
	for name, q := range src {
		if existing, ok := dst[name]; ok {
			existing.Add(q)
			dst[name] = existing
		} else {
			dst[name] = q.DeepCopy()
		}
	}
}

func listText(list corev1.ResourceList) map[corev1.ResourceName]string {
	out := map[corev1.ResourceName]string{}
	for name, q := range list {
		out[name] = q.String()
	}
	return out
}

// storedSummaries round-trips each fixture through the compact cache and
// reads its summary the way a recalculation does.
func storedSummaries(t *testing.T, pods []*corev1.Pod) ([]*PodSummary, []*corev1.Pod) {
	t.Helper()
	summaries := make([]*PodSummary, 0, len(pods))
	decoded := make([]*corev1.Pod, 0, len(pods))
	for _, pod := range pods {
		stored, err := toCompact(pod.DeepCopy(), corev1.SchemeGroupVersion, true)
		require.NoError(t, err)
		record, ok := podRecordOf(stored)
		require.True(t, ok, pod.Name)
		summary, ok := record.Summary()
		require.True(t, ok, pod.Name)
		summaries = append(summaries, summary)
		decoded = append(decoded, podFrom(stored))
	}
	return summaries, decoded
}

func TestPodSummary_MatchesTheDecodedPodPerPodAndSummed(t *testing.T) {
	pods := summaryFixtures()
	summaries, decoded := storedSummaries(t, pods)
	opts := resourcehelper.PodResourcesOptions{}

	nodeRequests, nodeLimits := corev1.ResourceList{}, corev1.ResourceList{}
	oracleRequests, oracleLimits := corev1.ResourceList{}, corev1.ResourceList{}
	var sums, oracleSums [4]resource.Quantity
	for i, summary := range summaries {
		pod := decoded[i]
		one, oracleOne := corev1.ResourceList{}, corev1.ResourceList{}
		summary.AddRequestsInto(one)
		oracleAddInto(oracleOne, resourcehelper.PodRequests(pod, opts))
		assert.Equal(t, listText(oracleOne), listText(one), "%s: requests", pod.Name)
		one, oracleOne = corev1.ResourceList{}, corev1.ResourceList{}
		summary.AddLimitsInto(one)
		oracleAddInto(oracleOne, resourcehelper.PodLimits(pod, opts))
		assert.Equal(t, listText(oracleOne), listText(one), "%s: limits", pod.Name)

		summary.AddRequestsInto(nodeRequests)
		summary.AddLimitsInto(nodeLimits)
		oracleAddInto(oracleRequests, resourcehelper.PodRequests(pod, opts))
		oracleAddInto(oracleLimits, resourcehelper.PodLimits(pod, opts))

		cpu, memory, initCPU, initMemory := frozenRequestSums(pod)
		summary.AddRequestSumsInto(&sums[0], &sums[1], &sums[2], &sums[3])
		for j, q := range []resource.Quantity{cpu, memory, initCPU, initMemory} {
			oracleSums[j].Add(q)
		}
		assert.Equal(t, WorkloadOwner(pod), summary.WorkloadOwner(), "%s: owner", pod.Name)
	}
	assert.Equal(t, listText(oracleRequests), listText(nodeRequests), "node requests")
	assert.Equal(t, listText(oracleLimits), listText(nodeLimits), "node limits")
	for j := range sums {
		assert.Equal(t, oracleSums[j].String(), sums[j].String(), "request sum %d", j)
	}
	assert.Equal(t, "team/Deployment/web", summaries[0].WorkloadOwner())
	assert.Equal(t, "", summaries[len(summaries)-1].WorkloadOwner(), "a standalone pod has no workload")
}

// snapshotSummary deep-copies a summary's content for comparison.
func snapshotSummary(s *PodSummary) PodSummary {
	return PodSummary{
		requests: s.requests.DeepCopy(), limits: s.limits.DeepCopy(),
		cpu: s.cpu.DeepCopy(), memory: s.memory.DeepCopy(),
		initCPU: s.initCPU.DeepCopy(), initMemory: s.initMemory.DeepCopy(), owner: s.owner,
	}
}

// Adding a summary into accumulators — and using the results, String caching
// included — leaves the shared summary as it was, Dec-form quantities too.
func TestPodSummary_SummingNeverChangesIt(t *testing.T) {
	summaries, _ := storedSummaries(t, summaryFixtures())
	before := make([]PodSummary, len(summaries))
	for i, s := range summaries {
		before[i] = snapshotSummary(s)
	}
	for round := 0; round < 2; round++ {
		requests, limits := corev1.ResourceList{}, corev1.ResourceList{}
		var cpu, memory, initCPU, initMemory resource.Quantity
		for _, s := range summaries {
			s.AddRequestsInto(requests)
			s.AddLimitsInto(limits)
			s.AddRequestSumsInto(&cpu, &memory, &initCPU, &initMemory)
		}
		for name := range requests {
			q := requests[name]
			q.Add(resource.MustParse("1"))
			_ = q.String()
		}
		cpu.Add(resource.MustParse("1.5"))
		_, _ = cpu.String(), memory.String()
	}
	for i, s := range summaries {
		assert.True(t, reflect.DeepEqual(before[i], snapshotSummary(s)), "summary %d changed", i)
	}
}

// Quantities in Dec form ("1.5Gi" parsed, not canonicalised by a round trip
// through the cache) share an inf.Dec when copied by value: adding them into
// accumulators must not reach the summaries'.
func TestPodSummary_DecFormIsNeverShared(t *testing.T) {
	pod := summaryFixtures()[9] // dec-form
	a, b := newPodSummary(pod), newPodSummary(pod.DeepCopy())
	before := []PodSummary{snapshotSummary(a), snapshotSummary(b)}
	requests, limits := corev1.ResourceList{}, corev1.ResourceList{}
	var memory resource.Quantity
	for _, s := range []*PodSummary{a, b, a} {
		s.AddRequestsInto(requests)
		s.AddLimitsInto(limits)
		s.AddRequestSumsInto(nil, &memory, nil, nil)
	}
	_, _ = requests.Memory().String(), memory.String()
	assert.True(t, reflect.DeepEqual(before[0], snapshotSummary(a)), "summary a changed")
	assert.True(t, reflect.DeepEqual(before[1], snapshotSummary(b)), "summary b changed")
	assert.Equal(t, "4608Mi", requests.Memory().String())
}

// Racing first reads compute at most a few times and all get the one kept
// summary, counted once; readers sum it concurrently (-race).
func TestPodSummary_ComputedOnceUnderRacingReads(t *testing.T) {
	stored, err := toCompact(summaryFixtures()[0], corev1.SchemeGroupVersion, true)
	require.NoError(t, err)
	computed := perf.PodSummaryComputes.WithLabelValues("ok")
	before := perf.Value(computed)
	var wg sync.WaitGroup
	got := make([]*PodSummary, 16)
	for i := range got {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			got[i] = stored.podSummary()
			requests := corev1.ResourceList{}
			got[i].AddRequestsInto(requests)
			_ = requests.Cpu().String()
		}(i)
	}
	wg.Wait()
	for _, s := range got {
		assert.Same(t, got[0], s)
	}
	assert.Same(t, got[0], stored.podSummary())
	assert.Equal(t, float64(1), perf.Value(computed)-before, "only the kept summary is counted")
	copied := stored.DeepCopyObject().(*compactObject)
	assert.Same(t, got[0], copied.summary.Load(), "a copy shares the summary")
}

// A compact pod whose bytes do not decode is computed once and skipped by
// every reader.
func TestPodSummary_FailedDecodeIsRememberedAndSkipped(t *testing.T) {
	broken := BrokenStoredObjectForTest("team", "broken", "uid-broken", "1").(*compactObject)
	broken.setPlacement("node-1", corev1.PodRunning)
	failed := perf.PodSummaryComputes.WithLabelValues("failed")
	before := perf.Value(failed)

	records := PodSummariesOnNode(storeInformer([]interface{}{broken}), "node-1")
	require.Len(t, records, 1, "the record needs no decode")
	_, ok := records[0].Summary()
	assert.False(t, ok)
	_, ok = PodSummaries(storeInformer([]interface{}{broken}), "")[0].Summary()
	assert.False(t, ok)
	assert.Equal(t, float64(1), perf.Value(failed)-before, "the failed decode is computed once")
}

// A record's Terminated comes from the recorded phase: Succeeded and Failed
// only — an unknown phase is not terminated.
func TestPodRecord_TerminatedFromPlacement(t *testing.T) {
	for phase, want := range map[corev1.PodPhase]bool{
		corev1.PodPending: false, corev1.PodRunning: false, "SomethingNew": false,
		corev1.PodSucceeded: true, corev1.PodFailed: true,
	} {
		stored, err := toCompact(placementPod("p", "node-1", phase), corev1.SchemeGroupVersion, true)
		require.NoError(t, err)
		records := PodSummaries(storeInformer([]interface{}{stored}), "")
		require.Len(t, records, 1)
		assert.Equal(t, want, records[0].Terminated(), "phase %q", phase)
	}
}

// An update stores a new compact object: its summary comes from the new
// bytes, and the old summary leaves with the old object.
func TestPodSummary_NewVersionGetsItsOwnSummary(t *testing.T) {
	v1, err := toCompact(summaryFixtures()[0], corev1.SchemeGroupVersion, true)
	require.NoError(t, err)
	mi := storeInformer([]interface{}{v1})
	cpuOf := func() string {
		records := PodSummaries(mi, "")
		require.Len(t, records, 1)
		summary, ok := records[0].Summary()
		require.True(t, ok)
		requests := corev1.ResourceList{}
		summary.AddRequestsInto(requests)
		return requests.Cpu().String()
	}
	assert.Equal(t, "150m", cpuOf())

	resized := summaryFixtures()[0]
	resized.ResourceVersion = "8"
	resized.Spec.Containers[1].Resources = requirements(cpuMem("850m", "64Mi"), nil)
	v2, err := toCompact(resized, corev1.SchemeGroupVersion, true)
	require.NoError(t, err)
	require.NoError(t, mi.informer.GetStore().Update(v2))

	assert.Equal(t, "950m", cpuOf())
	assert.NotSame(t, v1.summary.Load(), v2.summary.Load())
}

func TestPodSummaryCount_CountsPodsHoldingOne(t *testing.T) {
	pool, dyn := newReviveTestPool(t)
	createPod(t, dyn, "default", "a")
	createPod(t, dyn, "default", "b")
	mi, err := pool.GetOrCreate(t.Context(), reviveTestCluster, "pods", "")
	require.NoError(t, err)
	require.True(t, waitFor(t, 5e9, func() bool { return len(mi.ListCachedKeys()) == 2 }))
	assert.Zero(t, pool.PodSummaryCount(), "no summary before a recalculation reads one")
	records := PodSummaries(mi, "")
	_, _ = records[0].Summary()
	assert.Equal(t, 1, pool.PodSummaryCount())
}
