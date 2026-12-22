// apply_warnings_test.go pins how API warnings reach an ApplyManifest response:
// the collector's rules (code 299 only, a repeat never counted, 5 texts, 4 KiB
// cut at a UTF-8 boundary), the response's 64 KiB budget, the context handler
// and its fallback, and — over a fake API server — that every warning lands on
// the document whose request drew it, in each apply mode, on a dry-run, on a
// FAILED document, through a reused, an impersonated and a concurrent client.
package operations

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utilnet "k8s.io/apimachinery/pkg/util/net"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func TestWarningCollector_KeepsOnly299AndNonEmpty(t *testing.T) {
	c := &warningCollector{}
	c.add(199, "misc")
	c.add(299, "")
	c.add(299, "kept")
	texts, omitted := c.result()
	assert.Equal(t, []string{"kept"}, texts)
	assert.Zero(t, omitted)
}

func TestWarningCollector_ZeroValueReturnsNil(t *testing.T) {
	texts, omitted := (&warningCollector{}).result()
	assert.Nil(t, texts)
	assert.Zero(t, omitted)
}

// The GET before a write and the write itself draw the same six texts: five
// are kept, the sixth counted once, nothing twice.
func TestWarningCollector_RepeatCheckedBeforeTheCap(t *testing.T) {
	c := &warningCollector{}
	six := []string{"w1", "w2", "w3", "w4", "w5", "w6"}
	for range 2 {
		for _, text := range six {
			c.add(299, text)
		}
	}
	texts, omitted := c.result()
	assert.Equal(t, six[:5], texts)
	assert.Equal(t, int32(1), omitted)
}

func TestWarningCollector_SeenSetIsBounded(t *testing.T) {
	c := &warningCollector{}
	for i := range maxSeenWarnings + 10 {
		c.add(299, strings.Repeat("x", i+1))
	}
	assert.Len(t, c.seen, maxSeenWarnings)
	texts, omitted := c.result()
	assert.Len(t, texts, maxWarningsPerDocument)
	assert.Equal(t, int32(maxSeenWarnings+10-maxWarningsPerDocument), omitted)
}

func TestCutWarningText(t *testing.T) {
	short := "short"
	assert.Equal(t, short, cutWarningText(short))

	exact := strings.Repeat("a", maxWarningTextBytes)
	assert.Equal(t, exact, cutWarningText(exact), "a text at the cap is not cut")

	long := strings.Repeat("a", maxWarningTextBytes+1)
	cut := cutWarningText(long)
	assert.LessOrEqual(t, len(cut), maxWarningTextBytes)
	assert.True(t, strings.HasSuffix(cut, warningCutMark))

	// "é" is two bytes: a cut never splits it.
	multi := strings.Repeat("é", maxWarningTextBytes)
	cut = cutWarningText(multi)
	assert.True(t, utf8.ValidString(cut), "valid UTF-8 after the cut")
	assert.LessOrEqual(t, len(cut), maxWarningTextBytes)
	assert.True(t, strings.HasSuffix(cut, warningCutMark))
}

// The budget keeps texts in document order while they fit; the first that
// does not and every one after it, even a short one, go to the counters.
func TestWarningBudget_DeterministicOverflow(t *testing.T) {
	big := strings.Repeat("b", maxWarningTextBytes)
	results := make([]*scoutv1.ResourceApplyResult, 4)
	for i := range results {
		results[i] = &scoutv1.ResourceApplyResult{Warnings: []string{big, big, big, big, big}}
	}
	results = append(results, &scoutv1.ResourceApplyResult{Warnings: []string{"tiny"}, WarningsOmitted: 2})
	budget := newWarningBudget()
	for _, r := range results {
		budget.trim(r)
	}
	// 64 KiB holds 16 texts of 4 KiB: three documents whole, one text of the fourth.
	for i := range 3 {
		assert.Len(t, results[i].Warnings, 5, "document %d", i)
		assert.Zero(t, results[i].WarningsOmitted, "document %d", i)
	}
	assert.Len(t, results[3].Warnings, 1)
	assert.Equal(t, int32(4), results[3].WarningsOmitted)
	assert.Nil(t, results[4].Warnings, "a short text after the overflow is left out too")
	assert.Equal(t, int32(3), results[4].WarningsOmitted, "added to the document's own count")
}

type recordingWarningHandler struct {
	mu    sync.Mutex
	texts []string
}

func (r *recordingWarningHandler) HandleWarningHeader(_ int, _ string, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.texts = append(r.texts, text)
}

