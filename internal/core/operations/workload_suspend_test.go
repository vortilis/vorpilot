// Package operations - workload_suspend_test.go: SUSPEND and RESUME of
// Deployments, StatefulSets, ReplicaSets and DaemonSets, the scale up that
// drops a stale record, the CronJob mark, and the annotation keys shared with
// the frontend.
package operations

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/util/retry"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

var (
	deploymentsGVR = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	replicaSetsGVR = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}
	daemonSetsGVR  = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}
)

func appsClient(objects ...runtime.Object) *dynamicfake.FakeDynamicClient {
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		deploymentsGVR: "DeploymentList", replicaSetsGVR: "ReplicaSetList", daemonSetsGVR: "DaemonSetList",
	}, objects...)
}

func appsObject(kind, name string, replicas int64, annotations map[string]any) *unstructured.Unstructured {
	meta := map[string]any{"name": name, "namespace": "default"}
	if annotations != nil {
		meta["annotations"] = annotations
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": kind, "metadata": meta,
		"spec": map[string]any{"replicas": replicas},
	}}
}

func daemonSet(name string, selector map[string]any, annotations map[string]any) *unstructured.Unstructured {
	meta := map[string]any{"name": name, "namespace": "default"}
	if annotations != nil {
		meta["annotations"] = annotations
	}
	spec := map[string]any{}
	if selector != nil {
		spec["nodeSelector"] = selector
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "DaemonSet", "metadata": meta,
		"spec": map[string]any{"template": map[string]any{"spec": spec}},
	}}
}

func target(client *dynamicfake.FakeDynamicClient, gvr schema.GroupVersionResource, wt pbv1.WorkloadType) workloadTarget {
	return workloadTarget{dynamic: client.Resource(gvr).Namespace("default"), clientset: scaleFake("web"),
		namespace: "default", workloadType: wt}
}

func fetch(t *testing.T, client *dynamicfake.FakeDynamicClient, gvr schema.GroupVersionResource, name string) *unstructured.Unstructured {
	obj, err := client.Resource(gvr).Namespace("default").Get(context.Background(), name, metav1.GetOptions{})
	require.NoError(t, err)
	return obj
}

func rbacDenied() error {
	return apierrors.NewForbidden(schema.GroupResource{Group: "apps", Resource: "deployments"}, "web",
		errors.New(`User "dev" cannot patch resource "deployments" in API group "apps" in the namespace "default"`))
}

func TestSuspendReplicas_RecordsTheCountAndScalesToZero(t *testing.T) {
	client := appsClient(appsObject("Deployment", "web", 3, nil))
	outcome, err := target(client, deploymentsGVR, pbv1.WorkloadType_DEPLOYMENT).suspendReplicas(context.Background(), "web", false)

	require.NoError(t, err)
	assert.Equal(t, pbv1.WorkloadStatusUpdate_CHANGE_APPLIED, outcome.change)
	obj := fetch(t, client, deploymentsGVR, "web")
	assert.Equal(t, int64(0), specReplicas(obj))
	assert.Equal(t, "3", obj.GetAnnotations()[AnnotationOriginalReplicas])
}

func TestSuspendReplicas_AtZero(t *testing.T) {
	// Nothing recorded: 0 is recorded, so RESUME brings it back to 0.
	client := appsClient(appsObject("Deployment", "web", 0, nil))
	outcome, err := target(client, deploymentsGVR, pbv1.WorkloadType_DEPLOYMENT).suspendReplicas(context.Background(), "web", false)
	require.NoError(t, err)
	assert.Equal(t, pbv1.WorkloadStatusUpdate_CHANGE_NONE, outcome.change)
	assert.Equal(t, noteZeroRecorded, outcome.note)
	assert.Equal(t, "0", fetch(t, client, deploymentsGVR, "web").GetAnnotations()[AnnotationOriginalReplicas])

	// Already suspended: the earlier record stays.
	client = appsClient(appsObject("Deployment", "web", 0, map[string]any{AnnotationOriginalReplicas: "4"}))
	outcome, err = target(client, deploymentsGVR, pbv1.WorkloadType_DEPLOYMENT).suspendReplicas(context.Background(), "web", false)
	require.NoError(t, err)
	assert.Equal(t, noteAlreadyAtZero, outcome.note)
	assert.Equal(t, "4", fetch(t, client, deploymentsGVR, "web").GetAnnotations()[AnnotationOriginalReplicas])
}

