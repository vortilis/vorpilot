// api_list_resources_continue_test.go covers paging of ApiService.ListResources:
// the request's continue token reaches the Kubernetes list as its continue
// parameter, and the answer carries the token of the next page.
package service

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// nodeListRoundTripper answers every request with a one-node page whose
// metadata names the next page, and records the queries it was sent.
type nodeListRoundTripper struct {
	mu      sync.Mutex
	queries []string
}

func (rt *nodeListRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	rt.queries = append(rt.queries, req.URL.RawQuery)
	rt.mu.Unlock()
	body := `{"apiVersion":"v1","kind":"NodeList","metadata":{"continue":"page-3"},` +
		`"items":[{"apiVersion":"v1","kind":"Node","metadata":{"name":"n1"}}]}`
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     http.StatusText(http.StatusOK),
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}, nil
}

func TestListResources_PassesContinueToken(t *testing.T) {
	const cluster = "paged"
	rt := &nodeListRoundTripper{}
	cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{
		Host:      "https://kubernetes.invalid",
		Transport: rt,
	}, cluster)
	if err != nil {
		t.Fatalf("NewClusterManagerWithConfig: %v", err)
	}
	t.Cleanup(func() { _ = cm.Stop() })
	cm.RecordProbeResult(cluster, nil)
	logger, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger: %v", err)
	}

	resp, err := NewApiService(cm, logger).ListResources(context.Background(), &pbv1.ListResourcesRequest{
		Selector:      &pbv1.ResourceSelector{ClusterId: cluster, ResourceType: "nodes"},
		Limit:         200,
		ContinueToken: "page-2",
	})
	if err != nil {
		t.Fatalf("ListResources: %v", err)
	}
	if resp.ContinueToken != "page-3" {
		t.Errorf("ContinueToken = %q, want page-3", resp.ContinueToken)
	}
	if len(resp.Objects) != 1 {
		t.Errorf("got %d objects, want 1", len(resp.Objects))
	}

	rt.mu.Lock()
	defer rt.mu.Unlock()
	var listQuery string
	for _, query := range rt.queries {
		if strings.Contains(query, "limit=") {
			listQuery = query
		}
	}
	if !strings.Contains(listQuery, "continue=page-2") || !strings.Contains(listQuery, "limit=200") {
		t.Fatalf("list query = %q, want continue=page-2 and limit=200 (all queries: %v)", listQuery, rt.queries)
	}
}
