// Package operations — unit tests for the PatchResource handler.
//
// Covers the pure-logic branches that need no live cluster:
//   - patch-type mapping (MERGE→MergePatchType, JSON→JSONPatchType; never Strategic)
//   - oversize patch rejection (> MaxManifestSize) before any apiserver call
//   - GVR resolution from resource_type directly (plural, no pluralize)
//
// Flow against a real cluster is covered by integration tests against a real
// cluster.
package operations

import (
	"context"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/types"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// TestPatchResource_patchTypeMapping asserts the proto PatchType → apimachinery
// patch-type mapping. StrategicMergePatchType must NEVER be produced.
func TestPatchResource_patchTypeMapping(t *testing.T) {
	tests := []struct {
		name     string
		in       scoutv1.PatchResourceRequest_PatchType
		expected types.PatchType
		wantErr  bool
	}{
		{"MERGE", scoutv1.PatchResourceRequest_MERGE, types.MergePatchType, false},
		{"JSON", scoutv1.PatchResourceRequest_JSON, types.JSONPatchType, false},
		{"unsupported", scoutv1.PatchResourceRequest_PatchType(99), "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolvePatchType(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error for %v, got nil", tt.in)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.expected {
				t.Errorf("resolvePatchType(%v) = %q, want %q", tt.in, got, tt.expected)
			}
			if got == types.StrategicMergePatchType {
				t.Errorf("resolvePatchType produced StrategicMergePatchType — out of scope")
			}
		})
	}
}

// TestPatchResource_oversizeRejected asserts a patch larger than MaxManifestSize
// is rejected with an "invalid argument" error BEFORE any client acquisition.
// A nil clientPool guarantees the test fails loudly if the guard is bypassed.
func TestPatchResource_oversizeRejected(t *testing.T) {
	handler := createTestHandler() // clientPool is nil — any apiserver call would panic

	oversize := make([]byte, MaxManifestSize+1)
	req := &scoutv1.PatchResourceRequest{
		Resource: &scoutv1.ResourceIdentifier{
			ClusterId:    "test-cluster",
			Namespace:    "default",
			ResourceType: "pods",
			Name:         "test-pod",
		},
		PatchType: scoutv1.PatchResourceRequest_MERGE,
		Patch:     oversize,
	}

	_, err := handler.PatchResource(context.Background(), req)
	if err == nil {
		t.Fatal("expected oversize patch to be rejected, got nil error")
	}
	if !strings.Contains(err.Error(), "invalid argument") || !strings.Contains(err.Error(), "exceeds maximum") {
		t.Errorf("expected 'invalid argument ... exceeds maximum' error, got: %v", err)
	}
}

// TestPatchResource_emptyPatchRejected asserts an empty patch is rejected before
// client acquisition (also reachable with a nil clientPool).
func TestPatchResource_emptyPatchRejected(t *testing.T) {
	handler := createTestHandler()
	req := &scoutv1.PatchResourceRequest{
		Resource: &scoutv1.ResourceIdentifier{
			ClusterId:    "test-cluster",
			Namespace:    "default",
			ResourceType: "pods",
			Name:         "test-pod",
		},
		PatchType: scoutv1.PatchResourceRequest_MERGE,
		Patch:     nil,
	}

	_, err := handler.PatchResource(context.Background(), req)
	if err == nil || !strings.Contains(err.Error(), "patch is required") {
		t.Errorf("expected 'patch is required' error, got: %v", err)
	}
}

// TestPatchResource_gvrFromResourceType asserts GVR is resolved from the plural
// resource_type via ParseGVR directly — NOT pluralized from a Kind. The handler
// passes req.Resource.ResourceType verbatim to ParseGVR; we verify the
// shared ParseGVR resolves a plural resource_type to the expected GVR without
// any pluralization step.
func TestPatchResource_gvrFromResourceType(t *testing.T) {
	handler := createTestHandler()

	tests := []struct {
		resourceType string
		wantGroup    string
		wantVersion  string
		wantResource string
	}{
		{"pods", "", "v1", "pods"},
		{"deployments", "apps", "v1", "deployments"},
	}

	for _, tt := range tests {
		t.Run(tt.resourceType, func(t *testing.T) {
			gvr, err := handler.clusterManager.ParseGVR("test-cluster", tt.resourceType)
			if err != nil {
				t.Fatalf("ParseGVR(%q) failed: %v", tt.resourceType, err)
			}
			if gvr.Resource != tt.wantResource {
				t.Errorf("Resource = %q, want %q (resource_type must be used as-is, no pluralize)", gvr.Resource, tt.wantResource)
			}
			if gvr.Group != tt.wantGroup || gvr.Version != tt.wantVersion {
				t.Errorf("GVR = %s, want group=%q version=%q", gvr.String(), tt.wantGroup, tt.wantVersion)
			}
		})
	}
}

