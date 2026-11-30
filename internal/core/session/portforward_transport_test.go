// portforward_transport_test.go verifies cancellation and connection ownership
// across the production SPDY and WebSocket upgrade setup paths.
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
	"net/http/httptest"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"
	"k8s.io/client-go/rest"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

type deadlineOnlyContext struct {
	context.Context
	deadline time.Time
}

func (c deadlineOnlyContext) Deadline() (time.Time, bool) { return c.deadline, true }

func TestNormalizeRemoteSetupError_DeadlinePublicationRace(t *testing.T) {
	timeoutErr := fmt.Errorf("upgrade read: %w", os.ErrDeadlineExceeded)
	if got := normalizeRemoteSetupError(deadlineOnlyContext{Context: context.Background(), deadline: time.Now().Add(-time.Second)}, timeoutErr); !errors.Is(got, context.DeadlineExceeded) {
		t.Fatalf("expired setup timeout normalized to %v", got)
	}
	if got := normalizeRemoteSetupError(deadlineOnlyContext{Context: context.Background(), deadline: time.Now().Add(time.Hour)}, timeoutErr); !errors.Is(got, os.ErrDeadlineExceeded) || errors.Is(got, context.DeadlineExceeded) {
		t.Fatalf("early socket timeout unexpectedly normalized to %v", got)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if got := normalizeRemoteSetupError(canceled, timeoutErr); !errors.Is(got, context.Canceled) {
		t.Fatalf("explicit cancellation normalized to %v", got)
	}
}

func TestPortForwardSession_WebSocketUpgradeRespondsToEarlyCancel(t *testing.T) {
	baseline := goleak.IgnoreCurrent()
	defer goleak.VerifyNone(t, baseline)

	entered := make(chan struct{})
	closed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		close(entered)
		<-request.Context().Done()
		close(closed)
	}))
	defer server.Close()
	customDialed := make(chan struct{})
	var customDialOnce sync.Once
	networkDialer := &net.Dialer{}

	pfs := &PortForwardSession{
		restConfig: &rest.Config{
			Host: server.URL,
			Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
				customDialOnce.Do(func() { close(customDialed) })
				return networkDialer.DialContext(ctx, network, address)
			},
		},
		namespace: "default", resolvedPodName: "pod", podPort: 80,
		protocol: scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_WEBSOCKET,
		logger:   testLogger(t),
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := pfs.openRemoteTunnel(ctx, 1, 30*time.Second)
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("WebSocket GET upgrade did not reach server")
	}
	select {
	case <-customDialed:
	default:
		t.Fatal("WebSocket setup bypassed rest.Config.Dial")
	}
	started := time.Now()
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("openRemoteTunnel error = %v, want context canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("early cancellation did not abort WebSocket GET upgrade")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("early WebSocket cancellation took %v", elapsed)
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("server did not observe WebSocket connection closure")
	}
}

