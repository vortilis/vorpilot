package printers

import (
	"testing"
	"time"
)

func TestNewCRDExtractor_BasicColumns(t *testing.T) {
	columns := []CRDColumn{
		{
			Name:     "STATUS",
			Type:     "string",
			JSONPath: ".status.phase",
		},
		{
			Name:     "REPLICAS",
			Type:     "integer",
			JSONPath: ".spec.replicas",
		},
	}

	extractor, err := NewCRDExtractor(columns)
	if err != nil {
		t.Fatalf("NewCRDExtractor failed: %v", err)
	}

	cols := extractor.Columns()
	// Should have NAME + STATUS + REPLICAS + AGE = 4
	if len(cols) != 4 {
		t.Fatalf("Expected 4 columns, got %d", len(cols))
	}

	expectedNames := []string{"NAME", "STATUS", "REPLICAS", "AGE"}
	for i, col := range cols {
		if col.Name != expectedNames[i] {
			t.Errorf("Column %d: expected %q, got %q", i, expectedNames[i], col.Name)
		}
	}
}

func TestNewCRDExtractor_WithAge(t *testing.T) {
	columns := []CRDColumn{
		{
			Name:     "AGE",
			Type:     "date",
			JSONPath: ".metadata.creationTimestamp",
		},
		{
			Name:     "STATUS",
			Type:     "string",
			JSONPath: ".status.phase",
		},
	}

	extractor, err := NewCRDExtractor(columns)
	if err != nil {
		t.Fatalf("NewCRDExtractor failed: %v", err)
	}

	cols := extractor.Columns()
	// Should have NAME + AGE + STATUS = 3 (AGE not duplicated)
	if len(cols) != 3 {
		t.Fatalf("Expected 3 columns, got %d", len(cols))
	}
}

func TestNewCRDExtractor_InvalidJSONPath(t *testing.T) {
	columns := []CRDColumn{
		{
			Name:     "STATUS",
			Type:     "string",
			JSONPath: ".status[invalid", // Invalid jsonPath
		},
	}

	_, err := NewCRDExtractor(columns)
	if err == nil {
		t.Fatal("Expected error for invalid jsonPath")
	}
}

func TestCRDExtractor_Extract(t *testing.T) {
	columns := []CRDColumn{
		{
			Name:     "STATUS",
			Type:     "string",
			JSONPath: ".status.phase",
		},
		{
			Name:     "REPLICAS",
			Type:     "integer",
			JSONPath: ".spec.replicas",
		},
	}

	extractor, err := NewCRDExtractor(columns)
	if err != nil {
		t.Fatalf("NewCRDExtractor failed: %v", err)
	}

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "my-resource",
			"creationTimestamp": time.Now().Add(-10 * time.Minute).Format(time.RFC3339),
		},
		"spec": map[string]any{
			"replicas": float64(3), // JSON numbers are float64
		},
		"status": map[string]any{
			"phase": "Running",
		},
	}

	result := extractor.Extract(obj)

	if len(result.Cells) != 4 {
		t.Fatalf("Expected 4 cells, got %d", len(result.Cells))
	}

	// NAME
	if result.Cells[0] != "my-resource" {
		t.Errorf("Expected name 'my-resource', got %q", result.Cells[0])
	}

	// STATUS
	if result.Cells[1] != "Running" {
		t.Errorf("Expected status 'Running', got %q", result.Cells[1])
	}

	// REPLICAS
	if result.Cells[2] != "3" {
		t.Errorf("Expected replicas '3', got %q", result.Cells[2])
	}

	// AGE should be ~10m
	if len(result.Cells[3]) < 2 {
		t.Errorf("Expected age, got %q", result.Cells[3])
	}
}

func TestCRDExtractor_ExtractNested(t *testing.T) {
	columns := []CRDColumn{
		{
			Name:     "VERSION",
			Type:     "string",
			JSONPath: ".spec.version.major",
		},
	}

	extractor, err := NewCRDExtractor(columns)
	if err != nil {
		t.Fatalf("NewCRDExtractor failed: %v", err)
	}

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "my-resource",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"version": map[string]any{
				"major": "v2",
			},
		},
	}

	result := extractor.Extract(obj)

	if result.Cells[1] != "v2" {
		t.Errorf("Expected version 'v2', got %q", result.Cells[1])
	}
}

