// evaluate.go: Evaluate turns Facts into a Report — the path of steps, the
// support dates and findings, and the coverage of every check — with no I/O.
// The rules of each area live beside it: evaluate_nodes.go (version skew),
// evaluate_noderules.go (what the nodes run, kube-proxy's mode),
// volumeplugins.go (removed in-tree volume plugins), evaluate_apiuse.go (API
// versions in use), evaluate_addons.go (custom resources' deprecated
// versions), evaluate_helm.go (releases and charts), evaluate_drain.go
// (drains), evaluate_components.go (EKS add-ons' versions),
// evaluate_thirdparty.go (third-party components' versions),
// evaluate_unserved.go (webhooks, APIs and conversions nothing serves).
package upgrade

import (
	"fmt"
	"sort"
	"time"
)

// openShiftNote is why the check does not apply to OpenShift.
const openShiftNote = "OpenShift upgrades go through its own update channels and checks."

// NewestTarget is the newest minor the check can judge on a platform: the
// newest the support data lists for upstream or the platform, no newer than
// the API lifecycle table knows.
func NewestTarget(support *SupportData, rules Rules) Minor {
	newest := support.Product(productKubernetes).Newest
	if product := support.Product(rules.Product); product != nil && newest.Less(product.Newest) {
		newest = product.Newest
	}
	if APIDataMinor.Less(newest) {
		newest = APIDataMinor
	}
	return newest
}

// Evaluate judges facts on the path from the cluster's minor up to
// NewestTarget, at now.
func Evaluate(facts *Facts, support *SupportData, now time.Time) *Report {
	report := &Report{
		Server: facts.Server, Platform: facts.Platform,
		DataDate: support.Date, APIDataMinor: APIDataMinor, RulesDate: rulesDate(), CheckedAt: now,
	}
	if facts.Platform == PlatformEKS && support.EKSAddons != nil && support.EKSAddons.Date.Before(report.DataDate) {
		report.DataDate = support.EKSAddons.Date // the components are judged by it too
	}
	if facts.Platform == PlatformOpenShift {
		report.NotApplicable = openShiftNote
		return report
	}
	rules := RulesFor(facts.Platform)
	product := support.Product(rules.Product)
	if product == nil {
		product = support.Product(productKubernetes)
	}
	current := facts.Server.Minor
	steps := Path(current, NewestTarget(support, rules))
	for _, step := range steps {
		_, listed := product.Release(step.To)
		report.Steps = append(report.Steps, StepInfo{Step: step, Available: listed, NoAPIData: step.To.Less(apiTableFloor)})
	}

	e := &evaluation{
		facts: facts, rules: rules, steps: steps, current: current, table: lifecycle(), addons: support.EKSAddons, now: now,
		unjudgedVersions: map[string]string{},
	}
	report.Support, e.findings = supportOf(product, current, steps, support.Date, now)
	e.nodeVersions()
	e.kubeProxy()
	e.kubeProxyMode()
	e.nodeRules()
	e.volumePlugins()
	uses := e.apiUses()
	e.removedAPIs(uses)
	e.addonAPIs(uses)
	e.helmGone()
	e.helmKubeVersions()
	e.drain()
	report.Components = e.components()
	skipped := e.unserved()
	sortFindings(e.findings)
	boundFindings(e.findings)
	report.Findings = e.findings
	report.Coverage = append(e.coverage(product, current), e.componentsCoverage(report.Components), e.unservedCoverage(skipped))
	return report
}

// evaluation is one Evaluate's state.
type evaluation struct {
	facts    *Facts
	rules    Rules
	steps    []Step
	current  Minor
	table    *apiTable
	addons   *AddonData
	now      time.Time
	findings []Finding
	// componentNotes say where the data could not judge a component's version;
	// unjudgedVersions, by component id, why a version could not be read.
	componentNotes   []string
	unjudgedVersions map[string]string
	// providerVersions counts the versions of the provider's CRDs left out
	// (evaluate_addons.go).
	providerVersions int
}

func (e *evaluation) add(f Finding) { e.findings = append(e.findings, f) }

// stepOf is the step that upgrades to minor; ok=false off the path.
func (e *evaluation) stepOf(minor Minor) (Step, bool) {
	for _, step := range e.steps {
		if step.To == minor {
			return step, true
		}
	}
	return Step{}, false
}

// coverage lists every check's coverage in a fixed order.
func (e *evaluation) coverage(product *SupportProduct, current Minor) []Coverage {
	f := e.facts
	support := Coverage{Check: CheckSupport, State: CoverageChecked}
	if _, ok := product.Release(current); !ok {
		support = Coverage{Check: CheckSupport, State: CoverageNoData, Note: fmt.Sprintf("No support dates for %s on %s.", current, product.Title)}
	}
	helmKube := f.HelmCoverage
	helmKube.Check = CheckHelmKubeVersion
	coverage := []Coverage{
		support,
		withCheck(f.NodesCoverage, CheckNodeVersions),
		withCheck(f.KubeProxyCoverage, CheckKubeProxy),
		withCheck(f.KubeProxyModeCoverage, CheckKubeProxyMode),
	}
	coverage = append(coverage, e.nodeRulesCoverage()...)
	return append(coverage,
		withCheck(f.RequestsCoverage, CheckAPIRequests),
		withCheck(f.WritersCoverage, CheckAPIWriters),
		withCheck(f.HelmCoverage, CheckHelmAPIs),
		helmKube,
		e.addonCoverage(),
		withCheck(f.Drain.PDBCoverage, CheckDrainPDB),
		withCheck(f.Drain.PodsCoverage, CheckDrainPods),
		withCheck(f.Drain.VolumesCoverage, CheckDrainVolumes),
		e.volumesCoverage(),
	)
}

