// manifest_diff_test.go: what an operation deletes, as the Helm SDK decides
// it. The upgrade base (last deployed, or the newest deployed before a failed
// last, none while pending). An upgrade or a rollback: a new API version is
// not a delete; the live object's keep counts, the manifest's alone does
// not; a gone object is not listed; an unreadable one is, with nothing
// counted. An uninstall: the manifest's keep counts, the live one does not;
// gone and foreign objects are not listed. The cascade: a CRD's objects
// (exact, at least, unknown on a 404), a namespace's pods and claims, a
// claim's volume through its volume, its StorageClass or neither. An upgrade
// after a failed one starts from the deployed revision; the rollback and
// uninstall plans carry their deletes; applying a new API version asks no
// delete. And the defaults a new chart version changes for values the user
// does not set.
package helm

import (
	"context"
	"errors"
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	metadatafake "k8s.io/client-go/metadata/fake"
	k8stesting "k8s.io/client-go/testing"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// live is a live object's metadata.
func live(apiVersion, kind, namespace, name string, annotations, labels map[string]string) *metav1.PartialObjectMetadata {
	return &metav1.PartialObjectMetadata{
		TypeMeta:   metav1.TypeMeta{APIVersion: apiVersion, Kind: kind},
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, Annotations: annotations, Labels: labels},
	}
}

// helmOwned are the labels and annotations Helm stamps on release web in apps.
func helmOwned() (map[string]string, map[string]string) {
	return map[string]string{annotationReleaseName: "web", annotationReleaseNSValue: "apps"},
		map[string]string{labelManagedBy: managedByHelm}
}

// diffReader is a reader over live objects (metadata) and core objects.
func diffReader(t *testing.T, objects []runtime.Object, core ...runtime.Object) (*Reader, *metadatafake.FakeMetadataClient, *kubefake.Clientset) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := metav1.AddMetaToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	meta := metadatafake.NewSimpleMetadataClient(scheme, objects...)
	coreClient := kubefake.NewClientset(core...)
	return newReader("c1", meta, coreClient, nil, fakeResolver{}, nil), meta, coreClient
}

// names are the removals' "Kind ns/name".
func names(removed []*scoutv1.HelmRemovedObject) []string {
	var out []string
	for _, r := range removed {
		out = append(out, r.Resource.Kind+" "+r.Resource.Namespace+"/"+r.Resource.Name)
	}
	return out
}

const (
	crdDoc   = "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata:\n  name: widgets.example.com\n"
	nsDoc    = "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: extra\n"
	depOld   = "apiVersion: apps/v1beta2\nkind: Deployment\nmetadata:\n  name: api\n"
	depNew   = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: api\n"
	keepNote = "  annotations:\n    helm.sh/resource-policy: keep\n"
)

func configMap(name string) string {
	return "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: " + name + "\n"
}

func TestRemovals_Upgrade(t *testing.T) {
	keep := map[string]string{ResourcePolicyAnnotation: ResourcePolicyKeep}
	objects := []runtime.Object{
		live("v1", "ConfigMap", "apps", "kept-live", keep, nil),
		live("v1", "ConfigMap", "apps", "kept-in-manifest", nil, nil),
		live("apiextensions.k8s.io/v1", "CustomResourceDefinition", "", "widgets.example.com", nil, nil),
		live("example.com/v1", "Widget", "a", "w1", nil, nil),
		live("example.com/v1", "Widget", "b", "w2", nil, nil),
		live("example.com/v1", "Widget", "b", "w3", nil, nil),
		live("v1", "Namespace", "", "extra", nil, nil),
		live("v1", "Pod", "extra", "p1", nil, nil),
		live("v1", "Pod", "extra", "p2", nil, nil),
	}
	r, _, _ := diffReader(t, objects)
	base := SplitManifest(depOld + "---\n" + configMap("kept-live") + "---\n" + configMap("kept-in-manifest") + keepNote +
		"---\n" + configMap("gone") + "---\n" + crdDoc + "---\n" + nsDoc)
	target := SplitManifest(depNew)
	removed := r.Removals(context.Background(), "apps", base, target)
	want := []string{"ConfigMap apps/kept-in-manifest", "CustomResourceDefinition /widgets.example.com", "Namespace /extra"}
	if got := names(removed); !reflect.DeepEqual(got, want) {
		t.Fatalf("removed %v, want %v: a new API version, a live keep and a gone object are not deleted", got, want)
	}
	if crd := removed[1]; crd.CrdObjects != 3 || crd.CrdObjectsAtLeast || crd.CrdObjectsUnknown {
		t.Fatalf("crd: %+v", crd)
	}
	if ns := removed[2]; ns.NamespacePods != 2 || ns.NamespacePvcs != 0 || ns.NamespaceUnknown || ns.ReleaseNamespace {
		t.Fatalf("namespace: %+v", ns)
	}
}

