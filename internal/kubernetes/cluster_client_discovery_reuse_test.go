// cluster_client_discovery_reuse_test.go covers the reusable discovery client
// of the remote discovery populator: NewDiscoveryClient
// builds one private transport that every Fetch reuses, Close releases its
// connections (a build-fetch-close included), and the transport config
// is taken out of client-go's never-evicting global transport cache without
// changing the proxy behaviour.
package kubernetes

import (
	"context"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
)

const reuseTestRemoteID = "remote-reuse"

// discoveryTestServer is a TLS API server answering the legacy discovery
// endpoints, counting the connections it accepted and closed.
type discoveryTestServer struct {
	*httptest.Server
	mu     sync.Mutex
	opened int
	closed int
}

func newDiscoveryTestServer(t *testing.T) *discoveryTestServer {
	t.Helper()
	s := &discoveryTestServer{}
	mux := http.NewServeMux()
	reply := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		}
	}
	mux.HandleFunc("/api", reply(`{"kind":"APIVersions","versions":["v1"]}`))
	mux.HandleFunc("/apis", reply(`{"kind":"APIGroupList","apiVersion":"v1","groups":[]}`))
	mux.HandleFunc("/api/v1", reply(`{"kind":"APIResourceList","groupVersion":"v1","resources":[`+
		`{"name":"pods","namespaced":true,"kind":"Pod","verbs":["get","list"]}]}`))
	s.Server = httptest.NewUnstartedServer(mux)
	s.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch state {
		case http.StateNew:
			s.opened++
		case http.StateClosed, http.StateHijacked:
			s.closed++
		}
	}
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

func (s *discoveryTestServer) connections() (opened, closed int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opened, s.closed
}

// reuseTestCM is a ClusterManager whose remote provider serves reuseTestRemoteID
// through a counting custom Dial — the shape of the tunnel rest.Config.
func reuseTestCM(t *testing.T, server *discoveryTestServer) (*ClusterManager, *atomic.Int32) {
	t.Helper()
	dials := &atomic.Int32{}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	cm := createTestClusterManager(t, map[string]*Cluster{})
	cm.managerConfig.DiscoveryTimeout = 5 * time.Second
	cm.SetRemoteRestConfigProvider(&fakeRemoteRestConfigProvider{handled: true, config: &rest.Config{
		Host:            server.URL,
		TLSClientConfig: rest.TLSClientConfig{CAData: caPEM},
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			dials.Add(1)
			var dialer net.Dialer
			return dialer.DialContext(ctx, network, address)
		},
	}})
	return cm, dials
}

func requireAllConnectionsClosed(t *testing.T, server *discoveryTestServer, msg string) {
	t.Helper()
	require.Eventually(t, func() bool {
		opened, closed := server.connections()
		return opened > 0 && opened == closed
	}, 5*time.Second, 5*time.Millisecond, msg)
}

func TestNewDiscoveryClient_FetchesReuseOneTransport(t *testing.T) {
	server := newDiscoveryTestServer(t)
	cm, dials := reuseTestCM(t, server)

	client, err := cm.NewDiscoveryClient(context.Background(), reuseTestRemoteID)
	require.NoError(t, err)
	first, err := client.Fetch(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, first.ResourceCount())
	afterFirst := dials.Load()
	require.Positive(t, afterFirst)

	for i := 0; i < 3; i++ {
		snapshot, err := client.Fetch(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 1, snapshot.ResourceCount())
	}
	assert.Equal(t, afterFirst, dials.Load(), "later fetches reuse the client's connections")
	_, found := cm.LookupRemoteDiscoveryCache(reuseTestRemoteID)
	assert.False(t, found, "a fetch never touches the cache map")

	client.Close()
	requireAllConnectionsClosed(t, server, "Close releases the client's connections")
	client.Close() // idempotent
}

func TestNewDiscoveryClient_CancelledContextFailsFetch(t *testing.T) {
	server := newDiscoveryTestServer(t)
	cm, dials := reuseTestCM(t, server)
	client, err := cm.NewDiscoveryClient(context.Background(), reuseTestRemoteID)
	require.NoError(t, err)
	t.Cleanup(client.Close)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = client.Fetch(cancelled)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, dials.Load(), "a cancelled fetch sends nothing")

	_, err = cm.NewDiscoveryClient(cancelled, reuseTestRemoteID)
	assert.Error(t, err, "a cancelled build returns no client")
}

func TestNewDiscoveryClient_SingleFetchThenCloseReleasesItsConnections(t *testing.T) {
	server := newDiscoveryTestServer(t)
	cm, _ := reuseTestCM(t, server)

	client, err := cm.NewDiscoveryClient(context.Background(), reuseTestRemoteID)
	require.NoError(t, err)
	snapshot, err := client.Fetch(context.Background())
	client.Close()
	require.NoError(t, err)
	assert.Equal(t, 1, snapshot.ResourceCount())
	requireAllConnectionsClosed(t, server, "closing after a single fetch releases the client's connections")
}

func funcPointer(fn any) uintptr { return reflect.ValueOf(fn).Pointer() }

func TestPrivateTransportConfig(t *testing.T) {
	t.Run("nil proxy becomes the client-go default explicitly", func(t *testing.T) {
		cfg := &rest.Config{Host: "https://127.0.0.1:1"}
		privateTransportConfig(cfg)
		require.NotNil(t, cfg.Proxy, "an explicit Proxy keeps the transport out of the global cache")
		assert.Equal(t, funcPointer(http.ProxyFromEnvironment), funcPointer(cfg.Proxy),
			"the proxy behaviour is the one client-go installs for a nil Proxy")
	})

	t.Run("explicit proxy is kept", func(t *testing.T) {
		proxy := func(*http.Request) (*url.URL, error) { return nil, nil }
		cfg := &rest.Config{Host: "https://127.0.0.1:1", Proxy: proxy}
		privateTransportConfig(cfg)
		assert.Equal(t, funcPointer(proxy), funcPointer(cfg.Proxy))
	})

	t.Run("captures the base transport under existing wrappers", func(t *testing.T) {
		var wrapped http.RoundTripper
		cfg := &rest.Config{Host: "https://127.0.0.1:1", WrapTransport: func(rt http.RoundTripper) http.RoundTripper {
			wrapped = rt
			return rt
		}}
		captured := privateTransportConfig(cfg)
		_, err := rest.HTTPClientFor(cfg)
		require.NoError(t, err)
		require.NotNil(t, wrapped, "the existing wrapper still runs")
		_, isTransport := captured.rt.(*http.Transport)
		assert.True(t, isTransport, "the captured layer is client-go's base transport, got %T", captured.rt)
		assert.Same(t, captured.rt, wrapped, "the capture runs first, directly on the base transport")
		captured.closeIdle()
	})

	t.Run("a caller-owned transport is left alone", func(t *testing.T) {
		cfg := &rest.Config{Host: "https://127.0.0.1:1", Transport: http.DefaultTransport}
		captured := privateTransportConfig(cfg)
		assert.Nil(t, cfg.Proxy)
		assert.Nil(t, cfg.WrapTransport)
		captured.closeIdle() // nothing recorded: closes nothing
		assert.Nil(t, captured.rt)
	})
}
