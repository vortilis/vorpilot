// deploy_test.go — the requests of a deploy with remove_missing, over a scripted
// API server: what is asked, in which order, and when nothing is written. What
// the API server itself merges is given; the rule is tested in core/ownership.
package operations

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/structured-merge-diff/v6/fieldpath"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/ownership"
)

// deployAPI answers for one ConfigMap, default/cm.
type deployAPI struct {
	t     *testing.T
	live  map[string]any // nil: not there
	calls []string       // "GET", "apply dry", "replace dry", "replace", …

	getStatus   int            // of every GET instead of the object
	merged      map[string]any // the answer of an apply; nil: the manifest over live
	conflicts   []string       // managers in conflict with an apply without force
	refuseApply bool           // Invalid
	stale       int            // how many writes find another version
	onWrite     func(object map[string]any)
	onAnyWrite  func(object map[string]any)      // a dry-run too
	refuseWrite func(object map[string]any) bool // Invalid
	recordFails []int                            // statuses of the first tries to record who made the object
	written     map[string]any
	applied     string // the body of the last apply

	madeMeanwhile map[string]any // somebody creates the object before us
}

func ownedConfigMap(data map[string]any, owners ...string) map[string]any {
	entries := make([]any, 0, len(owners)/3)
	for i := 0; i+2 < len(owners); i += 3 {
		var fields map[string]any
		_ = json.Unmarshal([]byte(owners[i+2]), &fields)
		entries = append(entries, map[string]any{
			"manager": owners[i], "operation": owners[i+1], "apiVersion": "v1", "fieldsType": "FieldsV1", "fieldsV1": fields,
		})
	}
	return map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap", "data": data,
		"metadata": map[string]any{"name": "cm", "namespace": "default", "resourceVersion": "7", "managedFields": entries},
	}
}

func (a *deployAPI) serve(w http.ResponseWriter, r *http.Request) {
	dry := ""
	if isDryRun(r) {
		dry = " dry"
	}
	body, _ := io.ReadAll(r.Body)
	if r.Method == http.MethodPost && r.URL.Path == "/api/v1/namespaces/default/configmaps" {
		a.calls = append(a.calls, "create"+dry)
		if a.madeMeanwhile != nil {
			a.live, a.madeMeanwhile = a.madeMeanwhile, nil
			a.refuse(w, http.StatusConflict, metav1.StatusReasonAlreadyExists, nil)
			return
		}
		assert.NoError(a.t, json.Unmarshal(body, &a.written))
		created := &unstructured.Unstructured{Object: a.written}
		created.SetResourceVersion("1")
		created.SetManagedFields((&unstructured.Unstructured{
			Object: ownedConfigMap(nil, DefaultFieldManager, "Update", ownBoth)}).GetManagedFields()) // with a default
		writeJSON(w, http.StatusCreated, a.written)
		return
	}
	if r.URL.Path != "/api/v1/namespaces/default/configmaps/cm" {
		writeNotFound(w, r.URL.Path)
		return
	}
	switch {
	case r.Method == http.MethodGet:
		a.calls = append(a.calls, "GET")
		switch {
		case a.getStatus != 0:
			a.refuse(w, a.getStatus, metav1.StatusReasonForbidden, nil)
		case a.live == nil && a.written != nil:
			writeJSON(w, http.StatusOK, a.written)
		case a.live == nil:
			writeNotFound(w, "cm")
		default:
			writeJSON(w, http.StatusOK, a.live)
		}
	case r.Header.Get("Content-Type") == string(types.ApplyPatchType):
		force := r.URL.Query().Get("force") == "true"
		if force {
			dry += " force"
		}
		a.calls = append(a.calls, "apply"+dry)
		a.apply(w, body, force)
	case r.Header.Get("Content-Type") == string(types.JSONPatchType) && a.live == nil:
		a.calls = append(a.calls, "record"+dry)
		a.record(w, body)
	case r.Header.Get("Content-Type") == string(types.JSONPatchType):
		a.calls = append(a.calls, "replace"+dry)
		a.replace(w, body, dry != "")
	default:
		a.t.Errorf("unexpected %s %s", r.Method, r.Header.Get("Content-Type"))
	}
}

func (a *deployAPI) refuse(w http.ResponseWriter, code int, reason metav1.StatusReason, causes []metav1.StatusCause) {
	writeJSON(w, code, &metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: metav1.StatusFailure,
		Code: int32(code), Reason: reason, Message: "refused", Details: &metav1.StatusDetails{Causes: causes},
	})
}