func TestRemovals_UnreadableCountsNothing(t *testing.T) {
	r, meta, _ := diffReader(t, []runtime.Object{live("apiextensions.k8s.io/v1", "CustomResourceDefinition", "", "widgets.example.com", nil, nil)})
	meta.PrependReactor("get", "customresourcedefinitions", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "customresourcedefinitions"}, "", errors.New("no"))
	})
	removed := r.Removals(context.Background(), "apps", SplitManifest(crdDoc), nil)
	if len(removed) != 1 || !removed[0].Unreadable || removed[0].CrdObjects != 0 || removed[0].CrdObjectsUnknown {
		t.Fatalf("removed: %+v", removed)
	}
}

// An API that serves no metadata-only answer (406) is read whole, as Helm
// reads it: its keep counts, and it is not listed as unreadable.
func TestRemovals_NotAcceptableIsReadWhole(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := metav1.AddMetaToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	meta := metadatafake.NewSimpleMetadataClient(scheme)
	meta.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, &apierrors.StatusError{ErrStatus: metav1.Status{
			Status: metav1.StatusFailure, Code: 406, Reason: metav1.StatusReasonNotAcceptable,
		}}
	})
	whole := func(name string, annotations map[string]string) *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetAPIVersion("v1")
		u.SetKind("ConfigMap")
		u.SetNamespace("apps")
		u.SetName(name)
		u.SetAnnotations(annotations)
		return u
	}
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{{Version: "v1", Resource: "configmaps"}: "ConfigMapList"},
		whole("kept", map[string]string{ResourcePolicyAnnotation: ResourcePolicyKeep}), whole("plain", nil))
	r := newReader("c1", meta, kubefake.NewClientset(), dyn, fakeResolver{}, nil)
	removed := r.Removals(context.Background(), "apps", SplitManifest(configMap("kept")+"---\n"+configMap("plain")), nil)
	if len(removed) != 1 || removed[0].Resource.Name != "plain" || removed[0].Unreadable {
		t.Fatalf("removed %+v", removed)
	}
}

func TestUninstallRemovals(t *testing.T) {
	annotations, labels := helmOwned()
	liveKeep := map[string]string{ResourcePolicyAnnotation: ResourcePolicyKeep}
	for k, v := range annotations {
		liveKeep[k] = v
	}
	objects := []runtime.Object{
		live("apiextensions.k8s.io/v1", "CustomResourceDefinition", "", "widgets.example.com", liveKeep, labels),
		live("example.com/v1", "Widget", "a", "w1", nil, nil),
		live("v1", "Namespace", "", "extra", nil, nil), // not the release's
	}
	r, meta, _ := diffReader(t, objects)
	manifest := SplitManifest(crdDoc + "---\n" + nsDoc + "---\n" + configMap("plain") + "---\n" + configMap("kept") + keepNote)
	removed := r.UninstallRemovals(context.Background(), "web", "apps", manifest)
	want := []string{"CustomResourceDefinition /widgets.example.com", "ConfigMap apps/plain"}
	if got := names(removed); !reflect.DeepEqual(got, want) {
		t.Fatalf("removed %v, want %v: the manifest's keep counts, the live one not; a foreign object stays", got, want)
	}
	if removed[0].CrdObjects != 1 {
		t.Fatalf("crd: %+v", removed[0])
	}
	for _, action := range meta.Actions() {
		if action.GetVerb() == "get" && action.GetResource().Resource == "configmaps" {
			t.Fatal("an object without a cascade was read live")
		}
	}
}

