// Package k8sstatus - connection_lost.go: telling a lost connection to the API
// server from an answer of the server. The watch streams (subscriptions,
// events) report the first as an unreachable cluster, the second as an API
// error.
package k8sstatus

import (
	"errors"
	"io"
	"net"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// clientWatchDecodingCause is the StatusCause type client-go gives the Status
// it builds when it cannot decode the next event of a watch stream
// (rest.Request's ClientErrorReporter). The server never sends it; EOF and
// timeouts never reach it (StreamWatcher drops those as a normal end).
const clientWatchDecodingCause metav1.CauseType = "ClientWatchDecoding"

// lostConnectionMarkers are what a connection lost under a plain request — a
// relist, not the watch decoder — leaves in the error's text.
var lostConnectionMarkers = []string{
	"http2: client connection lost",
	"connection reset by peer",
	"broken pipe",
	"use of closed network connection",
	"server sent goaway",
}

// ConnectionLost reports an error that means the client lost its connection to
// the API server rather than the server answering with an error: the watch
// decoder's own Status (an HTTP/2 health check that found the connection dead,
// a reset mid-stream — client-go gives it code 500, reason InternalError,
// which an API-status check would take for a server error), a network error
// wrapped anywhere in the chain, or a request cut short. Any other Status is
// an answer of the server, whatever its text.
func ConnectionLost(err error) bool {
	if err == nil {
		return false
	}
	var status apierrors.APIStatus
	if errors.As(err, &status) {
		if details := status.Status().Details; details != nil {
			for _, cause := range details.Causes {
				if cause.Type == clientWatchDecodingCause {
					return true
				}
			}
		}
		return false
	}
	// Not any net.Error: *url.Error implements it for every failure of the
	// HTTP client, a TLS or exec-credential one included. A failed network
	// operation, a timeout or a stream cut short is a lost connection — but
	// crypto/tls wraps its alerts in *net.OpError too (Op "remote error" /
	// "local error"): a proxy or mTLS gateway refusing the client certificate
	// is an answer, not a lost connection.
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op != "remote error" && opErr.Op != "local error" {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return true
	}
	text := strings.ToLower(err.Error())
	for _, marker := range lostConnectionMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}
