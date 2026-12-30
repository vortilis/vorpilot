// sources_test.go pins the chart sources: the administrator's list and the
// user's Helm repositories, the guard (hosts, internal addresses after DNS,
// redirects), the index parse, version order and the index cache.
package sources

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseServerSources(t *testing.T) {
	list, err := ParseServerSources(`[{"name":"bitnami","kind":"oci","url":"oci://registry-1.docker.io/bitnamicharts"},
		{"name":"internal","kind":"http","url":"http://charts.svc:8080","allowInternal":true}]`)
	if err != nil || len(list) != 2 || list[1].Host() != "charts.svc:8080" || !list[1].AllowInternal || list[0].Origin != "server" {
		t.Fatalf("%+v %v", list, err)
	}
	for name, bad := range map[string]string{
		"kind":     `[{"name":"a","kind":"git","url":"https://x"}]`,
		"scheme":   `[{"name":"a","kind":"oci","url":"https://x"}]`,
		"twice":    `[{"name":"a","kind":"http","url":"https://x"},{"name":"a","kind":"http","url":"https://y"}]`,
		"no name":  `[{"kind":"http","url":"https://x"}]`,
		"not json": `{`,
	} {
		if _, err := ParseServerSources(bad); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if list, err := ParseServerSources(""); err != nil || list != nil {
		t.Fatal("empty list")
	}
}

func TestLoadHelmRepositories(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "repositories.yaml")
	content := "apiVersion: v1\nrepositories:\n- name: stable\n  url: https://charts.example.com\n  username: u\n  password: p\n- name: broken\n  url: ftp://x\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := LoadHelmRepositories(path)
	if err != nil || len(list) != 1 || list[0].Name != "stable" || list[0].Username != "u" || list[0].Origin != "helm" {
		t.Fatalf("%+v %v", list, err)
	}
	if list, err := LoadHelmRepositories(filepath.Join(dir, "missing.yaml")); err != nil || list != nil {
		t.Fatalf("missing file: %v %v", list, err)
	}
}

func TestIsInternal(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.1.2.3", "192.168.1.1", "172.16.0.1", "169.254.169.254", "100.64.1.1", "::1", "fd00:ec2::254", "0.0.0.0"} {
		if !isInternal(net.ParseIP(ip)) {
			t.Errorf("%s should be internal", ip)
		}
	}
	for _, ip := range []string{"8.8.8.8", "2606:4700::1111"} {
		if isInternal(net.ParseIP(ip)) {
			t.Errorf("%s should be external", ip)
		}
	}
}

// fakeResolve answers every name with ip.
func fakeResolve(ip string) resolver {
	return func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP(ip)}}, nil
	}
}

// testFetcher is a fetcher over guard (archives over its ForArchives) whose
// names resolve to ip; limits without redirects get the default's five.
func testFetcher(guard *Guard, limits Limits, ip string) *Fetcher {
	if limits.MaxRedirects == 0 {
		limits.MaxRedirects = 5
	}
	return NewFetcher(newHTTPClient(guard, limits, fakeResolve(ip)), newHTTPClient(guard.ForArchives(), limits, fakeResolve(ip)),
		limits, NewIndexCache(time.Minute, time.Minute, 1<<20))
}

func TestArchiveGuardAllowsPublicHostsOnly(t *testing.T) {
	guard := SourcesGuard([]Source{
		{Name: "a", Kind: KindHTTP, URL: "https://charts.example.com"},
		{Name: "lan", Kind: KindHTTP, URL: "http://charts.lan:8080", AllowInternal: true},
	})
	if ok, _ := guard.allowedHost("github.com:443"); ok {
		t.Fatal("the index guard allows other hosts")
	}
	archives := guard.ForArchives()
	if ok, internal := archives.allowedHost("github.com:443"); !ok || internal {
		t.Fatalf("archive host: %v %v", ok, internal)
	}
	if ok, internal := archives.allowedHost("charts.lan:8080"); !ok || !internal {
		t.Fatalf("a source keeps its internal permission: %v %v", ok, internal)
	}
	limits := Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20}
	client := newHTTPClient(archives, limits, fakeResolve("10.0.0.5"))
	if _, err := client.Get("https://cdn.example.net/web-1.0.0.tgz"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("an archive host resolving inside: %v", err)
	}
	if OpenGuard().ForArchives() == nil || !OpenGuard().ForArchives().open {
		t.Fatal("Desktop stays open")
	}
}

func TestGuardRefusesHostsAndInternalAddresses(t *testing.T) {
	limits := Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20, MaxRedirects: 5}
	guard := SourcesGuard([]Source{{Name: "a", Kind: KindHTTP, URL: "https://charts.example.com"}})
	// Not a source.
	client := newHTTPClient(guard, limits, fakeResolve("8.8.8.8"))
	if _, err := client.Get("https://evil.example.org/index.yaml"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("other host: %v", err)
	}
	// A source whose name resolves inside (a forged DNS answer, metadata).
	client = newHTTPClient(guard, limits, fakeResolve("169.254.169.254"))
	if _, err := client.Get("https://charts.example.com/index.yaml"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("internal address: %v", err)
	}
}

