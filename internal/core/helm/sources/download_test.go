// download_test.go pins chart downloads from an HTTP repository: a relative
// archive URL resolves against the repository, credentials go only to the
// repository's own origin, the archive size limit holds, the digest comes
// back and the index's is checked.
package sources

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// packChart builds a chart archive in memory.
func packChart(t *testing.T, name, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	files := map[string]string{
		name + "/Chart.yaml":  "apiVersion: v2\nname: " + name + "\nversion: " + version + "\n",
		name + "/values.yaml": "replicas: 2\n",
	}
	for path, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: path, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDownloadHTTP(t *testing.T) {
	archive := packChart(t, "web", "1.2.0")
	var sawAuth bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repo/index.yaml":
			_, _ = w.Write([]byte("entries:\n  web:\n  - version: 1.2.0\n    urls: [charts/web-1.2.0.tgz]\n"))
		case "/repo/charts/web-1.2.0.tgz":
			_, _, sawAuth = r.BasicAuth()
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	limits := Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20, MaxChartBytes: 1 << 20}
	source := Source{Name: "repo", Kind: KindHTTP, URL: server.URL + "/repo", AllowInternal: true, Username: "u", Password: "p"}
	f := testFetcher(SourcesGuard([]Source{source}), limits, "127.0.0.1")

	loaded, digest, err := f.Download(t.Context(), source, "web", "1.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Metadata.Name != "web" || loaded.Metadata.Version != "1.2.0" || loaded.Values["replicas"] != float64(2) {
		t.Fatalf("chart: %+v values %v", loaded.Metadata, loaded.Values)
	}
	sum := sha256.Sum256(archive)
	if digest != "sha256:"+hex.EncodeToString(sum[:]) {
		t.Fatalf("digest %q", digest)
	}
	if !sawAuth {
		t.Fatal("credentials go to the repository's own host")
	}
	if _, _, err := f.Download(t.Context(), source, "web", "9.9.9"); !errors.Is(err, ErrVersionNotFound) {
		t.Fatalf("missing version: %v", err)
	}

	small := limits
	small.MaxChartBytes = 16
	tiny := testFetcher(SourcesGuard([]Source{source}), small, "127.0.0.1")
	if _, _, err := tiny.Download(t.Context(), source, "web", "1.2.0"); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("limit: %v", err)
	}
}

func TestDownloadChecksTheIndexDigestAndKeepsCredentialsHome(t *testing.T) {
	archive := packChart(t, "web", "1.2.0")
	var sawAuth bool
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _, sawAuth = r.BasicAuth()
		_, _ = w.Write(archive)
	}))
	defer cdn.Close()
	digest := "deadbeef"
	repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("entries:\n  web:\n  - version: 1.2.0\n    digest: " + digest + "\n    urls: [" + cdn.URL + "/web-1.2.0.tgz]\n"))
	}))
	defer repo.Close()
	limits := Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20, MaxChartBytes: 1 << 20}
	source := Source{Name: "repo", Kind: KindHTTP, URL: repo.URL, AllowInternal: true, Username: "u", Password: "p"}
	// The CDN is a second (internal, test) source so the guard lets it through.
	guard := SourcesGuard([]Source{source, {Name: "cdn", Kind: KindHTTP, URL: cdn.URL, AllowInternal: true}})

	if _, _, err := testFetcher(guard, limits, "127.0.0.1").Download(t.Context(), source, "web", "1.2.0"); err == nil ||
		!strings.Contains(err.Error(), "does not match the digest") {
		t.Fatalf("a wrong digest: %v", err)
	}
	sum := sha256.Sum256(archive)
	digest = hex.EncodeToString(sum[:])
	if _, _, err := testFetcher(guard, limits, "127.0.0.1").Download(t.Context(), source, "web", "1.2.0"); err != nil {
		t.Fatal(err)
	}
	if sawAuth {
		t.Fatal("credentials went to another host")
	}
}

func TestResolveChartURLAndSameOrigin(t *testing.T) {
	got, err := resolveChartURL("https://charts.example.com/stable", "web-1.0.0.tgz")
	if err != nil || got != "https://charts.example.com/stable/web-1.0.0.tgz" {
		t.Fatalf("relative: %q %v", got, err)
	}
	got, err = resolveChartURL("https://charts.example.com/stable/", "https://cdn.example.net/web-1.0.0.tgz")
	if err != nil || got != "https://cdn.example.net/web-1.0.0.tgz" {
		t.Fatalf("absolute: %q %v", got, err)
	}
	if sameOrigin("https://charts.example.com/a", "https://cdn.example.net/b") {
		t.Fatal("different hosts")
	}
	if !sameOrigin("https://Charts.example.com/a", "https://charts.example.com:443/b") {
		t.Fatal("host case and the default port do not matter")
	}
	if sameOrigin("https://charts.example.com/a", "http://charts.example.com/b") {
		t.Fatal("plain HTTP on the same host is another origin: credentials would travel in clear")
	}
}
