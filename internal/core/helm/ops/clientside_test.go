// clientside_test.go pins the preview's dry run of a client-side applied
// release against what Helm 4's upgrade sends: a probe whose handler the new
// chart replaces loses the old one (the refusal a server-side apply gave); the
// patch is three-way from the base's object, so a field the base and the new
// object drop goes and one only the live object has stays; an object the base
// lacks is adopted with the new object as its original, so nothing of the
// live one is removed (a bound PVC's volumeName, a probe handler); a missing
// object is a dry-run create; a custom resource and a v1beta1 CRD get a JSON
// merge patch, a v1 CRD a strategic one; neither the create nor the patch
// names a field validation directive; a refused read is reported per object;
// a base that is a List counts by its items.
package ops

import (
	"errors"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/yaml"
)

// gatewayDeployment is a Deployment whose container probes with handler.
func gatewayDeployment(handler string) string {
	return `apiVersion: apps/v1
kind: Deployment
metadata:
  name: gateway
spec:
  selector:
    matchLabels: {app: gateway}
  template:
    metadata:
      labels: {app: gateway}
    spec:
      containers:
      - name: gateway
        image: example/gateway:1
        livenessProbe:
` + handler
}

const (
	tcpHandler  = "          tcpSocket: {port: 50054}\n"
	httpHandler = "          httpGet: {path: /healthz, port: 8081}\n"
)

// configMap is a ConfigMap "settings" with data.
func configMap(data string) string {
	return "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\ndata: " + data + "\n"
}

// sentPatch is one patch the fake saw.
type sentPatch struct {
	resource string
	kind     types.PatchType
	body     string
	opts     metav1.PatchOptions
}

// clientSideFake serves the live objects given as manifests (in namespace
// apps), records the patches and the dry-run creates.
func clientSideFake(t *testing.T, live ...string) (*dynamicfake.FakeDynamicClient, meta.RESTMapper, *[]sentPatch, *[]metav1.CreateOptions) {
	t.Helper()
	mapper := meta.NewDefaultRESTMapper(nil)
	mapper.Add(schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"}, meta.RESTScopeNamespace)
	mapper.Add(schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}, meta.RESTScopeNamespace)
	mapper.Add(schema.GroupVersionKind{Version: "v1", Kind: "PersistentVolumeClaim"}, meta.RESTScopeNamespace)
	mapper.Add(schema.GroupVersionKind{Group: "example.com", Version: "v1", Kind: "Widget"}, meta.RESTScopeNamespace)
	var objects []runtime.Object
	for _, manifest := range live {
		var fields map[string]any
		if err := yaml.Unmarshal([]byte(manifest), &fields); err != nil {
			t.Fatal(err)
		}
		object := &unstructured.Unstructured{Object: fields}
		object.SetNamespace("apps")
		objects = append(objects, object)
	}
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Group: "apps", Version: "v1", Resource: "deployments"}:    "DeploymentList",
		{Version: "v1", Resource: "configmaps"}:                    "ConfigMapList",
		{Version: "v1", Resource: "persistentvolumeclaims"}:        "PersistentVolumeClaimList",
		{Group: "example.com", Version: "v1", Resource: "widgets"}: "WidgetList",
	}, objects...)
	patches, creates := &[]sentPatch{}, &[]metav1.CreateOptions{}
	client.PrependReactor("patch", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		patch := action.(k8stesting.PatchActionImpl)
		*patches = append(*patches, sentPatch{patch.GetResource().Resource, patch.GetPatchType(), string(patch.GetPatch()), patch.PatchOptions})
		return true, nil, nil
	})
	client.PrependReactor("create", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		*creates = append(*creates, action.(k8stesting.CreateActionImpl).CreateOptions)
		return true, nil, nil
	})
	return client, mapper, patches, creates
}

// onePatch runs a client-side dry run and returns its only patch.
func onePatch(t *testing.T, base, manifest string, live ...string) sentPatch {
	t.Helper()
	client, mapper, patches, _ := clientSideFake(t, live...)
	refused, err := dryRunApply(t.Context(), client, mapper, "apps", base, manifest, nil, false)
	if err != nil || len(refused) != 0 {
		t.Fatalf("refused %v err %v", refused, err)
	}
	if len(*patches) != 1 {
		t.Fatalf("patches %+v", *patches)
	}
	return (*patches)[0]
}

// The case of the issue: the new chart probes with httpGet where the base and
// the live object use tcpSocket. Helm's patch drops tcpSocket; a server-side
// apply kept it, and the API server refused two handlers.
func TestDryRunApply_ClientSideReplacedProbeHandler(t *testing.T) {
	sent := onePatch(t, gatewayDeployment(tcpHandler), gatewayDeployment(httpHandler), gatewayDeployment(tcpHandler))
	if sent.kind != types.StrategicMergePatchType {
		t.Errorf("patch type %s", sent.kind)
	}
	for _, want := range []string{`"tcpSocket":null`, `"httpGet":{"path":"/healthz","port":8081}`, `"name":"gateway"`} {
		if !strings.Contains(sent.body, want) {
			t.Errorf("patch %s lacks %s", sent.body, want)
		}
	}
	opts := sent.opts
	if len(opts.DryRun) != 1 || opts.DryRun[0] != metav1.DryRunAll || opts.FieldManager != helmFieldManager || opts.Force != nil || opts.FieldValidation != "" {
		t.Errorf("options %+v", opts)
	}
}

