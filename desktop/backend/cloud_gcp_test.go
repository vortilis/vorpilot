// cloud_gcp_test.go — the Google Cloud provider over a scripted gcloud
// (synthetic accounts, projects and clusters, shaped as gcloud 590 prints them):
//   - tools: the plugin in PATH, only in the gcloud installation (usable,
//     with a warning naming the versioned path and the Homebrew fix), missing;
//   - identities: people first, service accounts after, the default from the
//     shell's configuration, the active configuration's notes;
//   - sign-in check: every sign-in text gcloud prints; a refusal of access is
//     signed in;
//   - error classes: API off, access denied, not found, other, in both of
//     gcloud's ways of printing a refusal; one line quoted, cut by characters;
//   - a credential store found locked: one more run, not two;
//   - projects with the configurations' own;
//   - the address an entry gets and whether it is private, for every
//     combination of IP and DNS endpoints; a cluster not ready; its CA;
//   - an incomplete list keeps its clusters;
//   - whether a cluster is still there: not found only on a 404, asked in its
//     project; another project asks nothing;
//   - get-credentials: arguments, environment, --dns-endpoint, one retry on a
//     locked store from an empty file, a name refused before any call;
//   - sign-in: a person's account only, and only one that is not a flag;
//   - the pin: --account, and the configuration directory when not the default;
//   - a get-credentials entry pinned and checked as the wizard writes it.
package backend

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// cliScript answers a CLI's calls by their arguments, in order (the last
// answer repeats); a call it was not given fails the test. The AWS tests use
// it too.
type cliScript struct {
	t       *testing.T
	mu      sync.Mutex
	answers map[string][]cloudResult
	calls   []cloudCall
}

func newCLIScript(t *testing.T) *cliScript {
	return &cliScript{t: t, answers: map[string][]cloudResult{}}
}

func (s *cliScript) on(args []string, results ...cloudResult) {
	s.answers[strings.Join(args, " ")] = results
}

func (s *cliScript) call(_ context.Context, c cloudCall) (cloudResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, c)
	key := strings.Join(c.Args, " ")
	answers := s.answers[key]
	if len(answers) == 0 {
		s.t.Errorf("unexpected call: %s %s", c.Tool, key)
		return cloudResult{ExitCode: 1}, nil
	}
	if len(answers) > 1 {
		s.answers[key] = answers[1:]
	}
	return answers[0], nil
}

func ok(stdout string) cloudResult { return cloudResult{Stdout: []byte(stdout)} }

func fail(stderr string) cloudResult { return cloudResult{Stderr: stderr, ExitCode: 1} }

const gcloudVersions = `Google Cloud SDK 590.0.0
bq 2.1.40
core 2026.10.16
gke-gcloud-auth-plugin 0.5.20
Updates are available for some Google Cloud CLI components.  To install them,
please run:
  $ gcloud components update
`

func TestGCP_Info(t *testing.T) {
	caskBin := filepath.Join(t.TempDir(), "Caskroom", "gcloud-cli", "590.0.0", "google-cloud-sdk", "bin")
	if err := os.MkdirAll(caskBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(caskBin, "gcloud"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "gcloud")
	if err := os.Symlink(filepath.Join(caskBin, "gcloud"), link); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		versions     string
		pluginInPath bool
		found, ready bool
		warning      []string
	}{
		"plugin in PATH": {versions: gcloudVersions, pluginInPath: true, found: true, ready: true},
		"plugin only in the cask": {
			versions: gcloudVersions, found: true, ready: true,
			warning: []string{"not in the app's PATH", "gcloud's version", "path.zsh.inc"},
		},
		"plugin missing": {versions: "Google Cloud SDK 590.0.0\ncore 2026.10.16\n"},
	} {
		t.Run(name, func(t *testing.T) {
			script := newCLIScript(t)
			script.on([]string{"--version"}, ok(tc.versions))
			g := &gcpCloud{lookPath: func(tool string) (string, error) {
				if tool == gcloudTool {
					return link, nil
				}
				if tc.pluginInPath {
					return "/usr/local/bin/" + tool, nil
				}
				return "", errors.New("not found")
			}}
			info := g.info(context.Background(), script.call)
			sdk, plugin := info.Tools[0], info.Tools[1]
			if !sdk.Found || sdk.Version != "590.0.0" || plugin.Found != tc.found || info.Ready != tc.ready {
				t.Fatalf("info = %+v", info)
			}
			for _, want := range tc.warning {
				if !strings.Contains(plugin.Warning, want) {
					t.Errorf("warning %q lacks %q", plugin.Warning, want)
				}
			}
			if len(tc.warning) == 0 && plugin.Warning != "" {
				t.Errorf("warning = %q", plugin.Warning)
			}
		})
	}
}

