// Package operations — unit tests for apply_crd.go: a CRD applied
// earlier in the same manifest names its objects' type (group, Kind, plural)
// and is waited for once until Established; a dry-run, a FAILED CRD and a CRD
// the caller may not read leave its objects to discovery; a CRD that never
// becomes Established fails all its objects after one wait; a canceled request
// stops the wait; only a CRD named "<plural>.<group>" is recorded.
package operations

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes"
)

func crdDocument(name, group, kind, plural string, established bool) *unstructured.Unstructured {
	crd := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apiextensions.k8s.io/v1",
		"kind":       "CustomResourceDefinition",
		"metadata":   map[string]any{"name": name},
		"spec": map[string]any{
			"group": group,
			"names": map[string]any{"kind": kind, "plural": plural},
		},
	}}
	if established {
		markEstablished(crd)
	}
	return crd
}

func markEstablished(crd *unstructured.Unstructured) {
	plural, _, _ := unstructured.NestedString(crd.Object, "spec", "names", "plural")
	crd.Object["status"] = map[string]any{
		"acceptedNames": map[string]any{"plural": plural},
		"conditions": []any{
			map[string]any{"type": "NamesAccepted", "status": "True"},
			map[string]any{"type": "Established", "status": "True"},
		},
	}
}

func catObject(name string) *unstructured.Unstructured {
	obj := kindObject("zoo.example.com/v1", "Cat")
	obj.SetName(name)
	return obj
}

var catsGVR = schema.GroupVersionResource{Group: "zoo.example.com", Version: "v1", Resource: "cats"}

func declaredCats() declaredKinds {
	return declaredKinds{"zoo.example.com/Cat": {plural: "cats", crdName: "cats.zoo.example.com"}}
}

func TestRecordDeclaredKind_OnlyCompleteAndConsistentCRDs(t *testing.T) {
	kinds := declaredKinds{}
	recordDeclaredKind(kinds, crdDocument("cats.zoo.example.com", "zoo.example.com", "Cat", "cats", false))
	recordDeclaredKind(kinds, crdDocument("dogs.zoo.example.com", "zoo.example.com", "Dog", "", false))         // no plural
	recordDeclaredKind(kinds, crdDocument("mice.other.example.com", "zoo.example.com", "Mouse", "mice", false)) // name ≠ plural.group
	recordDeclaredKind(kinds, createTestPod("p", "default", nil))

	if len(kinds) != 1 || kinds["zoo.example.com/Cat"] == nil {
		t.Fatalf("declared %v, want only Cat", kinds)
	}
	if got := kinds["zoo.example.com/Cat"]; got.plural != "cats" || got.crdName != "cats.zoo.example.com" {
		t.Errorf("declared Cat = %+v", got)
	}
	recordDeclaredKind(nil, crdDocument("xs.y", "y", "X", "xs", false)) // no map: no panic
}

func TestDocumentGVR_DeclaredKindUsesTheCRDsPluralAndTheManifestsVersion(t *testing.T) {
	handler := createTestHandler()
	client := newFakeDynamicClient(crdDocument("cats.zoo.example.com", "zoo.example.com", "Cat", "cats", true))
	ctx := withDeclaredKinds(context.Background(), declaredCats())

	obj := catObject("felix")
	obj.SetAPIVersion("zoo.example.com/v2")
	gvr, err := handler.documentGVR(ctx, "test-cluster", client, obj)
	if err != nil {
		t.Fatalf("documentGVR: %v", err)
	}
	if gvr != (schema.GroupVersionResource{Group: "zoo.example.com", Version: "v2", Resource: "cats"}) {
		t.Errorf("GVR %s", gvr)
	}
}

func TestDocumentGVR_AcceptedPluralMustMatch(t *testing.T) {
	handler := createTestHandler()
	handler.SetCRDEstablishWait(200*time.Millisecond, 20*time.Millisecond)
	crd := crdDocument("cats.zoo.example.com", "zoo.example.com", "Cat", "cats", true)
	_ = unstructured.SetNestedField(crd.Object, "kitties", "status", "acceptedNames", "plural")
	ctx := withDeclaredKinds(context.Background(), declaredCats())

	_, err := handler.documentGVR(ctx, "test-cluster", newFakeDynamicClient(crd), catObject("felix"))
	if err == nil || !strings.Contains(err.Error(), `accepted plural "kitties"`) {
		t.Errorf("want the accepted-plural mismatch, got %v", err)
	}
}

