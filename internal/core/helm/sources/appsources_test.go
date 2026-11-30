// appsources_test.go pins Desktop's own chart sources: the file round-trips
// names, kinds, URLs, user names and the keychain mark (never a password), a
// missing file is no sources, a bad entry is left out and named, and the
// keychain gives an own source marked so its password while unmarked ones and
// Helm's repositories pass untouched.
package sources

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

func TestAppSourcesRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vorp", "helm-sources.json")
	if list, err := LoadAppSources(path); err != nil || list != nil {
		t.Fatalf("missing file: %v %v", list, err)
	}
	in := []Source{
		{Name: "registry", Kind: KindOCI, URL: "oci://registry.example.com/charts", Username: "robot", Password: "never-written"},
		{Name: "public", Kind: KindHTTP, URL: "https://charts.example.com"},
	}
	if err := SaveAppSources(path, in); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "never-written") {
		t.Fatal("a password reached the file")
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}
	out, err := LoadAppSources(path)
	if err != nil || len(out) != 2 || out[0].Username != "robot" || out[0].Origin != OriginApp || out[0].Password != "" {
		t.Fatalf("%+v %v", out, err)
	}
	if err := SaveAppSources(path, []Source{in[1], in[1]}); err == nil {
		t.Fatal("a name listed twice accepted")
	}
	if err := SaveAppSources(path, []Source{{Name: "bad", Kind: KindHTTP, URL: "ftp://x"}}); err == nil {
		t.Fatal("a bad URL accepted")
	}
	if err := SaveAppSources(path, []Source{{Name: "token", Kind: KindHTTP, URL: "https://u:t@x.example.com"}}); err == nil {
		t.Fatal("credentials in the URL accepted")
	}
	if err := SaveAppSources(path, []Source{{Name: "kept", Kind: KindHTTP, URL: "https://x.example.com", Keychain: true}}); err != nil {
		t.Fatal(err)
	}
	if out, err := LoadAppSources(path); err != nil || !out[0].Keychain {
		t.Fatalf("the keychain mark: %+v %v", out, err)
	}
}

func TestAppSourcesLeaveOutBadEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "helm-sources.json")
	if err := os.WriteFile(path, []byte(`[{"name":"ok","kind":"http","url":"https://ok.example.com"},{"name":"bad","kind":"git","url":"https://x"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := LoadAppSources(path)
	var skipped *SkippedSourcesError
	if !errors.As(err, &skipped) || len(out) != 1 || out[0].Name != "ok" || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("%+v %v", out, err)
	}
	if err := os.WriteFile(path, []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAppSources(path); err == nil || errors.As(err, &skipped) || !strings.Contains(err.Error(), path) {
		t.Fatalf("an unreadable file names itself: %v", err)
	}
}

func TestKeychainCredentials(t *testing.T) {
	keyring.MockInit()
	if err := StorePassword("registry", "s3cret"); err != nil {
		t.Fatal(err)
	}
	fill := KeychainCredentials(LoadPassword, time.Hour)
	got, err := fill(t.Context(), Source{Name: "registry", Origin: OriginApp, Username: "robot", Keychain: true})
	if err != nil || got.Username != "robot" || got.Password != "s3cret" {
		t.Fatalf("%+v %v", got, err)
	}
	// Not marked as keeping one: the keychain is not asked, even with an
	// entry under that name.
	if got, err := fill(t.Context(), Source{Name: "registry", Origin: OriginApp}); err != nil || got.Password != "" {
		t.Fatalf("unmarked: %+v %v", got, err)
	}
	// Marked, but none stored: anonymous, no error.
	if got, err := fill(t.Context(), Source{Name: "open", Origin: OriginApp, Keychain: true}); err != nil || got.Password != "" {
		t.Fatalf("%+v %v", got, err)
	}
	// Helm's repositories keep what Helm's file gave them.
	if got, err := fill(t.Context(), Source{Name: "registry", Origin: "helm", Password: "from-helm"}); err != nil || got.Password != "from-helm" {
		t.Fatalf("%+v %v", got, err)
	}
	if err := StorePassword("registry", ""); err != nil {
		t.Fatal(err)
	}
	if password, err := LoadPassword("registry"); err != nil || password != "" {
		t.Fatalf("removed: %q %v", password, err)
	}
	if err := DeletePassword("never-stored"); err != nil {
		t.Fatalf("deleting nothing: %v", err)
	}
}