func TestGCP_InfoWithoutGcloud(t *testing.T) {
	g := &gcpCloud{lookPath: func(string) (string, error) { return "", errors.New("not found") }}
	call := func(context.Context, cloudCall) (cloudResult, error) { return cloudResult{}, errCloudNotInstalled }
	info := g.info(context.Background(), call)
	if info.Ready || info.Tools[0].Found || info.Tools[1].Found || info.Tools[0].Hint == "" {
		t.Fatalf("info = %+v", info)
	}
}

const gcloudAccounts = `[
  {"account": "ann@example.com", "status": "ACTIVE"},
  {"account": "ci@demo-project.iam.gserviceaccount.com", "status": ""},
  {"account": "bob@example.com", "status": ""}
]`

const gcloudConfigurations = `[
  {"is_active": true, "name": "default", "properties": {
    "core": {"account": "ann@example.com", "project": "demo-project"},
    "auth": {"impersonate_service_account": "deployer@demo-project.iam.gserviceaccount.com"}}},
  {"is_active": false, "name": "work", "properties": {
    "core": {"account": "carol@example.com", "project": "work-project"},
    "proxy": {"type": "http"}}}
]`

// currentGCP is the provider with a gcloud whose version was read already
// and has every flag (cloud_gcp_version.go): its calls are the script's own.
func currentGCP() *gcpCloud {
	g := newGCPCloud()
	g.sdkVersion, g.versionAt = "590.0.0", time.Now()
	return g
}

func TestGCP_Identities(t *testing.T) {
	script := newCLIScript(t)
	script.on([]string{"auth", "list", "--format=json"}, ok(gcloudAccounts))
	script.on([]string{"config", "configurations", "list", gcloudConfigFormat}, ok(gcloudConfigurations))
	g := newGCPCloud()
	listed, err := g.identities(context.Background(), script.call, map[string]string{"CLOUDSDK_ACTIVE_CONFIG_NAME": "work"})
	if err != nil {
		t.Fatal(err)
	}
	identities := listed.Identities
	if listed.Notes != nil {
		t.Errorf("notes = %q: gcloud has none to give", listed.Notes)
	}
	var got []string
	for _, id := range identities {
		mark := ""
		if id.Default {
			mark = "*"
		}
		got = append(got, id.Kind+":"+id.ID+mark)
	}
	want := []string{"user:ann@example.com", "user:bob@example.com", "user:carol@example.com*", "service:ci@demo-project.iam.gserviceaccount.com"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("identities = %q, want %q", got, want)
	}
	if notes := identities[1].Notes; len(notes) != 1 || !strings.Contains(notes[0], "acts as deployer@") {
		t.Fatalf("notes = %q: the active configuration's impersonation, its proxy-less", notes)
	}
	again := gcpIdentities([]gcloudAccount{{Account: "ann@example.com", Status: "ACTIVE"}}, nil, "")
	if len(again) != 1 || !again[0].Default {
		t.Fatalf("without configurations the active account is the default: %+v", again)
	}
}

// signInStderr are the ways gcloud says the account must sign in again.
var signInStderr = map[string]string{
	"reauthentication": "ERROR: (gcloud.projects.list) There was a problem refreshing your current auth tokens: Reauthentication failed. cannot prompt during non-interactive execution.\nPlease run:\n\n  $ gcloud auth login\n\nto obtain new credentials.",
	"account tokens":   "ERROR: (gcloud.projects.list) There was a problem refreshing auth tokens for account ann@example.com: invalid_grant",
	"reauthenticating": "ERROR: (gcloud.projects.list) There was a problem reauthenticating the account.",
	"no credentials":   "ERROR: (gcloud.projects.list) Your current active account [ann@example.com] does not have any valid credentials",
	"service account":  "ERROR: (gcloud.projects.list) Please run:\n  $ gcloud auth activate-service-account --key-file=KEY",
}

