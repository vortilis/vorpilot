// dial_scope_test.go verifies that a scoped dial ends with its scope and that
// a connection arriving after the scope ended is closed, not pooled.
package kubernetes

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScopedDial_EndsWithTheScope(t *testing.T) {
	dialEnded := make(chan error, 1)
	dial := ScopedDial(func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done() // a silent peer: the dial only ever ends by cancellation
		dialEnded <- ctx.Err()
		return nil, ctx.Err()
	})
	scope, end := context.WithCancel(t.Context())
	// net/http dials under a context detached from the request's
	// cancellation; only the scope value still reaches the dial.
	go func() { _, _ = dial(context.WithoutCancel(WithDialScope(scope)), "tcp", "remote:443") }()
	end()
	select {
	case err := <-dialEnded:
		assert.ErrorIs(t, err, context.Canceled, "the scope's end cancelled the dial")
	case <-time.After(2 * time.Second):
		t.Fatal("the dial outlived its scope")
	}
}

func TestScopedDial_LateConnectionIsClosed(t *testing.T) {
	local, remote := net.Pipe()
	defer remote.Close()
	release := make(chan struct{})
	dial := ScopedDial(func(context.Context, string, string) (net.Conn, error) {
		<-release // ignores cancellation, like a dial past the point of no return
		return local, nil
	})
	scope, end := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() {
		_, err := dial(WithDialScope(scope), "tcp", "remote:443")
		result <- err
	}()
	end()
	close(release)
	require.ErrorIs(t, <-result, errDialScopeEnded)
	_, err := local.Write([]byte("x"))
	assert.ErrorIs(t, err, io.ErrClosedPipe, "the late connection was closed")
}

func TestScopedDial_WithoutAScopeDialsAsBefore(t *testing.T) {
	local, remote := net.Pipe()
	defer remote.Close()
	dial := ScopedDial(func(context.Context, string, string) (net.Conn, error) { return local, nil })
	conn, err := dial(t.Context(), "tcp", "remote:443")
	require.NoError(t, err)
	assert.Same(t, local, conn)
}