func TestCRDExtractor_ExtractMissing(t *testing.T) {
	columns := []CRDColumn{
		{
			Name:     "STATUS",
			Type:     "string",
			JSONPath: ".status.phase",
		},
	}

	extractor, err := NewCRDExtractor(columns)
	if err != nil {
		t.Fatalf("NewCRDExtractor failed: %v", err)
	}

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "my-resource",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		// No status field
	}

	result := extractor.Extract(obj)

	if result.Cells[1] != "<unknown>" {
		t.Errorf("Expected '<unknown>' for missing field, got %q", result.Cells[1])
	}
}

func TestParseCRDColumnsFromSpec_V1(t *testing.T) {
	spec := map[string]any{
		"versions": []any{
			map[string]any{
				"name": "v1",
				"additionalPrinterColumns": []any{
					map[string]any{
						"name":     "Status",
						"type":     "string",
						"jsonPath": ".status.phase",
						"priority": float64(0),
					},
					map[string]any{
						"name":     "Age",
						"type":     "date",
						"jsonPath": ".metadata.creationTimestamp",
					},
				},
			},
		},
	}

	columns, err := ParseCRDColumnsFromSpec(spec)
	if err != nil {
		t.Fatalf("ParseCRDColumnsFromSpec failed: %v", err)
	}

	if len(columns) != 2 {
		t.Fatalf("Expected 2 columns, got %d", len(columns))
	}

	if columns[0].Name != "Status" {
		t.Errorf("Expected first column name 'Status', got %q", columns[0].Name)
	}

	if columns[0].JSONPath != ".status.phase" {
		t.Errorf("Expected jsonPath '.status.phase', got %q", columns[0].JSONPath)
	}
}

func TestParseCRDColumnsFromSpec_V1Beta1(t *testing.T) {
	spec := map[string]any{
		"additionalPrinterColumns": []any{
			map[string]any{
				"name":     "Status",
				"type":     "string",
				"jsonPath": ".status.phase",
			},
		},
	}

	columns, err := ParseCRDColumnsFromSpec(spec)
	if err != nil {
		t.Fatalf("ParseCRDColumnsFromSpec failed: %v", err)
	}

	if len(columns) != 1 {
		t.Fatalf("Expected 1 column, got %d", len(columns))
	}

	if columns[0].Name != "Status" {
		t.Errorf("Expected column name 'Status', got %q", columns[0].Name)
	}
}

func TestParseCRDColumnsFromSpec_Empty(t *testing.T) {
	spec := map[string]any{}

	columns, err := ParseCRDColumnsFromSpec(spec)
	if err != nil {
		t.Fatalf("ParseCRDColumnsFromSpec failed: %v", err)
	}

	if columns != nil {
		t.Errorf("Expected nil columns for empty spec, got %v", columns)
	}
}

func TestFormatValue(t *testing.T) {
	// This is tested indirectly through Extract tests
	// but we can add some edge cases here if needed
}

func TestCRDExtractor_Extract_StructuredData(t *testing.T) {
	columns := []CRDColumn{
		{
			Name:     "STATUS",
			Type:     "string",
			JSONPath: ".status.phase",
		},
	}

	extractor, err := NewCRDExtractor(columns)
	if err != nil {
		t.Fatalf("NewCRDExtractor failed: %v", err)
	}

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "my-custom-resource",
			"creationTimestamp": time.Now().Format(time.RFC3339),
			"labels": map[string]any{
				"app":     "custom",
				"version": "v2",
			},
		},
		"status": map[string]any{
			"phase": "Active",
		},
	}

	result := extractor.Extract(obj)

	// Verify StructuredData is populated
	if result.StructuredData == nil {
		t.Fatal("Expected StructuredData to be non-nil")
	}

	// Verify labels (now map[string]any for structpb compatibility)
	labels, ok := result.StructuredData["labels"].(map[string]any)
	if !ok {
		t.Fatal("Expected structured_data to have labels")
	}
	if labels["app"] != "custom" {
		t.Errorf("Expected labels['app'] = 'custom', got %q", labels["app"])
	}
	if labels["version"] != "v2" {
		t.Errorf("Expected labels['version'] = 'v2', got %q", labels["version"])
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

func TestCRDExtractor_Extract_StructuredData_NoLabels(t *testing.T) {
	columns := []CRDColumn{
		{
			Name:     "STATUS",
			Type:     "string",
			JSONPath: ".status.phase",
		},
	}

	extractor, err := NewCRDExtractor(columns)
	if err != nil {
		t.Fatalf("NewCRDExtractor failed: %v", err)
	}

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "no-labels-crd",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"status": map[string]any{
			"phase": "Pending",
		},
	}

	result := extractor.Extract(obj)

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
