package logs

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func terminated(id string, code int32) corev1.ContainerState {
	return corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ContainerID: id, ExitCode: code}}
}

func TestViewContainer(t *testing.T) {
	running := corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	waiting := corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}
	status := func(state, last corev1.ContainerState, restarts int32) []corev1.ContainerStatus {
		return []corev1.ContainerStatus{{
			Name: "app", ContainerID: "current", State: state, LastTerminationState: last, RestartCount: restarts,
		}}
	}
	none := corev1.ContainerState{}
	tests := []struct {
		name   string
		change func(*corev1.Pod)
		want   containerView
	}{
		{"running", func(p *corev1.Pod) { p.Status.ContainerStatuses = status(running, none, 0) },
			containerView{inSpec: true, readable: true, run: "current"}},
		{"running after a restart", func(p *corev1.Pod) { p.Status.ContainerStatuses = status(running, terminated("old", 1), 1) },
			containerView{inSpec: true, readable: true, run: "current", restarts: 1, previous: true}},
		{"in back-off: the last run answers", func(p *corev1.Pod) { p.Status.ContainerStatuses = status(waiting, terminated("old", 1), 1) },
			containerView{inSpec: true, readable: true, run: "old", restarts: 1, ended: true}},
		{"creating", func(p *corev1.Pod) { p.Status.ContainerStatuses = status(waiting, none, 0) },
			containerView{inSpec: true}},
		{"exited, restarts", func(p *corev1.Pod) { p.Status.ContainerStatuses = status(terminated("t", 0), none, 0) },
			containerView{inSpec: true, readable: true, run: "t", ended: true}},
		{"exited, the next one could not be created", func(p *corev1.Pod) {
			p.Status.ContainerStatuses = status(terminated("", 128), terminated("old", 1), 1)
		}, containerView{inSpec: true, readable: true, run: "old", restarts: 1, ended: true}},
		{"no status, no node", func(p *corev1.Pod) { p.Spec.NodeName, p.Status.Phase = "", corev1.PodPending },
			containerView{inSpec: true}},
		{"no status on a running pod: the kubelet is asked", func(*corev1.Pod) {},
			containerView{inSpec: true, readable: true}},
		{"being deleted, still running", func(p *corev1.Pod) {
			p.DeletionTimestamp = &metav1.Time{}
			p.Status.ContainerStatuses = status(running, none, 0)
		}, containerView{inSpec: true, readable: true, run: "current"}},
		{"being deleted, exited", func(p *corev1.Pod) {
			p.DeletionTimestamp = &metav1.Time{}
			p.Status.ContainerStatuses = status(terminated("t", 0), none, 0)
		}, containerView{inSpec: true, readable: true, run: "t", ended: true, finished: true}},
		{"evicted before it started", func(p *corev1.Pod) { p.Status.Phase = corev1.PodFailed },
			containerView{inSpec: true, readable: true, ended: true, finished: true}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			pod := logPod("web-1", "a", "app")
			test.change(pod)
			if got := viewContainer(pod, "app"); got != test.want {
				t.Errorf("got  %+v\nwant %+v", got, test.want)
			}
		})
	}
	if viewContainer(logPod("web-1", "a", "app"), "other").inSpec {
		t.Error("a container that is not in the pod was found")
	}
}

func TestMayRestart(t *testing.T) {
	policy := func(p corev1.ContainerRestartPolicy) *corev1.ContainerRestartPolicy { return &p }
	rule := func(action corev1.ContainerRestartRuleAction, op corev1.ContainerRestartRuleOnExitCodesOperator, codes ...int32) []corev1.ContainerRestartRule {
		return []corev1.ContainerRestartRule{{
			Action: action, ExitCodes: &corev1.ContainerRestartRuleOnExitCodes{Operator: op, Values: codes},
		}}
	}
	const (
		in         = corev1.ContainerRestartRuleOnExitCodesOpIn
		notIn      = corev1.ContainerRestartRuleOnExitCodesOpNotIn
		restart    = corev1.ContainerRestartRuleActionRestart
		restartAll = corev1.ContainerRestartRuleActionRestartAllContainers
	)
	tests := []struct {
		name      string
		pod       corev1.RestartPolicy
		container corev1.Container
		init      bool
		code      int32
		want      bool
	}{
		{"always", corev1.RestartPolicyAlways, corev1.Container{}, false, 0, true},
		{"on failure, succeeded", corev1.RestartPolicyOnFailure, corev1.Container{}, false, 0, false},
		{"on failure, failed", corev1.RestartPolicyOnFailure, corev1.Container{}, false, 1, true},
		{"never", corev1.RestartPolicyNever, corev1.Container{}, false, 1, false},
		{"init container succeeded", corev1.RestartPolicyAlways, corev1.Container{}, true, 0, false},
		{"init container failed", corev1.RestartPolicyAlways, corev1.Container{}, true, 1, true},
		{"init container failed, never", corev1.RestartPolicyNever, corev1.Container{}, true, 1, false},
		{"sidecar", corev1.RestartPolicyNever,
			corev1.Container{RestartPolicy: policy(corev1.ContainerRestartPolicyAlways)}, true, 0, true},
		{"the container's own policy wins", corev1.RestartPolicyAlways,
			corev1.Container{RestartPolicy: policy(corev1.ContainerRestartPolicyNever)}, false, 1, false},
		{"a rule that matches", corev1.RestartPolicyNever, corev1.Container{RestartPolicyRules: rule(restart, in, 42)}, false, 42, true},
		{"a rule that does not", corev1.RestartPolicyNever, corev1.Container{RestartPolicyRules: rule(restart, in, 42)}, false, 1, false},
		{"NotIn", corev1.RestartPolicyNever, corev1.Container{RestartPolicyRules: rule(restart, notIn, 42)}, false, 1, true},
		{"a rule for all containers", corev1.RestartPolicyNever,
			corev1.Container{RestartPolicyRules: rule(restartAll, in, 42)}, false, 0, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			test.container.Name = "c"
			pod := &corev1.Pod{Spec: corev1.PodSpec{RestartPolicy: test.pod}}
			if test.init {
				pod.Spec.InitContainers = []corev1.Container{test.container}
			} else {
				pod.Spec.Containers = []corev1.Container{test.container}
			}
			if got := mayRestart(pod, "c", test.code); got != test.want {
				t.Errorf("got %v, want %v", got, test.want)
			}
		})
	}
	debug := &corev1.Pod{Spec: corev1.PodSpec{EphemeralContainers: []corev1.EphemeralContainer{
		{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "debug"}},
	}}}
	if mayRestart(debug, "debug", 1) {
		t.Error("an ephemeral container runs once")
	}
	if got := podContainers(debug); len(got) != 1 || got[0] != "debug" {
		t.Errorf("containers of the pod: %v", got)
	}
}