func TestSuspendReplicas_WithoutPermissionToAnnotate(t *testing.T) {
	client := appsClient(appsObject("Deployment", "web", 3, nil))
	client.PrependReactor("patch", "deployments", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, rbacDenied()
	})
	tg := target(client, deploymentsGVR, pbv1.WorkloadType_DEPLOYMENT)

	// Scale subresource: scaled to 0, count not recorded.
	outcome, err := tg.suspendReplicas(context.Background(), "web", false)
	require.NoError(t, err)
	assert.Equal(t, pbv1.WorkloadStatusUpdate_CHANGE_UNRECORDED, outcome.change)
	assert.Equal(t, noteCountNotRecorded, outcome.note)
	updates := 0
	for _, a := range tg.clientset.(interface{ Actions() []k8stesting.Action }).Actions() {
		if a.GetVerb() == "update" && a.GetSubresource() == "scale" {
			updates++
			assert.Equal(t, int32(0), a.(k8stesting.UpdateAction).GetObject().(*autoscalingv1.Scale).Spec.Replicas)
		}
	}
	assert.Equal(t, 1, updates)

	// Required to record (namespace Suspend): the workload fails, its scale untouched.
	strict := target(client, deploymentsGVR, pbv1.WorkloadType_DEPLOYMENT)
	_, err = strict.suspendReplicas(context.Background(), "web", true)
	require.Error(t, err)
	assert.Zero(t, scaleUpdates(strict))
}

// scaleUpdates counts the updates of the scale subresource a target sent.
func scaleUpdates(tg workloadTarget) int {
	n := 0
	for _, a := range tg.clientset.(interface{ Actions() []k8stesting.Action }).Actions() {
		if a.GetVerb() == "update" && a.GetSubresource() == "scale" {
			n++
		}
	}
	return n
}

func TestSuspendReplicas_ReadDeniedGoesThroughTheScaleSubresource(t *testing.T) {
	client := appsClient(appsObject("Deployment", "web", 3, nil))
	client.PrependReactor("get", "deployments", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, rbacDenied()
	})
	tg := target(client, deploymentsGVR, pbv1.WorkloadType_DEPLOYMENT)
	outcome, err := tg.suspendReplicas(context.Background(), "web", false)
	require.NoError(t, err)
	assert.Equal(t, pbv1.WorkloadStatusUpdate_CHANGE_UNRECORDED, outcome.change)
	assert.Equal(t, 1, scaleUpdates(tg))
}

func TestSuspendReplicas_WebhookDenialIsNoFallback(t *testing.T) {
	client := appsClient(appsObject("Deployment", "web", 3, nil))
	client.PrependReactor("patch", "deployments", func(k8stesting.Action) (bool, runtime.Object, error) {
		// A policy's text may say "cannot" too: still no RBAC refusal
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "apps", Resource: "deployments"}, "web",
			errors.New(`admission webhook "policy.example.com" denied the request: Deployments cannot be changed in prod`))
	})
	tg := target(client, deploymentsGVR, pbv1.WorkloadType_DEPLOYMENT)
	_, err := tg.suspendReplicas(context.Background(), "web", false)
	require.Error(t, err)
	assert.Zero(t, scaleUpdates(tg))
}

