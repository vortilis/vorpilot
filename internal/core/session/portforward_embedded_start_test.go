// portforward_embedded_start_test.go pins that an embedded (Desktop)
// port-forward session starts: Start holds the session mutex while it calls
// startEmbedded, which once re-locked it through LocalPort() and deadlocked
// every embedded port-forward.
package session

import (
	"context"
	"net"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
)

func startEmbeddedSession(t *testing.T, localPort int32) *PortForwardSession {
	t.Helper()
	ctx := context.Background()
	session, err := NewPortForwardSession(ctx, &PortForwardConfig{
		ClusterName: "test-cluster",
		Namespace:   "default",
		PodName:     "test-pod",
		PodPort:     80,
		LocalPort:   localPort,
		Mode:        ModeEmbedded,
		Clientset:   fake.NewSimpleClientset(),
		RestConfig:  &rest.Config{Host: "https://localhost:6443"},
		Context:     ctx,
	})
	if err != nil {
		t.Fatalf("NewPortForwardSession: %v", err)
	}
	started := make(chan error, 1)
	go func() { started <- session.Start() }()
	select {
	case err := <-started:
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Start did not return: the embedded session deadlocked on its own mutex")
	}
	t.Cleanup(func() { _ = session.Stop() })
	return session
}

func TestEmbeddedPortForwardStart_EphemeralPort(t *testing.T) {
	session := startEmbeddedSession(t, 0)
	port := session.LocalPort()
	if port <= 0 {
		t.Fatalf("LocalPort() = %d, want the port the listener bound", port)
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoa(port)), time.Second)
	if err != nil {
		t.Fatalf("the embedded listener does not accept on %d: %v", port, err)
	}
	_ = conn.Close()
	if !session.IsActive() {
		t.Fatal("a started session must be active")
	}
}

func TestEmbeddedPortForwardStart_RequestedPort(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free := int32(probe.Addr().(*net.TCPAddr).Port)
	_ = probe.Close()

	session := startEmbeddedSession(t, free)
	if got := session.LocalPort(); got != free {
		t.Fatalf("LocalPort() = %d, want the requested %d", got, free)
	}
}

func itoa(port int32) string {
	return (&net.TCPAddr{Port: int(port)}).String()[1:]
}
