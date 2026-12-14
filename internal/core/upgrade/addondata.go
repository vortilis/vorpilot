// addondata.go: the EKS add-ons' versions and the Kubernetes minors each runs
// on, built into the binary (data/eks-addons.json, written by
// scripts/upgrade-data addons from aws eks describe-addon-versions). Nothing
// refreshes it at run time: on EKS the report dates its data by it too.
//
// The lists have holes — a version between a minor's oldest and newest that
// AWS does not list for it — so compatibility is read from the lists, not
// from ranges. Images of some add-ons carry the version without its build
// ("v1.62.0" for add-on "v1.62.0-eksbuild.1"): such a version matches every
// build of its x.y.z. So does a build the lists do not name: AWS rebuilds an
// x.y.z dozens of times and lists only some builds, so a cluster may run one
// newer than the data or one AWS has since withdrawn.
package upgrade

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"time"
)

//go:embed data/eks-addons.json
var eksAddonsJSON []byte

// AddonData is the EKS add-ons' versions, by add-on name ("coredns").
type AddonData struct {
	Date   time.Time
	addons map[string]*addonVersions
}

// addonVersions is one add-on's versions, newest first, and each minor's
// default version.
type addonVersions struct {
	versions []listedVersion
	defaults map[Minor]addonVersion
}

// listedVersion is a version and the minors it runs on.
type listedVersion struct {
	version addonVersion
	minors  minorSet
}

// minorSet is a set of 1.N minors, bit N.
type minorSet uint64

func (s minorSet) has(m Minor) bool {
	return m.Major == 1 && m.Minor >= 0 && m.Minor < 64 && s&(1<<m.Minor) != 0
}

// addonVersion is an add-on version: x.y.z, and its eksbuild number (0 when
// it has none).
type addonVersion struct {
	core  [3]int
	build int
	text  string
}

