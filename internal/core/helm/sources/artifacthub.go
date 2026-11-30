// artifacthub.go reads the public Artifact Hub catalog: a search for charts,
// one package's details (versions, README, default values, schema, Kubernetes
// range, where its archive is) from the catalog alone, and the archive itself
// only when an install is previewed or run — looking at a chart reaches no
// host but the catalog's. The catalog's address is fixed; what a caller passes
// is a repository and a package name, escaped into the path, never an address.
//
// Every request — to the catalog and to the archive it names — goes through a
// guard that allows public addresses only: no host list, no internal or
// metadata address, no redirect from https to http, and no credentials ever.
// An archive the catalog names as oci:// is pulled from that registry
// anonymously. Nothing is cached in the sources' shared index cache: a public
// repository's index never pushes out the administrator's sources.
package sources

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
)

// artifactHubAPI is the catalog's API (fixed: callers never pass an address).
const artifactHubAPI = "https://artifacthub.io/api/v1"

// ArtifactHubPackage is a chart the catalog lists.
type ArtifactHubPackage struct {
	ID                string
	Repository        string // the catalog's repository name
	RepositoryURL     string
	Name              string
	Version           string
	AppVersion        string
	Description       string
	Deprecated        bool
	Signed            bool
	Official          bool
	VerifiedPublisher bool
}

// ArtifactHubDetails is one version of a package.
type ArtifactHubDetails struct {
	ArtifactHubPackage
	Readme      string
	KubeVersion string
	Home        string
	// ContentURL: where the archive is (https://… or oci://…:<tag>).
	ContentURL string
	Versions   []string
}

// ArtifactHub is the catalog's client.
type ArtifactHub struct {
	client  *http.Client
	fetcher *Fetcher // anonymous OCI pulls, through the same guard
	limits  Limits
	api     string
}

// NewArtifactHub is a catalog client within limits whose requests guard
// checks: PublicGuard on a server, OpenGuard on Desktop.
func NewArtifactHub(guard *Guard, limits Limits) *ArtifactHub {
	return newArtifactHub(artifactHubAPI, NewHTTPClient(guard, limits), limits)
}

func newArtifactHub(api string, client *http.Client, limits Limits) *ArtifactHub {
	// The pulls' tag lists are not kept: a one-entry cache that expires at once.
	cache := NewIndexCache(time.Nanosecond, time.Nanosecond, 1)
	return &ArtifactHub{client: client, fetcher: NewFetcher(client, client, limits, cache), limits: limits, api: api}
}

// PublicGuard allows public addresses only, any host: nothing inside the
// network or the cluster, no metadata address.
func PublicGuard() *Guard { return &Guard{public: true, hosts: map[string]bool{}} }

type ahRepository struct {
	Name              string `json:"name"`
	URL               string `json:"url"`
	Official          bool   `json:"official"`
	VerifiedPublisher bool   `json:"verified_publisher"`
}

type ahPackage struct {
	ID          string       `json:"package_id"`
	Name        string       `json:"name"`
	Version     string       `json:"version"`
	AppVersion  string       `json:"app_version"`
	Description string       `json:"description"`
	Deprecated  bool         `json:"deprecated"`
	Signed      bool         `json:"signed"`
	Official    bool         `json:"official"`
	Repository  ahRepository `json:"repository"`
}

func (p ahPackage) public() ArtifactHubPackage {
	return ArtifactHubPackage{
		ID: p.ID, Repository: p.Repository.Name, RepositoryURL: p.Repository.URL, Name: p.Name, Version: p.Version,
		AppVersion: p.AppVersion, Description: p.Description, Deprecated: p.Deprecated, Signed: p.Signed,
		Official: p.Official || p.Repository.Official, VerifiedPublisher: p.Repository.VerifiedPublisher,
	}
}

// get reads path of the API within the index size limit.
func (a *ArtifactHub) get(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.api+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("artifact hub: %w", &StatusError{Code: resp.StatusCode})
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, a.limits.MaxIndexBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > a.limits.MaxIndexBytes {
		return nil, fmt.Errorf("artifact hub: answer larger than %d bytes", a.limits.MaxIndexBytes)
	}
	return data, nil
}

// Search lists up to limit Helm charts matching query.
func (a *ArtifactHub) Search(ctx context.Context, query string, limit int) ([]ArtifactHubPackage, error) {
	params := url.Values{"ts_query_web": {query}, "kind": {"0"}, "limit": {fmt.Sprint(limit)}, "offset": {"0"}}
	data, err := a.get(ctx, "/packages/search?"+params.Encode())
	if err != nil {
		return nil, err
	}
	var answer struct {
		Packages []ahPackage `json:"packages"`
	}
	if err := json.Unmarshal(data, &answer); err != nil {
		return nil, fmt.Errorf("artifact hub: %w", err)
	}
	out := make([]ArtifactHubPackage, 0, len(answer.Packages))
	for _, p := range answer.Packages {
		out = append(out, p.public())
	}
	return out, nil
}

