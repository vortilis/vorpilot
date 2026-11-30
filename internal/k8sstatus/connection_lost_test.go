// Package k8sstatus - ConnectionLost: a lost connection to the API server is
// told from an answer of the server.
package k8sstatus

import (
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

func TestConnectionLost(t *testing.T) {
	decoder := apierrors.NewClientErrorReporter(http.StatusInternalServerError, "GET", "ClientWatchDecoding")
	opErr := &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"watch decoder's Status", fmt.Errorf("watch error: %w", apierrors.FromObject(
			decoder.AsObject(errors.New("unable to decode an event from the watch stream: http2: client connection lost")))), true},
		{"server's own 500", apierrors.NewInternalError(errors.New("etcd unavailable")), false},
		{"server Status mentioning a reset", apierrors.NewInternalError(errors.New("connection reset by peer")), false},
		{"network operation under url.Error", &url.Error{Op: "Get", URL: "https://api:6443", Err: opErr}, true},
		{"TLS alert under net.OpError", &url.Error{Op: "Get", URL: "https://api:6443", Err: &net.OpError{Op: "remote error", Err: errors.New("tls: bad certificate")}}, false},
		{"TLS failure under url.Error", &url.Error{Op: "Get", URL: "https://api:6443", Err: x509.UnknownAuthorityError{}}, false},
		{"stream cut short", fmt.Errorf("list: %w", io.ErrUnexpectedEOF), true},
		{"request ended by EOF", &url.Error{Op: "Get", URL: "https://api:6443", Err: io.EOF}, true},
		{"relist: http2 connection lost", errors.New(`Get "https://api:6443/api/v1/pods": http2: client connection lost`), true},
		{"relist: GOAWAY", errors.New("http2: server sent GOAWAY and closed the connection"), true},
		{"relist: closed connection", errors.New("read tcp: use of closed network connection"), true},
		{"unrelated", errors.New("some error"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ConnectionLost(tt.err); got != tt.want {
				t.Errorf("ConnectionLost(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}
