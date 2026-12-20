// reader_test.go drives the reader over fake clients: the table picks each
// release's latest revision and reads only its record, a damaged record leaves
// its row on labels, a caller refused cluster-wide is read namespace by
// namespace, a history beyond historyBodies falls back to labels, a revision in
// full carries values, subcharts, hooks and resources, and the failure reason
// keeps only what is not ready.
package helm

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	metadatafake "k8s.io/client-go/metadata/fake"
	k8stesting "k8s.io/client-go/testing"
)

type fakeResolver struct{}

func (fakeResolver) ResolveKindContext(_ context.Context, _, _, kind string) (string, error) {
	switch kind {
	case "Deployment":
		return "deployments", nil
	case "ConfigMap":
		return "configmaps", nil
	case "Service":
		return "services", nil
	case "Namespace":
		return "namespaces", nil
	case "Job":
		return "jobs", nil
	case "CustomResourceDefinition":
		return "customresourcedefinitions", nil
	case "PersistentVolumeClaim":
		return "persistentvolumeclaims", nil
	}
	return "", fmt.Errorf("unknown kind %s", kind)
}

func (fakeResolver) IsNamespacedContext(_ context.Context, _, resource string) (bool, error) {
	return resource != "namespaces" && resource != "apiextensions.k8s.io.customresourcedefinitions", nil
}

// ParseGVRContext serves every resource ("group.plural", "plural" in the
// core group) at v1.
func (fakeResolver) ParseGVRContext(_ context.Context, _, resource string) (schema.GroupVersionResource, error) {
	group, plural := "", resource
	if dot := strings.LastIndex(resource, "."); dot >= 0 {
		group, plural = resource[:dot], resource[dot+1:]
	}
	return schema.GroupVersionResource{Group: group, Version: "v1", Resource: plural}, nil
}

// fixture is one release revision: its labels and its record.
type fixture struct {
	namespace, name, status string
	revision                int
	record                  []byte // nil: a damaged record
}

func (f fixture) secretName() string { return SecretName(f.name, f.revision) }

func (f fixture) labels() map[string]string {
	return map[string]string{
		LabelOwner: OwnerHelm, LabelName: f.name, LabelStatus: f.status,
		LabelVersion: fmt.Sprint(f.revision), LabelModifiedAt: fmt.Sprint(time.Date(2026, 11, f.revision%28+1, 0, 0, 0, 0, time.UTC).Unix()),
	}
}

func recordFor(t *testing.T, name, chartVersion, status, manifest string, revision int) []byte {
	t.Helper()
	record := sampleRecord()
	record["name"] = name
	record["version"] = revision
	record["manifest"] = manifest
	record["info"].(map[string]any)["status"] = status
	record["chart"].(map[string]any)["metadata"].(map[string]any)["version"] = chartVersion
	return encodeRecord(t, record, false)
}

func newTestReader(t *testing.T, fixtures []fixture, objects ...runtime.Object) (*Reader, *metadatafake.FakeMetadataClient) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := metav1.AddMetaToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	var metas []runtime.Object
	var secrets []runtime.Object
	for _, f := range fixtures {
		meta := &metav1.PartialObjectMetadata{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
			ObjectMeta: metav1.ObjectMeta{Name: f.secretName(), Namespace: f.namespace, Labels: f.labels()},
		}
		metas = append(metas, meta)
		data := f.record
		if data == nil {
			data = []byte("!!!damaged")
		}
		secrets = append(secrets, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: f.secretName(), Namespace: f.namespace, Labels: f.labels()},
			Type:       SecretType,
			Data:       map[string][]byte{"release": data},
		})
	}
	meta := metadatafake.NewSimpleMetadataClient(scheme, metas...)
	core := kubefake.NewClientset(secrets...)
	dynScheme := runtime.NewScheme()
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(dynScheme, map[schema.GroupVersionResource]string{
		{Group: "apps", Version: "v1", Resource: "deployments"}: "DeploymentList",
		{Version: "v1", Resource: "configmaps"}:                 "ConfigMapList",
		{Version: "v1", Resource: "services"}:                   "ServiceList",
		{Version: "v1", Resource: "pods"}:                       "PodList",
	}, objects...)
	return newReader("c1", meta, core, dyn, fakeResolver{}, nil), meta
}

