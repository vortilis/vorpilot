// workloads.go — the pods of an object for its usage history: the
// name pattern its pods had and have (podnames.go), since when that pattern is
// complete, and the requests / limits of its current pods (for a namespace,
// all of its pods).
//
// Read with the cluster's base identity, like everything else here: the
// caller has already been allowed to read the object itself, which is the
// whole gate by design. An administrator may narrow Scout's
// ServiceAccount; then the caller's own reads (Fallback) are tried, and what
// neither may list stays unknown — a Deployment without its ReplicaSets has
// no pattern, any object without its pods has no current requests.
//
// A pod set is reused for PodSetTTL by every caller allowed the object,
// including one built from a caller's fallback reads (by design: the gate is
// the object).
package metricsstore

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// workloadListPage is the page size of ReplicaSet and pod lists.
const workloadListPage = 500

// revisionAnnotation is the Deployment revision a ReplicaSet carries.
const revisionAnnotation = "deployment.kubernetes.io/revision"

// legacyJobNameLabel names a Job's pods on every supported Kubernetes version
// (batch.kubernetes.io/job-name only since 1.27).
const legacyJobNameLabel = "job-name"

// WorkloadReader lists what an object's pods are found from.
type WorkloadReader interface {
	// ReplicaSets lists the ReplicaSets of namespace matching selector.
	ReplicaSets(ctx context.Context, namespace, selector string) ([]appsv1.ReplicaSet, error)
	// Pods visits the pods of namespace matching selector, page by page.
	Pods(ctx context.Context, namespace, selector string, visit func(*corev1.Pod)) error
}

// NewWorkloadReader reads through client — for the caller's fallback reads.
func NewWorkloadReader(client kubernetes.Interface) WorkloadReader {
	return newKubeCluster(client)
}

func (k *kubeCluster) ReplicaSets(ctx context.Context, namespace, selector string) ([]appsv1.ReplicaSet, error) {
	var out []appsv1.ReplicaSet
	options := metav1.ListOptions{LabelSelector: selector, Limit: workloadListPage}
	for {
		list, err := k.client.AppsV1().ReplicaSets(namespace).List(ctx, options)
		if err != nil {
			return nil, err
		}
		out = append(out, list.Items...)
		if list.Continue == "" {
			return out, nil
		}
		options.Continue = list.Continue
	}
}

func (k *kubeCluster) Pods(ctx context.Context, namespace, selector string, visit func(*corev1.Pod)) error {
	options := metav1.ListOptions{LabelSelector: selector, Limit: workloadListPage}
	for {
		list, err := k.client.CoreV1().Pods(namespace).List(ctx, options)
		if err != nil {
			return err
		}
		for i := range list.Items {
			visit(&list.Items[i])
		}
		if list.Continue == "" {
			return nil
		}
		options.Continue = list.Continue
	}
}

// TargetKind is the kind of object a history is for.
type TargetKind int

const (
	TargetPod TargetKind = iota + 1
	TargetDeployment
	TargetReplicaSet
	TargetStatefulSet
	TargetDaemonSet
	TargetJob
	TargetCronJob
	TargetNode
	TargetPVC
	// TargetNamespace: every pod of a namespace, past and present (no pod
	// set: the namespace label selects them).
	TargetNamespace
	// TargetCluster: the cluster's nodes, summed.
	TargetCluster
	// TargetNodeGroups: the cluster's nodes, summed by the values of node
	// labels (Store.NodeGroups; the target's name holds the labels).
	TargetNodeGroups
)

// Target is the object of a history, as the caller read it.
type Target struct {
	Kind      TargetKind
	Namespace string // "" for a Node
	Name      string
	UID       string
	// Selector is the label selector of a workload's pods, from its spec.
	Selector string
	// Pod is the object itself for TargetPod: its spec gives the requests.
	Pod *corev1.Pod
	// Indexed / Completions: the completion mode and completions of a Job,
	// or of a CronJob's Job template.
	Indexed     bool
	Completions int32
	// ActiveJobs: a CronJob's running Jobs, by name.
	ActiveJobs []string
}

// Resources are the summed requests and limits of an object's current pods.
// A limit is set only when every counted container has one: a sum over some
// containers would draw a ceiling below the real one.
type Resources struct {
	Pods                        int
	CPURequests, MemoryRequests float64 // cores, bytes
	CPULimits, MemoryLimits     float64
	HasCPULimits, HasMemLimits  bool
}

