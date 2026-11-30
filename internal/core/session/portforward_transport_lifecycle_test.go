// portforward_transport_lifecycle_test.go exercises physical transport abort
// against real SPDY and SPDY-over-WebSocket peers. The multiplexer's FIN and
// sibling behavior over these peers is tested with the remote
// port-forward owner.
package session

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gwebsocket "github.com/gorilla/websocket"
	"go.uber.org/goleak"
	corev1 "k8s.io/api/core/v1"
	pfconstants "k8s.io/apimachinery/pkg/util/portforward"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/streaming/pkg/httpstream"
	streamspdy "k8s.io/streaming/pkg/httpstream/spdy"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

type createStreamFailureConnection struct {
	first      httpstream.Stream
	createCall atomic.Int32
	closeCall  atomic.Int32
	closed     chan bool
}

type closeTrackingConn struct {
	net.Conn
	closed atomic.Bool
}

// stubHTTPStream is a stream that is never read or written.
type stubHTTPStream struct{}

func (stubHTTPStream) Read([]byte) (int, error)  { return 0, io.EOF }
func (stubHTTPStream) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func (stubHTTPStream) Close() error              { return nil }
func (stubHTTPStream) Reset() error              { return nil }
func (stubHTTPStream) Headers() http.Header      { return http.Header{} }
func (stubHTTPStream) Identifier() uint32        { return 1 }

func (c *closeTrackingConn) Close() error {
	c.closed.Store(true)
	return c.Conn.Close()
}

func (c *createStreamFailureConnection) CreateStream(http.Header) (httpstream.Stream, error) {
	if c.createCall.Add(1) == 1 {
		return c.first, nil
	}
	return nil, io.ErrUnexpectedEOF
}
func (c *createStreamFailureConnection) Close() error {
	c.closeCall.Add(1)
	return nil
}
func (c *createStreamFailureConnection) CloseChan() <-chan bool           { return c.closed }
func (*createStreamFailureConnection) SetIdleTimeout(time.Duration)       {}
func (*createStreamFailureConnection) RemoveStreams(...httpstream.Stream) {}

func TestPortForwardSession_CreateStreamFailureRawAbortsBeforeProtocolClose(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	raw := &closeTrackingConn{Conn: client}
	protocol := &createStreamFailureConnection{first: stubHTTPStream{}, closed: make(chan bool)}
	transport := &rawAbortConnection{Connection: protocol, raw: raw}
	pfs := &PortForwardSession{
		restConfig: &rest.Config{Host: "https://kubernetes.invalid"}, namespace: "default", resolvedPodName: "pod", podPort: 80,
		logger: testLogger(t),
		remoteDialerOpener: func(*rest.Config, *url.URL) (httpstream.Dialer, error) {
			return fixedTestDialer{connection: transport}, nil
		},
	}
	if _, err := pfs.openRemoteTunnel(context.Background(), 1, time.Second); err == nil {
		t.Fatal("CreateStream failure unexpectedly succeeded")
	}
	if got := protocol.closeCall.Load(); got != 0 {
		t.Fatalf("protocol Close called %d times before raw abort", got)
	}
	if !raw.closed.Load() {
		t.Fatal("setup rollback did not close the physical transport")
	}
}

func TestRemoteTunnel_CompletedTLSRetainsPhysicalAbort(t *testing.T) {
	baseline := goleak.IgnoreCurrent()
	defer goleak.VerifyNone(t, baseline)

	for _, protocol := range []scoutv1.PortForwardProtocol{
		scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY,
		scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_WEBSOCKET,
	} {
		t.Run(protocol.String(), func(t *testing.T) {
			peerClosed := make(chan struct{})
			server := newProductionTLSPortForwardServer(t, protocol, func(stream httpstream.Stream) {
				_, _ = io.Copy(io.Discard, stream)
			}, peerClosed)
			defer server.Close()
			pfs := productionPortForwardSession(t, server.URL, protocol)
			physical := make(chan net.Conn, 1)
			dialer := &net.Dialer{}
			pfs.restConfig.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
				conn, err := dialer.DialContext(ctx, network, address)
				if err == nil {
					physical <- conn
				}
				return conn, err
			}
			tunnel, err := pfs.openRemoteTunnel(context.Background(), 1, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			abortable, ok := tunnel.transport.(*rawAbortConnection)
			if !ok {
				t.Fatalf("production transport = %T, want rawAbortConnection", tunnel.transport)
			}
			if dialed := <-physical; abortable.raw != dialed {
				t.Fatalf("abort handle = %T %p, physical Dial result = %T %p", abortable.raw, abortable.raw, dialed, dialed)
			}
			started := time.Now()
			tunnel.Close()
			if elapsed := time.Since(started); elapsed > 250*time.Millisecond {
				t.Fatalf("completed TLS physical abort took %v", elapsed)
			}
			select {
			case <-peerClosed:
			case <-time.After(time.Second):
				t.Fatal("TLS peer did not observe physical close")
			}
		})
	}
}

