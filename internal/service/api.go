// api.go serves ApiService: single-resource GET and LIST against a cluster's
// Kubernetes API (GetResourceSchema lives in api_resource_schema.go). Failures
// carry k8sstatus codes, so a client can tell an unreachable cluster from a
// denied request.
package service

import (
	"context"
	"fmt"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/resourceschema"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ApiService implements the gRPC service for talking to the Kubernetes API.
type ApiService struct {
	pbv1.UnimplementedApiServiceServer

	clusterManager *kubernetes.ClusterManager
	logger         *logpkg.Logger

	// GetResourceSchema: bounds and the shared document reads.
	schemaConfig  config.ResourceSchemaConfig
	schemaFetcher *resourceschema.Fetcher
}

// NewApiService creates a new ApiService. GetResourceSchema starts with the
// default limits; SetResourceSchemaConfig applies the loaded ones.
func NewApiService(clusterManager *kubernetes.ClusterManager, logger *logpkg.Logger) *ApiService {
	s := &ApiService{
		clusterManager: clusterManager,
		logger:         logger,
	}
	s.SetResourceSchemaConfig(config.DefaultResourceSchemaConfig())
	return s
}

// SetResourceSchemaConfig sets the limits of GetResourceSchema. Call it
// before the service serves: it replaces the document reader.
func (s *ApiService) SetResourceSchemaConfig(cfg config.ResourceSchemaConfig) {
	s.schemaConfig = cfg
	s.schemaFetcher = resourceschema.NewFetcher(resourceschema.Limits{
		Timeout:       cfg.Timeout,
		MaxDocument:   int64(cfg.MaxDocumentBytes),
		MaxConcurrent: cfg.MaxConcurrent,
	})
}

// GetResource fetches a resource from the Kubernetes API.
func (s *ApiService) GetResource(ctx context.Context, req *pbv1.GetResourceRequest) (*pbv1.GetResourceResponse, error) {
	if req.Resource == nil {
		return nil, status.Error(codes.InvalidArgument, "resource is required")
	}
	if req.Resource.ResourceType == "" {
		return nil, status.Error(codes.InvalidArgument, "resource.resource_type is required")
	}
	if req.Resource.Name == "" {
		return nil, status.Error(codes.InvalidArgument, "resource.name is required")
	}

	s.logger.WithContext(ctx).WithFields(map[string]interface{}{
		"cluster":       req.Resource.ClusterId,
		"resource_type": req.Resource.ResourceType,
		"namespace":     req.Resource.Namespace,
		"name":          req.Resource.Name,
	}).Debug("Getting resource")

	// Refuse resource access on a not-ready cluster (FailedPrecondition).
	if err := requireClusterReady(ctx, s.clusterManager, req.Resource.ClusterId); err != nil {
		return nil, err
	}

	// Get the client for the target cluster
	client, err := s.getKubernetesClient(ctx, req.Resource.ClusterId)
	if err != nil {
		return nil, k8sstatus.Errorf(err, req.Resource.ClusterId, "failed to get kubernetes client: %v", err)
	}

	// Build the Kubernetes API request
	resourceReq := &kubernetes.ResourceRequest{
		ResourceType: req.Resource.ResourceType,
		Namespace:    req.Resource.Namespace,
		Name:         req.Resource.Name,
	}

	// Fetch the resource
	resource, err := client.GetResource(ctx, resourceReq)
	if err != nil {
		s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).WithError(err).Error("Failed to get resource")
		return nil, k8sstatus.Errorf(err, req.Resource.ClusterId, "failed to get resource: %v", err)
	}

	response := &pbv1.GetResourceResponse{
		Object: resource,
	}

	s.logger.TypedWithContext(ctx, logpkg.LogTypeKubernetes).WithField("resource_type", req.Resource.ResourceType).Info("Successfully retrieved resource")
	return response, nil
}

// ListResources fetches a list of resources from the Kubernetes API.
func (s *ApiService) ListResources(ctx context.Context, req *pbv1.ListResourcesRequest) (*pbv1.ListResourcesResponse, error) {
	if req.Selector == nil {
		return nil, status.Error(codes.InvalidArgument, "selector is required")
	}
	if req.Selector.ResourceType == "" {
		return nil, status.Error(codes.InvalidArgument, "selector.resource_type is required")
	}

	s.logger.WithContext(ctx).WithFields(map[string]interface{}{
		"cluster":       req.Selector.ClusterId,
		"resource_type": req.Selector.ResourceType,
		"namespace":     req.Selector.Namespace,
	}).Debug("Listing resources")

	// Refuse resource access on a not-ready cluster (FailedPrecondition).
	if err := requireClusterReady(ctx, s.clusterManager, req.Selector.ClusterId); err != nil {
		return nil, err
	}

	// Get the client for the target cluster
	client, err := s.getKubernetesClient(ctx, req.Selector.ClusterId)
	if err != nil {
		return nil, k8sstatus.Errorf(err, req.Selector.ClusterId, "failed to get kubernetes client: %v", err)
	}

	// Build the Kubernetes API request
	resourceReq := &kubernetes.ResourceRequest{
		ResourceType: req.Selector.ResourceType,
		Namespace:    req.Selector.Namespace,
	}

	// List options
	listOpts := &kubernetes.ListOptions{}
	if req.Selector.LabelSelector != "" {
		listOpts.LabelSelector = req.Selector.LabelSelector
	}
	if req.Selector.FieldSelector != "" {
		listOpts.FieldSelector = req.Selector.FieldSelector
	}
	if req.Limit > 0 {
		listOpts.Limit = int64(req.Limit)
	}
	// The next page of a paged list: the token a previous answer returned.
	listOpts.Continue = req.ContinueToken

	// Fetch the resources
	resources, nextToken, err := client.ListResources(ctx, resourceReq, listOpts)
	if err != nil {
		s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).WithError(err).Error("Failed to list resources")
		return nil, k8sstatus.Errorf(err, req.Selector.ClusterId, "failed to list resources: %v", err)
	}

	response := &pbv1.ListResourcesResponse{
		Objects:       resources,
		ContinueToken: nextToken,
	}

	s.logger.WithContext(ctx).WithFields(map[string]interface{}{
		"resource_type":   req.Selector.ResourceType,
		"resources_count": len(resources),
		"has_next_page":   nextToken != "",
	}).Info("Successfully listed resources")

	return response, nil
}

// getKubernetesClient returns the Kubernetes client for the given cluster.
func (s *ApiService) getKubernetesClient(ctx context.Context, clusterName string) (*kubernetes.KubernetesClient, error) {
	// No cluster given: return an error (stateless operations)
	if clusterName == "" {
		return nil, fmt.Errorf("cluster_name is required")
	}

	// Eager Background build: impersonation stamped from ctx inside GetExecRestConfig.
	config, err := s.clusterManager.GetExecRestConfig(ctx, clusterName, kubernetes.ExecIntentBackground)
	if err != nil {
		return nil, fmt.Errorf("failed to get client config for cluster %s: %w", clusterName, err)
	}

	// Pass clusterManager and clusterName for the unified 3-tier ParseGVR
	client, err := kubernetes.NewKubernetesClient(config, s.clusterManager, clusterName)
	if err != nil {
		return nil, fmt.Errorf("failed to create kubernetes client: %w", err)
	}

	return client, nil
}
