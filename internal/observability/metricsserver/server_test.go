// server_test.go — the metrics server is off without a port and
// serves /metrics of its registry and nothing else.
package metricsserver

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func TestNew_OffWithoutPort(t *testing.T) {
	if New(0, prometheus.NewRegistry(), nil) != nil {
		t.Fatal("port 0 must mean no metrics server")
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

func TestServer_ServesOnlyMetrics(t *testing.T) {
	registry := prometheus.NewRegistry()
	probe := prometheus.NewCounter(prometheus.CounterOpts{Name: "scout_probe_total", Help: "probe"})
	registry.MustRegister(probe)
	probe.Inc()

	logger, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	server := New(port, registry, logger)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	get := func(path string) (int, string) {
		url := fmt.Sprintf("http://127.0.0.1:%d%s", port, path)
		var resp *http.Response
		for i := 0; i < 50; i++ {
			if resp, err = http.Get(url); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	if code, body := get("/metrics"); code != http.StatusOK || !strings.Contains(body, "scout_probe_total 1") {
		t.Fatalf("/metrics = %d %q", code, body)
	}
	for _, path := range []string{"/debug/pprof/", "/debug/state", "/"} {
		if code, _ := get(path); code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404: the metrics server serves /metrics only", path, code)
		}
	}
}
