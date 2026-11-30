// helm_sources_test.go covers the sources RPCs against a local chart
// repository: no sources means no lookup, the newest version above the
// installed one per chart, the versions list with its "newer" marks, a
// source that fails reported without hiding the others, a tie decided by the
// sources' order, another project's chart of the same name left out, an
// extension's sources after the list, and Desktop's Helm repositories with the
// app's own list.
package service

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/helm/sources"
)

const testIndex = `apiVersion: v1
entries:
  web:
  - version: 1.3.0
    appVersion: "3"
  - version: 1.2.0
  - version: 1.1.0
`

func serviceWithSources(t *testing.T, list []sources.Source) *HelmService {
	t.Helper()
	limits := sources.Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20, MaxRedirects: 5}
	s := NewHelmService(nil, nil, nil)
	s.sources = &helmSources{server: list, concurrency: 4,
		fetcher: newFetcher(sources.SourcesGuard(list), limits, sources.NewIndexCache(time.Minute, time.Minute, 1<<20))}
	return s
}

func TestHelmChartUpdatesAndVersions(t *testing.T) {
	repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(testIndex)) }))
	defer repo.Close()
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer broken.Close()
	s := serviceWithSources(t, []sources.Source{
		{Name: "local", Kind: sources.KindHTTP, URL: repo.URL, AllowInternal: true},
		{Name: "private", Kind: sources.KindHTTP, URL: broken.URL, AllowInternal: true},
	})

	updates, err := s.GetHelmChartUpdates(t.Context(), &pbv1.GetHelmChartUpdatesRequest{Charts: []*pbv1.HelmChartRef{
		{Name: "web", Version: "1.1.0"}, {Name: "web", Version: "1.3.0"}, {Name: "db", Version: "1.0.0"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if u := updates.Updates[0]; u.Source != "local" || u.Latest != "1.3.0" || u.LatestAppVersion != "3" || u.NewerCount != 2 {
		t.Fatalf("outdated: %+v", u)
	}
	if u := updates.Updates[1]; u.Source != "local" || u.Latest != "" {
		t.Fatalf("up to date: %+v", u)
	}
	if u := updates.Updates[2]; u.Source != "" {
		t.Fatalf("unknown chart: %+v", u)
	}
	if len(updates.Errors) != 1 || updates.Errors[0][:8] != "private:" {
		t.Fatalf("errors %v", updates.Errors)
	}

	versions, err := s.GetHelmChartVersions(t.Context(), &pbv1.GetHelmChartVersionsRequest{Chart: "web", CurrentVersion: "1.2.0"})
	if err != nil {
		t.Fatal(err)
	}
	if len(versions.Sources) != 2 || versions.Sources[0].Source != "local" || versions.Sources[1].Error == "" {
		t.Fatalf("sources %+v", versions.Sources)
	}
	got := versions.Sources[0].Versions
	if len(got) != 3 || !got[0].Newer || got[1].Newer || got[2].Newer {
		t.Fatalf("versions %+v", got)
	}
}

func TestHelmChartUpdatesPicksTheFirstSourceOnATie(t *testing.T) {
	repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(testIndex)) }))
	defer repo.Close()
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(testIndex)) }))
	defer mirror.Close()
	s := serviceWithSources(t, []sources.Source{
		{Name: "alpha", Kind: sources.KindHTTP, URL: repo.URL, AllowInternal: true},
		{Name: "beta", Kind: sources.KindHTTP, URL: mirror.URL, AllowInternal: true},
	})
	// Both hold the same versions: the answer must not depend on which lookup ends first.
	for i := 0; i < 20; i++ {
		updates, err := s.GetHelmChartUpdates(t.Context(), &pbv1.GetHelmChartUpdatesRequest{Charts: []*pbv1.HelmChartRef{{Name: "web", Version: "1.3.0"}}})
		if err != nil {
			t.Fatal(err)
		}
		if u := updates.Updates[0]; u.Source != "alpha" || !u.Ambiguous {
			t.Fatalf("run %d: %+v", i, u)
		}
	}
}