func TestClassifyGcloud(t *testing.T) {
	for name, stderr := range signInStderr {
		if class, _ := classifyCloudError(classifyGcloud(stderr)); class != cloudClassSignIn {
			t.Errorf("%s: class %q, want sign-in", name, class)
		}
	}
	for _, tc := range []struct{ stderr, class, message string }{
		{
			"ERROR: (gcloud.container.clusters.list) ResponseError: code=403, message=Kubernetes Engine API has not been used in project 123 before or it is disabled.",
			cloudClassAPIDisabled, "Kubernetes Engine API has not been used in project 123 before or it is disabled.",
		},
		{
			`ERROR: (gcloud.container.clusters.list) ResponseError: code=403, message=Required "container.clusters.list" permission(s) for "projects/demo-project".`,
			cloudClassAccessDenied, `Required "container.clusters.list" permission(s) for "projects/demo-project".`,
		},
		{
			"ERROR: (gcloud.container.clusters.get-credentials) ResponseError: code=404, message=Not found: projects/demo-project/locations/x/clusters/y.",
			cloudClassNotFound, "Not found: projects/demo-project/locations/x/clusters/y.",
		},
		{
			"ERROR: (gcloud.projects.list) PERMISSION_DENIED: Cloud Resource Manager API has not been used in project 123 before or it is disabled.\n- '@type': type.googleapis.com/google.rpc.ErrorInfo\n  reason: SERVICE_DISABLED",
			cloudClassAPIDisabled, "PERMISSION_DENIED: Cloud Resource Manager API has not been used in project 123 before or it is disabled.",
		},
		{
			"ERROR: (gcloud.projects.list) PERMISSION_DENIED: The caller does not have permission",
			cloudClassAccessDenied, "PERMISSION_DENIED: The caller does not have permission",
		},
		{"ERROR: (gcloud.projects.describe) NOT_FOUND: Project not found", cloudClassNotFound, "NOT_FOUND: Project not found"},
		{"WARNING: noise\nERROR: (gcloud.container.clusters.list) Something odd happened", cloudClassFailed, "Something odd happened"},
		{"Traceback\nboom", cloudClassFailed, "boom"},
		{"", cloudClassFailed, "gcloud failed"},
	} {
		class, message := classifyCloudError(classifyGcloud(tc.stderr))
		if class != tc.class || message != tc.message {
			t.Errorf("classifyGcloud(%q) = %s, %q; want %s, %q", tc.stderr, class, message, tc.class, tc.message)
		}
	}
	long := "ERROR: (gcloud.x) " + strings.Repeat(string(rune(0xe9)), 1000) // an accented e: two bytes each
	_, message := classifyCloudError(classifyGcloud(long))
	if runes := []rune(message); len(runes) != cloudMessageLimit+1 || !utf8.ValidString(message) {
		t.Errorf("a long line is cut to %d characters, valid UTF-8 %v", len(runes), utf8.ValidString(message))
	}
}

func TestGCP_LockedStoreRetriedOnce(t *testing.T) {
	gcloudLockedPause = 0
	t.Cleanup(func() { gcloudLockedPause = 500 * time.Millisecond })
	args := []string{"container", "clusters", "list", "--project=demo-project", "--account=ann@example.com", gkeClusterFormat}
	script := newCLIScript(t)
	locked := fail("ERROR: (gcloud.container.clusters.list) database is locked")
	script.on(args, locked, ok("[]"))
	if _, err := currentGCP().clusters(context.Background(), script.call, "ann@example.com", "demo-project"); err != nil {
		t.Fatalf("a list after a locked store: %v", err)
	}
	script.on(args, locked, locked, ok("[]"))
	if _, err := currentGCP().clusters(context.Background(), script.call, "ann@example.com", "demo-project"); err == nil {
		t.Fatal("a store locked twice was tried a third time")
	}
}

