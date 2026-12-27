/**
 * helm_sources.go - Desktop backend wrapper for the HelmService chart sources
 * RPCs (unary): the sources in effect (the user's Helm repositories on
 * Desktop), which charts have newer versions, and a chart's versions per
 * source. Structs mirror types-helm.ts.
 */
package backend

import (
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// HelmSource - one chart source
type HelmSource struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	URL    string `json:"url"`
	Origin string `json:"origin"`
}

// HelmSources - the sources in effect
type HelmSources struct {
	Sources         []HelmSource `json:"sources"`
	OutboundEnabled bool         `json:"outboundEnabled"`
	ArtifactHub     bool         `json:"artifactHub"` // the search also covers Artifact Hub
}

// HelmChartRef - a chart, its installed version and its project
type HelmChartRef struct {
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Home    string   `json:"home"`
	Sources []string `json:"sources"`
}

// HelmChartUpdate - the newest version above the installed one
type HelmChartUpdate struct {
	Name             string `json:"name"`
	Version          string `json:"version"`
	Source           string `json:"source"`
	Latest           string `json:"latest"`
	LatestAppVersion string `json:"latestAppVersion"`
	NewerCount       int32  `json:"newerCount"`
	Ambiguous        bool   `json:"ambiguous"`
}

// HelmChartUpdates - updates per chart, and the sources that failed
type HelmChartUpdates struct {
	Updates []HelmChartUpdate `json:"updates"`
	Errors  []string          `json:"errors"`
}

// HelmChartVersion - one version in a source
type HelmChartVersion struct {
	Version    string `json:"version"`
	AppVersion string `json:"appVersion"`
	Changelog  string `json:"changelog"`
	Newer      bool   `json:"newer"`
}

// HelmChartSourceVersions - a chart's versions in one source
type HelmChartSourceVersions struct {
	Source   string             `json:"source"`
	Versions []HelmChartVersion `json:"versions"`
	Error    string             `json:"error"`
	Foreign  bool               `json:"foreign"` // another project's chart of that name
}

// ListHelmSources lists the chart sources in effect.
func (b *ScoutBackend) ListHelmSources() (HelmSources, error) {
	resp, err := b.helmClient.ListHelmSources(b.serverCtx, &scoutv1.ListHelmSourcesRequest{})
	if err != nil {
		return HelmSources{}, err
	}
	out := HelmSources{OutboundEnabled: resp.OutboundEnabled, ArtifactHub: resp.ArtifactHub, Sources: make([]HelmSource, 0, len(resp.Sources))}
	for _, s := range resp.Sources {
		out.Sources = append(out.Sources, HelmSource{Name: s.Name, Kind: s.Kind, URL: s.Url, Origin: s.Origin})
	}
	return out, nil
}

// GetHelmChartUpdates answers the newest version above each installed one.
func (b *ScoutBackend) GetHelmChartUpdates(charts []HelmChartRef) (HelmChartUpdates, error) {
	req := &scoutv1.GetHelmChartUpdatesRequest{}
	for _, c := range charts {
		req.Charts = append(req.Charts, &scoutv1.HelmChartRef{Name: c.Name, Version: c.Version, Home: c.Home, Sources: c.Sources})
	}
	resp, err := b.helmClient.GetHelmChartUpdates(b.serverCtx, req)
	if err != nil {
		return HelmChartUpdates{}, err
	}
	out := HelmChartUpdates{Errors: resp.Errors, Updates: make([]HelmChartUpdate, 0, len(resp.Updates))}
	for _, u := range resp.Updates {
		out.Updates = append(out.Updates, HelmChartUpdate{
			Name: u.Name, Version: u.Version, Source: u.Source, Latest: u.Latest,
			LatestAppVersion: u.LatestAppVersion, NewerCount: u.NewerCount, Ambiguous: u.Ambiguous,
		})
	}
	return out, nil
}

// GetHelmChartVersions lists a chart's versions per source (home and sources:
// the installed chart's project).
func (b *ScoutBackend) GetHelmChartVersions(chart, currentVersion, home string, sources []string) ([]HelmChartSourceVersions, error) {
	resp, err := b.helmClient.GetHelmChartVersions(b.serverCtx, &scoutv1.GetHelmChartVersionsRequest{
		Chart: chart, CurrentVersion: currentVersion, Home: home, Sources: sources,
	})
	if err != nil {
		return nil, err
	}
	out := make([]HelmChartSourceVersions, 0, len(resp.Sources))
	for _, s := range resp.Sources {
		entry := HelmChartSourceVersions{Source: s.Source, Error: s.Error, Foreign: s.Foreign, Versions: make([]HelmChartVersion, 0, len(s.Versions))}
		for _, v := range s.Versions {
			entry.Versions = append(entry.Versions, HelmChartVersion{Version: v.Version, AppVersion: v.AppVersion, Changelog: v.Changelog, Newer: v.Newer})
		}
		out = append(out, entry)
	}
	return out, nil
}
