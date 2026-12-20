// mapapis_test.go: the mapping of a release's records. The replacement the
// API types name when served; a newer version of the replacement's group when
// it is not; the group's preferred serving version for a removal the types no
// longer carry; removal of a kind no version serves, its separator and Source
// comment with it. The rewrite keeps quotes, a trailing comment and a CR, and
// every other byte; JSON, an indented root and a List holding an unserved kind
// refuse; a failed discovery refuses. The unserved APIs of a manifest, the
// digest, and the discovery-backed Served (NotFound is not served, another
// error fails).
package mapapis

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery/cached/memory"
	fakediscovery "k8s.io/client-go/discovery/fake"
	k8stesting "k8s.io/client-go/testing"
)

// fakeServed serves the listed "group/version Kind"s; versions lists each
// group's versions, preferred first; failing groups fail.
type fakeServed struct {
	served   map[string]bool
	versions map[string][]string
	failing  map[string]bool
}

func (f fakeServed) Serves(gvk schema.GroupVersionKind) (bool, error) {
	if f.failing[gvk.Group] {
		return false, errors.New("discovery failed")
	}
	return f.served[gvk.GroupVersion().String()+" "+gvk.Kind], nil
}

func (f fakeServed) VersionsOf(group, kind string) ([]string, error) {
	if f.failing[group] {
		return nil, errors.New("discovery failed")
	}
	var out []string
	for _, version := range f.versions[group] {
		if ok, _ := f.Serves(schema.GroupVersionKind{Group: group, Version: version, Kind: kind}); ok {
			out = append(out, version)
		}
	}
	return out, nil
}

func cluster() fakeServed {
	return fakeServed{
		served: map[string]bool{
			"networking.k8s.io/v1 Ingress":               true,
			"apps/v1 Deployment":                         true,
			"autoscaling/v2 HorizontalPodAutoscaler":     true,
			"autoscaling/v1 HorizontalPodAutoscaler":     true,
			"policy/v1 PodDisruptionBudget":              true,
			"flowcontrol.apiserver.k8s.io/v1 FlowSchema": true,
			"v1 ConfigMap":                               true,
		},
		versions: map[string][]string{
			"autoscaling":                  {"v2", "v1"},
			"policy":                       {"v1"},
			"flowcontrol.apiserver.k8s.io": {"v1"},
			"apps":                         {"v1"},
			"":                             {"v1"},
		},
		failing: map[string]bool{},
	}
}

func TestMapManifest_Sources(t *testing.T) {
	manifest := "---\n# Source: web/templates/ingress.yaml\napiVersion: extensions/v1beta1\nkind: Ingress\nmetadata:\n  name: web\n" +
		"---\n# Source: web/templates/hpa.yaml\napiVersion: autoscaling/v2beta2\nkind: HorizontalPodAutoscaler\nmetadata:\n  name: web\n" +
		"---\n# Source: web/templates/fs.yaml\napiVersion: flowcontrol.apiserver.k8s.io/v1beta2\nkind: FlowSchema\nmetadata:\n  name: fs\n" +
		"---\n# Source: web/templates/psp.yaml\napiVersion: policy/v1beta1\nkind: PodSecurityPolicy\nmetadata:\n  name: psp\n" +
		"---\n# Source: web/templates/cm.yaml\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: kept\n"
	got, mappings, err := MapManifest(manifest, "", cluster())
	if err != nil {
		t.Fatal(err)
	}
	var moves []string
	for _, m := range mappings {
		moves = append(moves, m.Kind+" "+m.From+" -> "+m.To)
	}
	want := []string{
		"Ingress extensions/v1beta1 -> networking.k8s.io/v1",
		"HorizontalPodAutoscaler autoscaling/v2beta2 -> autoscaling/v2",
		"FlowSchema flowcontrol.apiserver.k8s.io/v1beta2 -> flowcontrol.apiserver.k8s.io/v1",
		"PodSecurityPolicy policy/v1beta1 -> ",
	}
	if !reflect.DeepEqual(moves, want) {
		t.Fatalf("moves %v, want %v", moves, want)
	}
	wantText := "---\n# Source: web/templates/ingress.yaml\napiVersion: networking.k8s.io/v1\nkind: Ingress\nmetadata:\n  name: web\n" +
		"---\n# Source: web/templates/hpa.yaml\napiVersion: autoscaling/v2\nkind: HorizontalPodAutoscaler\nmetadata:\n  name: web\n" +
		"---\n# Source: web/templates/fs.yaml\napiVersion: flowcontrol.apiserver.k8s.io/v1\nkind: FlowSchema\nmetadata:\n  name: fs\n" +
		"---\n# Source: web/templates/cm.yaml\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: kept\n"
	if got != wantText {
		t.Fatalf("manifest:\n%s\nwant:\n%s", got, wantText)
	}
}

func TestMapManifest_KeepsTheLine(t *testing.T) {
	manifest := "apiVersion: 'autoscaling/v2beta2'   # pinned\r\nkind: HorizontalPodAutoscaler\r\nmetadata:\r\n  name: web\r\n"
	got, _, err := MapManifest(manifest, "", cluster())
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(manifest, "autoscaling/v2beta2", "autoscaling/v2", 1); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got, _, _ := MapManifest("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n", "", cluster()); got != "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n" {
		t.Fatalf("a served document changed: %q", got)
	}
}

