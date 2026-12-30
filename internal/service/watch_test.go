package service

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/core/printers"
	"vortilis.com/vorpilot/internal/core/subscription"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/pkg/logger"
)

// MockWatchResourcesServer implements pbv1.WatchService_WatchResourcesServer for tests.
type MockWatchResourcesServer struct {
	grpc.ServerStream
	ctx     context.Context
	updates []*pbv1.ResourceUpdate
}

func (m *MockWatchResourcesServer) Context() context.Context {
	return m.ctx
}

func (m *MockWatchResourcesServer) Send(update *pbv1.ResourceUpdate) error {
	m.updates = append(m.updates, update)
	return nil
}

func (m *MockWatchResourcesServer) SetHeader(metadata.MD) error  { return nil }
func (m *MockWatchResourcesServer) SendHeader(metadata.MD) error { return nil }
func (m *MockWatchResourcesServer) SetTrailer(metadata.MD)       {}
func (m *MockWatchResourcesServer) SendMsg(interface{}) error    { return nil }
func (m *MockWatchResourcesServer) RecvMsg(interface{}) error    { return nil }

// MockWatchDiscoveryAPIServer implements pbv1.WatchService_WatchDiscoveryAPIServer for tests.
type MockWatchDiscoveryAPIServer struct {
	grpc.ServerStream
	ctx     context.Context
	updates []*pbv1.DiscoveryUpdate
}

func (m *MockWatchDiscoveryAPIServer) Context() context.Context {
	return m.ctx
}

func (m *MockWatchDiscoveryAPIServer) Send(update *pbv1.DiscoveryUpdate) error {
	m.updates = append(m.updates, update)
	return nil
}

func (m *MockWatchDiscoveryAPIServer) SetHeader(metadata.MD) error  { return nil }
func (m *MockWatchDiscoveryAPIServer) SendHeader(metadata.MD) error { return nil }
func (m *MockWatchDiscoveryAPIServer) SetTrailer(metadata.MD)       {}
func (m *MockWatchDiscoveryAPIServer) SendMsg(interface{}) error    { return nil }
func (m *MockWatchDiscoveryAPIServer) RecvMsg(interface{}) error    { return nil }

// setupTestWatchService creates a test WatchService.
func setupTestWatchService(t *testing.T) (*WatchService, func()) {
	// Create a test logger
	testLogger, err := logger.New(&logger.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}

	// Create a test SubscriptionManager
	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("Failed to create cluster manager: %v", err)
	}

	informerPool := informer.NewInformerPool(nil, clusterManager, testLogger)
	pollerPool := metrics.NewMetricsPollerPool(nil, testLogger)
	subscriptionManager := subscription.NewSubscriptionManager(informerPool, pollerPool, nil, nil, nil, testLogger)

	// Create a PrinterRegistry with a fallback extractor
	printerRegistry := printers.NewRegistry(printers.NewFallbackExtractor(true))

	// Create the WatchService (nil for clusterManager and clientPool - the CRD extractor is not used in tests)
	watchService := NewWatchService(subscriptionManager, printerRegistry, nil, nil, 30*time.Second, testLogger)

	cleanup := func() {
		_ = subscriptionManager.Stop()
	}

	return watchService, cleanup
}

// The subscriptions of everybody are nobody's business: the RPCs that would list
// them are not served.
func TestWatchService_DoesNotListSubscriptions(t *testing.T) {
	service, cleanup := setupTestWatchService(t)
	defer cleanup()

	calls := map[string]func() error{
		"ListSubscriptions": func() error {
			_, err := service.ListSubscriptions(context.Background(), &pbv1.ListSubscriptionsRequest{})
			return err
		},
		"GetSubscription": func() error {
			_, err := service.GetSubscription(context.Background(), &pbv1.GetSubscriptionRequest{SubscriptionId: "x"})
			return err
		},
		"GetSubscriptionStats": func() error {
			_, err := service.GetSubscriptionStats(context.Background(), &pbv1.GetSubscriptionStatsRequest{IncludeIndividualStats: true})
			return err
		},
	}
	for name, call := range calls {
		if code := status.Code(call()); code != codes.Unimplemented {
			t.Errorf("%s = %v, want Unimplemented", name, code)
		}
	}
}