func TestDesktopSourcesAddTheAppsOwn(t *testing.T) {
	dir := t.TempDir()
	repos := filepath.Join(dir, "repositories.yaml")
	if err := os.WriteFile(repos, []byte("apiVersion: \"\"\nrepositories:\n- name: jetstack\n  url: https://charts.jetstack.io\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HELM_REPOSITORY_CONFIG", repos)
	app := filepath.Join(dir, "helm-sources.json")
	if err := sources.SaveAppSources(app, []sources.Source{
		{Name: "jetstack", Kind: sources.KindHTTP, URL: "https://elsewhere.example.com"}, // a Helm repository's name: left out
		{Name: "registry", Kind: sources.KindOCI, URL: "oci://registry.example.com/charts"},
	}); err != nil {
		t.Fatal(err)
	}
	s := NewHelmService(nil, nil, nil)
	s.sources = &helmSources{desktop: true, appFile: app}
	list, err := s.ListHelmSources(t.Context(), &pbv1.ListHelmSourcesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Sources) != 2 || list.Sources[0].Url != "https://charts.jetstack.io" || list.Sources[0].Origin != "helm" ||
		list.Sources[1].Name != "registry" || list.Sources[1].Origin != sources.OriginApp {
		t.Fatalf("%+v", list.Sources)
	}
}

func TestAnExtensionAddsSourcesAfterTheList(t *testing.T) {
	added := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(testIndex)) }))
	defer added.Close()
	// The listed source is never asked (.invalid resolves nowhere, no outbound
	// request); the added one answers.
	s := NewHelmService(nil, nil, nil, WithHelmSources(config.HelmConfig{
		Sources:       `[{"name":"listed","kind":"http","url":"https://charts.example.invalid"}]`,
		SourceTimeout: 2 * time.Second, IndexTTL: time.Minute, SourceErrorTTL: time.Minute,
		IndexCacheMiB: 1, MaxIndexMiB: 1, MaxChartMiB: 1, SourceConcurrency: 2, MaxRedirects: 5, CredentialsTTL: time.Minute,
	}, false, nil))
	more := []sources.Source{
		{Name: "listed", Kind: sources.KindHTTP, URL: "https://elsewhere.example.com", Origin: "extension"}, // the list's name wins
		{Name: "added", Kind: sources.KindHTTP, URL: added.URL, AllowInternal: true, Origin: "extension"},
	}
	s.AddHelmSources(func() []sources.Source { return more })
	list, err := s.ListHelmSources(t.Context(), &pbv1.ListHelmSourcesRequest{})
	if err != nil || len(list.Sources) != 2 || list.Sources[0].Url != "https://charts.example.invalid" || list.Sources[1].Origin != "extension" {
		t.Fatalf("%+v %v", list, err)
	}
	// The added source's host is reachable at once: the guard reads the list.
	versions, err := s.GetHelmChartVersions(t.Context(), &pbv1.GetHelmChartVersionsRequest{Chart: "web", CurrentVersion: "1.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range versions.Sources {
		if entry.Source == "added" {
			found = true
			if entry.Error != "" || len(entry.Versions) == 0 {
				t.Fatalf("added source: %+v", entry)
			}
		}
	}
	if !found {
		t.Fatalf("the added source was not asked: %+v", versions.Sources)
	}
}

const projectIndex = `apiVersion: v1
entries:
  web:
  - version: 1.3.0
    home: https://web.example.org
  - version: 1.1.0
    home: https://web.example.org
`

func TestAnotherProjectsChartIsNotTakenForTheInstalledOne(t *testing.T) {
	mine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(projectIndex)) }))
	defer mine.Close()
	theirs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.ReplaceAll(projectIndex, "web.example.org", "other.example.org")))
	}))
	defer theirs.Close()
	s := serviceWithSources(t, []sources.Source{
		{Name: "theirs", Kind: sources.KindHTTP, URL: theirs.URL, AllowInternal: true},
		{Name: "mine", Kind: sources.KindHTTP, URL: mine.URL, AllowInternal: true},
	})
	updates, err := s.GetHelmChartUpdates(t.Context(), &pbv1.GetHelmChartUpdatesRequest{Charts: []*pbv1.HelmChartRef{
		{Name: "web", Version: "1.1.0", Home: "https://web.example.org/"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if u := updates.Updates[0]; u.Source != "mine" || u.Latest != "1.3.0" || u.Ambiguous {
		t.Fatalf("the foreign source was taken: %+v", u)
	}
	versions, err := s.GetHelmChartVersions(t.Context(), &pbv1.GetHelmChartVersionsRequest{Chart: "web", CurrentVersion: "1.1.0", Home: "https://web.example.org"})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range versions.Sources {
		if entry.Foreign != (entry.Source == "theirs") {
			t.Fatalf("foreign marks: %+v", versions.Sources)
		}
	}
}

func TestHelmSourcesNoneMeansNoLookup(t *testing.T) {
	s := serviceWithSources(t, nil)
	list, err := s.ListHelmSources(t.Context(), &pbv1.ListHelmSourcesRequest{})
	if err != nil || list.OutboundEnabled || len(list.Sources) != 0 {
		t.Fatalf("%+v %v", list, err)
	}
	updates, err := s.GetHelmChartUpdates(t.Context(), &pbv1.GetHelmChartUpdatesRequest{Charts: []*pbv1.HelmChartRef{{Name: "web", Version: "1"}}})
	if err != nil || len(updates.Updates) != 1 || updates.Updates[0].Source != "" {
		t.Fatalf("%+v %v", updates, err)
	}
	many := make([]*pbv1.HelmChartRef, maxChartsPerUpdate+1)
	for i := range many {
		many[i] = &pbv1.HelmChartRef{Name: "c"}
	}
	if _, err := s.GetHelmChartUpdates(t.Context(), &pbv1.GetHelmChartUpdatesRequest{Charts: many}); err == nil {
		t.Fatal("too many charts accepted")
	}
}
