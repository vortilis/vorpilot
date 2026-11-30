// portforward_connection_test.go verifies the setup of one Kubernetes
// port-forward connection (OpenConnection, portforward_connection.go): a
// stalled stream creation, upgrade or CONNECT is cancelled and bounded, and
// the transport is closed before setup returns. The multiplexer that uses the
// connections is tested with the remote port-forward owner.
package session

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"
	"k8s.io/client-go/rest"
	"k8s.io/streaming/pkg/httpstream"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

type testHTTPConnection struct {
	closed chan bool
	once   sync.Once
}

func newTestHTTPConnection() *testHTTPConnection { return &testHTTPConnection{closed: make(chan bool)} }
func (c *testHTTPConnection) CreateStream(http.Header) (httpstream.Stream, error) {
	return nil, io.ErrClosedPipe
}
func (c *testHTTPConnection) Close() error                       { c.once.Do(func() { close(c.closed) }); return nil }
func (c *testHTTPConnection) CloseChan() <-chan bool             { return c.closed }
func (c *testHTTPConnection) SetIdleTimeout(time.Duration)       {}
func (c *testHTTPConnection) RemoveStreams(...httpstream.Stream) {}

type fixedTestDialer struct{ connection httpstream.Connection }

func (d fixedTestDialer) Dial(...string) (httpstream.Connection, string, error) {
	return d.connection, "test.portforward.k8s.io", nil
}

type stalledCreateConnection struct {
	closed  chan bool
	entered chan struct{}
	once    sync.Once
}

func (c *stalledCreateConnection) CreateStream(http.Header) (httpstream.Stream, error) {
	c.once.Do(func() { close(c.entered) })
	<-c.closed
	return nil, io.ErrClosedPipe
}
func (c *stalledCreateConnection) Close() error {
	select {
	case <-c.closed:
	default:
		close(c.closed)
	}
	return nil
}
func (c *stalledCreateConnection) CloseChan() <-chan bool             { return c.closed }
func (c *stalledCreateConnection) SetIdleTimeout(time.Duration)       {}
func (c *stalledCreateConnection) RemoveStreams(...httpstream.Stream) {}

func TestPortForwardSession_OpenConnectionCancelsStalledCreateStream(t *testing.T) {
	transport := &stalledCreateConnection{closed: make(chan bool), entered: make(chan struct{})}
	pfs := &PortForwardSession{
		restConfig: &rest.Config{Host: "https://kubernetes.invalid"}, namespace: "default", resolvedPodName: "pod", podPort: 80,
		logger: testLogger(t),
		remoteDialerOpener: func(*rest.Config, *url.URL) (httpstream.Dialer, error) {
			return fixedTestDialer{connection: transport}, nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := pfs.OpenConnection(ctx, 1, time.Second)
		done <- err
	}()
	select {
	case <-transport.entered:
	case <-time.After(time.Second):
		t.Fatal("CreateStream was not entered")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("OpenConnection error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("stalled CreateStream was not aborted")
	}
	select {
	case <-transport.closed:
	default:
		t.Fatal("transport was not closed before setup returned")
	}
}

func TestPortForwardSession_OpenConnectionDeadlineIsBounded(t *testing.T) {
	transport := &stalledCreateConnection{closed: make(chan bool), entered: make(chan struct{})}
	pfs := &PortForwardSession{
		restConfig: &rest.Config{Host: "https://kubernetes.invalid"}, namespace: "default", resolvedPodName: "pod", podPort: 80,
		logger: testLogger(t),
		remoteDialerOpener: func(*rest.Config, *url.URL) (httpstream.Dialer, error) {
			return fixedTestDialer{connection: transport}, nil
		},
	}
	started := time.Now()
	_, err := pfs.OpenConnection(context.Background(), 1, 100*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("OpenConnection error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("stalled tunnel setup exceeded cancellation bound: %v", elapsed)
	}
	select {
	case <-transport.entered:
		select {
		case <-transport.closed:
		default:
			t.Fatal("stalled stream transport was not closed before setup returned")
		}
	default:
		// Under heavy race instrumentation, the deadline can expire before Dial.
	}
}

func TestPortForwardSession_OpenConnectionCancelsStalledProductionUpgrade(t *testing.T) {
	for _, test := range []struct {
		name     string
		protocol scoutv1.PortForwardProtocol
		method   string
	}{
		{name: "SPDY", protocol: scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY, method: http.MethodPost},
		{name: "WebSocket", protocol: scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_WEBSOCKET, method: http.MethodGet},
	} {
		t.Run(test.name, func(t *testing.T) {
			entered := make(chan struct{})
			canceled := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != test.method {
					t.Errorf("upgrade method = %s, want %s", r.Method, test.method)
				}
				if got := r.Header.Get("Authorization"); got != "Bearer upgrade-token" {
					t.Errorf("Authorization = %q", got)
				}
				if got := r.Header.Get("Impersonate-User"); got != "owner@example.test" {
					t.Errorf("Impersonate-User = %q", got)
				}
				close(entered)
				<-r.Context().Done()
				close(canceled)
			}))
			defer server.Close()

			pfs := &PortForwardSession{
				restConfig: &rest.Config{
					Host: server.URL, BearerToken: "upgrade-token",
					Impersonate: rest.ImpersonationConfig{UserName: "owner@example.test"},
				}, namespace: "default", resolvedPodName: "pod", podPort: 80,
				protocol: test.protocol, logger: testLogger(t),
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := pfs.OpenConnection(ctx, 1, 5*time.Second)
				done <- err
			}()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("production HTTP Upgrade did not reach server")
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("OpenConnection error = %v, want canceled", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("stalled HTTP Upgrade was not canceled")
			}
			select {
			case <-canceled:
			case <-time.After(2 * time.Second):
				t.Fatal("server did not observe upgrade request cancellation")
			}
		})
	}
}

func TestPortForwardSession_OpenConnectionCancelsStalledConnectProxy(t *testing.T) {
	baseline := goleak.IgnoreCurrent()
	defer goleak.VerifyNone(t, baseline)
	for _, test := range []struct {
		name   string
		secure bool
	}{
		{name: "HTTP"},
		{name: "HTTPS", secure: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			entered := make(chan struct{})
			canceled := make(chan struct{})
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodConnect {
					t.Errorf("proxy method = %s, want CONNECT", r.Method)
				}
				close(entered)
				<-r.Context().Done()
				close(canceled)
			})
			var proxyServer *httptest.Server
			if test.secure {
				proxyServer = httptest.NewTLSServer(handler)
			} else {
				proxyServer = httptest.NewServer(handler)
			}
			defer proxyServer.Close()
			proxyURL, err := url.Parse(proxyServer.URL)
			if err != nil {
				t.Fatal(err)
			}
			pfs := &PortForwardSession{
				restConfig: &rest.Config{
					Host:            "http://kubernetes.invalid",
					Proxy:           http.ProxyURL(proxyURL),
					TLSClientConfig: rest.TLSClientConfig{Insecure: test.secure},
				},
				namespace: "default", resolvedPodName: "pod", podPort: 80,
				protocol: scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY, logger: testLogger(t),
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := pfs.OpenConnection(ctx, 1, 5*time.Second)
				done <- err
			}()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("production SPDY dialer did not send CONNECT")
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("OpenConnection error = %v, want canceled", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("stalled CONNECT was not canceled")
			}
			select {
			case <-canceled:
			case <-time.After(2 * time.Second):
				t.Fatal("proxy did not observe CONNECT cancellation")
			}
		})
	}
}
