// api_resource_schema_test.go covers ApiService.GetResourceSchema against a
// fake API server: the document is fetched by the URL /openapi/v3 lists (hash
// included, JSON asked for), the kind and its definitions come back, and every
// failure gets its code — NotFound for an unknown group-version or kind,
// ResourceExhausted for the limits, k8sstatus codes otherwise (never
// Unauthenticated).
package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

const (
	schemaTestIndex = `{"paths":{` +
		`"apis/g.example.com/v1":{"serverRelativeURL":"/openapi/v3/apis/g.example.com/v1?hash=H1"},` +
		`"api/v1":{"serverRelativeURL":"/openapi/v3/api/v1?hash=H2"}}}`
	schemaTestDocument = `{"openapi":"3.0.0","paths":{"/apis/g.example.com/v1/ks":{}},"components":{"schemas":{` +
		`"g.v1.K":{"x-kubernetes-group-version-kind":[{"group":"g.example.com","version":"v1","kind":"K"}],` +
		`"properties":{"spec":{"allOf":[{"$ref":"#/components/schemas/g.v1.Spec"}],"description":"spec of K"},"status":{"type":"object"}}},` +
		`"g.v1.Spec":{"type":"object","required":["size"],"properties":{"size":{"type":"integer"}}},` +
		`"g.v1.Unused":{"type":"object"}}}}`
	schemaTestCoreDocument = `{"components":{"schemas":{` +
		`"v1.ConfigMap":{"x-kubernetes-group-version-kind":[{"group":"","version":"v1","kind":"ConfigMap"}],"properties":{"data":{"type":"object"}}}}}}`
)

// openAPIServer answers the index and documents; statuses override a path
// with a Kubernetes Status of that code.
type openAPIServer struct {
	statuses map[string]int
	mu       sync.Mutex
	seen     []*http.Request
}

func (s *openAPIServer) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	s.seen = append(s.seen, req)
	s.mu.Unlock()
	if code, ok := s.statuses[req.URL.Path]; ok {
		body, _ := json.Marshal(&metav1.Status{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
			Status:   metav1.StatusFailure, Code: int32(code), Message: "status " + http.StatusText(code),
		})
		return schemaTestResponse(req, code, string(body)), nil
	}
	switch req.URL.Path {
	case "/openapi/v3":
		return schemaTestResponse(req, http.StatusOK, schemaTestIndex), nil
	case "/openapi/v3/apis/g.example.com/v1":
		return schemaTestResponse(req, http.StatusOK, schemaTestDocument), nil
	case "/openapi/v3/api/v1":
		return schemaTestResponse(req, http.StatusOK, schemaTestCoreDocument), nil
	}
	return schemaTestResponse(req, http.StatusNotFound, `{}`), nil
}

func (s *openAPIServer) documentRequest() *http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, req := range s.seen {
		if strings.HasPrefix(req.URL.Path, "/openapi/v3/") {
			return req
		}
	}
	return nil
}

func schemaTestResponse(req *http.Request, code int, body string) *http.Response {
	return &http.Response{
		StatusCode: code, Status: http.StatusText(code),
		Header:  http.Header{"Content-Type": {"application/json"}},
		Body:    io.NopCloser(strings.NewReader(body)),
		Request: req,
	}
}

func newSchemaTestService(t *testing.T, server *openAPIServer) *ApiService {
	t.Helper()
	const cluster = "schema-cluster"
	cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{Host: "https://kubernetes.invalid", Transport: server}, cluster)
	if err != nil {
		t.Fatalf("NewClusterManagerWithConfig: %v", err)
	}
	t.Cleanup(func() { _ = cm.Stop() })
	cm.RecordProbeResult(cluster, nil)
	logger, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	return NewApiService(cm, logger)
}

func schemaRequest(group, version, kind string) *pbv1.GetResourceSchemaRequest {
	return &pbv1.GetResourceSchemaRequest{ClusterId: "schema-cluster", Group: group, Version: version, Kind: kind}
}

