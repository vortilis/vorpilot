// debug_container_test.go covers AddDebugContainer over a fake client: what each
// profile asks for and which user it runs as, the order Automatic tries them
// in, the patch it sends, the pods it refuses and the wording of the API
// server's answers that would mislead. The fake client checks neither the UID
// nor the subresource: that the API server does is an integration test's.
package operations

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

const (
	automatic    = scoutv1.DebugProfile_DEBUG_PROFILE_AUTOMATIC
	general      = scoutv1.DebugProfile_DEBUG_PROFILE_GENERAL
	baseline     = scoutv1.DebugProfile_DEBUG_PROFILE_BASELINE
	restricted   = scoutv1.DebugProfile_DEBUG_PROFILE_RESTRICTED
	networkAdmin = scoutv1.DebugProfile_DEBUG_PROFILE_NETWORK_ADMIN
)

func debugPod(change ...func(*corev1.Pod)) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "shop", UID: "uid-1"},
		Spec: corev1.PodSpec{
			NodeName:       "node-1",
			Containers:     []corev1.Container{{Name: "app"}, {Name: "proxy"}},
			InitContainers: []corev1.Container{{Name: "setup"}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	for _, c := range change {
		c(pod)
	}
	return pod
}

func debugRequest(profile scoutv1.DebugProfile, target string) *scoutv1.AddDebugContainerRequest {
	return &scoutv1.AddDebugContainerRequest{
		ClusterId: "c", Namespace: "shop", PodName: "web", Image: "busybox:1.37",
		TargetContainer: target, Profile: profile, LifetimeSeconds: 3600,
	}
}

// sentPatch is one patch the API server got.
type sentPatch struct {
	action    k8stesting.PatchAction
	uid       types.UID
	container corev1.EphemeralContainer
}

// addTo runs AddDebugContainer against pod; answers are the API server's
// refusals in order, the patches after them are accepted.
func addTo(t *testing.T, pod *corev1.Pod, req *scoutv1.AddDebugContainerRequest, answers ...error) (*scoutv1.AddDebugContainerResponse, []sentPatch, error) {
	t.Helper()
	clientset := fake.NewSimpleClientset(pod)
	var sent []sentPatch
	clientset.PrependReactor("patch", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		patch, ok := action.(k8stesting.PatchAction)
		require.True(t, ok)
		var body struct {
			Metadata struct {
				UID types.UID `json:"uid"`
			} `json:"metadata"`
			Spec struct {
				EphemeralContainers []corev1.EphemeralContainer `json:"ephemeralContainers"`
			} `json:"spec"`
		}
		require.NoError(t, json.Unmarshal(patch.GetPatch(), &body))
		require.Len(t, body.Spec.EphemeralContainers, 1, "the patch carries the new container alone")
		sent = append(sent, sentPatch{action: patch, uid: body.Metadata.UID, container: body.Spec.EphemeralContainers[0]})
		if len(sent) <= len(answers) {
			return true, nil, answers[len(sent)-1]
		}
		return true, pod, nil
	})
	resp, err := createTestHandler().addDebugContainer(context.Background(), clientset, req)
	return resp, sent, err
}

// A caller that went away between two steps gets no weaker container behind
// its back.
func TestAddDebugContainer_AutomaticStopsWhenTheCallEnds(t *testing.T) {
	_, sent, err := addTo(t, debugPod(), debugRequest(automatic, "app"), forbidden(`violates PodSecurity "baseline:latest"`), context.Canceled)
	require.ErrorIs(t, err, context.Canceled)
	assert.Len(t, sent, 2)
}

func forbidden(text string) error {
	return apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "web", errors.New(text))
}

func ptr[T any](v T) *T { return &v }

func TestAddDebugContainer_SendsOneContainerToThePodItRead(t *testing.T) {
	resp, sent, err := addTo(t, debugPod(), debugRequest(general, "app"))
	require.NoError(t, err)
	require.Len(t, sent, 1)

	got := sent[0]
	assert.Equal(t, "ephemeralcontainers", got.action.GetSubresource())
	assert.Equal(t, types.StrategicMergePatchType, got.action.GetPatchType())
	assert.Equal(t, types.UID("uid-1"), got.uid, "a pod recreated under the name must refuse it")
	assert.Equal(t, "app", got.container.TargetContainerName)
	assert.Equal(t, "busybox:1.37", got.container.Image)
	assert.Equal(t, []string{"/bin/sh", "-c", "trap 'exit 0' TERM INT; sleep 3600 & wait $!"}, got.container.Command)

	assert.True(t, strings.HasPrefix(got.container.Name, "debugger-"), got.container.Name)
	assert.Equal(t, got.container.Name, resp.ContainerName)
	assert.Equal(t, "uid-1", resp.PodUid)
	assert.Equal(t, general, resp.AppliedProfile)
}