func TestGuardChecksRedirectsAndAllowsInternalSources(t *testing.T) {
	var redirect string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/index.yaml" && redirect != "" {
			http.Redirect(w, r, redirect, http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("apiVersion: v1\nentries:\n  web:\n  - version: 1.2.0\n    appVersion: \"2\"\n    annotations:\n      artifacthub.io/changelog: https://example.com/changes\n  - version: 1.10.0\n  - version: 2.0.0-rc.1\n  - version: not-semver\n"))
	}))
	defer server.Close()
	limits := Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20}
	source := Source{Name: "local", Kind: KindHTTP, URL: server.URL, AllowInternal: true}
	f := testFetcher(SourcesGuard([]Source{source}), limits, "127.0.0.1")

	versions, err := f.Versions(t.Context(), source, "web")
	if err != nil {
		t.Fatal(err)
	}
	if versions[0].Version != "2.0.0-rc.1" || versions[1].Version != "1.10.0" || versions[2].Version != "1.2.0" || versions[3].Version != "not-semver" {
		t.Fatalf("order %+v", versions)
	}
	if versions[2].Changelog != "https://example.com/changes" || versions[2].AppVersion != "2" {
		t.Fatalf("fields %+v", versions[2])
	}
	if newer := Newer(versions, "1.2.0"); len(newer) != 1 || newer[0].Version != "1.10.0" {
		t.Fatalf("newer %+v", newer)
	}

	// A redirect to a host outside the sources is refused (cache bypassed).
	redirect = "http://elsewhere.example.org/index.yaml"
	fresh := testFetcher(SourcesGuard([]Source{source}), limits, "127.0.0.1")
	if _, err := fresh.Versions(t.Context(), source, "web"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("redirect: %v", err)
	}
}

func TestIndexLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 2048)))
	}))
	defer server.Close()
	limits := Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1024}
	source := Source{Name: "big", Kind: KindHTTP, URL: server.URL, AllowInternal: true}
	f := testFetcher(OpenGuard(), limits, "127.0.0.1")
	if _, err := f.Versions(t.Context(), source, "web"); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("limit: %v", err)
	}
}

func TestSourceFailuresAreRememberedAndFetchedOnce(t *testing.T) {
	var hits atomic.Int32
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		<-release
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	source := Source{Name: "slow", Kind: KindHTTP, URL: server.URL, AllowInternal: true}
	f := testFetcher(SourcesGuard([]Source{source}), Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20}, "127.0.0.1")
	// Many charts ask at once: one request.
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func() { _, err := f.Versions(t.Context(), source, "web"); errs <- err }()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	for i := 0; i < 8; i++ {
		if err := <-errs; err == nil {
			t.Fatal("a failing source answered")
		}
	}
	// Asked again within the error TTL: remembered, no request.
	if _, err := f.Versions(t.Context(), source, "other"); err == nil {
		t.Fatal("remembered failure not returned")
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("requests %d", got)
	}
}

func TestDynamicGuardFollowsTheList(t *testing.T) {
	list := []Source{{Name: "a", Kind: KindHTTP, URL: "https://charts.example.com"}}
	guard := DynamicGuard(func() []Source { return list })
	if guard.CheckURL("added.example.com") == nil {
		t.Fatal("a host no source names")
	}
	list = append(list, Source{Name: "b", Kind: KindHTTP, URL: "https://added.example.com"})
	if err := guard.CheckURL("added.example.com"); err != nil {
		t.Fatalf("a source added at run time: %v", err)
	}
	if ok, internal := guard.ForArchives().allowedHost("cdn.example.net:443"); !ok || internal {
		t.Fatal("the archive guard of a dynamic one")
	}
}

func TestSourcesGuardDropsDefaultPorts(t *testing.T) {
	guard := SourcesGuard([]Source{{Name: "a", Kind: KindHTTP, URL: "https://charts.example.com:443"}})
	if err := guard.CheckURL("charts.example.com"); err != nil {
		t.Fatalf("a redirect naming no port: %v", err)
	}
	if ok, _ := guard.allowedHost("charts.example.com:443"); !ok {
		t.Fatal("the dial address")
	}
}

func TestIsInternalSpecialRanges(t *testing.T) {
	for _, ip := range []string{"192.0.0.192", "198.18.0.1", "240.0.0.1", "255.255.255.255", "64:ff9b::a00:1", "64:ff9b:1::1", "100.64.0.1"} {
		if !isInternal(net.ParseIP(ip)) {
			t.Errorf("%s allowed", ip)
		}
	}
	if isInternal(net.ParseIP("8.8.8.8")) || isInternal(net.ParseIP("2606:4700::1111")) {
		t.Error("a public address refused")
	}
}

