// Package operations — AddDebugContainer: an ephemeral debug container in a
// running pod.
//
// The container's own process only waits: `sh` holding a `sleep` of the chosen
// lifetime. Terminals are ordinary exec sessions in it, so a dropped connection
// or a second terminal finds the same container, and a forgotten one ends by
// itself — Kubernetes cannot remove an ephemeral container from its pod.
//
// The write is a strategic merge patch of the ephemeralcontainers subresource
// carrying the new container alone: the list merges by name, so two people
// adding one at the same moment both succeed. The patch names the UID of the pod
// that was read, so a pod recreated under the same name in between is refused
// instead of getting a container meant for its predecessor.
//
// Profiles follow `kubectl debug` with one difference: every profile but
// Restricted sets root explicitly. In a pod that runs as another user the
// container would inherit that user, and capabilities added to a non-root
// process have no effect.
package operations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	utilrand "k8s.io/apimachinery/pkg/util/rand"
	"k8s.io/client-go/kubernetes"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

const (
	// MinDebugLifetime and MaxDebugLifetime bound how long a debug container
	// runs before it ends by itself.
	MinDebugLifetime = time.Minute
	MaxDebugLifetime = 8 * time.Hour

	debugNamePrefix    = "debugger-"
	debugNameSuffixLen = 5

	// debugFallbackUser is "nobody": the user of a Restricted container when
	// the pod names no non-root user to take over.
	debugFallbackUser int64 = 65534

	// podSecurityRefusal is how the API server's Pod Security admission words a
	// refusal. It is a plain 403, like a missing permission: only the text tells
	// them apart.
	podSecurityRefusal = "violates PodSecurity"
)

// DebugRefusedError says why this pod or cluster cannot take a debug container
// at all, in words for the person who asked for one.
type DebugRefusedError struct{ Reason string }

func (e *DebugRefusedError) Error() string { return e.Reason }

// AddDebugContainer adds an ephemeral debug container to a running pod, as the
// caller in ctx. It returns once the API server accepted the container; its
// start is the kubelet's. The request must be validated (image, lifetime,
// profile). A pod that cannot take one is a *DebugRefusedError.
func (h *OperationHandler) AddDebugContainer(
	ctx context.Context,
	req *scoutv1.AddDebugContainerRequest,
) (*scoutv1.AddDebugContainerResponse, error) {
	clientset, cleanup, err := h.GetTypedClient(ctx, req.ClusterId)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	return h.addDebugContainer(ctx, clientset, req)
}

// addDebugContainer is AddDebugContainer over a given client.
func (h *OperationHandler) addDebugContainer(
	ctx context.Context,
	clientset kubernetes.Interface,
	req *scoutv1.AddDebugContainerRequest,
) (*scoutv1.AddDebugContainerResponse, error) {
	pods := clientset.CoreV1().Pods(req.Namespace)
	pod, err := pods.Get(ctx, req.PodName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to read the pod: %w", err)
	}
	if err := checkDebuggable(pod, req.TargetContainer); err != nil {
		return nil, err
	}

	name := debugContainerName(pod)
	for _, profile := range debugProfileSteps(req.Profile) {
		patch, marshalErr := debugContainerPatch(pod, debugContainer(pod, name, profile, req))
		if marshalErr != nil {
			return nil, marshalErr
		}
		_, err = pods.Patch(ctx, pod.Name, types.StrategicMergePatchType, patch,
			metav1.PatchOptions{FieldManager: ActionFieldManager}, "ephemeralcontainers")
		if err == nil {
			return &scoutv1.AddDebugContainerResponse{
				ContainerName:  name,
				PodUid:         string(pod.UID),
				AppliedProfile: profile,
			}, nil
		}
		// Only Pod Security judges the profile; a refusal leaves nothing in
		// the pod, so the next step starts clean.
		if !podSecurityRefused(err) {
			break
		}
		h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": req.ClusterId, "namespace": req.Namespace, "pod": req.PodName,
			"profile": profile.String(), "error": err.Error(),
		}).Info("Pod Security refused a debug container profile")
	}
	return nil, debugPatchError(err)
}

