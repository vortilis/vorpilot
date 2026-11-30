// session_test.go covers determineMode: on a server (standalone) the
// operating mode decides — every caller gets Remote and a forced EMBEDDED is
// refused, whatever the peer address (a proxy may connect over loopback); on
// Desktop (embedded) the forced mode and the peer (bufconn, loopback) decide.
package service

import (
	"context"
	"net"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/session"
)

// bufconnAddr is the address shape of an in-process bufconn peer (Desktop).
type bufconnAddr struct{}

func (bufconnAddr) Network() string { return "bufconn" }
func (bufconnAddr) String() string  { return "bufconn" }

func peerContext(t *testing.T, address string) context.Context {
	t.Helper()
	addr, err := net.ResolveTCPAddr("tcp", address)
	if err != nil {
		t.Skipf("Cannot resolve %s: %v", address, err)
	}
	return peer.NewContext(context.Background(), &peer.Peer{Addr: addr})
}

func mustMode(t *testing.T, embedded bool, ctx context.Context, force pbv1.PortForwardMode) session.Mode {
	t.Helper()
	service := &SessionService{}
	service.SetEmbedded(embedded)
	mode, err := service.determineMode(ctx, force)
	if err != nil {
		t.Fatalf("determineMode(embedded=%v, %s): %v", embedded, force, err)
	}
	return mode
}

// Loopback callers included: a mesh sidecar or kubectl port-forward to the pod
// connects over loopback on behalf of anyone.
func serverCallers(t *testing.T) map[string]context.Context {
	return map[string]context.Context{
		"remote peer":   peerContext(t, "192.168.1.100:12345"),
		"loopback peer": peerContext(t, "127.0.0.1:12345"),
		"no peer":       context.Background(),
	}
}

func TestDetermineMode_ServerRefusesForcedEmbeddedFromAnyCaller(t *testing.T) {
	for name, ctx := range serverCallers(t) {
		_, err := (&SessionService{}).determineMode(ctx, pbv1.PortForwardMode_EMBEDDED)
		if status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: forced EMBEDDED on a server = %v, want PermissionDenied", name, err)
		}
	}
}

func TestDetermineMode_ServerIsAlwaysRemote(t *testing.T) {
	for name, ctx := range serverCallers(t) {
		for _, force := range []pbv1.PortForwardMode{pbv1.PortForwardMode_AUTO, pbv1.PortForwardMode_REMOTE} {
			if mode := mustMode(t, false, ctx, force); mode != session.ModeRemote {
				t.Errorf("%s, %s on a server = %s, want remote", name, force, mode)
			}
		}
	}
}

func TestDetermineMode_DesktopForcedModes(t *testing.T) {
	bufconn := peer.NewContext(context.Background(), &peer.Peer{Addr: bufconnAddr{}})
	if mode := mustMode(t, true, bufconn, pbv1.PortForwardMode_EMBEDDED); mode != session.ModeEmbedded {
		t.Errorf("Desktop forced EMBEDDED = %s, want embedded", mode)
	}
	if mode := mustMode(t, true, bufconn, pbv1.PortForwardMode_REMOTE); mode != session.ModeRemote {
		t.Errorf("Desktop forced REMOTE = %s, want remote", mode)
	}
}

func TestDetermineMode_DesktopAutoByPeer(t *testing.T) {
	for name, tc := range map[string]struct {
		ctx  context.Context
		want session.Mode
	}{
		"bufconn":        {peer.NewContext(context.Background(), &peer.Peer{Addr: bufconnAddr{}}), session.ModeEmbedded},
		"no peer":        {context.Background(), session.ModeEmbedded},
		"IPv4 loopback":  {peerContext(t, "127.0.0.1:12345"), session.ModeEmbedded},
		"other 127/8":    {peerContext(t, "127.0.0.2:12345"), session.ModeEmbedded},
		"IPv6 loopback":  {peerContext(t, "[::1]:12345"), session.ModeEmbedded},
		"remote IPv4":    {peerContext(t, "192.168.1.100:12345"), session.ModeRemote},
		"public address": {peerContext(t, "8.8.8.8:12345"), session.ModeRemote},
	} {
		if mode := mustMode(t, true, tc.ctx, pbv1.PortForwardMode_AUTO); mode != tc.want {
			t.Errorf("Desktop AUTO from %s = %s, want %s", name, mode, tc.want)
		}
	}
}

func TestIsLocalhost(t *testing.T) {
	tests := []struct {
		host     string
		expected bool
	}{
		{"127.0.0.1", true},
		{"127.0.0.2", true},
		{"::1", true},
		{"localhost", true},
		{"192.168.1.1", false},
		{"example.com", false},
		{"8.8.8.8", false},
		{"", false},
	}

	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			result := isLocalhost(tt.host)
			if result != tt.expected {
				t.Errorf("isLocalhost(%s) = %v, expected %v", tt.host, result, tt.expected)
			}
		})
	}
}
