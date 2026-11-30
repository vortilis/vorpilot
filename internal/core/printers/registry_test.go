package printers

import (
	"sync"
	"testing"
)

// mockExtractor is a simple CellExtractor for testing
type mockExtractor struct {
	name    string
	columns []ColumnDef
}

func (m *mockExtractor) Columns() []ColumnDef {
	return m.columns
}

func (m *mockExtractor) Extract(obj map[string]any) ExtractionResult {
	return ExtractionResult{
		Cells:           []string{m.name},
		CustomResources: nil,
	}
}

func newMockExtractor(name string) *mockExtractor {
	return &mockExtractor{
		name: name,
		columns: []ColumnDef{
			{Name: "NAME", Type: "string", Priority: 0},
		},
	}
}

func TestRegistry_RegisterAndGet(t *testing.T) {
	fallback := newMockExtractor("fallback")
	registry := NewRegistry(fallback)

	// Register an extractor
	deploymentExtractor := newMockExtractor("deployment")
	registry.Register("apps/v1/deployments", deploymentExtractor)

	// Get registered extractor
	got, ok := registry.Get("apps/v1/deployments")
	if !ok {
		t.Error("Expected to find registered extractor")
	}
	if got != deploymentExtractor {
		t.Error("Expected to get the same extractor that was registered")
	}

	// Get unregistered extractor
	got, ok = registry.Get("apps/v1/statefulsets")
	if ok {
		t.Error("Expected not to find unregistered extractor")
	}
	if got != nil {
		t.Error("Expected nil for unregistered extractor")
	}
}

func TestRegistry_GetOrFallback(t *testing.T) {
	fallback := newMockExtractor("fallback")
	registry := NewRegistry(fallback)

	// Register an extractor
	deploymentExtractor := newMockExtractor("deployment")
	registry.Register("apps/v1/deployments", deploymentExtractor)

	// Get registered extractor
	got := registry.GetOrFallback("apps/v1/deployments", true)
	if got != deploymentExtractor {
		t.Error("Expected to get the registered extractor")
	}

	// Get fallback for unregistered extractor
	got = registry.GetOrFallback("apps/v1/statefulsets", true)
	if got != fallback {
		t.Error("Expected to get fallback extractor for unregistered GVR")
	}
}

func TestRegistry_List(t *testing.T) {
	fallback := newMockExtractor("fallback")
	registry := NewRegistry(fallback)

	// Empty registry
	gvrs := registry.List()
	if len(gvrs) != 0 {
		t.Errorf("Expected empty list, got %v", gvrs)
	}

	// Register some extractors
	registry.Register("apps/v1/deployments", newMockExtractor("deployment"))
	registry.Register("apps/v1/replicasets", newMockExtractor("replicaset"))
	registry.Register("/v1/pods", newMockExtractor("pod"))

	gvrs = registry.List()
	if len(gvrs) != 3 {
		t.Errorf("Expected 3 GVRs, got %d", len(gvrs))
	}
}

func TestRegistry_Count(t *testing.T) {
	fallback := newMockExtractor("fallback")
	registry := NewRegistry(fallback)

	if registry.Count() != 0 {
		t.Errorf("Expected count 0, got %d", registry.Count())
	}

	registry.Register("apps/v1/deployments", newMockExtractor("deployment"))
	if registry.Count() != 1 {
		t.Errorf("Expected count 1, got %d", registry.Count())
	}

	registry.Register("apps/v1/replicasets", newMockExtractor("replicaset"))
	if registry.Count() != 2 {
		t.Errorf("Expected count 2, got %d", registry.Count())
	}
}

func TestRegistry_ConcurrentAccess(t *testing.T) {
	fallback := newMockExtractor("fallback")
	registry := NewRegistry(fallback)

	// Pre-register some extractors
	registry.Register("apps/v1/deployments", newMockExtractor("deployment"))

	var wg sync.WaitGroup
	concurrency := 100

	// Concurrent reads
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			registry.Get("apps/v1/deployments")
			registry.GetOrFallback("apps/v1/statefulsets", true)
			registry.List()
			registry.Count()
		}()
	}

	// Concurrent writes
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			registry.Register("test/v1/resource"+string(rune('a'+n%26)), newMockExtractor("test"))
		}(i)
	}

	wg.Wait()

	// Verify registry is consistent
	count := registry.Count()
	if count < 1 {
		t.Errorf("Expected at least 1 extractor after concurrent access, got %d", count)
	}
}

func TestGVRKey(t *testing.T) {
	tests := []struct {
		group    string
		version  string
		resource string
		expected string
	}{
		{"apps", "v1", "deployments", "apps/v1/deployments"},
		{"apps", "v1", "replicasets", "apps/v1/replicasets"},
		{"", "v1", "pods", "/v1/pods"},
		{"", "v1", "services", "/v1/services"},
		{"batch", "v1", "jobs", "batch/v1/jobs"},
		{"networking.k8s.io", "v1", "networkpolicies", "networking.k8s.io/v1/networkpolicies"},
	}

	for _, tt := range tests {
		got := GVRKey(tt.group, tt.version, tt.resource)
		if got != tt.expected {
			t.Errorf("GVRKey(%q, %q, %q) = %q, want %q",
				tt.group, tt.version, tt.resource, got, tt.expected)
		}
	}
}