func TestContextWarningHandler_WithoutCollectorFallsBackToTheLog(t *testing.T) {
	assert.NotPanics(t, func() {
		contextWarningHandler{}.HandleWarningHeaderWithContext(context.Background(), 299, "-", "logged")
	})
	c := &warningCollector{}
	contextWarningHandler{}.HandleWarningHeaderWithContext(withWarningCollector(context.Background(), c), 299, "-", "collected")
	texts, _ := c.result()
	assert.Equal(t, []string{"collected"}, texts)
}

// A config that already had a WarningHandler reports to the collector once the
// context handler is installed, and the old handler hears nothing.
func TestInstallWarningHandler_WinsOverAnEarlierHandler(t *testing.T) {
	api := newFakeApplyAPI(t)
	api.warn("GET cm-a", "from the server")
	earlier := &recordingWarningHandler{}
	cfg := &rest.Config{Host: api.server.URL, WarningHandler: earlier}
	installWarningHandler(cfg)
	installWarningHandler(nil) // a nil config is left alone
	client, err := dynamic.NewForConfig(rest.CopyConfig(cfg))
	require.NoError(t, err)

	c := &warningCollector{}
	_, _ = client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}).
		Namespace("default").Get(withWarningCollector(context.Background(), c), "cm-a", metav1.GetOptions{})

	texts, _ := c.result()
	assert.Equal(t, []string{"from the server"}, texts)
	assert.Empty(t, earlier.texts)
}

// fakeApplyAPI serves ConfigMaps in "default" — GET, POST, PUT and the SSA
// PATCH — and answers each with the warnings set for "METHOD name".
type fakeApplyAPI struct {
	server *httptest.Server
	mu     sync.Mutex
	texts  map[string][]string
	fail   map[string]bool // "METHOD name" answered 422 Invalid
	stored map[string]bool
	users  []string // Impersonate-User of every request
	// hold, when set, keeps the first write of holdName on the server until
	// closed; held is closed once that request arrived.
	holdName string
	hold     chan struct{}
	held     chan struct{}
}

func newFakeApplyAPI(t *testing.T) *fakeApplyAPI {
	t.Helper()
	api := &fakeApplyAPI{texts: map[string][]string{}, fail: map[string]bool{}, stored: map[string]bool{}}
	api.server = httptest.NewServer(http.HandlerFunc(api.serve))
	t.Cleanup(api.server.Close)
	return api
}

func (a *fakeApplyAPI) warn(call string, texts ...string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.texts[call] = append(a.texts[call], texts...)
}

func (a *fakeApplyAPI) serve(w http.ResponseWriter, r *http.Request) {
	const prefix = "/api/v1/namespaces/default/configmaps"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		writeNotFound(w, r.URL.Path)
		return
	}
	body, _ := io.ReadAll(r.Body)
	name := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, prefix), "/")
	if name == "" {
		var obj metav1.PartialObjectMetadata
		_ = json.Unmarshal(body, &obj)
		name = obj.Name
	}
	call := r.Method + " " + name
	a.waitIfHeld(r, name)

	a.mu.Lock()
	a.users = append(a.users, r.Header.Get("Impersonate-User"))
	for _, text := range a.texts[call] {
		header, err := utilnet.NewWarningHeader(299, "-", text)
		if err == nil {
			w.Header().Add("Warning", header)
		}
	}
	failed, exists := a.fail[call], a.stored[name]
	if r.Method != http.MethodGet && !failed && !isDryRun(r) {
		a.stored[name] = true
	}
	a.mu.Unlock()

	switch {
	case failed:
		writeJSON(w, http.StatusUnprocessableEntity, &metav1.Status{
			TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"},
			Status:   metav1.StatusFailure, Code: http.StatusUnprocessableEntity,
			Reason: metav1.StatusReasonInvalid, Message: "refused",
		})
	case r.Method == http.MethodGet && !exists:
		writeNotFound(w, name)
	default:
		writeJSON(w, http.StatusOK, map[string]any{
			"apiVersion": "v1", "kind": "ConfigMap",
			"metadata": map[string]any{"name": name, "namespace": "default", "resourceVersion": "7"},
		})
	}
}

func (a *fakeApplyAPI) waitIfHeld(r *http.Request, name string) {
	a.mu.Lock()
	hold := a.hold
	if hold == nil || name != a.holdName || r.Method == http.MethodGet {
		a.mu.Unlock()
		return
	}
	a.hold = nil
	close(a.held)
	a.mu.Unlock()
	<-hold
}

func isDryRun(r *http.Request) bool {
	return r.URL.Query().Get("dryRun") != ""
}

