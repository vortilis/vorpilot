// deployment_policy.go declares the deployment-wide admission the server takes
// from outside: an extension's licence — a standalone server
// without one serves nothing. The free core (Desktop, Server CE) sets no
// policy; Server CE has no remote port-forward because no provider exists. The
// server only chains the policy's interceptors and closes every stream when
// the deployment becomes blocked; it knows nothing about licences.
package server

import "google.golang.org/grpc"

// DeploymentPolicy is the deployment-wide admission of every public RPC. nil
// means none: no interceptor, never blocked.
type DeploymentPolicy interface {
	// UnaryInterceptor and StreamInterceptor refuse what the deployment may
	// not serve now. They run after the extension's links before the policy and
	// before OIDC.
	UnaryInterceptor() grpc.UnaryServerInterceptor
	StreamInterceptor() grpc.StreamServerInterceptor
	// Blocked reports whether the whole deployment is blocked now; the
	// StreamGate refuses new gated streams while it is.
	Blocked() bool
	// OnBlocked registers fn to run on every transition into the blocked
	// state; the server closes every in-flight stream there. Call before the
	// server serves.
	OnBlocked(fn func())
}
