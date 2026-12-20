// install_test.go runs installs through the Helm SDK against an in-memory
// store and a fake cluster — the first revision with its install hooks, a
// chart missing a dependency it names and values failing the schema refused
// before anything is stored — the preview's fallback to a client render and
// Helm's field manager, and pins the per-object checks of a preview: a missing
// namespace, definitions applied over (existing, new, conflicting), an object
// that is another release's or lacks Helm's managed-by label, an object named
// by generateName, a hook object applied over, the chart's own custom
// resources and a binding to the chart's own role.
package ops

import (
	"errors"
	"strings"
	"testing"
	"time"

	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/kube"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	"vortilis.com/vorpilot/internal/core/helm"
)

func installChart() *chart.Chart {
	now := time.Unix(1764000000, 0).UTC()
	return &chart.Chart{
		Metadata: &chart.Metadata{APIVersion: "v2", Name: "web", Version: "1.0.0"},
		Templates: []*common.File{
			{Name: "templates/cm.yaml", ModTime: now, Data: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: web\ndata:\n  size: {{ .Values.size | quote }}\n")},
			{Name: "templates/init.yaml", ModTime: now, Data: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: init\n  annotations:\n    helm.sh/hook: post-install\n")},
		},
		Values: map[string]any{"size": "small"},
	}
}

func TestInstallCreatesTheFirstRevision(t *testing.T) {
	cfg := fixture(t)
	res, err := runWith(cfg, Request{Kind: Install, Namespace: "apps", Release: "web", Chart: installChart(),
		Values: map[string]any{"size": "large"}, CreateNamespace: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Manifest, `size: "large"`) || len(res.Hooks) != 1 || res.Hooks[0].Events[0] != "post-install" {
		t.Fatalf("result %+v", res)
	}
	last, err := cfg.Releases.Last("web")
	if err != nil {
		t.Fatal(err)
	}
	if rel := last.(*release.Release); rel.Version != 1 || rel.Info.Status != rcommon.StatusDeployed || rel.Config["size"] != "large" {
		t.Fatalf("stored %d %s %v", rel.Version, rel.Info.Status, rel.Config)
	}
}

func TestInstallRefusesBeforeStoringAnything(t *testing.T) {
	cfg := fixture(t)
	missing := installChart()
	missing.Metadata.Dependencies = []*chart.Dependency{{Name: "db", Version: "1.0.0"}}
	if _, err := runWith(cfg, Request{Kind: Install, Namespace: "apps", Release: "web", Chart: missing}); err == nil {
		t.Fatal("a missing dependency installed")
	}
	schema := installChart()
	schema.Schema = []byte(`{"type":"object","properties":{"size":{"enum":["small","large"]}}}`)
	if _, err := runWith(cfg, Request{Kind: Install, Namespace: "apps", Release: "web", Chart: schema, Values: map[string]any{"size": "huge"}}); err == nil {
		t.Fatal("values failing the schema installed")
	}
	if _, err := cfg.Releases.Last("web"); err == nil {
		t.Fatal("a refused install stored a release")
	}
	if err := (Request{Kind: Rollback, Namespace: "a", Release: "b", Revision: 1, CreateNamespace: true}).Validate(); err == nil {
		t.Fatal("create namespace outside an install")
	}
}

func TestPreviewFallsBackOnAWholeRenderRefusal(t *testing.T) {
	for text, fallback := range map[string]bool{
		"unable to continue with install: ConfigMap \"web\" exists":                     true,
		"unable to build kubernetes objects from release manifest: no matches for kind": true,
		"template: web/templates/cm.yaml:3: function \"oops\" not defined":              false,
	} {
		if refusedObjects(errors.New(text)) != fallback {
			t.Errorf("%q: fallback %v", text, !fallback)
		}
	}
	// Scout's writes through the SDK own their fields as the Helm CLI does.
	if kube.ManagedFieldsManager != "helm" {
		t.Fatalf("field manager %q", kube.ManagedFieldsManager)
	}
}

// installClient is a fake cluster: namespace "apps" missing, the CRD
// widgets.example.com present, ConfigMap "taken" another release's.
func installClient(t *testing.T) (*dynamicfake.FakeDynamicClient, meta.RESTMapper, *[]string) {
	mapper := meta.NewDefaultRESTMapper(nil)
	mapper.Add(schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}, meta.RESTScopeNamespace)
	mapper.Add(schema.GroupVersionKind{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "RoleBinding"}, meta.RESTScopeNamespace)
	mapper.Add(schema.GroupVersionKind{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "Role"}, meta.RESTScopeNamespace)
	taken := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": "taken", "namespace": "data", "annotations": map[string]any{"meta.helm.sh/release-name": "other"}},
	}}
	// "half" has this release's annotations but not Helm's managed-by label:
	// Helm refuses to take it over.
	half := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": "half", "namespace": "data", "annotations": map[string]any{
			"meta.helm.sh/release-name": "web", "meta.helm.sh/release-namespace": "apps",
		}},
	}}
	widgets := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apiextensions.k8s.io/v1", "kind": "CustomResourceDefinition", "metadata": map[string]any{"name": "widgets.example.com"},
	}}
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Version: "v1", Resource: "configmaps"}: "ConfigMapList",
	}, taken, half, widgets)
	var created []string
	client.PrependReactor("create", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		create := action.(k8stesting.CreateActionImpl)
		created = append(created, create.GetResource().Resource+"/"+create.GetObject().(*unstructured.Unstructured).GetName())
		return true, nil, nil
	})
	// Dry-run server-side applies (definitions, hook objects applied over):
	// recorded as "apply:<resource>/<name>"; gadgets conflicts with another owner.
	client.PrependReactor("patch", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		patch := action.(k8stesting.PatchActionImpl)
		created = append(created, "apply:"+patch.GetResource().Resource+"/"+patch.GetName())
		if patch.GetName() == "conflicted.example.com" {
			return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "customresourcedefinitions"}, patch.GetName(), errors.New("field owned by another manager"))
		}
		return true, &unstructured.Unstructured{}, nil
	})
	client.PrependReactor("get", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, "apps")
	})
	return client, mapper, &created
}

