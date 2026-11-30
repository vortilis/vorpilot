// access_log_test.go pins what the access log takes from a call: the cluster
// a request names (directly or one message down), the extension's skip and
// hash, and the metrics link in the chain counting a call once.
package server

import (
	"context"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/observability/ops"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func TestClusterOf(t *testing.T) {
	cases := map[string]struct {
		req  any
		want string
	}{
		"direct field":     {&pbv1.ClusterRequest{ClusterId: "prod"}, "prod"},
		"one message down": {&pbv1.GetResourceRequest{Resource: &pbv1.ResourceIdentifier{ClusterId: "edge"}}, "edge"},
		"none":             {&pbv1.GetResourceRequest{}, ""},
		"not a message":    {"text", ""},
		"nil":              {nil, ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := clusterOf(tc.req); got != tc.want {
				t.Fatalf("clusterOf = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAccessLog_SkipAndHash(t *testing.T) {
	var hashed []string
	access := newAccessLogger(testServerLogger(t), AccessLog{
		Hash: func(user string) string { hashed = append(hashed, user); return "h" },
		Skip: func(method string) bool { return method == "/x.S/Frequent" },
	})
	ctx := identity.ContextWithIdentity(context.Background(), "dev@example.com", nil)
	handler := func(context.Context, any) (any, error) { return nil, nil }
	for _, method := range []string{"/x.S/Frequent", "/x.S/Rare"} {
		if _, err := access.unary()(ctx, &pbv1.ClusterRequest{ClusterId: "prod"}, &grpc.UnaryServerInfo{FullMethod: method}, handler); err != nil {
			t.Fatal(err)
		}
	}
	if len(hashed) != 1 || hashed[0] != "dev@example.com" {
		t.Fatalf("hashed = %v, want the rare call's user only", hashed)
	}
}

func TestPublicInterceptorChains_MetricsCountOnce(t *testing.T) {
	const method = "/scout.v1.Test/CountedOnce"
	unary, _ := publicInterceptorChains(nil, ExtensionInterceptors{}, chainOptions{metrics: true, accessLog: true}, testServerLogger(t))
	chain := logpkg.ChainUnaryInterceptors(unary...)
	_, err := chain(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: method},
		func(context.Context, any) (any, error) { return nil, status.Error(codes.NotFound, "gone") })
	if status.Code(err) != codes.NotFound {
		t.Fatalf("err = %v", err)
	}
	registry := prometheus.NewRegistry()
	registry.MustRegister(ops.Collectors()...)
	families, err := registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var counted float64
	for _, family := range families {
		if family.GetName() != "scout_grpc_requests_total" {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := map[string]string{}
			for _, label := range metric.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}
			if labels["method"] == method && labels["code"] == "NotFound" {
				counted += metric.GetCounter().GetValue()
			}
		}
	}
	if counted != 1 {
		t.Fatalf("scout_grpc_requests_total{method,code=NotFound} = %v, want 1", counted)
	}
}
