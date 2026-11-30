// versions.go lists the versions of a chart a source holds: from an HTTP
// repository's index.yaml, or an OCI repository's tags (oci.go). An index is
// parsed into the fields shown and used (version, appVersion, a changelog
// link, URLs, digest, the chart's home, sources, description and deprecation;
// big public indexes would otherwise hold every chart's metadata) and kept per
// source and credentials
// for a while (cache.go), bounded in bytes on the way in; OCI tag lists are
// kept the same way, per repository.
//
// One fetch per index or tag list runs at a time however many charts ask
// (singleflight), and a failed fetch is remembered for a while, so a source
// that does not answer costs one timeout, not one per chart.
package sources

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/Masterminds/semver/v3"
	"golang.org/x/sync/singleflight"
	"sigs.k8s.io/yaml"
)

// Version is one version of a chart in a source.
type Version struct {
	Version    string
	AppVersion string
	// Changelog: the chart's own link (annotation artifacthub.io/changes is
	// text, so the links checked are the common URL annotations).
	Changelog string
	// URLs: where an HTTP repository serves the archive (resolved later).
	URLs []string
	// Digest: the archive's sha256 (hex) as the HTTP index states it; "" when
	// it states none.
	Digest string
	// Home and Sources: the chart's project as its Chart.yaml names it (HTTP
	// indexes carry them; OCI tag lists do not).
	Home    string
	Sources []string
	// Description and Deprecated: as the chart's Chart.yaml says (HTTP
	// indexes only), for the search.
	Description string
	Deprecated  bool
}

// index is the part of index.yaml read.
type index struct {
	Entries map[string][]struct {
		Version     string            `json:"version"`
		AppVersion  string            `json:"appVersion"`
		Annotations map[string]string `json:"annotations"`
		URLs        []string          `json:"urls"`
		Digest      string            `json:"digest"`
		Home        string            `json:"home"`
		Sources     []string          `json:"sources"`
		Description string            `json:"description"`
		Deprecated  bool              `json:"deprecated"`
	} `json:"entries"`
}

// changelogAnnotations are the annotations charts put a changelog link in.
var changelogAnnotations = []string{"artifacthub.io/changelog", "changelog", "org.opencontainers.image.url"}

// Fetcher lists versions through one HTTP client, caching indexes, and
// downloads archives through another (download.go, oci.go).
type Fetcher struct {
	client      *http.Client // HTTP indexes: the sources' hosts only
	archive     *http.Client // archives and registries: Guard.ForArchives
	limits      Limits
	cache       *IndexCache
	flight      singleflight.Group
	credentials CredentialsFunc // nil: sources carry their own (or none)
}

// NewFetcher returns a fetcher reading HTTP indexes over client and archives
// and registries over archive (a client of the same guard's ForArchives).
func NewFetcher(client, archive *http.Client, limits Limits, cache *IndexCache) *Fetcher {
	return &Fetcher{client: client, archive: archive, limits: limits, cache: cache}
}

// WithCredentials makes the fetcher fill each source's credentials through
// fill just before its requests (credentials.go). Set once, before use.
func (f *Fetcher) WithCredentials(fill CredentialsFunc) *Fetcher {
	f.credentials = fill
	return f
}

// withCredentials is source with its credentials filled, as the fetcher was
// told to.
func (f *Fetcher) withCredentials(ctx context.Context, source Source) (Source, error) {
	if f.credentials == nil {
		return source, nil
	}
	return f.credentials(ctx, source)
}

// Versions lists chart's versions in source, newest first (semver; tags that
// are not semver are left out of an OCI list).
func (f *Fetcher) Versions(ctx context.Context, source Source, chart string) ([]Version, error) {
	switch source.Kind {
	case KindHTTP:
		idx, err := f.index(ctx, source)
		if err != nil {
			return nil, err
		}
		return versionsOf(idx, chart), nil
	case KindOCI:
		key := "oci:" + strings.TrimSuffix(source.URL, "/") + "/" + chart + credentialKey(source)
		idx, err := f.shared(ctx, key, func(ctx context.Context) (map[string][]Version, int64, error) {
			return f.ociTags(ctx, source, chart)
		})
		if err != nil {
			return nil, err
		}
		return versionsOf(idx, chart), nil
	}
	return nil, fmt.Errorf("source %q: unknown kind %q", source.Name, source.Kind)
}

// Charts is an HTTP source's index: each chart's versions, newest first. The
// map is shared with the cache: callers must not change it.
func (f *Fetcher) Charts(ctx context.Context, source Source) (map[string][]Version, error) {
	if source.Kind != KindHTTP {
		return nil, fmt.Errorf("source %q: only a chart repository has an index", source.Name)
	}
	return f.index(ctx, source) // parseIndex keeps each list newest first
}

func versionsOf(idx map[string][]Version, chart string) []Version {
	out := append([]Version(nil), idx[chart]...)
	sortNewestFirst(out)
	return out
}