func TestCheckInstall(t *testing.T) {
	client, mapper, created := installClient(t)
	crds, _ := helm.ParseCRDs([]string{
		"apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata: {name: widgets.example.com}\nspec: {group: example.com, names: {kind: Widget, plural: widgets}, scope: Namespaced, versions: [{name: v1}]}\n",
		"apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata: {name: gadgets.example.com}\nspec: {group: example.com, names: {kind: Gadget, plural: gadgets}, scope: Namespaced, versions: [{name: v1}]}\n",
		"apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata: {name: conflicted.example.com}\nspec: {group: example.com, names: {kind: Conflicted, plural: conflicted}, scope: Namespaced, versions: [{name: v1}]}\n",
	})
	manifest := strings.Join([]string{
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: web}",
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: taken, namespace: data}",
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: fresh, namespace: data}",
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: half, namespace: data}",
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {generateName: run-, namespace: data}",
		"apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: data}",
		"apiVersion: rbac.authorization.k8s.io/v1\nkind: Role\nmetadata: {name: reader, namespace: data}",
		"apiVersion: rbac.authorization.k8s.io/v1\nkind: RoleBinding\nmetadata: {name: readers, namespace: data}\nroleRef: {kind: Role, name: reader}",
	}, "\n---\n")
	check, err := checkInstall(t.Context(), client, mapper, InstallTarget{
		Namespace: "apps", Release: "web", Manifest: manifest, CRDs: crds, CreateNamespace: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !check.NamespaceMissing || len(check.Refused) != 3 || !strings.Contains(check.Refused[0], "conflicted.example.com: ") ||
		!strings.Contains(check.Refused[1], "ConfigMap taken: exists and is not this release's") || !strings.Contains(check.Refused[2], "ConfigMap half: exists") {
		t.Fatalf("refused %v", check.Refused)
	}
	notes := strings.Join(check.Notes, "\n")
	for _, want := range []string{
		"Namespace apps is created first", "widgets.example.com exists: the chart's definition is applied over it",
		"gadgets.example.com is created first, for the whole cluster",
		"Widget objects are checked by permission only", "RoleBinding readers is checked once Role reader",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("note missing: %s\n%s", want, notes)
		}
	}
	// Dry runs: the namespace created, the CRDs applied (existing or not), the
	// fresh ConfigMap and the Role created; nothing in the missing namespace,
	// no custom resource, no binding, no object named anew each time.
	want := "namespaces/apps,apply:customresourcedefinitions/widgets.example.com,apply:customresourcedefinitions/gadgets.example.com," +
		"apply:customresourcedefinitions/conflicted.example.com,configmaps/fresh,roles/reader"
	if got := strings.Join(*created, ","); got != want {
		t.Fatalf("dry runs %s", got)
	}

	// A hook object that exists and that its hook does not replace is applied
	// over, as Helm does, whoever owns it.
	client, mapper, created = installClient(t)
	check, err = checkInstall(t.Context(), client, mapper, InstallTarget{Namespace: "apps", Release: "web", CreateNamespace: true, Hooks: []helm.Hook{
		{Events: []string{"post-install"}, DeletePolicies: []string{"hook-succeeded"}, Manifest: "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: taken, namespace: data}\n"},
	}})
	if err != nil || len(check.Refused) != 0 || strings.Join(*created, ",") != "namespaces/apps,apply:configmaps/taken" {
		t.Fatalf("%+v %v %v", check, err, *created)
	}

	// A List is checked as its items, as Helm creates them.
	client, mapper, created = installClient(t)
	list := "apiVersion: v1\nkind: List\nmetadata: {name: per-replica}\nitems:\n" +
		"- {apiVersion: v1, kind: ConfigMap, metadata: {name: one, namespace: data}}\n" +
		"- {apiVersion: v1, kind: ConfigMap, metadata: {name: two, namespace: data}}\n"
	check, err = checkInstall(t.Context(), client, mapper, InstallTarget{Namespace: "apps", Release: "web", Manifest: list, CreateNamespace: true})
	if err != nil || len(check.Refused) != 0 || strings.Join(*created, ",") != "namespaces/apps,configmaps/one,configmaps/two" {
		t.Fatalf("%+v %v %v", check, err, *created)
	}

	// Without create namespace a missing namespace is a refusal.
	client, mapper, _ = installClient(t)
	check, err = checkInstall(t.Context(), client, mapper, InstallTarget{Namespace: "apps", Release: "web", Manifest: "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: web}\n"})
	if err != nil || len(check.Refused) != 1 || !strings.Contains(check.Refused[0], "does not exist; choose to create it") {
		t.Fatalf("%+v %v", check, err)
	}
}