func TestSuspendReplicas_PatchCarriesTheResourceVersion(t *testing.T) {
	obj := appsObject("Deployment", "web", 3, nil)
	obj.SetResourceVersion("41")
	client := appsClient(obj)
	var body map[string]any
	client.PrependReactor("patch", "deployments", func(a k8stesting.Action) (bool, runtime.Object, error) {
		require.NoError(t, json.Unmarshal(a.(k8stesting.PatchAction).GetPatch(), &body))
		return true, obj, nil
	})
	_, err := target(client, deploymentsGVR, pbv1.WorkloadType_DEPLOYMENT).suspendReplicas(context.Background(), "web", false)
	require.NoError(t, err)
	assert.Equal(t, "41", body["metadata"].(map[string]any)["resourceVersion"], "the write is conditional on the version read")
}

// conflictingWrites answers the first n patches of resource with 409, the way
// a controller's status updates between a read and a write do, and counts
// the reads and patches that reached the client.
func conflictingWrites(client *dynamicfake.FakeDynamicClient, resource string, n int) (gets, patches *int) {
	gets, patches = new(int), new(int)
	client.PrependReactor("get", resource, func(k8stesting.Action) (bool, runtime.Object, error) {
		*gets++
		return false, nil, nil
	})
	client.PrependReactor("patch", resource, func(k8stesting.Action) (bool, runtime.Object, error) {
		*patches++
		if *patches <= n {
			return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: resource}, "web", errors.New("stale"))
		}
		return false, nil, nil
	})
	return gets, patches
}

func TestSuspendReplicas_ConflictOnEveryAttemptFails(t *testing.T) {
	client := appsClient(appsObject("Deployment", "web", 2, nil))
	_, patches := conflictingWrites(client, "deployments", retry.DefaultBackoff.Steps)
	_, err := target(client, deploymentsGVR, pbv1.WorkloadType_DEPLOYMENT).suspendReplicas(context.Background(), "web", false)
	require.Error(t, err)
	assert.True(t, apierrors.IsConflict(err), "the last attempt's conflict is the error")
	assert.Equal(t, retry.DefaultBackoff.Steps, *patches)
	assert.Equal(t, int64(2), specReplicas(fetch(t, client, deploymentsGVR, "web")))
}

// A workload its controller is rolling out meets a newer version on every
// write but the last: each entry point reads again and succeeds.
func TestSuspendAndResume_RetryConflictsOnAFreshRead(t *testing.T) {
	conflicts := retry.DefaultBackoff.Steps - 1
	cases := map[string]struct {
		obj      *unstructured.Unstructured
		gvr      schema.GroupVersionResource
		wt       pbv1.WorkloadType
		run      func(workloadTarget) (workloadOutcome, error)
		resource string
	}{
		"suspend replicas": {appsObject("Deployment", "web", 2, nil), deploymentsGVR, pbv1.WorkloadType_DEPLOYMENT,
			func(tg workloadTarget) (workloadOutcome, error) {
				return tg.suspendReplicas(context.Background(), "web", false)
			}, "deployments"},
		"resume replicas": {appsObject("Deployment", "web", 0, map[string]any{AnnotationOriginalReplicas: "2"}),
			deploymentsGVR, pbv1.WorkloadType_DEPLOYMENT,
			func(tg workloadTarget) (workloadOutcome, error) {
				return tg.resumeReplicas(context.Background(), "web", nil)
			}, "deployments"},
		"suspend daemonset": {daemonSet("web", nil, nil), daemonSetsGVR, pbv1.WorkloadType_DAEMONSET,
			func(tg workloadTarget) (workloadOutcome, error) {
				return tg.suspendDaemonSet(context.Background(), "web")
			},
			"daemonsets"},
		"resume daemonset": {daemonSet("web", map[string]any{AnnotationSuspended: neverMatchValue}, nil),
			daemonSetsGVR, pbv1.WorkloadType_DAEMONSET,
			func(tg workloadTarget) (workloadOutcome, error) {
				return tg.resumeDaemonSet(context.Background(), "web")
			},
			"daemonsets"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			client := appsClient(tc.obj)
			gets, patches := conflictingWrites(client, tc.resource, conflicts)
			outcome, err := tc.run(target(client, tc.gvr, tc.wt))
			require.NoError(t, err)
			assert.Equal(t, pbv1.WorkloadStatusUpdate_CHANGE_APPLIED, outcome.change)
			assert.Equal(t, conflicts+1, *patches)
			assert.Equal(t, conflicts+1, *gets, "every attempt reads the object again")
		})
	}
}

