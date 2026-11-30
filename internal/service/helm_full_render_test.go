// helm_full_render_test.go covers fetching a release's subcharts for a full
// render: a server fetches only from its sources, a lock pins the version, a
// range resolves in the preview and must be confirmed for the run.
package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"vortilis.com/vorpilot/internal/core/helm"
	"vortilis.com/vorpilot/internal/core/helm/sources"
)

func TestFullRenderSubcharts(t *testing.T) {
	repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.yaml":
			_, _ = w.Write([]byte("entries:\n  db:\n  - version: 12.5.1\n    urls: [db-12.5.1.tgz]\n  - version: 12.1.0\n    urls: [db-12.1.0.tgz]\n" +
				"  cache:\n  - version: 3.0.0\n    urls: [cache-3.0.0.tgz]\n"))
		case "/db-12.5.1.tgz":
			_, _ = w.Write(chartArchive(t, "db", "12.5.1"))
		case "/db-12.1.0.tgz":
			_, _ = w.Write(chartArchive(t, "db", "12.1.0"))
		case "/cache-3.0.0.tgz":
			_, _ = w.Write(chartArchive(t, "cache", "3.0.0"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer repo.Close()
	source := sources.Source{Name: "repo", Kind: sources.KindHTTP, URL: repo.URL, AllowInternal: true}
	limits := sources.Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20, MaxChartBytes: 1 << 20, MaxRedirects: 5}
	s := &HelmService{sources: &helmSources{
		server:  []sources.Source{source},
		fetcher: newFetcher(sources.SourcesGuard([]sources.Source{source}), limits, sources.NewIndexCache(time.Minute, time.Minute, 1<<20)),
	}}
	latest := &helm.Release{Chart: helm.Chart{
		Metadata: helm.ChartMetadata{Name: "app", Dependencies: []helm.Dependency{
			{Name: "db", Version: "12.x", Repository: repo.URL, Enabled: true},
			{Name: "cache", Version: "^3.0.0", Repository: repo.URL, Enabled: true},
		}},
		Lock: &helm.ChartLock{Dependencies: []helm.Dependency{{Name: "cache", Version: "3.0.0", Repository: repo.URL}}},
	}}

	// The preview resolves db's range; cache comes at the lock's version.
	charts, versions, _, err := s.fullRenderSubcharts(t.Context(), latest, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(charts) != 2 || charts[0].Metadata.Version != "12.5.1" || charts[1].Metadata.Version != "3.0.0" {
		t.Fatalf("charts %v", charts)
	}
	if !versions[0].FromRange || versions[0].Range != "12.x" || versions[1].FromRange || versions[1].Source != "repo" {
		t.Fatalf("versions %+v", versions)
	}

	// The run takes the confirmed version only.
	if _, _, _, err := s.fullRenderSubcharts(t.Context(), latest, map[string]string{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("unconfirmed: %v", err)
	}
	if _, _, _, err := s.fullRenderSubcharts(t.Context(), latest, map[string]string{"db": "13.0.0"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("out of range: %v", err)
	}
	charts, _, _, err = s.fullRenderSubcharts(t.Context(), latest, map[string]string{"db": "12.1.0"})
	if err != nil || charts[0].Metadata.Version != "12.1.0" {
		t.Fatalf("confirmed: %v %v", charts, err)
	}

	// The version the cluster runs comes before the newest: no confirmation,
	// and the release's merged defaults are that version's.
	latest.Manifest = "---\n# Source: app/charts/db/templates/sts.yaml\napiVersion: apps/v1\nkind: StatefulSet\nmetadata:\n  name: db\n  labels:\n    helm.sh/chart: db-12.1.0\n"
	charts, versions, _, err = s.fullRenderSubcharts(t.Context(), latest, map[string]string{})
	if err != nil || charts[0].Metadata.Version != "12.1.0" || versions[0].FromRange || versions[0].InstalledVersion != "12.1.0" {
		t.Fatalf("installed: %v %+v %v", charts, versions, err)
	}

	// A repository no source names rules the full render out on a server.
	latest.Chart.Metadata.Dependencies[0].Repository = "https://charts.elsewhere.example"
	if _, _, reason := s.fullRenderPlan(latest); !strings.Contains(reason, "not a configured chart source") {
		t.Fatalf("reason %q", reason)
	}
	s.sources.server = nil
	if _, _, reason := s.fullRenderPlan(latest); !strings.Contains(reason, "no chart sources are configured") {
		t.Fatalf("reason %q", reason)
	}
}
