// evaluate_thirdparty.go: third-party components (components.go) against each
// step, by what their projects declare (componentdata.go). A target the
// project says the version does not work on is a Blocker; one it does not
// declare, a Warning — said once, on the first step that is either (a Blocker
// first): move to the oldest release that declares both sides of the step
// before the control plane goes, or right after it when none does; never an
// older one. A target below the range's lowest minor (the version ahead of
// the cluster) shows as not declared but is no finding: the upgrade mends it.
// A version newer than the table knows is not judged, and the coverage says
// so. cluster-autoscaler follows the control plane's minor after
// each step, as kube-proxy does. A retired project (ingress-nginx) is a
// Warning whatever the target.
package upgrade

import "fmt"

// compatPlace is where a version falls in a table.
type compatPlace int

const (
	placeIn    compatPlace = iota
	placeOlder             // older than the oldest range
	placeNewer             // a line past the newest range
)

// rangeOf is the range of v (-1 when older than all) and where v falls.
func (t *compatTable) rangeOf(v addonVersion) (int, compatPlace) {
	if v.compare(t.ranges[0].from) < 0 {
		return -1, placeOlder
	}
	i := len(t.ranges) - 1
	for i > 0 && v.compare(t.ranges[i].from) < 0 {
		i--
	}
	newest := t.ranges[i].from
	if i == len(t.ranges)-1 && !t.openEnded && (v.core[0] != newest.core[0] || v.core[1] != newest.core[1]) {
		return i, placeNewer
	}
	return i, placeIn
}

// declares: the range is declared for minor.
func (r *compatRange) declares(minor Minor) bool {
	return (r.min.IsZero() || !minor.Less(r.min)) && (r.max.IsZero() || !r.max.Less(minor))
}

// breaksOn: the project says the range does not work on minor.
func (r *compatRange) breaksOn(minor Minor) bool { return !r.breaks.IsZero() && !minor.Less(r.breaks) }

// fits: declared for minor and not said to break there.
func (r *compatRange) fits(minor Minor) bool { return r.declares(minor) && !r.breaksOn(minor) }

// declaredText is what the range is declared for ("Kubernetes 1.29 to 1.33").
func (r *compatRange) declaredText() string {
	switch {
	case r.min.IsZero() && r.max.IsZero():
		return "every Kubernetes version"
	case r.max.IsZero():
		return fmt.Sprintf("Kubernetes %s and later", r.min)
	case r.min.IsZero():
		return fmt.Sprintf("Kubernetes %s and earlier", r.max)
	}
	return fmt.Sprintf("Kubernetes %s to %s", r.min, r.max)
}

// status is how the version in range i (at place) fares on minor. One older
// than the table is not declared past what the oldest range declares.
func (t *compatTable) status(i int, place compatPlace, minor Minor) ComponentStatus {
	switch place {
	case placeNewer:
		return ComponentUnknown
	case placeOlder:
		if oldest := &t.ranges[0]; !oldest.max.IsZero() && oldest.max.Less(minor) {
			return ComponentNotDeclared
		}
		return ComponentUnknown
	}
	r := &t.ranges[i]
	switch {
	case r.breaksOn(minor):
		return ComponentIncompatible
	case r.declares(minor):
		return ComponentOK
	}
	return ComponentNotDeclared
}

// tooOld: the version in range i (at place) is not declared for minor because
// minor is past its range — the way an upgrade goes. Below a range's lowest
// minor the version is newer than the cluster: an upgrade only mends that.
func (t *compatTable) tooOld(i int, place compatPlace, minor Minor) bool {
	switch place {
	case placeOlder:
		oldest := &t.ranges[0]
		return !oldest.max.IsZero() && oldest.max.Less(minor)
	case placeIn:
		r := &t.ranges[i]
		return !r.max.IsZero() && r.max.Less(minor)
	}
	return false
}

// anyFits: some range of the table fits minor.
func (t *compatTable) anyFits(minor Minor) bool {
	for i := range t.ranges {
		if t.ranges[i].fits(minor) {
			return true
		}
	}
	return false
}