func TestGetResourceSchemaServesKindAndDefinitions(t *testing.T) {
	server := &openAPIServer{}
	resp, err := newSchemaTestService(t, server).GetResourceSchema(context.Background(), schemaRequest("g.example.com", "v1", "K"))
	if err != nil {
		t.Fatalf("GetResourceSchema: %v", err)
	}
	if !strings.Contains(resp.SchemaJson, `"$ref":"#/components/schemas/g.v1.Spec"`) || strings.Contains(resp.SchemaJson, "status") {
		t.Errorf("schema_json = %s", resp.SchemaJson)
	}
	var definitions map[string]json.RawMessage
	if err := json.Unmarshal([]byte(resp.DefinitionsJson), &definitions); err != nil {
		t.Fatalf("definitions_json: %v", err)
	}
	if len(definitions) != 1 || definitions["g.v1.Spec"] == nil {
		t.Errorf("definitions = %s", resp.DefinitionsJson)
	}
	req := server.documentRequest()
	if req == nil {
		t.Fatal("the document was not requested")
	}
	if req.URL.Query().Get("hash") != "H1" || req.Header.Get("Accept") != "application/json" {
		t.Errorf("document request %s, Accept %q", req.URL, req.Header.Get("Accept"))
	}
}

func TestGetResourceSchemaCoreGroup(t *testing.T) {
	resp, err := newSchemaTestService(t, &openAPIServer{}).GetResourceSchema(context.Background(), schemaRequest("", "v1", "ConfigMap"))
	if err != nil || !strings.Contains(resp.SchemaJson, `"data"`) {
		t.Fatalf("GetResourceSchema = %v, %v", resp, err)
	}
}

func TestGetResourceSchemaCodes(t *testing.T) {
	smallDocument := config.DefaultResourceSchemaConfig()
	smallDocument.MaxDocumentBytes = 100
	smallResponse := config.DefaultResourceSchemaConfig()
	smallResponse.MaxResponseBytes = 50

	tests := []struct {
		name     string
		statuses map[string]int
		schema   *config.ResourceSchemaConfig
		req      *pbv1.GetResourceSchemaRequest
		want     codes.Code
	}{
		{name: "missing kind", req: schemaRequest("g.example.com", "v1", ""), want: codes.InvalidArgument},
		{name: "missing cluster", req: &pbv1.GetResourceSchemaRequest{Version: "v1", Kind: "K"}, want: codes.InvalidArgument},
		{name: "unknown group-version", req: schemaRequest("h.example.com", "v1", "K"), want: codes.NotFound},
		{name: "unknown kind", req: schemaRequest("g.example.com", "v1", "Other"), want: codes.NotFound},
		{name: "index forbidden", statuses: map[string]int{"/openapi/v3": http.StatusForbidden},
			req: schemaRequest("g.example.com", "v1", "K"), want: codes.PermissionDenied},
		{name: "index unauthorized is not a sign-out", statuses: map[string]int{"/openapi/v3": http.StatusUnauthorized},
			req: schemaRequest("g.example.com", "v1", "K"), want: codes.FailedPrecondition},
		{name: "document unavailable", statuses: map[string]int{"/openapi/v3/apis/g.example.com/v1": http.StatusServiceUnavailable},
			req: schemaRequest("g.example.com", "v1", "K"), want: codes.Unavailable},
		{name: "document over the limit", schema: &smallDocument,
			req: schemaRequest("g.example.com", "v1", "K"), want: codes.ResourceExhausted},
		{name: "answer over the limit", schema: &smallResponse,
			req: schemaRequest("g.example.com", "v1", "K"), want: codes.ResourceExhausted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSchemaTestService(t, &openAPIServer{statuses: tt.statuses})
			if tt.schema != nil {
				s.SetResourceSchemaConfig(*tt.schema)
			}
			_, err := s.GetResourceSchema(context.Background(), tt.req)
			if status.Code(err) != tt.want {
				t.Fatalf("code = %v, want %v: %v", status.Code(err), tt.want, err)
			}
		})
	}
}
