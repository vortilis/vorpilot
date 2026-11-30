// filter_transition_extract_test.go: focused unit tests for extractNamespaceName
// (a supporting helper of filter-transition synthesis).
//
// extractNamespaceName is called from 4 hot paths (manager_bulk.go × 3,
// manager_event_handler.go × 1) when populating the new sentRecord
// {namespace, name} fields. The happy path (*unstructured.Unstructured) is
// covered transitively by bulk-sync and process-event tests; this file
// closes the residual coverage gap on the remaining three branches:
//
//   - nil object              → ("", "")
//   - map[string]any (degraded path):
//     · metadata present    → (ns, name)
//     · metadata nil        → ("", "")
//   - unknown payload type    → ("", "") fallback
//
// All four callers MUST tolerate empty strings (cluster-scoped resources
// legitimately have namespace="" — Nodes, PVs, ClusterRoles, etc.), so the
// helper's defensive zero-value returns are part of its contract.
package subscription

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestExtractNamespaceName(t *testing.T) {
	tests := []struct {
		name    string
		obj     any
		wantNS  string
		wantNam string
	}{
		{
			name:    "nil object returns empty strings",
			obj:     nil,
			wantNS:  "",
			wantNam: "",
		},
		{
			name: "unstructured with namespace and name",
			obj: &unstructured.Unstructured{Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "Pod",
				"metadata": map[string]interface{}{
					"namespace": "kube-system",
					"name":      "coredns-1",
				},
			}},
			wantNS:  "kube-system",
			wantNam: "coredns-1",
		},
		{
			name: "unstructured cluster-scoped (no namespace) returns empty ns",
			obj: &unstructured.Unstructured{Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "Node",
				"metadata": map[string]interface{}{
					"name": "worker-1",
				},
			}},
			wantNS:  "",
			wantNam: "worker-1",
		},
		{
			name: "map with metadata returns ns and name",
			obj: map[string]any{
				"apiVersion": "v1",
				"kind":       "Pod",
				"metadata": map[string]any{
					"namespace": "default",
					"name":      "test-pod",
				},
			},
			wantNS:  "default",
			wantNam: "test-pod",
		},
		{
			name: "map with nil metadata returns empty strings",
			obj: map[string]any{
				"apiVersion": "v1",
				"kind":       "Pod",
				// metadata absent → md, _ := m["metadata"].(map[string]any) yields nil
			},
			wantNS:  "",
			wantNam: "",
		},
		{
			name: "map with non-string namespace yields empty string",
			obj: map[string]any{
				"metadata": map[string]any{
					"namespace": 42, // wrong type → type assertion fails → ""
					"name":      "x",
				},
			},
			wantNS:  "",
			wantNam: "x",
		},
		{
			name:    "unknown type returns empty strings (fallback)",
			obj:     struct{ Foo string }{Foo: "bar"},
			wantNS:  "",
			wantNam: "",
		},
		{
			name:    "string type returns empty strings (fallback)",
			obj:     "not-a-k8s-object",
			wantNS:  "",
			wantNam: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotNS, gotNam := extractNamespaceName(tt.obj)
			if gotNS != tt.wantNS || gotNam != tt.wantNam {
				t.Errorf("extractNamespaceName() = (%q, %q), want (%q, %q)",
					gotNS, gotNam, tt.wantNS, tt.wantNam)
			}
		})
	}
}