func TestCascade_CRDCount(t *testing.T) {
	objects := []runtime.Object{live("example.com/v1", "Widget", "a", "w1", nil, nil)}
	r, meta, _ := diffReader(t, objects)
	count, atLeast, err := r.countCRDObjects(context.Background(), "widgets.example.com")
	if count != 1 || atLeast || err != nil {
		t.Fatalf("count %d atLeast %v err %v", count, atLeast, err)
	}
	// page is a page of n widgets as the fake metadata client takes it (the
	// fake ignores the limit: the reactor answers each call as the server would).
	page := func(n int, remaining *int64) *metav1.List {
		list := &metav1.List{ListMeta: metav1.ListMeta{Continue: "more", RemainingItemCount: remaining}}
		for range n {
			list.Items = append(list.Items, runtime.RawExtension{Object: live("example.com/v1", "Widget", "a", "w", nil, nil)})
		}
		return list
	}
	calls := 0
	meta.PrependReactor("list", "widgets", func(k8stesting.Action) (bool, runtime.Object, error) {
		calls++
		if calls == 1 {
			return true, page(1, nil), nil
		}
		return true, page(cascadeListLimit, nil), nil
	})
	if count, atLeast, _ := r.countCRDObjects(context.Background(), "widgets.example.com"); count != 500 || !atLeast || calls != 2 {
		t.Fatalf("no remainingItemCount: %d %v after %d lists", count, atLeast, calls)
	}
	remaining, calls := int64(541), 0
	meta.PrependReactor("list", "widgets", func(k8stesting.Action) (bool, runtime.Object, error) {
		calls++
		return true, page(1, &remaining), nil
	})
	if count, atLeast, _ := r.countCRDObjects(context.Background(), "widgets.example.com"); count != 542 || atLeast || calls != 1 {
		t.Fatalf("with remainingItemCount: %d %v after %d lists", count, atLeast, calls)
	}
	meta.PrependReactor("list", "widgets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: "widgets"}, "")
	})
	if _, _, err := r.countCRDObjects(context.Background(), "widgets.example.com"); err == nil {
		t.Fatal("a 404 on a CRD that is there is unknown, not 0")
	}
}

func TestCascade_VolumeLoss(t *testing.T) {
	deleteClass, retainClass := "fast", "kept"
	retain := corev1.PersistentVolumeReclaimRetain
	claim := func(name, volume string, class *string) *corev1.PersistentVolumeClaim {
		return &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: name},
			Spec: corev1.PersistentVolumeClaimSpec{VolumeName: volume, StorageClassName: class}}
	}
	core := []runtime.Object{
		claim("by-volume", "pv-delete", nil),
		&corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "pv-delete"},
			Spec: corev1.PersistentVolumeSpec{PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimDelete}},
		claim("by-class", "pv-hidden", &deleteClass),
		claim("by-class-retain", "pv-hidden", &retainClass),
		claim("unbound", "", nil),
		claim("no-class", "pv-hidden", nil),
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: deleteClass}},
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: retainClass}, ReclaimPolicy: &retain},
	}
	r, _, coreClient := diffReader(t, nil, core...)
	coreClient.PrependReactor("get", "persistentvolumes", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.(k8stesting.GetAction).GetName() == "pv-hidden" {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "persistentvolumes"}, "", errors.New("no"))
		}
		return false, nil, nil
	})
	for name, want := range map[string]scoutv1.HelmVolumeLoss{
		"by-volume":       scoutv1.HelmVolumeLoss_HELM_VOLUME_LOSS_DELETES,
		"by-class":        scoutv1.HelmVolumeLoss_HELM_VOLUME_LOSS_DELETES, // an unset policy is Delete
		"by-class-retain": scoutv1.HelmVolumeLoss_HELM_VOLUME_LOSS_UNSPECIFIED,
		"unbound":         scoutv1.HelmVolumeLoss_HELM_VOLUME_LOSS_UNSPECIFIED,
		"no-class":        scoutv1.HelmVolumeLoss_HELM_VOLUME_LOSS_MAY_DELETE,
		"missing":         scoutv1.HelmVolumeLoss_HELM_VOLUME_LOSS_MAY_DELETE,
	} {
		if got := r.volumeLoss(context.Background(), "apps", name); got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}

