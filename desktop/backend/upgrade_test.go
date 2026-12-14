// upgrade_test.go: the Wails shape of an upgrade report — enums as the
// frontend's strings, timestamps as RFC 3339, empty lists as [] not null.
package backend

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestConvertUpgradeReport(t *testing.T) {
	seen := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	report := convertUpgradeReport(&scoutv1.CheckUpgradeReadinessResponse{
		ServerVersion: "v1.31.4", CurrentMinor: "1.31", Platform: "kubernetes", DataDate: "2026-12-13", ApiDataMinor: "1.37",
		RulesDate: "2026-12-01", CheckedAt: timestamppb.New(seen),
		Steps: []*scoutv1.UpgradeStep{{From: "1.31", To: "1.32", Available: true, NoApiData: false}},
		Findings: []*scoutv1.UpgradeFinding{{
			Check: "api-writers", Severity: scoutv1.UpgradeSeverity_UPGRADE_SEVERITY_BLOCKER, Step: "1.32",
			Timing: scoutv1.UpgradeTiming_UPGRADE_TIMING_BEFORE_NODES, LastSeen: timestamppb.New(seen),
			Evidence: []string{"Written by flux (Apply), 3 objects."},
			Objects:  []*scoutv1.UpgradeObject{{Kind: "Pod", ResourceType: "pods", Namespace: "a", Name: "p"}}, MoreObjects: 3,
		}, {Check: "support", Severity: scoutv1.UpgradeSeverity_UPGRADE_SEVERITY_INFO}},
		Coverage: []*scoutv1.UpgradeCoverage{{Check: "drain-pdb", State: scoutv1.UpgradeCoverageState_UPGRADE_COVERAGE_STATE_NO_ACCESS}},
		Support:  []*scoutv1.UpgradeSupport{{Minor: "1.31", Product: "Kubernetes", Listed: true, Phases: []*scoutv1.UpgradeSupportPhase{{Name: "Active support", End: "2025-08-28"}}}},
	})
	if report.CheckedAt != "2026-11-01T10:00:00Z" || report.APIDataMinor != "1.37" || report.RulesDate != "2026-12-01" || len(report.Steps) != 1 {
		t.Fatalf("report: %+v", report)
	}
	first := report.Findings[0]
	if first.Severity != "blocker" || first.Timing != "before-nodes" || first.LastSeen != "2026-11-01T10:00:00Z" || first.MoreObjects != 3 || first.Objects[0].ResourceType != "pods" {
		t.Fatalf("finding: %+v", first)
	}
	second := report.Findings[1]
	if len(first.Evidence) != 1 {
		t.Fatalf("evidence: %+v", first.Evidence)
	}
	if second.Severity != "info" || second.Timing != "" || second.LastSeen != "" || second.Objects == nil || second.Evidence == nil {
		t.Fatalf("finding without timing, time or objects: %+v", second)
	}
	if report.Coverage[0].State != "no-access" || report.Support[0].Phases[0].End != "2025-08-28" {
		t.Fatalf("coverage/support: %+v %+v", report.Coverage, report.Support)
	}
	if report.Components == nil {
		t.Fatal("no components: [] not null")
	}
}

func TestConvertUpgradeReport_Components(t *testing.T) {
	report := convertUpgradeReport(&scoutv1.CheckUpgradeReadinessResponse{
		Components: []*scoutv1.UpgradeComponent{{
			Id: "coredns", Title: "CoreDNS", Version: "v1.11.1-eksbuild.3", Install: scoutv1.UpgradeComponentInstall_UPGRADE_COMPONENT_INSTALL_ADDON,
			DefaultVersion: "v1.11.1-eksbuild.3",
			Workloads:      []*scoutv1.UpgradeObject{{Kind: "Deployment", ResourceType: "apps.deployments", Namespace: "kube-system", Name: "coredns"}},
			Steps: []*scoutv1.UpgradeComponentStep{{To: "1.32", Status: scoutv1.UpgradeComponentStatus_UPGRADE_COMPONENT_STATUS_INCOMPATIBLE,
				Wanted: "v1.12.1-eksbuild.2", Timing: scoutv1.UpgradeTiming_UPGRADE_TIMING_BEFORE_CONTROL_PLANE}},
			Source: "https://docs.aws.amazon.com/eks/",
		}, {Id: "x", Install: scoutv1.UpgradeComponentInstall(99), Steps: []*scoutv1.UpgradeComponentStep{{Status: scoutv1.UpgradeComponentStatus(99)}}},
			{Id: "cert-manager", Steps: []*scoutv1.UpgradeComponentStep{{Status: scoutv1.UpgradeComponentStatus_UPGRADE_COMPONENT_STATUS_NOT_DECLARED}}}},
	})
	coredns := report.Components[0]
	if coredns.Install != "addon" || coredns.DefaultVersion != "v1.11.1-eksbuild.3" || coredns.Workloads[0].Name != "coredns" ||
		coredns.Source != "https://docs.aws.amazon.com/eks/" {
		t.Fatalf("component: %+v", coredns)
	}
	if status := report.Components[2].Steps[0].Status; status != "not-declared" {
		t.Fatalf("not declared: %q", status)
	}
	if step := coredns.Steps[0]; step.Status != "incompatible" || step.Wanted != "v1.12.1-eksbuild.2" || step.Timing != "before-control-plane" {
		t.Fatalf("step: %+v", step)
	}
	if other := report.Components[1]; other.Install != "self" || other.Steps[0].Status != "unknown" || other.Workloads == nil {
		t.Fatalf("fallbacks: %+v", other)
	}
}

// A value this build does not know maps as the gRPC-Web mapper maps it.
func TestConvertUpgradeReport_UnknownEnums(t *testing.T) {
	report := convertUpgradeReport(&scoutv1.CheckUpgradeReadinessResponse{
		Findings: []*scoutv1.UpgradeFinding{{Severity: scoutv1.UpgradeSeverity(99), Timing: scoutv1.UpgradeTiming(99)}},
		Coverage: []*scoutv1.UpgradeCoverage{{State: scoutv1.UpgradeCoverageState(99)}},
	})
	if report.Findings[0].Severity != "info" || report.Findings[0].Timing != "" || report.Coverage[0].State != "failed" {
		t.Fatalf("fallbacks: %+v %+v", report.Findings[0], report.Coverage[0])
	}
}