// patchAnnotations digs metadata.annotations out of the patched object returned
// in the PatchResourceResponse. It also asserts the response actually carries the
// object (the PATCH-001 contract: "returns the patched object").
func patchAnnotations(t *testing.T, resp *scoutv1.PatchResourceResponse) map[string]any {
	t.Helper()
	if resp.Object == nil {
		t.Fatal("response Object is nil — PatchResource must return the patched object")
	}
	m := resp.Object.AsMap()
	meta, _ := m["metadata"].(map[string]any)
	ann, _ := meta["annotations"].(map[string]any)
	return ann
}

// TestPatchResourceWithClient_mergeAddsAndRemovesKey exercises the MERGE flow
// against a fake dynamic client: a merge patch adds one annotation, keeps an
// unrelated one, and removes a third via JSON null (RFC 7386). This covers the
// apiserver-facing core of PatchResource that the early-return validation tests
// cannot reach. Flow against a real cluster is PATCH-001 in the integration matrix.
func TestPatchResourceWithClient_mergeAddsAndRemovesKey(t *testing.T) {
	handler := createTestHandler()

	seed := createTestPod("p1", "default", nil)
	seed.SetAnnotations(map[string]string{"keep": "v", "drop": "old"})
	seed.SetResourceVersion("1")
	client := newFakeDynamicClient(seed)

	req := &scoutv1.PatchResourceRequest{
		Resource: &scoutv1.ResourceIdentifier{
			ClusterId: "test-cluster", Namespace: "default", ResourceType: "pods", Name: "p1",
		},
		PatchType: scoutv1.PatchResourceRequest_MERGE,
		Patch:     []byte(`{"metadata":{"annotations":{"added":"new","drop":null}}}`),
	}

	resp, err := handler.patchResourceWithClient(context.Background(), client, req, types.MergePatchType)
	if err != nil {
		t.Fatalf("merge patch failed: %v", err)
	}
	if resp.ResourceVersion == "" {
		t.Error("expected non-empty resource_version in response")
	}

	ann := patchAnnotations(t, resp)
	if ann["keep"] != "v" {
		t.Errorf("annotation 'keep' should be preserved, got %v", ann["keep"])
	}
	if ann["added"] != "new" {
		t.Errorf("annotation 'added' should be present, got %v", ann["added"])
	}
	if _, present := ann["drop"]; present {
		t.Errorf("annotation 'drop' should be removed via merge-null, still present: %v", ann["drop"])
	}
}

// TestPatchResourceWithClient_jsonPatchReplaces exercises the JSON-patch (RFC 6902)
// flow: a single replace op mutates exactly one annotation. Confirms JSONPatchType
// is forwarded and applied without touching the rest of the object.
func TestPatchResourceWithClient_jsonPatchReplaces(t *testing.T) {
	handler := createTestHandler()

	seed := createTestPod("p1", "default", nil)
	seed.SetAnnotations(map[string]string{"a": "1", "b": "keep"})
	seed.SetResourceVersion("1")
	client := newFakeDynamicClient(seed)

	req := &scoutv1.PatchResourceRequest{
		Resource: &scoutv1.ResourceIdentifier{
			ClusterId: "test-cluster", Namespace: "default", ResourceType: "pods", Name: "p1",
		},
		PatchType: scoutv1.PatchResourceRequest_JSON,
		Patch:     []byte(`[{"op":"replace","path":"/metadata/annotations/a","value":"2"}]`),
	}

	resp, err := handler.patchResourceWithClient(context.Background(), client, req, types.JSONPatchType)
	if err != nil {
		t.Fatalf("json patch failed: %v", err)
	}

	ann := patchAnnotations(t, resp)
	if ann["a"] != "2" {
		t.Errorf("annotation 'a' should be replaced with '2', got %v", ann["a"])
	}
	if ann["b"] != "keep" {
		t.Errorf("annotation 'b' should be untouched by the json patch, got %v", ann["b"])
	}
}

// TestPatchResourceWithClient_notFound asserts a patch against a missing resource
// maps to a "resource not found" error (which the service layer maps to
// codes.NotFound), rather than a generic failure.
func TestPatchResourceWithClient_notFound(t *testing.T) {
	handler := createTestHandler()
	client := newFakeDynamicClient() // empty tracker — nothing to patch

	req := &scoutv1.PatchResourceRequest{
		Resource: &scoutv1.ResourceIdentifier{
			ClusterId: "test-cluster", Namespace: "default", ResourceType: "pods", Name: "ghost",
		},
		PatchType: scoutv1.PatchResourceRequest_MERGE,
		Patch:     []byte(`{"metadata":{"annotations":{"x":"y"}}}`),
	}

	_, err := handler.patchResourceWithClient(context.Background(), client, req, types.MergePatchType)
	if err == nil || !strings.Contains(err.Error(), "resource not found") {
		t.Errorf("expected 'resource not found' error for a missing resource, got: %v", err)
	}
}