func TestPortForwardSession_WebSocketConnectRespondsToEarlyCancel(t *testing.T) {
	baseline := goleak.IgnoreCurrent()
	defer goleak.VerifyNone(t, baseline)

	for _, secure := range []bool{false, true} {
		name := "HTTP"
		if secure {
			name = "HTTPS"
		}
		t.Run(name, func(t *testing.T) {
			entered := make(chan struct{})
			closed := make(chan struct{})
			handler := http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
				if request.Method != http.MethodConnect {
					t.Errorf("proxy method = %s, want CONNECT", request.Method)
				}
				wantAuthorization := "Basic " + base64.StdEncoding.EncodeToString([]byte("proxy-owner:proxy-secret"))
				if got := request.Header.Get("Proxy-Authorization"); got != wantAuthorization {
					t.Errorf("Proxy-Authorization = %q, want %q", got, wantAuthorization)
				}
				close(entered)
				<-request.Context().Done()
				close(closed)
			})
			var server *httptest.Server
			if secure {
				server = httptest.NewTLSServer(handler)
			} else {
				server = httptest.NewServer(handler)
			}
			defer server.Close()
			proxyURL, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			proxyURL.User = url.UserPassword("proxy-owner", "proxy-secret")
			pfs := &PortForwardSession{
				restConfig: &rest.Config{
					Host:            "http://kubernetes.invalid",
					Proxy:           http.ProxyURL(proxyURL),
					TLSClientConfig: rest.TLSClientConfig{Insecure: secure},
				},
				namespace: "default", resolvedPodName: "pod", podPort: 80,
				protocol: scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_WEBSOCKET,
				logger:   testLogger(t),
			}
			ctx, cancel := context.WithCancel(context.Background())
			result := make(chan error, 1)
			go func() {
				_, openErr := pfs.openRemoteTunnel(ctx, 1, 30*time.Second)
				result <- openErr
			}()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("WebSocket CONNECT did not reach proxy")
			}
			cancel()
			select {
			case openErr := <-result:
				if !errors.Is(openErr, context.Canceled) {
					t.Fatalf("openRemoteTunnel error = %v, want context canceled", openErr)
				}
			case <-time.After(time.Second):
				t.Fatal("early cancellation did not abort WebSocket CONNECT")
			}
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("proxy did not observe WebSocket CONNECT closure")
			}
		})
	}
}

func TestUpgradeConnectionOwnershipReleaseSynchronizesWatcher(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	startWatcher := make(chan struct{})
	ownership := ownUpgradeConnectionAfter(ctx, client, startWatcher)
	released := make(chan struct{})
	go func() {
		ownership.Release()
		close(released)
	}()
	<-ownership.done
	cancel()
	close(startWatcher)
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("release did not synchronize with delayed watcher")
	}

	if err := client.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := server.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	payload := []byte("still-owned-by-upgrader")
	written := make(chan error, 1)
	go func() {
		_, err := client.Write(payload)
		written <- err
	}()
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(server, got); err != nil {
		t.Fatalf("handed-off connection was closed by watcher: %v", err)
	}
	if err := <-written; err != nil {
		t.Fatalf("write after ownership release: %v", err)
	}
}

func TestContextSPDYTransport_ProxyTargetTLSFailureClosesOwningConnection(t *testing.T) {
	baseline := goleak.IgnoreCurrent()
	defer goleak.VerifyNone(t, baseline)

	for _, proxyKind := range []string{"http", "https", "socks5"} {
		t.Run(proxyKind, func(t *testing.T) {
			proxyURL, negotiated, closed, cleanup := startNegotiatedProxy(t, proxyKind, true)
			defer cleanup()
			transport := newProxyTestTransport(proxyURL)
			request, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://kubernetes.invalid/api", nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, _, err = transport.dial(request); err == nil {
				t.Fatal("target TLS failure unexpectedly succeeded")
			}
			select {
			case <-negotiated:
			case <-time.After(time.Second):
				t.Fatal("proxy negotiation did not complete")
			}
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("owning proxy connection was not closed after target TLS failure")
			}
		})
	}
}

func TestContextSPDYTransport_ProxyTargetTLSRespondsToCancel(t *testing.T) {
	baseline := goleak.IgnoreCurrent()
	defer goleak.VerifyNone(t, baseline)

	for _, proxyKind := range []string{"http", "https", "socks5"} {
		t.Run(proxyKind, func(t *testing.T) {
			proxyURL, negotiated, closed, cleanup := startNegotiatedProxy(t, proxyKind, false)
			defer cleanup()
			transport := newProxyTestTransport(proxyURL)
			ctx, cancel := context.WithCancel(context.Background())
			request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://kubernetes.invalid/api", nil)
			if err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() {
				_, _, _, dialErr := transport.dial(request)
				result <- dialErr
			}()
			select {
			case <-negotiated:
			case <-time.After(time.Second):
				t.Fatal("proxy negotiation did not complete")
			}
			cancel()
			select {
			case dialErr := <-result:
				if dialErr == nil {
					t.Fatal("target TLS setup unexpectedly succeeded")
				}
			case <-time.After(time.Second):
				t.Fatal("cancellation did not abort target TLS setup")
			}
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("proxy did not observe cancellation closing the owning connection")
			}
		})
	}
}

