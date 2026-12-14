// portforward_transport.go implements context-aware Kubernetes port-forward
// dialing, HTTP Upgrade, and physical connection ownership.
package session

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	gwebsocket "github.com/gorilla/websocket"
	"golang.org/x/net/proxy"
	utilnet "k8s.io/apimachinery/pkg/util/net"
	pfconstants "k8s.io/apimachinery/pkg/util/portforward"
	netutil "k8s.io/apimachinery/third_party/forked/golang/netutil"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	clientspdy "k8s.io/client-go/transport/spdy"
	clientwebsocket "k8s.io/client-go/transport/websocket"
	"k8s.io/streaming/pkg/httpstream"
	streamspdy "k8s.io/streaming/pkg/httpstream/spdy"
	"k8s.io/streaming/pkg/httpstream/wsstream"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// podPortForwardURL is the pod's portforward endpoint on the cluster's API
// server. The server address may carry a path prefix — Rancher serves each
// downstream cluster under /k8s/clusters/<id> — and client-go's REST client
// keeps it in front of every request (rest.DefaultServerUrlFor). Replacing
// the path instead sent port-forward to Rancher's own cluster: "pod not found".
func podPortForwardURL(restConfig *rest.Config, namespace, pod string) (*url.URL, error) {
	serverURL, _, err := rest.DefaultServerUrlFor(restConfig)
	if err != nil {
		return nil, err
	}
	serverURL.Path = strings.TrimSuffix(serverURL.Path, "/") +
		fmt.Sprintf("/api/v1/namespaces/%s/pods/%s/portforward", namespace, pod)
	return serverURL, nil
}

// ===================================================================
// Protocol Negotiation Helpers (KEP-4006)
// ===================================================================

// createAutoDialerWithConfig creates the embedded path's dialer: WebSocket v2 first, SPDY
// v1 when the server refuses the WebSocket upgrade — the rule kubectl and the
// exec fallback (kubernetes.ShouldFallbackToSPDY) apply. Clusters up to 1.30
// serve port-forward over SPDY only and answer the upgrade with 400; before
// this fix the fallback ran only when the WebSocket dialer could not be
// built, so Desktop port-forward never worked on them. The embedded path dials
// once per local connection: after the first refusal the session remembers it
// (websocketRefused) and dials SPDY directly. The remote path has its own
// context-bound dialers (createContextAutoDialer).
//
// restConfig is the session's current eager non-baked config
// (currentRestConfig: TLS intact + Scout injector+401-RT); both
// NewSPDYOverWebsocketDialerForStreaming and DialAwareSPDYRoundTripperFor run
// TransportConfig()→TLSConfigFor and pick up the injector via
// HTTPWrappersForConfig WITHOUT rebuilding from cleared TLS.
// No TLS re-derivation here.
//
// The dialers are client-go's ...ForStreaming variants: they speak the
// k8s.io/streaming types, the plain ones the deprecated
// apimachinery httpstream types.
func (pfs *PortForwardSession) createAutoDialerWithConfig(serverURL *url.URL, restConfig *rest.Config) (httpstream.Dialer, error) {
	if pfs.websocketRefused.Load() {
		return pfs.createSPDYDialerWithConfig(serverURL, restConfig)
	}
	// Try WebSocket dialer first (KEP-4006)
	websocketDialer, err := portforward.NewSPDYOverWebsocketDialerForStreaming(serverURL, restConfig)
	if err != nil {
		// WebSocket dialer creation failed → fallback to SPDY
		pfs.logger.TypedWarnf(logpkg.LogTypeSession,
			"WebSocket dialer failed (%v), falling back to SPDY", err)
		return pfs.createSPDYDialerWithConfig(serverURL, restConfig)
	}
	spdyDialer, err := pfs.createSPDYDialerWithConfig(serverURL, restConfig)
	if err != nil {
		return nil, err
	}
	return portforward.NewFallbackDialerForStreaming(websocketDialer, spdyDialer, func(dialErr error) bool {
		if !kubernetes.ShouldFallbackToSPDY(dialErr) {
			return false
		}
		if pfs.websocketRefused.CompareAndSwap(false, true) {
			pfs.logger.TypedInfof(logpkg.LogTypeSession,
				"Cluster refused port-forward over WebSocket (%v); using SPDY for this session", dialErr)
		}
		return true
	}), nil
}

