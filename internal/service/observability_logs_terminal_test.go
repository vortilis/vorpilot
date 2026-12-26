// observability_logs_terminal_test.go pins how log streams end: a child
// timeout ends the aggregate controller stream while a normal child completion
// does not, startup errors get their k8sstatus code (a direct cluster's 401
// naming the rejected credential), and terminal pod-log events are drained
// once the stream is done.
package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/logs"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
)

type capturingLogsServer struct {
	entries []*pbv1.LogEntry
}

func (s *capturingLogsServer) Send(entry *pbv1.LogEntry) error {
	s.entries = append(s.entries, entry)
	return nil
}

func TestForwardControllerLogsEndsAggregateOnChildTimeout(t *testing.T) {
	service := &ObservabilityService{}
	req := &pbv1.ControllerLogsRequest{ClusterId: "remote", Namespace: "ns", ControllerName: "app"}
	for i := 0; i < 100; i++ {
		output := make(chan *logs.LogLine, 2)
		output <- &logs.LogLine{EventType: logs.EventTypeError, ErrorCode: logs.ErrorCodeTimeout, PodName: "pod", Timestamp: time.Now()}
		output <- &logs.LogLine{EventType: logs.EventTypeClosed, ErrorCode: logs.ErrorCodeTimeout, PodName: "pod", Timestamp: time.Now()}
		close(output)
		server := &capturingLogsServer{}
		stream := &logs.MultiLogStream{Output: output, Error: make(chan error)}

		err := service.forwardControllerLogs(context.Background(), req, &logSender{stream: server}, stream)
		if status.Code(err) != codes.Unavailable {
			t.Fatalf("iteration %d: got error %v, want Unavailable", i, err)
		}
		if len(server.entries) != 2 || server.entries[0].EventType != pbv1.LogEntry_EVENT_TYPE_ERROR ||
			server.entries[1].EventType != pbv1.LogEntry_EVENT_TYPE_CLOSED {
			t.Fatalf("iteration %d: got entries %#v, want ERROR and CLOSED", i, server.entries)
		}
	}
}

func TestForwardControllerLogsKeepsAggregateOnNormalChildCompletion(t *testing.T) {
	service := &ObservabilityService{}
	req := &pbv1.ControllerLogsRequest{ClusterId: "remote", Namespace: "ns", ControllerName: "app"}
	output := make(chan *logs.LogLine, 2)
	output <- &logs.LogLine{EventType: logs.EventTypeClosed, ErrorCode: logs.ErrorCodeContainerTerminated, PodName: "old", Timestamp: time.Now()}
	output <- &logs.LogLine{EventType: logs.EventTypeLog, PodName: "new", Message: "still running", Timestamp: time.Now()}
	close(output)
	server := &capturingLogsServer{}
	stream := &logs.MultiLogStream{Output: output, Error: make(chan error)}

	if err := service.forwardControllerLogs(context.Background(), req, &logSender{stream: server}, stream); err != nil {
		t.Fatalf("normal child completion ended aggregate with error: %v", err)
	}
	if len(server.entries) != 2 || server.entries[1].Message != "still running" {
		t.Fatalf("sibling log not forwarded after normal child completion: %#v", server.entries)
	}
}

func TestLogStreamFailureClassifiesStartupErrors(t *testing.T) {
	const remote, direct = "remote-449c19fd-50ce-488f-beb0-1176135ac909", "prod"
	tests := []struct {
		name    string
		err     error
		cluster string
		want    codes.Code
	}{
		{"missing pod", apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, "gone"), remote, codes.NotFound},
		{"missing cluster", kubernetes.ErrClusterContextNotFound, remote, codes.NotFound},
		{"forbidden", apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "pod", errors.New("denied")), remote, codes.PermissionDenied},
		{"revoked access", errTestCredentialRevoked, remote, codes.PermissionDenied},
		{"temporarily unavailable access", errTestCredentialUnavailable, remote, codes.Unavailable},
		// A cluster 401 is neither sign-out nor missing RBAC (k8sstatus).
		{"direct unauthorized", apierrors.NewUnauthorized("expired"), direct, codes.FailedPrecondition},
		{"remote unauthorized", apierrors.NewUnauthorized("stale"), remote, codes.Unavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := status.Code(logStreamFailure(tt.err, "start pod log stream", tt.cluster)); got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// A direct cluster's 401 says it rejected its credentials, so the client stops
// there; the same FailedPrecondition code without the 401 (a cluster not ready
// yet) and a remote cluster's 401 do not.
func TestLogStreamFailureNamesARejectedCredential(t *testing.T) {
	const remote, direct = "remote-449c19fd-50ce-488f-beb0-1176135ac909", "prod"
	for _, tt := range []struct {
		name    string
		err     error
		cluster string
		want    bool
	}{
		{"direct unauthorized", fmt.Errorf("failed to get containers: %w", apierrors.NewUnauthorized("expired")), direct, true},
		{"remote unauthorized", apierrors.NewUnauthorized("stale"), remote, false},
		{"not ready", status.Error(codes.FailedPrecondition, "cluster is not ready"), direct, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := status.Convert(logStreamFailure(tt.err, "start pod log stream", tt.cluster)).Message()
			if strings.Contains(got, k8sstatus.ClusterCredentialsRejected) != tt.want {
				t.Fatalf("message %q: names a rejected credential = %v, want %v", got, !tt.want, tt.want)
			}
		})
	}
}

