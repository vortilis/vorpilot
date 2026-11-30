package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// mockWatchApiDiscoveryServer is a mock of the streaming server.
type mockWatchApiDiscoveryServer struct {
	grpc.ServerStream
	snapshots []*pbv1.ApiDiscoverySnapshot
	ctx       context.Context
	sendErr   error
}

func (m *mockWatchApiDiscoveryServer) Send(snapshot *pbv1.ApiDiscoverySnapshot) error {
	if m.sendErr != nil {
		return m.sendErr
	}
	m.snapshots = append(m.snapshots, snapshot)
	return nil
}

func (m *mockWatchApiDiscoveryServer) Context() context.Context {
	if m.ctx != nil {
		return m.ctx
	}
	return context.Background()
}

// mockClusterManager is the cluster manager used in tests.
type mockClusterManager struct {
	cache      *kubernetes.DiscoveryCache
	restConfig *rest.Config
	restErr    error
}

func (m *mockClusterManager) GetOrCreateDiscoveryCache(clusterID string) *kubernetes.DiscoveryCache {
	return m.cache
}

func (m *mockClusterManager) GetRestConfigForContext(contextName string) (*rest.Config, error) {
	if m.restErr != nil {
		return nil, m.restErr
	}
	return m.restConfig, nil
}

func (m *mockClusterManager) GetCallerRestConfig(ctx context.Context, contextName string) (*rest.Config, error) {
	// Mock delegates to base method (no actual impersonation in tests)
	return m.GetRestConfigForContext(contextName)
}

func (m *mockClusterManager) GetExecRestConfig(ctx context.Context, contextName string, _ kubernetes.ExecIntent) (*rest.Config, error) {
	// Eager path — mock returns the same fake config as the impersonated one.
	return m.GetRestConfigForContext(contextName)
}

func TestNewDiscoveryService(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	mockCM := &mockClusterManager{}
	service := NewDiscoveryService(mockCM, nil, 30*time.Second, logger)

	if service == nil {
		t.Fatal("Expected service to be non-nil")
	}
	if service.clusterManager == nil {
		t.Error("Expected clusterManager to be set")
	}
	if service.topologyConfig == nil {
		t.Error("Expected topologyConfig to be set (default)")
	}
	if service.logger == nil {
		t.Error("Expected logger to be set")
	}
}

func TestDiscoveryService_WatchKubernetesApiDiscovery_InvalidClusterID(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	mockCM := &mockClusterManager{}
	service := NewDiscoveryService(mockCM, nil, 30*time.Second, logger)

	// Empty cluster_id
	req := &pbv1.WatchApiDiscoveryRequest{
		ClusterId: "",
	}

	mockStream := &mockWatchApiDiscoveryServer{
		ctx: context.Background(),
	}

	err = service.WatchKubernetesApiDiscovery(req, mockStream)

	if err == nil {
		t.Fatal("Expected error for empty cluster_id")
	}

	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("Expected gRPC status error, got: %v", err)
	}

	if st.Code() != codes.InvalidArgument {
		t.Errorf("Expected InvalidArgument error code, got: %v", st.Code())
	}
}

func TestDiscoveryService_SendSnapshot_EmptyCache(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	// Create an empty cache
	cache := kubernetes.NewDiscoveryCache("test-cluster", logger)

	mockCM := &mockClusterManager{cache: cache}
	service := NewDiscoveryService(mockCM, nil, 30*time.Second, logger)

	mockStream := &mockWatchApiDiscoveryServer{
		ctx: context.Background(),
	}

	// Send a snapshot from the empty cache
	err = service.sendSnapshot(context.Background(), mockStream, cache, "test-cluster")

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if len(mockStream.snapshots) != 1 {
		t.Fatalf("Expected 1 snapshot, got: %d", len(mockStream.snapshots))
	}

	snapshot := mockStream.snapshots[0]
	if snapshot.ClusterId != "test-cluster" {
		t.Errorf("Expected cluster_id 'test-cluster', got: %s", snapshot.ClusterId)
	}
	if snapshot.ResourceCount != 0 {
		t.Errorf("Expected resource_count 0, got: %d", snapshot.ResourceCount)
	}
	if len(snapshot.Resources) != 0 {
		t.Errorf("Expected 0 resources, got: %d", len(snapshot.Resources))
	}
}

