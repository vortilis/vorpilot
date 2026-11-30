// artifacthub_test.go pins the catalog client against a fake API: the search
// query and its answer, a package's details with its versions newest first and
// a name that could move within the API refused, its values and schema (empty or missing read as none), an
// archive downloaded with its own digest and refused when it holds another chart, and the public
// guard refusing an internal address before any request.
package sources

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func fakeArtifactHub(t *testing.T, archive []byte) (*ArtifactHub, *httptest.Server) {
	t.Helper()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/v1/packages/search":
			q := r.URL.Query()
			if q.Get("ts_query_web") != "ingress nginx" || q.Get("kind") != "0" || q.Get("limit") != "5" {
				t.Errorf("search query %v", q)
			}
			_, _ = w.Write([]byte(`{"packages":[{"package_id":"p1","name":"ingress-nginx","version":"4.11.0","app_version":"1.11.0",
				"description":"Ingress controller","signed":true,"repository":{"name":"ingress-nginx","url":"https://kubernetes.github.io/ingress-nginx",
				"verified_publisher":true,"official":true}}]}`))
		case "/api/v1/packages/helm/my-repo/web":
			_, _ = w.Write([]byte(`{"package_id":"p2","name":"web","version":"1.2.0","readme":"# web","home_url":"https://example.com",
				"content_url":"` + server.URL + `/charts/web-1.2.0.tgz","data":{"kubeVersion":">=1.25.0-0"},
				"repository":{"name":"my-repo","url":"https://charts.example.com"},
				"available_versions":[{"version":"1.0.0"},{"version":"1.2.0"},{"version":"1.10.0-rc.1"},{"version":"1.1.0"}]}`))
		case "/api/v1/packages/p2/1.2.0/values":
			_, _ = w.Write([]byte("replicas: 2\n"))
		case "/api/v1/packages/p2/1.2.0/values-schema":
			_, _ = w.Write([]byte(" {} "))
		case "/charts/web-1.2.0.tgz":
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	limits := Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20, MaxChartBytes: 1 << 20, MaxRedirects: 3}
	return newArtifactHub(server.URL+"/api/v1", newHTTPClient(OpenGuard(), limits, fakeResolve("127.0.0.1")), limits), server
}

func TestArtifactHubSearchAndPackage(t *testing.T) {
	hub, _ := fakeArtifactHub(t, nil)
	found, err := hub.Search(t.Context(), "ingress nginx", 5)
	if err != nil {
		t.Fatal(err)
	}
	want := ArtifactHubPackage{ID: "p1", Repository: "ingress-nginx", RepositoryURL: "https://kubernetes.github.io/ingress-nginx",
		Name: "ingress-nginx", Version: "4.11.0", AppVersion: "1.11.0", Description: "Ingress controller", Signed: true,
		Official: true, VerifiedPublisher: true}
	if len(found) != 1 || found[0] != want {
		t.Fatalf("search: %+v", found)
	}

	details, err := hub.Package(t.Context(), "my-repo", "web", "")
	if err != nil {
		t.Fatal(err)
	}
	if details.ID != "p2" || details.Readme != "# web" || details.KubeVersion != ">=1.25.0-0" || details.Home != "https://example.com" {
		t.Fatalf("details: %+v", details)
	}
	if got := strings.Join(details.Versions, " "); got != "1.10.0-rc.1 1.2.0 1.1.0 1.0.0" {
		t.Fatalf("versions newest first: %s", got)
	}
	if values, err := hub.Values(t.Context(), "p2", "1.2.0"); err != nil || values != "replicas: 2\n" {
		t.Fatalf("values %q %v", values, err)
	}
	if schema, err := hub.Schema(t.Context(), "p2", "1.2.0"); err != nil || schema != "" {
		t.Fatalf("an empty schema is none: %q %v", schema, err)
	}
	if values, err := hub.Values(t.Context(), "p2", "9.9.9"); err != nil || values != "" {
		t.Fatalf("no values (404) is none: %q %v", values, err)
	}
	for _, bad := range [][2]string{{"..", "web"}, {"my", ".."}, {"a/b", "web"}, {"", "web"}} {
		if _, err := hub.Package(t.Context(), bad[0], bad[1], ""); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	var status *StatusError
	if _, err := hub.Package(t.Context(), "my-repo", "absent", ""); !errors.As(err, &status) || status.Code != http.StatusNotFound {
		t.Fatalf("a missing package: %v", err)
	}
}

func TestArtifactHubDownload(t *testing.T) {
	archive := packChart(t, "web", "1.2.0")
	hub, _ := fakeArtifactHub(t, archive)
	details, err := hub.Package(t.Context(), "my-repo", "web", "")
	if err != nil {
		t.Fatal(err)
	}
	loaded, digest, err := hub.Download(t.Context(), details)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archive)
	if loaded.Metadata.Name != "web" || digest != "sha256:"+hex.EncodeToString(sum[:]) {
		t.Fatalf("chart %s digest %s", loaded.Metadata.Name, digest)
	}

	other := details
	other.Version = "1.0.0"
	if _, _, err := hub.Download(t.Context(), other); err == nil || !strings.Contains(err.Error(), "holds another chart") {
		t.Fatalf("an archive of another version: %v", err)
	}
	for _, content := range []string{"oci://registry.example.com", "oci://registry.example.com/charts/web", "ftp://x/web.tgz", ""} {
		bad := details
		bad.ContentURL = content
		if _, _, err := hub.Download(t.Context(), bad); err == nil {
			t.Fatalf("content %q accepted", content)
		}
	}
}

func TestArtifactHubPublicGuardRefusesInternal(t *testing.T) {
	_, server := fakeArtifactHub(t, nil)
	limits := Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20, MaxChartBytes: 1 << 20, MaxRedirects: 3}
	hub := newArtifactHub(server.URL+"/api/v1", newHTTPClient(PublicGuard(), limits, fakeResolve("127.0.0.1")), limits)
	if _, err := hub.Search(t.Context(), "ingress nginx", 5); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("an internal address: %v", err)
	}
	meta := newArtifactHub(server.URL+"/api/v1", newHTTPClient(PublicGuard(), limits, fakeResolve("169.254.169.254")), limits)
	if _, err := meta.Search(t.Context(), "ingress nginx", 5); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("a metadata address: %v", err)
	}
}
