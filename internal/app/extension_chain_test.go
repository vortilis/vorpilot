// extension_chain_test.go checks the App side of the extension's chain links
// on a real App: the instance's links are asked once with the
// licence's deployment policy and reach the App's gRPC server, and a
// licensed standalone App whose instance brings no authentication is refused
// before the server is built, its instance released.
package app

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/server"
)

// noopPolicy is a DeploymentPolicy that lets everything through.
type noopPolicy struct{}

func (noopPolicy) UnaryInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		return handler(ctx, req)
	}
}
func (noopPolicy) StreamInterceptor() grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		return handler(srv, stream)
	}
}
func (noopPolicy) Blocked() bool    { return false }
func (noopPolicy) OnBlocked(func()) {}

func TestNewWithConfigAndExtension_LinksReachTheServerWithTheLicencePolicy(t *testing.T) {
	var hits []string
	record := func(name string) grpc.UnaryServerInterceptor {
		return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
			hits = append(hits, name)
			return handler(ctx, req)
		}
	}
	policy := noopPolicy{}
	instance := &recordingInstance{runtime: &recordingRuntime{}, links: server.ExtensionInterceptors{
		BeforePolicyUnary: []grpc.UnaryServerInterceptor{record("before-policy")},
		AuthUnary:         []grpc.UnaryServerInterceptor{record("auth")},
	}}
	ext := &licensedRecordingExtension{
		recordingExtension: &recordingExtension{instance: instance},
		licence:            &testLicence{policy: policy},
	}
	application, err := NewWithConfigAndExtension(loadTestConfig(t), newIsolatedClusterManager(t), ext)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Shutdown() })
	if len(instance.policies) != 1 || instance.policies[0] != policy {
		t.Fatalf("Interceptors got %v, want the licence's policy once", instance.policies)
	}

	listener := bufconn.Listen(1 << 20)
	application.bufListener = listener
	application.server.SetBuffConnListener(listener)
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- application.server.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-served
	})
	conn, err := application.GetClientConn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pbv1.NewSystemServiceClient(conn).GetVersion(ctx, &pbv1.GetVersionRequest{}); err != nil {
		t.Fatalf("GetVersion through the App's server: %v", err)
	}
	if len(hits) != 2 || hits[0] != "before-policy" || hits[1] != "auth" {
		t.Fatalf("links hit = %v, want [before-policy auth]: the instance's links must reach the App's server", hits)
	}
}

// A licensed standalone App whose instance brings no auth links is refused
// before the server is built, and its instance is released.
func TestNewWithConfigAndExtension_NoAuthenticationIsRefused(t *testing.T) {
	cfg, cm := newOIDCAppFixture(t)
	instance := &recordingInstance{runtime: &recordingRuntime{}}
	application, err := NewWithConfigAndExtension(cfg, cm, &recordingExtension{instance: instance})
	if application != nil {
		t.Cleanup(func() { _ = application.Shutdown() })
		t.Fatal("an App was built without authentication where the OIDC guard is required")
	}
	if !errors.Is(err, errExtensionMissedAuthentication) {
		t.Fatalf("error = %v, want the missing authentication", err)
	}
	if instance.released != 1 || len(instance.wired) != 0 {
		t.Fatalf("released %d times, wired %d times; want released once, never wired", instance.released, len(instance.wired))
	}
}