func TestRawAbortConnection_CompletedTLSStalledPeerDoesNotWaitForCloseNotify(t *testing.T) {
	baseline := goleak.IgnoreCurrent()
	defer goleak.VerifyNone(t, baseline)

	certificateServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	certificate := certificateServer.TLS.Certificates[0]
	certificateServer.Close()
	clientRaw, serverRaw := net.Pipe()
	defer serverRaw.Close()
	clientTLS := tls.Client(clientRaw, &tls.Config{InsecureSkipVerify: true}) // test-only certificate
	serverTLS := tls.Server(serverRaw, &tls.Config{Certificates: []tls.Certificate{certificate}})
	serverHandshake := make(chan error, 1)
	go func() { serverHandshake <- serverTLS.Handshake() }()
	if err := clientTLS.Handshake(); err != nil {
		t.Fatal(err)
	}
	if err := <-serverHandshake; err != nil {
		t.Fatal(err)
	}
	// The server intentionally performs no TLS Read after the completed
	// handshake. tls.Conn.Close would block writing close_notify to net.Pipe.
	abortable := &rawAbortConnection{Connection: newTestHTTPConnection(), raw: physicalConnection(clientTLS)}
	if abortable.raw != clientRaw {
		t.Fatalf("physicalConnection returned %T, want pre-TLS net.Pipe endpoint", abortable.raw)
	}
	closed := make(chan struct{})
	go func() {
		abortable.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("physical abort waited for TLS close_notify")
	}
	buffer := make([]byte, 1)
	readResult := make(chan error, 1)
	go func() {
		_, err := serverRaw.Read(buffer)
		readResult <- err
	}()
	select {
	case err := <-readResult:
		if err == nil || !strings.Contains(err.Error(), "closed") && err != io.EOF {
			t.Fatalf("physical TLS peer read = %v, want closed connection", err)
		}
	case <-time.After(time.Second):
		t.Fatal("physical TLS peer did not observe close")
	}
}

func TestRemoteTunnel_NestedTLSProxyRetainsOutermostPhysicalAbort(t *testing.T) {
	baseline := goleak.IgnoreCurrent()
	defer goleak.VerifyNone(t, baseline)

	peerClosed := make(chan struct{})
	target := newProductionTLSPortForwardServer(t, scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY, func(stream httpstream.Stream) {
		_, _ = io.Copy(io.Discard, stream)
	}, peerClosed)
	defer target.Close()
	proxy := newTLSConnectProxy(t, target.URL)
	defer proxy.Close()
	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	pfs := productionPortForwardSession(t, target.URL, scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY)
	pfs.restConfig.Proxy = http.ProxyURL(proxyURL)
	physical := make(chan net.Conn, 1)
	dialer := &net.Dialer{}
	pfs.restConfig.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, dialErr := dialer.DialContext(ctx, network, address)
		if dialErr == nil {
			physical <- conn
		}
		return conn, dialErr
	}
	tunnel, err := pfs.openRemoteTunnel(context.Background(), 1, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	abortable := tunnel.transport.(*rawAbortConnection)
	if dialed := <-physical; abortable.raw != dialed {
		t.Fatalf("nested TLS abort handle = %T, want outermost custom Dial connection %T", abortable.raw, dialed)
	}
	started := time.Now()
	tunnel.Close()
	if elapsed := time.Since(started); elapsed > 250*time.Millisecond {
		t.Fatalf("nested TLS physical abort took %v", elapsed)
	}
	select {
	case <-peerClosed:
	case <-time.After(time.Second):
		t.Fatal("nested TLS target did not observe physical close")
	}
}

