// upgrade.go provides the Wails binding of UpgradeService.CheckUpgradeReadiness:
// what a Kubernetes upgrade of a cluster would break. Enums become the
// lower-case strings the frontend types use; shapes match
// frontend/src/services/adapters/types-upgrade.ts (UpgradeReport).
package backend

import (
	"context"
	"time"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// UpgradeReport to frontend.
type UpgradeReport struct {
	ServerVersion string             `json:"serverVersion"`
	CurrentMinor  string             `json:"currentMinor"`
	Platform      string             `json:"platform"`
	NotApplicable string             `json:"notApplicable"`
	Steps         []UpgradeStep      `json:"steps"`
	Findings      []UpgradeFinding   `json:"findings"`
	Coverage      []UpgradeCoverage  `json:"coverage"`
	Support       []UpgradeSupport   `json:"support"`
	DataDate      string             `json:"dataDate"`
	APIDataMinor  string             `json:"apiDataMinor"`
	CheckedAt     string             `json:"checkedAt"` // RFC 3339
	RulesDate     string             `json:"rulesDate"`
	Components    []UpgradeComponent `json:"components"`
}

// UpgradeComponent is a recognised component and how it fares on each step.
type UpgradeComponent struct {
	ID             string                 `json:"id"`
	Title          string                 `json:"title"`
	Version        string                 `json:"version"`
	VersionNote    string                 `json:"versionNote"`
	Image          string                 `json:"image"`
	Install        string                 `json:"install"` // addon | helm | self
	HelmRelease    string                 `json:"helmRelease"`
	Workloads      []UpgradeObject        `json:"workloads"`
	DefaultVersion string                 `json:"defaultVersion"`
	Steps          []UpgradeComponentStep `json:"steps"`
	Source         string                 `json:"source"`
}

// UpgradeComponentStep is a component on one step.
type UpgradeComponentStep struct {
	To     string `json:"to"`
	Status string `json:"status"` // ok | update | incompatible | not-declared | unknown
	Wanted string `json:"wanted"`
	Timing string `json:"timing"`
}

// UpgradeStep is one minor upgrade of the control plane.
type UpgradeStep struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Available bool   `json:"available"`
	NoAPIData bool   `json:"noApiData"`
}

// UpgradeFinding is one thing the upgrade would break or put at risk.
type UpgradeFinding struct {
	Check       string          `json:"check"`
	Severity    string          `json:"severity"` // info | warning | blocker
	Step        string          `json:"step"`     // "" for the cluster as it is
	Title       string          `json:"title"`
	Detail      string          `json:"detail"`
	Action      string          `json:"action"`
	Evidence    []string        `json:"evidence"`
	Timing      string          `json:"timing"` // "" | before-control-plane | after-control-plane | before-nodes
	Signal      string          `json:"signal"`
	LastSeen    string          `json:"lastSeen"` // RFC 3339, "" when none
	Objects     []UpgradeObject `json:"objects"`
	MoreObjects int32           `json:"moreObjects"`
}

// UpgradeObject is an object a finding names.
type UpgradeObject struct {
	Kind         string `json:"kind"`
	ResourceType string `json:"resourceType"`
	Namespace    string `json:"namespace"`
	Name         string `json:"name"`
}

// UpgradeCoverage is how much of one check was done.
type UpgradeCoverage struct {
	Check   string `json:"check"`
	State   string `json:"state"` // checked | partial | no-access | no-data | not-applicable | failed
	Note    string `json:"note"`
	Scanned int32  `json:"scanned"`
	Total   int32  `json:"total"`
}

// UpgradeSupport is the support of one minor on the cluster's platform.
type UpgradeSupport struct {
	Minor    string                `json:"minor"`
	Product  string                `json:"product"`
	Listed   bool                  `json:"listed"`
	Released string                `json:"released"`
	Phases   []UpgradeSupportPhase `json:"phases"`
}

