// portforward_embedded_fallback_test.go — the embedded (Desktop) and the
// remote (Server) AUTO dialers fall back to SPDY when the cluster refuses
// port-forward over WebSocket, as every cluster up to 1.30 does and as an API
// server does for a role without get on pods/portforward, and remember the
// refusal for the session.
package session

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"go.uber.org/goleak"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/streaming/pkg/httpstream"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestEmbeddedAutoDialer_FallsBackToSPDYWhenWebSocketRefused(t *testing.T) {
	baseline := goleak.IgnoreCurrent()
	defer goleak.VerifyNone(t, baseline)

	var websocketAttempts atomic.Int32
	spdy := productionPortForwardHandler(t, scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY, func(stream httpstream.Stream) {
		_, _ = io.Copy(io.Discard, stream)
	}, nil)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if strings.EqualFold(request.Header.Get("Upgrade"), "websocket") {
			// What a 1.27 API server answers to port-forward over WebSocket.
			websocketAttempts.Add(1)
			http.Error(writer, `query parameter "port" is required`, http.StatusBadRequest)
			return
		}
		spdy.ServeHTTP(writer, request)
	}))
	defer server.Close()
	pfs := productionPortForwardSession(t, server.URL, scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_AUTO)

	for connection := 1; connection <= 2; connection++ {
		conn, protocol, err := pfs.dialEmbeddedConnection()
		if err != nil {
			t.Fatalf("connection %d: AUTO did not fall back to SPDY: %v", connection, err)
		}
		if protocol != portforward.PortForwardProtocolV1Name {
			t.Fatalf("connection %d: protocol = %q, want %q", connection, protocol, portforward.PortForwardProtocolV1Name)
		}
		_ = conn.Close()
	}
	if got := websocketAttempts.Load(); got != 1 {
		t.Fatalf("WebSocket attempts = %d, want 1: the session remembers the refusal", got)
	}
}

// The remote path (scout-pf on Server) dials once per TCP connection too: after
// the first refusal — here the 403 a role without get on pods/portforward gets —
// its connections go straight to SPDY.
func TestRemoteAutoDialer_RemembersAWebSocketRefusal(t *testing.T) {
	baseline := goleak.IgnoreCurrent()
	defer goleak.VerifyNone(t, baseline)

	var websocketAttempts atomic.Int32
	spdy := productionPortForwardHandler(t, scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_SPDY, func(stream httpstream.Stream) {
		_, _ = io.Copy(io.Discard, stream)
	}, nil)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if strings.EqualFold(request.Header.Get("Upgrade"), "websocket") {
			websocketAttempts.Add(1)
			http.Error(writer, `pods "p" is forbidden: User "u" cannot get resource "pods/portforward"`, http.StatusForbidden)
			return
		}
		spdy.ServeHTTP(writer, request)
	}))
	defer server.Close()
	pfs := productionPortForwardSession(t, server.URL, scoutv1.PortForwardProtocol_PORTFORWARD_PROTOCOL_AUTO)
	serverURL, err := podPortForwardURL(pfs.restConfig, pfs.namespace, pfs.resolvedPodName)
	if err != nil {
		t.Fatal(err)
	}

	for connection := 1; connection <= 2; connection++ {
		dialer, err := pfs.createRemoteDialer(context.Background(), pfs.restConfig, serverURL)
		if err != nil {
			t.Fatal(err)
		}
		conn, protocol, err := dialer.Dial(pfs.getProtocols()...)
		if err != nil {
			t.Fatalf("connection %d: AUTO did not fall back to SPDY: %v", connection, err)
		}
		if protocol != portforward.PortForwardProtocolV1Name {
			t.Fatalf("connection %d: protocol = %q, want %q", connection, protocol, portforward.PortForwardProtocolV1Name)
		}
		_ = conn.Close()
	}
	if got := websocketAttempts.Load(); got != 1 {
		t.Fatalf("WebSocket attempts = %d, want 1: the session remembers the refusal", got)
	}
}