func TestDocumentGVR_WithoutDeclaredKindUsesDiscovery(t *testing.T) {
	handler := createTestHandler()
	gvr, err := handler.documentGVR(context.Background(), "test-cluster", newFakeDynamicClient(), kindObject("apps/v1", "Deployment"))
	if err != nil || gvr.Resource != "deployments" {
		t.Errorf("GVR %s, err %v: want the static tier's deployments", gvr, err)
	}
}

func TestDocumentGVR_CanceledRequestStopsTheWait(t *testing.T) {
	handler := createTestHandler()
	client := newFakeDynamicClient(crdDocument("cats.zoo.example.com", "zoo.example.com", "Cat", "cats", false))
	declared := declaredCats()
	ctx, cancel := context.WithTimeout(withDeclaredKinds(context.Background(), declared), 100*time.Millisecond)
	defer cancel()

	_, err := handler.documentGVR(ctx, "test-cluster", client, catObject("felix"))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("want the request's own error, got %v", err)
	}
	if declared["zoo.example.com/Cat"].wait != crdNotWaited {
		t.Error("a canceled wait must not be recorded as the CRD's outcome")
	}
}

func TestDocumentGVR_ForbiddenCRDReadFallsBackToDiscovery(t *testing.T) {
	handler := createTestHandler()
	client := newFakeDynamicClient()
	client.PrependReactor("get", "customresourcedefinitions", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(crdGVR.GroupResource(), "cats.zoo.example.com", errors.New("no get"))
	})
	declared := declaredCats()
	ctx, cancel := context.WithTimeout(withDeclaredKinds(context.Background(), declared), 5*time.Second)
	defer cancel()

	_, err := handler.documentGVR(ctx, "test-cluster", client, catObject("felix"))
	if err == nil || strings.Contains(err.Error(), "established") {
		t.Errorf("want the discovery path's error, got %v", err)
	}
	if declared["zoo.example.com/Cat"].wait != crdUnreadable {
		t.Errorf("outcome %v, want crdUnreadable", declared["zoo.example.com/Cat"].wait)
	}
}

func TestCRDWaitDefaults(t *testing.T) {
	handler := createTestHandler()
	if handler.crdWaitTimeout() != DefaultCRDEstablishTimeout || handler.crdPollInterval() != DefaultCRDEstablishPollInterval {
		t.Errorf("unset: %s / %s", handler.crdWaitTimeout(), handler.crdPollInterval())
	}
	handler.SetCRDEstablishWait(-time.Second, 0)
	if handler.crdWaitTimeout() != DefaultCRDEstablishTimeout || handler.crdPollInterval() != DefaultCRDEstablishPollInterval {
		t.Error("non-positive values must keep the defaults")
	}
}

// --- the document loop (applyManifestResources) ---

// preferredResources is a discovery answer for FetchDiscoverySnapshot.
type preferredResources []*metav1.APIResourceList

func (p preferredResources) ServerPreferredResources() ([]*metav1.APIResourceList, error) {
	return p, nil
}

// loopHandler is a test handler whose cluster discovery serves CRDs — the CRD
// document itself resolves through discovery like any built-in type.
func loopHandler(t *testing.T) *OperationHandler {
	t.Helper()
	handler := createTestHandler()
	snapshot, err := kubernetes.FetchDiscoverySnapshot("test-cluster", preferredResources{{
		GroupVersion: "apiextensions.k8s.io/v1",
		APIResources: []metav1.APIResource{{Name: "customresourcedefinitions", Kind: "CustomResourceDefinition"}},
	}}, handler.logger)
	if err != nil {
		t.Fatal(err)
	}
	handler.clusterManager.GetOrCreateDiscoveryCache("test-cluster").ApplySnapshot(snapshot)
	return handler
}

// establishOnCreate makes the fake API server report a created CRD Established.
func establishOnCreate(action k8stesting.Action) (bool, runtime.Object, error) {
	if crd, ok := action.(k8stesting.CreateActionImpl).Object.(*unstructured.Unstructured); ok {
		markEstablished(crd)
	}
	return false, nil, nil
}

