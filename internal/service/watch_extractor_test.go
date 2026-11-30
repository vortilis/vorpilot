// watch_extractor_test.go contains unit tests for getExtractor() with ParseGVR integration.
//
// Tests verify that getExtractor() correctly resolves resource types (both simple
// and extended formats) to the right CellExtractor via ClusterManager.ParseGVR().
package service

import (
	"context"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/core/printers"
	"vortilis.com/vorpilot/internal/core/printers/extractors"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/pkg/logger"
)

// mockDiscoveryClient implements kubernetes.ServerPreferredResourcesInterface
// for populating DiscoveryCache in unit tests without a real cluster.
type mockDiscoveryClient struct {
	resources []*metav1.APIResourceList
}

func (m *mockDiscoveryClient) ServerPreferredResources() ([]*metav1.APIResourceList, error) {
	return m.resources, nil
}

// setupTestWatchServiceWithParsGVR creates a WatchService with:
// - ClusterManager with populated DiscoveryCache (for ParseGVR)
// - PrinterRegistry with real extractors for tested resource types
func setupTestWatchServiceWithParseGVR(t *testing.T) *WatchService {
	t.Helper()

	testLogger, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	// Create ClusterManager without real kubeconfig
	cm, err := kubernetes.NewClusterManagerWithConfig(
		&rest.Config{Host: "https://fake-test-cluster"},
		"test-cluster",
	)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	// Populate DiscoveryCache with test resources
	cache := cm.GetOrCreateDiscoveryCache("test-cluster")
	err = cache.UpdateFromCluster(&mockDiscoveryClient{
		resources: []*metav1.APIResourceList{
			{
				GroupVersion: "v1",
				APIResources: []metav1.APIResource{
					{Name: "endpoints", Kind: "Endpoints", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "watch"}},
					{Name: "events", Kind: "Event", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "watch"}},
				},
			},
			{
				GroupVersion: "discovery.k8s.io/v1",
				APIResources: []metav1.APIResource{
					{Name: "endpointslices", Kind: "EndpointSlice", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "watch"}},
				},
			},
			{
				GroupVersion: "events.k8s.io/v1",
				APIResources: []metav1.APIResource{
					{Name: "events", Kind: "Event", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "watch"}},
				},
			},
			{
				GroupVersion: "networking.k8s.io/v1beta1",
				APIResources: []metav1.APIResource{
					{Name: "servicecidrs", Kind: "ServiceCIDR", Namespaced: false, Verbs: metav1.Verbs{"get", "list", "watch"}},
				},
			},
			{
				GroupVersion: "apps/v1",
				APIResources: []metav1.APIResource{
					{Name: "deployments", Kind: "Deployment", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "watch"}},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Failed to populate DiscoveryCache: %v", err)
	}

	// Create printer registry with real extractors
	registry := printers.NewRegistry(printers.NewFallbackExtractor(true))
	registry.Register(printers.GVRKey("", "v1", "endpoints"), extractors.NewEndpointsExtractor())
	registry.Register(printers.GVRKey("", "v1", "events"), extractors.NewEventExtractor())
	registry.Register(printers.GVRKey("discovery.k8s.io", "v1", "endpointslices"), extractors.NewEndpointSliceExtractor())
	registry.Register(printers.GVRKey("events.k8s.io", "v1", "events"), extractors.NewEventExtractor())
	registry.Register(printers.GVRKey("networking.k8s.io", "v1beta1", "servicecidrs"), extractors.NewServiceCIDRExtractor())
	registry.Register(printers.GVRKey("apps", "v1", "deployments"), extractors.NewDeploymentExtractor())

	return NewWatchService(nil, registry, cm, nil, 30*time.Second, testLogger)
}

// columnNames extracts column names from a CellExtractor for comparison.
func columnNames(ext printers.CellExtractor) []string {
	cols := ext.Columns()
	names := make([]string, len(cols))
	for i, c := range cols {
		names[i] = c.Name
	}
	return names
}

func TestGetExtractor_SimpleFormat_CoreV1(t *testing.T) {
	ws := setupTestWatchServiceWithParseGVR(t)
	ctx := context.Background()

	ext := ws.getExtractor(ctx, "test-cluster", "endpoints", false)

	cols := columnNames(ext)
	if cols[0] != "NAME" || cols[1] != "ENDPOINTS" {
		t.Errorf("Expected EndpointsExtractor columns [NAME, ENDPOINTS, ...], got %v", cols)
	}
}

func TestGetExtractor_SimpleFormat_NonCoreGroup(t *testing.T) {
	ws := setupTestWatchServiceWithParseGVR(t)
	ctx := context.Background()

	ext := ws.getExtractor(ctx, "test-cluster", "endpointslices", false)

	cols := columnNames(ext)
	// EndpointSliceExtractor has ADDRESSTYPE column (not in Endpoints or Fallback)
	found := false
	for _, c := range cols {
		if c == "ADDRESSTYPE" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("Expected EndpointSliceExtractor (with ADDRESSTYPE column), got columns: %v", cols)
	}
}