// UpgradeSupportPhase is one support phase and when it ends.
type UpgradeSupportPhase struct {
	Name string `json:"name"`
	End  string `json:"end"`
}

// CheckUpgradeReadiness checks what upgrading a cluster would break.
func (b *ScoutBackend) CheckUpgradeReadiness(clusterID string) (*UpgradeReport, error) {
	resp, err := b.upgradeClient.CheckUpgradeReadiness(context.Background(), &scoutv1.CheckUpgradeReadinessRequest{ClusterId: clusterID})
	if err != nil {
		return nil, err // the gRPC status as is: the frontend reads its code (helmErrorMessage)
	}
	return convertUpgradeReport(resp), nil
}

var upgradeSeverityNames = map[scoutv1.UpgradeSeverity]string{
	scoutv1.UpgradeSeverity_UPGRADE_SEVERITY_INFO:    "info",
	scoutv1.UpgradeSeverity_UPGRADE_SEVERITY_WARNING: "warning",
	scoutv1.UpgradeSeverity_UPGRADE_SEVERITY_BLOCKER: "blocker",
}

var upgradeTimingNames = map[scoutv1.UpgradeTiming]string{
	scoutv1.UpgradeTiming_UPGRADE_TIMING_BEFORE_CONTROL_PLANE: "before-control-plane",
	scoutv1.UpgradeTiming_UPGRADE_TIMING_AFTER_CONTROL_PLANE:  "after-control-plane",
	scoutv1.UpgradeTiming_UPGRADE_TIMING_BEFORE_NODES:         "before-nodes",
}

var upgradeCoverageNames = map[scoutv1.UpgradeCoverageState]string{
	scoutv1.UpgradeCoverageState_UPGRADE_COVERAGE_STATE_CHECKED:        "checked",
	scoutv1.UpgradeCoverageState_UPGRADE_COVERAGE_STATE_PARTIAL:        "partial",
	scoutv1.UpgradeCoverageState_UPGRADE_COVERAGE_STATE_NO_ACCESS:      "no-access",
	scoutv1.UpgradeCoverageState_UPGRADE_COVERAGE_STATE_NO_DATA:        "no-data",
	scoutv1.UpgradeCoverageState_UPGRADE_COVERAGE_STATE_NOT_APPLICABLE: "not-applicable",
	scoutv1.UpgradeCoverageState_UPGRADE_COVERAGE_STATE_FAILED:         "failed",
}

var upgradeInstallNames = map[scoutv1.UpgradeComponentInstall]string{
	scoutv1.UpgradeComponentInstall_UPGRADE_COMPONENT_INSTALL_ADDON: "addon",
	scoutv1.UpgradeComponentInstall_UPGRADE_COMPONENT_INSTALL_HELM:  "helm",
	scoutv1.UpgradeComponentInstall_UPGRADE_COMPONENT_INSTALL_SELF:  "self",
}

var upgradeComponentStatusNames = map[scoutv1.UpgradeComponentStatus]string{
	scoutv1.UpgradeComponentStatus_UPGRADE_COMPONENT_STATUS_OK:           "ok",
	scoutv1.UpgradeComponentStatus_UPGRADE_COMPONENT_STATUS_UPDATE:       "update",
	scoutv1.UpgradeComponentStatus_UPGRADE_COMPONENT_STATUS_INCOMPATIBLE: "incompatible",
	scoutv1.UpgradeComponentStatus_UPGRADE_COMPONENT_STATUS_NOT_DECLARED: "not-declared",
	scoutv1.UpgradeComponentStatus_UPGRADE_COMPONENT_STATUS_UNKNOWN:      "unknown",
}

// nameOr is an enum's name, or fallback for a value this build does not know
// (as the gRPC-Web mapper does).
func nameOr[E comparable](names map[E]string, value E, fallback string) string {
	if name, ok := names[value]; ok {
		return name
	}
	return fallback
}