func (a *deployAPI) apply(w http.ResponseWriter, body []byte, force bool) {
	a.applied = string(body)
	if len(a.conflicts) > 0 && !force {
		var causes []metav1.StatusCause
		for _, manager := range a.conflicts {
			causes = append(causes, metav1.StatusCause{
				Type: metav1.CauseTypeFieldManagerConflict, Field: ".data.keep", Message: `conflict with "` + manager + `" using v1`,
			})
		}
		a.refuse(w, http.StatusConflict, metav1.StatusReasonConflict, causes)
		return
	}
	if a.refuseApply {
		a.refuse(w, http.StatusUnprocessableEntity, metav1.StatusReasonInvalid, nil)
		return
	}
	if a.merged != nil {
		writeJSON(w, http.StatusOK, a.merged)
		return
	}
	var manifest map[string]any
	assert.NoError(a.t, json.Unmarshal(body, &manifest))
	writeJSON(w, http.StatusOK, manifest)
}

// record answers the write of the owners of an object just created.
func (a *deployAPI) record(w http.ResponseWriter, body []byte) {
	if len(a.recordFails) > 0 {
		code := a.recordFails[0]
		a.recordFails = a.recordFails[1:]
		a.refuse(w, code, metav1.StatusReason(http.StatusText(code)), nil)
		return
	}
	var operations []patchOperation
	assert.NoError(a.t, json.Unmarshal(body, &operations))
	if !assert.Len(a.t, operations, 2) {
		return
	}
	assert.Equal(a.t, patchOperation{Op: "replace", Path: "/metadata/resourceVersion", Value: "1"}, operations[0])
	assert.Equal(a.t, "/metadata/managedFields", operations[1].Path, "nothing but the record is written")
	metadata := a.written["metadata"].(map[string]any)
	metadata["managedFields"], metadata["resourceVersion"] = operations[1].Value, "2"
	writeJSON(w, http.StatusOK, a.written)
}

func (a *deployAPI) replace(w http.ResponseWriter, body []byte, dry bool) {
	var operations []struct {
		Op, Path string
		Value    any
	}
	assert.NoError(a.t, json.Unmarshal(body, &operations))
	object := (&unstructured.Unstructured{Object: a.live}).DeepCopy().Object
	for _, operation := range operations {
		name := strings.TrimPrefix(operation.Path, "/")
		if operation.Op == "remove" {
			delete(object, name)
			continue
		}
		object[name] = operation.Value
	}
	metadata := object["metadata"].(map[string]any)
	assert.Equal(a.t, a.live["metadata"].(map[string]any)["resourceVersion"], metadata["resourceVersion"], "locked by the version read")
	if a.refuseWrite != nil && a.refuseWrite(object) {
		a.refuse(w, http.StatusUnprocessableEntity, metav1.StatusReasonInvalid, nil)
		return
	}
	if a.onAnyWrite != nil {
		a.onAnyWrite(object)
	}
	if !dry {
		if a.stale > 0 {
			a.stale--
			a.refuse(w, http.StatusConflict, metav1.StatusReasonConflict, nil)
			return
		}
		metadata["resourceVersion"] = "8"
		if a.onWrite != nil {
			a.onWrite(object)
		}
		a.written = object
	}
	writeJSON(w, http.StatusOK, object)
}

func (a *deployAPI) deploy(req *scoutv1.ApplyManifestRequest) *scoutv1.ResourceApplyResult {
	a.t.Helper()
	server := httptest.NewServer(http.HandlerFunc(a.serve))
	defer server.Close()
	a.calls, a.written = nil, nil
	req.ClusterId, req.RemoveMissing = "test-cluster", true
	if req.Manifest == "" {
		req.Manifest = keepOnly
	}
	resp, err := newWarningsHandler(a.t, server.URL, false).ApplyManifest(context.Background(), req)
	require.NoError(a.t, err)
	require.NotEmpty(a.t, resp.Results)
	return resp.Results[0]
}

func confirm(digest string) []*scoutv1.ConfirmedPreview {
	return []*scoutv1.ConfirmedPreview{{Digest: digest}}
}

// shown is what the user agrees to: the preview of the object as it is now.
func (a *deployAPI) shown() []*scoutv1.ConfirmedPreview {
	a.t.Helper()
	preview := a.deploy(&scoutv1.ApplyManifestRequest{DryRun: true}).Preview
	require.NotNil(a.t, preview)
	return confirm(preview.Digest)
}

const (
	keepOnly   = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm, namespace: default}\ndata: {keep: \"2\"}\n"
	ownBoth    = `{"f:data":{"f:drop":{},"f:keep":{}}}`
	ownKeep    = `{"f:data":{"f:keep":{}}}`
	ownRestart = `{"f:data":{"f:keep":{},"f:restarted":{}}}`
)