// contextSPDYDialer binds the Kubernetes HTTP Upgrade request to the logical
// connection setup lifetime. client-go's public dialer currently constructs a
// contextless request, which can otherwise outlive the caller on a stalled
// apiserver or proxy.
type contextSPDYDialer struct {
	ctx context.Context
	// upgrader: a contextSPDYTransport in client-go's spdy.Upgrader form;
	// NegotiateStreaming unwraps its connection again.
	upgrader clientspdy.Upgrader
	client   *http.Client
	url      *url.URL
}

type contextSPDYTransport struct {
	tlsConfig   *tls.Config
	proxy       func(*http.Request) (*url.URL, error)
	dialContext func(context.Context, string, string) (net.Conn, error)
	mu          sync.Mutex
	conn        net.Conn
	physical    net.Conn
	ownership   *upgradeConnectionOwnership
}

func (t *contextSPDYTransport) TLSClientConfig() *tls.Config { return t.tlsConfig }

// rawAbortConnection keeps the physical transport independently abortable.
// httpstream.Connection.Close performs protocol writes before closing the
// socket, so terminal paths must not depend on it when that writer is stalled.
type rawAbortConnection struct {
	httpstream.Connection
	raw       net.Conn
	abortOnce sync.Once
}

func (c *rawAbortConnection) AbortTransport() {
	if c == nil {
		return
	}
	c.abortOnce.Do(func() {
		if c.raw != nil {
			_ = c.raw.Close()
		}
	})
}

func (c *rawAbortConnection) Close() error {
	c.AbortTransport()
	return nil
}

func (t *contextSPDYTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Add(httpstream.HeaderConnection, httpstream.HeaderUpgrade)
	req.Header.Add(httpstream.HeaderUpgrade, streamspdy.HeaderSpdy31)
	conn, physical, ownership, err := t.dial(req)
	if err != nil {
		return nil, err
	}
	fail := func() {
		ownership.Release()
		_ = physical.Close()
	}
	if err := req.Write(conn); err != nil {
		fail()
		return nil, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		fail()
		return nil, err
	}
	t.mu.Lock()
	t.conn = conn
	t.physical = physical
	t.ownership = ownership
	t.mu.Unlock()
	return resp, nil
}

func (t *contextSPDYTransport) dial(req *http.Request) (net.Conn, net.Conn, *upgradeConnectionOwnership, error) {
	proxyURL, err := t.proxy(req)
	if err != nil {
		return nil, nil, nil, err
	}
	if proxyURL == nil {
		conn, physical, err := t.dialEndpoint(req.Context(), req.URL)
		if err != nil {
			return nil, nil, nil, err
		}
		return conn, physical, ownUpgradeConnection(req.Context(), physical), nil
	}
	switch proxyURL.Scheme {
	case "http", "https", "":
		return t.dialHTTPProxy(req.Context(), req.URL, proxyURL)
	case "socks5":
		return t.dialSOCKS5Proxy(req.Context(), req.URL, proxyURL)
	default:
		return nil, nil, nil, fmt.Errorf("proxy URL scheme not supported: %s", proxyURL.Scheme)
	}
}

func (t *contextSPDYTransport) dialHTTPProxy(ctx context.Context, targetURL, proxyURL *url.URL) (net.Conn, net.Conn, *upgradeConnectionOwnership, error) {
	proxyConn, physical, err := t.dialEndpoint(ctx, proxyURL)
	if err != nil {
		return nil, nil, nil, err
	}
	conn := proxyConn
	ownership := ownUpgradeConnection(ctx, physical)
	fail := func(err error) (net.Conn, net.Conn, *upgradeConnectionOwnership, error) {
		ownership.Release()
		_ = physical.Close()
		return nil, nil, nil, err
	}
	targetHost := netutil.CanonicalAddr(targetURL)
	connect := (&http.Request{Method: http.MethodConnect, URL: &url.URL{}, Host: targetHost, Header: make(http.Header)}).WithContext(ctx)
	if proxyURL.User != nil {
		password, _ := proxyURL.User.Password()
		token := base64.StdEncoding.EncodeToString([]byte(proxyURL.User.Username() + ":" + password))
		connect.Header.Set("Proxy-Authorization", "Basic "+token)
	}
	if err := connect.Write(conn); err != nil {
		return fail(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), connect)
	if err != nil {
		return fail(err)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return fail(fmt.Errorf("CONNECT request to %s returned response: %s", proxyURL.Redacted(), response.Status))
	}
	if targetURL.Scheme == "https" {
		tlsConn, tlsErr := t.tlsClient(ctx, conn, targetHost)
		err = tlsErr
		if err != nil {
			return fail(err)
		}
		conn = tlsConn
	}
	return conn, physical, ownership, nil
}