// debugProfileSteps are the profiles to try in order. A profile the user chose
// is tried alone: a weaker container would not do what it was chosen for.
func debugProfileSteps(requested scoutv1.DebugProfile) []scoutv1.DebugProfile {
	if requested != scoutv1.DebugProfile_DEBUG_PROFILE_AUTOMATIC {
		return []scoutv1.DebugProfile{requested}
	}
	return []scoutv1.DebugProfile{
		scoutv1.DebugProfile_DEBUG_PROFILE_GENERAL,
		scoutv1.DebugProfile_DEBUG_PROFILE_BASELINE,
		scoutv1.DebugProfile_DEBUG_PROFILE_RESTRICTED,
	}
}

func podSecurityRefused(err error) bool {
	return apierrors.IsForbidden(err) && strings.Contains(err.Error(), podSecurityRefusal)
}

// checkDebuggable refuses a pod whose debug container would never start, or
// that the API server would refuse with a text about the API: the entry of a
// container that never starts stays in the pod for good.
func checkDebuggable(pod *corev1.Pod, target string) error {
	_, static := pod.Annotations[corev1.MirrorPodAnnotationKey]
	switch {
	case pod.DeletionTimestamp != nil:
		return &DebugRefusedError{Reason: "The pod is being deleted."}
	case pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed:
		return &DebugRefusedError{Reason: "The pod has finished: nothing starts in it anymore."}
	case pod.Spec.NodeName == "":
		return &DebugRefusedError{Reason: "The pod is not on a node yet."}
	case static:
		return &DebugRefusedError{Reason: "Kubernetes does not allow debug containers in static pods."}
	case windowsPod(pod):
		return &DebugRefusedError{Reason: "Debug containers are available in Linux pods only."}
	case target != "" && findContainer(pod, target) == nil:
		return &DebugRefusedError{Reason: fmt.Sprintf("The pod has no container %q.", target)}
	}
	return nil
}

func windowsPod(pod *corev1.Pod) bool {
	if pod.Spec.OS != nil {
		return pod.Spec.OS.Name == corev1.Windows
	}
	return pod.Spec.NodeSelector[corev1.LabelOSStable] == string(corev1.Windows)
}

// findContainer looks a target up among the regular and init containers, the
// ones Kubernetes accepts as targets; nil when there is none.
func findContainer(pod *corev1.Pod, name string) *corev1.Container {
	for _, list := range [][]corev1.Container{pod.Spec.Containers, pod.Spec.InitContainers} {
		for i := range list {
			if list[i].Name == name {
				return &list[i]
			}
		}
	}
	return nil
}

// debugContainerName returns a name no container of the pod has.
func debugContainerName(pod *corev1.Pod) string {
	for {
		name := debugNamePrefix + utilrand.String(debugNameSuffixLen)
		if findContainer(pod, name) == nil && !hasEphemeralContainer(pod, name) {
			return name
		}
	}
}

func hasEphemeralContainer(pod *corev1.Pod, name string) bool {
	for i := range pod.Spec.EphemeralContainers {
		if pod.Spec.EphemeralContainers[i].Name == name {
			return true
		}
	}
	return false
}

// debugContainer builds the container to add.
func debugContainer(
	pod *corev1.Pod, name string, profile scoutv1.DebugProfile, req *scoutv1.AddDebugContainerRequest,
) corev1.EphemeralContainer {
	return corev1.EphemeralContainer{
		EphemeralContainerCommon: corev1.EphemeralContainerCommon{
			Name:            name,
			Image:           req.Image,
			Command:         debugWaitCommand(req.LifetimeSeconds),
			SecurityContext: debugSecurityContext(pod, profile, req.TargetContainer),
		},
		TargetContainerName: req.TargetContainer,
	}
}

// debugWaitCommand waits for the lifetime to end. /bin/sh by its path, as the
// terminals run it: an image without it fails to start with a clear reason
// instead of running with no way in. The trap is for a container with a process
// namespace of its own: there the shell is PID 1, which ignores a signal it
// does not handle, and deleting the pod would wait out its whole grace period.
// The sleep runs in the background because a shell handles a signal only
// between commands or in `wait`.
func debugWaitCommand(seconds int32) []string {
	return []string{"/bin/sh", "-c", fmt.Sprintf("trap 'exit 0' TERM INT; sleep %d & wait $!", seconds)}
}