// The other containers may write for days, and the client reopens a stream only
// after its end.
func TestForwardPodLogsEndsWhenOneContainerIsGivenUp(t *testing.T) {
	service := &ObservabilityService{}
	output := make(chan *logs.LogLine, 2)
	output <- &logs.LogLine{EventType: logs.EventTypeClosed, ErrorCode: logs.ErrorCodeContainerTerminated, Timestamp: time.Now()}
	output <- &logs.LogLine{EventType: logs.EventTypeClosed, ErrorCode: logs.ErrorCodeTimeout, Timestamp: time.Now()}
	server := &capturingLogsServer{}
	err := service.forwardPodLogs(context.Background(), &pbv1.PodLogsRequest{}, &logSender{stream: server}, &logs.LogStream{Output: output})
	if status.Code(err) != codes.Unavailable || len(server.entries) != 2 {
		t.Errorf("got %v after %d entries, want Unavailable after both", err, len(server.entries))
	}
}

// A stream that Scout cancels must not look like logs that have ended.
func TestACancelledLogStreamDoesNotEndWithOK(t *testing.T) {
	service := &ObservabilityService{logger: newTestLogger(t)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	output := make(chan *logs.LogLine)
	close(output)
	for range 100 {
		sender := &logSender{stream: &capturingLogsServer{}}
		if err := service.forwardPodLogs(ctx, &pbv1.PodLogsRequest{}, sender, &logs.LogStream{Output: output}); err == nil {
			t.Fatal("a cancelled pod stream ended with OK")
		}
		if err := service.forwardControllerLogs(ctx, &pbv1.ControllerLogsRequest{}, sender, &logs.MultiLogStream{Output: output}); err == nil {
			t.Fatal("a cancelled controller stream ended with OK")
		}
	}
}

func TestForwardPodLogsDrainsTerminalEventsWhenDoneReady(t *testing.T) {
	service := &ObservabilityService{}
	req := &pbv1.PodLogsRequest{ClusterId: "remote", Namespace: "ns", PodName: "pod"}

	// Output is closed already when forwarding begins: ERROR/CLOSED of the
	// finished producer are still in it.
	for i := 0; i < 100; i++ {
		output := make(chan *logs.LogLine, 2)
		output <- &logs.LogLine{EventType: logs.EventTypeError, ErrorCode: logs.ErrorCodeTimeout, Message: "retry exhausted", Timestamp: time.Now()}
		output <- &logs.LogLine{EventType: logs.EventTypeClosed, ErrorCode: logs.ErrorCodePodNotFound, Message: "stream closed", StreamClosed: true, Timestamp: time.Now()}
		close(output)
		server := &capturingLogsServer{}
		stream := &logs.LogStream{Output: output}

		if err := service.forwardPodLogs(context.Background(), req, &logSender{stream: server}, stream); err != nil {
			t.Fatalf("iteration %d: forwardPodLogs: %v", i, err)
		}
		if len(server.entries) != 2 {
			t.Fatalf("iteration %d: got %d entries, want ERROR and CLOSED", i, len(server.entries))
		}
		if server.entries[0].EventType != pbv1.LogEntry_EVENT_TYPE_ERROR ||
			server.entries[1].EventType != pbv1.LogEntry_EVENT_TYPE_CLOSED {
			t.Fatalf("iteration %d: got event types %v, %v", i, server.entries[0].EventType, server.entries[1].EventType)
		}
	}
}
