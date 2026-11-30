// install_test.go pins the checks before an install: a name is free only
// when no release of it is on record (an uninstalled one keeping its history
// and a pending one are not free; a refused read is an error, never "free"),
// the permission review asks what an install needs — the chart's own custom
// resources by their definition's group and plural, the namespace and the
// definitions when the install creates them — and a chart's crds/ are read.
package helm

import (
	"context"
	"errors"
	"strings"
	"testing"

	authorizationv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"
)

func TestInstallNameProblem(t *testing.T) {
	fixtures := []fixture{
		{namespace: "apps", name: "web", status: "deployed", revision: 1, record: recordFor(t, "web", "1.0.0", "deployed", "", 1)},
		{namespace: "apps", name: "old", status: "uninstalled", revision: 3, record: recordFor(t, "old", "1.0.0", "uninstalled", "", 3)},
		{namespace: "apps", name: "stuck", status: "pending-install", revision: 1, record: recordFor(t, "stuck", "1.0.0", "pending-install", "", 1)},
	}
	reader, meta := newTestReader(t, fixtures)
	for name, want := range map[string]string{"web": "already exists", "old": "keeps its history", "stuck": "pending-install", "new": ""} {
		got, err := reader.InstallNameProblem(context.Background(), "apps", name)
		if err != nil || (want == "" && got != "") || (want != "" && !strings.Contains(got, want)) {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
	meta.PrependReactor("list", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "", errors.New("no"))
	})
	if _, err := reader.InstallNameProblem(context.Background(), "apps", "new"); !apierrors.IsForbidden(err) {
		t.Fatalf("a refused read taken for a free name: %v", err)
	}
}

const widgetCRD = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.example.com
spec:
  group: example.com
  names: {kind: Widget, plural: widgets}
  scope: Namespaced
  versions: [{name: v1}, {name: v1beta1}]
`

func TestParseCRDs(t *testing.T) {
	crds, err := ParseCRDs([]string{widgetCRD + "---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: x}\n"})
	if err != nil || len(crds) != 1 {
		t.Fatalf("%+v %v", crds, err)
	}
	crd := crds[0]
	if crd.Plural != "widgets" || !crd.Namespaced || strings.Join(crd.APIVersions(), ",") != "example.com/v1,example.com/v1/Widget,example.com/v1beta1,example.com/v1beta1/Widget" {
		t.Fatalf("%+v %v", crd, crd.APIVersions())
	}
	if _, ok := CRDFor(crds, "example.com/v1", "Widget"); !ok {
		t.Fatal("CRDFor")
	}
}

func TestReviewInstall(t *testing.T) {
	reader, _ := newTestReader(t, nil)
	var asked []string
	asks := 0
	reviewsAnswer(t, reader, func(attrs *authorizationv1.ResourceAttributes) bool {
		asked = append(asked, attrs.Verb+" "+attrs.Group+"/"+attrs.Resource+"@"+attrs.Namespace)
		return attrs.Resource == "namespaces"
	}, &asks)
	crds, _ := ParseCRDs([]string{widgetCRD})
	manifest := "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c}\n---\napiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w}\n"
	hooks := []Hook{
		{Events: []string{"post-install"}, Manifest: "apiVersion: batch/v1\nkind: Job\nmetadata: {name: init}\n"},
		{Events: []string{"pre-upgrade"}, Manifest: "apiVersion: batch/v1\nkind: Job\nmetadata: {name: later}\n"},
	}
	denied, unknown := reader.ReviewInstall(context.Background(), InstallPlan{
		Namespace: "apps", Manifest: manifest, Hooks: hooks, CRDs: crds, CreateNamespace: true,
	})
	all := strings.Join(asked, ";")
	for _, want := range []string{
		"create /configmaps@apps", "patch /configmaps@apps", "watch /configmaps@apps",
		"create example.com/widgets@apps", "create batch/jobs@apps", "delete batch/jobs@apps",
		"patch batch/jobs@apps", "create /secrets@apps", "create /namespaces@", "patch /namespaces@",
		"create apiextensions.k8s.io/customresourcedefinitions@", "patch apiextensions.k8s.io/customresourcedefinitions@",
		"watch apiextensions.k8s.io/customresourcedefinitions@",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("not asked: %s (asked %s)", want, all)
		}
	}
	if len(denied) != 2 || denied[0].Resource != "namespaces" || denied[1].Resource != "namespaces" || unknown {
		t.Fatalf("denied %+v unknown %v", denied, unknown)
	}
}