func TestMetadataAddressesStayRefusedForInternalSources(t *testing.T) {
	limits := Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20, MaxRedirects: 5}
	guard := SourcesGuard([]Source{{Name: "lan", Kind: KindHTTP, URL: "http://charts.lan", AllowInternal: true}})
	for _, ip := range []string{"169.254.169.254", "fd00:ec2::254", "100.100.100.200", "fe80::1"} {
		client := newHTTPClient(guard, limits, fakeResolve(ip))
		if _, err := client.Get("http://charts.lan/index.yaml"); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("%s reached through an internal source: %v", ip, err)
		}
	}
	// A private address stays reachable for it.
	if ok, internal := guard.allowedHost("charts.lan:80"); !ok || !internal || isNever(net.ParseIP("10.0.0.5")) {
		t.Fatal("an internal source lost its private addresses")
	}
}

func TestARedirectFromHTTPSToHTTPIsRefused(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	defer plain.Close()
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/index.yaml", http.StatusFound)
	}))
	defer secure.Close()
	client := newHTTPClient(OpenGuard(), Limits{Timeout: 2 * time.Second, MaxRedirects: 5}, fakeResolve("127.0.0.1"))
	client.Transport.(*http.Transport).TLSClientConfig = secure.Client().Transport.(*http.Transport).TLSClientConfig
	if _, err := client.Get(secure.URL + "/index.yaml"); err == nil || !strings.Contains(err.Error(), "https to http") {
		t.Fatalf("downgrade: %v", err)
	}
}

func TestSourcesOfOneURLWithOtherCredentialsDoNotShareAnswers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, password, ok := r.BasicAuth(); !ok || password != "right" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("apiVersion: v1\nentries:\n  web:\n  - version: 1.0.0\n"))
	}))
	defer server.Close()
	anonymous := Source{Name: "anon", Kind: KindHTTP, URL: server.URL, AllowInternal: true}
	wrong := Source{Name: "wrong", Kind: KindHTTP, URL: server.URL, AllowInternal: true, Username: "u", Password: "wrong"}
	right := Source{Name: "right", Kind: KindHTTP, URL: server.URL, AllowInternal: true, Username: "u", Password: "right"}
	f := testFetcher(SourcesGuard([]Source{anonymous}), Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20}, "127.0.0.1")
	if _, err := f.Versions(t.Context(), anonymous, "web"); err == nil {
		t.Fatal("anonymous answered")
	}
	if _, err := f.Versions(t.Context(), wrong, "web"); err == nil {
		t.Fatal("a wrong password answered")
	}
	// The failures above are remembered, but not for a source whose
	// credentials differ — a corrected password included.
	if versions, err := f.Versions(t.Context(), right, "web"); err != nil || len(versions) != 1 {
		t.Fatalf("right credentials: %v %v", versions, err)
	}
}

