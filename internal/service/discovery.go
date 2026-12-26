// Package service provides the gRPC service implementations for Scout.
//
// DiscoveryService implements the WatchKubernetesApiDiscovery and
// GetPrinterColumns APIs for discovery information about Kubernetes API
// resources; GetApiGroups (a cluster's API groups in one answer) lives in
// discovery_api_groups.go.
//
// DISCOVERY HOOK. An extension may check every
// WatchKubernetesApiDiscovery against its own cluster list (SetDiscoveryHook):
// it serves its remote clusters itself — through the exported senders below, which
// keep the stream's format — rejects keys hidden from the caller, and hands
// kubeconfig contexts back to the cache path below. Without the hook (Desktop,
// Server CE, the free core) the cache path serves every key. GetPrinterColumns
// and the data-plane cache contract are not affected.
//
// Visibility closure: every discovery stream is scoped to its cluster
// (clusteraccess.ScopeStream) before the hook, so a visibility change that
// hides the cluster closes it with the hidden-member answer. GetTopology
// answers a policy not loaded yet with Unavailable.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/topology"
	"vortilis.com/vorpilot/internal/core/topology/matchers"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// DiscoveryCacheProvider is the interface for getting the Discovery cache and REST config.
// It is used to test DiscoveryService with a mock ClusterManager.
type DiscoveryCacheProvider interface {
	GetOrCreateDiscoveryCache(clusterID string) *kubernetes.DiscoveryCache
	GetRestConfigForContext(contextName string) (*rest.Config, error)
	GetCallerRestConfig(ctx context.Context, contextName string) (*rest.Config, error)
	// GetExecRestConfig is the eager path: discovery builds go through it with
	// ExecIntentBackground instead of the lazy fork round-tripper.
	GetExecRestConfig(ctx context.Context, contextName string, intent kubernetes.ExecIntent) (*rest.Config, error)
}

// DiscoveryHook serves WatchKubernetesApiDiscovery for the keys an extension's
// cluster list owns. handled=false hands the key to the cache path (a kubeconfig
// context the caller sees); handled=true returns err as the stream's result —
// the hook either served the stream to its end or rejected the key with a
// gRPC status.
type DiscoveryHook interface {
	ServeDiscovery(stream pbv1.DiscoveryService_WatchKubernetesApiDiscoveryServer, clusterID string) (handled bool, err error)
}

// errDiscoveryClusterHidden is the answer to a discovery stream whose cluster
// the caller may no longer see (visibility closure): NotFound, as for a
// cluster that does not exist. Clients act on the code, not the text.
var errDiscoveryClusterHidden = status.Error(codes.NotFound, "cluster not found")

// DiscoveryService implements the gRPC service for Kubernetes API Discovery.
type DiscoveryService struct {
	pbv1.UnimplementedDiscoveryServiceServer

	clusterManager    DiscoveryCacheProvider
	topologyConfig    *config.TopologyConfig
	heartbeatInterval time.Duration // Interval for heartbeat messages
	logger            *logpkg.Logger
	streamCounter     uint64 // Atomic counter for unique subscriberID per stream

	// Set once by SetDiscoveryHook before serving; nil = the cache path for
	// every key.
	hook DiscoveryHook
}

// SetDiscoveryHook lets an extension check and serve discovery streams from
// its cluster list. NOT synchronised: call before the server serves.
func (s *DiscoveryService) SetDiscoveryHook(hook DiscoveryHook) {
	s.hook = hook
}

// HeartbeatInterval is the discovery stream's heartbeat period, for a hook
// that serves a stream itself.
func (s *DiscoveryService) HeartbeatInterval() time.Duration {
	return s.heartbeatInterval
}

// NewDiscoveryService creates a new DiscoveryService.
func NewDiscoveryService(
	clusterManager DiscoveryCacheProvider,
	topologyConfig *config.TopologyConfig,
	heartbeatInterval time.Duration,
	logger *logpkg.Logger,
) *DiscoveryService {
	// Use default config if nil
	if topologyConfig == nil {
		topologyConfig = config.DefaultTopologyConfig()
	}
	return &DiscoveryService{
		clusterManager:    clusterManager,
		topologyConfig:    topologyConfig,
		heartbeatInterval: heartbeatInterval,
		logger:            logger,
	}
}

