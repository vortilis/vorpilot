// ops_test.go pins the operational metrics' pure parts: the cluster namer,
// the verb and status class of a Kubernetes API request, the cluster size
// sampler's passes (series set, kept, removed), the scrape-time cluster
// collector and the series a cluster that left loses.
package ops

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"google.golang.org/grpc"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func testLogger(t *testing.T) *logpkg.Logger {
	t.Helper()
	log, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelError, Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	return log
}

func TestClusterName(t *testing.T) {
	t.Cleanup(func() { SetClusterNamer(nil) })
	if got := ClusterName("prod"); got != "prod" {
		t.Fatalf("default name = %q, want the id", got)
	}
	SetClusterNamer(func(id string) string {
		if id == "remote-1" {
			return "edge-west"
		}
		return ""
	})
	if got := ClusterName("remote-1"); got != "edge-west" {
		t.Fatalf("named = %q", got)
	}
	if got := ClusterName("prod"); got != "prod" {
		t.Fatalf("a cluster the namer does not know = %q, want the id", got)
	}
}

func TestKubeVerb(t *testing.T) {
	cases := []struct{ method, path, query, want string }{
		{http.MethodGet, "/api/v1/pods", "", "list"},
		{http.MethodGet, "/api/v1/namespaces/n/pods", "", "list"},
		{http.MethodGet, "/api/v1/namespaces/n/pods/p", "", "get"},
		{http.MethodGet, "/api/v1/namespaces/n/pods/p/log", "", "get"},
		{http.MethodGet, "/api/v1/namespaces", "", "list"},
		{http.MethodGet, "/api/v1/namespaces/n", "", "get"},
		{http.MethodGet, "/apis/apps/v1/namespaces/n/deployments", "", "list"},
		{http.MethodGet, "/apis/apps/v1/deployments", "watch=true", "watch"},
		{http.MethodGet, "/apis", "", "get"},
		{http.MethodGet, "/version", "", "get"},
		{http.MethodPost, "/api/v1/namespaces/n/pods", "", "create"},
		{http.MethodPut, "/api/v1/namespaces/n/pods/p", "", "update"},
		{http.MethodPatch, "/api/v1/namespaces/n/pods/p", "", "patch"},
		{http.MethodDelete, "/api/v1/namespaces/n/pods/p", "", "delete"},
		{http.MethodHead, "/api", "", "other"},
	}
	for _, tc := range cases {
		req := &http.Request{Method: tc.method, URL: &url.URL{Path: tc.path, RawQuery: tc.query}}
		if got := KubeVerb(req); got != tc.want {
			t.Errorf("%s %s?%s = %q, want %q", tc.method, tc.path, tc.query, got, tc.want)
		}
	}
}

func TestCodeClass(t *testing.T) {
	for code, want := range map[int]string{101: "1xx", 200: "2xx", 304: "3xx", 403: "4xx", 504: "5xx"} {
		if got := codeClass(&http.Response{StatusCode: code}, nil); got != want {
			t.Errorf("%d = %q, want %q", code, got, want)
		}
	}
	if got := codeClass(nil, errors.New("dial")); got != "error" {
		t.Errorf("no response = %q, want error", got)
	}
	if got := codeClass(nil, fmt.Errorf("list: %w", context.Canceled)); got != "canceled" {
		t.Errorf("caller gave up = %q, want canceled", got)
	}
}

func TestForgetCluster_IDAndOldName(t *testing.T) {
	t.Cleanup(func() { SetClusterNamer(nil) })
	req := &http.Request{Method: http.MethodGet, URL: &url.URL{Path: "/api/v1/pods"}}
	// Counted under its id before the namer knew it, then under two names.
	ObserveKubeAPI("forget-id", req, &http.Response{StatusCode: 200}, nil, time.Millisecond)
	name := "forget-old"
	SetClusterNamer(func(string) string { return name })
	ObserveKubeAPI("forget-id", req, &http.Response{StatusCode: 200}, nil, time.Millisecond)
	name = "forget-new"
	ObserveKubeAPI("forget-id", req, &http.Response{StatusCode: 200}, nil, time.Millisecond)

	ForgetClusterName("forget-old")
	if hasSeries(t, kubeAPIRequests, "forget-old") {
		t.Fatal("the old name kept its series")
	}
	if !hasSeries(t, kubeAPIRequests, "forget-new") {
		t.Fatal("removing the old name took the new one")
	}
	ForgetCluster("forget-id")
	for _, label := range []string{"forget-id", "forget-new"} {
		if hasSeries(t, kubeAPIRequests, label) || hasSeries(t, kubeAPIRequestDuration, label) {
			t.Fatalf("%s kept its series", label)
		}
	}
	ForgetClusterName("") // no-op
}

// fakeStream is the ServerStream of an interceptor test.
type fakeStream struct{ grpc.ServerStream }

func (fakeStream) Context() context.Context { return context.Background() }