// formObject was made by the create form (a POST under our name); the answer of
// the apply still has the line the file no longer has.
func formObject(t *testing.T) *deployAPI {
	return &deployAPI{
		t:    t,
		live: ownedConfigMap(map[string]any{"drop": "1", "keep": "1"}, DefaultFieldManager, "Update", ownBoth),
		merged: ownedConfigMap(map[string]any{"drop": "1", "keep": "2"},
			DefaultFieldManager, "Apply", ownKeep, DefaultFieldManager, "Update", `{"f:data":{"f:drop":{}}}`),
	}
}

func TestDeploy_RemovesWhatTheFileNoLongerHas(t *testing.T) {
	api := formObject(t)

	preview := api.deploy(&scoutv1.ApplyManifestRequest{DryRun: true})
	assert.Equal(t, scoutv1.ApplyManifestResponse_SUCCESS, preview.Status)
	assert.Equal(t, []string{"data.drop"}, preview.Preview.RemovedFields)
	assert.Nil(t, api.written)
	assert.Equal(t, []string{"GET", "apply dry", "replace dry", "replace dry"}, api.calls, "the last one tries the manifest alone")

	result := api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: confirm(preview.Preview.Digest)})
	assert.Equal(t, scoutv1.ApplyManifestResponse_SUCCESS, result.Status, result.ErrorMessage)
	assert.Equal(t, "8", result.ResourceVersion)
	assert.Equal(t, map[string]any{"keep": "2"}, api.written["data"])
	assert.Equal(t, []string{"GET", "apply dry", "replace dry", "replace"}, api.calls)
	owners := (&unstructured.Unstructured{Object: api.written}).GetManagedFields()
	require.Len(t, owners, 1)
	assert.Equal(t, metav1.ManagedFieldsOperationUpdate, owners[0].Operation, "as kubectl apply records it, for kubectl to take over")
	assert.JSONEq(t, ownKeep, string(owners[0].FieldsV1.GetRawBytes()))
}

func TestDeploy_WritesOnlyWhatWasConfirmed(t *testing.T) {
	digest := formObject(t).shown()[0].Digest
	for name, confirmed := range map[string][]*scoutv1.ConfirmedPreview{
		"nothing":             nil,
		"of a new object":     confirm(absentDigest),
		"another one":         confirm("other"),
		"of another document": {{DocumentIndex: 1, Digest: digest}},
	} {
		api := formObject(t)
		result := api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: confirmed})
		assert.Equal(t, scoutv1.ApplyManifestResponse_FAILED, result.Status, name)
		assert.Equal(t, ReasonPreviewOutdated, result.Reason, name)
		assert.Equal(t, []string{"data.drop"}, result.Preview.RemovedFields, name)
		assert.Nil(t, api.written, name)
	}
}

// What the write would do is the same, the object is not: somebody wrote a
// field of the manifest while the user read the preview.
func TestDeploy_ObjectChangedSinceThePreview(t *testing.T) {
	const theirs = `{"f:data":{"f:theirs":{}}}`
	build := func() *deployAPI {
		api := formObject(t)
		api.live = ownedConfigMap(map[string]any{"keep": "1", "theirs": "1"},
			DefaultFieldManager, "Update", ownKeep, "controller", "Update", theirs)
		api.merged = ownedConfigMap(map[string]any{"keep": "2", "theirs": "1"},
			DefaultFieldManager, "Apply", ownKeep, "controller", "Update", theirs)
		return api
	}
	set := func(name string, value any) func(api *deployAPI) {
		return func(api *deployAPI) { api.live["data"].(map[string]any)[name] = value }
	}
	for name, tc := range map[string]struct {
		change  func(api *deployAPI)
		written bool
	}{
		"nothing":                              {change: func(*deployAPI) {}, written: true},
		"a field the manifest does not have":   {change: set("theirs", "2"), written: true},
		"the status":                           {change: func(api *deployAPI) { api.live["status"] = "beat" }, written: true},
		"a field of the manifest":              {change: set("keep", "colleague")},
		"a field of the manifest, now removed": {change: func(api *deployAPI) { delete(api.live["data"].(map[string]any), "keep") }},
		"another object by the same name":      {change: func(api *deployAPI) { api.live["metadata"].(map[string]any)["uid"] = "new" }},
	} {
		api := build()
		shown := api.shown()
		tc.change(api)
		result := api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: shown, Force: true})
		assert.Equal(t, tc.written, api.written != nil, name)
		if !tc.written {
			assert.Equal(t, ReasonPreviewOutdated, result.Reason, name)
		}
	}
}

