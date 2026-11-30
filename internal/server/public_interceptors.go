// public_interceptors.go assembles the public Scout middleware chain (the core
// holds no replica-coordination or OIDC code — an extension brings those
// links):
//
//	extension before the policy → metrics → deployment policy → extension auth → logging → access log
//
// The extension's links before the policy are its own side-effect-free gates
// (which may route a method to another replica); its auth links are the OIDC
// guard, then session enforcement and in-flight stream teardown. The free core
// runs without them: a deployment that needs the OIDC guard is refused at
// startup (internal/app).
//
// Metrics (when the process serves them) come after the extension's gates: a
// call a replica routes elsewhere, which the proxy then retries on the right
// one, counts once, where it is served; refusals of the policy and of the
// guard count with their code. The access log comes last, where the caller is
// known.
package server

import (
	"slices"

	"google.golang.org/grpc"

	"vortilis.com/vorpilot/internal/observability/ops"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ExtensionInterceptors are an extension's links of the public chain. The
// chain is fixed when the server is built, so they come before NewGRPCServer.
// Empty in the free core.
type ExtensionInterceptors struct {
	// BeforePolicy* run first, before the deployment policy: the extension's
	// own gates, routing included.
	BeforePolicyUnary  []grpc.UnaryServerInterceptor
	BeforePolicyStream []grpc.StreamServerInterceptor
	// Auth* run after the policy, before logging: the OIDC guard, then
	// session enforcement (blocked users) and the stream gate.
	AuthUnary  []grpc.UnaryServerInterceptor
	AuthStream []grpc.StreamServerInterceptor
	// AccessLog is the extension's part of the access log (user_hash, calls
	// to leave out).
	AccessLog AccessLog
}

// chainOptions are the core's optional links.
type chainOptions struct {
	metrics   bool // the process serves metrics
	accessLog bool // SCOUT_ACCESS_LOG, never in embedded mode
}

// Authenticates reports whether the links verify the caller on both kinds of
// call.
func (e ExtensionInterceptors) Authenticates() bool {
	return len(e.AuthUnary) > 0 && len(e.AuthStream) > 0
}

func publicInterceptorOptions(policy DeploymentPolicy, ext ExtensionInterceptors, options chainOptions, log *logpkg.Logger) []grpc.ServerOption {
	unary, stream := publicInterceptorChains(policy, ext, options, log)
	return []grpc.ServerOption{
		grpc.UnaryInterceptor(logpkg.ChainUnaryInterceptors(unary...)),
		grpc.StreamInterceptor(logpkg.ChainStreamInterceptors(stream...)),
	}
}

// publicInterceptorChains lists the chain's links in order.
func publicInterceptorChains(policy DeploymentPolicy, ext ExtensionInterceptors, options chainOptions, log *logpkg.Logger) ([]grpc.UnaryServerInterceptor, []grpc.StreamServerInterceptor) {
	unary := slices.Clone(ext.BeforePolicyUnary)
	stream := slices.Clone(ext.BeforePolicyStream)
	if options.metrics {
		unary = append(unary, ops.UnaryMetricsInterceptor())
		stream = append(stream, ops.StreamMetricsInterceptor())
	}
	// The chains do not take nil, so without a policy it is left out.
	if policy != nil {
		unary = append(unary, policy.UnaryInterceptor())
		stream = append(stream, policy.StreamInterceptor())
	}
	unary = append(unary, ext.AuthUnary...)
	stream = append(stream, ext.AuthStream...)
	unary = append(unary, logpkg.UnaryLoggingInterceptor(log))
	stream = append(stream, logpkg.StreamLoggingInterceptor(log))
	if options.accessLog {
		access := newAccessLogger(log, ext.AccessLog)
		unary = append(unary, access.unary())
		stream = append(stream, access.stream())
	}
	return unary, stream
}