func TestGCP_CheckSignIn(t *testing.T) {
	args := []string{"projects", "list", "--limit=1", "--account=ann@example.com", "--format=json(projectId)"}
	for name, tc := range map[string]struct {
		result cloudResult
		class  string
	}{
		"signed in":     {result: ok("[]")},
		"access denied": {result: fail("ERROR: (gcloud.projects.list) ResponseError: code=403, message=denied")},
		"sign in again": {result: fail(signInStderr["reauthentication"]), class: cloudClassSignIn},
		"other":         {result: fail("ERROR: (gcloud.projects.list) boom"), class: cloudClassFailed},
	} {
		t.Run(name, func(t *testing.T) {
			script := newCLIScript(t)
			script.on(args, tc.result)
			class, _ := classifyError(newGCPCloud().checkSignIn(context.Background(), script.call, "ann@example.com"))
			if class != tc.class {
				t.Fatalf("class = %q, want %q", class, tc.class)
			}
		})
	}
}

func TestGCP_Scopes(t *testing.T) {
	script := newCLIScript(t)
	script.on([]string{"projects", "list", "--account=carol@example.com", "--filter=lifecycleState:ACTIVE", gcloudProjectFormat},
		ok(`[{"projectId": "b-project", "name": "B"}, {"projectId": "a-project", "name": "a-project"}]`))
	script.on([]string{"config", "configurations", "list", gcloudConfigFormat}, ok(gcloudConfigurations))
	scopes, err := newGCPCloud().scopes(context.Background(), script.call, "carol@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []CloudScope{
		{ID: "a-project", Label: "a-project"},
		{ID: "b-project", Label: "b-project", Detail: "B"},
		{ID: "work-project", Label: "work-project", Detail: `from gcloud configuration "work"`},
	}
	if !reflect.DeepEqual(scopes, want) {
		t.Fatalf("scopes = %+v", scopes)
	}
	if script.calls[0].Kind != cloudCallScopes {
		t.Error("the projects list runs with the scopes' time")
	}
}

func TestGKEAddress(t *testing.T) {
	const dns = `"dnsEndpointConfig": {"endpoint": "gke-1.europe-west1.gke.goog", "allowExternalTraffic": %s}`
	for name, tc := range map[string]struct {
		json    string
		server  string
		private bool
	}{
		"no endpoint config": {`{"endpoint": "34.1.2.3"}`, "https://34.1.2.3", false},
		"public IP": {
			`{"endpoint": "34.1.2.3", "controlPlaneEndpointsConfig": {` + strings.Replace(dns, "%s", "false", 1) +
				`, "ipEndpointsConfig": {"enabled": true, "enablePublicEndpoint": true}}}`,
			"https://34.1.2.3", false,
		},
		"private endpoint, legacy field": {
			`{"endpoint": "10.0.0.2", "privateClusterConfig": {"enablePrivateEndpoint": true}}`, "https://10.0.0.2", true,
		},
		"public IP off, DNS closed": {
			`{"endpoint": "10.0.0.2", "controlPlaneEndpointsConfig": {` + strings.Replace(dns, "%s", "false", 1) +
				`, "ipEndpointsConfig": {"enabled": true, "enablePublicEndpoint": false}}}`,
			"https://10.0.0.2", true,
		},
		"public IP off, DNS open: the DNS endpoint": {
			`{"endpoint": "10.0.0.2", "controlPlaneEndpointsConfig": {` + strings.Replace(dns, "%s", "true", 1) +
				`, "ipEndpointsConfig": {"enabled": true, "enablePublicEndpoint": false}}}`,
			"https://gke-1.europe-west1.gke.goog", false,
		},
		"IP endpoints off, DNS open": {
			`{"endpoint": "10.0.0.2", "controlPlaneEndpointsConfig": {` + strings.Replace(dns, "%s", "true", 1) +
				`, "ipEndpointsConfig": {"enabled": false}}}`,
			"https://gke-1.europe-west1.gke.goog", false,
		},
		"IP endpoints off, DNS closed": {
			`{"controlPlaneEndpointsConfig": {` + strings.Replace(dns, "%s", "false", 1) + `, "ipEndpointsConfig": {"enabled": false}}}`,
			"https://gke-1.europe-west1.gke.goog", true,
		},
		"IP endpoints without enabled count as off": {
			`{"endpoint": "34.1.2.3", "controlPlaneEndpointsConfig": {` + strings.Replace(dns, "%s", "true", 1) + `, "ipEndpointsConfig": {}}}`,
			"https://gke-1.europe-west1.gke.goog", false,
		},
	} {
		var c gkeCluster
		if err := json.Unmarshal([]byte(tc.json), &c); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if server, private := c.address(); server != tc.server || private != tc.private {
			t.Errorf("%s: address = %q, private %v; want %q, %v", name, server, private, tc.server, tc.private)
		}
	}
}