func TestSuspendAndResume_RefuseAManagedReplicaSet(t *testing.T) {
	rs := appsObject("ReplicaSet", "web-abc", 2, nil)
	rs.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: "web", UID: "u", Controller: ptrTo(true)}})
	client := appsClient(rs)
	tg := target(client, replicaSetsGVR, pbv1.WorkloadType_REPLICASET)

	_, err := tg.suspendReplicas(context.Background(), "web-abc", false)
	require.ErrorContains(t, err, "managed by Deployment web; suspend the Deployment")
	_, err = tg.resumeReplicas(context.Background(), "web-abc", nil)
	require.ErrorContains(t, err, "managed by Deployment web; resume the Deployment")
	assert.Equal(t, int64(2), specReplicas(fetch(t, client, replicaSetsGVR, "web-abc")))
}

func TestResumeReplicas(t *testing.T) {
	one, zero := int32(1), int32(0)
	cases := []struct {
		name         string
		replicas     int64
		annotations  map[string]any
		params       *pbv1.ResumeParams
		wantReplicas int64
		wantChange   pbv1.WorkloadStatusUpdate_Change
		wantNote     string
	}{
		{"recorded", 0, map[string]any{AnnotationOriginalReplicas: "3", AnnotationSuspended: "true", AnnotationSuspendedAt: "x"},
			nil, 3, pbv1.WorkloadStatusUpdate_CHANGE_APPLIED, ""},
		{"recorded 0", 0, map[string]any{AnnotationOriginalReplicas: "0"}, &pbv1.ResumeParams{DefaultReplicas: &one},
			0, pbv1.WorkloadStatusUpdate_CHANGE_APPLIED, ""},
		{"recorded but running", 2, map[string]any{AnnotationOriginalReplicas: "5"}, nil,
			2, pbv1.WorkloadStatusUpdate_CHANGE_NONE, noteAlreadyRunning},
		{"nothing recorded, default", 0, nil, &pbv1.ResumeParams{DefaultReplicas: &one},
			1, pbv1.WorkloadStatusUpdate_CHANGE_APPLIED, "nothing recorded; started with 1"},
		{"nothing recorded, no default", 0, nil, &pbv1.ResumeParams{},
			0, pbv1.WorkloadStatusUpdate_CHANGE_NONE, noteNothingRecorded},
		{"nothing recorded, default 0", 0, nil, &pbv1.ResumeParams{DefaultReplicas: &zero},
			0, pbv1.WorkloadStatusUpdate_CHANGE_NONE, noteNothingRecorded},
		{"nothing recorded, running", 4, nil, &pbv1.ResumeParams{DefaultReplicas: &one},
			4, pbv1.WorkloadStatusUpdate_CHANGE_NONE, noteAlreadyRunning},
		{"old HPA left", 0, map[string]any{AnnotationOriginalReplicas: "2", AnnotationHPAManifest: "eA=="}, nil,
			2, pbv1.WorkloadStatusUpdate_CHANGE_APPLIED, noteHPANotRestored},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gvr := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}
			client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
				map[schema.GroupVersionResource]string{gvr: "StatefulSetList"}, appsObject("StatefulSet", "db", tc.replicas, tc.annotations))
			outcome, err := target(client, gvr, pbv1.WorkloadType_STATEFULSET).resumeReplicas(context.Background(), "db", tc.params)

			require.NoError(t, err)
			assert.Equal(t, tc.wantChange, outcome.change)
			assert.Equal(t, tc.wantNote, outcome.note)
			obj := fetch(t, client, gvr, "db")
			assert.Equal(t, tc.wantReplicas, specReplicas(obj))
			annotations := obj.GetAnnotations()
			for _, key := range []string{AnnotationOriginalReplicas, AnnotationSuspended, AnnotationSuspendedAt} {
				assert.NotContains(t, annotations, key)
			}
			if tc.annotations[AnnotationHPAManifest] != nil {
				assert.Contains(t, annotations, AnnotationHPAManifest, "the old HPA is left, not restored")
			}
		})
	}
}

