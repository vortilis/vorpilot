// exec_status.go detects SPDY exec streams that end without an exit status.
//
// With the v4/v5 remotecommand protocols the container runtime always writes a
// metav1.Status to the error stream when the command finishes, success
// included. client-go treats an error stream that closes empty as success, so
// a connection torn down underneath the session looked like "exit 0". That is
// what a tunnelling proxy produced on reconnect when it closed every
// connection of the lost peer with an empty close message,
// indistinguishable from a normal close at the connection level;
// the check stays for any proxy that ends a connection the same way.
//
// The SPDY executor built by NewDialAwareSPDYExecutor therefore counts the
// bytes read from the error stream and reports ErrExecStatusMissing when a
// v4/v5 stream ended cleanly without any status.
//
// The probe lives on the executor, not in the request context: the SPDY
// upgrade response is parsed with http.ReadResponse(reader, nil), so
// resp.Request is nil in the upgrader and carries no context.
package kubernetes

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"

	corev1 "k8s.io/api/core/v1"
	remotecommandconsts "k8s.io/apimachinery/pkg/util/remotecommand"
	"k8s.io/client-go/tools/remotecommand"
	clientspdy "k8s.io/client-go/transport/spdy"
	"k8s.io/streaming/pkg/httpstream"
)

// ErrExecStatusMissing reports an exec stream that ended without the exit
// status the negotiated protocol guarantees: the connection was lost, and the
// command's outcome is unknown.
var ErrExecStatusMissing = errors.New("connection to the container was lost before the command reported an exit status")

// execStatusProbe records one execution's negotiated protocol and how many
// bytes its error stream delivered.
type execStatusProbe struct {
	protocol    atomic.Value // string
	statusBytes atomic.Int64
}

// requiresStatus reports whether the negotiated protocol always sends a
// status. v1–v3 servers legitimately close the error stream empty on success.
func (p *execStatusProbe) requiresStatus() bool {
	protocol, _ := p.protocol.Load().(string)
	return protocol == remotecommandconsts.StreamProtocolV4Name || protocol == remotecommandconsts.StreamProtocolV5Name
}

// newStatusCheckingSPDY pairs the upgrader and executor wrappers around one
// shared probe slot. Like the SPDY upgrader it wraps, which keeps the
// connection of its last round trip, the pair serves one execution at a time.
// build gets the probing upgrader in client-go's spdy.Upgrader form; the
// executor's negotiation unwraps it back to the probing connection.
func newStatusCheckingSPDY(upgrader httpstream.UpgradeRoundTripper, build func(clientspdy.Upgrader) (remotecommand.Executor, error)) (remotecommand.Executor, error) {
	current := &atomic.Pointer[execStatusProbe]{}
	executor, err := build(clientspdy.NewUpgraderForStreaming(statusProbingUpgrader{UpgradeRoundTripper: upgrader, current: current}))
	if err != nil {
		return nil, err
	}
	return statusCheckingExecutor{inner: executor, current: current}, nil
}

// statusProbingUpgrader wraps the SPDY upgrader so the connection of the
// current execution observes its error stream. Without a current probe the
// connection is returned unchanged.
type statusProbingUpgrader struct {
	httpstream.UpgradeRoundTripper
	current *atomic.Pointer[execStatusProbe]
}

func (u statusProbingUpgrader) NewConnection(resp *http.Response) (httpstream.Connection, error) {
	conn, err := u.UpgradeRoundTripper.NewConnection(resp)
	if err != nil || resp == nil {
		return conn, err
	}
	probe := u.current.Load()
	if probe == nil {
		return conn, nil
	}
	probe.protocol.Store(resp.Header.Get(httpstream.HeaderProtocolVersion))
	return &statusProbingConnection{Connection: conn, probe: probe}, nil
}

type statusProbingConnection struct {
	httpstream.Connection
	probe *execStatusProbe
}

func (c *statusProbingConnection) CreateStream(headers http.Header) (httpstream.Stream, error) {
	stream, err := c.Connection.CreateStream(headers)
	if err != nil || headers.Get(corev1.StreamType) != corev1.StreamTypeError {
		return stream, err
	}
	return &statusProbingStream{Stream: stream, probe: c.probe}, nil
}

type statusProbingStream struct {
	httpstream.Stream
	probe *execStatusProbe
}

func (s *statusProbingStream) Read(p []byte) (int, error) {
	n, err := s.Stream.Read(p)
	if n > 0 {
		s.probe.statusBytes.Add(int64(n))
	}
	return n, err
}

// statusCheckingExecutor turns a clean end without the guaranteed status into
// ErrExecStatusMissing. A cancelled execution keeps its original result: the
// caller ended it, so a missing status says nothing about the connection.
type statusCheckingExecutor struct {
	inner   remotecommand.Executor
	current *atomic.Pointer[execStatusProbe]
}

func (e statusCheckingExecutor) Stream(options remotecommand.StreamOptions) error {
	return e.StreamWithContext(context.Background(), options)
}

func (e statusCheckingExecutor) StreamWithContext(ctx context.Context, options remotecommand.StreamOptions) error {
	probe := &execStatusProbe{}
	e.current.Store(probe)
	err := e.inner.StreamWithContext(ctx, options)
	if err != nil || ctx.Err() != nil {
		return err
	}
	if probe.requiresStatus() && probe.statusBytes.Load() == 0 {
		return ErrExecStatusMissing
	}
	return nil
}
