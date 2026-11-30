// readiness.go judges whether an object of a release's manifest is ready, for
// the failure reason of a revision: the workload kinds by their rollout status,
// Jobs by their conditions, Pods by phase and Ready, PVCs by phase, Services of
// type LoadBalancer by an address. Any other kind that exists counts as ready:
// Helm itself waits on these kinds only.
package helm

import (
	"fmt"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Resource states.
const (
	StateReady     = "READY"
	StateNotReady  = "NOT_READY"
	StateMissing   = "MISSING"
	StateForbidden = "FORBIDDEN"
	StateUnknown   = "UNKNOWN"
)

// Judgement is the readiness of one object.
type Judgement struct {
	State   string
	Reason  string
	Message string
}

func ready() Judgement { return Judgement{State: StateReady} }

func notReady(reason, message string) Judgement {
	return Judgement{State: StateNotReady, Reason: reason, Message: message}
}

// Judge returns the readiness of obj.
func Judge(obj *unstructured.Unstructured) Judgement {
	switch obj.GetKind() {
	case "Deployment":
		return judgeDeployment(obj)
	case "StatefulSet":
		return judgeStatefulSet(obj)
	case "DaemonSet":
		return judgeDaemonSet(obj)
	case "Job":
		return judgeJob(obj)
	case "Pod":
		return judgePod(obj)
	case "PersistentVolumeClaim":
		phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
		if phase == "Bound" {
			return ready()
		}
		return notReady(phaseOr(phase, "Pending"), "The claim is not bound to a volume")
	case "Service":
		serviceType, _, _ := unstructured.NestedString(obj.Object, "spec", "type")
		if serviceType != "LoadBalancer" {
			return ready()
		}
		ingress, _, _ := unstructured.NestedSlice(obj.Object, "status", "loadBalancer", "ingress")
		if len(ingress) > 0 {
			return ready()
		}
		return notReady("NoAddress", "The load balancer has no address yet")
	default:
		return ready()
	}
}

func judgeDeployment(obj *unstructured.Unstructured) Judgement {
	if j, stale := staleGeneration(obj); stale {
		return j
	}
	if cond := condition(obj, "Progressing"); cond != nil && cond.status == "False" {
		return notReady(cond.reason, cond.message)
	}
	want := replicas(obj)
	updated := statusInt(obj, "updatedReplicas")
	available := statusInt(obj, "availableReplicas")
	if updated < want {
		return notReady("Updating", fmt.Sprintf("%d of %d replicas updated", updated, want))
	}
	if available < want {
		if cond := condition(obj, "Available"); cond != nil && cond.status == "False" {
			return notReady(cond.reason, cond.message)
		}
		return notReady("Unavailable", fmt.Sprintf("%d of %d replicas available", available, want))
	}
	return ready()
}

func judgeStatefulSet(obj *unstructured.Unstructured) Judgement {
	if j, stale := staleGeneration(obj); stale {
		return j
	}
	want := replicas(obj)
	readyCount := statusInt(obj, "readyReplicas")
	if readyCount < want {
		return notReady("Unavailable", fmt.Sprintf("%d of %d replicas ready", readyCount, want))
	}
	strategy, _, _ := unstructured.NestedString(obj.Object, "spec", "updateStrategy", "type")
	if strategy == "" || strategy == "RollingUpdate" {
		current, _, _ := unstructured.NestedString(obj.Object, "status", "currentRevision")
		update, _, _ := unstructured.NestedString(obj.Object, "status", "updateRevision")
		if update != "" && current != update {
			updated := statusInt(obj, "updatedReplicas")
			return notReady("Updating", fmt.Sprintf("%d of %d replicas updated", updated, want))
		}
	}
	return ready()
}

func judgeDaemonSet(obj *unstructured.Unstructured) Judgement {
	if j, stale := staleGeneration(obj); stale {
		return j
	}
	desired := statusInt(obj, "desiredNumberScheduled")
	if updated := statusInt(obj, "updatedNumberScheduled"); updated < desired {
		return notReady("Updating", fmt.Sprintf("%d of %d pods updated", updated, desired))
	}
	if readyCount := statusInt(obj, "numberReady"); readyCount < desired {
		return notReady("Unavailable", fmt.Sprintf("%d of %d pods ready", readyCount, desired))
	}
	return ready()
}

func judgeJob(obj *unstructured.Unstructured) Judgement {
	if cond := condition(obj, "Failed"); cond != nil && cond.status == "True" {
		return notReady(phaseOr(cond.reason, "Failed"), cond.message)
	}
	if cond := condition(obj, "Complete"); cond != nil && cond.status == "True" {
		return ready()
	}
	active := statusInt(obj, "active")
	failed := statusInt(obj, "failed")
	return notReady("Running", fmt.Sprintf("%d active, %d failed pods", active, failed))
}

func judgePod(obj *unstructured.Unstructured) Judgement {
	phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
	switch phase {
	case "Succeeded":
		return ready()
	case "Failed":
		reason, _, _ := unstructured.NestedString(obj.Object, "status", "reason")
		message, _, _ := unstructured.NestedString(obj.Object, "status", "message")
		return notReady(phaseOr(reason, "Failed"), message)
	}
	if cond := condition(obj, "Ready"); cond != nil && cond.status == "True" {
		return ready()
	}
	if reason, message := waitingContainer(obj); reason != "" {
		return notReady(reason, message)
	}
	return notReady(phaseOr(phase, "Pending"), "The pod is not ready")
}

// staleGeneration: the controller has not seen the latest spec yet.
func staleGeneration(obj *unstructured.Unstructured) (Judgement, bool) {
	observed := statusInt(obj, "observedGeneration")
	if obj.GetGeneration() > 0 && observed < obj.GetGeneration() {
		return notReady("Pending", "The controller has not seen the latest change yet"), true
	}
	return Judgement{}, false
}

func replicas(obj *unstructured.Unstructured) int64 {
	if n, found, _ := unstructured.NestedInt64(obj.Object, "spec", "replicas"); found {
		return n
	}
	return 1
}

func statusInt(obj *unstructured.Unstructured, field string) int64 {
	n, _, _ := unstructured.NestedInt64(obj.Object, "status", field)
	return n
}

type conditionInfo struct{ status, reason, message string }

func condition(obj *unstructured.Unstructured, conditionType string) *conditionInfo {
	conditions, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	for _, item := range conditions {
		cond, ok := item.(map[string]any)
		if !ok || cond["type"] != conditionType {
			continue
		}
		info := &conditionInfo{}
		info.status, _ = cond["status"].(string)
		info.reason, _ = cond["reason"].(string)
		info.message, _ = cond["message"].(string)
		return info
	}
	return nil
}

// waitingContainer is the first container waiting with a reason
// (CrashLoopBackOff, ImagePullBackOff, ...), init containers first.
func waitingContainer(obj *unstructured.Unstructured) (string, string) {
	for _, field := range []string{"initContainerStatuses", "containerStatuses"} {
		statuses, _, _ := unstructured.NestedSlice(obj.Object, "status", field)
		for _, item := range statuses {
			status, ok := item.(map[string]any)
			if !ok {
				continue
			}
			reason, _, _ := unstructured.NestedString(status, "state", "waiting", "reason")
			if reason == "" {
				continue
			}
			message, _, _ := unstructured.NestedString(status, "state", "waiting", "message")
			name, _ := status["name"].(string)
			if message == "" {
				message = "container " + name
			} else {
				message = "container " + name + ": " + message
			}
			return reason, message
		}
	}
	return "", ""
}

func phaseOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