func TestResumeReplicas_InvalidRecordFails(t *testing.T) {
	client := appsClient(appsObject("Deployment", "web", 0, map[string]any{AnnotationOriginalReplicas: "-2"}))
	_, err := target(client, deploymentsGVR, pbv1.WorkloadType_DEPLOYMENT).resumeReplicas(context.Background(), "web", nil)
	require.ErrorContains(t, err, "invalid recorded replicas")
}

func TestDaemonSet_SuspendAndResumeRoundTrip(t *testing.T) {
	client := appsClient(daemonSet("collector", map[string]any{"disk": "ssd"}, nil))
	tg := target(client, daemonSetsGVR, pbv1.WorkloadType_DAEMONSET)

	outcome, err := tg.suspendDaemonSet(context.Background(), "collector")
	require.NoError(t, err)
	assert.Equal(t, pbv1.WorkloadStatusUpdate_CHANGE_APPLIED, outcome.change)
	obj := fetch(t, client, daemonSetsGVR, "collector")
	assert.Equal(t, map[string]string{"disk": "ssd", AnnotationSuspended: neverMatchValue}, podNodeSelector(obj))
	assert.JSONEq(t, `{"disk":"ssd"}`, obj.GetAnnotations()[AnnotationOriginalNodeSelector])

	outcome, err = tg.suspendDaemonSet(context.Background(), "collector")
	require.NoError(t, err)
	assert.Equal(t, noteAlreadySuspended, outcome.note)

	outcome, err = tg.resumeDaemonSet(context.Background(), "collector")
	require.NoError(t, err)
	assert.Equal(t, pbv1.WorkloadStatusUpdate_CHANGE_APPLIED, outcome.change)
	obj = fetch(t, client, daemonSetsGVR, "collector")
	assert.Equal(t, map[string]string{"disk": "ssd"}, podNodeSelector(obj))
	assert.NotContains(t, obj.GetAnnotations(), AnnotationOriginalNodeSelector)

	outcome, err = tg.resumeDaemonSet(context.Background(), "collector")
	require.NoError(t, err)
	assert.Equal(t, noteNotSuspended, outcome.note)
}

func TestDaemonSet_ResumeWithoutRecordDropsTheKey(t *testing.T) {
	client := appsClient(daemonSet("collector", map[string]any{AnnotationSuspended: neverMatchValue}, map[string]any{AnnotationSuspended: "true"}))
	outcome, err := target(client, daemonSetsGVR, pbv1.WorkloadType_DAEMONSET).resumeDaemonSet(context.Background(), "collector")
	require.NoError(t, err)
	assert.Equal(t, noteSelectorNotStored, outcome.note)
	obj := fetch(t, client, daemonSetsGVR, "collector")
	assert.Empty(t, podNodeSelector(obj))
	assert.NotContains(t, obj.GetAnnotations(), AnnotationSuspended)
}

func TestScaleUpClearingRecord(t *testing.T) {
	wh := createTestWorkloadHandler(t)
	client := appsClient(appsObject("Deployment", "web", 0, map[string]any{AnnotationOriginalReplicas: "3"}))
	_, err := wh.scaleUpClearingRecord(context.Background(), client.Resource(deploymentsGVR).Namespace("default"),
		scaleFake("web"), "default", pbv1.WorkloadType_DEPLOYMENT, "web", 2)
	require.NoError(t, err)
	obj := fetch(t, client, deploymentsGVR, "web")
	assert.Equal(t, int64(2), specReplicas(obj))
	assert.NotContains(t, obj.GetAnnotations(), AnnotationOriginalReplicas)

	// Allowed only the scale subresource: scaled through it, as before.
	client.PrependReactor("patch", "deployments", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, rbacDenied()
	})
	cs := scaleFake("web")
	_, err = wh.scaleUpClearingRecord(context.Background(), client.Resource(deploymentsGVR).Namespace("default"),
		cs, "default", pbv1.WorkloadType_DEPLOYMENT, "web", 4)
	require.NoError(t, err)
	assert.Len(t, cs.Actions(), 2, "GET and UPDATE of the scale subresource")
}