func (t *contextSPDYTransport) dialSOCKS5Proxy(ctx context.Context, targetURL, proxyURL *url.URL) (net.Conn, net.Conn, *upgradeConnectionOwnership, error) {
	var auth *proxy.Auth
	if proxyURL.User != nil {
		password, _ := proxyURL.User.Password()
		auth = &proxy.Auth{User: proxyURL.User.Username(), Password: password}
	}
	var physical net.Conn
	forward := contextDialerFunc(func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := t.dialContext(ctx, network, address)
		if err == nil {
			physical = physicalConnection(conn)
		}
		return conn, err
	})
	dialer, err := proxy.SOCKS5("tcp", netutil.CanonicalAddr(proxyURL), auth, forward)
	if err != nil {
		return nil, nil, nil, err
	}
	contextDialer, ok := dialer.(proxy.ContextDialer)
	if !ok {
		return nil, nil, nil, fmt.Errorf("SOCKS5 dialer does not support context")
	}
	conn, err := contextDialer.DialContext(ctx, "tcp", netutil.CanonicalAddr(targetURL))
	if err != nil {
		return nil, nil, nil, err
	}
	if physical == nil {
		physical = physicalConnection(conn)
	}
	ownership := ownUpgradeConnection(ctx, physical)
	if targetURL.Scheme == "https" {
		tlsConn, tlsErr := t.tlsClient(ctx, conn, netutil.CanonicalAddr(targetURL))
		err = tlsErr
		if err != nil {
			ownership.Release()
			_ = physical.Close()
			return nil, nil, nil, err
		}
		conn = tlsConn
	}
	return conn, physical, ownership, nil
}

func (t *contextSPDYTransport) dialEndpoint(ctx context.Context, endpoint *url.URL) (net.Conn, net.Conn, error) {
	address := netutil.CanonicalAddr(endpoint)
	conn, err := t.dialContext(ctx, "tcp", address)
	if err != nil {
		return nil, nil, err
	}
	physical := physicalConnection(conn)
	if endpoint.Scheme != "https" {
		return conn, physical, nil
	}
	tlsConn, err := t.tlsClient(ctx, conn, address)
	if err != nil {
		_ = physical.Close()
		return nil, nil, err
	}
	return tlsConn, physical, nil
}

func (t *contextSPDYTransport) tlsClient(ctx context.Context, conn net.Conn, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	config := t.tlsConfig
	if config == nil {
		config = &tls.Config{ServerName: host}
	} else if config.ServerName == "" {
		config = config.Clone()
		config.ServerName = host
	}
	tlsConn := tls.Client(conn, config)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	return tlsConn, nil
}

func physicalConnection(conn net.Conn) net.Conn {
	for conn != nil {
		unwrapper, ok := conn.(interface{ NetConn() net.Conn })
		if !ok {
			return conn
		}
		underlying := unwrapper.NetConn()
		if underlying == nil || underlying == conn {
			return conn
		}
		conn = underlying
	}
	return nil
}

type upgradeConnectionOwnership struct {
	done        chan struct{}
	watcherDone chan struct{}
	once        sync.Once
}

func ownUpgradeConnection(ctx context.Context, conn net.Conn) *upgradeConnectionOwnership {
	return ownUpgradeConnectionAfter(ctx, conn, nil)
}

func ownUpgradeConnectionAfter(ctx context.Context, conn net.Conn, start <-chan struct{}) *upgradeConnectionOwnership {
	ownership := &upgradeConnectionOwnership{done: make(chan struct{}), watcherDone: make(chan struct{})}
	go func() {
		defer close(ownership.watcherDone)
		if start != nil {
			<-start
		}
		select {
		case <-ctx.Done():
			select {
			case <-ownership.done:
				return
			default:
				_ = conn.Close()
			}
		case <-ownership.done:
		}
	}()
	return ownership
}

func (o *upgradeConnectionOwnership) Release() {
	if o == nil {
		return
	}
	o.once.Do(func() { close(o.done) })
	<-o.watcherDone
}

type contextDialerFunc func(context.Context, string, string) (net.Conn, error)

func (f contextDialerFunc) Dial(network, address string) (net.Conn, error) {
	return f(context.Background(), network, address)
}

