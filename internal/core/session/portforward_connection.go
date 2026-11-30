// portforward_connection.go is the Kubernetes half of a port-forward connection
// that another component multiplexes: one independent upgraded
// transport per logical connection, with its data and error streams. The
// session owns dialing (protocol choice, the current credential of a remote
// cluster) and the abort semantics of a stalled transport; how the bytes reach
// the listener that runs outside Scout is the multiplexer's, not the core's.
package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/streaming/pkg/httpstream"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// PortForwardConnection is one Kubernetes port-forward stream pair to the
// session's target. Write/Read carry the data; CloseWrite ends the write
// direction (the response can still be read); ErrorStream carries the target's
// error text; Close aborts the transport. Close is idempotent and never blocks
// on a stalled peer.
type PortForwardConnection struct {
	tunnel *remoteTunnel
}

// Write sends bytes to the target.
func (c *PortForwardConnection) Write(p []byte) (int, error) { return c.tunnel.data.Write(p) }

// Read receives bytes from the target.
func (c *PortForwardConnection) Read(p []byte) (int, error) { return c.tunnel.data.Read(p) }

// CloseWrite half-closes the data stream: an empty FIN frame towards the target
// while its response stays readable.
func (c *PortForwardConnection) CloseWrite() error { return c.tunnel.data.Close() }

// ErrorStream is the target's error stream; it ends when the connection does.
func (c *PortForwardConnection) ErrorStream() io.Reader { return c.tunnel.error }

// Close aborts the transport (raw close, then an asynchronous stream reset).
func (c *PortForwardConnection) Close() {
	if c != nil {
		c.tunnel.Close()
	}
}

// OpenConnection opens one Kubernetes port-forward connection to the session's
// target within setupTimeout (5s when not positive). connectionID names the
// request in the Kubernetes headers and the log. Each call resolves the
// current credential of a remote cluster.
func (pfs *PortForwardSession) OpenConnection(ctx context.Context, connectionID uint64, setupTimeout time.Duration) (*PortForwardConnection, error) {
	tunnel, err := pfs.openRemoteTunnel(ctx, connectionID, setupTimeout)
	if err != nil {
		return nil, err
	}
	return &PortForwardConnection{tunnel: tunnel}, nil
}

// MarkConnectionStarted and MarkConnectionEnded feed the session's connection
// accounting (LastActivity, IsReapEligible, health). The multiplexer calls them
// exactly as the embedded listener does: started once a connection is
// established and still wanted, ended only for a started one.
func (pfs *PortForwardSession) MarkConnectionStarted() { pfs.recordConnectionStart() }

// MarkConnectionEnded is the counterpart of MarkConnectionStarted.
func (pfs *PortForwardSession) MarkConnectionEnded() { pfs.recordConnectionEnd(nil) }

// AdoptContext hands the session's lifetime to its owner: the session context
// becomes ctx, and the context it was created with is cancelled. The owner of a
// published external session calls it right after PublishExternal.
func (pfs *PortForwardSession) AdoptContext(ctx context.Context, cancel context.CancelFunc) {
	pfs.mu.Lock()
	oldCancel := pfs.cancel
	pfs.ctx = ctx
	pfs.cancel = cancel
	pfs.mu.Unlock()
	if oldCancel != nil {
		oldCancel()
	}
}

// Logger is the session's logger.
func (pfs *PortForwardSession) Logger() *logpkg.Logger { return pfs.logger }

type remoteTunnel struct {
	transport httpstream.Connection
	error     httpstream.Stream
	data      httpstream.Stream
	closeOnce sync.Once
}

type physicalTransportAborter interface {
	AbortTransport()
}

func abortHTTPStreamConnection(transport httpstream.Connection) {
	if aborter, ok := transport.(physicalTransportAborter); ok {
		aborter.AbortTransport()
		return
	}
	// Test/custom transports predating physical ownership retain the legacy
	// fallback. Production SPDY and WebSocket connections always implement the
	// raw abort contract above.
	_ = transport.Close()
}

func (t *remoteTunnel) Close() {
	if t == nil {
		return
	}
	t.closeOnce.Do(func() {
		// Raw abort comes before any protocol cleanup. httpstream.Close/Reset may
		// share a stalled frame-writer lock, whereas closing the physical socket
		// immediately releases all protocol readers and writers.
		if t.transport != nil {
			abortHTTPStreamConnection(t.transport)
		}
		// The socket close alone does not free spdystream when the target is still
		// sending and nothing reads the data stream: a frame worker stays blocked
		// delivering to it, Serve stays blocked queueing frames behind it, and
		// both leak. Reset closes the stream's channels before it
		// writes RST, so it releases the worker even while the frame writer is
		// stalled; with the socket gone that write then fails fast.
		streams := []httpstream.Stream{t.data, t.error}
		go func() {
			for _, stream := range streams {
				if stream != nil {
					_ = stream.Reset()
				}
			}
		}()
	})
}

type remoteTunnelSetup struct {
	mu      sync.Mutex
	tunnel  *remoteTunnel
	aborted bool
}

func (s *remoteTunnelSetup) ownTransport(transport httpstream.Connection) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.aborted {
		abortHTTPStreamConnection(transport)
		return false
	}
	s.tunnel.transport = transport
	return true
}

func (s *remoteTunnelSetup) ownStream(stream httpstream.Stream, data bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.aborted {
		return false
	}
	if data {
		s.tunnel.data = stream
	} else {
		s.tunnel.error = stream
	}
	return true
}

func (s *remoteTunnelSetup) abort() {
	s.mu.Lock()
	if s.aborted {
		s.mu.Unlock()
		return
	}
	s.aborted = true
	tunnel := s.tunnel
	s.tunnel = nil
	s.mu.Unlock()
	if tunnel != nil {
		tunnel.Close()
	}
}