func TestStreamMetricsInterceptor_UnknownMethodIsBounded(t *testing.T) {
	interceptor := StreamMetricsInterceptor()
	handler := func(any, grpc.ServerStream) error { return nil }
	info := &grpc.StreamServerInfo{FullMethod: "/client.Chosen/Name"}
	// The unknown-service handler: gRPC passes no service.
	if err := interceptor(nil, fakeStream{}, info, handler); err != nil {
		t.Fatal(err)
	}
	if got := testutil.ToFloat64(grpcRequests.WithLabelValues(unknownMethod, "OK")); got < 1 {
		t.Fatalf("unknown = %v, want at least 1", got)
	}
	if hasMethod(t, "/client.Chosen/Name") {
		t.Fatal("a client-chosen method became a label")
	}
	// A registered method keeps its name.
	if err := interceptor(struct{}{}, fakeStream{}, &grpc.StreamServerInfo{FullMethod: "/svc.Known/Watch"}, handler); err != nil {
		t.Fatal(err)
	}
	if !hasMethod(t, "/svc.Known/Watch") {
		t.Fatal("a registered method lost its name")
	}
}

// hasMethod reports whether scout_grpc_requests_total has a series of method.
func hasMethod(t *testing.T, method string) bool {
	t.Helper()
	registry := prometheus.NewRegistry()
	registry.MustRegister(grpcRequests)
	families, err := registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "method" && label.GetValue() == method {
					return true
				}
			}
		}
	}
	return false
}

func TestKubeAPITransport_CountsAndForgets(t *testing.T) {
	base := roundTripFunc(func(*http.Request) (*http.Response, error) { return &http.Response{StatusCode: 200}, nil })
	rt := KubeAPITransport("ops-test-cluster")(base)
	req := &http.Request{Method: http.MethodGet, URL: &url.URL{Path: "/api/v1/nodes"}}
	if _, err := rt.RoundTrip(req); err != nil {
		t.Fatal(err)
	}
	if got := testutil.ToFloat64(kubeAPIRequests.WithLabelValues("ops-test-cluster", "list", "2xx")); got != 1 {
		t.Fatalf("requests = %v, want 1", got)
	}
	ForgetCluster("ops-test-cluster")
	if hasSeries(t, kubeAPIRequests, "ops-test-cluster") || hasSeries(t, kubeAPIRequestDuration, "ops-test-cluster") {
		t.Fatal("a cluster that left kept its API series")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClusterSizeSampler_SetsKeepsAndRemoves(t *testing.T) {
	clusters := []string{"size-a", "size-b"}
	failing := map[string]bool{}
	sampler := NewClusterSizeSampler(time.Minute, time.Second, func() []string { return clusters },
		func(_ context.Context, id, resource string) (int64, error) {
			if failing[id] {
				return 0, errors.New("forbidden")
			}
			return int64(len(id) + len(resource)), nil
		}, testLogger(t))
	sampler.Sample(context.Background())
	if got := testutil.ToFloat64(clusterSize.WithLabelValues("size-a", "pods")); got != float64(len("size-a")+len("pods")) {
		t.Fatalf("size-a pods = %v", got)
	}
	failing["size-b"] = true
	clusters = []string{"size-b"}
	sampler.Sample(context.Background())
	for _, name := range []string{"size-a", "size-b"} {
		if hasSeries(t, clusterSize, name) {
			t.Fatalf("%s kept its series (left or not answering)", name)
		}
	}
	failing["size-b"] = false
	sampler.Sample(context.Background())
	sampler.clear()
	if hasSeries(t, clusterSize, "size-b") {
		t.Fatal("clear left a series")
	}
}

func TestClusterSizeSampler_CutPassAndDeadCluster(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := map[string]int{}
	sampler := NewClusterSizeSampler(time.Minute, time.Second, func() []string { return []string{"cut-dead", "cut-a", "cut-b"} },
		func(_ context.Context, id, _ string) (int64, error) {
			calls[id]++
			switch id {
			case "cut-dead":
				return 0, errors.New("timeout")
			case "cut-b":
				cancel() // the leadership ends during the pass
			}
			return 1, nil
		}, testLogger(t))
	if n := sampler.Sample(ctx); n != 3 {
		t.Fatalf("listed = %d, want 3", n)
	}
	if calls["cut-dead"] != 1 {
		t.Fatalf("a dead cluster was asked %d times in one pass, want 1", calls["cut-dead"])
	}
	if !hasSeries(t, clusterSize, "cut-a") {
		t.Fatal("the pass set no series before it was cut")
	}
	sampler.clear()
	for _, name := range []string{"cut-a", "cut-b"} {
		if hasSeries(t, clusterSize, name) {
			t.Fatalf("clear after a cut pass left %s", name)
		}
	}
}

func hasSeries(t *testing.T, vec prometheus.Collector, cluster string) bool {
	t.Helper()
	registry := prometheus.NewRegistry()
	registry.MustRegister(vec)
	families, err := registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == TargetClusterLabel && label.GetValue() == cluster {
					return true
				}
			}
		}
	}
	return false
}

func TestClusterCollector(t *testing.T) {
	t.Cleanup(func() { SetClusterLister(nil) })
	collector := NewClusterCollector(ClusterSources{
		Clusters:      func() []ClusterState { return []ClusterState{{"direct", "healthy"}, {"direct", "healthy"}} },
		Subscriptions: func() map[string]int { return map[string]int{"prod": 3} },
		CacheBytes:    func() map[string]int64 { return map[string]int64{"prod": 1024} },
	})
	if n := testutil.CollectAndCount(collector); n != 3 {
		t.Fatalf("series = %d, want clusters + subscriptions + cache bytes", n)
	}
	SetClusterLister(func() []ClusterState { return nil })
	if n := testutil.CollectAndCount(collector, "scout_clusters"); n != 0 {
		t.Fatalf("a lister listing none still reports %d clusters", n)
	}
}
