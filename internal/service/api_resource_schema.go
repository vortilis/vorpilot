// api_resource_schema.go serves ApiService.GetResourceSchema:
// the schema of one kind from the cluster's OpenAPI v3 document plus
// the components it references, for the create form.
//
// Each caller lists the documents (/openapi/v3) under its own identity — that
// is the API-level access check — and the document itself is read through
// resourceschema.Fetcher: streamed, bounded, one read per document for callers
// that come at the same time, nothing kept afterwards. The client is a
// Background one, so opening a form never starts an interactive exec plugin on
// Desktop. Not licence-gated, any replica answers.
//
// Codes: an unknown group-version or kind is NotFound; an oversized document
// or answer is ResourceExhausted; other failures follow k8sstatus (never
// Unauthenticated, which would sign a gRPC-Web user out), with Unavailable for
// a document that could not be read.
package service

import (
	"context"
	"errors"
	"io"
	"net/url"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/resourceschema"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// GetResourceSchema returns the schema of one kind and its definitions.
func (s *ApiService) GetResourceSchema(ctx context.Context, req *pbv1.GetResourceSchemaRequest) (*pbv1.GetResourceSchemaResponse, error) {
	if req.GetClusterId() == "" || req.GetVersion() == "" || req.GetKind() == "" {
		return nil, status.Error(codes.InvalidArgument, "cluster_id, version and kind are required")
	}
	clusterID := req.GetClusterId()
	if err := requireClusterReady(ctx, s.clusterManager, clusterID); err != nil {
		return nil, err
	}

	restConfig, err := s.clusterManager.GetExecRestConfig(ctx, clusterID, kubernetes.ExecIntentBackground)
	if err != nil {
		return nil, k8sstatus.Errorf(err, clusterID, "failed to get client config: %v", err)
	}
	restConfig = rest.CopyConfig(restConfig)
	restConfig.Timeout = s.schemaConfig.Timeout
	client, err := discovery.NewDiscoveryClientForConfig(restConfig)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create discovery client: %v", err)
	}

	paths, err := client.OpenAPIV3WithContext(ctx).PathsWithContext(ctx)
	if err != nil {
		return nil, k8sstatus.Errorf(err, clusterID, "failed to list OpenAPI documents: %v", err)
	}
	documentPath := openAPIDocumentPath(req.GetGroup(), req.GetVersion())
	groupVersion, ok := paths[documentPath]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "cluster %q serves no OpenAPI document for %s", clusterID, documentPath)
	}
	documentURL := groupVersion.ServerRelativeURL()

	schemas, err := s.schemaFetcher.Schemas(ctx, clusterID+"\x00"+documentURL,
		openAPIDocument(client.RESTClient(), documentURL))
	if err != nil {
		return nil, schemaError(err, clusterID, "failed to read the OpenAPI document")
	}
	result, err := resourceschema.Extract(schemas, resourceschema.GVK{
		Group: req.GetGroup(), Version: req.GetVersion(), Kind: req.GetKind(),
	}, s.schemaConfig.MaxResponseBytes)
	if err != nil {
		return nil, schemaError(err, clusterID, "failed to extract the schema")
	}

	s.logger.WithContext(ctx).WithFields(map[string]interface{}{
		"cluster": clusterID, "group": req.GetGroup(), "version": req.GetVersion(), "kind": req.GetKind(),
		"bytes": len(result.Schema) + len(result.Definitions),
	}).Debug("Resource schema served")
	return &pbv1.GetResourceSchemaResponse{
		SchemaJson:      string(result.Schema),
		DefinitionsJson: string(result.Definitions),
	}, nil
}

// openAPIDocumentPath is the key of a group-version in /openapi/v3.
func openAPIDocumentPath(group, version string) string {
	if group == "" {
		return "api/" + version
	}
	return "apis/" + group + "/" + version
}

// openAPIDocument opens a document as a stream. The URL handling follows
// openapi.groupversion.SchemaWithContext in client-go: a URL rooted at
// /openapi/v3 keeps the client's path prefix (a server behind a proxy path) and
// carries its hash as a query parameter; any other URL is server-relative.
func openAPIDocument(client rest.Interface, serverRelativeURL string) resourceschema.OpenFunc {
	return func(ctx context.Context) (io.ReadCloser, error) {
		request := client.Get().SetHeader("Accept", "application/json")
		if strings.HasPrefix(serverRelativeURL, "/openapi/v3") {
			locator, err := url.Parse(serverRelativeURL)
			if err != nil {
				return nil, err
			}
			request = request.AbsPath(locator.Path)
			for key, values := range locator.Query() {
				for _, value := range values {
					request = request.Param(key, value)
				}
			}
		} else {
			request = request.RequestURI(serverRelativeURL)
		}
		return request.Stream(ctx)
	}
}

// schemaError maps a read or extraction failure to its gRPC code.
func schemaError(err error, clusterID, message string) error {
	switch {
	case errors.Is(err, resourceschema.ErrKindNotFound):
		return status.Errorf(codes.NotFound, "%s: %v", message, err)
	case errors.Is(err, resourceschema.ErrDocumentTooLarge), errors.Is(err, resourceschema.ErrResponseTooLarge):
		return status.Errorf(codes.ResourceExhausted, "%s: %v", message, err)
	}
	return status.Errorf(k8sstatus.Code(err, clusterID, codes.Unavailable), "%s: %v", message, err)
}
