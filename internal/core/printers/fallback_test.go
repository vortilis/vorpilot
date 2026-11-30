package printers

import (
	"testing"
	"time"
)

func TestFallbackExtractor_Columns_Namespaced(t *testing.T) {
	// Even with namespaced=true, NAMESPACE column is disabled —
	// namespace is available via metadata.namespace of each object.
	f := NewFallbackExtractor(true)
	cols := f.Columns()

	if len(cols) != 2 {
		t.Fatalf("Expected 2 columns (NAME, AGE), got %d", len(cols))
	}

	expectedNames := []string{"NAME", "AGE"}
	for i, col := range cols {
		if col.Name != expectedNames[i] {
			t.Errorf("Column %d: expected name %q, got %q", i, expectedNames[i], col.Name)
		}
	}
}

func TestFallbackExtractor_Columns_ClusterScoped(t *testing.T) {
	f := NewFallbackExtractor(false)
	cols := f.Columns()

	if len(cols) != 2 {
		t.Fatalf("Expected 2 columns for cluster-scoped, got %d", len(cols))
	}

	expectedNames := []string{"NAME", "AGE"}
	for i, col := range cols {
		if col.Name != expectedNames[i] {
			t.Errorf("Column %d: expected name %q, got %q", i, expectedNames[i], col.Name)
		}
	}
}

func TestFallbackExtractor_Extract_Namespaced(t *testing.T) {
	f := NewFallbackExtractor(true)

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "my-resource",
			"namespace":         "default",
			"creationTimestamp": time.Now().Add(-5 * time.Minute).Format(time.RFC3339),
		},
	}

	result := f.Extract(obj)

	// NAMESPACE column disabled — only NAME + AGE
	if len(result.Cells) != 2 {
		t.Fatalf("Expected 2 cells (NAME, AGE), got %d", len(result.Cells))
	}

	if result.Cells[0] != "my-resource" {
		t.Errorf("Expected name 'my-resource', got %q", result.Cells[0])
	}

	// Age should contain "5m" prefix
	if len(result.Cells[1]) < 2 || result.Cells[1][:2] != "5m" {
		t.Errorf("Expected age to start with '5m', got %q", result.Cells[1])
	}

	if result.CustomResources != nil {
		t.Error("Expected nil CustomResources for fallback")
	}
}

func TestFallbackExtractor_Extract_ClusterScoped(t *testing.T) {
	f := NewFallbackExtractor(false)

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "my-node",
			"creationTimestamp": time.Now().Add(-24 * time.Hour).Format(time.RFC3339),
		},
	}

	result := f.Extract(obj)

	if len(result.Cells) != 2 {
		t.Fatalf("Expected 2 cells, got %d", len(result.Cells))
	}

	if result.Cells[0] != "my-node" {
		t.Errorf("Expected name 'my-node', got %q", result.Cells[0])
	}

	// Age should contain "24h" or day representation
	if result.Cells[1] == fallbackUnknownValue {
		t.Error("Expected age, got unknown")
	}
}

func TestFallbackExtractor_Extract_MissingData(t *testing.T) {
	f := NewFallbackExtractor(true)

	obj := map[string]any{} // Empty object

	result := f.Extract(obj)

	// NAMESPACE column disabled — only NAME + AGE
	if len(result.Cells) != 2 {
		t.Fatalf("Expected 2 cells (NAME, AGE), got %d", len(result.Cells))
	}

	if result.Cells[0] != fallbackUnknownValue {
		t.Errorf("Expected %q for missing name, got %q", fallbackUnknownValue, result.Cells[0])
	}

	if result.Cells[1] != fallbackUnknownValue {
		t.Errorf("Expected %q for missing age, got %q", fallbackUnknownValue, result.Cells[1])
	}
}

func TestFallbackExtractor_Extract_StructuredData(t *testing.T) {
	f := NewFallbackExtractor(true)

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "test-resource",
			"namespace":         "default",
			"creationTimestamp": time.Now().Format(time.RFC3339),
			"labels": map[string]any{
				"app":  "test",
				"tier": "backend",
			},
		},
	}

	result := f.Extract(obj)

	// Verify StructuredData is populated
	if result.StructuredData == nil {
		t.Fatal("Expected StructuredData to be non-nil")
	}

	// Verify labels (now map[string]any for structpb compatibility)
	labels, ok := result.StructuredData["labels"].(map[string]any)
	if !ok {
		t.Fatal("Expected structured_data to have labels")
	}
	if labels["app"] != "test" {
		t.Errorf("Expected labels['app'] = 'test', got %q", labels["app"])
	}
	if labels["tier"] != "backend" {
		t.Errorf("Expected labels['tier'] = 'backend', got %q", labels["tier"])
	}

	// Verify CreationTimestamp
	if result.CreationTimestamp.IsZero() {
		t.Error("Expected CreationTimestamp to be non-zero")
	}

	// Verify creationTimestamp in structured_data
	if _, ok := result.StructuredData["creationTimestamp"]; !ok {
		t.Error("Expected structured_data to have creationTimestamp key")
	}
}

func TestFallbackExtractor_Extract_StructuredData_NoLabels(t *testing.T) {
	f := NewFallbackExtractor(false)

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "no-labels-resource",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
	}

	result := f.Extract(obj)

	// StructuredData should have creationTimestamp even without labels
	if result.StructuredData == nil {
		t.Fatal("Expected StructuredData to be non-nil (should have creationTimestamp)")
	}
	if _, ok := result.StructuredData["creationTimestamp"]; !ok {
		t.Error("Expected structured_data to have creationTimestamp key")
	}
	// No labels key
	if _, ok := result.StructuredData["labels"]; ok {
		t.Error("Expected structured_data to NOT have labels key")
	}

	// CreationTimestamp field should still be set
	if result.CreationTimestamp.IsZero() {
		t.Error("Expected CreationTimestamp to be non-zero")
	}
}
