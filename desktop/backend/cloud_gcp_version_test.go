// cloud_gcp_version_test.go - the gcloud versions the wizard needs: reading
// a version, the two bounds (--location in 428.0.0, --dns-endpoint in
// 496.0.0), the first step's warning and readiness, the update hint by how
// gcloud was installed, a listed cluster that needs a newer gcloud marked,
// its write refused before gcloud runs, and the version read once when the
// first step never ran, again once it is old, a failed read kept too.
package backend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGcloudMajor(t *testing.T) {
	for version, want := range map[string]int{"590.0.0": 590, " 428.1.2 ": 428, "496": 496} {
		if got, ok := gcloudMajor(version); !ok || got != want {
			t.Errorf("%q: got %d, %v", version, got, ok)
		}
	}
	for _, version := range []string{"", "abc", "0.1.0", "-1.0.0"} {
		if _, ok := gcloudMajor(version); ok {
			t.Errorf("%q read as a version", version)
		}
	}
}

func TestNeedsNewerGcloud(t *testing.T) {
	cases := []struct {
		version string
		dns     bool
		want    string
	}{
		{"427.0.0", false, "428.0.0"},
		{"427.0.0", true, "428.0.0"},
		{"428.0.0", false, ""},
		{"495.0.0", true, "496.0.0"},
		{"496.0.0", true, ""},
		{"590.0.0", true, ""},
		{"", true, ""},
		{"unreadable", true, ""},
	}
	for _, c := range cases {
		if got := needsNewerGcloud(c.version, c.dns); got != c.want {
			t.Errorf("%q dns=%v: got %q, want %q", c.version, c.dns, got, c.want)
		}
	}
}

func TestGcloudVersionWarning(t *testing.T) {
	g := &gcpCloud{lookPath: func(string) (string, error) { return "", errors.New("not found") }}
	if warning, usable := g.versionWarning("590.0.0"); warning != "" || !usable {
		t.Errorf("590: %q, %v", warning, usable)
	}
	if warning, usable := g.versionWarning("450.0.0"); !usable || !strings.Contains(warning, "DNS endpoint") || !strings.Contains(warning, "496.0.0") {
		t.Errorf("450: %q, %v", warning, usable)
	}
	if warning, usable := g.versionWarning("400.0.0"); usable || !strings.Contains(warning, "428.0.0") || !strings.Contains(warning, "gcloud components update") {
		t.Errorf("400: %q, %v", warning, usable)
	}
}

