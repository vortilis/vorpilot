// fullrender.go rebuilds the chart of a release for a full render: the parent
// as the release stores it plus its fetched subcharts. Helm's last render
// renamed an aliased dependency to its alias in the stored Chart.yaml; left so,
// the fetched chart (named as itself) would match no dependency and Helm would
// render it unaliased, unconditionally. So each dependency gets the chart's
// own name back and Helm aliases it again, conditions and tags applying.
package ops

import (
	"fmt"

	chart "helm.sh/helm/v4/pkg/chart/v2"
)

// withSubcharts is stored with subcharts as its dependencies, one per
// Chart.yaml dependency in order. stored is the release's own copy, read for
// this operation: changing it in place touches nothing else.
func withSubcharts(stored *chart.Chart, subcharts []*chart.Chart) (*chart.Chart, error) {
	if stored.Metadata == nil || len(stored.Metadata.Dependencies) != len(subcharts) {
		return nil, fmt.Errorf("the chart has %d dependencies, %d subcharts were fetched", dependencyCount(stored), len(subcharts))
	}
	for i, dep := range stored.Metadata.Dependencies {
		sub := subcharts[i]
		if sub == nil || sub.Metadata == nil {
			return nil, fmt.Errorf("subchart %s was not fetched", dep.Name)
		}
		// Helm matches a dependency by name and by its range, which the
		// fetched version (the lock's, or one chosen within the range) fits.
		dep.Name = sub.Name()
		stored.AddDependency(sub)
	}
	return stored, nil
}

func dependencyCount(c *chart.Chart) int {
	if c.Metadata == nil {
		return 0
	}
	return len(c.Metadata.Dependencies)
}