var (
	addonVersionPattern = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-[0-9A-Za-z.-]+)?$`)
	eksBuildPattern     = regexp.MustCompile(`eksbuild\.(\d+)`)
)

// parseAddonVersion reads "v1.14.7-eksbuild.44", "v1.62.0" or
// "v1.29.0-minimal-eksbuild.1".
func parseAddonVersion(text string) (addonVersion, bool) {
	match := addonVersionPattern.FindStringSubmatch(text)
	if match == nil {
		return addonVersion{}, false
	}
	v := addonVersion{text: text}
	for i := range v.core {
		v.core[i], _ = strconv.Atoi(match[i+1])
	}
	if build := eksBuildPattern.FindStringSubmatch(text); build != nil {
		v.build, _ = strconv.Atoi(build[1])
	}
	return v, true
}

// compare orders versions by x.y.z, then by build when both have one.
func (v addonVersion) compare(o addonVersion) int {
	for i := range v.core {
		if v.core[i] != o.core[i] {
			if v.core[i] < o.core[i] {
				return -1
			}
			return 1
		}
	}
	if v.build == 0 || o.build == 0 || v.build == o.build {
		return 0
	}
	if v.build < o.build {
		return -1
	}
	return 1
}

// isBuildOf: the listed version is the installed one — the same x.y.z and,
// when the installed one names a build, the same build.
func (v addonVersion) isBuildOf(installed addonVersion) bool {
	return v.core == installed.core && (installed.build == 0 || v.build == installed.build)
}

func (v addonVersion) String() string { return v.text }

// compatibility is whether an installed version runs on a minor.
type compatibility int

const (
	compatUnknown compatibility = iota // the data does not tell: nothing for the minor yet, or an unlisted build
	compatYes                          // listed for the minor
	compatOlder                        // older than the oldest listed for the minor
	compatHole                         // listed, not for the minor, between its oldest and newest
	compatNewer                        // newer than the newest listed for the minor
)

// compatibility of installed with minor, from the lists: a minor the data has
// no version for (one EKS does not offer yet) tells nothing.
func (a *addonVersions) compatibility(installed addonVersion, minor Minor) compatibility {
	oldest, ok := a.oldest(minor)
	if !ok {
		return compatUnknown
	}
	if installed.build != 0 && !a.listsBuild(installed) {
		installed.build = 0 // a build the lists do not name: judged by its x.y.z
	}
	listed := false
	for _, entry := range a.versions {
		if !entry.version.isBuildOf(installed) {
			continue
		}
		listed = true
		if entry.minors.has(minor) {
			return compatYes
		}
	}
	newest, _ := a.newest(minor)
	switch {
	case installed.compare(oldest) < 0:
		return compatOlder
	case installed.compare(newest) > 0:
		return compatNewer
	case listed:
		return compatHole
	}
	return compatUnknown
}

// runs: the installed version is not known not to run on minor.
func (c compatibility) runs() bool { return c != compatOlder && c != compatHole }

// lists: the data names installed's x.y.z, some build of it.
func (a *addonVersions) lists(installed addonVersion) bool {
	for _, entry := range a.versions {
		if entry.version.core == installed.core {
			return true
		}
	}
	return false
}

// listsBuild: the data names installed itself (some build of it, for a
// version without one).
func (a *addonVersions) listsBuild(installed addonVersion) bool {
	for _, entry := range a.versions {
		if entry.version.isBuildOf(installed) {
			return true
		}
	}
	return false
}

// oldest is the oldest version listed for minor.
func (a *addonVersions) oldest(minor Minor) (addonVersion, bool) {
	for i := len(a.versions) - 1; i >= 0; i-- {
		if a.versions[i].minors.has(minor) {
			return a.versions[i].version, true
		}
	}
	return addonVersion{}, false
}

// newest is the newest version listed for minor.
func (a *addonVersions) newest(minor Minor) (addonVersion, bool) {
	for _, entry := range a.versions {
		if entry.minors.has(minor) {
			return entry.version, true
		}
	}
	return addonVersion{}, false
}

// defaultFor is the minor's default version.
func (a *addonVersions) defaultFor(minor Minor) (addonVersion, bool) {
	v, ok := a.defaults[minor]
	return v, ok
}

// pick is the version to move to before the control plane goes from from to
// to — never older than installed: to's default when it runs on from too,
// else the newest that runs on both; ok=false when none does.
func (a *addonVersions) pick(from, to Minor, installed addonVersion) (addonVersion, bool) {
	if v, ok := a.defaults[to]; ok && a.runsOn(v, from) && v.compare(installed) >= 0 {
		return v, true
	}
	for _, entry := range a.versions {
		if entry.minors.has(from) && entry.minors.has(to) && entry.version.compare(installed) >= 0 {
			return entry.version, true
		}
	}
	return addonVersion{}, false
}

// after is the version to move to right after the control plane reaches to,
// when none runs on both sides: to's default, else its newest — never older
// than installed.
func (a *addonVersions) after(to Minor, installed addonVersion) (addonVersion, bool) {
	if v, ok := a.defaults[to]; ok && v.compare(installed) >= 0 {
		return v, true
	}
	if v, ok := a.newest(to); ok && v.compare(installed) >= 0 {
		return v, true
	}
	return addonVersion{}, false
}

// covers: the data lists some version of the add-on for minor.
func (a *addonVersions) covers(minor Minor) bool {
	_, ok := a.oldest(minor)
	return ok
}

// runsOn: the listed version v runs on minor.
func (a *addonVersions) runsOn(v addonVersion, minor Minor) bool {
	for _, entry := range a.versions {
		if entry.version.text == v.text {
			return entry.minors.has(minor)
		}
	}
	return false
}

// coversAny: some add-on has a version listed for minor (EKS offers it).
func (d *AddonData) coversAny(minor Minor) bool {
	for _, addon := range d.addons {
		if addon.covers(minor) {
			return true
		}
	}
	return false
}

// Addon returns an add-on's versions (nil when the data has none).
func (d *AddonData) Addon(name string) *addonVersions {
	if d == nil {
		return nil
	}
	return d.addons[name]
}

type addonFile struct {
	Date   string                     `json:"date"`
	Addons map[string]addonFileRecord `json:"addons"`
}

type addonFileRecord struct {
	Defaults map[string]string  `json:"defaults"`
	Versions []addonFileVersion `json:"versions"`
}

type addonFileVersion struct {
	Version string   `json:"version"`
	Minors  []string `json:"minors"`
}

// parseAddonData reads the add-on data; any version or minor that does not
// parse fails it, as the generator would have.
func parseAddonData(data []byte) (*AddonData, error) {
	var file addonFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("add-on data: %w", err)
	}
	date, err := time.Parse(time.DateOnly, file.Date)
	if err != nil {
		return nil, fmt.Errorf("add-on data date: %w", err)
	}
	out := &AddonData{Date: date, addons: map[string]*addonVersions{}}
	for name, record := range file.Addons {
		addon, err := parseAddonRecord(record)
		if err != nil {
			return nil, fmt.Errorf("add-on data %s: %w", name, err)
		}
		out.addons[name] = addon
	}
	return out, nil
}

func parseAddonRecord(record addonFileRecord) (*addonVersions, error) {
	addon := &addonVersions{defaults: map[Minor]addonVersion{}}
	for _, raw := range record.Versions {
		version, ok := parseAddonVersion(raw.Version)
		if !ok {
			return nil, fmt.Errorf("bad version %q", raw.Version)
		}
		var minors minorSet
		for _, text := range raw.Minors {
			minor, ok := ParseMinor(text)
			if !ok || minor.Major != 1 || minor.Minor >= 64 {
				return nil, fmt.Errorf("%s: bad minor %q", raw.Version, text)
			}
			minors |= 1 << minor.Minor
		}
		addon.versions = append(addon.versions, listedVersion{version: version, minors: minors})
	}
	sort.SliceStable(addon.versions, func(i, j int) bool { // newest first
		a, b := addon.versions[i].version, addon.versions[j].version
		if a.core != b.core {
			return a.compare(b) > 0
		}
		return a.build > b.build
	})
	for text, raw := range record.Defaults {
		minor, ok := ParseMinor(text)
		version, parsed := parseAddonVersion(raw)
		if !ok || !parsed {
			return nil, fmt.Errorf("bad default %q for %q", raw, text)
		}
		addon.defaults[minor] = version
	}
	return addon, nil
}