// WatchKubernetesApiDiscovery returns a stream of API resources for a cluster.
// It sends:
// 1. An initial snapshot right on subscription
// 2. Full snapshots on Discovery cache updates (debounced)
func (s *DiscoveryService) WatchKubernetesApiDiscovery(
	req *pbv1.WatchApiDiscoveryRequest,
	stream pbv1.DiscoveryService_WatchKubernetesApiDiscoveryServer,
) error {
	ctx := stream.Context()

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id": req.ClusterId,
	}).Info("WatchKubernetesApiDiscovery request")

	// Validate cluster_id
	if req.ClusterId == "" {
		return status.Error(codes.InvalidArgument, "cluster_id is required")
	}

	// Scoped before the hook, for both providers — the cache path
	// has no visibility check of its own, so a policy change that hides the
	// cluster closes the stream through the StreamGate with NotFound, as a
	// hidden cluster is answered everywhere.
	clusteraccess.ScopeStream(ctx, req.ClusterId, func() error { return errDiscoveryClusterHidden })

	if s.hook != nil {
		if handled, err := s.hook.ServeDiscovery(stream, req.ClusterId); handled {
			return err
		}
	}
	return s.watchFromCache(ctx, stream, req.ClusterId)
}

// watchFromCache serves a discovery stream from the cluster's discovery cache:
// the initial snapshot, a snapshot per notifier update, a heartbeat per
// interval, until the client leaves or the notifier closes.
func (s *DiscoveryService) watchFromCache(
	ctx context.Context,
	stream pbv1.DiscoveryService_WatchKubernetesApiDiscoveryServer,
	clusterID string,
) error {
	cache := s.clusterManager.GetOrCreateDiscoveryCache(clusterID)
	notifier := s.getOrCreateDiscoveryNotifier(cache, clusterID)

	// Generate a unique subscriber ID per stream (atomic counter prevents ID collision)
	subscriberID := fmt.Sprintf("discovery-watch-%s-%d", clusterID, atomic.AddUint64(&s.streamCounter, 1))

	notifyChan := notifier.Subscribe(subscriberID)
	if notifyChan == nil {
		// Notifier stopped (cluster removed during connection)
		return status.Errorf(codes.Unavailable, "discovery notifier for cluster %s is stopped", clusterID)
	}
	defer func() {
		notifier.Unsubscribe(subscriberID)
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id":    clusterID,
			"subscriber_id": subscriberID,
		}).Info("WatchKubernetesApiDiscovery client disconnected")
	}()

	if err := s.sendSnapshot(ctx, stream, cache, clusterID); err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"error":      err.Error(),
			"cluster_id": clusterID,
		}).Error("Failed to send initial snapshot")
		return status.Errorf(codes.Internal, "failed to send initial snapshot: %v", err)
	}
	s.logger.TypedInfof(logpkg.LogTypeGRPC, "Initial API discovery snapshot sent for cluster %s", clusterID)

	heartbeatTicker := time.NewTicker(s.heartbeatInterval)
	defer heartbeatTicker.Stop()
	for {
		select {
		case _, ok := <-notifyChan:
			if !ok {
				s.logger.TypedInfof(logpkg.LogTypeGRPC,
					"Notification channel closed for cluster %s, exiting stream", clusterID)
				return nil
			}
			if done, err := s.sendDiscoveryUpdate(ctx, stream, cache, clusterID); done {
				return err
			}
		case <-ctx.Done():
			s.logger.TypedInfof(logpkg.LogTypeGRPC,
				"WatchKubernetesApiDiscovery context done for cluster %s: %v", clusterID, ctx.Err())
			return nil
		case <-heartbeatTicker.C:
			if err := s.sendDiscoveryHeartbeat(stream, clusterID); err != nil {
				return err
			}
		}
	}
}

func (s *DiscoveryService) getOrCreateDiscoveryNotifier(
	cache *kubernetes.DiscoveryCache,
	clusterID string,
) *kubernetes.DiscoveryNotifier {
	notifier := cache.GetNotifier()
	if notifier != nil {
		return notifier
	}
	s.logger.TypedWarnf(logpkg.LogTypeGRPC,
		"Discovery cache for cluster %s has no notifier, creating one", clusterID)
	notifier = kubernetes.NewDiscoveryNotifier(clusterID, 2_000_000_000, s.logger)
	cache.SetNotifier(notifier)
	return notifier
}