func TestGcloudUpdateHint(t *testing.T) {
	cask := filepath.Join(t.TempDir(), "Caskroom", "gcloud-cli", "590.0.0", "google-cloud-sdk", "bin", "gcloud")
	if err := os.MkdirAll(filepath.Dir(cask), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cask, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	brew := &gcpCloud{lookPath: func(string) (string, error) { return cask, nil }}
	if got := brew.updateHint(); got != "brew upgrade --cask gcloud-cli" {
		t.Errorf("cask: %q", got)
	}
	for path, want := range map[string]string{
		"/opt/google-cloud-sdk/bin/gcloud":                  "gcloud components update",
		"/usr/lib/google-cloud-sdk/bin/gcloud":              "your system's package manager (package google-cloud-cli)",
		"/snap/google-cloud-cli/current/bin/gcloud":         "snap refresh google-cloud-cli",
		"/usr/local/Cellar/something/1.0/bin/gcloud":        "gcloud components update",
		"/home/u/google-cloud-sdk/bin/gcloud":               "gcloud components update",
		"/usr/lib64/google-cloud-sdk/bin/gcloud":            "your system's package manager (package google-cloud-cli)",
		"/var/lib/snapd/snap/google-cloud-cli/1/bin/gcloud": "snap refresh google-cloud-cli",
	} {
		g := &gcpCloud{lookPath: func(string) (string, error) { return path, nil }}
		if got := g.updateHint(); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}

func TestGcloudVersionReadAgainOnceOld(t *testing.T) {
	script := newCLIScript(t)
	script.on([]string{"--version"}, ok("Google Cloud SDK 500.0.0\n"))
	g := currentGCP()
	if got := g.gcloudVersion(context.Background(), script.call); got != "590.0.0" || len(script.calls) != 0 {
		t.Errorf("a fresh read: %q after %d calls", got, len(script.calls))
	}
	g.versionAt = time.Now().Add(-gcloudVersionTTL - time.Second)
	if got := g.gcloudVersion(context.Background(), script.call); got != "500.0.0" || len(script.calls) != 1 {
		t.Errorf("an old read: %q after %d calls", got, len(script.calls))
	}
	failing := newGCPCloud()
	refused := func(context.Context, cloudCall) (cloudResult, error) { return cloudResult{}, errCloudNotInstalled }
	_ = failing.gcloudVersion(context.Background(), refused)
	if failing.versionAt.IsZero() {
		t.Error("a failed read is read again on every call")
	}
}

func TestGCP_InfoOldGcloudIsNotReady(t *testing.T) {
	for version, ready := range map[string]bool{"400.0.0": false, "450.0.0": true} {
		script := newCLIScript(t)
		script.on([]string{"--version"}, ok("Google Cloud SDK "+version+"\ngke-gcloud-auth-plugin 0.5.10\n"))
		g := &gcpCloud{lookPath: func(name string) (string, error) { return "/usr/local/bin/" + name, nil }}
		info := g.info(context.Background(), script.call)
		if info.Ready != ready || info.Tools[0].Warning == "" {
			t.Errorf("%s: ready %v, warning %q", version, info.Ready, info.Tools[0].Warning)
		}
	}
}

// gkeDNSClusterList is a cluster reached by its IP and one by its DNS endpoint.
const gkeDNSClusterList = `[
  {"name": "main", "location": "europe-west1", "endpoint": "34.1.2.3", "status": "RUNNING"},
  {"name": "dns", "location": "europe-west1", "endpoint": "10.0.0.2", "status": "RUNNING",
   "controlPlaneEndpointsConfig": {"dnsEndpointConfig": {"endpoint": "gke-1.europe-west1.gke.goog", "allowExternalTraffic": true},
     "ipEndpointsConfig": {"enabled": false}}}
]`

func TestGCP_ClustersNeedingANewerGcloud(t *testing.T) {
	script := newCLIScript(t)
	script.on([]string{"--version"}, ok("Google Cloud SDK 450.0.0\n"))
	script.on([]string{"container", "clusters", "list", "--project=demo-project", "--account=ann@example.com", gkeClusterFormat}, ok(gkeDNSClusterList))
	g := newGCPCloud()
	clusters, err := g.clusters(context.Background(), script.call, "ann@example.com", "demo-project")
	if err != nil {
		t.Fatal(err)
	}
	dns := 0
	for _, c := range clusters {
		want := ""
		if usesDNSEndpoint(c.Server) {
			want, dns = "gcloud 496.0.0", dns+1
		}
		if c.NeedsNewerTool != want {
			t.Errorf("%s (%s): NeedsNewerTool %q, want %q", c.Name, c.Server, c.NeedsNewerTool, want)
		}
	}
	if dns != 1 {
		t.Fatalf("%d clusters reached by their DNS endpoint, want 1", dns)
	}
	// The version is read once; the write refuses before gcloud runs.
	dnsCluster := CloudCluster{Name: "main", Region: "europe-west1", Scope: "demo-project", Identity: "ann@example.com", Server: "https://gke-1.europe-west1.gke.goog"}
	if err := g.credentials(context.Background(), script.call, dnsCluster, filepath.Join(t.TempDir(), "entry")); err == nil || !strings.Contains(err.Error(), "496.0.0") {
		t.Errorf("err = %v", err)
	}
	versions := 0
	for _, c := range script.calls {
		if len(c.Args) == 1 && c.Args[0] == "--version" {
			versions++
		}
	}
	if versions != 1 || len(script.calls) != 2 {
		t.Errorf("calls = %+v", script.calls)
	}
}
