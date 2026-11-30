// github_test.go — unit tests for the GitHub Releases client. The client is
// anonymous (no embedded PAT): every call is one request with no
// Authorization header, and the status classification decides what the
// frontend shows — an unreadable repository must carry "unauthorized" (the
// notification matcher), a rate limit or a 5xx must not.
package updater

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// recordingServer captures each request's Authorization header (in order) and
// lets a test script the response per 0-based request index.
type recordingServer struct {
	mu      sync.Mutex
	auths   []string
	respond func(i int, w http.ResponseWriter)
}

func (rs *recordingServer) handler(w http.ResponseWriter, r *http.Request) {
	rs.mu.Lock()
	i := len(rs.auths)
	rs.auths = append(rs.auths, r.Header.Get("Authorization"))
	rs.mu.Unlock()
	rs.respond(i, w)
}

func (rs *recordingServer) count() int {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return len(rs.auths)
}

// startServer wires a recordingServer to an httptest.Server and returns a
// ghClient pointed at it (baseURL seam).
func startServer(t *testing.T, respond func(i int, w http.ResponseWriter)) (*ghClient, *recordingServer) {
	t.Helper()
	rs := &recordingServer{respond: respond}
	srv := httptest.NewServer(http.HandlerFunc(rs.handler))
	t.Cleanup(srv.Close)
	c := &ghClient{repo: "owner/repo", http: srv.Client(), baseURL: srv.URL}
	return c, rs
}

const oneReleaseJSON = `[{"tag_name":"v1.2.3","name":"v1.2.3"}]`

func TestListReleases_AnonymousSingleRequest(t *testing.T) {
	c, rs := startServer(t, func(_ int, w http.ResponseWriter) {
		io.WriteString(w, oneReleaseJSON)
	})

	rels, err := c.listReleases(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rels) != 1 || rels[0].TagName != "v1.2.3" {
		t.Fatalf("unexpected releases: %+v", rels)
	}
	if rs.count() != 1 {
		t.Fatalf("expected exactly 1 request, got %d", rs.count())
	}
	if rs.auths[0] != "" {
		t.Fatalf("request must carry no Authorization header, got %q", rs.auths[0])
	}
}

// A repository that cannot be read anonymously — 401, 404 (GitHub hides a
// private repo's existence) or a 403 that is not a rate limit — is
// ErrReleasesUnavailable, worded so the frontend matcher notifies the user.
func TestListReleases_UnreadableRepo_ReleasesUnavailable(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusNotFound, http.StatusForbidden} {
		c, rs := startServer(t, func(_ int, w http.ResponseWriter) {
			w.WriteHeader(code)
		})
		_, err := c.listReleases(context.Background())
		if !errors.Is(err, ErrReleasesUnavailable) {
			t.Fatalf("status %d: want ErrReleasesUnavailable, got %v", code, err)
		}
		if !strings.Contains(strings.ToLower(err.Error()), "unauthorized") {
			t.Fatalf("status %d: error must carry 'unauthorized' for the FE matcher, got %q", code, err.Error())
		}
		if rs.count() != 1 {
			t.Fatalf("status %d: expected 1 request, got %d", code, rs.count())
		}
	}
}

// A transient 5xx must stay out of ErrReleasesUnavailable, or a GitHub blip
// would notify the user; the background check stays silent and retries.
func TestListReleases_Transient5xx_NotReleasesUnavailable(t *testing.T) {
	c, _ := startServer(t, func(_ int, w http.ResponseWriter) {
		w.WriteHeader(http.StatusInternalServerError)
	})

	_, err := c.listReleases(context.Background())
	if err == nil {
		t.Fatal("want an error")
	}
	if errors.Is(err, ErrReleasesUnavailable) {
		t.Fatalf("transient 500 must NOT be ErrReleasesUnavailable, got %v", err)
	}
	if !strings.Contains(err.Error(), "500") {
		t.Fatalf("want the 500 surfaced, got %q", err.Error())
	}
}

// Both rate limits — primary (X-RateLimit-Remaining: 0) and secondary
// (Retry-After) — are ErrRateLimited, never "unreadable".
func TestListReleases_RateLimits(t *testing.T) {
	for name, set := range map[string]func(http.Header){
		"primary":   func(h http.Header) { h.Set("X-RateLimit-Remaining", "0") },
		"secondary": func(h http.Header) { h.Set("Retry-After", "60") },
	} {
		c, rs := startServer(t, func(_ int, w http.ResponseWriter) {
			set(w.Header())
			w.WriteHeader(http.StatusForbidden)
		})
		_, err := c.listReleases(context.Background())
		if !errors.Is(err, ErrRateLimited) {
			t.Fatalf("%s rate limit: want ErrRateLimited, got %v", name, err)
		}
		if rs.count() != 1 {
			t.Fatalf("%s rate limit: expected 1 request, got %d", name, rs.count())
		}
	}
}

func TestDownloadAssetBody_Anonymous(t *testing.T) {
	const payload = "BINARY-ASSET-BYTES"
	c, rs := startServer(t, func(_ int, w http.ResponseWriter) {
		io.WriteString(w, payload)
	})

	body, _, err := c.downloadAssetBody(context.Background(), 42)
	if err != nil {
		t.Fatalf("expected the asset to stream, got %v", err)
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if string(data) != payload {
		t.Fatalf("unexpected asset body: %q", string(data))
	}
	if rs.count() != 1 || rs.auths[0] != "" {
		t.Fatalf("want 1 anonymous request, got %d (auth %q)", rs.count(), rs.auths)
	}
}
