// exec_credential_stop_test.go verifies bounded teardown of an unresponsive exec transport.
package session

import (
	"context"
	"errors"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
)

type stalledExecTransport struct {
	entered chan struct{}
	release chan struct{}
}

func (s *stalledExecTransport) Stream(remotecommand.StreamOptions) error {
	return nil
}

func (s *stalledExecTransport) StreamWithContext(context.Context, remotecommand.StreamOptions) error {
	close(s.entered)
	<-s.release
	return nil
}

func TestExecStopWithContextBoundsStalledTransport(t *testing.T) {
	es, err := NewExecSession(context.Background(), &ExecConfig{
		ClusterName: "remote-a", Namespace: "default", PodName: "pod",
		Command: []string{"sh"}, TTY: true, Clientset: fake.NewSimpleClientset(),
		RestConfig: &rest.Config{Host: "https://example.test"}, SkipExecutorSetup: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	transport := &stalledExecTransport{entered: make(chan struct{}), release: make(chan struct{})}
	es.executor = transport
	if err := es.Start(); err != nil {
		t.Fatal(err)
	}
	<-transport.entered
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := es.StopWithContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("bounded stop error = %v", err)
	}
	if es.IsActive() {
		t.Fatal("timed-out exec remained active")
	}
	close(transport.release)
	select {
	case <-es.done:
	case <-time.After(time.Second):
		t.Fatal("exec workers did not drain after transport release")
	}
}