// SendDiscoverySnapshot sends the cache's current snapshot on a discovery
// stream, as the cache path does on every notifier update. done=true ends the
// stream with err: nil when the client went away, Internal on a send failure.
// Exported for a DiscoveryHook that serves a remote cluster's cache.
func (s *DiscoveryService) SendDiscoverySnapshot(
	ctx context.Context,
	stream pbv1.DiscoveryService_WatchKubernetesApiDiscoveryServer,
	cache *kubernetes.DiscoveryCache,
	clusterID string,
) (done bool, err error) {
	return s.sendDiscoveryUpdate(ctx, stream, cache, clusterID)
}

// SendDiscoveryHeartbeat sends one heartbeat on a discovery stream; exported
// for a DiscoveryHook.
func (s *DiscoveryService) SendDiscoveryHeartbeat(
	stream pbv1.DiscoveryService_WatchKubernetesApiDiscoveryServer,
	clusterID string,
) error {
	return s.sendDiscoveryHeartbeat(stream, clusterID)
}

func (s *DiscoveryService) sendDiscoveryUpdate(
	ctx context.Context,
	stream pbv1.DiscoveryService_WatchKubernetesApiDiscoveryServer,
	cache *kubernetes.DiscoveryCache,
	clusterID string,
) (done bool, err error) {
	if sendErr := s.sendSnapshot(ctx, stream, cache, clusterID); sendErr != nil {
		if sendErr == context.Canceled || sendErr == context.DeadlineExceeded {
			s.logger.TypedInfof(logpkg.LogTypeGRPC,
				"Client disconnected from WatchKubernetesApiDiscovery for cluster %s", clusterID)
			return true, nil
		}
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"error": sendErr.Error(), "cluster_id": clusterID,
		}).Error("Failed to send API discovery snapshot")
		return true, status.Errorf(codes.Internal, "failed to send snapshot: %v", sendErr)
	}
	s.logger.TypedDebugf(logpkg.LogTypeGRPC,
		"API discovery snapshot update sent for cluster %s", clusterID)
	return false, nil
}

func (s *DiscoveryService) sendDiscoveryHeartbeat(
	stream pbv1.DiscoveryService_WatchKubernetesApiDiscoveryServer,
	clusterID string,
) error {
	err := stream.Send(&pbv1.ApiDiscoverySnapshot{ClusterId: clusterID, IsHeartbeat: true})
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id": clusterID, "error": err.Error(),
		}).Warn("Failed to send heartbeat")
	}
	return err
}

// sendSnapshot sends a snapshot from the cache to the stream.
func (s *DiscoveryService) sendSnapshot(
	ctx context.Context,
	stream pbv1.DiscoveryService_WatchKubernetesApiDiscoveryServer,
	cache *kubernetes.DiscoveryCache,
	clusterID string,
) error {
	// Get the snapshot from the cache
	apiResources := cache.GetSnapshot()
	lastUpdated := cache.LastUpdated()

	// Convert to protobuf messages
	pbResources := make([]*pbv1.ApiResource, 0, len(apiResources))
	for _, resource := range apiResources {
		pbResource := &pbv1.ApiResource{
			Group:      resource.Group,
			Version:    resource.Version,
			Kind:       resource.Kind,
			Name:       resource.Name,
			Namespaced: resource.Namespaced,
			Verbs:      resource.Verbs,
			// ShortNames and Categories stay nil for now
		}
		pbResources = append(pbResources, pbResource)
	}

	// Build snapshot message
	var updatedAtProto *timestamppb.Timestamp
	if !lastUpdated.IsZero() {
		updatedAtProto = timestamppb.New(lastUpdated)
	}

	snapshot := &pbv1.ApiDiscoverySnapshot{
		ClusterId:     clusterID,
		Resources:     pbResources,
		UpdatedAt:     updatedAtProto,
		ResourceCount: int32(len(pbResources)),
	}

	// Send snapshot
	if err := stream.Send(snapshot); err != nil {
		return err
	}

	return nil
}

// tableAcceptHeader is the Accept header for requesting the Table format from the K8s API.
// Format: v=v1 (not v=meta.k8s.io/v1), with a fallback to v1beta1 and plain JSON.
// Source: kubectl get -v=8 shows this format.
const tableAcceptHeader = "application/json;as=Table;v=v1;g=meta.k8s.io,application/json;as=Table;v=v1beta1;g=meta.k8s.io,application/json"

// kubernetesTable is the structure of a Table response from the K8s API.
type kubernetesTable struct {
	ColumnDefinitions []kubernetesColumnDefinition `json:"columnDefinitions"`
}

