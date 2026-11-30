// exec_status_test.go verifies that SPDY exec streams ending without the
// protocol-guaranteed exit status are reported as lost connections.
package kubernetes

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	remotecommandconsts "k8s.io/apimachinery/pkg/util/remotecommand"
	"k8s.io/client-go/tools/remotecommand"
	clientspdy "k8s.io/client-go/transport/spdy"
	"k8s.io/streaming/pkg/httpstream"
)

const successStatus = `{"metadata":{},"status":"Success"}`

type fakeStream struct {
	io.Reader
	headers http.Header
}

func (s *fakeStream) Write(p []byte) (int, error) { return len(p), nil }
func (s *fakeStream) Close() error                { return nil }
func (s *fakeStream) Reset() error                { return nil }
func (s *fakeStream) Headers() http.Header        { return s.headers }
func (s *fakeStream) Identifier() uint32          { return 1 }

// fakeConnection serves every stream from the same content.
type fakeConnection struct{ content string }

func (c fakeConnection) CreateStream(headers http.Header) (httpstream.Stream, error) {
	return &fakeStream{Reader: strings.NewReader(c.content), headers: headers}, nil
}
func (fakeConnection) Close() error                       { return nil }
func (fakeConnection) CloseChan() <-chan bool             { return nil }
func (fakeConnection) SetIdleTimeout(time.Duration)       {}
func (fakeConnection) RemoveStreams(...httpstream.Stream) {}

type fakeUpgrader struct{ content string }

func (u fakeUpgrader) NewConnection(*http.Response) (httpstream.Connection, error) {
	return fakeConnection(u), nil
}

func (fakeUpgrader) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("the upgrader's own round trip is not used")
}

// fakeSPDYExecutor drives the wrapped upgrader the way client-go's SPDY
// executor does: upgrade response without resp.Request (http.ReadResponse
// leaves it nil), then an error stream read to EOF.
type fakeSPDYExecutor struct {
	upgrader clientspdy.Upgrader
	protocol string
	result   error
	cancel   context.CancelFunc
}

func (e *fakeSPDYExecutor) Stream(options remotecommand.StreamOptions) error {
	return e.StreamWithContext(context.Background(), options)
}

func (e *fakeSPDYExecutor) StreamWithContext(context.Context, remotecommand.StreamOptions) error {
	header := http.Header{}
	header.Set(httpstream.HeaderProtocolVersion, e.protocol)
	conn, err := e.upgrader.NewConnection(&http.Response{Header: header})
	if err != nil {
		return err
	}
	headers := http.Header{}
	headers.Set(corev1.StreamType, corev1.StreamTypeError)
	stream, err := conn.CreateStream(headers)
	if err != nil {
		return err
	}
	if _, err := io.ReadAll(stream); err != nil {
		return err
	}
	if e.cancel != nil {
		e.cancel()
	}
	return e.result
}

func TestStatusCheckingSPDYExecutor(t *testing.T) {
	streamErr := errors.New("stream failed")
	for _, tt := range []struct {
		name     string
		protocol string
		status   string
		result   error
		cancel   bool
		want     error
	}{
		{name: "v4 without status is a lost connection", protocol: remotecommandconsts.StreamProtocolV4Name, want: ErrExecStatusMissing},
		{name: "v5 without status is a lost connection", protocol: remotecommandconsts.StreamProtocolV5Name, want: ErrExecStatusMissing},
		{name: "v5 with success status", protocol: remotecommandconsts.StreamProtocolV5Name, status: successStatus},
		{name: "v1 closes empty on success", protocol: remotecommandconsts.StreamProtocolV1Name},
		{name: "executor error passes through", protocol: remotecommandconsts.StreamProtocolV4Name, result: streamErr, want: streamErr},
		{name: "cancelled execution is not reported as lost", protocol: remotecommandconsts.StreamProtocolV4Name, cancel: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			fake := &fakeSPDYExecutor{protocol: tt.protocol, result: tt.result}
			if tt.cancel {
				fake.cancel = cancel
			}
			executor, err := newStatusCheckingSPDY(fakeUpgrader{content: tt.status}, func(upgrader clientspdy.Upgrader) (remotecommand.Executor, error) {
				fake.upgrader = upgrader
				return fake, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			err = executor.StreamWithContext(ctx, remotecommand.StreamOptions{})
			if !errors.Is(err, tt.want) || (tt.want == nil && err != nil) {
				t.Fatalf("StreamWithContext() error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestStatusProbingConnectionCountsOnlyErrorStream(t *testing.T) {
	probe := &execStatusProbe{}
	conn := &statusProbingConnection{Connection: fakeConnection{content: successStatus}, probe: probe}
	for _, streamType := range []string{corev1.StreamTypeStdout, corev1.StreamTypeError} {
		headers := http.Header{}
		headers.Set(corev1.StreamType, streamType)
		stream, err := conn.CreateStream(headers)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadAll(stream); err != nil {
			t.Fatal(err)
		}
	}
	if got := probe.statusBytes.Load(); got != int64(len(successStatus)) {
		t.Fatalf("status bytes = %d, want only the error stream counted", got)
	}
}

func TestStatusProbingUpgraderWrapsOnlyProbedExecutions(t *testing.T) {
	header := http.Header{}
	header.Set(httpstream.HeaderProtocolVersion, remotecommandconsts.StreamProtocolV5Name)
	current := &atomic.Pointer[execStatusProbe]{}
	upgrader := statusProbingUpgrader{UpgradeRoundTripper: fakeUpgrader{}, current: current}

	conn, err := upgrader.NewConnection(&http.Response{Header: header})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := conn.(*statusProbingConnection); ok {
		t.Fatal("connection without a current probe was wrapped")
	}

	probe := &execStatusProbe{}
	current.Store(probe)
	conn, err = upgrader.NewConnection(&http.Response{Header: header})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := conn.(*statusProbingConnection); !ok {
		t.Fatalf("probed connection type = %T, want *statusProbingConnection", conn)
	}
	if !probe.requiresStatus() {
		t.Fatal("negotiated v5 protocol was not recorded")
	}
}
