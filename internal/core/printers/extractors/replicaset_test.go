package extractors

import (
	"testing"
	"time"
)

func TestReplicaSetExtractor_Columns(t *testing.T) {
	e := NewReplicaSetExtractor()
	cols := e.Columns()

	if len(cols) != 8 {
		t.Fatalf("Expected 8 columns, got %d", len(cols))
	}

	expectedNames := []string{"NAME", "DESIRED", "CURRENT", "READY", "AGE", "CONTAINERS", "IMAGES", "SELECTOR"}
	for i, col := range cols {
		if col.Name != expectedNames[i] {
			t.Errorf("Column %d: expected name %q, got %q", i, expectedNames[i], col.Name)
		}
	}

	// First 5 columns should have priority 0 (default view)
	for i := 0; i < 5; i++ {
		if cols[i].Priority != 0 {
			t.Errorf("Column %d (%s): expected priority 0, got %d", i, cols[i].Name, cols[i].Priority)
		}
	}

	// Last 3 columns should have priority 1 (wide view)
	for i := 5; i < 8; i++ {
		if cols[i].Priority != 1 {
			t.Errorf("Column %d (%s): expected priority 1, got %d", i, cols[i].Name, cols[i].Priority)
		}
	}
}

func TestReplicaSetExtractor_Extract_FullyReady(t *testing.T) {
	e := NewReplicaSetExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "nginx-replicaset-abc123",
			"namespace":         "default",
			"creationTimestamp": time.Now().Add(-10 * time.Minute).Format(time.RFC3339),
		},
		"spec": map[string]any{
			"replicas": float64(3),
			"selector": map[string]any{
				"matchLabels": map[string]any{
					"app": "nginx",
				},
			},
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{
							"name":  "nginx",
							"image": "nginx:1.21",
						},
					},
				},
			},
		},
		"status": map[string]any{
			"replicas":          float64(3),
			"readyReplicas":     float64(3),
			"availableReplicas": float64(3),
		},
	}

	result := e.Extract(obj)

	if len(result.Cells) != 8 {
		t.Fatalf("Expected 8 cells, got %d", len(result.Cells))
	}

	// NAME
	if result.Cells[0] != "nginx-replicaset-abc123" {
		t.Errorf("NAME: expected 'nginx-replicaset-abc123', got %q", result.Cells[0])
	}

	// DESIRED
	if result.Cells[1] != "3" {
		t.Errorf("DESIRED: expected '3', got %q", result.Cells[1])
	}

	// CURRENT
	if result.Cells[2] != "3" {
		t.Errorf("CURRENT: expected '3', got %q", result.Cells[2])
	}

	// READY
	if result.Cells[3] != "3" {
		t.Errorf("READY: expected '3', got %q", result.Cells[3])
	}

	// AGE (should start with "10m")
	if len(result.Cells[4]) < 3 || result.Cells[4][:3] != "10m" {
		t.Errorf("AGE: expected to start with '10m', got %q", result.Cells[4])
	}

	// CONTAINERS
	if result.Cells[5] != "nginx" {
		t.Errorf("CONTAINERS: expected 'nginx', got %q", result.Cells[5])
	}

	// IMAGES
	if result.Cells[6] != "nginx:1.21" {
		t.Errorf("IMAGES: expected 'nginx:1.21', got %q", result.Cells[6])
	}

	// SELECTOR
	if result.Cells[7] != "app=nginx" {
		t.Errorf("SELECTOR: expected 'app=nginx', got %q", result.Cells[7])
	}
}

func TestReplicaSetExtractor_Extract_PartiallyReady(t *testing.T) {
	e := NewReplicaSetExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "api-rs-xyz789",
			"creationTimestamp": time.Now().Add(-30 * time.Minute).Format(time.RFC3339),
		},
		"spec": map[string]any{
			"replicas": float64(5),
			"selector": map[string]any{
				"matchLabels": map[string]any{
					"app":  "api",
					"tier": "backend",
				},
			},
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{
							"name":  "api",
							"image": "myapp/api:v2",
						},
						map[string]any{
							"name":  "metrics",
							"image": "prom/statsd-exporter:v0.22",
						},
					},
				},
			},
		},
		"status": map[string]any{
			"replicas":      float64(4),
			"readyReplicas": float64(2),
		},
	}

	result := e.Extract(obj)

	// DESIRED
	if result.Cells[1] != "5" {
		t.Errorf("DESIRED: expected '5', got %q", result.Cells[1])
	}

	// CURRENT
	if result.Cells[2] != "4" {
		t.Errorf("CURRENT: expected '4', got %q", result.Cells[2])
	}

	// READY
	if result.Cells[3] != "2" {
		t.Errorf("READY: expected '2', got %q", result.Cells[3])
	}

	// CONTAINERS (multiple)
	if result.Cells[5] != "api,metrics" {
		t.Errorf("CONTAINERS: expected 'api,metrics', got %q", result.Cells[5])
	}

	// IMAGES (multiple)
	if result.Cells[6] != "myapp/api:v2,prom/statsd-exporter:v0.22" {
		t.Errorf("IMAGES: expected 'myapp/api:v2,prom/statsd-exporter:v0.22', got %q", result.Cells[6])
	}

	// SELECTOR (multiple labels, sorted)
	if result.Cells[7] != "app=api,tier=backend" {
		t.Errorf("SELECTOR: expected 'app=api,tier=backend', got %q", result.Cells[7])
	}
}

func TestReplicaSetExtractor_Extract_ZeroReplicas(t *testing.T) {
	e := NewReplicaSetExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "scaled-down-rs",
			"creationTimestamp": time.Now().Add(-48 * time.Hour).Format(time.RFC3339),
		},
		"spec": map[string]any{
			"replicas": float64(0),
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{"name": "app", "image": "app:latest"},
					},
				},
			},
		},
		"status": map[string]any{
			"replicas":      float64(0),
			"readyReplicas": float64(0),
		},
	}

	result := e.Extract(obj)

	// DESIRED
	if result.Cells[1] != "0" {
		t.Errorf("DESIRED: expected '0', got %q", result.Cells[1])
	}

	// CURRENT
	if result.Cells[2] != "0" {
		t.Errorf("CURRENT: expected '0', got %q", result.Cells[2])
	}

	// READY
	if result.Cells[3] != "0" {
		t.Errorf("READY: expected '0', got %q", result.Cells[3])
	}
}

func TestReplicaSetExtractor_Extract_MissingStatus(t *testing.T) {
	e := NewReplicaSetExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "new-rs",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"replicas": float64(3),
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{"name": "app", "image": "app:v1"},
					},
				},
			},
		},
		// No status yet (newly created)
	}

	result := e.Extract(obj)

	// NAME
	if result.Cells[0] != "new-rs" {
		t.Errorf("NAME: expected 'new-rs', got %q", result.Cells[0])
	}

	// DESIRED
	if result.Cells[1] != "3" {
		t.Errorf("DESIRED: expected '3', got %q", result.Cells[1])
	}

	// CURRENT (0 - no status yet)
	if result.Cells[2] != "0" {
		t.Errorf("CURRENT: expected '0', got %q", result.Cells[2])
	}

	// READY (0 - no status yet)
	if result.Cells[3] != "0" {
		t.Errorf("READY: expected '0', got %q", result.Cells[3])
	}
}
