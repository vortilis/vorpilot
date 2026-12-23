// dryrun_test.go pins the preview's dry run of a server-side applied release
// (clientside_test.go: a client-side one): every manifest object goes out
// as a forced server-side apply with dryRun=All under Helm's field manager, in
// the release namespace when it names none, a list as its items, hook
// objects as dry-run creates (an existing one is fine when the hook replaces
// it), and refusals come back per object.
package ops

import (
	"errors"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	"vortilis.com/vorpilot/internal/core/helm"
)

func TestDryRunApply(t *testing.T) {
	mapper := meta.NewDefaultRESTMapper(nil)
	mapper.Add(schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}, meta.RESTScopeNamespace)
	mapper.Add(schema.GroupVersionKind{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "ClusterRole"}, meta.RESTScopeRoot)
	client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	var seen []string
	client.PrependReactor("patch", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		patch := action.(k8stesting.PatchActionImpl)
		if patch.GetPatchType() != types.ApplyPatchType {
			t.Errorf("patch type %s", patch.GetPatchType())
		}
		opts := patch.PatchOptions
		if len(opts.DryRun) != 1 || opts.DryRun[0] != metav1.DryRunAll || opts.FieldManager != helmFieldManager || opts.Force == nil || !*opts.Force {
			t.Errorf("options %+v", opts)
		}
		seen = append(seen, patch.GetResource().Resource+"@"+patch.GetNamespace())
		if patch.GetResource().Resource == "clusterroles" {
			return true, nil, errors.New("forbidden: cannot create clusterroles")
		}
		return true, nil, nil
	})
	manifest := `---
# Source: c/templates/cm.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: settings
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: reader
---
apiVersion: example.com/v1
kind: Widget
metadata:
  name: w
`
	refused, err := dryRunApply(t.Context(), client, mapper, "apps", "", manifest, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(seen, ",") != "configmaps@apps,clusterroles@" {
		t.Fatalf("seen %v", seen)
	}
	if len(refused) != 2 || !strings.Contains(refused[0], "ClusterRole reader: forbidden") || !strings.Contains(refused[1], "Widget w: the cluster does not serve") {
		t.Fatalf("refused %v", refused)
	}
}

// A List goes out as its items, as Helm applies it; an empty one sends nothing.
func TestDryRunApply_ListItems(t *testing.T) {
	mapper := meta.NewDefaultRESTMapper(nil)
	mapper.Add(schema.GroupVersionKind{Version: "v1", Kind: "Service"}, meta.RESTScopeNamespace)
	client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	var seen []string
	client.PrependReactor("patch", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		patch := action.(k8stesting.PatchActionImpl)
		seen = append(seen, patch.GetResource().Resource+"/"+patch.GetName()+"@"+patch.GetNamespace())
		return true, nil, nil
	})
	manifest := "apiVersion: v1\nkind: List\nmetadata:\n  name: am-serviceperreplica\nitems:\n" +
		"  - apiVersion: v1\n    kind: Service\n    metadata:\n      name: am-0\n" +
		"  - apiVersion: v1\n    kind: Service\n    metadata:\n      name: am-1\n      namespace: mon\n" +
		"---\napiVersion: v1\nkind: List\nitems: []\n"
	refused, err := dryRunApply(t.Context(), client, mapper, "apps", "", manifest, nil, true)
	if err != nil || len(refused) != 0 {
		t.Fatalf("refused %v err %v", refused, err)
	}
	if strings.Join(seen, ",") != "services/am-0@apps,services/am-1@mon" {
		t.Fatalf("seen %v", seen)
	}
}

// hookClient is a fake whose every Job exists already; patches counts the
// dry-run applies it saw, validations collects the creates' field validation
// directives.
func hookClient(t *testing.T, patches *int, validations *[]string) (*dynamicfake.FakeDynamicClient, meta.RESTMapper) {
	mapper := meta.NewDefaultRESTMapper(nil)
	mapper.Add(schema.GroupVersionKind{Group: "batch", Version: "v1", Kind: "Job"}, meta.RESTScopeNamespace)
	client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	client.PrependReactor("patch", "*", func(k8stesting.Action) (bool, runtime.Object, error) {
		*patches++
		return true, nil, errors.New("spec.template: field is immutable")
	})
	client.PrependReactor("create", "jobs", func(action k8stesting.Action) (bool, runtime.Object, error) {
		create := action.(k8stesting.CreateActionImpl)
		if opts := create.CreateOptions; len(opts.DryRun) != 1 || opts.DryRun[0] != metav1.DryRunAll {
			t.Errorf("options %+v", opts)
		}
		*validations = append(*validations, create.CreateOptions.FieldValidation)
		// The previous run's Job is still there.
		return true, nil, apierrors.NewAlreadyExists(schema.GroupResource{Group: "batch", Resource: "jobs"}, "migrate")
	})
	return client, mapper
}

var hookJob = "apiVersion: batch/v1\nkind: Job\nmetadata:\n  name: migrate\n"

func TestDryRunCreatesHookObjects(t *testing.T) {
	patches, validations := 0, []string{}
	client, mapper := hookClient(t, &patches, &validations)
	hooks := []helm.Hook{
		{Name: "migrate", Kind: "Job", Manifest: hookJob}, // no policy: before-hook-creation
		{Name: "migrate", Kind: "Job", Manifest: hookJob, DeletePolicies: []string{"before-hook-creation", "hook-succeeded"}},
		{Name: "migrate", Kind: "Job", Manifest: hookJob, DeletePolicies: []string{"hook-succeeded"}},
	}
	refused, err := dryRunApply(t.Context(), client, mapper, "apps", "", "", hooks, false)
	if err != nil {
		t.Fatal(err)
	}
	if patches != 0 {
		t.Fatalf("a client-side release's hook was applied, not created (%d patches)", patches)
	}
	if len(refused) != 1 || !strings.Contains(refused[0], "Job migrate: exists, and the hook's delete policy does not replace it") {
		t.Fatalf("refused %v", refused)
	}
	// A client-side release's hooks are created as Helm creates them: no
	// field validation directive.
	if strings.Join(validations, ",") != ",," {
		t.Fatalf("field validation %q", validations)
	}
}

func TestDryRunAppliesAKeptHookOfAServerSideRelease(t *testing.T) {
	patches, validations := 0, []string{}
	client, mapper := hookClient(t, &patches, &validations)
	hooks := []helm.Hook{{Name: "migrate", Kind: "Job", Manifest: hookJob, DeletePolicies: []string{"hook-succeeded"}}}
	refused, err := dryRunApply(t.Context(), client, mapper, "apps", "", "", hooks, true)
	if err != nil {
		t.Fatal(err)
	}
	// Helm patches the existing object: the API server's answer to that.
	if patches != 1 || len(refused) != 1 || !strings.Contains(refused[0], "field is immutable") {
		t.Fatalf("patches %d refused %v", patches, refused)
	}
	if strings.Join(validations, ",") != "Strict" {
		t.Fatalf("field validation %q", validations)
	}
}