// pick is the oldest range after range i that fits to: one that fits from
// too is due before the control plane upgrade; else the oldest that fits to,
// right after it.
func (t *compatTable) pick(i int, from, to Minor) (int, Timing, bool) {
	after := -1
	for j := i + 1; j < len(t.ranges); j++ {
		if !t.ranges[j].fits(to) {
			continue
		}
		if t.ranges[j].fits(from) {
			return j, TimingBeforeControlPlane, true
		}
		if after < 0 {
			after = j
		}
	}
	if after >= 0 {
		return after, TimingAfterControlPlane, true
	}
	return -1, TimingNone, false
}

// partyReading is a third-party component as the evaluation reads it.
type partyReading struct {
	componentReading
	index int
	place compatPlace
}

// thirdPartyComponent judges a third-party component.
func (e *evaluation) thirdPartyComponent(component *Component, facts ComponentFacts, rule *componentRule) {
	r := partyReading{componentReading: componentReading{facts: facts, rule: rule}}
	component.Source = clusterAutoscalerData.source
	if rule.compat != nil {
		component.Source = rule.compat.source
	}
	r.version, r.known, component.VersionNote = readPartyVersion(facts, rule)
	if !r.known {
		e.unjudgedVersions[facts.ID] = component.VersionNote
	} else if rule.compat != nil {
		r.index, r.place = rule.compat.rangeOf(r.version)
	}
	for _, step := range e.steps {
		component.Steps = append(component.Steps, r.onStep(step))
	}
	if r.known {
		e.partyFindings(r, component.Steps)
		switch r.place {
		case placeNewer:
			e.componentNotes = append(e.componentNotes, fmt.Sprintf("%s %s is newer than any release its compatibility data (checked %s) knows.",
				rule.title, facts.Version, rule.compat.checked))
		case placeOlder:
			e.componentNotes = append(e.componentNotes, fmt.Sprintf(
				"%s %s is older than any release its compatibility data (checked %s) knows: it is judged only past the oldest release's minors.",
				rule.title, facts.Version, rule.compat.checked))
		}
	}
	if rule.retired != nil {
		e.add(r.retiredFinding())
	}
}

// readPartyVersion is the version to judge; known=false with why not. A
// version from the chart says so.
func readPartyVersion(facts ComponentFacts, rule *componentRule) (addonVersion, bool, string) {
	version, parsed := parseAddonVersion(facts.Version)
	switch {
	case facts.FromChart && facts.Version == "":
		return version, false, "Neither the image nor its Helm chart names a version."
	case facts.Version == "":
		return version, false, "The image is named by digest alone: its version is unknown."
	case !parsed && facts.FromChart:
		return version, false, "The Helm chart's appVersion is not a version."
	case !parsed:
		return version, false, "The image tag is not a version."
	case rule.compat == nil && version.core[0] != 1:
		return version, false, "The image tag is not a Kubernetes minor's release."
	case facts.FromChart:
		return version, true, "The version is the Helm chart's appVersion."
	}
	return version, true, ""
}

// onStep is the component on one step.
func (r partyReading) onStep(step Step) ComponentStep {
	status := ComponentStep{To: step.To, Status: ComponentUnknown}
	switch {
	case !r.known:
		return status
	case r.rule.compat == nil:
		return r.autoscalerStep(step)
	}
	table := r.rule.compat
	status.Status = table.status(r.index, r.place, step.To)
	if status.Status == ComponentNotDeclared || status.Status == ComponentIncompatible {
		if j, timing, ok := table.pick(r.index, step.From, step.To); ok {
			status.Wanted, status.Timing = table.ranges[j].since, timing
		}
	}
	return status
}

