// helmconfig.go reads the chart repositories the user set up with
// `helm repo add` (repositories.yaml, where Helm itself keeps them:
// HELM_REPOSITORY_CONFIG, else Helm's config directory). Desktop only, and
// read-only: the app never writes the user's Helm files. OCI registries have
// no list in Helm's files (registry/config.json holds credentials per host,
// not repositories), so on Desktop a chart installed from an OCI repository
// is matched by no source until the app keeps a list of its own.
package sources

import (
	"errors"
	"io/fs"
	"os"

	"helm.sh/helm/v4/pkg/helmpath"
	repo "helm.sh/helm/v4/pkg/repo/v1"
)

// HelmRepositoriesPath is where the user's Helm keeps its repositories.
func HelmRepositoriesPath() string {
	if path := os.Getenv("HELM_REPOSITORY_CONFIG"); path != "" {
		return path
	}
	return helmpath.ConfigPath("repositories.yaml")
}

// LoadHelmRepositories reads path; a missing file is no repositories.
// Credentials stay in memory, for the requests to that repository only.
func LoadHelmRepositories(path string) ([]Source, error) {
	file, err := repo.LoadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]Source, 0, len(file.Repositories))
	for _, entry := range file.Repositories {
		if entry == nil {
			continue
		}
		source := Source{
			Name: entry.Name, Kind: KindHTTP, URL: entry.URL,
			Username: entry.Username, Password: entry.Password, Origin: "helm",
			// The user's own machine reaches what the user reaches.
			AllowInternal: true,
		}
		if source.Validate() == nil {
			out = append(out, source)
		}
	}
	return out, nil
}
