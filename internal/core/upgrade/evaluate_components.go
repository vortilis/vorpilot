// evaluate_components.go: the recognised components (components.go) against
// each step: the EKS add-ons here, by the add-on data (addondata.go); the
// third-party ones in evaluate_thirdparty.go. An add-on version older than the
// data lists for a step's target, or in a hole of its list, is a Blocker on
// the first such step: move to a version that runs on both sides before the
// control plane goes (never an older one), or right after it when none does.
// Where the data does not tell — a minor EKS does not offer yet, a build newer
// than the data — nothing is judged and the coverage says so. kube-proxy
// follows the control plane after each step by its minor (its window is the
// kube-proxy check's). Being behind the default version is no finding: the
// default is the newest almost everywhere, so the Components section shows it.
package upgrade

import (
	"fmt"
	"sort"
	"strings"
)

// kubeProxyAddon is the add-on whose minor follows the control plane.
const kubeProxyAddon = "kube-proxy"

// srcEKSAddons is where the EKS add-ons and their versions are described.
const srcEKSAddons = "https://docs.aws.amazon.com/eks/latest/userguide/workloads-add-ons-available-eks.html"

// componentReading is a component as the evaluation reads it.
type componentReading struct {
	facts   ComponentFacts
	rule    *componentRule
	addon   *addonVersions // an EKS add-on's versions
	version addonVersion
	known   bool // the version can be judged
}

// components judges every recognised component; the Components section.
func (e *evaluation) components() []Component {
	var out []Component
	for _, facts := range e.facts.Components {
		rule := componentRuleOf(facts.ID)
		if rule == nil {
			continue
		}
		component := Component{
			ID: facts.ID, Title: rule.title, Version: facts.Version, Image: facts.Image,
			Install: facts.Install, HelmRelease: facts.HelmRelease, Workloads: facts.Workloads,
		}
		if rule.thirdParty() {
			e.thirdPartyComponent(&component, facts, rule)
		} else {
			e.addonComponent(&component, facts, rule)
		}
		out = append(out, component)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Title < out[j].Title })
	return out
}

// addonComponent judges an EKS add-on.
func (e *evaluation) addonComponent(component *Component, facts ComponentFacts, rule *componentRule) {
	reading := componentReading{facts: facts, rule: rule, addon: e.addons.Addon(rule.addon)}
	component.Source = srcEKSAddons
	reading.version, reading.known, component.VersionNote = readComponentVersion(facts, rule, reading.addon)
	if !reading.known {
		e.unjudgedVersions[facts.ID] = component.VersionNote
	}
	if reading.addon != nil {
		if def, ok := reading.addon.defaultFor(e.current); ok {
			component.Default = def.text
		}
	}
	minors := []Minor{e.current}
	for _, step := range e.steps {
		component.Steps = append(component.Steps, reading.onStep(step))
		minors = append(minors, step.To)
	}
	if reading.known {
		e.componentFindings(reading, component.Steps)
		if note := reading.unjudged(minors, day(e.addons.Date)); note != "" {
			e.componentNotes = append(e.componentNotes, note)
		}
	}
}

// readComponentVersion is the version to judge; known=false with why not.
func readComponentVersion(facts ComponentFacts, rule *componentRule, addon *addonVersions) (addonVersion, bool, string) {
	version, parsed := parseAddonVersion(facts.Version)
	switch {
	case facts.Version == "":
		return version, false, "The image is named by digest alone: its version is unknown."
	case !parsed:
		return version, false, "The image tag is not a version."
	case addon == nil:
		return version, false, "The add-on data has no versions of it."
	case rule.listedOnly && !addon.lists(version):
		return version, false, "The image tag is not a version EKS lists for this add-on."
	}
	return version, true, ""
}

// onStep is the component on one step. kube-proxy follows the control plane
// by its minor, whatever the lists say of its build.
func (r componentReading) onStep(step Step) ComponentStep {
	status := ComponentStep{To: step.To, Status: ComponentUnknown}
	if !r.known {
		return status
	}
	compat := r.addon.compatibility(r.version, step.To)
	switch {
	case !compat.runs():
		status.Status = ComponentIncompatible
		if wanted, ok := r.addon.pick(step.From, step.To, r.version); ok {
			status.Wanted, status.Timing = wanted.text, TimingBeforeControlPlane
		} else if wanted, ok := r.addon.after(step.To, r.version); ok {
			status.Wanted, status.Timing = wanted.text, TimingAfterControlPlane
		}
	case compat == compatYes:
		status.Status = ComponentOK
	}
	if r.rule.id == kubeProxyAddon && compat.runs() && r.version.core[0] == 1 && r.version.core[1] < step.To.Minor {
		status.Status, status.Timing = ComponentUpdate, TimingAfterControlPlane
		if def, ok := r.addon.defaultFor(step.To); ok {
			status.Wanted = def.text
		}
	}
	return status
}