func TestDeploy_ObjectMadeOrDeletedSinceThePreview(t *testing.T) {
	api := formObject(t)
	api.merged, api.live["data"] = nil, map[string]any{"keep": "1"} // nothing to lose
	there := api.shown()
	live := api.live
	api.live = nil
	result := api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: there})
	assert.Equal(t, ReasonPreviewOutdated, result.Reason)
	assert.Contains(t, result.ErrorMessage, "deleted")
	assert.Equal(t, []string{"GET"}, api.calls)

	absent := api.shown()
	assert.Equal(t, scoutv1.ApplyManifestResponse_SUCCESS, api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: absent}).Status)
	api.live = live
	assert.Equal(t, ReasonPreviewOutdated, api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: absent}).Reason)
}

func TestDeploy_NewObject(t *testing.T) {
	api := &deployAPI{t: t, merged: ownedConfigMap(map[string]any{"keep": "2"}, DefaultFieldManager, "Apply", ownKeep)}
	for name, tc := range map[string]struct {
		recordFails []int
		calls       []string
		owned       string
	}{
		"recorded as the manifest has it": {owned: ownKeep, calls: []string{"record"}},
		"others write to it": {
			recordFails: []int{http.StatusConflict}, owned: ownKeep, calls: []string{"record", "GET", "record"},
		},
		"the record is refused: the object is there": {
			recordFails: []int{http.StatusForbidden}, owned: ownBoth, calls: []string{"record"},
		},
	} {
		api.recordFails = tc.recordFails
		result := api.deploy(&scoutv1.ApplyManifestRequest{})
		assert.Equal(t, scoutv1.ResourceApplyResult_CREATED, result.Action, name)
		assert.Equal(t, scoutv1.ApplyManifestResponse_SUCCESS, result.Status, result.ErrorMessage)
		assert.NotNil(t, result.Preview, name)
		assert.Equal(t, append([]string{"GET", "apply dry", "create"}, tc.calls...), api.calls, name)
		owners := (&unstructured.Unstructured{Object: api.written}).GetManagedFields()
		require.Len(t, owners, 1, name)
		assert.Equal(t, metav1.ManagedFieldsOperationUpdate, owners[0].Operation, name)
		assert.JSONEq(t, tc.owned, string(owners[0].FieldsV1.GetRawBytes()), name)
	}

	api.refuseApply = true
	refused := api.deploy(&scoutv1.ApplyManifestRequest{})
	assert.Equal(t, "Invalid", refused.Reason)
	assert.Equal(t, []string{"GET", "apply dry"}, api.calls, "what no later deploy would take is not created")
	api.refuseApply = false

	api.madeMeanwhile = formObject(t).live
	result := api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: api.shown()})
	assert.Equal(t, ReasonPreviewOutdated, result.Reason, "not written over unseen")
	assert.Nil(t, api.written)
}

// A block we wrote into has values nobody is recorded for, and the API server
// refuses the object without it: only our own line goes.
func TestDeploy_KeepsABlockTheServerNeeds(t *testing.T) {
	const own = `{"f:data":{"f:block":{"f:ours":{}},"f:keep":{}}}`
	block := map[string]any{"ours": "1", "filled": "2"}
	api := &deployAPI{
		t:      t,
		live:   ownedConfigMap(map[string]any{"block": block, "keep": "1"}, DefaultFieldManager, "Update", own),
		merged: ownedConfigMap(map[string]any{"block": block, "keep": "2"}, DefaultFieldManager, "Apply", ownKeep),
	}
	api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: api.shown()})
	assert.Equal(t, map[string]any{"keep": "2"}, api.written["data"], "an empty shell otherwise")

	api.refuseWrite = func(object map[string]any) bool {
		_, there := object["data"].(map[string]any)["block"]
		return !there
	}
	preview := api.deploy(&scoutv1.ApplyManifestRequest{DryRun: true}).Preview
	require.NotNil(t, preview)
	assert.Equal(t, []string{"data.block.ours"}, preview.RemovedFields)
	result := api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: confirm(preview.Digest)})
	assert.Equal(t, scoutv1.ApplyManifestResponse_SUCCESS, result.Status, result.ErrorMessage)
	assert.Equal(t, map[string]any{"block": map[string]any{"filled": "2"}, "keep": "2"}, api.written["data"])
}