// podSet is what a history needs to know about an object's pods.
type podSet struct {
	// pattern matches the names of its pods, past and present; "" when they
	// cannot be named — or need not be: a namespace's are all its pods.
	pattern string
	// unknown: the pods cannot be named because nobody may list the
	// Deployment's ReplicaSets — not because the store lacks data.
	unknown bool
	// knownSince: before this the pattern may miss pods (a Deployment's
	// ReplicaSets older than the ones kept); zero when complete.
	knownSince time.Time
	builtAt    time.Time

	// target and owners (UIDs of the current pods' controllers) say how the
	// current pods are found, when a history needs them (readCurrent). The
	// target is kept without its Pod object: a pod's own sums
	// are taken when the set is built, in podResources.
	target       Target
	owners       map[string]bool
	podResources *Resources

	// current and currentAt: the current pods' sums, read only for a history
	// without kube-state-metrics and reused for
	// PodSetTTL. Guarded by the history cache's lock; nil until read.
	current   *Resources
	currentAt time.Time
}

// podSetLimits bound one pod set.
type podSetLimits struct {
	maxRevisions    int
	maxPatternBytes int
}

// readersOf is base, then fallback where base is refused.
func readersOf(base, fallback WorkloadReader) []WorkloadReader {
	if fallback == nil {
		return []WorkloadReader{base}
	}
	return []WorkloadReader{base, fallback}
}

// buildPodSet names target's pods, reading with base, then with fallback
// where base is refused. An error other than a refusal fails the build (the
// caller answers "unavailable"). The current pods are not read here.
func buildPodSet(ctx context.Context, base, fallback WorkloadReader, target Target, limits podSetLimits, now time.Time) (*podSet, error) {
	set := &podSet{builtAt: now, target: target}
	set.target.Pod = nil
	switch target.Kind {
	case TargetPod:
		set.pattern = exactPod(target.Name)
		if target.Pod != nil {
			set.podResources = &Resources{}
			addPodResources(set.podResources, target.Pod, true)
		}
	case TargetDeployment:
		var replicaSets []appsv1.ReplicaSet
		err := tryReaders(readersOf(base, fallback), func(r WorkloadReader) (err error) {
			replicaSets, err = r.ReplicaSets(ctx, target.Namespace, target.Selector)
			return err
		})
		switch {
		case isForbidden(err):
			set.unknown = true // nothing nameable, nothing countable
		case err != nil:
			return nil, err
		default:
			set.owners = deploymentPattern(set, target.UID, replicaSets, limits)
		}
	case TargetReplicaSet, TargetDaemonSet:
		set.pattern, set.owners = controllerPods(target.Name), map[string]bool{target.UID: true}
	case TargetStatefulSet:
		set.pattern, set.owners = statefulSetPods(target.Name), map[string]bool{target.UID: true}
	case TargetJob:
		set.pattern = jobPods(literal(target.Name), target.Indexed, indexDigitsFor(target.Completions))
		set.owners = map[string]bool{target.UID: true}
	case TargetCronJob:
		set.pattern = cronJobPods(target.Name, indexDigitsFor(target.Completions))
	}
	return set, nil
}

// readCurrent sums the requests and limits of set's current pods; nil when
// they could not be read.
func readCurrent(ctx context.Context, readers []WorkloadReader, set *podSet) *Resources {
	target := set.target
	switch {
	case target.Kind == TargetPod:
		return set.podResources
	case target.Kind == TargetCronJob:
		return cronJobCurrent(ctx, readers, target)
	case target.Kind == TargetNamespace:
		return namespaceCurrent(ctx, readers, target.Namespace)
	case set.unknown:
		return nil
	case len(set.owners) == 0:
		return &Resources{}
	}
	current := &Resources{}
	err := tryReaders(readers, func(r WorkloadReader) error {
		*current = Resources{}
		return r.Pods(ctx, target.Namespace, target.Selector, func(pod *corev1.Pod) {
			if ownedBy(pod, set.owners) {
				addPodResources(current, pod, false)
			}
		})
	})
	if err != nil {
		return nil
	}
	return current
}

// namespaceCurrent sums every pod of a namespace that holds resources now;
// nil when they could not be read.
func namespaceCurrent(ctx context.Context, readers []WorkloadReader, namespace string) *Resources {
	current := &Resources{}
	err := tryReaders(readers, func(r WorkloadReader) error {
		*current = Resources{}
		return r.Pods(ctx, namespace, "", func(pod *corev1.Pod) { addPodResources(current, pod, false) })
	})
	if err != nil {
		return nil
	}
	return current
}

// cronJobCurrent sums the pods of a CronJob's running Jobs; nil when they
// could not be read.
func cronJobCurrent(ctx context.Context, readers []WorkloadReader, target Target) *Resources {
	current := &Resources{}
	if len(target.ActiveJobs) == 0 {
		return current
	}
	active := make(map[string]bool, len(target.ActiveJobs))
	for _, job := range target.ActiveJobs {
		active[job] = true
	}
	selector := legacyJobNameLabel + " in (" + strings.Join(target.ActiveJobs, ",") + ")"
	err := tryReaders(readers, func(r WorkloadReader) error {
		*current = Resources{}
		return r.Pods(ctx, target.Namespace, selector, func(pod *corev1.Pod) {
			if owner := metav1.GetControllerOf(pod); owner != nil && owner.Kind == "Job" && active[owner.Name] {
				addPodResources(current, pod, false)
			}
		})
	})
	if err != nil {
		return nil
	}
	return current
}

