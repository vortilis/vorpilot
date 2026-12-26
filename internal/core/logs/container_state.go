// Package logs - container_state.go
//
// What a pod's status says about the log of one of its containers: which run
// the kubelet answers with, whether that run is over, and whether the container
// can start again. Pure functions over the pod object.
package logs

import (
	"slices"

	corev1 "k8s.io/api/core/v1"
)

// containerView is one container as its pod describes it.
type containerView struct {
	inSpec bool
	// readable: the kubelet has a log to answer with.
	readable bool
	// run identifies the run that a request without previous=true reads. Empty
	// when the status does not name it.
	run      string
	restarts int32
	// ended: that run is over, its log grows no more.
	ended bool
	// previous: previous=true reads the run before this one. A waiting container
	// answers both requests with the same run.
	previous bool
	// finished: the container will not start again.
	finished bool
}

func viewContainer(pod *corev1.Pod, name string) containerView {
	view := containerView{inSpec: slices.Contains(podContainers(pod), name)}
	over := podOver(pod)
	status := containerStatus(pod, name)
	if status == nil {
		// Not started yet, or a status that is late: once the pod has a node,
		// the kubelet is asked.
		view.finished = over || pod.DeletionTimestamp != nil
		view.ended = view.finished
		view.readable = pod.Spec.NodeName != "" && pod.Status.Phase != corev1.PodPending
		return view
	}
	view.restarts = status.RestartCount
	last := status.LastTerminationState.Terminated
	switch {
	case status.State.Running != nil:
		view.run = status.ContainerID
		view.readable = true
		view.previous = view.restarts > 0 || last != nil
		view.ended = over
	case status.State.Terminated != nil && (status.State.Terminated.ContainerID != "" || last == nil):
		view.run = status.State.Terminated.ContainerID
		view.readable = view.run != ""
		view.previous = view.restarts > 0 || last != nil
		view.ended = true
	case last != nil:
		view.run = last.ContainerID
		view.readable = view.run != ""
		view.ended = true
	}
	view.finished = over || containerFinished(pod, name, status.State)
	return view
}

func podOver(pod *corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
}

func containerFinished(pod *corev1.Pod, name string, state corev1.ContainerState) bool {
	switch {
	case state.Running != nil:
		return false
	case pod.DeletionTimestamp != nil: // the kubelet starts nothing more in it
		return true
	default:
		return state.Terminated != nil && !mayRestart(pod, name, state.Terminated.ExitCode)
	}
}

// podContainers lists the names of all containers, init and ephemeral included.
func podContainers(pod *corev1.Pod) []string {
	var names []string
	for _, c := range pod.Spec.Containers {
		names = append(names, c.Name)
	}
	for _, c := range pod.Spec.InitContainers {
		names = append(names, c.Name)
	}
	for _, c := range pod.Spec.EphemeralContainers {
		names = append(names, c.Name)
	}
	return names
}

func containerStatus(pod *corev1.Pod, name string) *corev1.ContainerStatus {
	for _, statuses := range [][]corev1.ContainerStatus{
		pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses, pod.Status.EphemeralContainerStatuses,
	} {
		for i := range statuses {
			if statuses[i].Name == name {
				return &statuses[i]
			}
		}
	}
	return nil
}

// mayRestart reports whether the kubelet may start the container again after it
// exited with this code. What is not clear counts as yes: waiting for a run
// that never comes costs a check now and then, giving up costs its log.
func mayRestart(pod *corev1.Pod, name string, exitCode int32) bool {
	// A rule of one container can restart all of them, finished ones too.
	for _, containers := range [][]corev1.Container{pod.Spec.InitContainers, pod.Spec.Containers} {
		for _, c := range containers {
			for _, rule := range c.RestartPolicyRules {
				if rule.Action != corev1.ContainerRestartRuleActionRestart {
					return true
				}
			}
		}
	}
	policy := corev1.ContainerRestartPolicy(pod.Spec.RestartPolicy)
	if i := indexContainer(pod.Spec.InitContainers, name); i >= 0 {
		// An init container that succeeded is done, whatever the pod's policy;
		// its own policy Always makes it a sidecar.
		if policy != corev1.ContainerRestartPolicyNever {
			policy = corev1.ContainerRestartPolicyOnFailure
		}
		return restartsAfter(pod.Spec.InitContainers[i], policy, exitCode)
	}
	if i := indexContainer(pod.Spec.Containers, name); i >= 0 {
		return restartsAfter(pod.Spec.Containers[i], policy, exitCode)
	}
	return false // an ephemeral container runs once
}

func indexContainer(containers []corev1.Container, name string) int {
	return slices.IndexFunc(containers, func(c corev1.Container) bool { return c.Name == name })
}

func restartsAfter(c corev1.Container, policy corev1.ContainerRestartPolicy, exitCode int32) bool {
	for _, rule := range c.RestartPolicyRules {
		if rule.ExitCodes == nil {
			return true
		}
		listed := slices.Contains(rule.ExitCodes.Values, exitCode)
		if listed == (rule.ExitCodes.Operator != corev1.ContainerRestartRuleOnExitCodesOpNotIn) {
			return true
		}
	}
	if c.RestartPolicy != nil {
		policy = *c.RestartPolicy
	}
	switch policy {
	case corev1.ContainerRestartPolicyNever:
		return false
	case corev1.ContainerRestartPolicyOnFailure:
		return exitCode != 0
	default:
		return true
	}
}
