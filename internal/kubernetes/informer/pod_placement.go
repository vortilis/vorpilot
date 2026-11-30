// pod_placement.go — a compact pod's node and phase. The metrics
// aggregators read every pod's spec.nodeName and status.phase on each poll;
// decoding the whole pod for two fields was a third of the hub's allocations.
// The compact form keeps them beside the metadata, set where the compact
// object is built (compactFromTyped, compactFromUnstructured), so they always
// match the stored bytes; an update replaces the object, never edits it.
//
// The phase is a one-byte code in the padding after compactObject.format, and
// the node name is interned (unique.Handle): one string per node, not a copy
// per pod — decoding copies it — so the placement adds 8 bytes to the struct
// and grows no cached object's size class (TestCompactObject_SizeClass). A
// phase this build does not know is kept as phaseOther: readers that need its
// exact text decode that pod.
package informer

import (
	"unique"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type podPhaseCode uint8

const (
	phaseNone podPhaseCode = iota // not a pod, or no placement recorded
	phaseEmpty
	phasePending
	phaseRunning
	phaseSucceeded
	phaseFailed
	phaseUnknown
	phaseOther // a phase this build does not know: decode for its text
)

func encodePodPhase(phase corev1.PodPhase) podPhaseCode {
	switch phase {
	case "":
		return phaseEmpty
	case corev1.PodPending:
		return phasePending
	case corev1.PodRunning:
		return phaseRunning
	case corev1.PodSucceeded:
		return phaseSucceeded
	case corev1.PodFailed:
		return phaseFailed
	case corev1.PodUnknown:
		return phaseUnknown
	}
	return phaseOther
}

// phase returns the recorded phase; false when there is no placement or its
// text is not kept (phaseOther).
func (c podPhaseCode) phase() (corev1.PodPhase, bool) {
	switch c {
	case phaseEmpty:
		return "", true
	case phasePending:
		return corev1.PodPending, true
	case phaseRunning:
		return corev1.PodRunning, true
	case phaseSucceeded:
		return corev1.PodSucceeded, true
	case phaseFailed:
		return corev1.PodFailed, true
	case phaseUnknown:
		return corev1.PodUnknown, true
	}
	return "", false
}

func (c *compactObject) setPlacement(nodeName string, phase corev1.PodPhase) {
	c.node, c.podPhase = unique.Make(nodeName), encodePodPhase(phase)
}

// hasPlacement reports a compact pod whose node is recorded (any phase code).
func (c *compactObject) hasPlacement() bool { return c.podPhase != phaseNone }

// nodeName is the recorded node; only with hasPlacement (the zero Handle has
// no value).
func (c *compactObject) nodeName() string { return c.node.Value() }

// placeTyped records the placement of a typed pod.
func placeTyped(c *compactObject, obj interface{}) {
	if pod, ok := obj.(*corev1.Pod); ok {
		c.setPlacement(pod.Spec.NodeName, pod.Status.Phase)
	}
}

// placeUnstructured records the placement of a core-group pod.
func placeUnstructured(c *compactObject, u *unstructured.Unstructured) {
	if u.GetAPIVersion() != "v1" || u.GetKind() != "Pod" {
		return
	}
	nodeName, _, _ := unstructured.NestedString(u.Object, "spec", "nodeName")
	phase, _, _ := unstructured.NestedString(u.Object, "status", "phase")
	c.setPlacement(nodeName, corev1.PodPhase(phase))
}