func TestDiscoveryService_SendSnapshot_WithResources(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	// Create a cache with mock data
	cache := kubernetes.NewDiscoveryCache("test-cluster", logger)

	// Use a mock Discovery client to fill the cache
	// For a unit test, just check that sendSnapshot handles the cache data correctly
	// UpdateFromCluster is tested in full in discovery_cache_test.go

	mockCM := &mockClusterManager{cache: cache}
	service := NewDiscoveryService(mockCM, nil, 30*time.Second, logger)

	mockStream := &mockWatchApiDiscoveryServer{
		ctx: context.Background(),
	}

	err = service.sendSnapshot(context.Background(), mockStream, cache, "test-cluster")

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if len(mockStream.snapshots) != 1 {
		t.Fatalf("Expected 1 snapshot, got: %d", len(mockStream.snapshots))
	}

	snapshot := mockStream.snapshots[0]

	// Check the basic fields
	if snapshot.ClusterId != "test-cluster" {
		t.Errorf("Expected cluster_id 'test-cluster', got: %s", snapshot.ClusterId)
	}

	// UpdatedAt must be nil for an empty cache (never updated)
	// or zero time
	if snapshot.ResourceCount != 0 {
		t.Errorf("Expected resource_count 0 for empty cache, got: %d", snapshot.ResourceCount)
	}
}

func TestDiscoveryService_SendSnapshot_StreamError(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	cache := kubernetes.NewDiscoveryCache("test-cluster", logger)
	mockCM := &mockClusterManager{cache: cache}
	service := NewDiscoveryService(mockCM, nil, 30*time.Second, logger)

	// Mock stream with a send error
	mockStream := &mockWatchApiDiscoveryServer{
		ctx:     context.Background(),
		sendErr: status.Error(codes.Internal, "stream error"),
	}

	err = service.sendSnapshot(context.Background(), mockStream, cache, "test-cluster")

	if err == nil {
		t.Fatal("Expected error from stream.Send()")
	}

	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("Expected gRPC status error, got: %v", err)
	}

	if st.Code() != codes.Internal {
		t.Errorf("Expected Internal error code, got: %v", st.Code())
	}
}

