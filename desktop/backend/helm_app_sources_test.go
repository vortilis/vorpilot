/**
 * helm_app_sources_test.go - the settings' own chart sources: adding one with
 * a password, renaming it (the password follows), keeping the password when
 * none is given, refusing a move to another host without it, refusing a Helm
 * repository's name, a duplicate or credentials in the URL, an anonymous
 * source never touching the keychain (a desktop without one), an orphaned
 * keychain entry not reaching a new source of that name, removing; a source
 * tried before it is saved (with the stored password on an edit), and saved
 * anyway when asked.
 */
package backend

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"vortilis.com/vorpilot/internal/core/helm/sources"
)

func setUpAppSources(t *testing.T) *ScoutBackend {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("APPDATA", filepath.Join(home, "AppData"))
	repos := filepath.Join(home, "repositories.yaml")
	if err := os.WriteFile(repos, []byte("apiVersion: \"\"\nrepositories:\n- name: jetstack\n  url: https://charts.jetstack.io\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HELM_REPOSITORY_CONFIG", repos)
	return &ScoutBackend{}
}

// saveUnchecked saves without trying the source (the tests' hosts do not
// exist); TestASourceIsTriedBeforeItIsSaved covers the check.
func saveUnchecked(b *ScoutBackend, in HelmAppSourceInput) error {
	in.SkipCheck = true
	_, err := b.SaveHelmAppSource(in)
	return err
}

func TestASourceIsTriedBeforeItIsSaved(t *testing.T) {
	keyring.MockInit()
	b := setUpAppSources(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, p, ok := r.BasicAuth(); !ok || p != "right" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("apiVersion: v1\nentries:\n  web: []\n"))
	}))
	defer server.Close()
	in := HelmAppSourceInput{Name: "private", Kind: "http", URL: server.URL, Username: "u", Password: "wrong", SetPassword: true}

	check, err := b.SaveHelmAppSource(in)
	if err != nil || check.Error != "refused the credentials (401)" {
		t.Fatalf("%+v %v", check, err)
	}
	if list, _ := b.GetHelmAppSources(); len(list.Sources) != 0 {
		t.Fatal("a source that failed its check was saved")
	}
	in.Password = "right"
	if check, err := b.TestHelmAppSource(in); err != nil || check.Error != "" || check.Charts != 1 {
		t.Fatalf("test: %+v %v", check, err)
	}
	if check, err := b.SaveHelmAppSource(in); err != nil || check.Error != "" {
		t.Fatalf("save: %+v %v", check, err)
	}
	// Edited without a new password: the stored one is tried.
	edit := HelmAppSourceInput{PreviousName: "private", Name: "private", Kind: "http", URL: server.URL + "/", Username: "u"}
	if check, err := b.TestHelmAppSource(edit); err != nil || check.Error != "" {
		t.Fatalf("stored password: %+v %v", check, err)
	}
	// Another scheme or host takes no stored password, and is refused before
	// any request.
	moved := edit
	moved.URL = strings.Replace(server.URL, "http://", "https://", 1)
	if _, err := b.TestHelmAppSource(moved); err == nil || !strings.Contains(err.Error(), "another address") {
		t.Fatalf("moved: %v", err)
	}
	// Saved anyway: no check.
	in = HelmAppSourceInput{Name: "down", Kind: "http", URL: "http://127.0.0.1:1"}
	if check, err := b.SaveHelmAppSource(in); err != nil || check.Error == "" {
		t.Fatalf("an unreachable source: %+v %v", check, err)
	}
	in.SkipCheck = true
	if _, err := b.SaveHelmAppSource(in); err != nil {
		t.Fatal(err)
	}
}