const gkeClusterList = `[
  {"name": "main", "location": "europe-west1", "endpoint": "34.1.2.3", "status": "RUNNING", "currentMasterVersion": "1.33.5-gke.1000",
   "controlPlaneEndpointsConfig": {"dnsEndpointConfig": {"endpoint": "gke-1.europe-west1.gke.goog", "allowExternalTraffic": false},
     "ipEndpointsConfig": {"enabled": true, "enablePublicEndpoint": true}}},
  {"name": "fresh", "location": "us-central1-a", "status": "PROVISIONING"}
]`

func TestGCP_Clusters(t *testing.T) {
	script := newCLIScript(t)
	args := []string{"container", "clusters", "list", "--project=demo-project", "--account=ann@example.com", gkeClusterFormat}
	script.on(args, cloudResult{
		Stdout: []byte(gkeClusterList),
		Stderr: "WARNING: The following zones did not respond: us-east1-b. List results may be incomplete.\n",
	})
	clusters, err := currentGCP().clusters(context.Background(), script.call, "ann@example.com", "demo-project")
	class, message := classifyError(err)
	if class != cloudClassIncomplete || message != "The following zones did not respond: us-east1-b. List results may be incomplete." {
		t.Fatalf("err = %v", err)
	}
	want := CloudCluster{
		Provider: gcpProvider, Scope: "demo-project", Region: "europe-west1", Name: "main", Account: "demo-project",
		ID: "projects/demo-project/locations/europe-west1/clusters/main", Server: "https://34.1.2.3",
		Version: "1.33.5-gke.1000", Status: "RUNNING",
	}
	if len(clusters) != 2 || !reflect.DeepEqual(clusters[0], want) {
		t.Fatalf("clusters = %+v", clusters)
	}
	if !clusters[1].NotReady {
		t.Errorf("a provisioning cluster is ready: %+v", clusters[1])
	}
	if _, err := currentGCP().clusters(context.Background(), script.call, "ann@example.com", "--impersonate=x"); err == nil {
		t.Error("a project id that is a flag was listed")
	}
}

// TestGCP_Exists: a cluster is not found only when GKE says so (404), asked
// in its project with its account; an id of another project asks nothing.
func TestGCP_Exists(t *testing.T) {
	describe := func(name string) []string {
		return []string{
			"container", "clusters", "describe", name, "--location=europe-west1", "--project=demo-project",
			"--account=ann@example.com", "--format=json(name)",
		}
	}
	id := func(project, name string) string {
		return "projects/" + project + "/locations/europe-west1/clusters/" + name
	}
	script := newCLIScript(t)
	script.on(describe("main"), ok(`{"name": "main"}`))
	script.on(describe("gone"), fail("ERROR: (gcloud.container.clusters.describe) ResponseError: code=404, message=Not found: projects/demo-project/locations/europe-west1/clusters/gone.\n"))
	script.on(describe("denied"), fail("ERROR: (gcloud.container.clusters.describe) ResponseError: code=403, message=Required \"container.clusters.get\" permission(s).\n"))
	g := newGCPCloud()
	for _, tc := range []struct {
		name, scope, id string
		found, fails    bool
	}{
		{"there", "demo-project", id("demo-project", "main"), true, false},
		{"gone", "demo-project", id("demo-project", "gone"), false, false},
		{"denied", "demo-project", id("demo-project", "denied"), false, true},
		{"another project", "other-project", id("demo-project", "gone"), false, true},
		{"not an id", "demo-project", "main", false, true},
	} {
		found, err := g.exists(context.Background(), script.call, "ann@example.com", tc.scope, tc.id)
		if found != tc.found || (err != nil) != tc.fails {
			t.Errorf("%s: found %v, err %v", tc.name, found, err)
		}
	}
	if len(script.calls) != 3 {
		t.Errorf("%d calls: an id of another project asks GKE nothing", len(script.calls))
	}
}

