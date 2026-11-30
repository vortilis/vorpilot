// server_test.go — the health server: off without a port; /readyz/<name>
// answers 200 READY or 503 with the reason, 404 for a name nobody registered;
// a name keeps its first check; nothing else is served.
package healthserver

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNew_OffWithoutAPort(t *testing.T) {
	if s := New(0, nil); s != nil {
		t.Fatal("a server without a port")
	}
	var s *Server
	s.ConfigureReadiness("x", func() string { return "READY" }) // nil-safe
}

func TestReadiness(t *testing.T) {
	s := New(8081, nil)
	state := "EXAMPLE_NOT_READY"
	s.ConfigureReadiness("example", func() string { return state })
	s.ConfigureReadiness("example", func() string { return "SECOND" }) // the first check stays

	get := func(path string) (int, string) {
		rec := httptest.NewRecorder()
		s.server.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		body, _ := io.ReadAll(rec.Result().Body)
		return rec.Code, strings.TrimSpace(string(body))
	}

	if code, body := get("/readyz/example"); code != http.StatusServiceUnavailable || body != "EXAMPLE_NOT_READY" {
		t.Fatalf("not ready: %d %q", code, body)
	}
	state = "READY"
	if code, body := get("/readyz/example"); code != http.StatusOK || body != "READY" {
		t.Fatalf("ready: %d %q", code, body)
	}
	for _, path := range []string{"/readyz/other", "/debug/pprof/", "/debug/state", "/metrics", "/health", "/"} {
		if code, _ := get(path); code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404 (the health server serves readiness only)", path, code)
		}
	}
}