func newWarningsHandler(t *testing.T, host string, impersonate bool) (*OperationHandler, *kubernetes.ClientPool) {
	t.Helper()
	log, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	require.NoError(t, err)
	cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{
		Host: host, ContentConfig: rest.ContentConfig{ContentType: "application/json"},
	}, "test-cluster")
	require.NoError(t, err)
	t.Cleanup(func() { _ = cm.Stop() })
	cm.SetAppConfig(&config.Config{})
	if impersonate {
		cm.SetCallerCredential(testCallerCredential{})
	}
	pool := kubernetes.NewClientPool(log)
	t.Cleanup(pool.Stop)
	return NewOperationHandler(pool, cm, "scout-test", log), pool
}

func configMapManifest(names ...string) string {
	docs := make([]string, 0, len(names))
	for _, name := range names {
		docs = append(docs, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: "+name+
			"\n  namespace: default\n  resourceVersion: \"7\"\n")
	}
	return strings.Join(docs, "---\n")
}

func applyConfigMaps(
	t *testing.T, ctx context.Context, h *OperationHandler, mode scoutv1.ApplyMode, dryRun bool, names ...string,
) *scoutv1.ApplyManifestResponse {
	t.Helper()
	resp, err := h.ApplyManifest(ctx, &scoutv1.ApplyManifestRequest{
		ClusterId: "test-cluster", Manifest: configMapManifest(names...), Mode: mode, DryRun: dryRun,
	})
	require.NoError(t, err)
	require.Len(t, resp.Results, len(names))
	return resp
}

func TestApplyManifest_WarningsLandOnTheirDocument(t *testing.T) {
	cases := map[string]struct {
		mode   scoutv1.ApplyMode
		dryRun bool
		write  string // the method of the write
	}{
		"ssa":         {mode: scoutv1.ApplyMode_SERVER_SIDE_APPLY, write: http.MethodPatch},
		"ssa/dry-run": {mode: scoutv1.ApplyMode_SERVER_SIDE_APPLY, dryRun: true, write: http.MethodPatch},
		"create":      {mode: scoutv1.ApplyMode_CREATE, write: http.MethodPost},
		"update":      {mode: scoutv1.ApplyMode_UPDATE, write: http.MethodPut},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			api := newFakeApplyAPI(t)
			api.stored["cm-a"], api.stored["cm-b"] = tc.mode == scoutv1.ApplyMode_UPDATE, tc.mode == scoutv1.ApplyMode_UPDATE
			api.warn(tc.write+" cm-a", "a warns")
			api.warn(tc.write+" cm-b", "b warns", "b warns again")
			h, _ := newWarningsHandler(t, api.server.URL, false)

			resp := applyConfigMaps(t, context.Background(), h, tc.mode, tc.dryRun, "cm-a", "cm-b")

			assert.Equal(t, []string{"a warns"}, resp.Results[0].Warnings)
			assert.Equal(t, []string{"b warns", "b warns again"}, resp.Results[1].Warnings)
			assert.Zero(t, resp.Results[0].WarningsOmitted)
		})
	}
}

func TestApplyManifest_GetAndWriteWarnSameTexts(t *testing.T) {
	api := newFakeApplyAPI(t)
	api.stored["cm-a"] = true
	six := []string{"w1", "w2", "w3", "w4", "w5", "w6"}
	api.warn("GET cm-a", six...)
	api.warn("PATCH cm-a", six...)
	h, _ := newWarningsHandler(t, api.server.URL, false)

	resp := applyConfigMaps(t, context.Background(), h, scoutv1.ApplyMode_SERVER_SIDE_APPLY, false, "cm-a")

	assert.Equal(t, six[:5], resp.Results[0].Warnings)
	assert.Equal(t, int32(1), resp.Results[0].WarningsOmitted)
}

func TestApplyManifest_FailedDocumentKeepsItsWarnings(t *testing.T) {
	api := newFakeApplyAPI(t)
	api.warn("PATCH cm-a", "policy warns")
	api.fail["PATCH cm-a"] = true
	h, _ := newWarningsHandler(t, api.server.URL, false)

	resp := applyConfigMaps(t, context.Background(), h, scoutv1.ApplyMode_SERVER_SIDE_APPLY, false, "cm-a")

	require.Equal(t, scoutv1.ApplyManifestResponse_FAILED, resp.Results[0].Status)
	assert.Equal(t, []string{"policy warns"}, resp.Results[0].Warnings)
}

// A pooled client is reused by the next call and still reports to that call's
// collectors.
func TestApplyManifest_ReusedClientStillCollects(t *testing.T) {
	api := newFakeApplyAPI(t)
	api.warn("PATCH cm-a", "first")
	api.warn("PATCH cm-b", "second")
	h, pool := newWarningsHandler(t, api.server.URL, false)

	first := applyConfigMaps(t, context.Background(), h, scoutv1.ApplyMode_SERVER_SIDE_APPLY, false, "cm-a")
	second := applyConfigMaps(t, context.Background(), h, scoutv1.ApplyMode_SERVER_SIDE_APPLY, false, "cm-b")

	assert.Equal(t, []string{"first"}, first.Results[0].Warnings)
	assert.Equal(t, []string{"second"}, second.Results[0].Warnings)
	assert.Equal(t, int64(1), pool.GetStats().DynamicClientsReused, "the second call reused the client")
}