func TestGCP_ClusterCA(t *testing.T) {
	var listed []gkeCluster
	if err := json.Unmarshal([]byte(`[{"name": "main", "location": "europe-west1", "endpoint": "34.1.2.3", "status": "RUNNING",
		"masterAuth": {"clusterCaCertificate": "Q0EK"}}]`), &listed); err != nil {
		t.Fatal(err)
	}
	if ca := listed[0].cluster("demo-project").CA; string(ca) != "CA\n" {
		t.Fatalf("CA = %q", ca)
	}
}

func TestGCP_Credentials(t *testing.T) {
	cluster := CloudCluster{Identity: "ann@example.com", Scope: "demo-project", Region: "europe-west1", Name: "main", Server: "https://34.1.2.3"}
	base := []string{"container", "clusters", "get-credentials", "main", "--location=europe-west1", "--project=demo-project", "--account=ann@example.com"}
	t.Run("IP endpoint", func(t *testing.T) {
		script := newCLIScript(t)
		script.on(base, ok(""))
		path := filepath.Join(t.TempDir(), "entry")
		if err := currentGCP().credentials(context.Background(), script.call, cluster, path); err != nil {
			t.Fatal(err)
		}
		c := script.calls[0]
		if c.Kubeconfig != path || c.Kind != cloudCallCredentials || !reflect.DeepEqual(c.Env, gkeCredentialsEnv) {
			t.Fatalf("call = %+v", c)
		}
	})
	t.Run("DNS endpoint", func(t *testing.T) {
		script := newCLIScript(t)
		script.on(append(append([]string{}, base...), "--dns-endpoint"), ok(""))
		dns := cluster
		dns.Server = "https://gke-1.europe-west1.gke.goog"
		if err := currentGCP().credentials(context.Background(), script.call, dns, filepath.Join(t.TempDir(), "entry")); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("locked store, once", func(t *testing.T) {
		gcloudLockedPause = 0
		t.Cleanup(func() { gcloudLockedPause = 500 * time.Millisecond })
		path := filepath.Join(t.TempDir(), "entry")
		attempts := 0
		call := func(_ context.Context, c cloudCall) (cloudResult, error) {
			attempts++
			if _, err := os.Stat(path); err == nil {
				t.Errorf("attempt %d starts from the partial file", attempts)
			}
			_ = os.WriteFile(path, []byte("partial"), 0o600)
			return fail("ERROR: (gcloud.container.clusters.get-credentials) database is locked"), nil
		}
		err := currentGCP().credentials(context.Background(), call, cluster, path)
		if err == nil || attempts != 2 {
			t.Fatalf("err %v after %d attempts, want a failure after 2", err, attempts)
		}
	})
	t.Run("a name gcloud would take for a flag", func(t *testing.T) {
		bad := cluster
		bad.Name = "--help"
		call := func(context.Context, cloudCall) (cloudResult, error) {
			t.Fatal("gcloud ran")
			return cloudResult{}, nil
		}
		if err := currentGCP().credentials(context.Background(), call, bad, "x"); err == nil {
			t.Fatal("the name passed")
		}
	})
}

func TestGCP_DefaultIdentity(t *testing.T) {
	args := []string{"config", "get-value", "account"}
	script := newCLIScript(t)
	script.on(args, ok("ann@example.com\n"))
	if got, err := newGCPCloud().defaultIdentity(context.Background(), script.call); err != nil || got != "ann@example.com" {
		t.Errorf("got %q, %v", got, err)
	}
	unset := newCLIScript(t)
	unset.on(args, ok(""))
	if got, err := newGCPCloud().defaultIdentity(context.Background(), unset.call); err == nil {
		t.Errorf("no active account answered %q", got)
	}
}

func TestGCP_SignInKind(t *testing.T) {
	g := newGCPCloud()
	for account, want := range map[string]string{"ann@example.com": cloudSignInBrowser, "ci@demo-project.iam.gserviceaccount.com": cloudSignInService} {
		if got, _ := g.signInKind(context.Background(), nil, account); got != want {
			t.Errorf("%s: %q, want %q", account, got, want)
		}
	}
}

func TestGCP_SignIn(t *testing.T) {
	script := newCLIScript(t)
	script.on([]string{"auth", "login", "ann@example.com", "--force", "--no-activate", "--brief"}, ok(""))
	g := newGCPCloud()
	if err := g.signIn(context.Background(), script.call, "ann@example.com"); err != nil {
		t.Fatal(err)
	}
	if script.calls[0].Kind != cloudCallSignIn {
		t.Error("the sign-in runs with the sign-in's time")
	}
	for _, account := range []string{"ci@demo-project.iam.gserviceaccount.com", "-x@example.com", "not-an-account"} {
		if err := g.signIn(context.Background(), script.call, account); err == nil {
			t.Errorf("%q signed in", account)
		}
	}
	if len(script.calls) != 1 {
		t.Errorf("gcloud ran %d times", len(script.calls))
	}
}

func TestGCP_Pin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the default directory is under APPDATA there")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	cluster := CloudCluster{Identity: "ann@example.com"}
	for name, tc := range map[string]struct {
		env  []string
		want []string
	}{
		"no configuration directory": {},
		"the default one":            {env: []string{"CLOUDSDK_CONFIG=" + filepath.Join(home, ".config", "gcloud")}},
		"another one":                {env: []string{"CLOUDSDK_CONFIG=/srv/gcloud"}, want: []string{"CLOUDSDK_CONFIG=/srv/gcloud"}},
	} {
		pin := newGCPCloud().pin(cluster, newEnvList(tc.env))
		if !reflect.DeepEqual(pin.Args, [][]string{{"--account=ann@example.com"}}) || !reflect.DeepEqual(pin.Env, tc.want) {
			t.Errorf("%s: pin = %+v", name, pin)
		}
	}
}

// gkeCredentialsKubeconfig is shaped as get-credentials writes one.
const gkeCredentialsKubeconfig = `apiVersion: v1
clusters:
- cluster:
    certificate-authority-data: Y2E=
    server: https://34.1.2.3
  name: gke_demo-project_europe-west1_main
contexts:
- context:
    cluster: gke_demo-project_europe-west1_main
    user: gke_demo-project_europe-west1_main
  name: gke_demo-project_europe-west1_main
current-context: gke_demo-project_europe-west1_main
kind: Config
preferences: {}
users:
- name: gke_demo-project_europe-west1_main
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: gke-gcloud-auth-plugin
      installHint: Install gke-gcloud-auth-plugin for use with kubectl by following
        https://cloud.google.com/kubernetes-engine/docs/how-to/cluster-access-for-kubectl#install_plugin
      provideClusterInfo: true
`

func TestGCP_EntryAsWritten(t *testing.T) {
	cluster := CloudCluster{
		Provider: gcpProvider, Identity: "ann@example.com", Scope: "demo-project", Region: "europe-west1", Name: "main",
		Account: "demo-project", ID: "projects/demo-project/locations/europe-west1/clusters/main",
	}
	g := newGCPCloud()
	rules := cloudEntryRules{
		plugins:  map[string]bool{gkePlugin: true},
		lookPath: func(name string) (string, error) { return "/usr/local/bin/" + name, nil },
	}
	name := defaultEntryName(gcpProvider, cluster.Account, cluster.Region, cluster.Name)
	entries, err := prepareCloudEntries([]byte(gkeCredentialsKubeconfig), cluster, name, g.pin(cluster, newEnvList(nil)), rules)
	if err != nil {
		t.Fatal(err)
	}
	exec := entries.config.AuthInfos[name].Exec
	if name != "gcp-demo-project-europe-west1-main" || exec.Command != gkePlugin || !exec.ProvideClusterInfo ||
		!reflect.DeepEqual(exec.Args, []string{"--account=ann@example.com"}) || len(exec.Env) != 0 || exec.InstallHint == "" {
		t.Fatalf("%s: exec = %+v", name, exec)
	}
	if entries.config.Clusters[name].Server != "https://34.1.2.3" || !hasMarker(entries.config.Clusters[name].Extensions) {
		t.Fatalf("cluster = %+v", entries.config.Clusters[name])
	}
}