// A webhook puts the label back: the line is gone from the file only, and the
// preview says so.
func TestDeploy_NamesTheLinesTheClusterKeeps(t *testing.T) {
	const own = `{"f:data":{"f:keep":{}},"f:metadata":{"f:labels":{"f:hook":{}}}}`
	labelled := func(object map[string]any) {
		object["metadata"].(map[string]any)["labels"] = map[string]any{"hook": "a"}
	}
	api := &deployAPI{
		t:          t,
		live:       ownedConfigMap(map[string]any{"keep": "1"}, DefaultFieldManager, "Update", own),
		merged:     ownedConfigMap(map[string]any{"keep": "2"}, DefaultFieldManager, "Apply", ownKeep),
		onAnyWrite: labelled,
	}
	labelled(api.live)
	preview := api.deploy(&scoutv1.ApplyManifestRequest{DryRun: true}).Preview
	assert.Empty(t, preview.RemovedFields)
	require.Len(t, preview.KeptFields, 1)
	assert.Equal(t, DefaultFieldManager, preview.KeptFields[0].Manager)
	assert.Equal(t, []string{"metadata.labels.hook"}, preview.KeptFields[0].Paths)
}

// Overwrite of a field two managers hold, with a value that is the same to the
// API server ("1" and "1000m"): the other one loses it, or the next deploy
// would conflict again.
func TestDeploy_ForceTakesAFieldWithoutAChange(t *testing.T) {
	api := formObject(t)
	api.live = ownedConfigMap(map[string]any{"keep": "2"},
		DefaultFieldManager, "Update", ownKeep, "argocd", "Apply", ownKeep)
	api.merged = ownedConfigMap(map[string]any{"keep": "2"}, DefaultFieldManager, "Apply", ownKeep)
	api.conflicts = []string{"argocd"}
	result := api.deploy(&scoutv1.ApplyManifestRequest{Force: true})
	assert.Equal(t, scoutv1.ApplyManifestResponse_UNCHANGED, result.Status, result.ErrorMessage)
	require.NotNil(t, api.written)
	owners := (&unstructured.Unstructured{Object: api.written}).GetManagedFields()
	require.Len(t, owners, 1)
	assert.Equal(t, DefaultFieldManager, owners[0].Manager)
}

func TestDeploy_NothingShownNothingLost(t *testing.T) {
	api := formObject(t)
	result := api.deploy(&scoutv1.ApplyManifestRequest{})
	assert.Equal(t, ReasonPreviewOutdated, result.Reason)
	assert.Contains(t, result.ErrorMessage, "it would lose fields that were not shown")
	assert.Nil(t, api.written)
}

func TestDeploy_StrategyWithoutRollingUpdate(t *testing.T) {
	const details = `{"f:spec":{"f:strategy":{"f:rollingUpdate":{"f:maxSurge":{}}}}}`
	workload := func(strategy map[string]any, owners ...string) *unstructured.Unstructured {
		object := ownedConfigMap(nil, owners...)
		object["spec"] = map[string]any{"strategy": strategy}
		return &unstructured.Unstructured{Object: object}
	}
	rolling := map[string]any{"type": "RollingUpdate", "rollingUpdate": map[string]any{"maxSurge": int64(1)}}
	for name, tc := range map[string]struct {
		written *unstructured.Unstructured
		keep    *fieldpath.Set
		stays   bool
	}{
		"another strategy":        {written: workload(map[string]any{"type": "Recreate"}), keep: fieldpath.NewSet()},
		"the same strategy":       {written: workload(map[string]any{"type": "RollingUpdate"}), keep: fieldpath.NewSet(), stays: true},
		"no word about it":        {written: workload(nil), keep: fieldpath.NewSet(), stays: true},
		"somebody holds a detail": {written: workload(map[string]any{"type": "Recreate"}), keep: allFields(workload(nil, "x", "Update", details)), stays: true},
	} {
		base := workload(rolling).DeepCopy()
		dropOldStrategy(base, tc.written, tc.keep)
		_, stays, _ := unstructured.NestedMap(base.Object, "spec", "strategy", "rollingUpdate")
		assert.Equal(t, tc.stays, stays, name)
	}
}

func TestWrittenManifest_Null(t *testing.T) {
	object := func(apiVersion, kind string) *unstructured.Unstructured {
		return writtenManifest(&unstructured.Unstructured{Object: map[string]any{
			"apiVersion": apiVersion, "kind": kind,
			"metadata": map[string]any{"name": "x", "labels": nil},
			"spec":     map[string]any{"affinity": nil, "list": []any{map[string]any{"a": nil, "b": "1"}}},
		}})
	}
	assert.Equal(t, map[string]any{"list": []any{map[string]any{"b": "1"}}}, object("apps/v1", "Deployment").Object["spec"])
	custom := object("example.com/v1", "Chart")
	assert.Equal(t, map[string]any{"affinity": nil, "list": []any{map[string]any{"a": nil, "b": "1"}}}, custom.Object["spec"],
		"a value there")
	assert.Equal(t, map[string]any{"name": "x"}, custom.Object["metadata"])
}