// autoscalerStep: cluster-autoscaler's release for the target is due right
// after the control plane; one newer than the target is not declared for it.
func (r partyReading) autoscalerStep(step Step) ComponentStep {
	status := ComponentStep{To: step.To}
	switch minor := r.minor(); {
	case minor == step.To:
		status.Status = ComponentOK
	case minor.Less(step.To):
		status.Status, status.Timing = ComponentUpdate, TimingAfterControlPlane
		if !clusterAutoscalerData.newest.Less(step.To) {
			status.Wanted = step.To.String()
		}
	default:
		status.Status = ComponentNotDeclared
	}
	return status
}

// minor is the version's x.y as a Kubernetes minor.
func (r partyReading) minor() Minor {
	return Minor{Major: r.version.core[0], Minor: r.version.core[1]}
}

// partyFindings: the first step that blocks, else the first the version is
// too old for (a step below its range is the version being ahead of the
// cluster: no finding); else the cluster as it is, when the version is
// already too old for it.
func (e *evaluation) partyFindings(r partyReading, steps []ComponentStep) {
	if r.rule.compat == nil {
		e.autoscalerFindings(r, steps)
		return
	}
	for i, step := range steps {
		if step.Status == ComponentIncompatible {
			e.add(r.stepFinding(e.steps[i], step, e.current))
			return
		}
	}
	for i, step := range steps {
		if step.Status == ComponentNotDeclared && r.rule.compat.tooOld(r.index, r.place, step.To) {
			e.add(r.stepFinding(e.steps[i], step, e.current))
			return
		}
	}
	if finding, ok := r.nowFinding(e.current); ok {
		e.add(finding)
	}
}

func (r partyReading) stepFinding(step Step, status ComponentStep, current Minor) Finding {
	table := r.rule.compat
	finding := r.partyFinding(Finding{
		Severity: SeverityWarning, Step: step.To, Timing: status.Timing,
		Title:  fmt.Sprintf("%s %s is not declared for %s", r.rule.title, r.facts.Version, step.To),
		Detail: r.declaredDetail(),
	})
	if status.Status == ComponentIncompatible {
		finding.Severity = SeverityBlocker
		finding.Title = fmt.Sprintf("%s %s does not work on %s", r.rule.title, r.facts.Version, step.To)
		finding.Detail = table.ranges[r.index].statement
		if table.ranges[r.index].breaksOn(current) {
			finding.Detail += fmt.Sprintf(" The cluster's %s is among them already.", current)
		}
	}
	switch {
	case status.Wanted == "" && table.anyFits(step.To):
		finding.Timing = TimingNone
		finding.Action = fmt.Sprintf("Only %s releases older than %s declare %s: check its compatibility page before upgrading.",
			r.rule.title, r.facts.Version, step.To)
	case status.Wanted == "":
		finding.Timing = TimingNone
		finding.Action = fmt.Sprintf("No %s release declares %s yet (data checked %s): check its compatibility page before upgrading.",
			r.rule.title, step.To, table.checked)
	case status.Timing == TimingAfterControlPlane:
		finding.Severity = SeverityWarning
		finding.Action = fmt.Sprintf("No %s release declares both %s and %s: right after upgrading the control plane to %s, %s.",
			r.rule.title, step.From, step.To, step.To, r.update(wantedText(status.Wanted)))
	default:
		finding.Action = fmt.Sprintf("Before upgrading the control plane to %s, %s.", step.To, r.update(wantedText(status.Wanted)))
	}
	return finding
}

// nowFinding: the version is already outside what its project declares for
// the cluster's minor, above its range (or past where it breaks).
func (r partyReading) nowFinding(current Minor) (Finding, bool) {
	table := r.rule.compat
	status := table.status(r.index, r.place, current)
	if status != ComponentIncompatible && (status != ComponentNotDeclared || !table.tooOld(r.index, r.place, current)) {
		return Finding{}, false
	}
	finding := r.partyFinding(Finding{
		Severity: SeverityWarning,
		Title:    fmt.Sprintf("%s %s is not declared for %s", r.rule.title, r.facts.Version, current),
		Detail:   r.declaredDetail(),
	})
	if status == ComponentIncompatible {
		finding.Title = fmt.Sprintf("%s %s does not work on %s", r.rule.title, r.facts.Version, current)
		finding.Detail = table.ranges[r.index].statement
	}
	if j, _, ok := table.pick(r.index, current, current); ok {
		finding.Action = upperFirst(r.update(wantedText(table.ranges[j].since))) + "."
	}
	return finding, true
}