// kubernetesColumnDefinition is one column in a Table response.
type kubernetesColumnDefinition struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Format      string `json:"format"`
	Description string `json:"description"`
	Priority    int32  `json:"priority"`
}

// GetPrinterColumns returns the columns for server-side printing of a resource.
// The columns come from:
// - For core resources: the built-in K8s API tables
// - For CRDs: additionalPrinterColumns from the CRD spec
func (s *DiscoveryService) GetPrinterColumns(
	ctx context.Context,
	req *pbv1.GetPrinterColumnsRequest,
) (*pbv1.GetPrinterColumnsResponse, error) {
	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":  req.ClusterId,
		"api_group":   req.ApiGroup,
		"api_version": req.ApiVersion,
		"resource":    req.Resource,
	}).Info("GetPrinterColumns request")

	// Validate required fields
	if req.ClusterId == "" {
		return nil, status.Error(codes.InvalidArgument, "cluster_id is required")
	}
	if req.ApiVersion == "" {
		return nil, status.Error(codes.InvalidArgument, "api_version is required")
	}
	if req.Resource == "" {
		return nil, status.Error(codes.InvalidArgument, "resource is required")
	}

	// Get REST config for cluster — eager Background: impersonation
	// stamped inside GetExecRestConfig from the same ctx; no lazy fork-RT.
	restConfig, err := s.clusterManager.GetExecRestConfig(ctx, req.ClusterId, kubernetes.ExecIntentBackground)
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id": req.ClusterId,
			"error":      err.Error(),
		}).Error("Failed to get REST config")
		return nil, status.Errorf(k8sstatus.Code(err, req.ClusterId, codes.NotFound), "failed to get REST config for cluster %q: %v", req.ClusterId, err)
	}

	// Build resource URL path
	// Core resources: /api/v1/{resource}
	// Grouped resources: /apis/{group}/{version}/{resource}
	var resourcePath string
	if req.ApiGroup == "" {
		// Core API (v1)
		resourcePath = fmt.Sprintf("/api/%s/%s", req.ApiVersion, req.Resource)
	} else {
		// Grouped API (apps/v1, batch/v1, etc.)
		resourcePath = fmt.Sprintf("/apis/%s/%s/%s", req.ApiGroup, req.ApiVersion, req.Resource)
	}

	// Fetch table columns from K8s API
	columns, err := s.fetchTableColumns(ctx, restConfig, resourcePath)
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id":    req.ClusterId,
			"resource_path": resourcePath,
			"error":         err.Error(),
		}).Error("Failed to fetch table columns")
		return nil, k8sstatus.Errorf(err, req.ClusterId, "failed to fetch printer columns: %v", err)
	}

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":   req.ClusterId,
		"resource":     req.Resource,
		"column_count": len(columns),
	}).Info("GetPrinterColumns success")

	return &pbv1.GetPrinterColumnsResponse{
		Columns: columns,
	}, nil
}

// fetchTableColumns queries the K8s API with the Table Accept header
// and extracts columnDefinitions from the response.
func (s *DiscoveryService) fetchTableColumns(
	ctx context.Context,
	restConfig *rest.Config,
	resourcePath string,
) ([]*pbv1.PrinterColumn, error) {
	// Create HTTP client with proper TLS config from rest.Config
	httpClient, err := rest.HTTPClientFor(restConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create HTTP client: %w", err)
	}

	// Build request URL
	// Use limit=1 to minimize data transfer (we only need columnDefinitions)
	url := fmt.Sprintf("%s%s?limit=1", restConfig.Host, resourcePath)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// Set Accept header for Table format
	req.Header.Set("Accept", tableAcceptHeader)

	// Execute request
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("API request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// Check status code
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("API request failed with status %d", resp.StatusCode)
	}

	// Parse response
	var table kubernetesTable
	if err := json.NewDecoder(resp.Body).Decode(&table); err != nil {
		return nil, fmt.Errorf("failed to parse Table response: %w", err)
	}

	// Convert to protobuf messages
	columns := make([]*pbv1.PrinterColumn, 0, len(table.ColumnDefinitions))
	for _, col := range table.ColumnDefinitions {
		columns = append(columns, &pbv1.PrinterColumn{
			Name:        col.Name,
			Type:        col.Type,
			Format:      col.Format,
			Description: col.Description,
			Priority:    col.Priority,
		})
	}

	return columns, nil
}