func TestAddDebugContainer_AutomaticStepsDownOnPodSecurityOnly(t *testing.T) {
	podSecurity := forbidden(`violates PodSecurity "baseline:latest": non-default capabilities`)
	for _, tt := range []struct {
		name      string
		requested scoutv1.DebugProfile
		answers   []error
		want      []scoutv1.DebugProfile
		wantErr   string
	}{
		{name: "nothing refuses General", requested: automatic, want: []scoutv1.DebugProfile{general}},
		{name: "baseline namespace", requested: automatic, answers: []error{podSecurity}, want: []scoutv1.DebugProfile{general, baseline}},
		{name: "restricted namespace", requested: automatic, answers: []error{podSecurity, podSecurity},
			want: []scoutv1.DebugProfile{general, baseline, restricted}},
		{name: "the pod itself violates the level", requested: automatic, answers: []error{podSecurity, podSecurity, podSecurity},
			want: []scoutv1.DebugProfile{general, baseline, restricted}, wantErr: "violates PodSecurity"},
		{name: "no permission", requested: automatic, answers: []error{forbidden(`User "ann" cannot patch resource "pods/ephemeralcontainers"`)},
			want: []scoutv1.DebugProfile{general}, wantErr: "pods/ephemeralcontainers"},
		{name: "a webhook refuses", requested: automatic, answers: []error{forbidden("admission webhook denied the request")},
			want: []scoutv1.DebugProfile{general}, wantErr: "admission webhook"},
		{name: "a chosen profile is never replaced", requested: general, answers: []error{podSecurity},
			want: []scoutv1.DebugProfile{general}, wantErr: "violates PodSecurity"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resp, sent, err := addTo(t, debugPod(), debugRequest(tt.requested, "app"), tt.answers...)
			require.Len(t, sent, len(tt.want))
			for i, profile := range tt.want {
				assert.Equal(t, debugSecurityContext(debugPod(), profile, "app"), sent[i].container.SecurityContext, profile.String())
				assert.Equal(t, sent[0].container.Name, sent[i].container.Name, "one name for all steps")
			}
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.True(t, apierrors.IsForbidden(err), "the API server's status survives for the caller to classify")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want[len(tt.want)-1], resp.AppliedProfile)
		})
	}
}

// All but Restricted name root: in a pod that runs as another user the
// container would inherit it, and its capabilities would have no effect.
func TestDebugSecurityContext_Profiles(t *testing.T) {
	pod := debugPod(func(p *corev1.Pod) {
		p.Spec.SecurityContext = &corev1.PodSecurityContext{RunAsUser: ptr(int64(1000)), RunAsNonRoot: ptr(true)}
	})
	for profile, wantCaps := range map[scoutv1.DebugProfile][]corev1.Capability{
		general:      {"SYS_PTRACE"},
		networkAdmin: {"NET_ADMIN", "NET_RAW"},
		baseline:     nil,
	} {
		sc := debugSecurityContext(pod, profile, "app")
		assert.Equal(t, int64(0), *sc.RunAsUser, profile.String())
		assert.False(t, *sc.RunAsNonRoot, profile.String())
		if wantCaps == nil {
			assert.Nil(t, sc.Capabilities, profile.String())
			continue
		}
		assert.Equal(t, wantCaps, sc.Capabilities.Add, profile.String())
	}

	sc := debugSecurityContext(pod, restricted, "app")
	assert.Equal(t, int64(1000), *sc.RunAsUser)
	assert.True(t, *sc.RunAsNonRoot)
	assert.False(t, *sc.AllowPrivilegeEscalation)
	assert.Equal(t, []corev1.Capability{"ALL"}, sc.Capabilities.Drop)
	assert.Equal(t, corev1.SeccompProfileTypeRuntimeDefault, sc.SeccompProfile.Type)
}

func TestDebugNonRootUser_TakesTheTargetsUserFirst(t *testing.T) {
	own := func(container int, user, group *int64) func(*corev1.Pod) {
		return func(p *corev1.Pod) {
			p.Spec.Containers[container].SecurityContext = &corev1.SecurityContext{RunAsUser: user, RunAsGroup: group}
		}
	}
	podLevel := func(user, group *int64) func(*corev1.Pod) {
		return func(p *corev1.Pod) {
			p.Spec.SecurityContext = &corev1.PodSecurityContext{RunAsUser: user, RunAsGroup: group}
		}
	}
	running := func(uid, gid int64) func(*corev1.Pod) {
		return func(p *corev1.Pod) {
			p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "app",
				User: &corev1.ContainerUser{Linux: &corev1.LinuxContainerUser{UID: uid, GID: gid}}}}
		}
	}
	for _, tt := range []struct {
		name      string
		change    []func(*corev1.Pod)
		target    string
		wantUser  int64
		wantGroup *int64
	}{
		{name: "the target's own", change: []func(*corev1.Pod){own(0, ptr(int64(2000)), ptr(int64(2001))), podLevel(ptr(int64(1000)), ptr(int64(1001)))},
			target: "app", wantUser: 2000, wantGroup: ptr(int64(2001))},
		{name: "the target's user, the pod's group", change: []func(*corev1.Pod){own(0, ptr(int64(2000)), nil), podLevel(ptr(int64(1000)), ptr(int64(1001)))},
			target: "app", wantUser: 2000, wantGroup: ptr(int64(1001))},
		{name: "the target's user, the running group", change: []func(*corev1.Pod){own(0, ptr(int64(2000)), nil), running(2000, 2002)},
			target: "app", wantUser: 2000, wantGroup: ptr(int64(2002))},
		{name: "a user set by the image", change: []func(*corev1.Pod){running(101, 102)}, target: "app", wantUser: 101, wantGroup: ptr(int64(102))},
		{name: "the pod's", change: []func(*corev1.Pod){podLevel(ptr(int64(1000)), nil)}, target: "app", wantUser: 1000},
		{name: "no target: the pod's", change: []func(*corev1.Pod){own(0, ptr(int64(0)), nil), podLevel(ptr(int64(1000)), ptr(int64(1001)))},
			wantUser: 1000, wantGroup: ptr(int64(1001))},
		{name: "another container's", change: []func(*corev1.Pod){own(1, ptr(int64(1337)), nil)}, target: "app", wantUser: 1337},
		{name: "a target running as root", change: []func(*corev1.Pod){own(0, ptr(int64(0)), nil), running(0, 0)}, target: "app", wantUser: debugFallbackUser},
		{name: "nothing known", target: "app", wantUser: debugFallbackUser},
	} {
		t.Run(tt.name, func(t *testing.T) {
			user, group := debugNonRootUser(debugPod(tt.change...), tt.target)
			assert.Equal(t, tt.wantUser, user)
			assert.Equal(t, tt.wantGroup, group)
		})
	}
}

