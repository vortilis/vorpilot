// collect_helm.go: the releases' current revisions (helm.Reader), each reduced
// to its chart's kubeVersion and the manifest kinds whose version the cluster
// no longer serves, the lifecycle table lists, or is not its group's preferred
// one (an add-on's deprecated version is such) — the rest of a manifest is
// dropped as it is read, and Check prunes what no finding uses. Every
// release's chart and appVersion is kept apart, for the components a chart
// tells (components.go).
package upgrade

import (
	"context"
	"fmt"
	"sort"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"vortilis.com/vorpilot/internal/core/helm"
)

// collectHelm reads the current revision of every release, and every
// release's chart by namespace/name.
func collectHelm(ctx context.Context, source HelmSource, served ServedAPIs, opts Options) ([]HelmReleaseFacts, map[string]HelmChart, Coverage) {
	if source == nil {
		return nil, nil, Coverage{State: CoverageNoData, Note: "No Helm reader for this cluster."}
	}
	table := lifecycle()
	var releases []HelmReleaseFacts
	charts := map[string]HelmChart{}
	scan, err := source.CurrentReleases(ctx, opts.HelmReleaseLimit, func(release helm.CurrentRelease) {
		charts[release.Namespace+"/"+release.Name] = HelmChart{Name: release.Chart.Name, AppVersion: release.Chart.AppVersion}
		if facts, keep := helmFacts(release, served, table); keep {
			releases = append(releases, facts)
		}
	})
	if err != nil {
		return releases, charts, partialOf(err, "read Helm releases", scan.Read, scan.Releases)
	}
	return releases, charts, helmCoverage(scan)
}

// helmFacts reduces a release; keep=false when nothing in it matters.
func helmFacts(release helm.CurrentRelease, served ServedAPIs, table *apiTable) (HelmReleaseFacts, bool) {
	facts := HelmReleaseFacts{
		Namespace: release.Namespace, Name: release.Name, Revision: release.Revision, Status: release.Status,
		Chart: release.Chart.Name, ChartVersion: release.Chart.Version, AppVersion: release.Chart.AppVersion,
		KubeVersion: release.Chart.KubeVersion,
	}
	kinds := map[schema.GroupVersionKind]*HelmKind{}
	for _, object := range release.Objects {
		gv, err := schema.ParseGroupVersion(object.APIVersion)
		if err != nil || object.Kind == "" {
			continue
		}
		gvk := gv.WithKind(object.Kind)
		_, inTable := table.lookup(gvk)
		preferred := served.Preferred[gvk.Group] == gvk.Version
		if served.Serves(gvk) && !inTable && preferred {
			continue
		}
		kind := kinds[gvk]
		if kind == nil {
			kind = &HelmKind{GVK: gvk}
			kinds[gvk] = kind
		}
		if len(kind.Objects) >= maxObjects {
			kind.More++
			continue
		}
		namespace := object.Namespace
		if namespace == "" && served.resources[gvk].namespaced {
			namespace = release.Namespace // a template that leaves it out installs into the release's
		}
		kind.Objects = append(kind.Objects, HelmObject{Namespace: namespace, Name: object.Name})
	}
	for _, kind := range kinds {
		facts.Kinds = append(facts.Kinds, *kind)
	}
	sort.Slice(facts.Kinds, func(i, j int) bool { return facts.Kinds[i].GVK.String() < facts.Kinds[j].GVK.String() })
	return facts, len(facts.Kinds) > 0 || facts.KubeVersion != ""
}

// helmCoverage says how much of the releases was read.
func helmCoverage(scan helm.ReleaseScan) Coverage {
	coverage := Coverage{State: CoverageChecked, Scanned: scan.Read, Total: scan.Releases}
	var notes []string
	if scan.NamespaceByNamespace {
		notes = append(notes, "Only the namespaces where you may read Secrets.")
	}
	if scan.Limited {
		notes = append(notes, fmt.Sprintf("Only the first %d releases.", scan.Read+scan.Unreadable))
	}
	if scan.Unreadable > 0 {
		notes = append(notes, fmt.Sprintf("%d %s could not be read.", scan.Unreadable, plural(scan.Unreadable, "release", "releases")))
	}
	if len(notes) > 0 {
		coverage.State = CoveragePartial
		for i, note := range notes {
			if i > 0 {
				coverage.Note += " "
			}
			coverage.Note += note
		}
	}
	return coverage
}
