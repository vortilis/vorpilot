// helm_chart_upgrade_test.go covers fetching the chart a chart upgrade names
// (the source by name, a source answering with another chart or version, the
// digest) and the run's check that the release and the archives are the ones
// previewed.
package service

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/helm"
	"vortilis.com/vorpilot/internal/core/helm/sources"
)

// chartArchive is a chart archive whose Chart.yaml says name and version.
func chartArchive(t *testing.T, name, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := "apiVersion: v2\nname: " + name + "\nversion: " + version + "\n"
	if err := tw.WriteHeader(&tar.Header{Name: name + "/Chart.yaml", Mode: 0o644, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDownloadChart(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.yaml":
			_, _ = w.Write([]byte("entries:\n  web:\n  - version: 1.2.0\n    urls: [web-1.2.0.tgz]\n  - version: 1.3.0\n    urls: [lies.tgz]\n"))
		case "/web-1.2.0.tgz":
			_, _ = w.Write(chartArchive(t, "web", "1.2.0"))
		case "/lies.tgz":
			_, _ = w.Write(chartArchive(t, "web", "9.0.0"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	source := sources.Source{Name: "repo", Kind: sources.KindHTTP, URL: server.URL, AllowInternal: true}
	limits := sources.Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20, MaxChartBytes: 1 << 20, MaxRedirects: 5}
	s := &HelmService{sources: &helmSources{
		server:  []sources.Source{source},
		fetcher: newFetcher(sources.SourcesGuard([]sources.Source{source}), limits, sources.NewIndexCache(time.Minute, time.Minute, 1<<20)),
	}}

	loaded, digest, err := s.downloadChart(t.Context(), "repo", "web", "1.2.0")
	if err != nil || loaded.Metadata.Version != "1.2.0" || !strings.HasPrefix(digest, "sha256:") {
		t.Fatalf("%v %q %v", loaded, digest, err)
	}
	for name, call := range map[string]struct {
		source, version string
		code            codes.Code
	}{
		"unknown source":   {"other", "1.2.0", codes.NotFound},
		"no version":       {"repo", "", codes.InvalidArgument},
		"another version":  {"repo", "1.3.0", codes.FailedPrecondition},
		"version not held": {"repo", "2.0.0", codes.FailedPrecondition},
	} {
		if _, _, err := s.downloadChart(t.Context(), call.source, "web", call.version); status.Code(err) != call.code {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnchangedSincePreview(t *testing.T) {
	latest := &helm.Release{Version: 4}
	if err := unchangedSincePreview(latest, 4, "the chart archive", "sha256:a", "sha256:a"); err != nil {
		t.Fatal(err)
	}
	if err := unchangedSincePreview(latest, 0, "", "", "sha256:b"); err != nil {
		t.Fatal("nothing asked, nothing refused")
	}
	if err := unchangedSincePreview(latest, 3, "", "", ""); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "revision 4 now") {
		t.Fatalf("revision: %v", err)
	}
	if err := unchangedSincePreview(latest, 4, "the chart archive", "sha256:a", "sha256:b"); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("digest: %v", err)
	}
	if err := subchartsUnchanged([]*pbv1.HelmSubchartVersion{{ValuesKey: "gw", Digest: "sha256:b"}}, map[string]string{"gw": "sha256:a"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("subchart digest: %v", err)
	}
}