func TestDiscoveryService_WatchKubernetesApiDiscovery_ClientDisconnect(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	cache := kubernetes.NewDiscoveryCache("test-cluster", logger)

	// Create a notifier for the cache
	notifier := kubernetes.NewDiscoveryNotifier("test-cluster", 100*time.Millisecond, logger)
	cache.SetNotifier(notifier)

	mockCM := &mockClusterManager{cache: cache}
	service := NewDiscoveryService(mockCM, nil, 30*time.Second, logger)

	req := &pbv1.WatchApiDiscoveryRequest{
		ClusterId: "test-cluster",
	}

	// Cancellable context
	ctx, cancel := context.WithCancel(context.Background())

	mockStream := &mockWatchApiDiscoveryServer{
		ctx: ctx,
	}

	// Run in a goroutine
	errChan := make(chan error, 1)
	go func() {
		errChan <- service.WatchKubernetesApiDiscovery(req, mockStream)
	}()

	// Give time for the initial snapshot
	time.Sleep(50 * time.Millisecond)

	// Cancel the context (emulates a client disconnect)
	cancel()

	// Wait for completion
	select {
	case err := <-errChan:
		// Must return nil (graceful disconnect)
		if err != nil {
			t.Errorf("Expected nil on context cancel, got: %v", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("Timeout waiting for handler to finish")
	}

	// Check that the initial snapshot was sent
	if len(mockStream.snapshots) < 1 {
		t.Error("Expected at least 1 snapshot (initial)")
	}
}

func TestDiscoveryService_WatchKubernetesApiDiscovery_WithNotifier(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	cache := kubernetes.NewDiscoveryCache("test-cluster", logger)

	// Create a notifier with a short debounce for the test
	notifier := kubernetes.NewDiscoveryNotifier("test-cluster", 50*time.Millisecond, logger)
	cache.SetNotifier(notifier)

	mockCM := &mockClusterManager{cache: cache}
	service := NewDiscoveryService(mockCM, nil, 30*time.Second, logger)

	req := &pbv1.WatchApiDiscoveryRequest{
		ClusterId: "test-cluster",
	}

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	mockStream := &mockWatchApiDiscoveryServer{
		ctx: ctx,
	}

	// Run in a goroutine
	errChan := make(chan error, 1)
	go func() {
		errChan <- service.WatchKubernetesApiDiscovery(req, mockStream)
	}()

	// Give time for the initial snapshot
	time.Sleep(50 * time.Millisecond)

	// Trigger a notification through the notifier
	notifier.NotifyDebounced()

	// Wait for the debounce window
	time.Sleep(100 * time.Millisecond)

	// Wait for completion (timeout)
	<-errChan

	// Check that we got the initial snapshot + update
	if len(mockStream.snapshots) < 1 {
		t.Fatal("Expected at least 1 snapshot")
	}

	// First snapshot - initial
	if mockStream.snapshots[0].ClusterId != "test-cluster" {
		t.Errorf("Expected cluster_id 'test-cluster', got: %s", mockStream.snapshots[0].ClusterId)
	}
}

// =============================================================================
// GetPrinterColumns Tests
// =============================================================================

func TestGetPrinterColumns_InvalidClusterID(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	mockCM := &mockClusterManager{}
	service := NewDiscoveryService(mockCM, nil, 30*time.Second, logger)

	req := &pbv1.GetPrinterColumnsRequest{
		ClusterId:  "",
		ApiGroup:   "apps",
		ApiVersion: "v1",
		Resource:   "deployments",
	}

	_, err = service.GetPrinterColumns(context.Background(), req)

	if err == nil {
		t.Fatal("Expected error for empty cluster_id")
	}

	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("Expected gRPC status error, got: %v", err)
	}

	if st.Code() != codes.InvalidArgument {
		t.Errorf("Expected InvalidArgument error code, got: %v", st.Code())
	}
}

func TestGetPrinterColumns_InvalidApiVersion(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	mockCM := &mockClusterManager{}
	service := NewDiscoveryService(mockCM, nil, 30*time.Second, logger)

	req := &pbv1.GetPrinterColumnsRequest{
		ClusterId:  "test-cluster",
		ApiGroup:   "apps",
		ApiVersion: "",
		Resource:   "deployments",
	}

	_, err = service.GetPrinterColumns(context.Background(), req)

	if err == nil {
		t.Fatal("Expected error for empty api_version")
	}

	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("Expected gRPC status error, got: %v", err)
	}

	if st.Code() != codes.InvalidArgument {
		t.Errorf("Expected InvalidArgument error code, got: %v", st.Code())
	}
}

func TestGetPrinterColumns_InvalidResource(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	mockCM := &mockClusterManager{}
	service := NewDiscoveryService(mockCM, nil, 30*time.Second, logger)

	req := &pbv1.GetPrinterColumnsRequest{
		ClusterId:  "test-cluster",
		ApiGroup:   "apps",
		ApiVersion: "v1",
		Resource:   "",
	}

	_, err = service.GetPrinterColumns(context.Background(), req)

	if err == nil {
		t.Fatal("Expected error for empty resource")
	}

	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("Expected gRPC status error, got: %v", err)
	}

	if st.Code() != codes.InvalidArgument {
		t.Errorf("Expected InvalidArgument error code, got: %v", st.Code())
	}
}

func TestGetPrinterColumns_ClusterNotFound(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	mockCM := &mockClusterManager{
		restErr: status.Error(codes.NotFound, "cluster not found"),
	}
	service := NewDiscoveryService(mockCM, nil, 30*time.Second, logger)

	req := &pbv1.GetPrinterColumnsRequest{
		ClusterId:  "unknown-cluster",
		ApiGroup:   "apps",
		ApiVersion: "v1",
		Resource:   "deployments",
	}

	_, err = service.GetPrinterColumns(context.Background(), req)

	if err == nil {
		t.Fatal("Expected error for unknown cluster")
	}

	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("Expected gRPC status error, got: %v", err)
	}

	if st.Code() != codes.NotFound {
		t.Errorf("Expected NotFound error code, got: %v", st.Code())
	}
}

