// server_readiness_test.go verifies the named readiness checks extensions add
// (ConfigureReadiness): READY is 200, any reason code 503 with the code as a
// plain-text body; an unconfigured name is not served.
package debug

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
	"github.com/prometheus/client_golang/prometheus"
)

func TestConfigureReadiness(t *testing.T) {
	ds := &DebugServer{router: mux.NewRouter(), metricsRegistry: prometheus.NewRegistry()}
	ds.setupRoutes()

	serve := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		response := httptest.NewRecorder()
		ds.router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		return response
	}
	if response := serve("/readyz/example"); response.Code != http.StatusNotFound {
		t.Fatalf("unconfigured check: status = %d, want 404", response.Code)
	}

	reason := "NOT_YET"
	ds.ConfigureReadiness("example", func() string { return reason })
	assertReadiness := func(wantStatus int, wantBody string) {
		t.Helper()
		response := serve("/readyz/example")
		if response.Code != wantStatus {
			t.Fatalf("status = %d, want %d", response.Code, wantStatus)
		}
		if response.Body.String() != wantBody+"\n" {
			t.Fatalf("body = %q, want %q", response.Body.String(), wantBody+"\n")
		}
		if got := response.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
			t.Fatalf("Content-Type = %q", got)
		}
	}
	assertReadiness(http.StatusServiceUnavailable, "NOT_YET")
	reason = "READY"
	assertReadiness(http.StatusOK, "READY")

	var nilServer *DebugServer
	nilServer.ConfigureReadiness("example", func() string { return "READY" }) // must not panic
}
