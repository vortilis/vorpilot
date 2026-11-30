// Package service - helm_artifacthub.go: charts from the public Artifact Hub
// catalog for "Install chart" — the search, one version's details (from the
// catalog alone) and its archive for a preview or an install
// (core/helm/sources/artifacthub.go).
//
// Off unless switched on: Desktop always has it, a server when its
// configuration says so (SCOUT_HELM_ARTIFACT_HUB) or an extension's switch
// does (SetArtifactHub), read at every request. Off, every call that would
// reach the catalog is refused before any request. On, the catalog and the
// repositories it names are reached at public addresses only on a server
// (PublicGuard) and never with credentials; nothing goes into the sources'
// shared index cache.
package service

import (
	"context"
	"errors"
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	chart "helm.sh/helm/v4/pkg/chart/v2"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/helm/sources"
)

// maxArtifactHubResults bounds the catalog's part of a search (the catalog
// answers at most 60 per page).
const maxArtifactHubResults = 50

// artifactHubSource names the catalog in error lines (sources.Describe).
var artifactHubSource = sources.Source{Name: "Artifact Hub", Kind: sources.KindHTTP, URL: "https://artifacthub.io"}

// SetArtifactHub adds an extension's switch for Artifact Hub on a server: it
// is on when the configuration or on says so. on is called at every request,
// so a change applies at once. Extensions call it at start-up.
func (s *HelmService) SetArtifactHub(on func() bool) {
	if s.sources == nil || s.sources.desktop {
		return
	}
	s.sources.mu.Lock()
	s.sources.hubSwitch = on
	s.sources.mu.Unlock()
}

// artifactHubOn reports whether the catalog may be reached now.
func (h *helmSources) artifactHubOn() bool {
	if h == nil || h.hub == nil {
		return false
	}
	if h.desktop || h.hubConfigured {
		return true
	}
	h.mu.RLock()
	on := h.hubSwitch
	h.mu.RUnlock()
	return on != nil && on()
}

// errArtifactHubOff refuses a request for the catalog while it is off.
var errArtifactHubOff = status.Error(codes.FailedPrecondition, "Artifact Hub is off on this server")

// artifactHubError maps a catalog failure: a package or version it does not
// have is NotFound; anything else a short reason.
func artifactHubError(err error) error {
	var answer *sources.StatusError
	if errors.As(err, &answer) && answer.Code == http.StatusNotFound {
		return status.Error(codes.NotFound, "Artifact Hub has no such chart or version")
	}
	if code := status.FromContextError(err).Code(); code == codes.Canceled || code == codes.DeadlineExceeded {
		return status.FromContextError(err).Err()
	}
	return status.Errorf(codes.FailedPrecondition, "Artifact Hub: %s", sources.Describe(artifactHubSource, err))
}

// searchArtifactHub is the catalog's charts matching query, or the error line
// to show; nothing when it is off or the query is empty.
func (s *HelmService) searchArtifactHub(ctx context.Context, query string) ([]*pbv1.HelmChartSearchResult, string) {
	if query == "" || !s.sources.artifactHubOn() {
		return nil, ""
	}
	found, err := s.sources.hub.Search(ctx, query, maxArtifactHubResults)
	if err != nil {
		return nil, artifactHubSource.Name + ": " + s.describeSourceError(artifactHubSource, err)
	}
	out := make([]*pbv1.HelmChartSearchResult, 0, len(found))
	for _, p := range found {
		out = append(out, &pbv1.HelmChartSearchResult{
			Name: p.Name, Version: p.Version, AppVersion: p.AppVersion, Description: p.Description, Deprecated: p.Deprecated,
			ArtifactHubRepository: p.Repository, RepositoryUrl: p.RepositoryURL, Signed: p.Signed, Official: p.Official,
			VerifiedPublisher: p.VerifiedPublisher,
		})
	}
	return out, ""
}