func TestApplyManifestResources_CRDThenItsObject(t *testing.T) {
	handler := loopHandler(t)
	client := newFakeDynamicClient()
	client.PrependReactor("create", "customresourcedefinitions", establishOnCreate)
	req := &scoutv1.ApplyManifestRequest{ClusterId: "test-cluster", Mode: scoutv1.ApplyMode_CREATE}

	results, _, err := handler.applyManifestResources(context.Background(), req, client, []*unstructured.Unstructured{
		crdDocument("cats.zoo.example.com", "zoo.example.com", "Cat", "cats", false),
		catObject("felix"),
		catObject("tom"),
	}, "scout")
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range results {
		if result.Status != scoutv1.ApplyManifestResponse_SUCCESS {
			t.Errorf("%s/%s: %v %s", result.Kind, result.Name, result.Status, result.ErrorMessage)
		}
	}
	if _, err := client.Resource(catsGVR).Namespace("default").Get(context.Background(), "felix", metav1.GetOptions{}); err != nil {
		t.Errorf("felix not stored under the CRD's plural: %v", err)
	}
	gets := 0
	for _, action := range client.Actions() {
		if action.GetVerb() == "get" && action.GetResource() == crdGVR {
			gets++
		}
	}
	if gets != 1 {
		t.Errorf("CRD read %d times, want once for both objects", gets)
	}
}

func TestApplyManifestResources_DryRunAndFailedCRDRecordNothing(t *testing.T) {
	for name, setup := range map[string]struct {
		dryRun bool
		failed bool
	}{"dry-run": {dryRun: true}, "failed CRD": {failed: true}} {
		t.Run(name, func(t *testing.T) {
			handler := loopHandler(t)
			client := newFakeDynamicClient()
			if setup.failed {
				client.PrependReactor("create", "customresourcedefinitions", func(k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, apierrors.NewInvalid(schema.GroupKind{Group: "apiextensions.k8s.io", Kind: "CustomResourceDefinition"}, "cats.zoo.example.com", nil)
				})
			}
			req := &scoutv1.ApplyManifestRequest{ClusterId: "test-cluster", Mode: scoutv1.ApplyMode_CREATE, DryRun: setup.dryRun}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			results, _, err := handler.applyManifestResources(ctx, req, client, []*unstructured.Unstructured{
				crdDocument("cats.zoo.example.com", "zoo.example.com", "Cat", "cats", false),
				catObject("felix"),
			}, "scout")
			if err != nil {
				t.Fatal(err)
			}
			cat := results[1]
			if cat.Status != scoutv1.ApplyManifestResponse_FAILED || strings.Contains(cat.ErrorMessage, "established") {
				t.Errorf("Cat: %v %q — want the discovery path's refusal", cat.Status, cat.ErrorMessage)
			}
			for _, action := range client.Actions() {
				if action.GetVerb() == "get" && action.GetResource() == crdGVR {
					t.Error("nothing recorded, so the CRD must not be read")
				}
			}
		})
	}
}

func TestApplyManifestResources_NeverEstablishedWaitsOncePerCRD(t *testing.T) {
	handler := loopHandler(t)
	timeout := 300 * time.Millisecond
	handler.SetCRDEstablishWait(timeout, 20*time.Millisecond)
	client := newFakeDynamicClient() // created CRDs stay without status
	req := &scoutv1.ApplyManifestRequest{ClusterId: "test-cluster", Mode: scoutv1.ApplyMode_CREATE}

	start := time.Now()
	results, _, err := handler.applyManifestResources(context.Background(), req, client, []*unstructured.Unstructured{
		crdDocument("cats.zoo.example.com", "zoo.example.com", "Cat", "cats", false),
		catObject("felix"),
		catObject("tom"),
		catObject("kitty"),
	}, "scout")
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 2*timeout {
		t.Errorf("took %s: three objects must share one wait of %s", elapsed, timeout)
	}
	for _, cat := range results[1:] {
		if cat.Status != scoutv1.ApplyManifestResponse_FAILED || !strings.Contains(cat.ErrorMessage, "was not established within") {
			t.Errorf("%s: %v %q", cat.Name, cat.Status, cat.ErrorMessage)
		}
	}
}
