package operations

import (
	"context"
	stderrors "errors"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// TestParseManifest_YAML tests YAML manifest parsing
func TestParseManifest_YAML(t *testing.T) {
	handler := createTestHandler()

	yaml := `
apiVersion: v1
kind: Pod
metadata:
  name: test-pod
  namespace: default
spec:
  containers:
  - name: nginx
    image: nginx:latest
`

	resources, err := handler.parseManifest(yaml)
	if err != nil {
		t.Fatalf("parseManifest failed: %v", err)
	}

	if len(resources) != 1 {
		t.Fatalf("Expected 1 resource, got %d", len(resources))
	}

	pod := resources[0]
	if pod.GetKind() != "Pod" {
		t.Errorf("Expected kind Pod, got %s", pod.GetKind())
	}
	if pod.GetName() != "test-pod" {
		t.Errorf("Expected name test-pod, got %s", pod.GetName())
	}
}

// TestParseManifest_JSON tests JSON manifest parsing
func TestParseManifest_JSON(t *testing.T) {
	handler := createTestHandler()

	json := `{
  "apiVersion": "v1",
  "kind": "Service",
  "metadata": {
    "name": "test-svc",
    "namespace": "default"
  },
  "spec": {
    "type": "ClusterIP",
    "ports": [
      {
        "port": 80,
        "targetPort": 8080
      }
    ]
  }
}`

	resources, err := handler.parseManifest(json)
	if err != nil {
		t.Fatalf("parseManifest failed: %v", err)
	}

	if len(resources) != 1 {
		t.Fatalf("Expected 1 resource, got %d", len(resources))
	}

	svc := resources[0]
	if svc.GetKind() != "Service" {
		t.Errorf("Expected kind Service, got %s", svc.GetKind())
	}
	if svc.GetName() != "test-svc" {
		t.Errorf("Expected name test-svc, got %s", svc.GetName())
	}
}

// TestParseManifest_MultiDocument tests multi-document YAML parsing
func TestParseManifest_MultiDocument(t *testing.T) {
	handler := createTestHandler()

	multiDoc := `
apiVersion: v1
kind: Pod
metadata:
  name: pod1
  namespace: default
---
apiVersion: v1
kind: Service
metadata:
  name: svc1
  namespace: default
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: cm1
  namespace: default
`

	resources, err := handler.parseManifest(multiDoc)
	if err != nil {
		t.Fatalf("parseManifest failed: %v", err)
	}

	if len(resources) != 3 {
		t.Fatalf("Expected 3 resources, got %d", len(resources))
	}

	// Verify kinds
	expectedKinds := []string{"Pod", "Service", "ConfigMap"}
	for i, res := range resources {
		if res.GetKind() != expectedKinds[i] {
			t.Errorf("Resource %d: expected kind %s, got %s", i, expectedKinds[i], res.GetKind())
		}
	}
}

// TestParseManifest_InvalidYAML tests error handling for invalid YAML
func TestParseManifest_InvalidYAML(t *testing.T) {
	handler := createTestHandler()

	invalidYAML := `
apiVersion: v1
kind: Pod
metadata:
  name: test-pod
  invalid-indentation-here
spec:
  containers:
`

	_, err := handler.parseManifest(invalidYAML)
	if err == nil {
		t.Error("Expected error for invalid YAML, got nil")
	}
}

// TestParseManifest_MissingRequiredFields tests validation
func TestParseManifest_MissingRequiredFields(t *testing.T) {
	handler := createTestHandler()

	tests := []struct {
		name     string
		manifest string
	}{
		{
			name: "Missing apiVersion",
			manifest: `{
				"kind": "Pod",
				"metadata": {"name": "test"}
			}`,
		},
		{
			name: "Missing kind",
			manifest: `{
				"apiVersion": "v1",
				"metadata": {"name": "test"}
			}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := handler.parseManifest(tt.manifest)
			if err == nil {
				t.Error("Expected error for missing required field, got nil")
			}
			if !strings.Contains(err.Error(), "missing") {
				t.Errorf("Expected error message to contain 'missing', got: %v", err)
			}
		})
	}
}

// TestGetGVRFromResource tests GVR extraction from unstructured resources
func TestGetGVRFromResource(t *testing.T) {
	handler := createTestHandler()

	tests := []struct {
		name             string
		resource         *unstructured.Unstructured
		expectedGroup    string
		expectedVersion  string
		expectedResource string
	}{
		{
			name:             "Core resource (Pod)",
			resource:         createTestPod("test", "default", nil),
			expectedGroup:    "",
			expectedVersion:  "v1",
			expectedResource: "pods",
		},
		{
			name:             "Apps resource (Deployment)",
			resource:         createTestDeployment("test", "default", 1),
			expectedGroup:    "apps",
			expectedVersion:  "v1",
			expectedResource: "deployments",
		},
		{
			// The version is the manifest's, only the plural is looked up.
			name:             "Non-preferred version is kept",
			resource:         withAPIVersion(createTestDeployment("test", "default", 1), "apps/v1beta2"),
			expectedGroup:    "apps",
			expectedVersion:  "v1beta2",
			expectedResource: "deployments",
		},
		{
			name:             "Ingress plural from the static tier",
			resource:         kindObject("networking.k8s.io/v1", "Ingress"),
			expectedGroup:    "networking.k8s.io",
			expectedVersion:  "v1",
			expectedResource: "ingresses",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gvr, err := handler.getGVRFromResource(context.Background(), "test-cluster", tt.resource)
			if err != nil {
				t.Fatalf("getGVRFromResource failed: %v", err)
			}

			if gvr.Group != tt.expectedGroup {
				t.Errorf("Expected group %s, got %s", tt.expectedGroup, gvr.Group)
			}
			if gvr.Version != tt.expectedVersion {
				t.Errorf("Expected version %s, got %s", tt.expectedVersion, gvr.Version)
			}
			if gvr.Resource != tt.expectedResource {
				t.Errorf("Expected resource %s, got %s", tt.expectedResource, gvr.Resource)
			}
		})
	}
}

// TestGetGVRFromResource_Errors: a malformed apiVersion and a Kind no tier
// knows are errors, never a guessed plural; a canceled caller gets its ctx error.
func TestGetGVRFromResource_Errors(t *testing.T) {
	handler := createTestHandler()

	_, err := handler.getGVRFromResource(context.Background(), "test-cluster", kindObject("a/b/c", "Pod"))
	if err == nil || !strings.Contains(err.Error(), "invalid apiVersion") {
		t.Errorf("malformed apiVersion: got %v", err)
	}

	// A built-in Kind in another group is not the built-in (Knative's Service).
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = handler.getGVRFromResource(ctx, "test-cluster", kindObject("serving.knative.dev/v1", "Service"))
	if err == nil {
		t.Error("a Kind outside discovery and the static tier must not resolve")
	}

	canceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	_, err = handler.getGVRFromResource(canceled, "test-cluster", kindObject("example.com/v1", "Gadget"))
	if !stderrors.Is(err, context.Canceled) {
		t.Errorf("canceled caller: got %v, want context.Canceled", err)
	}
}

// withAPIVersion returns obj with its apiVersion replaced.
func withAPIVersion(obj *unstructured.Unstructured, apiVersion string) *unstructured.Unstructured {
	obj.SetAPIVersion(apiVersion)
	return obj
}

// kindObject is a bare object of apiVersion + kind.
func kindObject(apiVersion, kind string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion(apiVersion)
	obj.SetKind(kind)
	obj.SetName("x")
	obj.SetNamespace("default")
	return obj
}

// TestDefaultFieldManager tests default field manager constant
func TestDefaultFieldManager(t *testing.T) {
	if DefaultFieldManager != "kubectl-client-side-apply" {
		t.Errorf("Expected default field manager 'kubectl-client-side-apply', got %s", DefaultFieldManager)
	}
}

// TestFieldManagerPriorityChain tests the fallback: request > config > default
func TestFieldManagerPriorityChain(t *testing.T) {
	tests := []struct {
		name       string
		reqFM      string
		configFM   string
		expectedFM string
	}{
		{"request takes priority", "custom-manager", "from-env", "custom-manager"},
		{"config fallback", "", "from-env", "from-env"},
		{"default fallback", "", "", DefaultFieldManager},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := &OperationHandler{fieldManager: tt.configFM}
			// Simulate the fallback chain from ApplyManifest
			fieldManager := tt.reqFM
			if fieldManager == "" {
				fieldManager = handler.fieldManager
			}
			if fieldManager == "" {
				fieldManager = DefaultFieldManager
			}
			if fieldManager != tt.expectedFM {
				t.Errorf("Expected field manager %q, got %q", tt.expectedFM, fieldManager)
			}
		})
	}
}

// TestMaxManifestSize tests max manifest size constant
func TestMaxManifestSize(t *testing.T) {
	if MaxManifestSize != 1024*1024 {
		t.Errorf("Expected max manifest size %d, got %d", 1024*1024, MaxManifestSize)
	}
}

// TestParseYAMLManifest_EmptyDocument tests handling of empty YAML documents
func TestParseYAMLManifest_EmptyDocument(t *testing.T) {
	handler := createTestHandler()

	// YAML with empty documents and separators
	yaml := `
---
---
apiVersion: v1
kind: Pod
metadata:
  name: test-pod
---
---
`

	resources, err := handler.parseYAMLManifest(yaml)
	if err != nil {
		t.Fatalf("parseYAMLManifest failed: %v", err)
	}

	// Should only parse the valid pod, ignoring empty documents
	if len(resources) != 1 {
		t.Errorf("Expected 1 resource, got %d", len(resources))
	}
}

// TestConvertToProtoStruct tests proto struct conversion. The
// helper populates
// PatchResourceResponse.object — so a JSON-compatible map MUST round-trip into a
// non-nil *structpb.Struct.
func TestConvertToProtoStruct(t *testing.T) {
	handler := createTestHandler()

	data := map[string]interface{}{
		"foo": "bar",
		"baz": float64(123), // structpb numbers are float64
	}

	result, err := handler.convertToProtoStruct(data)
	if err != nil {
		t.Fatalf("convertToProtoStruct should not error, got: %v", err)
	}
	if result == nil {
		t.Fatal("convertToProtoStruct returned nil for a populated map (regression: stub behaviour)")
	}
	if got := result.GetFields()["foo"].GetStringValue(); got != "bar" {
		t.Errorf(`field "foo" = %q, want "bar"`, got)
	}
	if got := result.GetFields()["baz"].GetNumberValue(); got != 123 {
		t.Errorf(`field "baz" = %v, want 123`, got)
	}
}

// TestConvertToProtoStruct_nilInput covers the explicit nil-input contract:
// nil map -> (nil, nil), no error. Pins the early-return branch.
func TestConvertToProtoStruct_nilInput(t *testing.T) {
	handler := createTestHandler()

	result, err := handler.convertToProtoStruct(nil)
	if err != nil {
		t.Fatalf("nil input must not error, got: %v", err)
	}
	if result != nil {
		t.Errorf("nil input must yield nil struct, got: %v", result)
	}
}

// TestConvertToProtoStruct_nonJSONValueErrors covers the error branch: a value
// that structpb cannot represent (a function) must surface a wrapped error, not
// a panic, so the PatchResource handler can map it.
func TestConvertToProtoStruct_nonJSONValueErrors(t *testing.T) {
	handler := createTestHandler()

	data := map[string]interface{}{
		"bad": func() {}, // not JSON-representable
	}

	result, err := handler.convertToProtoStruct(data)
	if err == nil {
		t.Fatal("expected an error for a non-JSON-representable value")
	}
	if result != nil {
		t.Errorf("expected nil struct on error, got: %v", result)
	}
}

// TestCalculateStatus tests the status aggregation logic for multi-document apply.
func TestCalculateStatus(t *testing.T) {
	handler := createTestHandler()

	tests := []struct {
		name       string
		successful int32
		failed     int32
		unchanged  int32
		total      int32
		expected   scoutv1.ApplyManifestResponse_Status
	}{
		{"all success", 3, 0, 0, 3, scoutv1.ApplyManifestResponse_SUCCESS},
		{"all failed", 0, 3, 0, 3, scoutv1.ApplyManifestResponse_FAILED},
		{"all unchanged", 0, 0, 3, 3, scoutv1.ApplyManifestResponse_UNCHANGED},
		{"partial failure", 2, 1, 0, 3, scoutv1.ApplyManifestResponse_PARTIAL_SUCCESS},
		{"mixed all three", 1, 1, 1, 3, scoutv1.ApplyManifestResponse_PARTIAL_SUCCESS},
		{"success + unchanged", 2, 0, 1, 3, scoutv1.ApplyManifestResponse_SUCCESS},
		{"failure + unchanged", 0, 1, 2, 3, scoutv1.ApplyManifestResponse_PARTIAL_SUCCESS},
		{"single success", 1, 0, 0, 1, scoutv1.ApplyManifestResponse_SUCCESS},
		{"single failed", 0, 1, 0, 1, scoutv1.ApplyManifestResponse_FAILED},
		{"single unchanged", 0, 0, 1, 1, scoutv1.ApplyManifestResponse_UNCHANGED},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := handler.calculateStatus(tt.successful, tt.failed, tt.unchanged, tt.total)
			if got != tt.expected {
				t.Errorf("calculateStatus(%d, %d, %d, %d) = %v, want %v",
					tt.successful, tt.failed, tt.unchanged, tt.total, got, tt.expected)
			}
		})
	}
}

// TestFillLegacyFields tests the backwards compatibility mapping for multi-document apply.
func TestFillLegacyFields(t *testing.T) {
	handler := createTestHandler()

	tests := []struct {
		name        string
		firstResult *scoutv1.ResourceApplyResult
		wantRV      string
		wantErrMsg  string
	}{
		{
			name: "success result",
			firstResult: &scoutv1.ResourceApplyResult{
				Status:          scoutv1.ApplyManifestResponse_SUCCESS,
				ResourceVersion: "12345",
				ErrorMessage:    "",
			},
			wantRV:     "12345",
			wantErrMsg: "",
		},
		{
			name: "failed result",
			firstResult: &scoutv1.ResourceApplyResult{
				Status:          scoutv1.ApplyManifestResponse_FAILED,
				ResourceVersion: "",
				ErrorMessage:    "resource quota exceeded",
			},
			wantRV:     "",
			wantErrMsg: "resource quota exceeded",
		},
		{
			name: "unchanged result",
			firstResult: &scoutv1.ResourceApplyResult{
				Status:          scoutv1.ApplyManifestResponse_UNCHANGED,
				ResourceVersion: "67890",
				ErrorMessage:    "",
			},
			wantRV:     "67890",
			wantErrMsg: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := &scoutv1.ApplyManifestResponse{}
			handler.fillLegacyFields(response, tt.firstResult)

			if response.ResourceVersion != tt.wantRV {
				t.Errorf("ResourceVersion = %q, want %q", response.ResourceVersion, tt.wantRV)
			}
			if response.ErrorMessage != tt.wantErrMsg {
				t.Errorf("ErrorMessage = %q, want %q", response.ErrorMessage, tt.wantErrMsg)
			}
			// Object field should remain nil (not implemented)
			if response.Object != nil {
				t.Errorf("Object should be nil, got %v", response.Object)
			}
		})
	}
}

// TestApplyResultStruct tests the internal applyResult struct initialization.
func TestApplyResultStruct(t *testing.T) {
	// Test zero value defaults
	var result applyResult
	if result.Status != scoutv1.ApplyManifestResponse_SUCCESS {
		t.Errorf("Expected zero status to be SUCCESS (0), got %v", result.Status)
	}
	if result.Action != scoutv1.ResourceApplyResult_ACTION_UNSPECIFIED {
		t.Errorf("Expected zero action to be ACTION_UNSPECIFIED (0), got %v", result.Action)
	}
	if result.ResourceVersion != "" {
		t.Errorf("Expected zero ResourceVersion to be empty, got %q", result.ResourceVersion)
	}

	// Test explicit initialization
	result = applyResult{
		Status:          scoutv1.ApplyManifestResponse_UNCHANGED,
		ResourceVersion: "12345",
		Action:          scoutv1.ResourceApplyResult_CREATED,
	}
	if result.Status != scoutv1.ApplyManifestResponse_UNCHANGED {
		t.Errorf("Expected status UNCHANGED, got %v", result.Status)
	}
	if result.Action != scoutv1.ResourceApplyResult_CREATED {
		t.Errorf("Expected action CREATED, got %v", result.Action)
	}
	if result.ResourceVersion != "12345" {
		t.Errorf("Expected ResourceVersion '12345', got %q", result.ResourceVersion)
	}
}

// TestActionEnumValues tests the Action enum values from proto.
func TestActionEnumValues(t *testing.T) {
	tests := []struct {
		action   scoutv1.ResourceApplyResult_Action
		expected int32
		name     string
	}{
		{scoutv1.ResourceApplyResult_ACTION_UNSPECIFIED, 0, "ACTION_UNSPECIFIED"},
		{scoutv1.ResourceApplyResult_CREATED, 1, "CREATED"},
		{scoutv1.ResourceApplyResult_UPDATED, 2, "UPDATED"},
		{scoutv1.ResourceApplyResult_UNCHANGED, 3, "UNCHANGED"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if int32(tt.action) != tt.expected {
				t.Errorf("Action %s = %d, want %d", tt.name, int32(tt.action), tt.expected)
			}
			// Verify String() method works
			str := tt.action.String()
			if str == "" {
				t.Errorf("Action %s has empty String() representation", tt.name)
			}
		})
	}
}

// TestActionStatusCombinations tests valid combinations of status and action.
func TestActionStatusCombinations(t *testing.T) {
	tests := []struct {
		name   string
		status scoutv1.ApplyManifestResponse_Status
		action scoutv1.ResourceApplyResult_Action
		valid  bool
		desc   string
	}{
		// Valid combinations
		{"success+created", scoutv1.ApplyManifestResponse_SUCCESS, scoutv1.ResourceApplyResult_CREATED, true, "New resource created"},
		{"success+updated", scoutv1.ApplyManifestResponse_SUCCESS, scoutv1.ResourceApplyResult_UPDATED, true, "Existing resource modified"},
		{"unchanged+unchanged", scoutv1.ApplyManifestResponse_UNCHANGED, scoutv1.ResourceApplyResult_UNCHANGED, true, "No changes needed"},
		{"failed+created", scoutv1.ApplyManifestResponse_FAILED, scoutv1.ResourceApplyResult_CREATED, true, "Would have created, but failed"},
		{"failed+updated", scoutv1.ApplyManifestResponse_FAILED, scoutv1.ResourceApplyResult_UPDATED, true, "Would have updated, but failed"},
		{"failed+unspecified", scoutv1.ApplyManifestResponse_FAILED, scoutv1.ResourceApplyResult_ACTION_UNSPECIFIED, true, "Error before action detection"},

		// Edge cases (still valid, but unusual)
		{"success+unspecified", scoutv1.ApplyManifestResponse_SUCCESS, scoutv1.ResourceApplyResult_ACTION_UNSPECIFIED, true, "GET failed but Patch succeeded"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a ResourceApplyResult with the combination
			result := &scoutv1.ResourceApplyResult{
				Status: tt.status,
				Action: tt.action,
			}

			// Verify the combination is representable
			if result.Status != tt.status {
				t.Errorf("Status mismatch: got %v, want %v", result.Status, tt.status)
			}
			if result.Action != tt.action {
				t.Errorf("Action mismatch: got %v, want %v", result.Action, tt.action)
			}

			t.Logf("Combination %s: status=%s, action=%s - %s",
				tt.name, tt.status.String(), tt.action.String(), tt.desc)
		})
	}
}

// podGVR is the GroupVersionResource used by the shared-helper and UPDATE tests.
var podGVR = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}

// newFakeDynamicClient builds a fake dynamic client seeded with the given objects.
func newFakeDynamicClient(objs ...runtime.Object) *dynamicfake.FakeDynamicClient {
	scheme := runtime.NewScheme()
	return dynamicfake.NewSimpleDynamicClient(scheme, objs...)
}

// TestSharedGVRHelper_namespacedVsClusterScoped verifies selectResourceInterface
// selects a namespaced interface for a non-empty namespace and a cluster-scoped
// interface for an empty namespace — the SAME selection apply and patch share.
func TestSharedGVRHelper_namespacedVsClusterScoped(t *testing.T) {
	// A namespaced pod in "default" and a (conceptually) cluster-scoped object
	// with the same GVR but no namespace let us prove the branch selection.
	nsPod := createTestPod("ns-pod", "default", nil)
	clusterObj := createTestPod("cluster-pod", "", nil)
	client := newFakeDynamicClient(nsPod, clusterObj)

	t.Run("namespaced selects namespaced interface", func(t *testing.T) {
		ri := selectResourceInterface(client, podGVR, "default")
		got, err := ri.Get(context.Background(), "ns-pod", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("namespaced Get failed: %v", err)
		}
		if got.GetNamespace() != "default" {
			t.Errorf("expected namespace 'default', got %q", got.GetNamespace())
		}
	})

	t.Run("empty namespace selects cluster-scoped interface", func(t *testing.T) {
		ri := selectResourceInterface(client, podGVR, "")
		got, err := ri.Get(context.Background(), "cluster-pod", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("cluster-scoped Get failed: %v", err)
		}
		if got.GetName() != "cluster-pod" {
			t.Errorf("expected 'cluster-pod', got %q", got.GetName())
		}
	})

	t.Run("apply and patch share the same selection", func(t *testing.T) {
		// Both call sites resolve identically for the same (gvr, namespace).
		a := selectResourceInterface(client, podGVR, "default")
		b := selectResourceInterface(client, podGVR, "default")
		if (a == nil) != (b == nil) {
			t.Fatal("inconsistent interface selection for identical inputs")
		}
		// Both must reach the same object.
		oa, ea := a.Get(context.Background(), "ns-pod", metav1.GetOptions{})
		ob, eb := b.Get(context.Background(), "ns-pod", metav1.GetOptions{})
		if ea != nil || eb != nil {
			t.Fatalf("Get errors: a=%v b=%v", ea, eb)
		}
		if oa.GetName() != ob.GetName() {
			t.Errorf("selections diverged: %q vs %q", oa.GetName(), ob.GetName())
		}
	})
}

// updateTestPod builds a pod carrying server-managed metadata (managedFields,
// uid, creationTimestamp) plus a resourceVersion — i.e. a non-export GetManifest
// shape that the UPDATE branch must sanitize.
func updateTestPod(name, namespace, resourceVersion string) *unstructured.Unstructured {
	pod := createTestPod(name, namespace, nil)
	pod.SetResourceVersion(resourceVersion)
	pod.SetUID("abc-123")
	pod.SetCreationTimestamp(metav1.Now())
	pod.SetManagedFields([]metav1.ManagedFieldsEntry{{Manager: "kubectl", Operation: "Update"}})
	return pod
}

// TestApplyResource_updateBranch_sanitizesServerMetadata verifies the UPDATE
// pre-step strips managedFields/uid/creationTimestamp and PRESERVES
// resourceVersion on the submitted object.
func TestApplyResource_updateBranch_sanitizesServerMetadata(t *testing.T) {
	handler := createTestHandler()
	pod := updateTestPod("up-pod", "default", "1001")
	// Seed so the GET-before sees an existing object (action=UPDATED) and Update succeeds.
	seed := updateTestPod("up-pod", "default", "1001")
	client := newFakeDynamicClient(seed)

	_, err := handler.applyResource(context.Background(), "test-cluster", client, pod, "scout", false, false, scoutv1.ApplyMode_UPDATE)
	if err != nil {
		t.Fatalf("UPDATE applyResource failed: %v", err)
	}

	if len(pod.GetManagedFields()) != 0 {
		t.Errorf("managedFields not stripped: %v", pod.GetManagedFields())
	}
	if pod.GetUID() != "" {
		t.Errorf("uid not stripped: %q", pod.GetUID())
	}
	if ct := pod.GetCreationTimestamp(); !ct.IsZero() {
		t.Errorf("creationTimestamp not stripped: %v", ct)
	}
	if pod.GetResourceVersion() != "1001" {
		t.Errorf("resourceVersion must be preserved, got %q", pod.GetResourceVersion())
	}
}

// TestApplyResource_updateBranch_missingResourceVersion verifies UPDATE with an
// empty resourceVersion returns an "invalid argument" error and performs no Update.
func TestApplyResource_updateBranch_missingResourceVersion(t *testing.T) {
	handler := createTestHandler()
	pod := createTestPod("no-rv", "default", nil) // no resourceVersion
	client := newFakeDynamicClient()

	var updateCalled bool
	client.PrependReactor("update", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		updateCalled = true
		return false, nil, nil
	})

	_, err := handler.applyResource(context.Background(), "test-cluster", client, pod, "scout", false, false, scoutv1.ApplyMode_UPDATE)
	if err == nil || !strings.Contains(err.Error(), "invalid argument") {
		t.Fatalf("expected 'invalid argument' for missing resourceVersion, got: %v", err)
	}
	if updateCalled {
		t.Error("Update must NOT be called when resourceVersion is missing")
	}
}

// TestApplyResource_updateBranch_conflict verifies an optimistic-lock conflict on
// the UPDATE path maps to an error whose text contains "conflict" (→ Aborted).
func TestApplyResource_updateBranch_conflict(t *testing.T) {
	handler := createTestHandler()
	pod := updateTestPod("conflict-pod", "default", "999")
	seed := updateTestPod("conflict-pod", "default", "999")
	client := newFakeDynamicClient(seed)

	client.PrependReactor("update", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewConflict(
			schema.GroupResource{Resource: "pods"}, "conflict-pod", nil)
	})

	_, err := handler.applyResource(context.Background(), "test-cluster", client, pod, "scout", false, false, scoutv1.ApplyMode_UPDATE)
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("expected 'conflict' error on optimistic-lock failure, got: %v", err)
	}
	if !apierrors.IsConflict(err) {
		t.Errorf("error must remain apierrors.IsConflict-detectable (typed %%w preserved), got: %v", err)
	}
}
