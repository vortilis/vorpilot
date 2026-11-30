// oci.go talks to OCI registries directly through oras rather than Helm's
// registry client, for four reasons: every request carries the caller's
// context; a chart layer is checked against the size limit before a byte of
// it is read and against its digest after; a missing repository reads as "no
// such chart", not as a broken source — Docker Hub's refusal of a repository
// that does not exist included, when the registry itself accepts the source
// (noSuchRepository); and credentials come only from the
// source — never from the Docker or Helm credential stores, whose helpers
// are external programs (and console windows on Windows).
//
// Everything goes through the archive client (Guard.ForArchives): a registry
// sends token requests and layer downloads to hosts of its choosing (an auth
// service, a CDN), which may be any public address; internal ones stay
// refused unless they are the source's own and it allows them.
package sources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/errcode"
)

// Media types of a Helm chart in an OCI registry.
const (
	helmChartLayer       = "application/vnd.cncf.helm.chart.content.v1.tar+gzip"
	helmChartLayerLegacy = "application/tar+gzip"
)

// maxManifestBytes bounds an image manifest (the OCI distribution spec's
// recommended limit; a chart's is a few hundred bytes).
const maxManifestBytes = 4 << 20

// ociRepository is the repository of chart in source, authenticated with
// the source's own credentials or none.
func (f *Fetcher) ociRepository(ctx context.Context, source Source, chart string) (*remote.Repository, error) {
	source, err := f.withCredentials(ctx, source)
	if err != nil {
		return nil, err
	}
	ref := strings.TrimPrefix(strings.TrimSuffix(source.URL, "/"), "oci://") + "/" + chart
	repo, err := remote.NewRepository(ref)
	if err != nil {
		return nil, fmt.Errorf("source %q: %w", source.Name, err)
	}
	client := &auth.Client{Client: f.archive, Cache: auth.NewCache()}
	if source.Username != "" || source.Password != "" {
		client.Credential = auth.StaticCredential(repo.Reference.Registry,
			auth.Credential{Username: source.Username, Password: source.Password})
	}
	repo.Client = client
	return repo, nil
}

// ociTags lists chart's semver tags in source as versions, newest first; a
// repository the registry does not know holds no versions.
func (f *Fetcher) ociTags(ctx context.Context, source Source, chart string) (map[string][]Version, int64, error) {
	repo, err := f.ociRepository(ctx, source, chart)
	if err != nil {
		return nil, 0, err
	}
	var out []Version
	var size int64
	err = repo.Tags(ctx, "", func(tags []string) error {
		for _, tag := range tags {
			size += int64(len(tag))
			// OCI tags cannot hold "+": Helm writes build metadata as "_".
			version := strings.ReplaceAll(tag, "_", "+")
			if _, err := semver.NewVersion(version); err == nil {
				out = append(out, Version{Version: version})
			}
		}
		if size > f.limits.MaxIndexBytes {
			return fmt.Errorf("source %q: %s has more tags than %d bytes", source.Name, chart, f.limits.MaxIndexBytes)
		}
		return nil
	})
	if isNotFound(err) || f.noSuchRepository(ctx, source, err) {
		return map[string][]Version{chart: nil}, size, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("source %q: %w", source.Name, err)
	}
	sortNewestFirst(out)
	return map[string][]Version{chart: out}, size, nil
}