func TestWatchService_validateWatchResourcesRequest(t *testing.T) {
	service, cleanup := setupTestWatchService(t)
	defer cleanup()

	tests := []struct {
		name    string
		req     *pbv1.WatchResourcesRequest
		wantErr bool
	}{
		{
			name: "Valid request",
			req: &pbv1.WatchResourcesRequest{
				ClusterId:    "test-cluster",
				ResourceType: "pods",
				Namespace:    "default",
			},
			wantErr: false,
		},
		{
			name: "Missing cluster_id",
			req: &pbv1.WatchResourcesRequest{
				ResourceType: "pods",
				Namespace:    "default",
			},
			wantErr: true,
		},
		{
			name: "Missing resource_type",
			req: &pbv1.WatchResourcesRequest{
				ClusterId: "test-cluster",
				Namespace: "default",
			},
			wantErr: true,
		},
		{
			name: "Cluster-scoped resource",
			req: &pbv1.WatchResourcesRequest{
				ClusterId:    "test-cluster",
				ResourceType: "nodes",
				Namespace:    "", // cluster-scoped
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := service.validateWatchResourcesRequest(tt.req)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateWatchResourcesRequest() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestWatchService_convertSubscriptionStatus(t *testing.T) {
	service, cleanup := setupTestWatchService(t)
	defer cleanup()

	tests := []struct {
		name   string
		status subscription.SubscriptionStatus
		want   pbv1.SubscriptionStatus
	}{
		{
			name:   "INITIALIZING",
			status: subscription.INITIALIZING,
			want:   pbv1.SubscriptionStatus_SUBSCRIPTION_INITIALIZING,
		},
		{
			name:   "SYNCHRONIZING",
			status: subscription.SYNCHRONIZING,
			want:   pbv1.SubscriptionStatus_SUBSCRIPTION_SYNCHRONIZING,
		},
		{
			name:   "LIVE",
			status: subscription.LIVE,
			want:   pbv1.SubscriptionStatus_SUBSCRIPTION_LIVE,
		},
		{
			name:   "DISCONNECTED",
			status: subscription.DISCONNECTED,
			want:   pbv1.SubscriptionStatus_SUBSCRIPTION_DISCONNECTED,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := service.convertSubscriptionStatus(tt.status)
			if got != tt.want {
				t.Errorf("convertSubscriptionStatus() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestWatchService_WatchDiscoveryAPI(t *testing.T) {
	service, cleanup := setupTestWatchService(t)
	defer cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mockServer := &MockWatchDiscoveryAPIServer{
		ctx: ctx,
	}

	req := &pbv1.WatchDiscoveryRequest{
		ClusterId: "test-cluster",
	}

	// WatchDiscoveryAPI must return Unimplemented
	err := service.WatchDiscoveryAPI(req, mockServer)
	if err == nil {
		t.Error("Expected WatchDiscoveryAPI to return Unimplemented error")
	}
}

// An integration test needs a real cluster
func TestWatchService_Integration(t *testing.T) {
	t.Skip("Integration test requires Kubernetes cluster - skipping")

	service, cleanup := setupTestWatchService(t)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	mockServer := &MockWatchResourcesServer{
		ctx:     ctx,
		updates: make([]*pbv1.ResourceUpdate, 0),
	}

	req := &pbv1.WatchResourcesRequest{
		ClusterId:       "test-cluster",
		ResourceType:    "pods",
		Namespace:       "default",
		IncludeBulkSync: true,
	}

	// This test needs a real cluster to be set up
	err := service.WatchResources(req, mockServer)
	if err != nil {
		t.Logf("Expected error due to missing cluster: %v", err)
	}
}

func TestWatchService_HeartbeatInterval(t *testing.T) {
	testLogger, err := logger.New(&logger.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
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

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ws := NewWatchService(nil, nil, nil, nil, tt.interval, testLogger)
			if ws.heartbeatInterval != tt.interval {
				t.Errorf("heartbeatInterval = %v, want %v", ws.heartbeatInterval, tt.interval)
			}
		})
	}
}
