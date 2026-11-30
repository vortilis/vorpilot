// repository_test.go pins which source a dependency's repository names (by
// address, by name, an OCI path below a source; Desktop's anonymous fallback)
// and the version a range resolves to.
package sources

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRepositorySource(t *testing.T) {
	list := []Source{
		{Name: "bitnami", Kind: KindOCI, URL: "oci://registry-1.docker.io/bitnamicharts", Username: "u"},
		{Name: "jetstack", Kind: KindHTTP, URL: "https://Charts.Jetstack.io/"},
	}
	for repository, want := range map[string]string{
		"https://charts.jetstack.io": "jetstack",
		"@jetstack":                  "jetstack",
		"alias:bitnami":              "bitnami",
		"oci://registry-1.docker.io/bitnamicharts":     "bitnami",
		"oci://registry-1.docker.io/bitnamicharts/sub": "bitnami",
	} {
		got, ok := RepositorySource(list, repository, false)
		if !ok || got.Name != want {
			t.Errorf("%s: %+v %v", repository, got, ok)
		}
	}
	if got, _ := RepositorySource(list, "oci://registry-1.docker.io/bitnamicharts/sub", false); got.URL != "oci://registry-1.docker.io/bitnamicharts/sub" || got.Username != "u" {
		t.Errorf("OCI below a source keeps its path and credentials: %+v", got)
	}
	for _, repository := range []string{"https://evil.example.org", "oci://registry-1.docker.io/other", "@nope", "file://../db", ""} {
		if _, ok := RepositorySource(list, repository, false); ok {
			t.Errorf("%s accepted on a server", repository)
		}
	}
	got, ok := RepositorySource(list, "https://charts.example.com/stable", true)
	if !ok || got.Kind != KindHTTP || got.URL != "https://charts.example.com/stable" || got.Username != "" {
		t.Errorf("Desktop fallback: %+v %v", got, ok)
	}
	if _, ok := RepositorySource(list, "file://../db", true); ok {
		t.Error("Desktop fetches no file:// repository")
	}
}

func TestResolve(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("entries:\n  db:\n  - version: 13.0.0\n  - version: 12.5.1\n  - version: 12.6.0-rc.1\n  - version: 12.1.0\n"))
	}))
	defer server.Close()
	source := Source{Name: "repo", Kind: KindHTTP, URL: server.URL, AllowInternal: true}
	f := testFetcher(SourcesGuard([]Source{source}), Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20}, "127.0.0.1")
	if got, err := f.Resolve(t.Context(), source, "db", "12.x"); err != nil || got != "12.5.1" {
		t.Fatalf("12.x: %q %v", got, err)
	}
	if _, err := f.Resolve(t.Context(), source, "db", "^14.0.0"); err == nil {
		t.Fatal("no version in range resolved")
	}
	if !InRange("12.5.1", "12.x") || InRange("13.0.0", "12.x") || InRange("x", "12.x") {
		t.Fatal("InRange")
	}
}