// withCheck names coverage's check; a collector that never ran left it empty.
func withCheck(coverage Coverage, check CheckID) Coverage {
	coverage.Check = check
	if coverage.State == "" {
		coverage.State = CoverageFailed
		coverage.Note = "The check did not run."
	}
	return coverage
}

// supportOf gives the support of the current minor and each target, and the
// findings about the current minor's support and the targets' availability.
func supportOf(product *SupportProduct, current Minor, steps []Step, dataDate, now time.Time) ([]SupportInfo, []Finding) {
	infos := []SupportInfo{supportInfo(product, current)}
	var findings []Finding
	if release, ok := product.Release(current); ok {
		if finding, ok := currentSupportFinding(product, release, now); ok {
			findings = append(findings, finding)
		}
	}
	for _, step := range steps {
		info := supportInfo(product, step.To)
		infos = append(infos, info)
		if !info.Listed {
			findings = append(findings, Finding{
				Check: CheckSupport, Severity: SeverityInfo, Step: step.To,
				Title:  fmt.Sprintf("%s is not available on %s yet", step.To, product.Title),
				Detail: fmt.Sprintf("As of the data date, %s.", dataDate.Format(time.DateOnly)),
			})
		}
	}
	return infos, findings
}

func supportInfo(product *SupportProduct, minor Minor) SupportInfo {
	info := SupportInfo{Minor: minor, Product: product.Title}
	release, ok := product.Release(minor)
	if !ok {
		return info
	}
	info.Listed = true
	info.Released = release.Released
	for i, name := range product.Phases {
		info.Phases = append(info.Phases, SupportPhase{Name: name, End: release.Ends[i]})
	}
	return info
}

// currentSupportFinding judges the current minor's support at now.
func currentSupportFinding(product *SupportProduct, release SupportRelease, now time.Time) (Finding, bool) {
	status := product.statusOf(release, now)
	name := fmt.Sprintf("%s on %s", release.Minor, product.Title)
	first := product.Phases[0]
	switch {
	case !status.known:
		return Finding{}, false
	case status.phase >= len(product.Phases):
		last := release.Ends[len(release.Ends)-1]
		return Finding{
			Check: CheckSupport, Severity: SeverityWarning,
			Title:  name + " is out of support",
			Detail: fmt.Sprintf("Support ended on %s.", day(last)),
			Action: "Upgrade to a supported version.",
		}, true
	case status.phase > 0:
		severity := SeverityWarning
		detail := fmt.Sprintf("%s ended on %s; %s lasts until %s.", first, day(release.Ends[0]),
			lower(product.Phases[status.phase]), day(release.Ends[status.phase]))
		switch product.ID {
		case productKubernetes:
			severity = SeverityInfo
		case productEKS:
			detail += " Extended support is billed at a higher rate."
		}
		return Finding{
			Check: CheckSupport, Severity: severity,
			Title:  fmt.Sprintf("%s: %s ended", name, lower(first)),
			Detail: detail,
		}, true
	case release.Ends[0].Sub(now) <= supportWarnBefore:
		return Finding{
			Check: CheckSupport, Severity: SeverityInfo,
			Title:  fmt.Sprintf("%s: %s ends on %s", name, lower(first), day(release.Ends[0])),
			Detail: "Plan the upgrade before then.",
		}, true
	}
	return Finding{}, false
}

func day(t time.Time) string { return t.Format(time.DateOnly) }

func lower(phase string) string {
	if phase == "" {
		return phase
	}
	first := phase[0]
	if first >= 'A' && first <= 'Z' {
		return string(first+'a'-'A') + phase[1:]
	}
	return phase
}

// Bounds of one report: a gRPC client takes 4 MiB by default (the Desktop's
// in-process one does), and a huge cluster could list far more. Past them,
// objects are counted rather than listed and evidence is cut.
const (
	maxReportObjects      = 5000
	maxEvidencePerFinding = 12
)

// boundFindings keeps the report within its bounds, worst first: blockers
// keep their lists before warnings, warnings before info.
func boundFindings(findings []Finding) {
	order := make([]int, len(findings))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return findings[order[a]].Severity > findings[order[b]].Severity })
	listed := 0
	for _, i := range order {
		finding := &findings[i]
		if room := maxReportObjects - listed; len(finding.Objects) > room {
			finding.MoreObjects += len(finding.Objects) - max(room, 0)
			finding.Objects = finding.Objects[:max(room, 0)]
		}
		listed += len(finding.Objects)
		if len(finding.Evidence) > maxEvidencePerFinding {
			cut := len(finding.Evidence) - maxEvidencePerFinding + 1
			finding.Evidence = append(finding.Evidence[:maxEvidencePerFinding-1], fmt.Sprintf("And %d more.", cut))
		}
	}
}

// sortFindings orders findings: target-free first, then by step, worst first.
func sortFindings(findings []Finding) {
	sort.SliceStable(findings, func(i, j int) bool {
		a, b := findings[i], findings[j]
		if a.Step != b.Step {
			return a.Step.Less(b.Step)
		}
		if a.Severity != b.Severity {
			return a.Severity > b.Severity
		}
		if a.Check != b.Check {
			return a.Check < b.Check
		}
		return a.Title < b.Title
	})
}
