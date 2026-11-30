package extractors

import (
	"testing"
	"time"
)

func TestDeploymentExtractor_Columns(t *testing.T) {
	e := NewDeploymentExtractor()
	cols := e.Columns()

	if len(cols) != 8 {
		t.Fatalf("Expected 8 columns, got %d", len(cols))
	}

	expectedNames := []string{"NAME", "READY", "UP-TO-DATE", "AVAILABLE", "AGE", "CONTAINERS", "IMAGES", "SELECTOR"}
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

func TestDeploymentExtractor_Extract_FullyReady(t *testing.T) {
	e := NewDeploymentExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "nginx-deployment",
			"namespace":         "default",
			"creationTimestamp": time.Now().Add(-5 * time.Minute).Format(time.RFC3339),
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
			"updatedReplicas":   float64(3),
			"availableReplicas": float64(3),
		},
	}

	result := e.Extract(obj)

	if len(result.Cells) != 8 {
		t.Fatalf("Expected 8 cells, got %d", len(result.Cells))
	}

	// NAME
	if result.Cells[0] != "nginx-deployment" {
		t.Errorf("NAME: expected 'nginx-deployment', got %q", result.Cells[0])
	}

	// READY
	if result.Cells[1] != "3/3" {
		t.Errorf("READY: expected '3/3', got %q", result.Cells[1])
	}

	// UP-TO-DATE
	if result.Cells[2] != "3" {
		t.Errorf("UP-TO-DATE: expected '3', got %q", result.Cells[2])
	}

	// AVAILABLE
	if result.Cells[3] != "3" {
		t.Errorf("AVAILABLE: expected '3', got %q", result.Cells[3])
	}

	// AGE (should start with "5m")
	if len(result.Cells[4]) < 2 || result.Cells[4][:2] != "5m" {
		t.Errorf("AGE: expected to start with '5m', got %q", result.Cells[4])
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

func TestDeploymentExtractor_Extract_PartiallyReady(t *testing.T) {
	e := NewDeploymentExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "api-deployment",
			"creationTimestamp": time.Now().Add(-2 * time.Hour).Format(time.RFC3339),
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
							"name":  "sidecar",
							"image": "envoyproxy/envoy:v1.20",
						},
					},
				},
			},
		},
		"status": map[string]any{
			"replicas":          float64(5),
			"readyReplicas":     float64(3),
			"updatedReplicas":   float64(4),
			"availableReplicas": float64(3),
		},
	}

	result := e.Extract(obj)

	// NAME
	if result.Cells[0] != "api-deployment" {
		t.Errorf("NAME: expected 'api-deployment', got %q", result.Cells[0])
	}

	// READY
	if result.Cells[1] != "3/5" {
		t.Errorf("READY: expected '3/5', got %q", result.Cells[1])
	}

	// UP-TO-DATE
	if result.Cells[2] != "4" {
		t.Errorf("UP-TO-DATE: expected '4', got %q", result.Cells[2])
	}

	// AVAILABLE
	if result.Cells[3] != "3" {
		t.Errorf("AVAILABLE: expected '3', got %q", result.Cells[3])
	}

	// CONTAINERS (multiple)
	if result.Cells[5] != "api,sidecar" {
		t.Errorf("CONTAINERS: expected 'api,sidecar', got %q", result.Cells[5])
	}

	// IMAGES (multiple)
	if result.Cells[6] != "myapp/api:v2,envoyproxy/envoy:v1.20" {
		t.Errorf("IMAGES: expected 'myapp/api:v2,envoyproxy/envoy:v1.20', got %q", result.Cells[6])
	}

	// SELECTOR (multiple labels, sorted)
	if result.Cells[7] != "app=api,tier=backend" {
		t.Errorf("SELECTOR: expected 'app=api,tier=backend', got %q", result.Cells[7])
	}
}

func TestDeploymentExtractor_Extract_ZeroReplicas(t *testing.T) {
	e := NewDeploymentExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "scaled-down",
			"creationTimestamp": time.Now().Add(-24 * time.Hour).Format(time.RFC3339),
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
			"replicas":          float64(0),
			"readyReplicas":     float64(0),
			"updatedReplicas":   float64(0),
			"availableReplicas": float64(0),
		},
	}

	result := e.Extract(obj)

	// READY
	if result.Cells[1] != "0/0" {
		t.Errorf("READY: expected '0/0', got %q", result.Cells[1])
	}

	// UP-TO-DATE
	if result.Cells[2] != "0" {
		t.Errorf("UP-TO-DATE: expected '0', got %q", result.Cells[2])
	}
}

func TestDeploymentExtractor_Extract_MissingStatus(t *testing.T) {
	e := NewDeploymentExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "new-deployment",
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
	if result.Cells[0] != "new-deployment" {
		t.Errorf("NAME: expected 'new-deployment', got %q", result.Cells[0])
	}

	// READY (0/3 - no ready replicas yet)
	if result.Cells[1] != "0/3" {
		t.Errorf("READY: expected '0/3', got %q", result.Cells[1])
	}

	// UP-TO-DATE
	if result.Cells[2] != "0" {
		t.Errorf("UP-TO-DATE: expected '0', got %q", result.Cells[2])
	}

	// AVAILABLE
	if result.Cells[3] != "0" {
		t.Errorf("AVAILABLE: expected '0', got %q", result.Cells[3])
	}
}