// declaredDetail says what the project declares for the version's range.
func (r partyReading) declaredDetail() string {
	table := r.rule.compat
	if r.place == placeOlder {
		oldest := &table.ranges[0]
		return fmt.Sprintf("Its compatibility data starts at %s %s, which declares %s.", r.rule.title, oldest.since, oldest.declaredText())
	}
	current := &table.ranges[r.index]
	return fmt.Sprintf("Its project declares %s for %s %s.", current.declaredText(), r.rule.title, current.since)
}

// autoscalerFindings: a minor apart from the control plane's now, whatever
// the target; and the update after each step. One ahead of the control plane
// is not simply taken back: the control plane may be on its way there.
func (e *evaluation) autoscalerFindings(r partyReading, steps []ComponentStep) {
	if minor := r.minor(); minor != e.current {
		finding := r.partyFinding(Finding{
			Severity: SeverityWarning,
			Title:    fmt.Sprintf("%s %s does not match the control plane", r.rule.title, minor),
			Detail: fmt.Sprintf("%s %s runs on a %s control plane; the project recommends the release made for the control plane's minor.",
				r.rule.title, r.facts.Version, e.current),
			Action: upperFirst(r.update(wantedText(e.current.String()))) + ".",
		})
		if e.current.Less(minor) {
			finding.Action = fmt.Sprintf("Upgrade the control plane to %s, the minor it is made for, or %s.", minor, r.update(wantedText(e.current.String())))
		}
		e.add(finding)
	}
	for _, step := range steps {
		if step.Status != ComponentUpdate {
			continue
		}
		finding := r.partyFinding(Finding{
			Severity: SeverityWarning, Step: step.To, Timing: TimingAfterControlPlane,
			Title:  fmt.Sprintf("Update %s after the control plane upgrade to %s", r.rule.title, step.To),
			Detail: fmt.Sprintf("%s runs %s; its releases follow the Kubernetes minors.", r.rule.title, r.facts.Version),
		})
		if step.Wanted == "" {
			finding.Action = fmt.Sprintf("After upgrading the control plane to %s, update %s to its %s release once it is out.", step.To, r.rule.title, step.To)
		} else {
			finding.Action = fmt.Sprintf("After upgrading the control plane to %s, %s.", step.To, r.update(wantedText(step.Wanted)))
		}
		e.add(finding)
	}
}

// retiredFinding: the project has stopped, whatever the target.
func (r partyReading) retiredFinding() Finding {
	finding := r.finding(Finding{
		Severity: SeverityWarning,
		Title:    fmt.Sprintf("%s is retired", r.rule.title),
		Detail:   r.rule.retired.detail,
		Action:   r.rule.retired.action,
	})
	finding.Evidence = append(finding.Evidence, fmt.Sprintf("Announcement: %s", r.rule.retired.source))
	return finding
}

// partyFinding is finding with the component's evidence and where its
// compatibility comes from.
func (r partyReading) partyFinding(finding Finding) Finding {
	finding = r.finding(finding)
	if r.facts.FromChart {
		finding.Evidence = append(finding.Evidence, "Version from the Helm chart's appVersion.")
	}
	source, checked := clusterAutoscalerData.source, clusterAutoscalerData.checked
	if r.rule.compat != nil {
		source, checked = r.rule.compat.source, r.rule.compat.checked
	}
	finding.Evidence = append(finding.Evidence, fmt.Sprintf("Compatibility: %s (checked %s).", source, checked))
	return finding
}

// wantedText is a release to move to: a line ("1.17") at its newest patch, a
// version ("1.0.5") or later.
func wantedText(since string) string {
	if versionText(since) != since {
		return since + " (its newest patch)"
	}
	return since + " or later"
}