func TestScaleUpClearingRecord_PolicyRefusalStillScales(t *testing.T) {
	// An admission policy refuses any change of the old object, not of its scale
	wh := createTestWorkloadHandler(t)
	client := appsClient(appsObject("Deployment", "web", 0, nil))
	client.PrependReactor("patch", "deployments", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "apps", Resource: "deployments"}, "web",
			errors.New(`admission webhook "policy.example.com" denied the request: missing resource limits`))
	})
	cs := scaleFake("web")
	_, err := wh.scaleUpClearingRecord(context.Background(), client.Resource(deploymentsGVR).Namespace("default"),
		cs, "default", pbv1.WorkloadType_DEPLOYMENT, "web", 2)
	require.NoError(t, err)
	assert.Len(t, cs.Actions(), 2, "scaled through the scale subresource")

	// A missing workload is no refusal to work around
	client.PrependReactor("patch", "deployments", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewNotFound(schema.GroupResource{Group: "apps", Resource: "deployments"}, "web")
	})
	_, err = wh.scaleUpClearingRecord(context.Background(), client.Resource(deploymentsGVR).Namespace("default"),
		scaleFake("web"), "default", pbv1.WorkloadType_DEPLOYMENT, "web", 2)
	require.True(t, apierrors.IsNotFound(err))
}

func TestCronJobPatchSuspend_SetsAndDropsTheMark(t *testing.T) {
	ch := NewCronJobHandler(createTestWorkloadHandler(t).handler, createTestWorkloadHandler(t).logger, nil)
	client := batchClient(batchObject("CronJob", "nightly", map[string]any{"schedule": "* * * * *"}))
	gvr := schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "cronjobs"}

	require.NoError(t, ch.patchSuspend(context.Background(), client, "default", "nightly", true))
	obj, err := client.Resource(gvr).Namespace("default").Get(context.Background(), "nightly", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, "true", obj.GetAnnotations()[AnnotationSuspended])
	suspended, _, _ := unstructured.NestedBool(obj.Object, "spec", "suspend")
	assert.True(t, suspended)

	require.NoError(t, ch.patchSuspend(context.Background(), client, "default", "nightly", false))
	obj, err = client.Resource(gvr).Namespace("default").Get(context.Background(), "nightly", metav1.GetOptions{})
	require.NoError(t, err)
	assert.NotContains(t, obj.GetAnnotations(), AnnotationSuspended)
	suspended, _, _ = unstructured.NestedBool(obj.Object, "spec", "suspend")
	assert.False(t, suspended)
}

// TestSuspendKeys_MatchTheFrontend: the keys the frontend reads (namespace
// Resume collects by them) are these strings.
func TestSuspendKeys_MatchTheFrontend(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "frontend", "src", "constants", "annotations.ts"))
	require.NoError(t, err)
	source := string(data)
	assert.Contains(t, source, "export const ANN_DOMAIN = 'vortilis.com'")
	for _, key := range []string{AnnotationOriginalReplicas, AnnotationOriginalNodeSelector, AnnotationSuspended, AnnotationSuspendedAt} {
		assert.Contains(t, source, "${ANN_DOMAIN}/"+key[len("vortilis.com/"):]+"`", key)
	}
	assert.Contains(t, source, "export const NEVER_MATCH_VALUE = '"+neverMatchValue+"'")
}

func ptrTo[T any](v T) *T { return &v }