func (f contextDialerFunc) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return f(ctx, network, address)
}

func (t *contextSPDYTransport) NewConnection(resp *http.Response) (httpstream.Connection, error) {
	t.mu.Lock()
	conn := t.conn
	physical := t.physical
	ownership := t.ownership
	t.conn = nil
	t.physical = nil
	t.ownership = nil
	t.mu.Unlock()
	if conn == nil || physical == nil {
		if physical != nil {
			_ = physical.Close()
		}
		ownership.Release()
		return nil, fmt.Errorf("SPDY upgrade connection is unavailable")
	}
	defer ownership.Release()
	connectionHeader := strings.ToLower(resp.Header.Get(httpstream.HeaderConnection))
	upgradeHeader := strings.ToLower(resp.Header.Get(httpstream.HeaderUpgrade))
	if resp.StatusCode != http.StatusSwitchingProtocols ||
		!strings.Contains(connectionHeader, strings.ToLower(httpstream.HeaderUpgrade)) ||
		!strings.Contains(upgradeHeader, strings.ToLower(streamspdy.HeaderSpdy31)) {
		defer func() { _ = physical.Close() }()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		return nil, fmt.Errorf("unable to upgrade SPDY connection (status %s): %s", resp.Status, strings.TrimSpace(string(body)))
	}
	connection, err := streamspdy.NewClientConnectionWithPings(conn, 5*time.Second)
	if err != nil {
		_ = physical.Close()
		return nil, err
	}
	return &rawAbortConnection{Connection: connection, raw: physical}, nil
}

func (d *contextSPDYDialer) Dial(protocols ...string) (httpstream.Connection, string, error) {
	req, err := http.NewRequestWithContext(d.ctx, http.MethodPost, d.url.String(), nil)
	if err != nil {
		return nil, "", fmt.Errorf("create SPDY upgrade request: %w", err)
	}
	return clientspdy.NegotiateStreaming(d.upgrader, d.client, req, protocols...)
}

// contextWebSocketDialer is the context-aware equivalent of client-go's
// SPDY-over-WebSocket dialer. It preserves client-go's transport wrappers and
// tunneling protocol while making cancellation reach the actual GET upgrade.
type contextWebSocketDialer struct {
	ctx       context.Context
	transport http.RoundTripper
	holder    *contextWebSocketTransport
	url       *url.URL
}

func (d *contextWebSocketDialer) Dial(protocols ...string) (httpstream.Connection, string, error) {
	req, err := http.NewRequestWithContext(d.ctx, http.MethodGet, d.url.String(), nil)
	if err != nil {
		return nil, "", fmt.Errorf("create WebSocket upgrade request: %w", err)
	}
	tunnelingProtocols := make([]string, 0, len(protocols))
	for _, protocol := range protocols {
		tunnelingProtocols = append(tunnelingProtocols, pfconstants.WebsocketsSPDYTunnelingPrefix+protocol)
	}
	conn, err := clientwebsocket.Negotiate(d.transport, d.holder, req, tunnelingProtocols...)
	if err != nil {
		d.holder.abortPendingUpgrade()
		return nil, "", err
	}
	if conn == nil {
		d.holder.abortPendingUpgrade()
		return nil, "", fmt.Errorf("negotiated websocket connection is nil")
	}
	protocol := strings.TrimPrefix(conn.Subprotocol(), pfconstants.WebsocketsSPDYTunnelingPrefix)
	raw := d.holder.takeUpgradedConnection(conn)
	if raw == nil {
		if physical := physicalConnection(conn.UnderlyingConn()); physical != nil {
			_ = physical.Close()
		}
		return nil, "", fmt.Errorf("websocket raw transport is unavailable")
	}
	tunnel := portforward.NewTunnelingConnection("client", conn)
	stream, err := streamspdy.NewClientConnectionWithPings(tunnel, portforward.PingPeriod)
	if err != nil {
		_ = raw.Close()
		return nil, "", err
	}
	return &rawAbortConnection{Connection: stream, raw: raw}, protocol, nil
}

type contextWebSocketTransport struct {
	tlsConfig   *tls.Config
	proxy       func(*http.Request) (*url.URL, error)
	dialContext func(context.Context, string, string) (net.Conn, error)
	mu          sync.Mutex
	conn        *gwebsocket.Conn
	physical    net.Conn
	ownership   *upgradeConnectionOwnership
}