// A dry-run answers with values it makes up, a node port: they are not ours to
// write.
func TestDeploy_WritesNothingTheServerMadeUp(t *testing.T) {
	api := formObject(t)
	api.merged["spec"] = map[string]any{"nodePort": int64(32769)}
	api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: api.shown()})
	require.NotNil(t, api.written)
	assert.NotContains(t, api.written, "spec")
}

func TestDeploy_UnreadObjectIsNotWritten(t *testing.T) {
	api := &deployAPI{t: t, getStatus: http.StatusForbidden}
	for _, dry := range []bool{true, false} {
		result := api.deploy(&scoutv1.ApplyManifestRequest{DryRun: dry, Force: true})
		assert.Equal(t, scoutv1.ApplyManifestResponse_FAILED, result.Status)
		assert.Equal(t, "Forbidden", result.Reason)
		assert.Contains(t, result.ErrorMessage, "failed to read the object before the write")
		assert.Nil(t, result.Preview)
		assert.Equal(t, []string{"GET"}, api.calls)
	}
}

func TestDeploy_UnchangedIsNotWritten(t *testing.T) {
	api := formObject(t)
	api.live["data"] = map[string]any{"keep": "2"}
	api.merged["data"] = map[string]any{"keep": "2"}
	result := api.deploy(&scoutv1.ApplyManifestRequest{})
	assert.Equal(t, scoutv1.ApplyManifestResponse_UNCHANGED, result.Status)
	assert.Equal(t, "7", result.ResourceVersion)
	assert.NotContains(t, api.calls, "replace")
}

func TestDeploy_Conflicts(t *testing.T) {
	t.Run("with what we wrote another way: none", func(t *testing.T) {
		api := formObject(t)
		api.conflicts = []string{DefaultFieldManager}
		result := api.deploy(&scoutv1.ApplyManifestRequest{DryRun: true})
		assert.Equal(t, scoutv1.ApplyManifestResponse_SUCCESS, result.Status, result.ErrorMessage)
		assert.Equal(t, []string{"GET", "apply dry", "apply dry force"}, api.calls[:3])
	})
	t.Run("with others: refused, and the preview says what force would remove", func(t *testing.T) {
		api := formObject(t)
		api.conflicts = []string{DefaultFieldManager, "argocd"}
		result := api.deploy(&scoutv1.ApplyManifestRequest{DryRun: true})
		assert.Equal(t, scoutv1.ApplyManifestResponse_FAILED, result.Status)
		require.Len(t, result.Conflicts, 1)
		assert.Equal(t, "argocd", result.Conflicts[0].Manager)
		require.Equal(t, []string{"data.drop"}, result.Preview.RemovedFields)

		digest := confirm(result.Preview.Digest)
		refused := api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: digest})
		assert.Equal(t, "Conflict", refused.Reason)
		assert.Nil(t, api.written)

		forced := api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: digest, Force: true})
		assert.Equal(t, scoutv1.ApplyManifestResponse_SUCCESS, forced.Status, forced.ErrorMessage)
		assert.NotNil(t, api.written)
	})
	t.Run("with the version the manifest was read at", func(t *testing.T) {
		api := formObject(t)
		read := strings.Replace(keepOnly, "name: cm,", `name: cm, resourceVersion: "6",`, 1)
		assert.Equal(t, "Conflict", api.deploy(&scoutv1.ApplyManifestRequest{DryRun: true, Manifest: read}).Reason)
		forced := api.deploy(&scoutv1.ApplyManifestRequest{DryRun: true, Manifest: read, Force: true})
		assert.Equal(t, scoutv1.ApplyManifestResponse_SUCCESS, forced.Status)
	})
}

func TestDeploy_StartsOverWhenTheObjectChanged(t *testing.T) {
	digest := formObject(t).shown()
	round := []string{"GET", "apply dry", "replace dry", "replace"}

	api := formObject(t)
	api.stale = 1
	result := api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: digest})
	assert.Equal(t, scoutv1.ApplyManifestResponse_SUCCESS, result.Status, result.ErrorMessage)
	assert.Equal(t, append(append([]string{}, round...), round...), api.calls)

	api = formObject(t)
	api.stale = 100
	result = api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: digest})
	assert.Equal(t, scoutv1.ApplyManifestResponse_FAILED, result.Status)
	assert.Equal(t, "Conflict", result.Reason)
	assert.Contains(t, result.ErrorMessage, "kept changing")
	assert.Len(t, api.calls, deployAttempts*len(round))
	assert.Nil(t, api.written)
}