// notListed says why the version does not run on minor (compat older or a hole).
func (r componentReading) notListed(compat compatibility, minor Minor) string {
	if oldest, ok := r.addon.oldest(minor); ok && compat == compatOlder {
		return fmt.Sprintf("EKS lists %s and later for %s.", oldest, minor)
	}
	return fmt.Sprintf("EKS does not list it for %s, though it lists older and newer versions.", minor)
}

// unjudged says on which of minors the data does not tell, and why; "" when
// it tells on all. Minors the data has nothing for are the coverage's to say.
func (r componentReading) unjudged(minors []Minor, date string) string {
	var newer, unlisted []string
	for _, minor := range minors {
		if !r.addon.covers(minor) {
			continue
		}
		switch r.addon.compatibility(r.version, minor) {
		case compatNewer:
			newer = append(newer, minor.String())
		case compatUnknown:
			unlisted = append(unlisted, minor.String())
		}
	}
	switch {
	case len(newer) > 0:
		return fmt.Sprintf("%s %s is newer than any version the add-on data (as of %s) lists for %s.",
			r.rule.title, r.facts.Version, date, strings.Join(newer, ", "))
	case len(unlisted) > 0:
		return fmt.Sprintf("%s %s is not a build the add-on data (as of %s) lists for %s.",
			r.rule.title, r.facts.Version, date, strings.Join(unlisted, ", "))
	}
	return ""
}

// componentFindings: kube-proxy's lag behind the control plane now and its
// update after each step; any other component's first step it does not run
// on, or the cluster as it is when it does not run on the current minor and no
// step says so.
func (e *evaluation) componentFindings(r componentReading, steps []ComponentStep) {
	if r.rule.id == kubeProxyAddon {
		e.kubeProxyLag(r)
		for _, step := range steps {
			if step.Status == ComponentUpdate {
				e.add(r.kubeProxyFinding(step))
			}
		}
		return
	}
	for i, step := range steps {
		if step.Status == ComponentIncompatible {
			e.add(r.incompatibleFinding(e.steps[i], step, e.current))
			return
		}
	}
	if now := r.addon.compatibility(r.version, e.current); !now.runs() {
		finding := r.finding(Finding{
			Severity: SeverityWarning,
			Title:    fmt.Sprintf("%s %s is not a version EKS lists for %s", r.rule.title, r.facts.Version, e.current),
			Detail:   r.notListed(now, e.current),
		})
		if wanted, ok := r.addon.after(e.current, r.version); ok {
			finding.Action = upperFirst(r.update(wanted.text)) + "."
		}
		e.add(finding)
	}
}

// kubeProxyLag: kube-proxy on an older minor than the control plane already
// (an update skipped after an earlier upgrade), whatever the target.
func (e *evaluation) kubeProxyLag(r componentReading) {
	if r.version.core[0] != 1 || r.version.core[1] >= e.current.Minor || e.current.Major != 1 {
		return
	}
	finding := r.finding(Finding{
		Severity: SeverityWarning,
		Title:    "kube-proxy lags the control plane",
		Detail:   fmt.Sprintf("kube-proxy runs %s on a %s control plane; its minor follows the control plane's.", r.facts.Version, e.current),
	})
	if def, ok := r.addon.defaultFor(e.current); ok {
		finding.Action = upperFirst(r.update(def.text)) + "."
	}
	e.add(finding)
}

func (r componentReading) incompatibleFinding(step Step, status ComponentStep, current Minor) Finding {
	finding := r.finding(Finding{
		Severity: SeverityBlocker, Step: step.To, Timing: status.Timing,
		Title: fmt.Sprintf("%s %s does not run on %s", r.rule.title, r.facts.Version, step.To),
	})
	finding.Detail = r.notListed(r.addon.compatibility(r.version, step.To), step.To)
	if !r.addon.compatibility(r.version, current).runs() {
		finding.Detail += fmt.Sprintf(" It is not a version EKS lists for %s either.", current)
	}
	switch {
	case status.Wanted == "":
		finding.Action = fmt.Sprintf("Update %s to a version EKS lists for %s.", r.rule.title, step.To)
	case status.Timing == TimingAfterControlPlane:
		finding.Severity = SeverityWarning
		finding.Action = fmt.Sprintf("No version EKS lists runs on both %s and %s: right after upgrading the control plane to %s, %s.",
			step.From, step.To, step.To, r.update(status.Wanted))
	default:
		finding.Action = fmt.Sprintf("Before upgrading the control plane to %s, %s.", step.To, r.update(status.Wanted))
	}
	return finding
}

