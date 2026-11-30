// download.go fetches one version of a chart and loads it in memory: from an
// HTTP repository at the URL its index gives (resolved against the
// repository when relative), or from an OCI repository by tag (oci.go). The
// archive goes through the archive client (any public host besides the
// sources: the trusted index names it, see Guard.ForArchives), is bounded by
// the archive size limit before Helm's loader (which bounds what it
// unpacks) sees it, and is checked against the digest the index or the
// registry states. Nothing is written to disk and nothing is kept: the chart
// lives as long as the operation that asked for it.
package sources

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
)

// ErrVersionNotFound: the source does not hold that version of the chart.
var ErrVersionNotFound = errors.New("version not found")

// Download loads version of chart from source and returns it with the
// archive's digest ("sha256:<hex>"), which a later download of the same
// version must match.
func (f *Fetcher) Download(ctx context.Context, source Source, name, version string) (*chart.Chart, string, error) {
	var data []byte
	var sum string
	var err error
	switch source.Kind {
	case KindHTTP:
		data, sum, err = f.downloadHTTP(ctx, source, name, version)
	case KindOCI:
		data, sum, err = f.downloadOCI(ctx, source, name, version)
	default:
		err = fmt.Errorf("source %q: unknown kind %q", source.Name, source.Kind)
	}
	if err != nil {
		return nil, "", err
	}
	loaded, err := loader.LoadArchive(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("source %q: %s %s: %w", source.Name, name, version, err)
	}
	return loaded, sum, nil
}

func (f *Fetcher) downloadHTTP(ctx context.Context, source Source, name, version string) ([]byte, string, error) {
	idx, err := f.index(ctx, source)
	if err != nil {
		return nil, "", err
	}
	entry := versionIn(idx, name, version)
	if entry == nil || len(entry.URLs) == 0 {
		return nil, "", fmt.Errorf("%w: source %q holds no %s %s", ErrVersionNotFound, source.Name, name, version)
	}
	target, err := resolveChartURL(source.URL, entry.URLs[0])
	if err != nil {
		return nil, "", err
	}
	if source, err = f.withCredentials(ctx, source); err != nil {
		return nil, "", err
	}
	if strings.HasPrefix(source.URL, "https://") && !strings.HasPrefix(target, "https://") {
		return nil, "", fmt.Errorf("source %q: %s %s is served over plain HTTP from an HTTPS repository", source.Name, name, version)
	}
	data, err := f.fetchArchive(ctx, source, target, name+" "+version)
	if err != nil {
		return nil, "", err
	}
	raw := sha256.Sum256(data)
	sum := hex.EncodeToString(raw[:])
	if want := strings.TrimPrefix(entry.Digest, "sha256:"); want != "" && !strings.EqualFold(want, sum) {
		return nil, "", fmt.Errorf("source %q: %s %s does not match the digest its index states", source.Name, name, version)
	}
	return data, "sha256:" + sum, nil
}

// versionIn is chart name's entry for version in idx, nil when it has none.
func versionIn(idx map[string][]Version, name, version string) *Version {
	for i, v := range idx[name] {
		if v.Version == version {
			return &idx[name][i]
		}
	}
	return nil
}

// fetchArchive reads the archive at target (what names it in errors) within
// the chart size limit. Credentials go only to the repository's own origin, as
// Helm does unless told otherwise: an index may point archives at another
// host.
func (f *Fetcher) fetchArchive(ctx context.Context, source Source, target, what string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	if (source.Username != "" || source.Password != "") && sameOrigin(source.URL, target) {
		req.SetBasicAuth(source.Username, source.Password)
	}
	resp, err := f.archive.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("source %q: %s %w", source.Name, what, &StatusError{Code: resp.StatusCode})
	}
	return readLimited(resp.Body, f.limits.MaxChartBytes, source.Name)
}

// resolveChartURL resolves an index's chart URL against the repository.
func resolveChartURL(repoURL, chartURL string) (string, error) {
	ref, err := url.Parse(chartURL)
	if err != nil {
		return "", err
	}
	if ref.IsAbs() {
		return ref.String(), nil
	}
	base, err := url.Parse(strings.TrimSuffix(repoURL, "/") + "/")
	if err != nil {
		return "", err
	}
	return base.ResolveReference(ref).String(), nil
}

// sameOrigin compares scheme, host name and port (the scheme's default when
// none is written), as Helm does before passing credentials on.
func sameOrigin(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Hostname(), ub.Hostname()) && portOf(ua) == portOf(ub)
}

func portOf(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	}
	return ""
}

func readLimited(body io.Reader, limit int64, source string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("source %q: chart larger than %d bytes", source, limit)
	}
	return data, nil
}
