package operations

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// TestStripVolatileMetadata tests volatile metadata field removal.
func TestStripVolatileMetadata(t *testing.T) {
	tests := []struct {
		name     string
		obj      map[string]interface{}
		wantGone []string
		wantKept []string
	}{
		{
			name: "removes managedFields and resourceVersion",
			obj: map[string]interface{}{
				"metadata": map[string]interface{}{
					"name":            "test",
					"namespace":       "default",
					"resourceVersion": "12345",
					"managedFields": []interface{}{
						map[string]interface{}{"manager": "kubectl", "time": "2026-01-01T00:00:00Z"},
					},
					"generation": int64(3),
				},
				"spec": map[string]interface{}{"replicas": float64(1)},
			},
			wantGone: []string{"resourceVersion", "managedFields"},
			wantKept: []string{"name", "namespace", "generation"},
		},
		{
			name:     "no metadata key",
			obj:      map[string]interface{}{"spec": map[string]interface{}{"replicas": float64(1)}},
			wantGone: nil,
			wantKept: nil,
		},
		{
			name:     "empty metadata",
			obj:      map[string]interface{}{"metadata": map[string]interface{}{}},
			wantGone: nil,
			wantKept: nil,
		},
		{
			name:     "metadata is not a map",
			obj:      map[string]interface{}{"metadata": "invalid"},
			wantGone: nil,
			wantKept: nil,
		},
		{
			name: "only managedFields present",
			obj: map[string]interface{}{
				"metadata": map[string]interface{}{
					"name": "test",
					"managedFields": []interface{}{
						map[string]interface{}{"manager": "scout"},
					},
				},
			},
			wantGone: []string{"managedFields"},
			wantKept: []string{"name"},
		},
		{
			name: "only resourceVersion present",
			obj: map[string]interface{}{
				"metadata": map[string]interface{}{
					"name":            "test",
					"resourceVersion": "99999",
				},
			},
			wantGone: []string{"resourceVersion"},
			wantKept: []string{"name"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stripVolatileMetadata(tt.obj)

			metadata, _ := tt.obj["metadata"].(map[string]interface{})
			for _, key := range tt.wantGone {
				if _, found := metadata[key]; found {
					t.Errorf("expected %q to be removed, but it still exists", key)
				}
			}
			for _, key := range tt.wantKept {
				if _, found := metadata[key]; !found {
					t.Errorf("expected %q to be kept, but it was removed", key)
				}
			}
		})
	}
}

