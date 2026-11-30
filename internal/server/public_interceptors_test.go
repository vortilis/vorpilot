// public_interceptors_test.go pins the order of the public chain:
// an extension's links before the policy, the deployment policy, its auth
// links, logging — for unary and stream calls, with and without a policy. What
// an extension puts into its links is tested where it lives.
package server

import (
	"context"
	"slices"
	"testing"

	"google.golang.org/grpc"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func testServerLogger(t *testing.T) *logpkg.Logger {
	t.Helper()
	log, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelError, Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })
	return log
}

// chainRecorder records which links a call passed, in order.
type chainRecorder struct{ calls []string }

func (r *chainRecorder) unary(name string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		r.calls = append(r.calls, name)
		return handler(ctx, req)
	}
}

func (r *chainRecorder) stream(name string) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		r.calls = append(r.calls, name)
		return handler(srv, stream)
	}
}

// recordingPolicy is a DeploymentPolicy that only records its links.
type recordingPolicy struct{ recorder *chainRecorder }

func (p recordingPolicy) UnaryInterceptor() grpc.UnaryServerInterceptor {
	return p.recorder.unary("policy")
}
func (p recordingPolicy) StreamInterceptor() grpc.StreamServerInterceptor {
	return p.recorder.stream("policy")
}
func (recordingPolicy) Blocked() bool    { return false }
func (recordingPolicy) OnBlocked(func()) {}

type ctxServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *ctxServerStream) Context() context.Context { return s.ctx }

func TestPublicInterceptorChains_Order(t *testing.T) {
	for name, withPolicy := range map[string]bool{"with a policy": true, "without a policy": false} {
		t.Run(name, func(t *testing.T) {
			recorder := &chainRecorder{}
			ext := ExtensionInterceptors{
				BeforePolicyUnary:  []grpc.UnaryServerInterceptor{recorder.unary("se-gate"), recorder.unary("route")},
				BeforePolicyStream: []grpc.StreamServerInterceptor{recorder.stream("se-gate"), recorder.stream("route")},
				AuthUnary:          []grpc.UnaryServerInterceptor{recorder.unary("oidc"), recorder.unary("gate")},
				AuthStream:         []grpc.StreamServerInterceptor{recorder.stream("oidc"), recorder.stream("gate")},
			}
			var policy DeploymentPolicy
			want := []string{"se-gate", "route", "oidc", "gate"}
			if withPolicy {
				policy = recordingPolicy{recorder: recorder}
				want = []string{"se-gate", "route", "policy", "oidc", "gate"}
			}
			unary, stream := publicInterceptorChains(policy, ext, chainOptions{}, testServerLogger(t))

			chain := logpkg.ChainUnaryInterceptors(unary...)
			_, err := chain(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: "/scout.v1.ClusterService/ListClusters"},
				func(context.Context, any) (any, error) {
					recorder.calls = append(recorder.calls, "handler")
					return nil, nil
				})
			if err != nil {
				t.Fatal(err)
			}
			if got := recorder.calls; !slices.Equal(got, append(slices.Clone(want), "handler")) {
				t.Fatalf("unary chain = %v, want %v then the handler", got, want)
			}

			recorder.calls = nil
			streamChain := logpkg.ChainStreamInterceptors(stream...)
			err = streamChain(nil, &ctxServerStream{ctx: context.Background()}, &grpc.StreamServerInfo{FullMethod: "/scout.v1.ClusterService/WatchClusters"},
				func(any, grpc.ServerStream) error { recorder.calls = append(recorder.calls, "handler"); return nil })
			if err != nil {
				t.Fatal(err)
			}
			if got := recorder.calls; !slices.Equal(got, append(slices.Clone(want), "handler")) {
				t.Fatalf("stream chain = %v, want %v then the handler", got, want)
			}
		})
	}
}

func TestExtensionInterceptors_Authenticates(t *testing.T) {
	recorder := &chainRecorder{}
	if (ExtensionInterceptors{}).Authenticates() {
		t.Error("empty links authenticate nothing")
	}
	if (ExtensionInterceptors{AuthUnary: []grpc.UnaryServerInterceptor{recorder.unary("oidc")}}).Authenticates() {
		t.Error("unary-only auth leaves streams unauthenticated")
	}
	full := ExtensionInterceptors{
		AuthUnary:  []grpc.UnaryServerInterceptor{recorder.unary("oidc")},
		AuthStream: []grpc.StreamServerInterceptor{recorder.stream("oidc")},
	}
	if !full.Authenticates() {
		t.Error("both kinds of call verified must authenticate")
	}
}