// catalogName is what a repository, package or version name in a request
// may be: escaped into the path, a name like "." or ".." would still move
// within the catalog's API.
var catalogName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// Package is one version of repository's package ("" version: the latest).
func (a *ArtifactHub) Package(ctx context.Context, repository, name, version string) (ArtifactHubDetails, error) {
	for _, part := range []string{repository, name, version} {
		if part != "" && (!catalogName.MatchString(part) || strings.Contains(part, "..")) {
			return ArtifactHubDetails{}, fmt.Errorf("artifact hub: %q is not a repository, chart or version name", part)
		}
	}
	if repository == "" || name == "" {
		return ArtifactHubDetails{}, errors.New("artifact hub: a repository and a chart are required")
	}
	path := "/packages/helm/" + url.PathEscape(repository) + "/" + url.PathEscape(name)
	if version != "" {
		path += "/" + url.PathEscape(version)
	}
	data, err := a.get(ctx, path)
	if err != nil {
		return ArtifactHubDetails{}, err
	}
	var raw struct {
		ahPackage
		Readme     string `json:"readme"`
		HomeURL    string `json:"home_url"`
		ContentURL string `json:"content_url"`
		Data       struct {
			KubeVersion string `json:"kubeVersion"`
		} `json:"data"`
		AvailableVersions []struct {
			Version string `json:"version"`
		} `json:"available_versions"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return ArtifactHubDetails{}, fmt.Errorf("artifact hub: %w", err)
	}
	details := ArtifactHubDetails{
		ArtifactHubPackage: raw.public(), Readme: raw.Readme, KubeVersion: raw.Data.KubeVersion, Home: raw.HomeURL, ContentURL: raw.ContentURL,
	}
	for _, v := range raw.AvailableVersions {
		details.Versions = append(details.Versions, v.Version)
	}
	sortVersionStrings(details.Versions)
	return details, nil
}

// Values is a package version's default values (YAML), "" when the catalog
// has none.
func (a *ArtifactHub) Values(ctx context.Context, id, version string) (string, error) {
	data, err := a.optional(ctx, "/packages/"+url.PathEscape(id)+"/"+url.PathEscape(version)+"/values")
	return string(data), err
}

// Schema is a package version's values schema (JSON), "" when it has none.
func (a *ArtifactHub) Schema(ctx context.Context, id, version string) (string, error) {
	data, err := a.optional(ctx, "/packages/"+url.PathEscape(id)+"/"+url.PathEscape(version)+"/values-schema")
	if text := strings.TrimSpace(string(data)); err != nil || text == "" || text == "{}" || text == "null" {
		return "", err
	}
	return string(data), nil
}

// optional is get with a missing answer (404) read as empty.
func (a *ArtifactHub) optional(ctx context.Context, path string) ([]byte, error) {
	data, err := a.get(ctx, path)
	var status *StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound {
		return nil, nil
	}
	return data, err
}

// Download loads the archive details names, anonymously, with its digest
// ("sha256:<hex>") computed here: the catalog's own digest is not the
// archive's. An archive that is not the chart and version the catalog
// describes is refused.
func (a *ArtifactHub) Download(ctx context.Context, details ArtifactHubDetails) (*chart.Chart, string, error) {
	data, sum, err := a.archive(ctx, details)
	if err != nil {
		return nil, "", err
	}
	loaded, err := loader.LoadArchive(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("artifact hub: %s %s: %w", details.Name, details.Version, err)
	}
	if loaded.Metadata == nil || loaded.Metadata.Name != details.Name || loaded.Metadata.Version != details.Version {
		return nil, "", fmt.Errorf("artifact hub: the archive of %s %s holds another chart", details.Name, details.Version)
	}
	return loaded, sum, nil
}

// archive reads the archive bytes and their digest from an oci:// reference
// (anonymous pull, the registry's digest checked) or an https:// address.
func (a *ArtifactHub) archive(ctx context.Context, details ArtifactHubDetails) ([]byte, string, error) {
	content := details.ContentURL
	source := Source{Name: "artifact-hub/" + details.Repository}
	if ref, ok := strings.CutPrefix(content, "oci://"); ok {
		at := strings.LastIndex(ref, ":")
		slash := strings.LastIndex(ref, "/")
		if slash < 0 || at < slash {
			return nil, "", fmt.Errorf("artifact hub: %s names no chart and tag", content)
		}
		source.Kind, source.URL = KindOCI, "oci://"+ref[:slash]
		// Tags carry "_" where the version has "+" (OCI tags allow no "+").
		return a.fetcher.downloadOCI(ctx, source, ref[slash+1:at], strings.ReplaceAll(ref[at+1:], "_", "+"))
	}
	if !strings.HasPrefix(content, "https://") && !strings.HasPrefix(content, "http://") {
		return nil, "", fmt.Errorf("artifact hub: %s has no archive address", details.Name)
	}
	source.Kind, source.URL = KindHTTP, content
	data, err := a.fetcher.fetchArchive(ctx, source, content, details.Name+" "+details.Version)
	if err != nil {
		return nil, "", err
	}
	raw := sha256.Sum256(data)
	return data, "sha256:" + hex.EncodeToString(raw[:]), nil
}

// sortVersionStrings orders versions newest first, as sortNewestFirst does.
func sortVersionStrings(list []string) {
	versions := make([]Version, len(list))
	for i, v := range list {
		versions[i] = Version{Version: v}
	}
	sortNewestFirst(versions)
	for i, v := range versions {
		list[i] = v.Version
	}
}