func TestAddDebugContainer_RefusesAPodItCouldNotStartIn(t *testing.T) {
	now := metav1.Now()
	for _, tt := range []struct {
		name   string
		change func(*corev1.Pod)
		target string
		want   string
	}{
		{name: "deleted", change: func(p *corev1.Pod) { p.DeletionTimestamp, p.Finalizers = &now, []string{"x/y"} }, want: "being deleted"},
		{name: "succeeded", change: func(p *corev1.Pod) { p.Status.Phase = corev1.PodSucceeded }, want: "finished"},
		{name: "failed", change: func(p *corev1.Pod) { p.Status.Phase = corev1.PodFailed }, want: "finished"},
		{name: "not scheduled", change: func(p *corev1.Pod) { p.Spec.NodeName = "" }, want: "not on a node"},
		{name: "static", change: func(p *corev1.Pod) { p.Annotations = map[string]string{corev1.MirrorPodAnnotationKey: "h"} }, want: "static pods"},
		{name: "Windows by its OS", change: func(p *corev1.Pod) { p.Spec.OS = &corev1.PodOS{Name: corev1.Windows} }, want: "Linux pods only"},
		{name: "Windows by its selector", change: func(p *corev1.Pod) { p.Spec.NodeSelector = map[string]string{corev1.LabelOSStable: "windows"} }, want: "Linux pods only"},
		{name: "unknown target", change: func(*corev1.Pod) {}, target: "gone", want: `no container "gone"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, sent, err := addTo(t, debugPod(tt.change), debugRequest(automatic, tt.target))
			var refused *DebugRefusedError
			require.ErrorAs(t, err, &refused)
			assert.Contains(t, refused.Reason, tt.want)
			assert.Empty(t, sent, "nothing was written")
		})
	}

	_, _, err := addTo(t, debugPod(func(p *corev1.Pod) { p.Status.Phase = corev1.PodPending }), debugRequest(automatic, "setup"))
	assert.NoError(t, err, "a pod stuck in its init containers takes one")
}

func TestDebugPatchError_WordsWhatWouldMislead(t *testing.T) {
	pods := schema.GroupResource{Resource: "pods"}
	noDetails := &apierrors.StatusError{ErrStatus: metav1.Status{Reason: metav1.StatusReasonNotFound, Code: 404}}
	otherUID := &apierrors.StatusError{ErrStatus: metav1.Status{Reason: metav1.StatusReasonInvalid, Code: 422, Details: &metav1.StatusDetails{
		Name: "web", Causes: []metav1.StatusCause{{Field: "metadata.uid", Message: "field is immutable"}}}}}
	badImage := &apierrors.StatusError{ErrStatus: metav1.Status{Reason: metav1.StatusReasonInvalid, Code: 422, Details: &metav1.StatusDetails{
		Name: "web", Causes: []metav1.StatusCause{{Field: "spec.ephemeralContainers[0].image"}}}}}

	for name, tt := range map[string]struct {
		err  error
		want string // empty: kept for the caller to classify
	}{
		"no subresource, no details": {err: noDetails, want: "does not support debug containers"},
		"no subresource":             {err: apierrors.NewNotFound(pods, ""), want: "does not support debug containers"},
		"the pod is gone":            {err: apierrors.NewNotFound(pods, "web")},
		"replaced":                   {err: otherUID, want: "replaced by a new one"},
		"invalid image":              {err: badImage},
	} {
		got := debugPatchError(tt.err)
		var refused *DebugRefusedError
		if tt.want == "" {
			assert.False(t, errors.As(got, &refused), name)
			assert.ErrorIs(t, got, tt.err, name)
			continue
		}
		require.ErrorAs(t, got, &refused, name)
		assert.Contains(t, refused.Reason, tt.want, name)
	}
}