// artifactHubPackage is version of repository's chartName as the catalog
// describes it ("" version: the latest), refused when the catalog answers
// with another chart or version.
func (s *HelmService) artifactHubPackage(ctx context.Context, repository, chartName, version string) (sources.ArtifactHubDetails, error) {
	if !s.sources.artifactHubOn() {
		return sources.ArtifactHubDetails{}, errArtifactHubOff
	}
	details, err := s.sources.hub.Package(ctx, repository, chartName, version)
	if err != nil {
		return details, artifactHubError(err)
	}
	if details.Name != chartName || (version != "" && details.Version != version) {
		return details, status.Error(codes.FailedPrecondition, "Artifact Hub answered with another chart or version")
	}
	return details, nil
}

// downloadArtifactHub is version of repository's chartName and its digest,
// from where the catalog says the archive is.
func (s *HelmService) downloadArtifactHub(ctx context.Context, repository, chartName, version string) (*chart.Chart, string, error) {
	if version == "" {
		return nil, "", status.Error(codes.InvalidArgument, "chart_version is required")
	}
	details, err := s.artifactHubPackage(ctx, repository, chartName, version)
	if err != nil {
		return nil, "", err
	}
	loaded, digest, err := s.sources.hub.Download(ctx, details)
	if err != nil {
		return nil, "", status.Errorf(codes.FailedPrecondition, "chart %s %s: %s", chartName, version,
			sources.Describe(sources.Source{Name: repository, URL: details.ContentURL}, err))
	}
	return loaded, digest, nil
}

// installChart is the chart an install names — from a source, or from an
// Artifact Hub repository — and its archive's digest.
func (s *HelmService) installChart(ctx context.Context, source, hubRepository, chartName, version string) (*chart.Chart, string, error) {
	if err := oneOrigin(source, hubRepository); err != nil {
		return nil, "", err
	}
	if hubRepository != "" {
		return s.downloadArtifactHub(ctx, hubRepository, chartName, version)
	}
	return s.downloadChart(ctx, source, chartName, version)
}

// originAllowed refuses, before anything is read, a request naming both or
// neither of a source and an Artifact Hub repository, or the catalog while it
// is off.
func (s *HelmService) originAllowed(source, hubRepository string) error {
	if err := oneOrigin(source, hubRepository); err != nil {
		return err
	}
	if hubRepository != "" && !s.sources.artifactHubOn() {
		return errArtifactHubOff
	}
	return nil
}

// oneOrigin requires exactly one of a source and an Artifact Hub repository.
func oneOrigin(source, hubRepository string) error {
	if (source == "") == (hubRepository == "") {
		return status.Error(codes.InvalidArgument, "source or artifact_hub_repository is required, not both")
	}
	return nil
}

// chartOrigin names where an install's chart came from, for the audit log.
func chartOrigin(source, hubRepository string) string {
	if hubRepository != "" {
		return "artifacthub:" + hubRepository
	}
	return source
}

// artifactHubChart is GetHelmChart for a chart Artifact Hub lists ("" version:
// the latest the catalog knows), from the catalog alone: no archive is
// fetched to look at a chart, so no host but the catalog's is reached until
// an install is previewed. The archive's digest and CRDs come with the
// preview.
func (s *HelmService) artifactHubChart(ctx context.Context, repository, chartName, version string) (*pbv1.GetHelmChartResponse, error) {
	details, err := s.artifactHubPackage(ctx, repository, chartName, version)
	if err != nil {
		return nil, err
	}
	values, err := s.sources.hub.Values(ctx, details.ID, details.Version)
	if err != nil {
		return nil, artifactHubError(err)
	}
	schema, err := s.sources.hub.Schema(ctx, details.ID, details.Version)
	if err != nil {
		return nil, artifactHubError(err)
	}
	return &pbv1.GetHelmChartResponse{
		Name: details.Name, Version: details.Version, AppVersion: details.AppVersion, Description: details.Description,
		Readme: details.Readme, ValuesYaml: values, ValuesSchemaJson: schema, KubeVersion: details.KubeVersion,
		Deprecated: details.Deprecated, Home: details.Home, Versions: details.Versions,
		RepositoryUrl: details.RepositoryURL, ContentUrl: details.ContentURL,
		Signed: details.Signed, Official: details.Official, VerifiedPublisher: details.VerifiedPublisher,
	}, nil
}
