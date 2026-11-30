// parentonly_test.go runs parent-only upgrades through the Helm SDK against
// an in-memory store and a fake cluster: the subchart objects and hooks of
// the previous revision come through under their old paths, twice in a row,
// the post-render annotation does not stay, and the parent takes the values.
package ops

import (
	"strings"
	"testing"
	"time"

	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
)

const parentTemplate = `apiVersion: v1
kind: ConfigMap
metadata:
  name: parent
data:
  message: {{ .Values.message | default "none" | quote }}
`

const subchartManifest = `---
# Source: parent/templates/cm.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: parent
data:
  message: "first"
---
# Source: parent/charts/one/templates/cm.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: one
data:
  greeting: hello
`

func parentRelease() *release.Release {
	now := time.Unix(1764000000, 0).UTC()
	return &release.Release{
		Name: "demo", Namespace: "apps", Version: 1,
		Info: &release.Info{FirstDeployed: now, LastDeployed: now, Status: rcommon.StatusDeployed},
		Chart: &chart.Chart{
			Metadata: &chart.Metadata{APIVersion: "v2", Name: "parent", Version: "0.1.0",
				Dependencies: []*chart.Dependency{{Name: "one", Alias: "one", Version: "0.2.0", Condition: "one.enabled", Enabled: true}}},
			Templates: []*common.File{{Name: "templates/cm.yaml", ModTime: now, Data: []byte(parentTemplate)}},
			Values:    map[string]any{"one": map[string]any{"enabled": true}},
		},
		Config:   map[string]any{"message": "first"},
		Manifest: subchartManifest,
		Hooks: []*release.Hook{{
			Name: "one-hook", Kind: "ConfigMap", Path: "parent/charts/one/templates/hook.yaml",
			Manifest: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: one-hook\n  annotations:\n    helm.sh/hook: post-upgrade\n",
			Events:   []release.HookEvent{release.HookPostUpgrade},
		}},
	}
}

func sources(manifest string) []string {
	var out []string
	for _, line := range strings.Split(manifest, "\n") {
		if strings.HasPrefix(line, sourcePrefix) {
			out = append(out, strings.TrimPrefix(line, sourcePrefix))
		}
	}
	return out
}

func TestSubchartDocumentsCarryTheirPaths(t *testing.T) {
	docs, err := subchartDocuments(parentRelease())
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 2 {
		t.Fatalf("docs %d: %v", len(docs), docs)
	}
	if !strings.Contains(docs[0], postRenderFilenameAnnotation) || !strings.Contains(docs[0], "parent/charts/one/templates/cm.yaml") ||
		strings.Contains(docs[0], sourcePrefix) {
		t.Fatalf("object: %s", docs[0])
	}
	if !strings.Contains(docs[1], "parent/charts/one/templates/hook.yaml") || !strings.Contains(docs[1], "helm.sh/hook") {
		t.Fatalf("hook: %s", docs[1])
	}
}

func TestSubchartDocumentsKeepCommentLinesInValues(t *testing.T) {
	rel := parentRelease()
	rel.Hooks = nil
	rel.Manifest = `---
# Source: parent/templates/charts/own.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: parents-own
---
# Source: parent/charts/one/templates/script.yaml
# another head comment
apiVersion: v1
kind: ConfigMap
metadata:
  name: one-script
data:
  init.sh: |
    #!/bin/sh
    # TYPE DATABASE USER
    echo ok
`
	docs, err := subchartDocuments(rel)
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 {
		t.Fatalf("the parent's templates/charts file is not a subchart's: %v", docs)
	}
	for _, want := range []string{"#!/bin/sh", "# TYPE DATABASE USER", "echo ok"} {
		if !strings.Contains(docs[0], want) {
			t.Fatalf("lost %q:\n%s", want, docs[0])
		}
	}
	if strings.Contains(docs[0], "another head comment") || strings.Contains(docs[0], sourcePrefix) {
		t.Fatalf("head comments stay:\n%s", docs[0])
	}
}

func TestUpgradeValuesKeepsTheSubchartTwice(t *testing.T) {
	cfg := fixture(t, parentRelease())
	for i, message := range []string{"second", "third"} {
		res, err := runWith(cfg, Request{Kind: UpgradeValues, Namespace: "apps", Release: "demo", Values: map[string]any{"message": message}})
		if err != nil {
			t.Fatalf("upgrade %d: %v", i, err)
		}
		if got := sources(res.Manifest); len(got) != 2 || got[0] != "parent/charts/one/templates/cm.yaml" || got[1] != "parent/templates/cm.yaml" {
			t.Fatalf("upgrade %d sources %v", i, got)
		}
		if strings.Contains(res.Manifest, postRenderFilenameAnnotation) {
			t.Fatalf("upgrade %d kept the post-render annotation", i)
		}
		if !strings.Contains(res.Manifest, `message: "`+message+`"`) {
			t.Fatalf("upgrade %d: parent not re-rendered:\n%s", i, res.Manifest)
		}
		// The carried-over object keeps its key order and style.
		if !strings.Contains(res.Manifest, "kind: ConfigMap\nmetadata:\n  name: one\ndata:\n  greeting: hello") {
			t.Fatalf("upgrade %d: subchart object reformatted:\n%s", i, res.Manifest)
		}
		last, _ := cfg.Releases.Last("demo")
		rel := last.(*release.Release)
		if len(rel.Hooks) != 1 || rel.Hooks[0].Path != "parent/charts/one/templates/hook.yaml" {
			t.Fatalf("upgrade %d hooks %+v", i, rel.Hooks)
		}
		if rel.Config["message"] != message {
			t.Fatalf("upgrade %d values %v", i, rel.Config)
		}
	}
}

func TestValidateDryRunOnlyForValues(t *testing.T) {
	if (Request{Kind: Rollback, Namespace: "a", Release: "b", Revision: 1, DryRun: true}).Validate() == nil {
		t.Fatal("dry-run rollback accepted")
	}
	if (Request{Kind: UpgradeValues, Namespace: "a", Release: "b", DryRun: true}).Validate() != nil {
		t.Fatal("dry-run values upgrade refused")
	}
}
