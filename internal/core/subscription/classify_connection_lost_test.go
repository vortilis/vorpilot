// Package subscription - classifyError on a lost connection: the watch
// decoder's own Status and network errors are CLUSTER_UNREACHABLE, an answer
// of the API server stays API_SERVER_ERROR.
package subscription

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/watch"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
)

// watchDecodingError is the error as Scout receives it when an HTTP/2 health
// check finds the connection dead: client-go's reporter turns the decode
// failure into a Status (rest.Request.newStreamWatcher), the reflector turns
// it into an error, and the informer wraps it (error_monitoring.go).
func watchDecodingError(cause string) error {
	reporter := apierrors.NewClientErrorReporter(http.StatusInternalServerError, "GET", "ClientWatchDecoding")
	event := watch.Event{
		Type:   watch.Error,
		Object: reporter.AsObject(fmt.Errorf("unable to decode an event from the watch stream: %s", cause)),
	}
	return fmt.Errorf("watch error: %w", apierrors.FromObject(event.Object))
}

func TestClassifyError_ConnectionLost(t *testing.T) {
	sm := &SubscriptionManager{ctx: context.Background(), lifecycleConfig: &config.LifecycleConfig{}}
	opErr := &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}

	tests := []struct {
		name string
		err  error
		want scoutv1.ErrorInfo_ErrorCode
	}{
		{"watch decoder: http2 connection lost", watchDecodingError("http2: client connection lost"), scoutv1.ErrorInfo_CLUSTER_UNREACHABLE},
		{"watch decoder: any decode failure", watchDecodingError("stream error: stream ID 3; INTERNAL_ERROR"), scoutv1.ErrorInfo_CLUSTER_UNREACHABLE},
		{"server's own 500", fmt.Errorf("watch error: %w", apierrors.NewInternalError(errors.New("etcd unavailable"))), scoutv1.ErrorInfo_API_SERVER_ERROR},
		{"network operation under url.Error", &url.Error{Op: "Get", URL: "https://api:6443/api/v1/pods", Err: opErr}, scoutv1.ErrorInfo_CLUSTER_UNREACHABLE},
		{"stream cut short", fmt.Errorf("list pods: %w", io.ErrUnexpectedEOF), scoutv1.ErrorInfo_CLUSTER_UNREACHABLE},
		{"relist: http2 connection lost as text", errors.New(`Get "https://api:6443/api/v1/pods": http2: client connection lost`), scoutv1.ErrorInfo_CLUSTER_UNREACHABLE},
		// *url.Error is a net.Error for every failure: a TLS error is not a lost connection.
		{"TLS failure under url.Error", &url.Error{Op: "Get", URL: "https://api:6443", Err: x509.UnknownAuthorityError{}}, scoutv1.ErrorInfo_UNKNOWN},
		// crypto/tls wraps an alert in *net.OpError: a refused client certificate is an answer.
		{"TLS alert under net.OpError", &url.Error{Op: "Get", URL: "https://api:6443", Err: &net.OpError{Op: "remote error", Err: errors.New("tls: bad certificate")}}, scoutv1.ErrorInfo_UNKNOWN},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, retryable := sm.classifyError(tt.err)
			if code != tt.want {
				t.Errorf("classifyError(%v) = %v, want %v", tt.err, code, tt.want)
			}
			if !retryable {
				t.Errorf("classifyError(%v) not retryable", tt.err)
			}
		})
	}
}