// GetTopology returns resource dependency graph starting from a root resource.
// Builds a graph of related Kubernetes resources using matchers.
func (s *DiscoveryService) GetTopology(
	ctx context.Context,
	req *pbv1.GetTopologyRequest,
) (*pbv1.GetTopologyResponse, error) {
	resource, err := validateTopologyResource(req)
	if err != nil {
		return nil, err
	}

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":    resource.ClusterId,
		"namespace":     resource.Namespace,
		"resource_type": resource.ResourceType,
		"name":          resource.Name,
	}).Info("GetTopology request")

	// Validate cluster exists by trying to get REST config — eager Background.
	crawler, err := s.newTopologyCrawler(ctx, resource)
	if err != nil {
		return nil, err
	}

	// Build options from proto with config limits
	opts := topology.BuildOptionsFromProto(req.Options, s.topologyConfig)

	// Create builder with default matcher registry
	registry := matchers.NewDefaultRegistry()
	builder := topology.NewTopologyBuilder(crawler, registry, s.logger, opts.MaxConcurrent)

	// Create context with timeout
	timeoutCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	// Build graph
	result, err := builder.BuildGraph(timeoutCtx, resource.ResourceType, resource.Namespace, resource.Name, opts)
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id": resource.ClusterId,
			"error":      err.Error(),
		}).Error("Failed to build topology graph")

		// Check for timeout
		if timeoutCtx.Err() == context.DeadlineExceeded {
			return nil, status.Error(codes.DeadlineExceeded, "topology graph building timed out")
		}

		return nil, k8sstatus.Errorf(err, resource.ClusterId, "failed to build topology graph: %v", err)
	}

	// Convert to proto
	response := &pbv1.GetTopologyResponse{
		Graph:       result.Graph.ToProto(),
		Errors:      topology.PartialErrorsToProto(result.Errors),
		PolicyCheck: result.Graph.Policies.ToProto(),
	}

	s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
		"cluster_id":  resource.ClusterId,
		"node_count":  len(result.Graph.Nodes),
		"edge_count":  len(result.Graph.Edges),
		"error_count": len(result.Errors),
		"max_depth":   opts.MaxDepth,
	}).Info("GetTopology success")

	return response, nil
}

func validateTopologyResource(req *pbv1.GetTopologyRequest) (*pbv1.ResourceIdentifier, error) {
	if req.Resource == nil {
		return nil, status.Error(codes.InvalidArgument, "resource is required")
	}
	resource := req.Resource
	if resource.ClusterId == "" {
		return nil, status.Error(codes.InvalidArgument, "cluster_id is required")
	}
	if resource.ResourceType == "" {
		return nil, status.Error(codes.InvalidArgument, "resource_type is required")
	}
	if resource.Name == "" {
		return nil, status.Error(codes.InvalidArgument, "name is required")
	}
	return resource, nil
}

func (s *DiscoveryService) newTopologyCrawler(
	ctx context.Context,
	resource *pbv1.ResourceIdentifier,
) (*topology.ResourceCrawler, error) {
	_, err := s.clusterManager.GetExecRestConfig(ctx, resource.ClusterId, kubernetes.ExecIntentBackground)
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id": resource.ClusterId, "error": err.Error(),
		}).Error("Failed to get cluster config")
		// A visibility policy not loaded yet is transient (k8sstatus →
		// Unavailable), not a missing cluster; a hidden cluster keeps the
		// NotFound of an absent one.
		if errors.Is(err, clusteraccess.ErrVisibilityNotLoaded) {
			return nil, k8sstatus.Errorf(err, resource.ClusterId, "cluster %q: %v", resource.ClusterId, err)
		}
		return nil, status.Errorf(codes.NotFound, "cluster %q not found: %v", resource.ClusterId, err)
	}
	clusterManager, ok := s.clusterManager.(*kubernetes.ClusterManager)
	if !ok {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id": resource.ClusterId,
		}).Error("ClusterManager type assertion failed")
		return nil, status.Error(codes.Internal, "internal error: invalid cluster manager type")
	}
	crawler := topology.NewResourceCrawler(clusterManager, resource.ClusterId, s.logger)
	kind := crawler.ResourceTypeToKind(resource.ResourceType)
	if !topology.IsValidEntryPoint(kind) {
		allowed := strings.Join(topology.GetAllowedEntryPoints(), ", ")
		return nil, status.Errorf(codes.InvalidArgument,
			"resource kind %q is not a valid entry point; allowed: %s", kind, allowed)
	}
	return crawler, nil
}
