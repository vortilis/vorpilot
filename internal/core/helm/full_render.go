// full_render.go plans a full render of a release whose subcharts Helm did not
// keep: which charts to fetch, from where, at which version. Helm stores the
// parent only, its dependencies as the last render left them — an aliased one
// renamed to its alias, a disabled one dropped (only Chart.lock still names
// it) — so the plan covers the enabled dependencies, each with the chart's own
// name from the lock, and lists the disabled ones apart: their condition and
// alias are gone, values cannot turn them on again.
//
// The version is the lock's when the lock pins it, else the dependency's range,
// to be resolved against its repository and confirmed by the user. The
// version the cluster runs now comes from the helm.sh/chart label of the
// subchart's objects, when its templates set it.
package helm

import (
	"fmt"
	"strings"
)

// SubchartFetch is one subchart a full render needs.
type SubchartFetch struct {
	// Index is the dependency's position in the chart's Chart.yaml
	// dependencies (as the release stores them).
	Index      int
	Name       string // the chart's own name
	ValuesKey  string // alias, else name: where its values and templates live
	Repository string
	// Version is the lock's exact version when Locked, else the range.
	Version string
	Locked  bool
	// Installed is the version the current manifest's objects carry; "" when
	// none says.
	Installed string
}

// FullRenderPlan lists what a full render of chart (with manifest, the
// latest revision's) fetches, and the disabled subcharts it cannot bring
// back. reason is why a full render is impossible ("" when it is not): a
// subchart with no repository to fetch it from.
func FullRenderPlan(chart Chart, manifest string) (fetches []SubchartFetch, disabled []string, reason string) {
	installed := installedSubchartVersions(manifest)
	subs := Subcharts(chart)
	for i, sub := range subs {
		if i >= len(chart.Metadata.Dependencies) {
			disabled = append(disabled, sub.Name)
			continue
		}
		if !fetchable(sub.Repository) {
			repo := sub.Repository
			if repo == "" {
				repo = "no repository"
			}
			return nil, nil, fmt.Sprintf("subchart %s comes from %s, which Helm keeps no copy of", sub.ValuesKey, repo)
		}
		fetch := SubchartFetch{
			Index: i, Name: sub.Name, ValuesKey: sub.ValuesKey, Repository: sub.Repository,
			Version: sub.Version, Installed: installed[sub.ValuesKey],
		}
		version, locked := lockedVersion(chart, sub)
		if locked {
			fetch.Version, fetch.Locked = version, true
		} else if alias := chart.Metadata.Dependencies[i].Alias; alias != "" {
			// Helm stored the alias as the name: with no lock entry to name the
			// chart, fetching by the alias would bring another chart, or none.
			return nil, nil, fmt.Sprintf("subchart %s is an alias and Chart.lock does not name its chart", alias)
		}
		fetches = append(fetches, fetch)
	}
	return fetches, disabled, ""
}

// fetchable: a repository a chart can be downloaded from by address or by a
// repository's name (`@name`, `alias:name`).
func fetchable(repository string) bool {
	for _, prefix := range []string{"https://", "http://", "oci://", "@", "alias:"} {
		if strings.HasPrefix(repository, prefix) {
			return true
		}
	}
	return false
}

// lockedVersion is the version the chart's lock pins for sub.
func lockedVersion(chart Chart, sub Subchart) (string, bool) {
	if chart.Lock == nil {
		return "", false
	}
	for _, entry := range chart.Lock.Dependencies {
		if entry.Name == sub.Name && entry.Repository == sub.Repository {
			return entry.Version, true
		}
	}
	return "", false
}

// installedSubchartVersions maps a first-level subchart's directory name to
// the version its objects' helm.sh/chart label carries ("<name>-<version>").
func installedSubchartVersions(manifest string) map[string]string {
	out := map[string]string{}
	for _, object := range SplitManifest(manifest) {
		if object.Subchart == "" || strings.Contains(object.Subchart, "/") || object.ChartLabel == "" {
			continue
		}
		if _, seen := out[object.Subchart]; seen {
			continue
		}
		if version, ok := strings.CutPrefix(object.ChartLabel, object.Subchart+"-"); ok {
			out[object.Subchart] = version
		}
	}
	return out
}
