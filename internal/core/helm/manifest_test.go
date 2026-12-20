// manifest_test.go pins the split of a rendered manifest: objects in order
// with their "# Source" path and subchart, empty and comment-only documents
// skipped, a list's items in its place, nested subcharts named a/b.
package helm

import "testing"

const sampleManifest = `---
# Source: web/templates/svc.yaml
apiVersion: v1
kind: Service
metadata:
  name: web
---
# Source: web/charts/cache/templates/sts.yaml
apiVersion: apps/v1
kind: StatefulSet
metadata:
  name: web-cache
  namespace: data
---
# Source: web/charts/cache/charts/metrics/templates/cm.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: metrics
---
# Source: web/templates/empty.yaml
# nothing rendered
---
`

func TestSplitManifest(t *testing.T) {
	objects := SplitManifest(sampleManifest)
	if len(objects) != 3 {
		t.Fatalf("objects: %+v", objects)
	}
	want := []ManifestObject{
		{APIVersion: "v1", Kind: "Service", Name: "web", Source: "web/templates/svc.yaml"},
		{APIVersion: "apps/v1", Kind: "StatefulSet", Name: "web-cache", Namespace: "data", Source: "web/charts/cache/templates/sts.yaml", Subchart: "cache"},
		{APIVersion: "v1", Kind: "ConfigMap", Name: "metrics", Source: "web/charts/cache/charts/metrics/templates/cm.yaml", Subchart: "cache/metrics"},
	}
	for i := range want {
		if objects[i] != want[i] {
			t.Errorf("object %d: %+v, want %+v", i, objects[i], want[i])
		}
	}
}

// A List is no object: its items are, in its place, with its Source; an empty
// one is nothing.
func TestSplitManifest_Lists(t *testing.T) {
	manifest := "---\n# Source: am/templates/ingressperreplica.yaml\napiVersion: v1\nkind: List\nmetadata:\n  name: am-ingressperreplica\nitems:\n" +
		"  - apiVersion: networking.k8s.io/v1\n    kind: Ingress\n    metadata:\n      name: am-0\n      namespace: mon\n" +
		"  - apiVersion: networking.k8s.io/v1\n    kind: Ingress\n    metadata:\n      name: am-1\n      annotations:\n        helm.sh/resource-policy: keep\n" +
		"---\napiVersion: v1\nkind: List\nitems: []\n" +
		"---\napiVersion: v1\nkind: ConfigMapList\nitems:\n  - apiVersion: v1\n    kind: ConfigMap\n    metadata:\n      name: c\n"
	got := SplitManifest(manifest)
	want := []ManifestObject{
		{APIVersion: "networking.k8s.io/v1", Kind: "Ingress", Name: "am-0", Namespace: "mon", Source: "am/templates/ingressperreplica.yaml"},
		{APIVersion: "networking.k8s.io/v1", Kind: "Ingress", Name: "am-1", Source: "am/templates/ingressperreplica.yaml", Keep: true},
		{APIVersion: "v1", Kind: "ConfigMap", Name: "c"},
	}
	if len(got) != len(want) {
		t.Fatalf("objects: %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("object %d: %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestSubchartOf(t *testing.T) {
	for source, want := range map[string]string{
		"web/templates/charts/x.yaml":       "", // a "charts" directory inside templates is not a subchart
		"web/charts/redis/templates/x.yaml": "redis",
		"":                                  "",
	} {
		if got := SubchartOf(source); got != want {
			t.Errorf("%q: %q, want %q", source, got, want)
		}
	}
}
