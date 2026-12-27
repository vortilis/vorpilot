/**
 * helm_install.go - Desktop backend wrapper for the HelmService RPCs that find
 * a chart to install (unary): the search over the chart sources (and Artifact
 * Hub) and one version's details. The install itself is PreviewHelmInstall
 * and RunHelmOperation (helm_ops.go). Structs mirror types-helm.ts.
 */
package backend

import (
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// HelmChartSearchResult - one chart a search found
type HelmChartSearchResult struct {
	Source      string `json:"source"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	AppVersion  string `json:"appVersion"`
	Description string `json:"description"`
	Deprecated  bool   `json:"deprecated"`
	// a chart Artifact Hub lists (source empty): its repository there and marks
	ArtifactHubRepository string `json:"artifactHubRepository"`
	RepositoryURL         string `json:"repositoryUrl"`
	Signed                bool   `json:"signed"`
	Official              bool   `json:"official"`
	VerifiedPublisher     bool   `json:"verifiedPublisher"`
}

// HelmChartSearch - what a search found
type HelmChartSearch struct {
	Results   []HelmChartSearchResult `json:"results"`
	Errors    []string                `json:"errors"`
	Truncated bool                    `json:"truncated"`
}

// HelmChartDetails - one version of a chart
type HelmChartDetails struct {
	Name             string   `json:"name"`
	Version          string   `json:"version"`
	AppVersion       string   `json:"appVersion"`
	Description      string   `json:"description"`
	Readme           string   `json:"readme"`
	ValuesYAML       string   `json:"valuesYaml"`
	ValuesSchemaJSON string   `json:"valuesSchemaJson"`
	KubeVersion      string   `json:"kubeVersion"`
	Deprecated       bool     `json:"deprecated"`
	CRDs             []string `json:"crds"`
	Digest           string   `json:"digest"`
	Home             string   `json:"home"`
	Sources          []string `json:"sources"`
	// a chart from Artifact Hub: its versions, repository, archive and marks
	Versions          []string `json:"versions"`
	RepositoryURL     string   `json:"repositoryUrl"`
	ContentURL        string   `json:"contentUrl"`
	Signed            bool     `json:"signed"`
	Official          bool     `json:"official"`
	VerifiedPublisher bool     `json:"verifiedPublisher"`
}

// SearchHelmCharts finds charts in the chart sources and Artifact Hub.
func (b *ScoutBackend) SearchHelmCharts(query string) (HelmChartSearch, error) {
	resp, err := b.helmClient.SearchHelmCharts(b.serverCtx, &scoutv1.SearchHelmChartsRequest{Query: query})
	if err != nil {
		return HelmChartSearch{}, err
	}
	out := HelmChartSearch{Errors: resp.Errors, Truncated: resp.Truncated, Results: make([]HelmChartSearchResult, 0, len(resp.Results))}
	for _, r := range resp.Results {
		out.Results = append(out.Results, HelmChartSearchResult{
			Source: r.Source, Name: r.Name, Version: r.Version, AppVersion: r.AppVersion, Description: r.Description, Deprecated: r.Deprecated,
			ArtifactHubRepository: r.ArtifactHubRepository, RepositoryURL: r.RepositoryUrl, Signed: r.Signed, Official: r.Official,
			VerifiedPublisher: r.VerifiedPublisher,
		})
	}
	return out, nil
}

// GetHelmChart is one version of a chart from a source or (instead) an
// Artifact Hub repository.
func (b *ScoutBackend) GetHelmChart(source, artifactHubRepository, chart, version string) (HelmChartDetails, error) {
	resp, err := b.helmClient.GetHelmChart(b.serverCtx, &scoutv1.GetHelmChartRequest{
		Source: source, ArtifactHubRepository: artifactHubRepository, Chart: chart, Version: version,
	})
	if err != nil {
		return HelmChartDetails{}, err
	}
	return HelmChartDetails{
		Name: resp.Name, Version: resp.Version, AppVersion: resp.AppVersion, Description: resp.Description,
		Readme: resp.Readme, ValuesYAML: resp.ValuesYaml, ValuesSchemaJSON: resp.ValuesSchemaJson,
		KubeVersion: resp.KubeVersion, Deprecated: resp.Deprecated, CRDs: resp.Crds, Digest: resp.Digest,
		Home: resp.Home, Sources: resp.Sources, Versions: resp.Versions, RepositoryURL: resp.RepositoryUrl,
		ContentURL: resp.ContentUrl, Signed: resp.Signed, Official: resp.Official, VerifiedPublisher: resp.VerifiedPublisher,
	}, nil
}