// The API server refuses its own merge (two choices of a union): the object's
// record tells which fields the manifest has.
func TestDeploy_MergeRefused(t *testing.T) {
	api := formObject(t)
	api.refuseApply = true
	preview := api.deploy(&scoutv1.ApplyManifestRequest{DryRun: true})
	require.Equal(t, []string{"data.drop"}, preview.Preview.RemovedFields, preview.ErrorMessage)
	api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: confirm(preview.Preview.Digest)})
	assert.Equal(t, map[string]any{"keep": "2"}, api.written["data"])
	owners := (&unstructured.Unstructured{Object: api.written}).GetManagedFields()
	require.Len(t, owners, 1)
	assert.JSONEq(t, ownKeep, string(owners[0].FieldsV1.GetRawBytes()))

	api.live = ownedConfigMap(map[string]any{"drop": "1"}) // nobody is recorded
	assert.Equal(t, "Invalid", api.deploy(&scoutv1.ApplyManifestRequest{DryRun: true}).Reason, "not guessed at")
}

// Set env, then the same line in the file: no value changes, but the line is
// the file's from now on, and goes when it is dropped there.
func TestDeploy_TakesOverWithoutAChange(t *testing.T) {
	api := formObject(t)
	api.live = ownedConfigMap(map[string]any{"keep": "2"}, ActionFieldManager, "Update", ownKeep)
	api.merged = ownedConfigMap(map[string]any{"keep": "2"},
		DefaultFieldManager, "Apply", ownKeep, ActionFieldManager, "Update", ownKeep)
	result := api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: api.shown()})
	assert.Equal(t, scoutv1.ApplyManifestResponse_UNCHANGED, result.Status)
	owners := (&unstructured.Unstructured{Object: api.written}).GetManagedFields()
	require.Len(t, owners, 1)
	assert.Equal(t, DefaultFieldManager, owners[0].Manager)

	api.live = api.written
	assert.Equal(t, scoutv1.ApplyManifestResponse_UNCHANGED, api.deploy(&scoutv1.ApplyManifestRequest{}).Status)
	assert.Nil(t, api.written, "once")
}

// What an action of the UI wrote is the file's once the file has it.
func TestDeploy_TakesOverWhatAnActionWrote(t *testing.T) {
	for _, action := range []string{ActionFieldManager, legacyActionFieldManager, "someone"} {
		api := formObject(t)
		api.live = ownedConfigMap(map[string]any{"keep": "1", "restarted": "now"}, action, "Update", ownRestart)
		api.merged = ownedConfigMap(map[string]any{"keep": "2", "restarted": "now"},
			DefaultFieldManager, "Apply", ownKeep, action, "Update", ownRestart)
		result := api.deploy(&scoutv1.ApplyManifestRequest{})
		require.Equal(t, scoutv1.ApplyManifestResponse_SUCCESS, result.Status, result.ErrorMessage)
		owners := (&unstructured.Unstructured{Object: api.written}).GetManagedFields()
		require.Len(t, owners, 2)
		want := `{"f:data":{"f:restarted":{}}}`
		if action == "someone" {
			want = ownRestart
		}
		assert.JSONEq(t, want, string(owners[0].FieldsV1.GetRawBytes()), action)
	}
}

func TestDeploy_WebhookChangesTheWrite(t *testing.T) {
	api := formObject(t)
	api.onWrite = func(object map[string]any) { object["data"].(map[string]any)["keep"] = "theirs" }
	result := api.deploy(&scoutv1.ApplyManifestRequest{Confirmed: api.shown()})
	assert.Equal(t, []string{"data.keep"}, result.Preview.OverriddenFields)
}

// The Clean view hides kubectl's annotations: a manifest from it did not
// remove them.
func TestDeploy_FromExportKeepsWhatExportHides(t *testing.T) {
	const hidden = "kubectl.kubernetes.io/default-container"
	const owned = `{"f:metadata":{"f:annotations":{"f:` + hidden + `":{}}}}`
	annotated := func(owners ...string) map[string]any {
		object := ownedConfigMap(map[string]any{"keep": "2"}, owners...)
		(&unstructured.Unstructured{Object: object}).SetAnnotations(map[string]string{hidden: "app"})
		return object
	}
	live := annotated(DefaultFieldManager, "Update", owned)

	api := &deployAPI{t: t, live: live, merged: annotated(DefaultFieldManager, "Update", owned)}
	result := api.deploy(&scoutv1.ApplyManifestRequest{DryRun: true})
	assert.Equal(t, []string{`metadata.annotations["` + hidden + `"]`}, result.Preview.RemovedFields)

	// Sent along by the hub, so the apply owns it.
	api = &deployAPI{t: t, live: live, merged: annotated(DefaultFieldManager, "Apply", owned)}
	result = api.deploy(&scoutv1.ApplyManifestRequest{DryRun: true, FromExport: true})
	assert.Equal(t, scoutv1.ApplyManifestResponse_UNCHANGED, result.Status, result.Preview)
	assert.Contains(t, api.applied, hidden)
}