func (t *contextWebSocketTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Body != nil {
		defer func() { _ = request.Body.Close() }()
	}
	request = request.Clone(request.Context())
	protocols := append([]string(nil), request.Header[wsstream.WebSocketProtocolHeader]...)
	request.Header.Del(wsstream.WebSocketProtocolHeader)
	wsURL, err := websocketURL(request.URL)
	if err != nil {
		return nil, err
	}
	var ownership *upgradeConnectionOwnership
	var rawConn net.Conn
	dialer := gwebsocket.Dialer{
		Proxy:           t.proxy,
		TLSClientConfig: t.tlsConfig,
		Subprotocols:    protocols,
		ReadBufferSize:  t.DataBufferSize() + 1024,
		WriteBufferSize: t.DataBufferSize() + 1024,
		NetDialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, err := t.dialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			rawConn = physicalConnection(conn)
			ownership = ownUpgradeConnection(ctx, rawConn)
			return conn, nil
		},
	}
	conn, response, err := dialer.DialContext(request.Context(), wsURL.String(), request.Header)
	if err != nil {
		if rawConn != nil {
			_ = rawConn.Close()
		}
		if ownership != nil {
			ownership.Release()
		}
		return normalizeWebSocketUpgradeError(response, err)
	}
	if conn == nil {
		if ownership != nil {
			ownership.Release()
		}
		if rawConn != nil {
			_ = rawConn.Close()
		}
		return nil, fmt.Errorf("negotiated websocket connection is nil")
	}
	if err := validateWebSocketProtocol(conn, protocols); err != nil {
		if rawConn != nil {
			_ = rawConn.Close()
		}
		if ownership != nil {
			ownership.Release()
		}
		return nil, err
	}
	t.mu.Lock()
	t.conn = conn
	t.physical = rawConn
	t.ownership = ownership
	t.mu.Unlock()
	return response, nil
}

func websocketURL(value *url.URL) (*url.URL, error) {
	result := *value
	switch result.Scheme {
	case "http":
		result.Scheme = "ws"
	case "https":
		result.Scheme = "wss"
	default:
		return nil, fmt.Errorf("unknown websocket URL scheme: %s", result.Scheme)
	}
	return &result, nil
}

func normalizeWebSocketUpgradeError(response *http.Response, err error) (*http.Response, error) {
	if !errors.Is(err, gwebsocket.ErrBadHandshake) {
		return response, err
	}
	if response != nil && response.Body != nil {
		_ = response.Body.Close()
	}
	return nil, &httpstream.UpgradeFailureError{Cause: err}
}

func validateWebSocketProtocol(conn *gwebsocket.Conn, protocols []string) error {
	for _, protocol := range protocols {
		if conn.Subprotocol() == protocol {
			return nil
		}
	}
	return &httpstream.UpgradeFailureError{Cause: fmt.Errorf("invalid protocol, expected one of %q, got %q", protocols, conn.Subprotocol())}
}

func (t *contextWebSocketTransport) takeUpgradedConnection(conn *gwebsocket.Conn) net.Conn {
	t.mu.Lock()
	if t.conn != conn {
		t.mu.Unlock()
		return nil
	}
	ownership := t.ownership
	t.ownership = nil
	raw := t.physical
	t.physical = nil
	t.mu.Unlock()
	ownership.Release()
	return raw
}

func (t *contextWebSocketTransport) abortPendingUpgrade() {
	t.mu.Lock()
	conn := t.conn
	t.conn = nil
	physical := t.physical
	ownership := t.ownership
	t.physical = nil
	t.ownership = nil
	t.mu.Unlock()
	if physical != nil {
		_ = physical.Close()
	} else if conn != nil {
		if underlying := physicalConnection(conn.UnderlyingConn()); underlying != nil {
			_ = underlying.Close()
		}
	}
	ownership.Release()
}

func (t *contextWebSocketTransport) Connection() *gwebsocket.Conn {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.conn
}

func (*contextWebSocketTransport) DataBufferSize() int { return 32 * 1024 }

func (t *contextWebSocketTransport) TLSClientConfig() *tls.Config { return t.tlsConfig }

