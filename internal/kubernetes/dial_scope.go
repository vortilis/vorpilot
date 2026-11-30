// dial_scope.go binds the dials of a short-lived client to the operation that
// asked for them. net/http detaches a dial from its request, so a dial that
// outlives a timed-out operation would hold its connection slot (a remote
// connection's, behind the remote Dial) until the connect timeout and then park
// the connection in an idle pool nobody uses. A client whose rest.Config Dial
// is wrapped with ScopedDial and whose requests run under WithDialScope ends
// every dial with that scope, and closes a connection that arrives after it.
//
// Used for one-shot reviews over a remote connection (RemoteIdentityCanList) and by an
// extension's periodic probes; the caller learns which hop a timed-out dial
// was waiting on from its own trace in the context — context values reach the
// dial.
package kubernetes

import (
	"context"
	"errors"
	"net"
)

// dialScopeKey carries the scope context to the dials made under it.
type dialScopeKey struct{}

// errDialScopeEnded: a dial finished after the scope that asked for it.
var errDialScopeEnded = errors.New("the operation ended before its dial finished")

// WithDialScope marks ctx as the scope of the dials its requests make: a dial
// through a ScopedDial ends when ctx does. Cancel ctx when the operation
// ends.
func WithDialScope(ctx context.Context) context.Context {
	return context.WithValue(ctx, dialScopeKey{}, ctx)
}

// ScopedDial bounds every dial by the scope its request carries
// (WithDialScope): the dial is cancelled when the scope ends, and a connection
// that arrives after that is closed instead of entering the idle pool. A
// request without a scope dials as before.
func ScopedDial(dial func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		scope, ok := ctx.Value(dialScopeKey{}).(context.Context)
		if !ok {
			return dial(ctx, network, address)
		}
		dialCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(scope, cancel)
		defer stop()
		conn, err := dial(dialCtx, network, address)
		if err == nil && scope.Err() != nil {
			_ = conn.Close()
			return nil, errDialScopeEnded
		}
		return conn, err
	}
}