func newProxyTestTransport(proxyURL *url.URL) *contextSPDYTransport {
	dialer := &net.Dialer{}
	return &contextSPDYTransport{
		tlsConfig:   &tls.Config{InsecureSkipVerify: true}, // test proxy and intentionally invalid target
		proxy:       http.ProxyURL(proxyURL),
		dialContext: dialer.DialContext,
	}
}

func startNegotiatedProxy(t *testing.T, kind string, failTLS bool) (*url.URL, <-chan struct{}, <-chan struct{}, func()) {
	t.Helper()
	negotiated := make(chan struct{})
	closed := make(chan struct{})
	var signalNegotiated sync.Once
	var signalClosed sync.Once
	handleTunnel := func(conn net.Conn) {
		signalNegotiated.Do(func() { close(negotiated) })
		buffer := make([]byte, 4096)
		if _, err := conn.Read(buffer); err == nil && failTLS {
			_, _ = conn.Write([]byte("not a TLS record"))
		}
		for {
			if _, err := conn.Read(buffer); err != nil {
				signalClosed.Do(func() { close(closed) })
				return
			}
		}
	}

	if kind == "http" || kind == "https" {
		handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.Method != http.MethodConnect {
				t.Errorf("proxy method = %s, want CONNECT", request.Method)
				return
			}
			hijacker, ok := writer.(http.Hijacker)
			if !ok {
				t.Error("proxy response writer cannot hijack")
				return
			}
			conn, buffered, err := hijacker.Hijack()
			if err != nil {
				t.Errorf("hijack CONNECT: %v", err)
				return
			}
			defer conn.Close()
			if _, err = buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
				t.Errorf("write CONNECT response: %v", err)
				return
			}
			if err = buffered.Flush(); err != nil {
				t.Errorf("flush CONNECT response: %v", err)
				return
			}
			handleTunnel(conn)
		})
		var server *httptest.Server
		if kind == "https" {
			server = httptest.NewTLSServer(handler)
		} else {
			server = httptest.NewServer(handler)
		}
		proxyURL, err := url.Parse(server.URL)
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		return proxyURL, negotiated, closed, server.Close
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		header := make([]byte, 2)
		if _, err = io.ReadFull(reader, header); err != nil {
			return
		}
		methods := make([]byte, int(header[1]))
		if _, err = io.ReadFull(reader, methods); err != nil {
			return
		}
		if _, err = conn.Write([]byte{5, 0}); err != nil {
			return
		}
		requestHeader := make([]byte, 4)
		if _, err = io.ReadFull(reader, requestHeader); err != nil {
			return
		}
		addressBytes := 0
		switch requestHeader[3] {
		case 1:
			addressBytes = net.IPv4len
		case 4:
			addressBytes = net.IPv6len
		case 3:
			length, readErr := reader.ReadByte()
			if readErr != nil {
				return
			}
			addressBytes = int(length)
		default:
			return
		}
		if _, err = io.CopyN(io.Discard, reader, int64(addressBytes+2)); err != nil {
			return
		}
		if _, err = conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80}); err != nil {
			return
		}
		handleTunnel(conn)
	}()
	proxyURL := &url.URL{Scheme: "socks5", Host: listener.Addr().String()}
	cleanup := func() {
		_ = listener.Close()
		select {
		case <-serverDone:
		case <-time.After(time.Second):
			t.Error("SOCKS5 proxy did not stop")
		}
	}
	return proxyURL, negotiated, closed, cleanup
}