func createContextWebSocketDialer(ctx context.Context, serverURL *url.URL, restConfig *rest.Config) (httpstream.Dialer, error) {
	tlsConfig, err := rest.TLSConfigFor(restConfig)
	if err != nil {
		return nil, err
	}
	proxier := utilnet.NewProxierWithNoProxyCIDR(http.ProxyFromEnvironment)
	if restConfig.Proxy != nil {
		proxier = restConfig.Proxy
	}
	dialContext := restConfig.Dial
	if dialContext == nil {
		dialer := &net.Dialer{}
		dialContext = dialer.DialContext
	}
	holder := &contextWebSocketTransport{tlsConfig: tlsConfig, proxy: proxier, dialContext: dialContext}
	transport, err := rest.HTTPWrappersForConfig(restConfig, holder)
	if err != nil {
		return nil, err
	}
	return &contextWebSocketDialer{ctx: ctx, transport: transport, holder: holder, url: serverURL}, nil
}

// createContextAutoDialer is the remote path's AUTO dialer: WebSocket first,
// SPDY after a failed WebSocket dial. As on the embedded path, a refused
// upgrade — a server that serves port-forward over SPDY only, or a user whose
// role grants create but not get on pods/portforward, the verb the WebSocket
// upgrade is authorized with — is logged once with its reason and remembered:
// the session's next connections dial SPDY directly instead of paying a
// refused WebSocket round each.
func (pfs *PortForwardSession) createContextAutoDialer(ctx context.Context, serverURL *url.URL, restConfig *rest.Config) (httpstream.Dialer, error) {
	if pfs.websocketRefused.Load() {
		return createContextSPDYDialer(ctx, serverURL, restConfig)
	}
	websocketDialer, err := createContextWebSocketDialer(ctx, serverURL, restConfig)
	if err == nil {
		spdyDialer, spdyErr := createContextSPDYDialer(ctx, serverURL, restConfig)
		if spdyErr != nil {
			return nil, spdyErr
		}
		// AUTO must fall back after a failed WebSocket Dial, not just after
		// dialer construction: a connection that cannot set the deadlines the
		// WebSocket client requests (a proxy, an older server) may still
		// carry SPDY. Only a refused upgrade is remembered.
		return portforward.NewFallbackDialerForStreaming(websocketDialer, spdyDialer, func(dialErr error) bool {
			if ctx.Err() != nil || errors.Is(dialErr, context.Canceled) || errors.Is(dialErr, context.DeadlineExceeded) {
				return false
			}
			if kubernetes.ShouldFallbackToSPDY(dialErr) && pfs.websocketRefused.CompareAndSwap(false, true) {
				pfs.logger.TypedInfof(logpkg.LogTypeSession,
					"Cluster refused port-forward over WebSocket (%v); using SPDY for this session", dialErr)
			}
			return true
		}), nil
	}
	pfs.logger.TypedWarnf(logpkg.LogTypeSession,
		"WebSocket dialer failed (%v), falling back to SPDY", err)
	return createContextSPDYDialer(ctx, serverURL, restConfig)
}

func createContextSPDYDialer(ctx context.Context, serverURL *url.URL, restConfig *rest.Config) (httpstream.Dialer, error) {
	tlsConfig, err := rest.TLSConfigFor(restConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create SPDY transport: %w", err)
	}
	proxy := http.ProxyFromEnvironment
	if restConfig.Proxy != nil {
		proxy = restConfig.Proxy
	}
	dialContext := restConfig.Dial
	if dialContext == nil {
		dialer := &net.Dialer{}
		dialContext = dialer.DialContext
	}
	upgrade := &contextSPDYTransport{tlsConfig: tlsConfig, proxy: proxy, dialContext: dialContext}
	transport, err := rest.HTTPWrappersForConfig(restConfig, upgrade)
	if err != nil {
		return nil, fmt.Errorf("wrap SPDY transport: %w", err)
	}
	return &contextSPDYDialer{
		ctx: ctx, upgrader: clientspdy.NewUpgraderForStreaming(upgrade),
		client: &http.Client{Transport: transport}, url: serverURL,
	}, nil
}

// createSPDYDialerWithConfig creates the embedded path's legacy SPDY v1 dialer.
func (pfs *PortForwardSession) createSPDYDialerWithConfig(serverURL *url.URL, restConfig *rest.Config) (httpstream.Dialer, error) {
	transport, upgrader, err := kubernetes.DialAwareSPDYRoundTripperFor(restConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create SPDY transport: %w", err)
	}

	return clientspdy.NewDialerForStreaming(clientspdy.NewUpgraderForStreaming(upgrader),
		&http.Client{Transport: transport}, http.MethodPost, serverURL), nil
}