func TestUpgradeBase(t *testing.T) {
	rev := func(status string, revision int) fixture {
		return fixture{namespace: "apps", name: "web", status: status, revision: revision,
			record: recordFor(t, "web", "1.0.0", status, configMap("v"+status), revision)}
	}
	cases := []struct {
		name     string
		history  []fixture
		want     int
		wantNone bool
	}{
		{"last deployed", []fixture{rev("superseded", 1), rev("deployed", 2)}, 2, false},
		{"last failed, deployed before", []fixture{rev("deployed", 1), rev("failed", 2)}, 1, false},
		{"none deployed, last failed", []fixture{rev("superseded", 1), rev("failed", 2)}, 2, false},
		{"last pending", []fixture{rev("deployed", 1), rev("pending-upgrade", 2)}, 0, true},
	}
	for _, tc := range cases {
		r, _ := newTestReader(t, tc.history)
		base, err := r.UpgradeBase(context.Background(), "apps", "web")
		if err != nil {
			t.Fatal(err)
		}
		if base.OK() == tc.wantNone || base.Revision != tc.want || base.LastRevision != 2 {
			t.Errorf("%s: %+v", tc.name, base)
		}
	}
}

// A mapping starts from the upgrade base, or from a pending latest, which has
// none.
func TestMapBase(t *testing.T) {
	rev := func(status string, revision int) fixture {
		return fixture{namespace: "apps", name: "web", status: status, revision: revision,
			record: recordFor(t, "web", "1.0.0", status, configMap("v"+status), revision)}
	}
	for _, tc := range []struct {
		history []fixture
		want    int
	}{
		{[]fixture{rev("deployed", 1), rev("pending-upgrade", 2)}, 2},
		{[]fixture{rev("deployed", 1), rev("failed", 2)}, 1},
	} {
		r, _ := newTestReader(t, tc.history)
		base, err := r.MapBase(context.Background(), "apps", "web")
		if err != nil || !base.OK() || base.Revision != tc.want || base.Release.Version != tc.want {
			t.Errorf("history ending %s: base %+v err %v", tc.history[1].status, base, err)
		}
	}
}

// A failed upgrade that dropped the CRD does not hide it: the next upgrade
// starts from the deployed revision, which still has it.
func TestUpgradeRemovals_FromTheDeployedRevision(t *testing.T) {
	history := []fixture{
		{namespace: "apps", name: "web", status: "deployed", revision: 1, record: recordFor(t, "web", "1.0.0", "deployed", configMap("a")+"---\n"+crdDoc, 1)},
		{namespace: "apps", name: "web", status: "failed", revision: 2, record: recordFor(t, "web", "1.1.0", "failed", configMap("a"), 2)},
	}
	r, meta := newTestReader(t, history)
	if err := meta.Tracker().Add(live("apiextensions.k8s.io/v1", "CustomResourceDefinition", "", "widgets.example.com", nil, nil)); err != nil {
		t.Fatal(err)
	}
	base, current, err := r.UpgradeBaseOrLatest(context.Background(), "apps", "web")
	if err != nil || base.Revision != 1 || current.Version != 1 {
		t.Fatalf("base %+v current %v err %v", base, current, err)
	}
	removed := r.UpgradeRemovals(context.Background(), "apps", base, configMap("a"))
	if got := names(removed); !reflect.DeepEqual(got, []string{"CustomResourceDefinition /widgets.example.com"}) {
		t.Fatalf("removed %v", got)
	}
}