func (r componentReading) kubeProxyFinding(status ComponentStep) Finding {
	finding := r.finding(Finding{
		Severity: SeverityWarning, Step: status.To, Timing: TimingAfterControlPlane,
		Title:  fmt.Sprintf("Update kube-proxy after the control plane upgrade to %s", status.To),
		Detail: fmt.Sprintf("kube-proxy runs %s; its minor follows the control plane's.", r.facts.Version),
	})
	finding.Action = fmt.Sprintf("After upgrading the control plane to %s, %s.", status.To, r.update(firstNonEmpty(status.Wanted, "the "+status.To.String()+" version")))
	return finding
}

// finding fills what every component finding has: the check, the image and
// how the component was installed, its workloads.
func (r componentReading) finding(finding Finding) Finding {
	finding.Check = CheckComponents
	finding.Evidence = []string{fmt.Sprintf("Image %s.", r.facts.Image), r.installedText()}
	for _, ref := range r.facts.Workloads {
		finding.addObject(ref)
	}
	return finding
}

func (r componentReading) installedText() string {
	switch r.facts.Install {
	case InstallAddon:
		return "Installed as an EKS add-on."
	case InstallHelm:
		return fmt.Sprintf("Installed by the Helm release %s.", r.facts.HelmRelease)
	}
	if r.rule.thirdParty() {
		return "Installed without Helm."
	}
	return "Not installed as an EKS add-on."
}

// update says how to move the component to version, by how it was installed.
func (r componentReading) update(version string) string {
	switch r.facts.Install {
	case InstallAddon:
		if r.rule.thirdParty() {
			return fmt.Sprintf("update its EKS add-on so that %s runs %s", r.rule.title, version)
		}
		return fmt.Sprintf("update the %s add-on to %s", r.rule.addon, version)
	case InstallHelm:
		return fmt.Sprintf("upgrade the Helm release %s so that %s runs %s", r.facts.HelmRelease, r.rule.title, version)
	}
	if r.rule.thirdParty() {
		return fmt.Sprintf("update %s to %s", r.rule.title, version)
	}
	return fmt.Sprintf("update %s to %s (or move it to the EKS add-on)", r.rule.title, version)
}

// componentsCoverage is the coverage of the component check: what was read,
// and why some versions could not be judged.
func (e *evaluation) componentsCoverage(components []Component) Coverage {
	coverage := withCheck(e.facts.ComponentsCoverage, CheckComponents)
	var notes []string
	if coverage.Note != "" {
		notes = append(notes, coverage.Note)
	}
	if e.facts.Platform == PlatformEKS {
		notes = append(notes, e.addonDataNotes(&coverage)...)
	}
	if helm := e.facts.HelmCoverage.State; helm != CoverageChecked && helm != "" {
		notes = append(notes, "Not every Helm release was read: a component known only by its chart may be missing.")
	}
	for _, component := range components {
		if note, ok := e.unjudgedVersions[component.ID]; ok && note != "" {
			notes = append(notes, fmt.Sprintf("%s: %s", component.Title, lower(note)))
		}
	}
	coverage.Note = strings.Join(append(notes, e.componentNotes...), " ")
	return coverage
}

// addonDataNotes say how far the EKS add-on data goes; with none, the
// coverage is partial at best.
func (e *evaluation) addonDataNotes(coverage *Coverage) []string {
	if e.addons == nil {
		if coverage.State == CoverageChecked {
			coverage.State = CoveragePartial
		}
		return []string{"No EKS add-on data: the EKS add-ons are not judged."}
	}
	notes := []string{fmt.Sprintf("EKS add-on versions as of %s.", day(e.addons.Date))}
	var uncovered []string
	for _, step := range e.steps {
		if !e.addons.coversAny(step.To) {
			uncovered = append(uncovered, step.To.String())
		}
	}
	if len(uncovered) > 0 {
		notes = append(notes, fmt.Sprintf("No EKS add-on versions for %s yet: the EKS add-ons are not judged there.", strings.Join(uncovered, ", ")))
	}
	return notes
}
