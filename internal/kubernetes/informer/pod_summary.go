// pod_summary.go — what the metrics aggregators' recalculations read of a pod:
// its requests and limits as PodRequests/PodLimits fold them, the
// request sums of its containers, and the workload that owns it. Decoding a
// pod for these on every recalculation was ~45% of the hub's allocations under
// load (a node's recalculation decoded every pod of the node on each 100 ms
// debounce flush). A compact pod's summary is computed once, at the first read
// after the caller's filters, and kept beside the object (compactObject.summary)
// for as long as the object: an update replaces the object, never edits it,
// so the summary always matches the stored bytes, and the three aggregators
// share it.
//
// A summary is immutable and shared between goroutines. Its fields are not
// exported: readers add it into accumulators of their own (AddRequestsInto,
// AddLimitsInto, AddRequestSumsInto). A resource.Quantity copied by value
// shares its inf.Dec, and String, Cmp and AsDec cache into the receiver — so
// whoever ever hands one out must DeepCopy it before any method that may
// change it.
package informer

import (
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	resourcehelper "k8s.io/component-helpers/resource"

	"vortilis.com/vorpilot/internal/observability/perf"
)

// PodSummary is what the recalculations of the metrics aggregators read of
// one version of a pod.
type PodSummary struct {
	// requests and limits: PodRequests/PodLimits with zero options — they read
	// Pod.Spec only (an in-place resize counts through the spec), fold init,
	// native sidecar and overhead, and apply pod-level resources.
	requests, limits corev1.ResourceList
	// The request sums of PodRequestSums.
	cpu, memory, initCPU, initMemory resource.Quantity
	// owner: the workload key of WorkloadOwner, "" for none.
	owner string
}

// failedPodSummary marks a compact pod whose bytes do not decode: computed
// once, like any summary, and skipped by every reader.
var failedPodSummary = &PodSummary{}

var (
	podSummaryComputed = perf.PodSummaryComputes.WithLabelValues("ok")
	podSummaryFailed   = perf.PodSummaryComputes.WithLabelValues("failed")
)

func newPodSummary(pod *corev1.Pod) *PodSummary {
	opts := resourcehelper.PodResourcesOptions{}
	s := &PodSummary{
		requests: resourcehelper.PodRequests(pod, opts),
		limits:   resourcehelper.PodLimits(pod, opts),
		owner:    WorkloadOwner(pod),
	}
	s.cpu, s.memory, s.initCPU, s.initMemory = PodRequestSums(pod)
	return s
}

// AddRequestsInto adds the pod's requests to dst, key by key — a key dst does
// not have yet gets a deep copy.
func (s *PodSummary) AddRequestsInto(dst corev1.ResourceList) { addResourcesInto(dst, s.requests) }

// AddLimitsInto adds the pod's limits to dst, as AddRequestsInto.
func (s *PodSummary) AddLimitsInto(dst corev1.ResourceList) { addResourcesInto(dst, s.limits) }

// AddRequestSumsInto adds the pod's request sums to the accumulators given; a
// nil one is skipped.
func (s *PodSummary) AddRequestSumsInto(cpu, memory, initCPU, initMemory *resource.Quantity) {
	addSum(cpu, s.cpu)
	addSum(memory, s.memory)
	addSum(initCPU, s.initCPU)
	addSum(initMemory, s.initMemory)
}

// WorkloadOwner is the key of the workload that owns the pod, "" for none.
func (s *PodSummary) WorkloadOwner() string { return s.owner }

// addSum adds sum, which it only reads, to dst.
func addSum(dst *resource.Quantity, sum resource.Quantity) {
	if dst != nil {
		dst.Add(sum)
	}
}

// addResourcesInto adds src, which it only reads, to dst: an existing key is
// added to, a new one gets a deep copy — dst never shares src's quantities.
func addResourcesInto(dst, src corev1.ResourceList) {
	for name, quantity := range src {
		if existing, ok := dst[name]; ok {
			existing.Add(quantity)
			dst[name] = existing
		} else {
			dst[name] = quantity.DeepCopy()
		}
	}
}

// PodRequestSums sums a pod's container requests: cpu and memory of the
// regular containers and of the native sidecars (init containers with
// restartPolicy Always, which run for the pod's lifetime), and apart from them
// cpu and memory of the classic init containers. Overhead and pod-level
// resources are not included (PodRequests folds those).
func PodRequestSums(pod *corev1.Pod) (cpu, memory, initCPU, initMemory resource.Quantity) {
	cpu, memory = *resource.NewQuantity(0, resource.DecimalSI), *resource.NewQuantity(0, resource.BinarySI)
	initCPU, initMemory = *resource.NewQuantity(0, resource.DecimalSI), *resource.NewQuantity(0, resource.BinarySI)
	for i := range pod.Spec.Containers {
		requests := pod.Spec.Containers[i].Resources.Requests
		addRequest(&cpu, requests, corev1.ResourceCPU)
		addRequest(&memory, requests, corev1.ResourceMemory)
	}
	for i := range pod.Spec.InitContainers {
		container := &pod.Spec.InitContainers[i]
		cpuSum, memorySum := &initCPU, &initMemory
		if container.RestartPolicy != nil && *container.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			cpuSum, memorySum = &cpu, &memory
		}
		addRequest(cpuSum, container.Resources.Requests, corev1.ResourceCPU)
		addRequest(memorySum, container.Resources.Requests, corev1.ResourceMemory)
	}
	return cpu, memory, initCPU, initMemory
}

