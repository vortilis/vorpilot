// Package service - helm_search.go: SearchHelmCharts finds charts to install
// in the chart sources in effect. A chart repository is searched through its
// index (cached like the version lookups): a chart matches when its name or
// description holds the query. A registry keeps no searchable catalog, so an
// OCI source answers only a query that is a chart's exact name. Artifact Hub,
// when on, answers a query that is not empty (helm_artifacthub.go); its charts
// follow the sources' of the same name. On Desktop a query that is a chart's
// OCI address (oci://registry/path/chart) looks that chart up directly; a
// server reads its sources only. One line per source that could not be read;
// the answer is bounded.
package service

import (
	"context"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/Masterminds/semver/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/helm/sources"
)

// Bounds of a search (API contracts, not tuning).
const (
	maxSearchResults = 100
	maxQueryLength   = 100
)

// SearchHelmCharts implements pbv1.HelmServiceServer.
func (s *HelmService) SearchHelmCharts(ctx context.Context, req *pbv1.SearchHelmChartsRequest) (*pbv1.SearchHelmChartsResponse, error) {
	query := strings.ToLower(strings.TrimSpace(req.GetQuery()))
	if len(query) > maxQueryLength {
		return nil, status.Errorf(codes.InvalidArgument, "a query holds at most %d characters", maxQueryLength)
	}
	if strings.HasPrefix(query, "oci://") && s.sources != nil && s.sources.desktop {
		return s.searchAddress(ctx, query), nil
	}
	list, err := s.sources.list()
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "chart sources: %v", err)
	}
	found := make([][]*pbv1.HelmChartSearchResult, len(list))
	failures := make([]string, len(list))
	slots := make(chan struct{}, max(s.sources.concurrency, 1))
	var wg sync.WaitGroup
	var hubFound []*pbv1.HelmChartSearchResult
	var hubFailure string
	wg.Add(1)
	go func() {
		defer wg.Done()
		hubFound, hubFailure = s.searchArtifactHub(ctx, query)
	}()
	for i, source := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				return
			}
			results, err := s.searchSource(ctx, source, query)
			if err != nil {
				failures[i] = source.Name + ": " + s.describeSourceError(source, err)
				return
			}
			found[i] = results
		}()
	}
	wg.Wait()
	resp := &pbv1.SearchHelmChartsResponse{}
	for i := range list {
		resp.Results = append(resp.Results, found[i]...)
		if failures[i] != "" {
			resp.Errors = append(resp.Errors, failures[i])
		}
	}
	resp.Results = append(resp.Results, hubFound...)
	if hubFailure != "" {
		resp.Errors = append(resp.Errors, hubFailure)
	}
	rankResults(resp.Results, query)
	if len(resp.Results) > maxSearchResults {
		resp.Results, resp.Truncated = resp.Results[:maxSearchResults], true
	}
	return resp, nil
}

// searchSource is the charts of source matching query ("" matches all of a
// repository's).
func (s *HelmService) searchSource(ctx context.Context, source sources.Source, query string) ([]*pbv1.HelmChartSearchResult, error) {
	if source.Kind == sources.KindOCI {
		if query == "" || strings.ContainsAny(query, " /") {
			return nil, nil
		}
		versions, err := s.sources.fetcher.Versions(ctx, source, query)
		if err != nil || len(versions) == 0 {
			return nil, err
		}
		return []*pbv1.HelmChartSearchResult{resultOf(source.Name, query, versions)}, nil
	}
	charts, err := s.sources.fetcher.Charts(ctx, source)
	if err != nil {
		return nil, err
	}
	var out []*pbv1.HelmChartSearchResult
	for name, versions := range charts {
		if len(versions) == 0 {
			continue
		}
		if query == "" || strings.Contains(strings.ToLower(name), query) || strings.Contains(strings.ToLower(versions[0].Description), query) {
			out = append(out, resultOf(source.Name, name, versions))
		}
	}
	return out, nil
}

// searchAddress answers a chart's OCI address typed on Desktop
// ("oci://host/path/chart", a ":tag" ignored): the chart in that repository,
// as if it were a source named by its address.
func (s *HelmService) searchAddress(ctx context.Context, query string) *pbv1.SearchHelmChartsResponse {
	resp := &pbv1.SearchHelmChartsResponse{}
	slash := strings.LastIndex(query, "/")
	name, _, _ := strings.Cut(query[slash+1:], ":")
	source, ok := s.sources.addressSource(query[:slash])
	if !ok || name == "" {
		resp.Errors = []string{query + ": not an OCI chart address (oci://registry/path/chart)"}
		return resp
	}
	versions, err := s.sources.fetcher.Versions(ctx, source, name)
	switch {
	case err != nil:
		resp.Errors = []string{source.Name + ": " + s.describeSourceError(source, err)}
	case len(versions) > 0:
		resp.Results = []*pbv1.HelmChartSearchResult{resultOf(source.Name, name, versions)}
	}
	return resp
}

// addressSource is, on Desktop, the OCI repository at address
// ("oci://host/path") as a source of its own, named by its address and read
// without credentials. A server reads only its sources: false there.
func (h *helmSources) addressSource(address string) (sources.Source, bool) {
	if h == nil || !h.desktop || !strings.HasPrefix(address, "oci://") {
		return sources.Source{}, false
	}
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || strings.Trim(u.Path, "/") == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return sources.Source{}, false
	}
	return sources.Source{Name: address, Kind: sources.KindOCI, URL: address, Origin: "address"}, true
}

// resultOf is a chart's search result: its newest release version (a
// pre-release only when it has nothing else).
func resultOf(source, name string, versions []sources.Version) *pbv1.HelmChartSearchResult {
	pick := versions[0]
	for _, v := range versions {
		if parsed, err := semver.NewVersion(v.Version); err == nil && parsed.Prerelease() == "" {
			pick = v
			break
		}
	}
	return &pbv1.HelmChartSearchResult{
		Source: source, Name: name, Version: pick.Version, AppVersion: pick.AppVersion,
		Description: pick.Description, Deprecated: pick.Deprecated,
	}
}

// rankResults orders results: the exact name first, then names starting
// with the query, then the rest; by name within each, the sources' charts
// (by source) before the catalog's, which keep the catalog's own order.
func rankResults(results []*pbv1.HelmChartSearchResult, query string) {
	rank := func(r *pbv1.HelmChartSearchResult) int {
		name := strings.ToLower(r.Name)
		switch {
		case name == query:
			return 0
		case strings.HasPrefix(name, query):
			return 1
		case strings.Contains(name, query):
			return 2
		}
		return 3
	}
	sort.SliceStable(results, func(i, j int) bool {
		a, b := results[i], results[j]
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra < rb
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if (a.Source == "") != (b.Source == "") {
			return a.Source != ""
		}
		return a.Source < b.Source
	})
}