// tryReaders runs read with each reader until one is not refused.
func tryReaders(readers []WorkloadReader, read func(WorkloadReader) error) error {
	var err error
	for _, reader := range readers {
		if err = read(reader); !isForbidden(err) {
			return err
		}
	}
	return err
}

// deploymentPattern names the pods of a Deployment's ReplicaSets, newest
// first, as many as fit the limits, and returns the UIDs of those ReplicaSets
// (owners of its current pods). knownSince is the oldest one kept, unless that
// one is the first revision.
func deploymentPattern(set *podSet, deploymentUID string, replicaSets []appsv1.ReplicaSet, limits podSetLimits) map[string]bool {
	owned := make([]*appsv1.ReplicaSet, 0, len(replicaSets))
	for i := range replicaSets {
		if owner := metav1.GetControllerOf(&replicaSets[i]); owner != nil && string(owner.UID) == deploymentUID {
			owned = append(owned, &replicaSets[i])
		}
	}
	sort.Slice(owned, func(i, j int) bool {
		if ri, rj := revisionOf(owned[i]), revisionOf(owned[j]); ri != rj {
			return ri > rj
		}
		return owned[i].CreationTimestamp.After(owned[j].CreationTimestamp.Time)
	})
	owners := make(map[string]bool, len(owned))
	var prefixes []nameTemplate
	length := len(generatedSuffix) + len("(?:)")
	var oldest *appsv1.ReplicaSet
	for _, rs := range owned {
		prefix := controllerPrefix(rs.Name)
		// Counted as it stands in the query: quoting doubles every backslash
		// of an escaped dot.
		size := len(quoted(prefix.truncate(maxGeneratedNameLength).regex())) - 2 + 1
		if len(prefixes) == limits.maxRevisions || length+size > limits.maxPatternBytes {
			break
		}
		prefixes = append(prefixes, prefix)
		length += size
		owners[string(rs.UID)] = true
		oldest = rs
	}
	if len(prefixes) > 0 {
		set.pattern = generatedAmong(prefixes)
	}
	if oldest != nil && revisionOf(oldest) != 1 {
		set.knownSince = oldest.CreationTimestamp.Time
	}
	return owners
}

// revisionOf is a ReplicaSet's Deployment revision, 0 when unknown.
func revisionOf(rs *appsv1.ReplicaSet) int64 {
	revision, err := strconv.ParseInt(rs.Annotations[revisionAnnotation], 10, 64)
	if err != nil {
		return 0
	}
	return revision
}

// ownedBy: the pod's controller is one of owners.
func ownedBy(pod *corev1.Pod, owners map[string]bool) bool {
	owner := metav1.GetControllerOf(pod)
	return owner != nil && owners[string(owner.UID)]
}

// addPodResources adds a pod's requests and limits: its containers and its
// native sidecars (init containers that keep running). A workload counts only
// pods that hold resources now (Pending, Running); a pod asked for by name
// counts whatever its phase.
func addPodResources(sum *Resources, pod *corev1.Pod, anyPhase bool) {
	if !anyPhase && pod.Status.Phase != corev1.PodPending && pod.Status.Phase != corev1.PodRunning {
		return
	}
	if sum.Pods == 0 {
		sum.HasCPULimits, sum.HasMemLimits = true, true
	}
	sum.Pods++
	add := func(container *corev1.Container) {
		requests, limits := container.Resources.Requests, container.Resources.Limits
		sum.CPURequests += quantity(requests, corev1.ResourceCPU)
		sum.MemoryRequests += quantity(requests, corev1.ResourceMemory)
		if cpu, ok := limits[corev1.ResourceCPU]; ok {
			sum.CPULimits += cpu.AsApproximateFloat64()
		} else {
			sum.HasCPULimits = false
		}
		if memory, ok := limits[corev1.ResourceMemory]; ok {
			sum.MemoryLimits += memory.AsApproximateFloat64()
		} else {
			sum.HasMemLimits = false
		}
	}
	for i := range pod.Spec.Containers {
		add(&pod.Spec.Containers[i])
	}
	for i := range pod.Spec.InitContainers {
		if policy := pod.Spec.InitContainers[i].RestartPolicy; policy != nil && *policy == corev1.ContainerRestartPolicyAlways {
			add(&pod.Spec.InitContainers[i])
		}
	}
}

func quantity(list corev1.ResourceList, name corev1.ResourceName) float64 {
	if q, ok := list[name]; ok {
		return q.AsApproximateFloat64()
	}
	return 0
}