func TestApplyManifest_ImpersonatedClientCollects(t *testing.T) {
	api := newFakeApplyAPI(t)
	api.warn("PATCH cm-a", "as the caller")
	h, _ := newWarningsHandler(t, api.server.URL, true)

	resp := applyConfigMaps(t, identityCtx(), h, scoutv1.ApplyMode_SERVER_SIDE_APPLY, false, "cm-a")

	assert.Equal(t, []string{"as the caller"}, resp.Results[0].Warnings)
	api.mu.Lock()
	defer api.mu.Unlock()
	require.NotEmpty(t, api.users)
	for _, user := range api.users {
		assert.Equal(t, idTestUser, user, "every request went as the caller")
	}
}

// Two calls at once: the first is held on the server, so the second gets a
// client of its own, and neither sees the other's warnings.
func TestApplyManifest_ConcurrentCallsKeepTheirWarnings(t *testing.T) {
	api := newFakeApplyAPI(t)
	api.warn("PATCH cm-a", "held call")
	api.warn("PATCH cm-b", "free call")
	api.holdName, api.hold, api.held = "cm-a", make(chan struct{}), make(chan struct{})
	release := api.hold
	h, pool := newWarningsHandler(t, api.server.URL, false)

	var held *scoutv1.ApplyManifestResponse
	done := make(chan struct{})
	go func() {
		defer close(done)
		held = applyConfigMaps(t, context.Background(), h, scoutv1.ApplyMode_SERVER_SIDE_APPLY, false, "cm-a")
	}()
	<-api.held
	free := applyConfigMaps(t, context.Background(), h, scoutv1.ApplyMode_SERVER_SIDE_APPLY, false, "cm-b")
	close(release)
	<-done

	assert.Equal(t, []string{"held call"}, held.Results[0].Warnings)
	assert.Equal(t, []string{"free call"}, free.Results[0].Warnings)
	assert.Equal(t, int64(2), pool.GetStats().DynamicClientsCreated)
}

// The wait for a CRD of the same manifest reads it with the context of the
// document whose Kind it defines: its warnings land on that document.
func TestDocumentGVR_CRDWaitWarningsLandOnTheObject(t *testing.T) {
	const crdName = "widgets.example.com"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apis/apiextensions.k8s.io/v1/customresourcedefinitions/"+crdName {
			writeNotFound(w, r.URL.Path)
			return
		}
		header, err := utilnet.NewWarningHeader(299, "-", "the CRD warns")
		require.NoError(t, err)
		w.Header().Add("Warning", header)
		writeJSON(w, http.StatusOK, map[string]any{
			"apiVersion": "apiextensions.k8s.io/v1", "kind": "CustomResourceDefinition",
			"metadata": map[string]any{"name": crdName},
			"status": map[string]any{
				"conditions":    []any{map[string]any{"type": "Established", "status": "True"}},
				"acceptedNames": map[string]any{"plural": "widgets"},
			},
		})
	}))
	t.Cleanup(srv.Close)
	cfg := &rest.Config{Host: srv.URL}
	installWarningHandler(cfg)
	client, err := dynamic.NewForConfig(cfg)
	require.NoError(t, err)
	log, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	require.NoError(t, err)
	h := &OperationHandler{logger: log}

	declared := declaredKinds{"example.com/Widget": &declaredKind{plural: "widgets", crdName: crdName}}
	collector := &warningCollector{}
	ctx := withWarningCollector(withDeclaredKinds(context.Background(), declared), collector)
	widget := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "example.com/v1", "kind": "Widget", "metadata": map[string]any{"name": "w"},
	}}

	gvr, err := h.documentGVR(ctx, "test-cluster", client, widget)

	require.NoError(t, err)
	assert.Equal(t, "widgets", gvr.Resource)
	texts, _ := collector.result()
	assert.Equal(t, []string{"the CRD warns"}, texts)
}

func TestApplyManifest_WarningsAbsentWhenNoneSent(t *testing.T) {
	api := newFakeApplyAPI(t)
	h, _ := newWarningsHandler(t, api.server.URL, false)
	resp := applyConfigMaps(t, context.Background(), h, scoutv1.ApplyMode_SERVER_SIDE_APPLY, false, "cm-a")
	assert.Nil(t, resp.Results[0].Warnings)
	assert.Zero(t, resp.Results[0].WarningsOmitted)
}
