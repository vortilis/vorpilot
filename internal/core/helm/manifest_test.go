// manifest_test.go pins the split of a rendered manifest: objects in order
// with their "# Source" path and subchart, empty and comment-only documents
// skipped, nested subcharts named a/b.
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