// TestObjectsContentEqual tests deep comparison of unstructured objects.
func TestObjectsContentEqual(t *testing.T) {
	tests := []struct {
		name     string
		existing *unstructured.Unstructured
		result   *unstructured.Unstructured
		want     bool
	}{
		{
			name:     "identical objects",
			existing: makeObj("test", "default", map[string]interface{}{"replicas": int64(1)}),
			result:   makeObj("test", "default", map[string]interface{}{"replicas": int64(1)}),
			want:     true,
		},
		{
			name:     "different spec",
			existing: makeObj("test", "default", map[string]interface{}{"replicas": int64(1)}),
			result:   makeObj("test", "default", map[string]interface{}{"replicas": int64(5)}),
			want:     false,
		},
		{
			name: "different annotations",
			existing: makeObjWith("test", "default",
				map[string]interface{}{"replicas": int64(1)},
				map[string]string{"env": "prod"},
				nil,
			),
			result: makeObjWith("test", "default",
				map[string]interface{}{"replicas": int64(1)},
				map[string]string{"env": "staging"},
				nil,
			),
			want: false,
		},
		{
			name: "different labels",
			existing: makeObjWith("test", "default",
				map[string]interface{}{"replicas": int64(1)},
				nil,
				map[string]string{"app": "v1"},
			),
			result: makeObjWith("test", "default",
				map[string]interface{}{"replicas": int64(1)},
				nil,
				map[string]string{"app": "v2"},
			),
			want: false,
		},
		{
			name: "only managedFields differ",
			existing: makeObjWithManagedFields("test", "default",
				map[string]interface{}{"replicas": int64(1)},
				[]interface{}{map[string]interface{}{"manager": "kubectl", "time": "2026-01-01T00:00:00Z"}},
			),
			result: makeObjWithManagedFields("test", "default",
				map[string]interface{}{"replicas": int64(1)},
				[]interface{}{map[string]interface{}{"manager": "scout", "time": "2026-02-21T15:00:00Z"}},
			),
			want: true,
		},
		{
			name: "only resourceVersion differs",
			existing: makeObjWithResourceVersion("test", "default",
				map[string]interface{}{"replicas": int64(1)}, "12345"),
			result: makeObjWithResourceVersion("test", "default",
				map[string]interface{}{"replicas": int64(1)}, "12346"),
			want: true,
		},
		{
			name: "managedFields and spec differ",
			existing: makeObjWithManagedFields("test", "default",
				map[string]interface{}{"replicas": int64(1)},
				[]interface{}{map[string]interface{}{"manager": "kubectl"}},
			),
			result: makeObjWithManagedFields("test", "default",
				map[string]interface{}{"replicas": int64(5)},
				[]interface{}{map[string]interface{}{"manager": "scout"}},
			),
			want: false,
		},
		{
			name: "different generation",
			existing: makeObjWithGeneration("test", "default",
				map[string]interface{}{"replicas": int64(1)}, 3),
			result: makeObjWithGeneration("test", "default",
				map[string]interface{}{"replicas": int64(1)}, 4),
			want: false,
		},
		{
			name:     "different data (ConfigMap)",
			existing: makeConfigMap("test-cm", "default", map[string]interface{}{"key1": "value1"}),
			result:   makeConfigMap("test-cm", "default", map[string]interface{}{"key1": "value2"}),
			want:     false,
		},
		{
			name:     "identical ConfigMap",
			existing: makeConfigMap("test-cm", "default", map[string]interface{}{"key1": "value1"}),
			result:   makeConfigMap("test-cm", "default", map[string]interface{}{"key1": "value1"}),
			want:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := objectsContentEqual(tt.existing, tt.result)
			if got != tt.want {
				t.Errorf("objectsContentEqual() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestObjectsContentEqual_DoesNotMutateOriginals verifies DeepCopy safety.
func TestObjectsContentEqual_DoesNotMutateOriginals(t *testing.T) {
	existing := makeObjWithManagedFields("test", "default",
		map[string]interface{}{"replicas": int64(1)},
		[]interface{}{map[string]interface{}{"manager": "kubectl"}},
	)
	existing.SetResourceVersion("12345")

	result := makeObjWithManagedFields("test", "default",
		map[string]interface{}{"replicas": int64(1)},
		[]interface{}{map[string]interface{}{"manager": "scout"}},
	)
	result.SetResourceVersion("12345")

	// Call the function
	_ = objectsContentEqual(existing, result)

	// Verify originals are not mutated
	metadata, _, _ := unstructured.NestedMap(existing.Object, "metadata")
	if _, found := metadata["managedFields"]; !found {
		t.Error("existing object's managedFields was mutated (removed)")
	}
	if existing.GetResourceVersion() != "12345" {
		t.Error("existing object's resourceVersion was mutated")
	}

	resultMetadata, _, _ := unstructured.NestedMap(result.Object, "metadata")
	if _, found := resultMetadata["managedFields"]; !found {
		t.Error("result object's managedFields was mutated (removed)")
	}
	if result.GetResourceVersion() != "12345" {
		t.Error("result object's resourceVersion was mutated")
	}
}

// --- Test helpers ---

func makeObj(name, namespace string, spec map[string]interface{}) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion("apps/v1")
	obj.SetKind("Deployment")
	obj.SetName(name)
	obj.SetNamespace(namespace)
	if spec != nil {
		_ = unstructured.SetNestedMap(obj.Object, spec, "spec")
	}
	return obj
}

func makeObjWith(name, namespace string, spec map[string]interface{}, annotations map[string]string, labels map[string]string) *unstructured.Unstructured {
	obj := makeObj(name, namespace, spec)
	if annotations != nil {
		obj.SetAnnotations(annotations)
	}
	if labels != nil {
		obj.SetLabels(labels)
	}
	return obj
}

func makeObjWithManagedFields(name, namespace string, spec map[string]interface{}, managedFields []interface{}) *unstructured.Unstructured {
	obj := makeObj(name, namespace, spec)
	metadata, _, _ := unstructured.NestedMap(obj.Object, "metadata")
	if metadata == nil {
		metadata = make(map[string]interface{})
	}
	metadata["managedFields"] = managedFields
	_ = unstructured.SetNestedMap(obj.Object, metadata, "metadata")
	return obj
}

func makeObjWithResourceVersion(name, namespace string, spec map[string]interface{}, rv string) *unstructured.Unstructured {
	obj := makeObj(name, namespace, spec)
	obj.SetResourceVersion(rv)
	return obj
}

func makeObjWithGeneration(name, namespace string, spec map[string]interface{}, generation int64) *unstructured.Unstructured {
	obj := makeObj(name, namespace, spec)
	obj.SetGeneration(generation)
	return obj
}

func makeConfigMap(name, namespace string, data map[string]interface{}) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion("v1")
	obj.SetKind("ConfigMap")
	obj.SetName(name)
	obj.SetNamespace(namespace)
	if data != nil {
		_ = unstructured.SetNestedMap(obj.Object, data, "data")
	}
	return obj
}