// A rollback's and an uninstall's plans say what they delete.
func TestPlan_RemovedObjects(t *testing.T) {
	history := []fixture{
		{namespace: "apps", name: "web", status: "superseded", revision: 1, record: recordFor(t, "web", "1.0.0", "superseded", configMap("a"), 1)},
		{namespace: "apps", name: "web", status: "deployed", revision: 2, record: recordFor(t, "web", "1.1.0", "deployed", configMap("a")+"---\n"+crdDoc, 2)},
	}
	annotations, labels := helmOwned()
	r, meta := newTestReader(t, history)
	if err := meta.Tracker().Add(live("apiextensions.k8s.io/v1", "CustomResourceDefinition", "", "widgets.example.com", annotations, labels)); err != nil {
		t.Fatal(err)
	}
	rollback, err := r.Plan(context.Background(), "apps", "web", scoutv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(rollback.RemovedObjects); !reflect.DeepEqual(got, []string{"CustomResourceDefinition /widgets.example.com"}) {
		t.Fatalf("rollback removes %v", got)
	}
	uninstall, err := r.Plan(context.Background(), "apps", "web", scoutv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(uninstall.RemovedObjects); !reflect.DeepEqual(got, []string{"ConfigMap apps/a", "CustomResourceDefinition /widgets.example.com"}) {
		t.Fatalf("uninstall removes %v", got)
	}
}

// A new API version updates the object: applying it needs no delete.
func TestApplyNeeds_NewAPIVersionIsNoDelete(t *testing.T) {
	r, _, _ := diffReader(t, nil)
	for _, need := range r.applyNeeds(context.Background(), SplitManifest(depNew), SplitManifest(depOld), "apps") {
		if need.verb == "delete" {
			t.Fatalf("asked %+v", need)
		}
	}
}

func TestChangedDefaults(t *testing.T) {
	oldDefaults := map[string]any{
		"crds":      map[string]any{"enabled": true},
		"image":     map[string]any{"tag": "1.0"},
		"replicas":  1,
		"podLabels": map[string]any{"prometheus.io/scrape": "true"},
		"dropped":   "x",
		"nulled":    "y",
		"set":       map[string]any{"by": "chart"},
	}
	newDefaults := map[string]any{
		"crds":      map[string]any{"enabled": false},
		"image":     map[string]any{"tag": "2.0"},
		"replicas":  1,
		"podLabels": map[string]any{"prometheus.io/scrape": "false"},
		"added":     true,
		"nulled":    nil,
		"set":       map[string]any{"by": "other"},
	}
	user := map[string]any{"image": map[string]any{"tag": "1.5"}, "set": "replaced"}
	changes, more := ChangedDefaults(user, oldDefaults, newDefaults)
	want := []ChangedDefault{
		{Path: "added", From: "", To: "true"},
		{Path: "crds.enabled", From: "true", To: "false"},
		{Path: "dropped", From: `"x"`, To: ""},
		{Path: "nulled", From: `"y"`, To: "null"},
		{Path: `podLabels."prometheus.io/scrape"`, From: `"true"`, To: `"false"`},
	}
	if !reflect.DeepEqual(changes, want) || more != 0 {
		t.Fatalf("changes %+v more %d, want %+v: switches first; the user's path and a scalar ancestor left out", changes, more, want)
	}

	many := map[string]any{}
	for i := range maxChangedDefaults + 3 {
		many[string(rune('a'+i%26))+string(rune('a'+i/26))] = i
	}
	if changes, more := ChangedDefaults(nil, nil, many); len(changes) != maxChangedDefaults || more != 3 {
		t.Fatalf("bounded: %d listed, %d more", len(changes), more)
	}
}