func (s *remoteTunnelSetup) take() *remoteTunnel {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.aborted {
		return nil
	}
	tunnel := s.tunnel
	s.tunnel = nil
	return tunnel
}

// startRemote intentionally opens no Kubernetes tunnel. Each connection opens
// its own transport (OpenConnection) so bytes are never replayed on reconnect.
func (pfs *PortForwardSession) startRemote() error {
	close(pfs.readyCh)
	pfs.logger.TypedInfo(logpkg.LogTypeSession, "Remote port-forward session initialized (its owner opens the connections)")
	return nil
}

func (pfs *PortForwardSession) openRemoteTunnel(ctx context.Context, connectionID uint64, setupTimeout time.Duration) (*remoteTunnel, error) {
	if setupTimeout <= 0 {
		setupTimeout = 5 * time.Second
	}
	setupCtx, cancel := context.WithTimeout(ctx, setupTimeout)
	defer cancel()
	current, err := pfs.currentRestConfig(setupCtx)
	if err != nil {
		return nil, fmt.Errorf("resolve current Kubernetes access: %w", err)
	}
	serverURL, err := podPortForwardURL(current, pfs.namespace, pfs.resolvedPodName)
	if err != nil {
		return nil, fmt.Errorf("parse Kubernetes server URL: %w", err)
	}
	restConfig := rest.CopyConfig(current)
	if restConfig.Timeout <= 0 || restConfig.Timeout > setupTimeout {
		restConfig.Timeout = setupTimeout
	}
	dialer, err := pfs.createRemoteDialer(setupCtx, restConfig, serverURL)
	if err != nil {
		return nil, fmt.Errorf("create Kubernetes port-forward dialer: %w", err)
	}
	setup := &remoteTunnelSetup{tunnel: &remoteTunnel{}}
	setupDone := make(chan struct{})
	go func() {
		select {
		case <-setupCtx.Done():
			setup.abort()
		case <-setupDone:
		}
	}()
	err = pfs.setupRemoteTunnel(setupCtx, connectionID, dialer, setup)
	close(setupDone)
	if cause := context.Cause(setupCtx); cause != nil {
		setup.abort()
		return nil, cause
	}
	if err != nil {
		setup.abort()
		return nil, normalizeRemoteSetupError(setupCtx, err)
	}
	tunnel := setup.take()
	if tunnel == nil {
		return nil, context.Cause(setupCtx)
	}
	return tunnel, nil
}

func (pfs *PortForwardSession) currentRestConfig(ctx context.Context) (*rest.Config, error) {
	if pfs.resolveRestConfig == nil {
		return pfs.restConfig, nil
	}
	current, err := pfs.resolveRestConfig(ctx)
	if err != nil {
		return nil, err
	}
	if current == nil {
		return nil, fmt.Errorf("current Kubernetes rest config is unavailable")
	}
	return current, nil
}

// normalizeRemoteSetupError keeps the setup result stable when a socket
// deadline fires at the same instant as the context deadline. The runtime may
// surface the socket timeout just before context.WithTimeout publishes Err;
// callers should still observe the setup deadline that owns that socket.
func normalizeRemoteSetupError(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	deadline, hasDeadline := ctx.Deadline()
	var timeoutError net.Error
	if hasDeadline && !time.Now().Before(deadline) && errors.As(err, &timeoutError) && timeoutError.Timeout() {
		return context.DeadlineExceeded
	}
	return err
}

func (pfs *PortForwardSession) createRemoteDialer(ctx context.Context, restConfig *rest.Config, serverURL *url.URL) (httpstream.Dialer, error) {
	if pfs.remoteDialerOpener != nil {
		return pfs.remoteDialerOpener(restConfig, serverURL)
	}
	switch pfs.protocol {
	case scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_WEBSOCKET:
		return createContextWebSocketDialer(ctx, serverURL, restConfig)
	case scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY:
		return createContextSPDYDialer(ctx, serverURL, restConfig)
	default:
		return pfs.createContextAutoDialer(ctx, serverURL, restConfig)
	}
}

func (pfs *PortForwardSession) setupRemoteTunnel(ctx context.Context, connectionID uint64, dialer httpstream.Dialer, setup *remoteTunnelSetup) error {
	transport, protocol, err := dialer.Dial(pfs.getProtocols()...)
	if err != nil {
		return fmt.Errorf("open Kubernetes port-forward transport: %w", err)
	}
	if !setup.ownTransport(transport) {
		return context.Cause(ctx)
	}
	pfs.logger.TypedInfof(logpkg.LogTypeSession, "Remote connection %d negotiated protocol %s", connectionID, protocol)
	requestID := fmt.Sprintf("%d", connectionID)
	errorStream, err := transport.CreateStream(pfs.remoteStreamHeaders(corev1.StreamTypeError, requestID))
	if err != nil {
		return fmt.Errorf("create Kubernetes error stream: %w", err)
	}
	if !setup.ownStream(errorStream, false) {
		return context.Cause(ctx)
	}
	dataStream, err := transport.CreateStream(pfs.remoteStreamHeaders(corev1.StreamTypeData, requestID))
	if err != nil {
		return fmt.Errorf("create Kubernetes data stream: %w", err)
	}
	if !setup.ownStream(dataStream, true) {
		return context.Cause(ctx)
	}
	return nil
}

func (pfs *PortForwardSession) remoteStreamHeaders(streamType, requestID string) http.Header {
	headers := http.Header{}
	headers.Set(corev1.StreamType, streamType)
	headers.Set(corev1.PortHeader, fmt.Sprintf("%d", pfs.podPort))
	headers.Set(corev1.PortForwardRequestIDHeader, requestID)
	return headers
}