// downloadOCI returns the chart layer of chart:version and its digest.
func (f *Fetcher) downloadOCI(ctx context.Context, source Source, chart, version string) ([]byte, string, error) {
	repo, err := f.ociRepository(ctx, source, chart)
	if err != nil {
		return nil, "", err
	}
	desc, body, err := repo.FetchReference(ctx, strings.ReplaceAll(version, "+", "_"))
	if isNotFound(err) || f.noSuchRepository(ctx, source, err) {
		return nil, "", fmt.Errorf("%w: source %q holds no %s %s", ErrVersionNotFound, source.Name, chart, version)
	}
	if err != nil {
		return nil, "", fmt.Errorf("source %q: %w", source.Name, err)
	}
	raw, err := readVerified(body, desc, maxManifestBytes, source.Name)
	if err != nil {
		return nil, "", err
	}
	var manifest ocispec.Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, "", fmt.Errorf("source %q: %s %s: manifest: %w", source.Name, chart, version, err)
	}
	for _, layer := range manifest.Layers {
		if layer.MediaType != helmChartLayer && layer.MediaType != helmChartLayerLegacy {
			continue
		}
		if layer.Size > f.limits.MaxChartBytes {
			return nil, "", fmt.Errorf("source %q: chart larger than %d bytes", source.Name, f.limits.MaxChartBytes)
		}
		body, err := repo.Fetch(ctx, layer)
		if err != nil {
			return nil, "", fmt.Errorf("source %q: %w", source.Name, err)
		}
		data, err := readVerified(body, layer, f.limits.MaxChartBytes, source.Name)
		if err != nil {
			return nil, "", err
		}
		return data, layer.Digest.String(), nil
	}
	return nil, "", fmt.Errorf("source %q: %s %s has no chart layer", source.Name, chart, version)
}

// readVerified reads at most limit bytes of body and checks them against
// desc's digest.
func readVerified(body io.ReadCloser, desc ocispec.Descriptor, limit int64, source string) ([]byte, error) {
	data, err := readLimited(body, limit, source)
	_ = body.Close()
	if err != nil {
		return nil, err
	}
	if desc.Digest != "" && digest.FromBytes(data) != desc.Digest {
		return nil, fmt.Errorf("source %q: content does not match its digest %s", source, desc.Digest)
	}
	return data, nil
}

// isNotFound: the registry does not know the repository or the reference.
func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	var response *errcode.ErrorResponse
	return errors.Is(err, errdef.ErrNotFound) || (errors.As(err, &response) && response.StatusCode == http.StatusNotFound)
}

// anonymous: the source carries no credentials (filled ones included —
// ociRepository fills them; a source naming a Secret or the keychain counts as
// having them, whatever the read gave).
func anonymous(source Source) bool {
	return source.Username == "" && source.Password == "" && source.CredentialsSecret == "" && !source.Keychain
}

// noSuchRepository: err refuses one repository while the registry accepts
// the source at its /v2/ endpoint (anonymously or with its credentials, a
// result kept like an index). A registry that hides which repositories exist
// — Docker Hub — answers so (401, UNAUTHORIZED / DENIED) for one that does
// not, or that the source may not see: for this source it holds no such
// chart. A registry that refuses the source itself (a wrong password, or one
// that wants credentials for everything) is not that: err stays an error and
// its reason shows.
func (f *Fetcher) noSuchRepository(ctx context.Context, source Source, err error) bool {
	return isRefused(err) && f.registryAccepts(ctx, source) == nil
}

// registryAccepts pings source's registry with its credentials, once per
// registry and credentials for the index TTL (a failure for the error TTL).
func (f *Fetcher) registryAccepts(ctx context.Context, source Source) error {
	u, err := url.Parse(source.URL)
	if err != nil {
		return err
	}
	_, err = f.shared(ctx, "ping:"+u.Host+credentialKey(source), func(ctx context.Context) (map[string][]Version, int64, error) {
		filled, err := f.withCredentials(ctx, source)
		if err != nil {
			return nil, 0, err
		}
		return map[string][]Version{}, 0, checkRegistry(ctx, f.archive, filled)
	})
	return err
}

// isRefused: the registry turned a request for one repository away (401 or
// 403 with UNAUTHORIZED or DENIED).
func isRefused(err error) bool {
	var response *errcode.ErrorResponse
	if !errors.As(err, &response) {
		return false
	}
	if response.StatusCode != http.StatusUnauthorized && response.StatusCode != http.StatusForbidden {
		return false
	}
	for _, e := range response.Errors {
		if e.Code == errcode.ErrorCodeUnauthorized || e.Code == errcode.ErrorCodeDenied {
			return true
		}
	}
	return false
}