// debugSecurityContext is the profile's user and permissions.
func debugSecurityContext(pod *corev1.Pod, profile scoutv1.DebugProfile, target string) *corev1.SecurityContext {
	if profile == scoutv1.DebugProfile_DEBUG_PROFILE_RESTRICTED {
		yes, no := true, false
		user, group := debugNonRootUser(pod, target)
		return &corev1.SecurityContext{
			RunAsNonRoot:             &yes,
			RunAsUser:                &user,
			RunAsGroup:               group,
			AllowPrivilegeEscalation: &no,
			Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			SeccompProfile:           &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		}
	}

	root, nonRoot := int64(0), false
	sc := &corev1.SecurityContext{RunAsUser: &root, RunAsNonRoot: &nonRoot}
	switch profile {
	case scoutv1.DebugProfile_DEBUG_PROFILE_GENERAL:
		sc.Capabilities = &corev1.Capabilities{Add: []corev1.Capability{"SYS_PTRACE"}}
	case scoutv1.DebugProfile_DEBUG_PROFILE_NETWORK_ADMIN:
		sc.Capabilities = &corev1.Capabilities{Add: []corev1.Capability{"NET_ADMIN", "NET_RAW"}}
	}
	return sc
}

// debugNonRootUser picks the user of a Restricted container: the target's when
// it can be told, because without SYS_PTRACE the kernel opens a process's files
// (/proc/<pid>/root) only to the same user and group. A user of any other
// container comes before "nobody": where a platform assigns each namespace its
// own range of users, it is one from that range. A nil group is the runtime's
// default.
func debugNonRootUser(pod *corev1.Pod, target string) (user int64, group *int64) {
	var podUser, podGroup *int64
	if sc := pod.Spec.SecurityContext; sc != nil {
		podUser, podGroup = sc.RunAsUser, sc.RunAsGroup
	}
	groupOr := func(own *int64) *int64 {
		if own != nil {
			return own
		}
		return podGroup
	}

	running := runningUser(pod, target)
	if c := findContainer(pod, target); c != nil && c.SecurityContext != nil && nonRootUser(c.SecurityContext.RunAsUser) {
		user, group = *c.SecurityContext.RunAsUser, groupOr(c.SecurityContext.RunAsGroup)
		if group == nil && running != nil && running.UID == user {
			group = &running.GID
		}
		return user, group
	}
	if running != nil && running.UID != 0 {
		return running.UID, &running.GID
	}
	if nonRootUser(podUser) {
		return *podUser, podGroup
	}
	for i := range pod.Spec.Containers {
		if sc := pod.Spec.Containers[i].SecurityContext; sc != nil && nonRootUser(sc.RunAsUser) {
			return *sc.RunAsUser, groupOr(sc.RunAsGroup)
		}
	}
	return debugFallbackUser, nil
}

func nonRootUser(user *int64) bool { return user != nil && *user != 0 }

// runningUser is the user the target's process started as, which tells a user
// set by the image too; nil where the cluster does not report it.
func runningUser(pod *corev1.Pod, target string) *corev1.LinuxContainerUser {
	for _, list := range [][]corev1.ContainerStatus{pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses} {
		for i := range list {
			if list[i].Name == target && list[i].User != nil {
				return list[i].User.Linux
			}
		}
	}
	return nil
}

// debugContainerPatch is the patch that adds the container to this very pod.
func debugContainerPatch(pod *corev1.Pod, container corev1.EphemeralContainer) ([]byte, error) {
	patch, err := json.Marshal(map[string]any{
		"metadata": map[string]any{"uid": pod.UID},
		"spec":     map[string]any{"ephemeralContainers": []corev1.EphemeralContainer{container}},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to build the debug container patch: %w", err)
	}
	return patch, nil
}

// debugPatchError words the two refusals whose own text would mislead: a
// cluster without the subresource answers 404 as if the pod were gone (its
// details name no object), and a replaced pod answers that a field is
// immutable. Any other error is kept for the caller to classify.
func debugPatchError(err error) error {
	var apiErr apierrors.APIStatus
	if errors.As(err, &apiErr) {
		details := apiErr.Status().Details
		if apierrors.IsNotFound(err) && (details == nil || details.Name == "") {
			return &DebugRefusedError{Reason: "This cluster does not support debug containers (ephemeral containers need Kubernetes 1.25 or newer)."}
		}
		if apierrors.IsInvalid(err) && details != nil {
			for _, cause := range details.Causes {
				if cause.Field == "metadata.uid" {
					return &DebugRefusedError{Reason: "The pod was replaced by a new one with the same name. Try again in the new pod."}
				}
			}
		}
	}
	return fmt.Errorf("failed to add the debug container: %w", err)
}
