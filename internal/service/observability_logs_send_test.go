package service

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// endlessLogs sends until its Send fails.
type endlessLogs struct {
	pbv1.UnimplementedObservabilityServiceServer
	limit    time.Duration
	returned chan error // of the handler
	left     chan error // of the sending goroutine
}

func (s *endlessLogs) WatchPodLogs(_ *pbv1.PodLogsRequest, stream pbv1.ObservabilityService_WatchPodLogsServer) error {
	err := forwardWithin(stream, s.limit, func(sender *logSender) error {
		for {
			if err := sender.Send(&pbv1.LogEntry{Message: strings.Repeat("x", 8192)}); err != nil {
				s.left <- err
				return err
			}
		}
	})
	s.returned <- err
	return err
}

// A client that does not read is cut off, over a real connection: the blocked
// Send ends with the handler, and no goroutine stays behind.
func TestAStalledClientEndsTheLogStream(t *testing.T) {
	service := &endlessLogs{limit: 200 * time.Millisecond, returned: make(chan error, 1), left: make(chan error, 1)}
	listener := bufconn.Listen(1 << 16)
	server := grpc.NewServer()
	pbv1.RegisterObservabilityServiceServer(server, service)
	go func() { _ = server.Serve(listener) }()
	defer server.Stop()
	conn, err := grpc.NewClient("passthrough:///bufconn",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	stream, err := pbv1.NewObservabilityServiceClient(conn).WatchPodLogs(context.Background(), &pbv1.PodLogsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for name, ended := range map[string]chan error{"the handler": service.returned, "the sending goroutine": service.left} {
		select {
		case err := <-ended:
			if err == nil {
				t.Errorf("%s ended without an error", name)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s still waits for the client", name)
		}
	}
	// The client reads what is there and learns that it may go on later.
	for err == nil {
		_, err = stream.Recv()
	}
	if status.Code(err) != codes.Unavailable {
		t.Errorf("the client got %v, want Unavailable", err)
	}
}

type countingStream struct{ sent int }

func (s *countingStream) Send(*pbv1.LogEntry) error { s.sent++; return nil }

func TestAQuietStreamIsNotAStalledOne(t *testing.T) {
	stream, want := &countingStream{}, errors.New("the end")
	err := forwardWithin(stream, 20*time.Millisecond, func(sender *logSender) error {
		_ = sender.Send(&pbv1.LogEntry{})
		time.Sleep(100 * time.Millisecond) // the container writes nothing
		_ = sender.Send(&pbv1.LogEntry{})
		return want
	})
	if !errors.Is(err, want) || stream.sent != 2 {
		t.Errorf("got %v after %d entries", err, stream.sent)
	}
}