// Close of a connection whose protocol writer is stalled (the peer stopped
// reading) returns at once and releases the writer: the multiplexer's
// teardown never waits behind a blocked DATA write.
func TestPortForwardConnection_ProductionRawAbortUnblocksStalledWriter(t *testing.T) {
	baseline := goleak.IgnoreCurrent()
	defer goleak.VerifyNone(t, baseline)

	for _, protocol := range []scoutv1.PortForwardProtocol{
		scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY,
		scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_WEBSOCKET,
	} {
		t.Run(protocol.String(), func(t *testing.T) {
			dataAccepted := make(chan struct{})
			peerClosed := make(chan struct{})
			drainPeer := make(chan struct{})
			var acceptOnce sync.Once
			server := newProductionPortForwardServer(t, protocol, func(stream httpstream.Stream) {
				acceptOnce.Do(func() { close(dataAccepted) })
				// Intentionally do not read DATA. The client's protocol writer must
				// be released by closing the physical transport, not GOAWAY/Reset.
				<-drainPeer
				_, _ = io.Copy(io.Discard, stream)
			}, peerClosed)
			defer server.Close()

			pfs := productionPortForwardSession(t, server.URL, protocol)
			connection, err := pfs.OpenConnection(context.Background(), 1, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-dataAccepted:
			case <-time.After(time.Second):
				t.Fatal("production peer did not accept data stream")
			}
			abortable, ok := connection.tunnel.transport.(*rawAbortConnection)
			if !ok || abortable.raw == nil {
				t.Fatalf("production transport %T does not retain raw ownership", connection.tunnel.transport)
			}
			if tcp, ok := unwrapTCPConn(abortable.raw); ok {
				_ = tcp.SetWriteBuffer(1024)
			}

			writeResult := make(chan error, 1)
			var writes atomic.Int64
			go func() {
				payload := bytes.Repeat([]byte("x"), 64*1024)
				for {
					if _, writeErr := connection.Write(payload); writeErr != nil {
						writeResult <- writeErr
						return
					}
					writes.Add(1)
				}
			}()
			deadline := time.Now().Add(time.Second)
			for writes.Load() == 0 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			select {
			case err = <-writeResult:
				t.Fatalf("writer did not stall before teardown: %v", err)
			case <-time.After(50 * time.Millisecond):
			}

			closed := make(chan struct{})
			go func() {
				connection.Close()
				close(closed)
			}()
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("connection Close blocked behind protocol writer")
			}
			close(drainPeer)
			select {
			case <-writeResult:
			case <-time.After(time.Second):
				t.Fatal("raw abort did not release blocked DATA writer")
			}
			select {
			case <-peerClosed:
			case <-time.After(time.Second):
				t.Fatal("peer did not observe physical transport abort")
			}
		})
	}
}

// A killed connection is torn down by raw abort while its target is still
// sending and nothing reads the data stream. spdystream then blocks
// a frame worker on the unread stream, and Serve waits for that worker before it
// closes streams: without protocol cleanup after the abort both leak forever.
func TestRemoteTunnel_ProductionRawAbortReleasesUnreadStream(t *testing.T) {
	baseline := goleak.IgnoreCurrent()
	defer goleak.VerifyNone(t, baseline)

	for _, protocol := range []scoutv1.PortForwardProtocol{
		scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY,
		scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_WEBSOCKET,
	} {
		t.Run(protocol.String(), func(t *testing.T) {
			var written atomic.Int64
			server := newProductionPortForwardServer(t, protocol, func(stream httpstream.Stream) {
				chunk := bytes.Repeat([]byte("y"), 32*1024)
				for {
					if _, err := stream.Write(chunk); err != nil {
						return
					}
					written.Add(1)
				}
			}, nil)
			defer server.Close()

			pfs := productionPortForwardSession(t, server.URL, protocol)
			tunnel, err := pfs.openRemoteTunnel(context.Background(), 1, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(time.Second)
			for written.Load() < 2 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if written.Load() < 2 {
				t.Fatal("target did not start sending")
			}
			tunnel.Close()
		})
	}
}

func productionPortForwardSession(t *testing.T, serverURL string, protocol scoutv1.PortForwardProtocol) *PortForwardSession {
	t.Helper()
	tlsConfig := rest.TLSClientConfig{}
	if strings.HasPrefix(serverURL, "https://") {
		tlsConfig.Insecure = true
	}
	return &PortForwardSession{
		restConfig: &rest.Config{Host: serverURL, TLSClientConfig: tlsConfig}, namespace: "default", resolvedPodName: "pod", podPort: 80,
		protocol: protocol, logger: testLogger(t),
	}
}

type deadlineUnsupportedConn struct{ net.Conn }

func (deadlineUnsupportedConn) SetDeadline(time.Time) error     { return errors.New("not implemented") }
func (deadlineUnsupportedConn) SetReadDeadline(time.Time) error { return errors.New("not implemented") }
func (deadlineUnsupportedConn) SetWriteDeadline(time.Time) error {
	return errors.New("not implemented")
}

func TestPortForwardSession_AutoFallsBackWhenANPDeadlinesUnsupported(t *testing.T) {
	baseline := goleak.IgnoreCurrent()
	defer goleak.VerifyNone(t, baseline)

	peerClosed := make(chan struct{})
	server := newProductionTLSPortForwardServer(t, scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY, func(stream httpstream.Stream) {
		_, _ = io.Copy(io.Discard, stream)
	}, peerClosed)
	defer server.Close()
	pfs := productionPortForwardSession(t, server.URL, scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_AUTO)
	var dialCount atomic.Int32
	networkDialer := &net.Dialer{}
	pfs.restConfig.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := networkDialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		dialCount.Add(1)
		return deadlineUnsupportedConn{Conn: conn}, nil
	}
	tunnel, err := pfs.openRemoteTunnel(context.Background(), 1, 5*time.Second)
	if err != nil {
		t.Fatalf("AUTO did not fall back to SPDY: %v", err)
	}
	if dialCount.Load() < 2 {
		t.Fatalf("AUTO dial count = %d, want WebSocket attempt and SPDY fallback", dialCount.Load())
	}
	tunnel.Close()
	select {
	case <-peerClosed:
	case <-time.After(time.Second):
		t.Fatal("SPDY fallback transport did not close")
	}
}