func addRequest(target *resource.Quantity, list corev1.ResourceList, name corev1.ResourceName) {
	if quantity, ok := list[name]; ok {
		target.Add(quantity)
	}
}

// PodRecord is what a recalculation reads of one cached pod: its identity,
// node and whether it is terminated without decoding a compact pod, and its
// summary (Summary) computed only when asked — after the caller's filters.
type PodRecord struct {
	Namespace, Name string
	UID             types.UID
	NodeName        string
	terminated      bool

	stored  *compactObject // the summary's holder; nil for the other forms
	decoded *corev1.Pod    // the other forms, decoded already
	summary *PodSummary
	asked   bool
}

// Terminated reports a Succeeded or Failed pod. A phase this build does not
// know is not terminated.
func (r *PodRecord) Terminated() bool { return r.terminated }

// Summary returns the pod's summary; false when the pod does not decode — the
// caller then skips the pod altogether, as a listing of decoded pods did. The
// first call computes it (a compact pod keeps it for every later reader), the
// next ones return it.
func (r *PodRecord) Summary() (*PodSummary, bool) {
	if !r.asked {
		r.asked = true
		if r.stored != nil {
			r.summary = r.stored.podSummary()
		} else {
			r.summary = newPodSummary(r.decoded)
			podSummaryComputed.Inc()
		}
	}
	return r.summary, r.summary != failedPodSummary
}

// podSummary returns the compact pod's summary, computing it on first use; a
// pod that does not decode gets failedPodSummary. Two readers racing compute
// twice and keep the first: the results are equal. Only the kept one is
// counted, so the counter is one per pod version.
func (c *compactObject) podSummary() *PodSummary {
	if s := c.summary.Load(); s != nil {
		return s
	}
	s := failedPodSummary
	if pod := podFrom(c); pod != nil {
		s = newPodSummary(pod)
	}
	if c.summary.CompareAndSwap(nil, s) {
		if s == failedPodSummary {
			podSummaryFailed.Inc()
		} else {
			podSummaryComputed.Inc()
		}
	}
	return c.summary.Load()
}

// podRecordOf builds the record of a stored object; false for an object that
// is not a pod or does not decode when the record needs it. A compact pod with
// its placement is read without decoding; one without placement (built that
// way only in tests), an Unstructured (kill switch) or a typed pod is decoded
// for its node and phase on every pass.
func podRecordOf(obj interface{}) (PodRecord, bool) {
	if c, ok := obj.(*compactObject); ok && c.hasPlacement() {
		if !podKind(c.Kind) {
			return PodRecord{}, false
		}
		return PodRecord{
			Namespace: c.Namespace, Name: c.Name, UID: c.UID, NodeName: c.nodeName(),
			terminated: c.podPhase == phaseSucceeded || c.podPhase == phaseFailed,
			stored:     c,
		}, true
	}
	pod := podFrom(obj)
	if pod == nil {
		return PodRecord{}, false
	}
	record := PodRecord{
		Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID, NodeName: pod.Spec.NodeName,
		terminated: pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed,
		decoded:    pod,
	}
	if c, ok := obj.(*compactObject); ok {
		record.stored, record.decoded = c, nil
	}
	return record, true
}

// WorkloadOwner resolves the workload that owns a pod: "namespace/Kind/name",
// or "" when no supported workload controls it. DaemonSet and StatefulSet come
// from the controller owner reference; a ReplicaSet resolves to its Deployment
// through the pod-template-hash label (the ReplicaSet is named
// "<deployment>-<hash>"); a standalone ReplicaSet, a Job and any other
// controller give "".
func WorkloadOwner(pod metav1.Object) string {
	namespace := pod.GetNamespace()
	if namespace == "" {
		return ""
	}
	for _, ref := range pod.GetOwnerReferences() {
		if ref.Controller == nil || !*ref.Controller {
			continue
		}
		switch ref.Kind {
		case "DaemonSet":
			return namespace + "/DaemonSet/" + ref.Name
		case "StatefulSet":
			return namespace + "/StatefulSet/" + ref.Name
		case "ReplicaSet":
			hash := pod.GetLabels()["pod-template-hash"]
			if hash == "" {
				return ""
			}
			deployment, found := strings.CutSuffix(ref.Name, "-"+hash)
			if !found || deployment == "" {
				return ""
			}
			return namespace + "/Deployment/" + deployment
		default:
			return ""
		}
	}
	return ""
}
