// check_test.go pins the check before a source is saved: an HTTP repository
// with its index counts its charts, one that refuses the credentials or
// serves something else fails with a short reason, a registry is pinged with
// the credentials, and the guard given is the one applied.
package sources

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCheckAnHTTPRepository(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/other/index.yaml":
			_, _ = w.Write([]byte("<html>hello</html>"))
		case func() bool { _, p, ok := r.BasicAuth(); return ok && p == "right" }():
			_, _ = w.Write([]byte("apiVersion: v1\nentries:\n  web: []\n  db: []\n"))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer server.Close()
	limits := Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20, MaxRedirects: 5}
	source := Source{Name: "p", Kind: KindHTTP, URL: server.URL, AllowInternal: true, Username: "u", Password: "right"}

	result, err := Check(t.Context(), source, SourcesGuard([]Source{source}), limits)
	if err != nil || result.Charts != 2 {
		t.Fatalf("%+v %v", result, err)
	}
	wrong := source
	wrong.Password = "wrong"
	if _, err := Check(t.Context(), wrong, SourcesGuard([]Source{wrong}), limits); Describe(wrong, err) != "refused the credentials (401)" {
		t.Fatalf("wrong password: %v", err)
	}
	other := source
	other.URL = server.URL + "/other"
	if _, err := Check(t.Context(), other, SourcesGuard([]Source{other}), limits); !errors.Is(err, ErrNotIndex) {
		t.Fatalf("not an index: %v", err)
	}
	// The guard is the caller's: without the internal permission the local
	// server is refused before any request.
	outside := source
	outside.AllowInternal = false
	if _, err := Check(t.Context(), outside, SourcesGuard([]Source{outside}), limits); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("guard: %v", err)
	}
}

func TestCheckARegistry(t *testing.T) {
	registry := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, p, ok := r.BasicAuth(); r.URL.Path == "/v2/" && ok && p == "right" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"errors":[{"code":"UNAUTHORIZED","message":"authentication required"}]}`))
	}))
	defer registry.Close()
	limits := Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20, MaxRedirects: 5}
	guard := OpenGuard()
	source := Source{Name: "r", Kind: KindOCI, URL: "oci://" + strings.TrimPrefix(registry.URL, "https://") + "/charts", Username: "u", Password: "right"}

	// The test server's certificate: ping through a client that trusts it.
	if err := checkRegistry(t.Context(), registry.Client(), source); err != nil {
		t.Fatalf("right credentials: %v", err)
	}
	wrong := source
	wrong.Password = "wrong"
	if err := checkRegistry(t.Context(), registry.Client(), wrong); Describe(wrong, err) != "refused the credentials (401)" {
		t.Fatalf("wrong credentials: %v (%s)", err, Describe(wrong, err))
	}
	if result, err := Check(t.Context(), Source{Name: "bad", Kind: KindOCI, URL: "https://not-oci.example.com"}, guard, limits); err == nil {
		t.Fatalf("a bad URL passed: %+v", result)
	}
}