func TestGetExtractor_ExtendedFormat_MainFix(t *testing.T) {
	ws := setupTestWatchServiceWithParseGVR(t)
	ctx := context.Background()

	// This is the main fix: extended format should resolve to the same extractor
	ext := ws.getExtractor(ctx, "test-cluster", "discovery.k8s.io.endpointslices", false)

	cols := columnNames(ext)
	found := false
	for _, c := range cols {
		if c == "ADDRESSTYPE" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("Extended format 'discovery.k8s.io.endpointslices' should resolve to EndpointSliceExtractor (with ADDRESSTYPE), got columns: %v", cols)
	}
}

func TestGetExtractor_ExtendedFormat_EventCollision(t *testing.T) {
	ws := setupTestWatchServiceWithParseGVR(t)
	ctx := context.Background()

	// Extended format for events.k8s.io → should get EventExtractor
	ext := ws.getExtractor(ctx, "test-cluster", "events.k8s.io.events", false)

	cols := columnNames(ext)
	// EventExtractor has LAST SEEN, TYPE, REASON, OBJECT, MESSAGE columns
	if cols[0] != "LAST SEEN" {
		t.Errorf("Expected EventExtractor (LAST SEEN as first column), got columns: %v", cols)
	}
}

func TestGetExtractor_SimpleFormat_EventCollision(t *testing.T) {
	ws := setupTestWatchServiceWithParseGVR(t)
	ctx := context.Background()

	// Simple "events" should resolve to core v1 events → EventExtractor
	ext := ws.getExtractor(ctx, "test-cluster", "events", false)

	cols := columnNames(ext)
	if cols[0] != "LAST SEEN" {
		t.Errorf("Expected EventExtractor (LAST SEEN as first column), got columns: %v", cols)
	}
}

func TestGetExtractor_PreviouslyDeadExtractor(t *testing.T) {
	ws := setupTestWatchServiceWithParseGVR(t)
	ctx := context.Background()

	// servicecidrs was unreachable through the old switch (networking.k8s.io/v1beta1)
	// Now ParseGVR resolves it via DiscoveryCache
	ext := ws.getExtractor(ctx, "test-cluster", "servicecidrs", false)

	cols := columnNames(ext)
	// ServiceCIDRExtractor has CIDRS column
	found := false
	for _, c := range cols {
		if c == "CIDRS" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("Expected ServiceCIDRExtractor (with CIDRS column), got columns: %v", cols)
	}
}

func TestGetExtractor_UnknownResource_Fallback(t *testing.T) {
	ws := setupTestWatchServiceWithParseGVR(t)
	ctx := context.Background()

	ext := ws.getExtractor(ctx, "test-cluster", "unknown-resource-xyz", true)

	cols := columnNames(ext)
	// FallbackExtractor returns NAME, AGE (NAMESPACE column disabled —
	// namespace available via metadata.namespace of each object)
	if len(cols) != 2 || cols[0] != "NAME" || cols[1] != "AGE" {
		t.Errorf("Expected FallbackExtractor [NAME, AGE], got %v", cols)
	}
}

func TestGetExtractor_NilClusterManager_Fallback(t *testing.T) {
	testLogger, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	registry := printers.NewRegistry(printers.NewFallbackExtractor(true))
	registry.Register(printers.GVRKey("", "v1", "endpoints"), extractors.NewEndpointsExtractor())

	// nil clusterManager — should return FallbackExtractor without panic
	ws := NewWatchService(nil, registry, nil, nil, 30*time.Second, testLogger)
	ctx := context.Background()

	ext := ws.getExtractor(ctx, "test-cluster", "endpoints", true)

	cols := columnNames(ext)
	// FallbackExtractor returns NAME, AGE (NAMESPACE column disabled)
	if len(cols) != 2 || cols[0] != "NAME" || cols[1] != "AGE" {
		t.Errorf("Expected FallbackExtractor [NAME, AGE] when clusterManager=nil, got %v", cols)
	}
}

func TestGetExtractor_BothFormats_SameExtractor(t *testing.T) {
	ws := setupTestWatchServiceWithParseGVR(t)
	ctx := context.Background()

	// Both formats should resolve to the same extractor type
	simple := ws.getExtractor(ctx, "test-cluster", "endpointslices", false)
	extended := ws.getExtractor(ctx, "test-cluster", "discovery.k8s.io.endpointslices", false)

	simpleCols := columnNames(simple)
	extendedCols := columnNames(extended)

	if len(simpleCols) != len(extendedCols) {
		t.Fatalf("Column count mismatch: simple=%d, extended=%d", len(simpleCols), len(extendedCols))
	}
	for i := range simpleCols {
		if simpleCols[i] != extendedCols[i] {
			t.Errorf("Column %d mismatch: simple=%q, extended=%q", i, simpleCols[i], extendedCols[i])
		}
	}
}