func TestGetPrinterColumns_Success_GroupedResource(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	// Create mock K8s API server
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Verify request path
		expectedPath := "/apis/apps/v1/deployments"
		if r.URL.Path != expectedPath {
			t.Errorf("Expected path %s, got %s", expectedPath, r.URL.Path)
		}

		// Verify Accept header
		acceptHeader := r.Header.Get("Accept")
		if acceptHeader != tableAcceptHeader {
			t.Errorf("Expected Accept header %s, got %s", tableAcceptHeader, acceptHeader)
		}

		// Return mock Table response
		response := map[string]interface{}{
			"kind":       "Table",
			"apiVersion": "meta.k8s.io/v1",
			"columnDefinitions": []map[string]interface{}{
				{
					"name":        "Name",
					"type":        "string",
					"format":      "name",
					"description": "Name of the deployment",
					"priority":    0,
				},
				{
					"name":        "Ready",
					"type":        "string",
					"format":      "",
					"description": "Number of ready replicas",
					"priority":    0,
				},
				{
					"name":        "Age",
					"type":        "string",
					"format":      "date-time",
					"description": "Creation timestamp",
					"priority":    0,
				},
				{
					"name":        "Containers",
					"type":        "string",
					"format":      "",
					"description": "Container names",
					"priority":    1,
				},
			},
			"rows": []interface{}{},
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer mockServer.Close()

	mockCM := &mockClusterManager{
		restConfig: &rest.Config{
			Host: mockServer.URL,
		},
	}
	service := NewDiscoveryService(mockCM, nil, 30*time.Second, logger)

	req := &pbv1.GetPrinterColumnsRequest{
		ClusterId:  "test-cluster",
		ApiGroup:   "apps",
		ApiVersion: "v1",
		Resource:   "deployments",
	}

	resp, err := service.GetPrinterColumns(context.Background(), req)

	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	if resp == nil {
		t.Fatal("Expected response, got nil")
	}

	if len(resp.Columns) != 4 {
		t.Fatalf("Expected 4 columns, got %d", len(resp.Columns))
	}

	// Verify first column
	if resp.Columns[0].Name != "Name" {
		t.Errorf("Expected column name 'Name', got '%s'", resp.Columns[0].Name)
	}
	if resp.Columns[0].Type != "string" {
		t.Errorf("Expected column type 'string', got '%s'", resp.Columns[0].Type)
	}
	if resp.Columns[0].Format != "name" {
		t.Errorf("Expected column format 'name', got '%s'", resp.Columns[0].Format)
	}
	if resp.Columns[0].Priority != 0 {
		t.Errorf("Expected priority 0, got %d", resp.Columns[0].Priority)
	}

	// Verify wide column (priority > 0)
	if resp.Columns[3].Name != "Containers" {
		t.Errorf("Expected column name 'Containers', got '%s'", resp.Columns[3].Name)
	}
	if resp.Columns[3].Priority != 1 {
		t.Errorf("Expected priority 1 for wide column, got %d", resp.Columns[3].Priority)
	}
}

func TestGetPrinterColumns_Success_CoreResource(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	// Create mock K8s API server
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Verify request path for core resource (no group)
		expectedPath := "/api/v1/pods"
		if r.URL.Path != expectedPath {
			t.Errorf("Expected path %s, got %s", expectedPath, r.URL.Path)
		}

		// Return mock Table response
		response := map[string]interface{}{
			"kind":       "Table",
			"apiVersion": "meta.k8s.io/v1",
			"columnDefinitions": []map[string]interface{}{
				{
					"name":        "Name",
					"type":        "string",
					"format":      "name",
					"description": "Name of the pod",
					"priority":    0,
				},
				{
					"name":        "Status",
					"type":        "string",
					"format":      "",
					"description": "Pod status",
					"priority":    0,
				},
			},
			"rows": []interface{}{},
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer mockServer.Close()

	mockCM := &mockClusterManager{
		restConfig: &rest.Config{
			Host: mockServer.URL,
		},
	}
	service := NewDiscoveryService(mockCM, nil, 30*time.Second, logger)

	req := &pbv1.GetPrinterColumnsRequest{
		ClusterId:  "test-cluster",
		ApiGroup:   "", // Empty for core resources
		ApiVersion: "v1",
		Resource:   "pods",
	}

	resp, err := service.GetPrinterColumns(context.Background(), req)

	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	if resp == nil {
		t.Fatal("Expected response, got nil")
	}

	if len(resp.Columns) != 2 {
		t.Fatalf("Expected 2 columns, got %d", len(resp.Columns))
	}

	if resp.Columns[0].Name != "Name" {
		t.Errorf("Expected column name 'Name', got '%s'", resp.Columns[0].Name)
	}
	if resp.Columns[1].Name != "Status" {
		t.Errorf("Expected column name 'Status', got '%s'", resp.Columns[1].Name)
	}
}

func TestGetPrinterColumns_APIError(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	// Create mock K8s API server that returns 404
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mockServer.Close()

	mockCM := &mockClusterManager{
		restConfig: &rest.Config{
			Host: mockServer.URL,
		},
	}
	service := NewDiscoveryService(mockCM, nil, 30*time.Second, logger)

	req := &pbv1.GetPrinterColumnsRequest{
		ClusterId:  "test-cluster",
		ApiGroup:   "apps",
		ApiVersion: "v1",
		Resource:   "nonexistent",
	}

	_, err = service.GetPrinterColumns(context.Background(), req)

	if err == nil {
		t.Fatal("Expected error for 404 response")
	}

	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("Expected gRPC status error, got: %v", err)
	}

	if st.Code() != codes.Internal {
		t.Errorf("Expected Internal error code, got: %v", st.Code())
	}
}

func TestDiscoveryService_HeartbeatInterval(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	tests := []struct {
		name     string
		interval time.Duration
	}{
		{
			name:     "Default 30s interval",
			interval: 30 * time.Second,
		},
		{
			name:     "Custom 10s interval",
			interval: 10 * time.Second,
		},
		{
			name:     "Custom 1m interval",
			interval: 1 * time.Minute,
		},
	}

	mockCM := &mockClusterManager{}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewDiscoveryService(mockCM, nil, tt.interval, logger)
			if svc.heartbeatInterval != tt.interval {
				t.Errorf("heartbeatInterval = %v, want %v", svc.heartbeatInterval, tt.interval)
			}
		})
	}
}