func TestList_LatestRevisionAndDamagedRecord(t *testing.T) {
	fixtures := []fixture{
		{namespace: "apps", name: "web", status: "superseded", revision: 1, record: recordFor(t, "web", "1.0.0", "superseded", "", 1)},
		{namespace: "apps", name: "web", status: "deployed", revision: 2, record: recordFor(t, "web", "1.1.0", "deployed", "", 2)},
		{namespace: "data", name: "db", status: "failed", revision: 1, record: nil},
	}
	reader, _ := newTestReader(t, fixtures)
	resp, err := reader.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Releases) != 2 || resp.Partial || resp.Unreadable != 1 {
		t.Fatalf("resp: %+v", resp)
	}
	web := resp.Releases[0]
	if web.Name != "web" || web.Revision != 2 || web.ChartVersion != "1.1.0" || web.Status != "deployed" || web.Description == "" {
		t.Fatalf("web: %+v", web)
	}
	db := resp.Releases[1]
	if db.Name != "db" || db.Status != "failed" || db.ChartVersion != "" || db.Updated == nil {
		t.Fatalf("db on labels only: %+v", db)
	}
}

func TestList_ForbiddenClusterWideReadsPerNamespace(t *testing.T) {
	fixtures := []fixture{
		{namespace: "team-a", name: "a", status: "deployed", revision: 1, record: recordFor(t, "a", "1.0.0", "deployed", "", 1)},
		{namespace: "team-b", name: "b", status: "deployed", revision: 1, record: recordFor(t, "b", "1.0.0", "deployed", "", 1)},
	}
	reader, meta := newTestReader(t, fixtures)
	meta.PrependReactor("list", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetNamespace() == "" {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "", fmt.Errorf("no"))
		}
		return false, nil, nil
	})
	// Without a scope the refusal stands.
	if _, err := reader.List(context.Background(), ""); !apierrors.IsForbidden(err) {
		t.Fatalf("no scope: %v, want Forbidden", err)
	}
	reader.readable = func(context.Context) ([]string, bool, error) { return []string{"team-a"}, true, nil }
	resp, err := reader.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Partial || len(resp.Releases) != 1 || resp.Releases[0].Name != "a" {
		t.Fatalf("resp: %+v", resp)
	}
}

func TestHistory_NewestFirstAndLabelsBeyondTheCap(t *testing.T) {
	var fixtures []fixture
	total := historyBodies + 2
	for revision := 1; revision <= total; revision++ {
		fixtures = append(fixtures, fixture{namespace: "apps", name: "web", status: "superseded", revision: revision,
			record: recordFor(t, "web", fmt.Sprintf("1.0.%d", revision), "superseded", "", revision)})
	}
	reader, _ := newTestReader(t, fixtures)
	resp, err := reader.History(context.Background(), "apps", "web")
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Revisions) != total || resp.LabelsOnly != 2 {
		t.Fatalf("revisions %d, labels only %d", len(resp.Revisions), resp.LabelsOnly)
	}
	if resp.Revisions[0].Revision != int32(total) || resp.Revisions[0].ChartVersion == "" {
		t.Fatalf("newest: %+v", resp.Revisions[0])
	}
	if last := resp.Revisions[total-1]; last.Revision != 1 || last.ChartVersion != "" {
		t.Fatalf("oldest on labels: %+v", last)
	}
	if _, err := reader.History(context.Background(), "apps", "absent"); !apierrors.IsNotFound(err) {
		t.Fatalf("absent: %v", err)
	}
	if _, err := reader.History(context.Background(), "", "web"); err == nil {
		t.Fatal("no namespace accepted")
	}
}

const failureManifest = `---
# Source: web/templates/deploy.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
---
# Source: web/templates/cm.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: web-config
---
# Source: web/charts/cache/templates/svc.yaml
apiVersion: v1
kind: Service
metadata:
  name: web-cache
---
# Source: web/templates/ns.yaml
apiVersion: v1
kind: Namespace
metadata:
  name: extra
`