// fakeRegistry answers like Docker Hub: every call is challenged for a
// bearer token from its token service (/token), which hands anonymous callers
// one when anonymousTokens and refuses a wrong password; with a token /v2/
// answers, charts/web lists two tags, and any other repository is refused as
// if it were private — with DENIED (403) for charts/denied.
func fakeRegistry(t *testing.T, anonymousTokens bool) (*Fetcher, string) {
	t.Helper()
	refuse := func(w http.ResponseWriter, code int, errCode string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{"errors":[{"code":"` + errCode + `","message":"refused"}]}`))
	}
	var registry *httptest.Server
	registry = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, password, authed := r.BasicAuth()
			if (authed && password != "right") || (!authed && !anonymousTokens) {
				refuse(w, http.StatusUnauthorized, "UNAUTHORIZED")
				return
			}
			_, _ = w.Write([]byte(`{"token":"t"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer t" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+registry.URL+`/token",service="registry"`)
			refuse(w, http.StatusUnauthorized, "UNAUTHORIZED")
			return
		}
		switch {
		case r.URL.Path == "/v2/":
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/v2/charts/web/tags/list":
			_, _ = w.Write([]byte(`{"name":"charts/web","tags":["1.0.0","1.1.0"]}`))
		case strings.HasPrefix(r.URL.Path, "/v2/charts/denied/"):
			refuse(w, http.StatusForbidden, "DENIED")
		default:
			refuse(w, http.StatusUnauthorized, "UNAUTHORIZED")
		}
	}))
	t.Cleanup(registry.Close)
	limits := Limits{Timeout: 2 * time.Second, MaxIndexBytes: 1 << 20, MaxChartBytes: 1 << 20, MaxRedirects: 5}
	client := newHTTPClient(OpenGuard(), limits, fakeResolve("127.0.0.1"))
	client.Transport.(*http.Transport).TLSClientConfig = registry.Client().Transport.(*http.Transport).TLSClientConfig
	return NewFetcher(client, client, limits, NewIndexCache(time.Minute, time.Minute, 1<<20)),
		"oci://" + strings.TrimPrefix(registry.URL, "https://") + "/charts"
}

func TestARegistryRefusingARepositoryItHidesHoldsNoSuchChart(t *testing.T) {
	f, url := fakeRegistry(t, true)
	public := Source{Name: "hub", Kind: KindOCI, URL: url}
	if versions, err := f.Versions(t.Context(), public, "web"); err != nil || len(versions) != 2 {
		t.Fatalf("a chart it holds: %v %v", versions, err)
	}
	for _, chart := range []string{"missing", "denied"} {
		if versions, err := f.Versions(t.Context(), public, chart); err != nil || len(versions) != 0 {
			t.Fatalf("%s: a hidden repository read as an error: %v %v", chart, versions, err)
		}
	}
	if _, _, err := f.Download(t.Context(), public, "missing", "1.0.0"); !errors.Is(err, ErrVersionNotFound) {
		t.Fatalf("download of a hidden repository: %v", err)
	}
	// With the right credentials too (a token for the rate limits).
	token := Source{Name: "token", Kind: KindOCI, URL: url, Username: "u", Password: "right"}
	if versions, err := f.Versions(t.Context(), token, "missing"); err != nil || len(versions) != 0 {
		t.Fatalf("with credentials: %v %v", versions, err)
	}
	// A wrong password is refused at /v2/ as well: it shows.
	wrong := Source{Name: "wrong", Kind: KindOCI, URL: url, Username: "u", Password: "wrong"}
	if _, err := f.Versions(t.Context(), wrong, "missing"); Describe(wrong, err) != "refused the credentials (401)" {
		t.Fatalf("a wrong password read as no chart: %v", err)
	}
}

func TestARegistryWantingCredentialsForEverythingSaysSo(t *testing.T) {
	f, url := fakeRegistry(t, false)
	anonymous := Source{Name: "private", Kind: KindOCI, URL: url}
	if _, err := f.Versions(t.Context(), anonymous, "missing"); Describe(anonymous, err) != "asks for credentials (401)" {
		t.Fatalf("an anonymous source of a closed registry: %v", err)
	}
}

func TestSourceNames(t *testing.T) {
	for _, name := range []string{"a/b", "a b", ""} {
		if err := (Source{Name: name, Kind: KindHTTP, URL: "https://x.example.com"}).Validate(); err == nil {
			t.Errorf("%q accepted", name)
		}
	}
}

func TestParseServerSourcesRefusesCredentialsAndTypos(t *testing.T) {
	if _, err := ParseServerSources(`[{"name":"p","kind":"http","url":"https://user:token@charts.example.com"}]`); err == nil ||
		strings.Contains(err.Error(), "token") {
		t.Fatalf("credentials in a URL: %v", err)
	}
	// (encoding/json matches names regardless of case: a misspelling, not a case, is what gets lost.)
	if _, err := ParseServerSources(`[{"name":"p","kind":"http","url":"https://charts.example.com","allowInternl":true}]`); err == nil {
		t.Fatal("a misspelled field accepted")
	}
	if got := (Source{URL: "https://user:token@charts.example.com/x"}).Redacted(); got != "https://charts.example.com/x" {
		t.Fatalf("redacted %q", got)
	}
}

func TestIndexCache(t *testing.T) {
	c := NewIndexCache(time.Minute, time.Minute, entryOverhead+100)
	now := time.Unix(0, 0)
	c.now = func() time.Time { return now }
	c.put("a", map[string][]Version{"x": nil}, 60)
	now = now.Add(time.Second)
	c.put("b", map[string][]Version{"y": nil}, 60) // evicts a
	if _, ok := c.get("a"); ok {
		t.Fatal("a should be evicted by size")
	}
	if _, ok := c.get("b"); !ok {
		t.Fatal("b kept")
	}
	now = now.Add(2 * time.Minute)
	if _, ok := c.get("b"); ok {
		t.Fatal("b expired")
	}
	c.put("huge", nil, 1000)
	if _, ok := c.get("huge"); ok {
		t.Fatal("an index above the bound is not kept")
	}
	// Empty answers cost their floor and are bounded in number.
	empty := NewIndexCache(time.Minute, time.Minute, 1<<40)
	for i := range maxEntries + 10 {
		empty.put("oci://r/"+strconv.Itoa(i), map[string][]Version{}, 0)
	}
	if len(empty.entries) != maxEntries || empty.total < maxEntries*entryOverhead {
		t.Fatalf("%d entries, %d bytes", len(empty.entries), empty.total)
	}
}