func convertUpgradeReport(resp *scoutv1.CheckUpgradeReadinessResponse) *UpgradeReport {
	report := &UpgradeReport{
		ServerVersion: resp.ServerVersion, CurrentMinor: resp.CurrentMinor, Platform: resp.Platform,
		NotApplicable: resp.NotApplicable, DataDate: resp.DataDate, APIDataMinor: resp.ApiDataMinor, RulesDate: resp.RulesDate,
		Steps: []UpgradeStep{}, Findings: []UpgradeFinding{}, Coverage: []UpgradeCoverage{}, Support: []UpgradeSupport{},
		Components: []UpgradeComponent{},
	}
	if resp.CheckedAt != nil {
		report.CheckedAt = resp.CheckedAt.AsTime().Format(time.RFC3339)
	}
	for _, step := range resp.Steps {
		report.Steps = append(report.Steps, UpgradeStep{From: step.From, To: step.To, Available: step.Available, NoAPIData: step.NoApiData})
	}
	for _, finding := range resp.Findings {
		out := UpgradeFinding{
			Check: finding.Check, Severity: nameOr(upgradeSeverityNames, finding.Severity, "info"), Step: finding.Step,
			Title: finding.Title, Detail: finding.Detail, Action: finding.Action,
			Evidence: append([]string{}, finding.Evidence...),
			Timing:   upgradeTimingNames[finding.Timing], Signal: finding.Signal, MoreObjects: finding.MoreObjects,
			Objects: []UpgradeObject{},
		}
		if finding.LastSeen != nil {
			out.LastSeen = finding.LastSeen.AsTime().Format(time.RFC3339)
		}
		out.Objects = convertUpgradeObjects(finding.Objects)
		report.Findings = append(report.Findings, out)
	}
	for _, coverage := range resp.Coverage {
		report.Coverage = append(report.Coverage, UpgradeCoverage{
			Check: coverage.Check, State: nameOr(upgradeCoverageNames, coverage.State, "failed"), Note: coverage.Note,
			Scanned: coverage.Scanned, Total: coverage.Total,
		})
	}
	for _, support := range resp.Support {
		item := UpgradeSupport{Minor: support.Minor, Product: support.Product, Listed: support.Listed, Released: support.Released, Phases: []UpgradeSupportPhase{}}
		for _, phase := range support.Phases {
			item.Phases = append(item.Phases, UpgradeSupportPhase{Name: phase.Name, End: phase.End})
		}
		report.Support = append(report.Support, item)
	}
	for _, component := range resp.Components {
		report.Components = append(report.Components, convertUpgradeComponent(component))
	}
	return report
}

func convertUpgradeComponent(component *scoutv1.UpgradeComponent) UpgradeComponent {
	out := UpgradeComponent{
		ID: component.Id, Title: component.Title, Version: component.Version, VersionNote: component.VersionNote,
		Image: component.Image, Install: nameOr(upgradeInstallNames, component.Install, "self"), HelmRelease: component.HelmRelease,
		Workloads: convertUpgradeObjects(component.Workloads), DefaultVersion: component.DefaultVersion, Steps: []UpgradeComponentStep{},
		Source: component.Source,
	}
	for _, step := range component.Steps {
		out.Steps = append(out.Steps, UpgradeComponentStep{
			To: step.To, Status: nameOr(upgradeComponentStatusNames, step.Status, "unknown"),
			Wanted: step.Wanted, Timing: upgradeTimingNames[step.Timing],
		})
	}
	return out
}

func convertUpgradeObjects(objects []*scoutv1.UpgradeObject) []UpgradeObject {
	out := make([]UpgradeObject, 0, len(objects))
	for _, object := range objects {
		out = append(out, UpgradeObject{Kind: object.Kind, ResourceType: object.ResourceType, Namespace: object.Namespace, Name: object.Name})
	}
	return out
}