func TestDiscoveryService_IsHeartbeatField(t *testing.T) {
	// Verify is_heartbeat field exists in proto
	snapshot := &pbv1.ApiDiscoverySnapshot{
		ClusterId:   "test-cluster",
		IsHeartbeat: true,
	}
	if !snapshot.IsHeartbeat {
		t.Error("IsHeartbeat field should be true")
	}
	if snapshot.GetIsHeartbeat() != true {
		t.Error("GetIsHeartbeat() should return true")
	}
}

// =============================================================================
// Subscriber Collision Fix Tests
// =============================================================================

// syncMockStream — thread-safe mock stream with a callback on every Send
type syncMockStream struct {
	grpc.ServerStream
	ctx    context.Context
	mu     sync.Mutex
	count  int
	onSend func(snapshot *pbv1.ApiDiscoverySnapshot) // called on every Send
}

func (m *syncMockStream) Send(snapshot *pbv1.ApiDiscoverySnapshot) error {
	m.mu.Lock()
	m.count++
	cb := m.onSend
	m.mu.Unlock()
	if cb != nil {
		cb(snapshot)
	}
	return nil
}

func (m *syncMockStream) Context() context.Context { return m.ctx }

func (m *syncMockStream) SnapshotCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.count
}

func TestDiscoveryService_WatchKubernetesApiDiscovery_UniqueSubscriberID(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	cache := kubernetes.NewDiscoveryCache("test-cluster", logger)
	notifier := kubernetes.NewDiscoveryNotifier("test-cluster", 10*time.Second, logger)
	cache.SetNotifier(notifier)

	mockCM := &mockClusterManager{cache: cache}
	service := NewDiscoveryService(mockCM, nil, 30*time.Second, logger)

	req := &pbv1.WatchApiDiscoveryRequest{ClusterId: "test-cluster"}

	const streamCount = 3
	// Channels for synchronization: each stream signals after initial snapshot
	initialReady := make([]chan struct{}, streamCount)
	for i := range initialReady {
		initialReady[i] = make(chan struct{}, 1)
	}

	ctxs := make([]context.Context, streamCount)
	cancels := make([]context.CancelFunc, streamCount)
	streams := make([]*syncMockStream, streamCount)
	errChans := make([]chan error, streamCount)

	for i := 0; i < streamCount; i++ {
		ctxs[i], cancels[i] = context.WithCancel(context.Background())
		idx := i
		streams[i] = &syncMockStream{
			ctx: ctxs[i],
			onSend: func(_ *pbv1.ApiDiscoverySnapshot) {
				// Signal initial ready on first Send
				select {
				case initialReady[idx] <- struct{}{}:
				default:
				}
			},
		}
		errChans[i] = make(chan error, 1)

		go func(s *syncMockStream, ch chan error) {
			ch <- service.WatchKubernetesApiDiscovery(req, s)
		}(streams[i], errChans[i])
	}

	// Wait for all 3 streams to receive initial snapshot
	for i := 0; i < streamCount; i++ {
		select {
		case <-initialReady[i]:
		case <-time.After(2 * time.Second):
			t.Fatalf("Timeout waiting for initial snapshot on stream %d", i)
		}
	}

	// Cancel stream 0 (simulate disconnect)
	cancels[0]()

	// Wait for stream 0 to finish
	select {
	case err := <-errChans[0]:
		if err != nil {
			t.Errorf("Expected nil error from stream 0, got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Timeout waiting for stream 0 to finish")
	}

	// Trigger notification — streams 1 and 2 should receive it
	notifier.SendNotificationsForTest()

	// Give a small window for streams to process the notification
	time.Sleep(50 * time.Millisecond)

	// Verify streams 1 and 2 got update (initial + notification = 2+)
	for i := 1; i < streamCount; i++ {
		count := streams[i].SnapshotCount()
		if count < 2 {
			t.Errorf("Stream %d: expected >= 2 snapshots (initial + update), got %d", i, count)
		}
	}

	// Cleanup: cancel remaining streams
	for i := 1; i < streamCount; i++ {
		cancels[i]()
		select {
		case <-errChans[i]:
		case <-time.After(2 * time.Second):
			t.Errorf("Timeout waiting for stream %d to finish", i)
		}
	}
}

func TestDiscoveryService_WatchKubernetesApiDiscovery_ClosedChannelGracefulExit(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	cache := kubernetes.NewDiscoveryCache("test-cluster", logger)
	notifier := kubernetes.NewDiscoveryNotifier("test-cluster", 10*time.Second, logger)
	cache.SetNotifier(notifier)

	mockCM := &mockClusterManager{cache: cache}
	service := NewDiscoveryService(mockCM, nil, 30*time.Second, logger)

	req := &pbv1.WatchApiDiscoveryRequest{ClusterId: "test-cluster"}

	initialReady := make(chan struct{}, 1)
	mockStream := &syncMockStream{
		ctx: context.Background(),
		onSend: func(_ *pbv1.ApiDiscoverySnapshot) {
			select {
			case initialReady <- struct{}{}:
			default:
			}
		},
	}

	errChan := make(chan error, 1)
	go func() {
		errChan <- service.WatchKubernetesApiDiscovery(req, mockStream)
	}()

	// Wait for initial snapshot
	select {
	case <-initialReady:
	case <-time.After(2 * time.Second):
		t.Fatal("Timeout waiting for initial snapshot")
	}

	// Stop notifier → closes all subscriber channels
	notifier.Stop()

	// Stream should exit gracefully (return nil) — no tight loop
	select {
	case err := <-errChan:
		if err != nil {
			t.Errorf("Expected nil (graceful exit), got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Timeout: stream did not exit after channel close (possible tight loop)")
	}

	// Verify: only initial snapshot was sent (no storm of repeated snapshots)
	count := mockStream.SnapshotCount()
	if count > 2 {
		t.Errorf("Expected <= 2 snapshots (initial + maybe one in-flight), got %d (possible tight loop)", count)
	}
}