func TestHelmAppSources(t *testing.T) {
	keyring.MockInit()
	b := setUpAppSources(t)

	if err := saveUnchecked(b, HelmAppSourceInput{
		Name: "registry", Kind: "oci", URL: "oci://registry.example.com/charts", Username: "robot",
		Password: "s3cret", SetPassword: true,
	}); err != nil {
		t.Fatal(err)
	}
	list, err := b.GetHelmAppSources()
	if err != nil || len(list.Sources) != 1 || !list.Sources[0].HasPassword || list.Sources[0].Username != "robot" {
		t.Fatalf("%+v %v", list, err)
	}
	data, _ := os.ReadFile(helmAppSourcesPath())
	if strings.Contains(string(data), "s3cret") {
		t.Fatal("a password reached the file")
	}

	// Renamed without a new password: the stored one follows.
	if err := saveUnchecked(b, HelmAppSourceInput{
		PreviousName: "registry", Name: "private", Kind: "oci", URL: "oci://registry.example.com/charts", Username: "robot",
	}); err != nil {
		t.Fatal(err)
	}
	if password, _ := sources.LoadPassword("private"); password != "s3cret" {
		t.Fatalf("moved password %q", password)
	}
	if password, _ := sources.LoadPassword("registry"); password != "" {
		t.Fatal("the old name kept its password")
	}

	// Another host does not take the password along unasked.
	if err := saveUnchecked(b, HelmAppSourceInput{
		PreviousName: "private", Name: "private", Kind: "oci", URL: "oci://elsewhere.example.com/charts", Username: "robot",
	}); err == nil {
		t.Fatal("moved to another host with the old password")
	}

	for _, refused := range []HelmAppSourceInput{
		{Name: "jetstack", Kind: "http", URL: "https://elsewhere.example.com"},
		{Name: "private", Kind: "http", URL: "https://other.example.com"},
		{Name: "tokens", Kind: "http", URL: "https://user:token@other.example.com"},
		{Name: "a/b", Kind: "http", URL: "https://other.example.com"},
	} {
		if err := saveUnchecked(b, refused); err == nil {
			t.Fatalf("accepted %+v", refused)
		}
	}

	if err := b.RemoveHelmAppSource("private"); err != nil {
		t.Fatal(err)
	}
	if list, _ := b.GetHelmAppSources(); len(list.Sources) != 0 {
		t.Fatalf("left %+v", list)
	}
	if password, _ := sources.LoadPassword("private"); password != "" {
		t.Fatal("the removed source kept its password")
	}
}

func TestAnAnonymousAppSourceNeverTouchesTheKeychain(t *testing.T) {
	// A desktop whose keychain fails every call (no Secret Service).
	keyring.MockInitWithError(errors.New("no keychain"))
	defer keyring.MockInit()
	b := setUpAppSources(t)
	if err := saveUnchecked(b, HelmAppSourceInput{Name: "public", Kind: "oci", URL: "oci://registry.example.com/charts"}); err != nil {
		t.Fatal(err)
	}
	if err := saveUnchecked(b, HelmAppSourceInput{PreviousName: "public", Name: "renamed", Kind: "oci", URL: "oci://registry.example.com/charts"}); err != nil {
		t.Fatal(err)
	}
	list, err := b.GetHelmAppSources()
	if err != nil || len(list.Sources) != 1 || list.Sources[0].HasPassword {
		t.Fatalf("%+v %v", list, err)
	}
	if err := b.RemoveHelmAppSource("renamed"); err != nil {
		t.Fatal(err)
	}
	fill := sources.KeychainCredentials(func(string) (string, error) { return "", errors.New("no keychain") }, 0)
	if _, err := fill(t.Context(), sources.Source{Name: "public", Origin: sources.OriginApp}); err != nil {
		t.Fatalf("an anonymous source asked the keychain: %v", err)
	}
}

func TestAnOrphanedPasswordDoesNotReachANewSource(t *testing.T) {
	keyring.MockInit()
	b := setUpAppSources(t)
	if err := sources.StorePassword("reused", "left-behind"); err != nil {
		t.Fatal(err)
	}
	if err := saveUnchecked(b, HelmAppSourceInput{Name: "reused", Kind: "http", URL: "https://new.example.com"}); err != nil {
		t.Fatal(err)
	}
	list, _ := b.GetHelmAppSources()
	if len(list.Sources) != 1 || list.Sources[0].HasPassword {
		t.Fatalf("the new source took the orphaned password: %+v", list)
	}
}

func TestABadEntryLeavesTheOthers(t *testing.T) {
	keyring.MockInit()
	b := setUpAppSources(t)
	if err := os.MkdirAll(filepath.Dir(helmAppSourcesPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(helmAppSourcesPath(), []byte(`[{"name":"ok","kind":"http","url":"https://ok.example.com"},{"name":"bad","kind":"git","url":"https://x.example.com"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := b.GetHelmAppSources()
	if err != nil || len(list.Sources) != 1 || list.Sources[0].Name != "ok" || !strings.Contains(list.Problem, "bad") {
		t.Fatalf("%+v %v", list, err)
	}
	if err := b.RemoveHelmAppSource("ok"); err != nil {
		t.Fatalf("the list stays editable: %v", err)
	}
}
