// subcharts.go lists a release's first-level subcharts from what Helm keeps:
// the enabled ones from the chart's dependencies (renamed to their alias by
// Helm), each matched to its Chart.lock entry for the chart's own name, and
// the disabled ones from the lock entries left over — Helm drops a disabled
// subchart from the dependencies, so its name, version and repository are all
// the release still tells of it.
package helm

import "github.com/Masterminds/semver/v3"

// Subchart is one first-level subchart of a release.
type Subchart struct {
	Name       string // the chart's own name
	Alias      string
	Version    string
	Repository string
	Condition  string
	Tags       []string // nil for a disabled one: the lock keeps no tags
	Enabled    bool
	ValuesKey  string // "" for a disabled one: the lock keeps no alias
}

// Subcharts lists the chart's subcharts, enabled first, in the chart's order.
func Subcharts(chart Chart) []Subchart {
	var pool []Dependency
	if chart.Lock != nil {
		pool = append(pool, chart.Lock.Dependencies...)
	}
	out := make([]Subchart, 0, len(chart.Metadata.Dependencies)+len(pool))
	for _, dep := range chart.Metadata.Dependencies {
		sub := Subchart{
			Name: dep.Name, Alias: dep.Alias, Version: dep.Version, Repository: dep.Repository,
			Condition: dep.Condition, Tags: dep.Tags, Enabled: dep.Enabled, ValuesKey: dep.ValuesKey(),
		}
		if i := lockEntryFor(pool, dep); i >= 0 {
			sub.Name = pool[i].Name
			pool = append(pool[:i], pool[i+1:]...)
		}
		if sub.Alias == sub.Name {
			sub.Alias = ""
		}
		out = append(out, sub)
	}
	for _, dep := range pool {
		out = append(out, Subchart{Name: dep.Name, Version: dep.Version, Repository: dep.Repository})
	}
	return out
}

// lockEntryFor is the lock entry of dep: its own name if dep was not aliased,
// else the same repository and version (the lock pins the version the
// dependency resolved to), else the only chart version of that repository
// in dep's range (an aliased dependency asking for a range; one chart aliased
// twice has an entry per alias, alike, so the first serves); -1 when none or
// several charts or versions match.
func lockEntryFor(pool []Dependency, dep Dependency) int {
	for i, entry := range pool {
		if entry.Name == dep.Name && entry.Repository == dep.Repository {
			return i
		}
	}
	for i, entry := range pool {
		if entry.Repository == dep.Repository && entry.Version == dep.Version {
			return i
		}
	}
	constraint, err := semver.NewConstraint(dep.Version)
	if err != nil {
		return -1
	}
	found := -1
	for i, entry := range pool {
		version, err := semver.NewVersion(entry.Version)
		if entry.Repository != dep.Repository || err != nil || !constraint.Check(version) {
			continue
		}
		switch {
		case found < 0:
			found = i
		case pool[found].Name != entry.Name || pool[found].Version != entry.Version:
			return -1 // ambiguous: two charts, or two versions, of that repository fit
		}
	}
	return found
}