// shared returns key's cached list, or fetches it — once at a time for all
// callers, remembering a failure for a while. A caller that goes away stops
// waiting; the fetch runs on for the others, bounded by the client's timeout.
func (f *Fetcher) shared(ctx context.Context, key string, fetch func(context.Context) (map[string][]Version, int64, error)) (map[string][]Version, error) {
	if idx, ok := f.cache.get(key); ok {
		return idx, nil
	}
	if err := f.cache.failed(key); err != nil {
		return nil, err
	}
	results := f.flight.DoChan(key, func() (any, error) {
		idx, size, err := fetch(context.WithoutCancel(ctx))
		if err != nil {
			f.cache.fail(key, err)
			return nil, err
		}
		f.cache.put(key, idx, size)
		return idx, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-results:
		if r.Err != nil {
			return nil, r.Err
		}
		return r.Val.(map[string][]Version), nil
	}
}

// credentialKey tells apart, in cache keys, sources of one URL read with
// different credentials: one source's answer (a 401, or what only its account
// may see) must not be served under another's name. Inline credentials count
// by a hash of their values, so a changed password is a new key at once.
func credentialKey(source Source) string {
	switch {
	case source.CredentialsSecret != "":
		return "\x00secret:" + source.CredentialsSecret
	case source.Keychain:
		return "\x00keychain:" + source.Name
	case source.Username != "" || source.Password != "":
		sum := sha256.Sum256([]byte(source.Username + "\x00" + source.Password))
		return "\x00basic:" + hex.EncodeToString(sum[:8])
	}
	return ""
}

// index returns source's parsed index, cached by URL and credentials.
func (f *Fetcher) index(ctx context.Context, source Source) (map[string][]Version, error) {
	return f.shared(ctx, source.URL+credentialKey(source), func(ctx context.Context) (map[string][]Version, int64, error) {
		source, err := f.withCredentials(ctx, source)
		if err != nil {
			return nil, 0, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(source.URL, "/")+"/index.yaml", nil)
		if err != nil {
			return nil, 0, err
		}
		if source.Username != "" || source.Password != "" {
			req.SetBasicAuth(source.Username, source.Password)
		}
		resp, err := f.client.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return nil, 0, fmt.Errorf("source %q: index %w", source.Name, &StatusError{Code: resp.StatusCode})
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, f.limits.MaxIndexBytes+1))
		if err != nil {
			return nil, 0, err
		}
		if int64(len(data)) > f.limits.MaxIndexBytes {
			return nil, 0, fmt.Errorf("source %q: index larger than %d bytes", source.Name, f.limits.MaxIndexBytes)
		}
		idx, err := parseIndex(data)
		if err != nil {
			return nil, 0, fmt.Errorf("source %q: %w", source.Name, err)
		}
		return idx, int64(len(data)), nil
	})
}

// parseIndex keeps only the fields shown and used. A chart's home and sources
// usually repeat across its versions: a version naming the same ones as the
// one before shares their strings rather than holding copies.
func parseIndex(data []byte) (map[string][]Version, error) {
	var raw index
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("index: %w", err)
	}
	out := make(map[string][]Version, len(raw.Entries))
	for name, entries := range raw.Entries {
		list := make([]Version, 0, len(entries))
		var home, description string
		var projectSources []string
		for _, e := range entries {
			if e.Home == home {
				e.Home = home
			}
			home = e.Home
			if e.Description == description {
				e.Description = description
			}
			description = e.Description
			if slices.Equal(e.Sources, projectSources) {
				e.Sources = projectSources
			}
			projectSources = e.Sources
			list = append(list, Version{Version: e.Version, AppVersion: e.AppVersion, URLs: e.URLs, Digest: e.Digest, Home: e.Home, Sources: e.Sources,
				Description: e.Description, Deprecated: e.Deprecated, Changelog: changelogOf(e.Annotations)})
		}
		sortNewestFirst(list)
		out[name] = list
	}
	return out, nil
}

// changelogOf is the first changelog link among a version's annotations.
func changelogOf(annotations map[string]string) string {
	for _, key := range changelogAnnotations {
		if link := annotations[key]; strings.HasPrefix(link, "https://") || strings.HasPrefix(link, "http://") {
			return link
		}
	}
	return ""
}

// sortNewestFirst orders by semver, versions that do not parse last.
func sortNewestFirst(list []Version) {
	sort.SliceStable(list, func(i, j int) bool {
		a, errA := semver.NewVersion(list[i].Version)
		b, errB := semver.NewVersion(list[j].Version)
		switch {
		case errA != nil:
			return false
		case errB != nil:
			return true
		}
		return a.GreaterThan(b)
	})
}

// Newer are the versions of list above current (semver), newest first;
// pre-releases count only when current is one.
func Newer(list []Version, current string) []Version {
	cur, err := semver.NewVersion(current)
	if err != nil {
		return nil
	}
	var out []Version
	for _, v := range list {
		parsed, err := semver.NewVersion(v.Version)
		if err != nil || !parsed.GreaterThan(cur) {
			continue
		}
		if parsed.Prerelease() != "" && cur.Prerelease() == "" {
			continue
		}
		out = append(out, v)
	}
	return out
}
