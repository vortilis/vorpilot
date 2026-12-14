// Package service - upgrade_convert.go: the upgrade-readiness report as the
// UpgradeService response.
package service

import (
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/upgrade"
)

// upgradeResponse converts a report.
func upgradeResponse(report *upgrade.Report) *pbv1.CheckUpgradeReadinessResponse {
	resp := &pbv1.CheckUpgradeReadinessResponse{
		ServerVersion: report.Server.Git,
		CurrentMinor:  report.Server.Minor.String(),
		Platform:      string(report.Platform),
		NotApplicable: report.NotApplicable,
		DataDate:      dateText(report.DataDate),
		ApiDataMinor:  report.APIDataMinor.String(),
		CheckedAt:     timestamppb.New(report.CheckedAt),
		RulesDate:     dateText(report.RulesDate),
	}
	for _, step := range report.Steps {
		resp.Steps = append(resp.Steps, &pbv1.UpgradeStep{
			From: step.From.String(), To: step.To.String(), Available: step.Available, NoApiData: step.NoAPIData,
		})
	}
	for i := range report.Findings {
		resp.Findings = append(resp.Findings, upgradeFinding(&report.Findings[i]))
	}
	for _, coverage := range report.Coverage {
		resp.Coverage = append(resp.Coverage, &pbv1.UpgradeCoverage{
			Check: string(coverage.Check), State: upgradeCoverageStates[coverage.State], Note: coverage.Note,
			Scanned: int32(coverage.Scanned), Total: int32(coverage.Total),
		})
	}
	for _, support := range report.Support {
		item := &pbv1.UpgradeSupport{
			Minor: support.Minor.String(), Product: support.Product, Listed: support.Listed, Released: dateText(support.Released),
		}
		for _, phase := range support.Phases {
			item.Phases = append(item.Phases, &pbv1.UpgradeSupportPhase{Name: phase.Name, End: dateText(phase.End)})
		}
		resp.Support = append(resp.Support, item)
	}
	for i := range report.Components {
		resp.Components = append(resp.Components, upgradeComponent(&report.Components[i]))
	}
	return resp
}

func upgradeComponent(component *upgrade.Component) *pbv1.UpgradeComponent {
	out := &pbv1.UpgradeComponent{
		Id: component.ID, Title: component.Title, Version: component.Version, VersionNote: component.VersionNote,
		Image: component.Image, Install: upgradeInstalls[component.Install], HelmRelease: component.HelmRelease,
		DefaultVersion: component.Default, Workloads: upgradeObjects(component.Workloads), Source: component.Source,
	}
	for _, step := range component.Steps {
		out.Steps = append(out.Steps, &pbv1.UpgradeComponentStep{
			To: step.To.String(), Status: upgradeComponentStatuses[step.Status], Wanted: step.Wanted, Timing: upgradeTimings[step.Timing],
		})
	}
	return out
}

func upgradeObjects(refs []upgrade.ObjectRef) []*pbv1.UpgradeObject {
	out := make([]*pbv1.UpgradeObject, 0, len(refs))
	for _, object := range refs {
		out = append(out, &pbv1.UpgradeObject{
			Kind: object.Kind, ResourceType: object.ResourceType, Namespace: object.Namespace, Name: object.Name,
		})
	}
	return out
}

func upgradeFinding(finding *upgrade.Finding) *pbv1.UpgradeFinding {
	out := &pbv1.UpgradeFinding{
		Check: string(finding.Check), Severity: upgradeSeverities[finding.Severity],
		Title: finding.Title, Detail: finding.Detail, Action: finding.Action, Evidence: finding.Evidence,
		Timing: upgradeTimings[finding.Timing], Signal: string(finding.Signal),
		MoreObjects: int32(finding.MoreObjects),
	}
	if !finding.Step.IsZero() {
		out.Step = finding.Step.String()
	}
	if !finding.LastSeen.IsZero() {
		out.LastSeen = timestamppb.New(finding.LastSeen)
	}
	if len(finding.Objects) > 0 {
		out.Objects = upgradeObjects(finding.Objects)
	}
	return out
}

var upgradeInstalls = map[upgrade.InstallKind]pbv1.UpgradeComponentInstall{
	upgrade.InstallAddon: pbv1.UpgradeComponentInstall_UPGRADE_COMPONENT_INSTALL_ADDON,
	upgrade.InstallHelm:  pbv1.UpgradeComponentInstall_UPGRADE_COMPONENT_INSTALL_HELM,
	upgrade.InstallSelf:  pbv1.UpgradeComponentInstall_UPGRADE_COMPONENT_INSTALL_SELF,
}

var upgradeComponentStatuses = map[upgrade.ComponentStatus]pbv1.UpgradeComponentStatus{
	upgrade.ComponentOK:           pbv1.UpgradeComponentStatus_UPGRADE_COMPONENT_STATUS_OK,
	upgrade.ComponentUpdate:       pbv1.UpgradeComponentStatus_UPGRADE_COMPONENT_STATUS_UPDATE,
	upgrade.ComponentIncompatible: pbv1.UpgradeComponentStatus_UPGRADE_COMPONENT_STATUS_INCOMPATIBLE,
	upgrade.ComponentNotDeclared:  pbv1.UpgradeComponentStatus_UPGRADE_COMPONENT_STATUS_NOT_DECLARED,
	upgrade.ComponentUnknown:      pbv1.UpgradeComponentStatus_UPGRADE_COMPONENT_STATUS_UNKNOWN,
}

var upgradeSeverities = map[upgrade.Severity]pbv1.UpgradeSeverity{
	upgrade.SeverityInfo:    pbv1.UpgradeSeverity_UPGRADE_SEVERITY_INFO,
	upgrade.SeverityWarning: pbv1.UpgradeSeverity_UPGRADE_SEVERITY_WARNING,
	upgrade.SeverityBlocker: pbv1.UpgradeSeverity_UPGRADE_SEVERITY_BLOCKER,
}

var upgradeTimings = map[upgrade.Timing]pbv1.UpgradeTiming{
	upgrade.TimingBeforeControlPlane: pbv1.UpgradeTiming_UPGRADE_TIMING_BEFORE_CONTROL_PLANE,
	upgrade.TimingAfterControlPlane:  pbv1.UpgradeTiming_UPGRADE_TIMING_AFTER_CONTROL_PLANE,
	upgrade.TimingBeforeNodes:        pbv1.UpgradeTiming_UPGRADE_TIMING_BEFORE_NODES,
}

var upgradeCoverageStates = map[upgrade.CoverageState]pbv1.UpgradeCoverageState{
	upgrade.CoverageChecked:       pbv1.UpgradeCoverageState_UPGRADE_COVERAGE_STATE_CHECKED,
	upgrade.CoveragePartial:       pbv1.UpgradeCoverageState_UPGRADE_COVERAGE_STATE_PARTIAL,
	upgrade.CoverageNoAccess:      pbv1.UpgradeCoverageState_UPGRADE_COVERAGE_STATE_NO_ACCESS,
	upgrade.CoverageNoData:        pbv1.UpgradeCoverageState_UPGRADE_COVERAGE_STATE_NO_DATA,
	upgrade.CoverageNotApplicable: pbv1.UpgradeCoverageState_UPGRADE_COVERAGE_STATE_NOT_APPLICABLE,
	upgrade.CoverageFailed:        pbv1.UpgradeCoverageState_UPGRADE_COVERAGE_STATE_FAILED,
}

// dateText is "YYYY-MM-DD", "" for no date.
func dateText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.DateOnly)
}