// Three-way from the base: what the base had and the new object drops goes;
// what only the live object has (someone else's) stays.
func TestDryRunApply_ClientSideThreeWayFromTheBase(t *testing.T) {
	sent := onePatch(t, configMap("{a: '1', b: '2'}"), configMap("{a: '1'}"), configMap("{a: '1', b: '2', c: '3'}"))
	if !strings.Contains(sent.body, `"b":null`) || strings.Contains(sent.body, `"c"`) {
		t.Fatalf("patch %s", sent.body)
	}
}

// An object the base lacks is adopted: its original is the new object, so
// the patch only brings the live object to it and removes nothing — a bound
// PVC's volumeName stays (nothing is sent), a probe handler too.
func TestDryRunApply_ClientSideAdoptedObjectRemovesNothing(t *testing.T) {
	pvc := func(extra string) string {
		return "apiVersion: v1\nkind: PersistentVolumeClaim\nmetadata:\n  name: data\nspec:\n" +
			"  accessModes: [ReadWriteOnce]\n  resources: {requests: {storage: 1Gi}}\n" + extra
	}
	client, mapper, patches, _ := clientSideFake(t, pvc("  volumeName: pv-1\n  storageClassName: standard\n"))
	refused, err := dryRunApply(t.Context(), client, mapper, "apps", "", pvc(""), nil, false)
	if err != nil || len(refused) != 0 || len(*patches) != 0 {
		t.Fatalf("refused %v err %v patches %+v", refused, err, *patches)
	}
	sent := onePatch(t, "", gatewayDeployment(httpHandler), gatewayDeployment(tcpHandler))
	if strings.Contains(sent.body, `"tcpSocket":null`) || !strings.Contains(sent.body, `"httpGet"`) {
		t.Fatalf("patch %s", sent.body)
	}
}

// An object the cluster lacks is created, as Helm creates it: dryRun=All,
// Helm's field manager, no field validation directive.
func TestDryRunApply_ClientSideMissingObjectIsCreated(t *testing.T) {
	client, mapper, patches, creates := clientSideFake(t)
	refused, err := dryRunApply(t.Context(), client, mapper, "apps", "", configMap("{a: b}"), nil, false)
	if err != nil || len(refused) != 0 {
		t.Fatalf("refused %v err %v", refused, err)
	}
	if len(*creates) != 1 || len(*patches) != 0 {
		t.Fatalf("creates %+v patches %+v", *creates, *patches)
	}
	opts := (*creates)[0]
	if len(opts.DryRun) != 1 || opts.DryRun[0] != metav1.DryRunAll || opts.FieldManager != helmFieldManager || opts.FieldValidation != "" {
		t.Errorf("options %+v", opts)
	}
}

// A kind outside Kubernetes' own scheme gets a JSON merge patch from the
// base's object, as Helm sends it.
func TestDryRunApply_ClientSideCustomResourceMergePatch(t *testing.T) {
	widget := func(size string) string {
		return "apiVersion: example.com/v1\nkind: Widget\nmetadata:\n  name: w\nspec:\n  size: " + size + "\n"
	}
	sent := onePatch(t, widget("1"), widget("2"), widget("1"))
	if sent.kind != types.MergePatchType || sent.body != `{"spec":{"size":2}}` {
		t.Fatalf("patch %+v", sent)
	}
}

// CRDs: a v1 one is of Helm's native scheme (strategic merge), a v1beta1 one
// gets a JSON merge patch, as Helm's createPatch decides.
func TestClientSidePatch_CRDVersions(t *testing.T) {
	crd := map[string]any{"metadata": map[string]any{"name": "widgets.example.com"}, "spec": map[string]any{"group": "example.com"}}
	changed := map[string]any{"metadata": map[string]any{"name": "widgets.example.com"}, "spec": map[string]any{"group": "example.org"}}
	for version, want := range map[string]types.PatchType{"v1": types.StrategicMergePatchType, "v1beta1": types.MergePatchType} {
		gvk := schema.GroupVersionKind{Group: "apiextensions.k8s.io", Version: version, Kind: "CustomResourceDefinition"}
		_, kind, err := clientSidePatch(gvk, crd, changed, crd)
		if err != nil || kind != want {
			t.Errorf("%s: %s %v, want %s", version, kind, err, want)
		}
	}
}

// A read the API server refuses is reported for its object, as the upgrade
// would stop on it.
func TestDryRunApply_ClientSideRefusedRead(t *testing.T) {
	client, mapper, _, _ := clientSideFake(t)
	client.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "settings", errors.New("no get"))
	})
	refused, err := dryRunApply(t.Context(), client, mapper, "apps", "", configMap("{a: b}"), nil, false)
	if err != nil || len(refused) != 1 || !strings.HasPrefix(refused[0], "ConfigMap settings: ") || !strings.Contains(refused[0], "forbidden") {
		t.Fatalf("refused %v err %v", refused, err)
	}
}

// A base that is a List counts by its items: the item is the original.
func TestDryRunApply_ClientSideBaseList(t *testing.T) {
	base := "apiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  kind: ConfigMap\n  metadata:\n    name: settings\n  data: {a: '1', b: '2'}\n"
	sent := onePatch(t, base, configMap("{a: '1'}"), configMap("{a: '1', b: '2'}"))
	if !strings.Contains(sent.body, `"b":null`) {
		t.Fatalf("patch %s", sent.body)
	}
}

// An unchanged object sends nothing.
func TestDryRunApply_ClientSideUnchanged(t *testing.T) {
	client, mapper, patches, _ := clientSideFake(t, configMap("{a: old}"))
	if _, err := dryRunApply(t.Context(), client, mapper, "apps", configMap("{a: old}"), configMap("{a: old}"), nil, false); err != nil {
		t.Fatal(err)
	}
	if len(*patches) != 0 {
		t.Fatalf("an unchanged object sent %+v", *patches)
	}
}