func newProductionPortForwardServer(t *testing.T, protocol scoutv1.PortForwardProtocol, onData func(httpstream.Stream), peerClosed chan<- struct{}) *httptest.Server {
	t.Helper()
	return httptest.NewServer(productionPortForwardHandler(t, protocol, onData, peerClosed))
}

func newProductionTLSPortForwardServer(t *testing.T, protocol scoutv1.PortForwardProtocol, onData func(httpstream.Stream), peerClosed chan<- struct{}) *httptest.Server {
	t.Helper()
	return httptest.NewTLSServer(productionPortForwardHandler(t, protocol, onData, peerClosed))
}

func productionPortForwardHandler(t *testing.T, protocol scoutv1.PortForwardProtocol, onData func(httpstream.Stream), peerClosed chan<- struct{}) http.Handler {
	t.Helper()
	var closeOnce sync.Once
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		handler := func(stream httpstream.Stream, _ <-chan struct{}) error {
			if stream.Headers().Get(corev1.StreamType) == corev1.StreamTypeData {
				go onData(stream)
			}
			return nil
		}
		var connection httpstream.Connection
		if protocol == scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_WEBSOCKET {
			websocketProtocol := pfconstants.WebsocketsSPDYTunnelingPrefix + "v2.portforward.k8s.io"
			upgrader := gwebsocket.Upgrader{
				CheckOrigin:  func(*http.Request) bool { return true },
				Subprotocols: []string{websocketProtocol},
			}
			websocketConnection, err := upgrader.Upgrade(writer, request, nil)
			if err != nil {
				t.Errorf("upgrade WebSocket: %v", err)
				return
			}
			tunnel := portforward.NewTunnelingConnection("server", websocketConnection)
			connection, err = streamspdy.NewServerConnection(tunnel, handler)
			if err != nil {
				_ = websocketConnection.UnderlyingConn().Close()
				t.Errorf("create WebSocket SPDY server: %v", err)
				return
			}
		} else {
			if _, err := httpstream.Handshake(request, writer, []string{portforward.PortForwardProtocolV1Name}); err != nil {
				t.Errorf("SPDY handshake: %v", err)
				return
			}
			connection = streamspdy.NewResponseUpgrader().UpgradeResponse(writer, request, handler)
			if connection == nil {
				t.Error("SPDY response upgrade returned nil")
				return
			}
		}
		<-connection.CloseChan()
		if peerClosed != nil {
			closeOnce.Do(func() { close(peerClosed) })
		}
	})
}

func newTLSConnectProxy(t *testing.T, targetURL string) *httptest.Server {
	t.Helper()
	target, err := url.Parse(targetURL)
	if err != nil {
		t.Fatal(err)
	}
	return httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodConnect {
			http.Error(writer, "CONNECT required", http.StatusMethodNotAllowed)
			return
		}
		hijacker, ok := writer.(http.Hijacker)
		if !ok {
			t.Error("TLS proxy cannot hijack")
			return
		}
		client, buffered, err := hijacker.Hijack()
		if err != nil {
			t.Errorf("hijack TLS proxy: %v", err)
			return
		}
		defer client.Close()
		upstream, err := net.Dial("tcp", target.Host)
		if err != nil {
			t.Errorf("dial TLS target: %v", err)
			return
		}
		defer upstream.Close()
		if _, err = buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			t.Errorf("write CONNECT response: %v", err)
			return
		}
		if err = buffered.Flush(); err != nil {
			t.Errorf("flush CONNECT response: %v", err)
			return
		}
		upstreamDone := make(chan struct{})
		go func() {
			_, _ = io.Copy(client, upstream)
			close(upstreamDone)
		}()
		_, _ = io.Copy(upstream, buffered)
		_ = upstream.Close()
		<-upstreamDone
	}))
}

func unwrapTCPConn(conn net.Conn) (*net.TCPConn, bool) {
	for {
		switch typed := conn.(type) {
		case *net.TCPConn:
			return typed, true
		case interface{ NetConn() net.Conn }:
			conn = typed.NetConn()
		default:
			return nil, false
		}
	}
}
