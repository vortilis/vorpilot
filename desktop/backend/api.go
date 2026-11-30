// api.go - Desktop bindings of Scout ApiService: GetResource, ListResources and
// GetResourceSchema (the OpenAPI schema of one kind for the create form).
package backend

import (
	"context"
	"fmt"
	"time"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// resourceSchemaCallTimeout bounds GetResourceSchema on Desktop. A Wails call
// cannot be cancelled from the page, so a closed create form would otherwise
// leave the call to Scout's own read timeout (SCOUT_RESOURCE_SCHEMA_TIMEOUT,
// 10s) plus the listing of /openapi/v3; this is that and a margin.
const resourceSchemaCallTimeout = 20 * time.Second

// ═══════════════════════════════════════════════════════════════════════════
// ApiService - Resource Operations
// Provides GetResource for adapter consistency (matches grpcWeb adapter) and
// GetResourceSchema for the create form.
// ═══════════════════════════════════════════════════════════════════════════

// GetResourceRequest from frontend
type GetResourceRequest struct {
	ClusterID    string `json:"clusterId"`
	Namespace    string `json:"namespace"`
	ResourceType string `json:"resourceType"`
	Name         string `json:"name"`
}

// ResourceObject response to frontend
type ResourceObject struct {
	Object map[string]interface{} `json:"object"`
}

// GetResource fetches a single resource by identifier.
// Provides consistency with grpcWeb adapter.
//
// Parameters:
//   - req.ClusterID: Target cluster ID
//   - req.Namespace: Resource namespace (empty for cluster-scoped)
//   - req.ResourceType: Resource type plural (e.g., "pods", "deployments")
//   - req.Name: Resource name
//
// Returns: ResourceObject with full resource object as map
func (b *ScoutBackend) GetResource(req GetResourceRequest) (*ResourceObject, error) {
	// Use context.Background() like existing methods in actions.go
	ctx := context.Background()

	resp, err := b.apiClient.GetResource(ctx, &scoutv1.GetResourceRequest{
		Resource: &scoutv1.ResourceIdentifier{
			ClusterId:    req.ClusterID,
			Namespace:    req.Namespace,
			ResourceType: req.ResourceType,
			Name:         req.Name,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("GetResource failed: %w", err)
	}

	var obj map[string]interface{}
	if resp.Object != nil {
		obj = resp.Object.AsMap()
	}

	return &ResourceObject{Object: obj}, nil
}

// ResourceSchemaResponse - answer of GetResourceSchema (matches types.ts):
// the kind schema and its definitions, both JSON text parsed by the page.
type ResourceSchemaResponse struct {
	SchemaJSON      string `json:"schemaJson"`
	DefinitionsJSON string `json:"definitionsJson"`
}

// GetResourceSchema returns the OpenAPI schema of one kind for the create
// form. group is "" for core. Any error means "no schema":
// the form stays the short one.
func (b *ScoutBackend) GetResourceSchema(clusterId, group, version, kind string) (ResourceSchemaResponse, error) {
	ctx, cancel := context.WithTimeout(context.Background(), resourceSchemaCallTimeout)
	defer cancel()
	resp, err := b.apiClient.GetResourceSchema(ctx, &scoutv1.GetResourceSchemaRequest{
		ClusterId: clusterId, Group: group, Version: version, Kind: kind,
	})
	if err != nil {
		return ResourceSchemaResponse{}, err
	}
	return ResourceSchemaResponse{SchemaJSON: resp.SchemaJson, DefinitionsJSON: resp.DefinitionsJson}, nil
}

// ═══════════════════════════════════════════════════════════════════════════
// ApiService - List Resources
// ═══════════════════════════════════════════════════════════════════════════

// ListResourcesRequest from frontend
type ListResourcesRequest struct {
	ClusterID     string `json:"clusterId"`
	Namespace     string `json:"namespace"`
	ResourceType  string `json:"resourceType"`
	LabelSelector string `json:"labelSelector"`
	FieldSelector string `json:"fieldSelector"`
	Limit         int64  `json:"limit"`
	ContinueToken string `json:"continueToken"`
}

// ListResourcesResponse to frontend
type ListResourcesResponse struct {
	Items         []map[string]interface{} `json:"items"`
	ContinueToken string                   `json:"continueToken,omitempty"`
}

// ListResources fetches resources by selector.
// Provides consistency with grpcWeb adapter for suspend/resume namespace operations.
//
// Parameters:
//   - req.ClusterID: Target cluster ID
//   - req.Namespace: Resource namespace (empty for all namespaces or cluster-scoped)
//   - req.ResourceType: Resource type plural (e.g., "pods", "deployments")
//   - req.LabelSelector: K8s label selector for server-side filtering (e.g., "app=nginx")
//   - req.Limit: Max number of items to return (0 = no limit)
//   - req.ContinueToken: Pagination token for subsequent requests
//
// Returns: ListResourcesResponse with items array and optional continue token
func (b *ScoutBackend) ListResources(req ListResourcesRequest) (*ListResourcesResponse, error) {
	ctx := context.Background()

	resp, err := b.apiClient.ListResources(ctx, &scoutv1.ListResourcesRequest{
		Selector: &scoutv1.ResourceSelector{
			ClusterId:     req.ClusterID,
			Namespace:     req.Namespace,
			ResourceType:  req.ResourceType,
			LabelSelector: req.LabelSelector,
			FieldSelector: req.FieldSelector,
		},
		Limit:         req.Limit,
		ContinueToken: req.ContinueToken,
	})
	if err != nil {
		return nil, fmt.Errorf("ListResources failed: %w", err)
	}

	items := make([]map[string]interface{}, len(resp.Objects))
	for i, obj := range resp.Objects {
		items[i] = obj.AsMap()
	}

	return &ListResourcesResponse{
		Items:         items,
		ContinueToken: resp.ContinueToken,
	}, nil
}
