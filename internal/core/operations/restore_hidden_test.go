// restore_hidden_test.go — a full replacement by an edited export mode manifest
// (UPDATE with from_export) keeps what export mode hides and changes nothing
// else; without the flag the manifest is written as it is. Also: an object that
// cannot be read is not replaced, and what of a manifest read in full an apply
// leaves out.
package operations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

const lastApplied = "kubectl.kubernetes.io/last-applied-configuration"

func livePod() *unstructured.Unstructured {
	pod := createTestPod("p", "default", nil)
	pod.SetResourceVersion("7")
	pod.SetAnnotations(map[string]string{lastApplied: "{}", "team": "a"})
	pod.Object["status"] = map[string]any{"phase": "Running"}
	return pod
}

func TestUpdateFromExport_KeepsWhatExportHides(t *testing.T) {
	handler := createTestHandler()
	update := func(edited *unstructured.Unstructured, fromExport bool) *unstructured.Unstructured {
		client := newFakeDynamicClient(livePod())
		_, err := handler.applyResource(context.Background(), "test-cluster", client, edited, "scout", false, false, scoutv1.ApplyMode_UPDATE, fromExport)
		require.NoError(t, err)
		got, err := client.Resource(podGVR).Namespace("default").Get(context.Background(), "p", metav1.GetOptions{})
		require.NoError(t, err)
		return got
	}
	exported := func() *unstructured.Unstructured {
		pod := livePod()
		handler.cleanupMetadataForExport(pod)
		pod.SetResourceVersion("7")
		return pod
	}

	edited := exported()
	edited.SetAnnotations(map[string]string{"team": "b"})
	got := update(edited, true)
	assert.Equal(t, map[string]string{lastApplied: "{}", "team": "b"}, got.GetAnnotations())
	assert.Equal(t, map[string]any{"phase": "Running"}, got.Object["status"])

	edited = exported()
	edited.SetAnnotations(nil)
	assert.Equal(t, map[string]string{lastApplied: "{}"}, update(edited, true).GetAnnotations(), "a removed annotation stays removed")

	edited = exported()
	edited.SetAnnotations(map[string]string{lastApplied: "mine"})
	edited.Object["status"] = map[string]any{"phase": "Failed"}
	got = update(edited, true)
	assert.Equal(t, "mine", got.GetAnnotations()[lastApplied])
	assert.Equal(t, map[string]any{"phase": "Failed"}, got.Object["status"])

	got = update(exported(), false)
	assert.Equal(t, map[string]string{"team": "a"}, got.GetAnnotations(), "the full view deletes what the person deleted")
	assert.NotContains(t, got.Object, "status")
}

// Annotations the API server will refuse reach it as they are.
func TestRestoreHidden_LeavesBadAnnotationsToTheServer(t *testing.T) {
	for _, bad := range []any{"text", map[string]any{"count": int64(5)}} {
		edited := &unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"annotations": bad}}}
		restoreHidden(edited, livePod())
		annotations := edited.Object["metadata"].(map[string]any)["annotations"]
		if m, ok := annotations.(map[string]any); ok {
			assert.Equal(t, int64(5), m["count"])
		} else {
			assert.Equal(t, bad, annotations)
		}
	}
	restoreHidden(&unstructured.Unstructured{Object: map[string]any{}}, livePod())
}

// The flag of the request reaches the write, over a fake API server.
func TestApplyManifest_FromExport(t *testing.T) {
	var written map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/namespaces/default/configmaps/cm" {
			writeNotFound(w, r.URL.Path)
			return
		}
		object := map[string]any{
			"apiVersion": "v1", "kind": "ConfigMap",
			"metadata": map[string]any{
				"name": "cm", "namespace": "default", "resourceVersion": "7",
				"annotations": map[string]any{lastApplied: "{}"},
			},
		}
		if r.Method == http.MethodPut {
			written = map[string]any{}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&written))
			object = written
		}
		writeJSON(w, http.StatusOK, object)
	}))
	t.Cleanup(api.Close)
	h := newWarningsHandler(t, api.URL, false)
	for _, fromExport := range []bool{true, false} {
		_, err := h.ApplyManifest(context.Background(), &scoutv1.ApplyManifestRequest{
			ClusterId: "test-cluster", Manifest: configMapManifest("cm"), Mode: scoutv1.ApplyMode_UPDATE, FromExport: fromExport,
		})
		require.NoError(t, err)
		annotations, _ := written["metadata"].(map[string]any)["annotations"].(map[string]any)
		assert.Equal(t, fromExport, annotations[lastApplied] != nil)
	}
}

// A server-side apply of a manifest read in full: its resourceVersion locks an
// existing object unless forced, and is dropped for a new one; its uid never goes.
func TestServerSideApply_OfAManifestReadInFull(t *testing.T) {
	handler := createTestHandler()
	for name, tc := range map[string]struct {
		exists, force bool
		version       string
	}{
		"existing": {exists: true, version: "3"},
		"forced":   {exists: true, force: true},
		"new":      {},
	} {
		client := newFakeDynamicClient()
		if tc.exists {
			client = newFakeDynamicClient(livePod())
		}
		var sent unstructured.Unstructured
		client.PrependReactor("patch", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
			require.NoError(t, json.Unmarshal(action.(k8stesting.PatchAction).GetPatch(), &sent.Object))
			return true, livePod(), nil
		})
		_, err := handler.applyResource(context.Background(), "test-cluster", client, updateTestPod("p", "default", "3"),
			"scout", false, tc.force, scoutv1.ApplyMode_SERVER_SIDE_APPLY, false)
		require.NoError(t, err, name)
		assert.Equal(t, tc.version, sent.GetResourceVersion(), name)
		assert.Empty(t, sent.GetUID(), name)
		assert.Empty(t, sent.GetManagedFields(), name)
	}
}

func TestUpdate_WritesNothingItCouldNotRead(t *testing.T) {
	handler := createTestHandler()
	client := newFakeDynamicClient(livePod())
	client.PrependReactor("get", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewServiceUnavailable("etcd is down")
	})
	client.PrependReactor("update", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		t.Error("the object was replaced without what the manifest lacks")
		return false, nil, nil
	})
	for _, fromExport := range []bool{true, false} {
		_, err := handler.applyResource(context.Background(), "test-cluster", client, livePod(), "scout", false, false, scoutv1.ApplyMode_UPDATE, fromExport)
		assert.True(t, apierrors.IsServiceUnavailable(err), "%v", err)

		// A PUT would make a deleted object of some kinds anew.
		gone := newFakeDynamicClient()
		gone.PrependReactor("update", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
			t.Error("a deleted object was written")
			return false, nil, nil
		})
		_, err = handler.applyResource(context.Background(), "test-cluster", gone, livePod(), "scout", false, false, scoutv1.ApplyMode_UPDATE, fromExport)
		assert.True(t, apierrors.IsNotFound(err), "%v", err)
	}
}
