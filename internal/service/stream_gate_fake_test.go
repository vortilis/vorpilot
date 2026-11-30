// stream_gate_fake_test.go is the stream gate of these tests (the
// real one lives in an extension). It does what the core's
// services rely on, through the core's own seam (clusteraccess.WithStreamScope):
// a tracked stream gets a scope function in its context; ScopeStream binds the
// stream to a cluster with its refusal; CancelWhere closes the scoped streams
// a predicate matches, and the closed stream answers with that refusal — not
// with whatever its handler made of the cancellation. Whether the caller is an
// admin is decided when the stream is scoped; an identity-less stream is never
// closed.
package service

import (
	"context"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/identity"
)

// testStreamScope is what a CancelWhere predicate sees of a scoped stream.
type testStreamScope struct {
	ClusterID string
	User      string
	Admin     bool
}

type testGatedStream struct {
	cancel   context.CancelFunc
	scope    testStreamScope
	scoped   bool
	refusal  func() error
	closeErr error
}

type testStreamGate struct {
	admin func(ctx context.Context) bool

	mu      sync.Mutex
	next    int
	streams map[int]*testGatedStream
}

func newTestStreamGate(admin func(ctx context.Context) bool) *testStreamGate {
	return &testStreamGate{admin: admin, streams: map[int]*testGatedStream{}}
}

// run runs call as the handler of a stream the gate tracks.
func (g *testStreamGate) run(ctx context.Context, call func(ctx context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	g.mu.Lock()
	g.next++
	id := g.next
	g.streams[id] = &testGatedStream{cancel: cancel, scope: testStreamScope{User: identity.UserFromContext(ctx)}}
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.streams, id)
		g.mu.Unlock()
	}()

	ctx = clusteraccess.WithStreamScope(ctx, func(scopeCtx context.Context, clusterID string, refusal func() error) bool {
		admin := g.admin != nil && g.admin(scopeCtx)
		g.mu.Lock()
		defer g.mu.Unlock()
		stream := g.streams[id]
		if stream == nil {
			return false // the stream already ended, as the real gate answers
		}
		stream.scope.ClusterID, stream.scope.Admin = clusterID, admin
		stream.scoped, stream.refusal = true, refusal
		return true
	})
	err := call(ctx)
	g.mu.Lock()
	closeErr := g.streams[id].closeErr
	g.mu.Unlock()
	if closeErr != nil {
		return closeErr
	}
	return err
}

// CancelWhere closes the scoped streams match selects and reports how many.
func (g *testStreamGate) CancelWhere(match func(testStreamScope) bool) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	closed := 0
	for _, stream := range g.streams {
		// Like the real gate: an identity-less (system) stream is never closed.
		if !stream.scoped || stream.scope.User == "" || stream.closeErr != nil || !match(stream.scope) {
			continue
		}
		if stream.refusal != nil {
			stream.closeErr = stream.refusal()
		}
		if stream.closeErr == nil {
			// The real gate's fallback for a missing or nil refusal.
			stream.closeErr = status.Errorf(codes.NotFound, "cluster %q not found", stream.scope.ClusterID)
		}
		stream.cancel()
		closed++
	}
	return closed
}
