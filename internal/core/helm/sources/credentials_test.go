// credentials_test.go pins credentials from Secrets: a source naming one gets
// its username and password, the Secret is read once per TTL (a failure too),
// a source naming none passes untouched, and an index request carries them.
package sources

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSecretCredentials(t *testing.T) {
	reads := 0
	read := func(_ context.Context, name string) (map[string][]byte, error) {
		reads++
		switch name {
		case "repo-creds":
			return map[string][]byte{"username": []byte("robot\n"), "password": []byte("s3cret")}, nil
		case "empty":
			return map[string][]byte{"username": []byte("robot")}, nil
		}
		return nil, errors.New(`secrets "` + name + `" not found`)
	}
	fill := SecretCredentials(read, time.Hour)

	got, err := fill(t.Context(), Source{Name: "p", CredentialsSecret: "repo-creds"})
	if err != nil || got.Username != "robot" || got.Password != "s3cret" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := fill(t.Context(), Source{Name: "p", CredentialsSecret: "repo-creds"}); err != nil || reads != 1 {
		t.Fatalf("read again within the TTL: %d reads, %v", reads, err)
	}
	if _, err := fill(t.Context(), Source{Name: "q", CredentialsSecret: "missing"}); err == nil || !strings.Contains(err.Error(), `credentials Secret "missing"`) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := fill(t.Context(), Source{Name: "q", CredentialsSecret: "missing"}); err == nil || reads != 2 {
		t.Fatalf("a failure is remembered too: %d reads", reads)
	}
	if _, err := fill(t.Context(), Source{Name: "e", CredentialsSecret: "empty"}); err == nil || !strings.Contains(err.Error(), "no password") {
		t.Fatalf("no password: %v", err)
	}
	if got, err := fill(t.Context(), Source{Name: "open"}); err != nil || got.Password != "" {
		t.Fatalf("anonymous source: %+v %v", got, err)
	}
	outside := SecretCredentials(nil, time.Hour)
	if _, err := outside(t.Context(), Source{Name: "p", CredentialsSecret: "repo-creds"}); err == nil || !strings.Contains(err.Error(), "outside a cluster") {
		t.Fatalf("outside a cluster: %v", err)
	}
}

func TestIndexRequestCarriesSecretCredentials(t *testing.T) {
	var user, pass string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, _ = r.BasicAuth()
		_, _ = w.Write([]byte("entries:\n  web:\n  - version: 1.0.0\n"))
	}))
	defer server.Close()
	source := Source{Name: "private", Kind: KindHTTP, URL: server.URL, AllowInternal: true, CredentialsSecret: "creds"}
	f := testFetcher(SourcesGuard([]Source{source}), Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20}, "127.0.0.1").
		WithCredentials(SecretCredentials(func(context.Context, string) (map[string][]byte, error) {
			return map[string][]byte{"username": []byte("robot"), "password": []byte("s3cret")}, nil
		}, time.Hour))
	if _, err := f.Versions(t.Context(), source, "web"); err != nil {
		t.Fatal(err)
	}
	if user != "robot" || pass != "s3cret" {
		t.Fatalf("basic auth %q/%q", user, pass)
	}
}