func TestMapManifest_Refuses(t *testing.T) {
	var unmappable *ErrUnmappable
	for name, manifest := range map[string]string{
		"json":     `{"apiVersion": "autoscaling/v2beta2", "kind": "HorizontalPodAutoscaler", "metadata": {"name": "web"}}`,
		"indented": "  apiVersion: autoscaling/v2beta2\n  kind: HorizontalPodAutoscaler\n  metadata:\n    name: web\n",
		"list":     "apiVersion: v1\nkind: List\nitems:\n- apiVersion: autoscaling/v2beta2\n  kind: HorizontalPodAutoscaler\n",
	} {
		if _, _, err := MapManifest(manifest, "", cluster()); !errors.As(err, &unmappable) {
			t.Errorf("%s: err %v", name, err)
		}
	}
	failing := cluster()
	failing.failing["autoscaling"] = true
	if _, _, err := MapManifest("apiVersion: autoscaling/v2beta2\nkind: HorizontalPodAutoscaler\n", "", failing); err == nil {
		t.Error("a failed discovery was guessed at")
	}
}

func TestUnservedAndDigest(t *testing.T) {
	manifest := "apiVersion: policy/v1beta1\nkind: PodSecurityPolicy\n---\napiVersion: autoscaling/v2beta2\nkind: HorizontalPodAutoscaler\n" +
		"---\napiVersion: autoscaling/v2beta2\nkind: HorizontalPodAutoscaler\n---\napiVersion: v1\nkind: ConfigMap\n"
	got, err := Unserved(manifest, cluster())
	if err != nil || !reflect.DeepEqual(got, []string{"autoscaling/v2beta2 HorizontalPodAutoscaler", "policy/v1beta1 PodSecurityPolicy"}) {
		t.Fatalf("unserved %v %v", got, err)
	}
	// A List is no kind of its own: its items are what is served or not.
	lists := "apiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  kind: ConfigMap\n" +
		"---\napiVersion: v1\nkind: List\nitems: []\n" +
		"---\napiVersion: v1\nkind: ConfigMapList\nitems:\n- apiVersion: policy/v1beta1\n  kind: PodSecurityPolicy\n"
	got, err = Unserved(lists, cluster())
	if err != nil || !reflect.DeepEqual(got, []string{"policy/v1beta1 PodSecurityPolicy"}) {
		t.Fatalf("lists: unserved %v %v", got, err)
	}
	if mapped, mappings, err := MapManifest("apiVersion: v1\nkind: List\nitems: []\n", "", cluster()); err != nil || len(mappings) != 0 || mapped == "" {
		t.Fatalf("an empty List is left as it is: %q %v %v", mapped, mappings, err)
	}
	a := Digest([]Mapping{{Kind: "HorizontalPodAutoscaler", Name: "web", From: "autoscaling/v2beta2", To: "autoscaling/v2"}})
	b := Digest([]Mapping{{Kind: "HorizontalPodAutoscaler", Name: "web", From: "autoscaling/v2beta2", To: "autoscaling/v1"}})
	if a == b || a != Digest([]Mapping{{Kind: "HorizontalPodAutoscaler", Name: "web", From: "autoscaling/v2beta2", To: "autoscaling/v2"}}) {
		t.Fatal("the digest must tell mappings apart, and be stable")
	}
}

func TestDiscovery(t *testing.T) {
	fake := &fakediscovery.FakeDiscovery{Fake: &k8stesting.Fake{}}
	fake.Resources = []*metav1.APIResourceList{
		{GroupVersion: "autoscaling/v2", APIResources: []metav1.APIResource{{Name: "horizontalpodautoscalers", Kind: "HorizontalPodAutoscaler"}}},
		{GroupVersion: "autoscaling/v1", APIResources: []metav1.APIResource{
			{Name: "horizontalpodautoscalers", Kind: "HorizontalPodAutoscaler"},
			{Name: "horizontalpodautoscalers/scale", Kind: "Scale"},
		}},
	}
	served := NewDiscovery(context.Background(), fake)
	if ok, _ := served.Serves(schema.GroupVersionKind{Group: "autoscaling", Version: "v1", Kind: "Scale"}); ok {
		t.Fatal("a subresource's kind is no object the group/version serves")
	}
	if ok, err := served.Serves(schema.GroupVersionKind{Group: "autoscaling", Version: "v2beta2", Kind: "HorizontalPodAutoscaler"}); ok || err != nil {
		t.Fatalf("an unserved group/version: %v %v", ok, err)
	}
	if ok, _ := served.Serves(schema.GroupVersionKind{Group: "autoscaling", Version: "v2", Kind: "HorizontalPodAutoscaler"}); !ok {
		t.Fatal("served kind")
	}
	versions, err := served.VersionsOf("autoscaling", "HorizontalPodAutoscaler")
	if err != nil || len(versions) != 2 {
		t.Fatalf("versions %v %v", versions, err)
	}
	broken := &fakediscovery.FakeDiscovery{Fake: &k8stesting.Fake{}}
	broken.PrependReactor("get", "resource", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("boom")
	})
	if _, err := NewDiscovery(context.Background(), broken).Serves(schema.GroupVersionKind{Group: "x", Version: "v1", Kind: "Y"}); err == nil {
		t.Fatal("a failing discovery must not read as not served")
	}
}

// A cached client answers an unserved group/version with its own "not found",
// not a NotFound status: still not served, not a failed discovery.
func TestDiscovery_CachedClient(t *testing.T) {
	fake := &fakediscovery.FakeDiscovery{Fake: &k8stesting.Fake{}}
	fake.Resources = []*metav1.APIResourceList{
		{GroupVersion: "autoscaling/v2", APIResources: []metav1.APIResource{{Name: "horizontalpodautoscalers", Kind: "HorizontalPodAutoscaler"}}},
	}
	served := NewDiscovery(context.Background(), memory.NewMemCacheClient(fake))
	ok, err := served.Serves(schema.GroupVersionKind{Group: "autoscaling", Version: "v2beta2", Kind: "HorizontalPodAutoscaler"})
	if ok || err != nil {
		t.Fatalf("an unserved group/version through a cache: %v %v", ok, err)
	}
}