func TestRelease_Full(t *testing.T) {
	fixtures := []fixture{{namespace: "apps", name: "web", status: "deployed", revision: 1,
		record: recordFor(t, "web", "1.2.3", "deployed", failureManifest, 1)}}
	reader, _ := newTestReader(t, fixtures)
	resp, err := reader.Release(context.Background(), "apps", "web", 0)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Summary.Revision != 1 || resp.Notes != "Thanks" || resp.FirstDeployed == nil {
		t.Fatalf("summary: %+v", resp.Summary)
	}
	if resp.UserValuesYaml != "replicas: 3\n" || resp.ComputedValuesYaml != "cache:\n  enabled: true\nreplicas: 3\n" {
		t.Fatalf("values: %q / %q", resp.UserValuesYaml, resp.ComputedValuesYaml)
	}
	if len(resp.Subcharts) != 1 || resp.Subcharts[0].ValuesKey != "cache" || resp.Subcharts[0].DefaultValuesYaml != "enabled: true\n" {
		t.Fatalf("subcharts: %+v", resp.Subcharts)
	}
	if len(resp.Hooks) != 1 || resp.Hooks[0].Namespace != "apps" || resp.Hooks[0].LastRun.GetPhase() != "Unknown" {
		t.Fatalf("hooks: %+v", resp.Hooks)
	}
	if len(resp.Resources) != 4 || resp.Resources[0].Namespace != "apps" || resp.Resources[2].Subchart != "cache" || resp.Resources[3].Namespace != "" {
		t.Fatalf("resources: %+v", resp.Resources)
	}
	if _, err := reader.Release(context.Background(), "apps", "web", 9); !apierrors.IsNotFound(err) {
		t.Fatalf("absent revision: %v", err)
	}
}

func TestFailure_KeepsWhatIsNotReady(t *testing.T) {
	record := sampleRecord()
	record["manifest"] = failureManifest
	record["info"].(map[string]any)["status"] = "pending-upgrade"
	record["hooks"] = []any{
		map[string]any{"name": "ok", "kind": "Job", "weight": 0, "last_run": map[string]any{"phase": "Succeeded"}},
		map[string]any{"name": "migrate", "kind": "Job", "weight": 5, "last_run": map[string]any{"phase": "Failed"}},
	}
	fixtures := []fixture{{namespace: "apps", name: "web", status: "pending-upgrade", revision: 1, record: encodeRecord(t, record, false)}}
	deployment := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "web", "namespace": "apps"},
		"spec": map[string]any{"replicas": int64(2),
			"selector": map[string]any{"matchLabels": map[string]any{"app": "web"}}},
		"status": map[string]any{"updatedReplicas": int64(2), "availableReplicas": int64(1)},
	}}
	pod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "web-abc", "namespace": "apps", "labels": map[string]any{"app": "web"}},
		"status": map[string]any{"phase": "Pending", "containerStatuses": []any{map[string]any{
			"name": "web", "state": map[string]any{"waiting": map[string]any{"reason": "ImagePullBackOff", "message": "no such tag"}},
		}}},
	}}
	service := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Service", "metadata": map[string]any{"name": "web-cache", "namespace": "apps"},
	}}
	reader, _ := newTestReader(t, fixtures, deployment, service, pod)
	reader.now = func() time.Time { return time.Date(2026, 11, 2, 10, 5, 0, 0, time.UTC) }

	resp, err := reader.Failure(context.Background(), "apps", "web", 0)
	if err != nil {
		t.Fatal(err)
	}
	if resp.PendingSeconds != 300 {
		t.Fatalf("pending: %d", resp.PendingSeconds)
	}
	if resp.Hooks[0].Name != "migrate" {
		t.Fatalf("failed hook first: %+v", resp.Hooks)
	}
	states := map[string]string{}
	for _, state := range resp.Resources {
		states[state.Resource.Kind+"/"+state.Resource.Name] = state.State
		if state.Resource.Kind == "Deployment" && !strings.Contains(state.Message, "Pod web-abc: ImagePullBackOff (container web: no such tag)") {
			t.Errorf("the deployment's message names no pod cause: %q", state.Message)
		}
	}
	// The Service exists (ready); the cluster-scoped Namespace is read without
	// a namespace and is absent.
	want := map[string]string{"Deployment/web": StateNotReady, "ConfigMap/web-config": StateMissing, "Namespace/extra": StateMissing}
	if len(states) != len(want) {
		t.Fatalf("states: %v", states)
	}
	for key, state := range want {
		if states[key] != state {
			t.Errorf("%s: %s, want %s (all %v)", key, states[key], state, states)
		}
	}
	if resp.ResourcesChecked != 4 || resp.Truncated {
		t.Fatalf("checked %d truncated %v", resp.ResourcesChecked, resp.Truncated)
	}
}