func TestDeploy_SameObjectTwice(t *testing.T) {
	api := formObject(t)
	for _, dry := range []bool{true, false} {
		result := api.deploy(&scoutv1.ApplyManifestRequest{Manifest: keepOnly + "---\n" + keepOnly, DryRun: dry})
		assert.Equal(t, scoutv1.ApplyManifestResponse_FAILED, result.Status)
		assert.Equal(t, "ConfigMap cm is in the manifest 2 times: leave one", result.ErrorMessage)
		assert.Empty(t, api.calls)
	}
}

func TestDeploy_PreviewIsBounded(t *testing.T) {
	loss := ownership.Loss{Removed: []string{"a", "b", "c"}, Lists: []ownership.ListChange{{Path: "l", From: 2, To: 1}}}
	d := &deployment{deployOptions: deployOptionsFor(&scoutv1.ApplyManifestRequest{}, "m", 1)(0)}
	assert.Zero(t, d.previewOf(loss, "").RemovedOmitted)
	d.maxPaths = 2
	cut := d.previewOf(loss, "")
	assert.Equal(t, []string{"a", "b"}, cut.RemovedFields)
	assert.Equal(t, int32(1), cut.RemovedOmitted)

	assert.Equal(t, minPreviewPaths, deployOptionsFor(&scoutv1.ApplyManifestRequest{}, "m", 5000)(0).maxPaths)
}

func secretOf(fields map[string]any) *unstructured.Unstructured {
	fields["apiVersion"], fields["kind"] = "v1", "Secret"
	return &unstructured.Unstructured{Object: fields}
}

func TestWrittenManifest_Secret(t *testing.T) {
	manifest := secretOf(map[string]any{
		"data":       map[string]any{"a": "MTIz\nNDU2\n", "b": "MQ=="},
		"stringData": map[string]any{"b": "2", "none": nil},
	})
	want := secretOf(map[string]any{"data": map[string]any{"a": "MTIzNDU2", "b": "Mg=="}})
	assert.Equal(t, want, writtenManifest(manifest))
	assert.Contains(t, manifest.Object, "stringData", "the manifest itself stays as written")
}

// The API server's own refusal repeats the value.
func TestApplyManifest_SecretValueNeverComesBack(t *testing.T) {
	api := &deployAPI{t: t}
	for text, field := range map[string]string{
		"stringData: {password: 123456789}":  "stringData.password",
		"data: {a: MQ==, b.c: 123456789}":    `data["b.c"]`,
		"data: [123456789]":                  "data",
		"stringData: {password: [12345678]}": "stringData.password",
	} {
		result := api.deploy(&scoutv1.ApplyManifestRequest{
			Manifest: "apiVersion: v1\nkind: Secret\nmetadata: {name: s, namespace: default}\n" + text + "\n",
		})
		assert.Equal(t, "BadRequest", result.Reason)
		require.Len(t, result.FieldErrors, 1)
		assert.Equal(t, field, result.FieldErrors[0].Field)
		assert.NotContains(t, result.String(), "12345678")
		assert.Empty(t, api.calls)
	}
}

func TestSetLastApplied(t *testing.T) {
	const ours = `{"f:metadata":{"f:annotations":{"f:kubectl.kubernetes.io/last-applied-configuration":{}}}}`
	live := func(manager, size string) *unstructured.Unstructured {
		object := &unstructured.Unstructured{Object: ownedConfigMap(nil, manager, "Update", ours)}
		object.SetAnnotations(map[string]string{ownership.LastApplied: "{}", "other": size})
		return object
	}
	manifest := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap", "data": map[string]any{"k": "<&>"},
		"metadata": map[string]any{"name": "cm", "resourceVersion": "3"},
	}}
	record := func(live *unstructured.Unstructured) (string, bool) {
		written := writtenManifest(manifest)
		dropped := setLastApplied(written, manifest, live, DefaultFieldManager)
		return written.GetAnnotations()[ownership.LastApplied], dropped
	}

	text, dropped := record(live(DefaultFieldManager, ""))
	assert.False(t, dropped)
	assert.Equal(t, `{"apiVersion":"v1","data":{"k":"\u003c\u0026\u003e"},"kind":"ConfigMap","metadata":{"annotations":{},"name":"cm"}}`+"\n", text,
		"to the byte as kubectl writes it")

	text, dropped = record(live("kubectl-last-applied", ""))
	assert.Empty(t, text, "another manager looks after it")
	assert.False(t, dropped)

	text, dropped = record(live(DefaultFieldManager, strings.Repeat("x", maxAnnotationsBytes)))
	assert.Empty(t, text)
	assert.True(t, dropped, "no room: it goes, and the preview says so")
}
