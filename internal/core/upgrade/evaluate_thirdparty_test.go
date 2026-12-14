// evaluate_thirdparty_test.go: third-party components by their projects'
// compatibility — where a version falls in its table, a target outside the
// declared minors a Warning and one the project says breaks a Blocker, once
// per component, with the oldest release to move to and when (never older);
// nothing to move to; a target below the version's range (no finding); a
// version older or newer than the table; one read from the chart; the cluster
// as it is; cluster-autoscaler following the control plane; ingress-nginx
// retired; components that declare no upper bound.
package upgrade

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// party is a third-party component's facts, its version the image's tag.
func party(id, image string, install InstallKind, release string) ComponentFacts {
	return ComponentFacts{
		ID: id, Image: image, Version: imageTag(image), Install: install, HelmRelease: release,
		Workloads: []ObjectRef{{Kind: "Deployment", ResourceType: "apps.deployments", Namespace: "infra", Name: id}},
	}
}

func partyFacts(t *testing.T, version string, platform Platform, components ...ComponentFacts) *Facts {
	facts := testFacts(t, version, platform)
	facts.Components = components
	return facts
}

func stepStatuses(c Component) map[string]ComponentStatus {
	out := map[string]ComponentStatus{}
	for _, step := range c.Steps {
		out[step.To.String()] = step.Status
	}
	return out
}

func testTable(t *testing.T) *compatTable {
	table := &compatTable{source: "https://example.test", checked: "2026-12-14", ranges: []compatRange{
		declared("1.0", 28, 31), declared("1.0.5", 28, 32),
		{since: "1.1", min: k8s(30), max: k8s(33), breaks: k8s(34), statement: "It does not work on 1.34."},
		declared("1.2", 33, 35),
	}}
	require.NoError(t, table.parse())
	return table
}

func TestCompatTable_RangeOf(t *testing.T) {
	table := testTable(t)
	for version, want := range map[string]struct {
		index int
		place compatPlace
	}{
		"0.9.0":         {-1, placeOlder},
		"v1.0.3":        {0, placeIn},
		"1.0.7":         {1, placeIn},
		"1.1.4-distro":  {2, placeIn},
		"1.2.9":         {3, placeIn},
		"1.3.0":         {3, placeNewer},
		"2.0.0-debian1": {3, placeNewer},
	} {
		v, ok := parseAddonVersion(version)
		require.True(t, ok, version)
		index, place := table.rangeOf(v)
		require.Equal(t, want.index, index, version)
		require.Equal(t, want.place, place, version)
	}
	table.openEnded = true
	index, place := table.rangeOf(addonV(t, "3.0.0"))
	require.Equal(t, 3, index)
	require.Equal(t, placeIn, place, "an open-ended table covers every later version")
}

func TestCompatTable_StatusAndPick(t *testing.T) {
	table := testTable(t)
	require.Equal(t, ComponentOK, table.status(0, placeIn, k8s(31)))
	require.Equal(t, ComponentNotDeclared, table.status(0, placeIn, k8s(32)))
	require.Equal(t, ComponentIncompatible, table.status(2, placeIn, k8s(34)), "the project says it breaks")
	require.Equal(t, ComponentIncompatible, table.status(2, placeIn, k8s(36)))
	require.Equal(t, ComponentNotDeclared, table.status(-1, placeOlder, k8s(33)), "past what the oldest range declares")
	require.Equal(t, ComponentUnknown, table.status(-1, placeOlder, k8s(30)))
	require.Equal(t, ComponentUnknown, table.status(3, placeNewer, k8s(30)))

	j, timing, ok := table.pick(0, k8s(31), k8s(32))
	require.True(t, ok)
	require.Equal(t, "1.0.5", table.ranges[j].since)
	require.Equal(t, TimingBeforeControlPlane, timing)

	j, timing, ok = table.pick(2, k8s(33), k8s(34))
	require.True(t, ok)
	require.Equal(t, "1.2", table.ranges[j].since, "not the range that breaks")
	require.Equal(t, TimingBeforeControlPlane, timing)

	j, timing, ok = table.pick(-1, k8s(27), k8s(33))
	require.True(t, ok)
	require.Equal(t, "1.1", table.ranges[j].since, "the oldest that declares the target, after: none declares both")
	require.Equal(t, TimingAfterControlPlane, timing)

	_, _, ok = table.pick(3, k8s(35), k8s(36))
	require.False(t, ok, "none declares 1.36")
	_, _, ok = table.pick(3, k8s(31), k8s(31))
	require.False(t, ok, "never an older range")
}

func TestThirdParty_NotDeclaredBeforeTheControlPlane(t *testing.T) {
	cm := party("cert-manager", "quay.io/jetstack/cert-manager-controller:v1.15.3", InstallHelm, "infra/cm")
	report := Evaluate(partyFacts(t, "v1.33.4-eks-1", PlatformEKS, cm), testSupport(t), testNow)
	component := componentOf(t, report, "cert-manager")
	require.Equal(t, "https://cert-manager.io/docs/releases/", component.Source)
	require.Equal(t, map[string]ComponentStatus{"1.34": ComponentNotDeclared, "1.35": ComponentNotDeclared, "1.36": ComponentNotDeclared, "1.37": ComponentNotDeclared},
		stepStatuses(component))
	require.Equal(t, "1.19", component.Steps[0].Wanted)
	require.Equal(t, TimingBeforeControlPlane, component.Steps[0].Timing)
	require.Equal(t, "1.21", component.Steps[2].Wanted)
	require.Empty(t, component.Steps[3].Wanted, "no cert-manager release declares 1.37")

	found := findings(report, CheckComponents)
	require.Len(t, found, 1, "once per component")
	finding := found[0]
	require.Equal(t, SeverityWarning, finding.Severity)
	require.Equal(t, minor("1.34"), finding.Step)
	require.Equal(t, TimingBeforeControlPlane, finding.Timing)
	require.Equal(t, "cert-manager v1.15.3 is not declared for 1.34", finding.Title)
	require.Equal(t, "Its project declares Kubernetes 1.25 to 1.32 for cert-manager 1.15.", finding.Detail)
	require.Equal(t, "Before upgrading the control plane to 1.34, upgrade the Helm release infra/cm so that cert-manager runs 1.19 (its newest patch).", finding.Action)
	require.Equal(t, []string{
		"Image quay.io/jetstack/cert-manager-controller:v1.15.3.",
		"Installed by the Helm release infra/cm.",
		"Compatibility: https://cert-manager.io/docs/releases/ (checked 2026-12-14).",
	}, finding.Evidence)
}

// Only a project's statement that a version does not work is a Blocker — said
// to be broken on the cluster's minor already, too; a mark of policy is not.
func TestThirdParty_ExplicitBreakIsABlocker(t *testing.T) {
	dns := party("external-dns", "registry.k8s.io/external-dns/external-dns:v0.9.0", InstallSelf, "")
	report := Evaluate(partyFacts(t, "v1.29.5", PlatformKubernetes, dns), testSupport(t), testNow)
	require.Equal(t, ComponentIncompatible, componentOf(t, report, "external-dns").Steps[0].Status)
	found := findings(report, CheckComponents)
	require.Len(t, found, 1)
	blocker := found[0]
	require.Equal(t, SeverityBlocker, blocker.Severity)
	require.Equal(t, minor("1.30"), blocker.Step)
	require.Equal(t, "ExternalDNS v0.9.0 does not work on 1.30", blocker.Title)
	require.Equal(t, "The project's compatibility table marks ExternalDNS 0.9 and older as not working on Kubernetes 1.22 and later: "+
		"they read Ingresses through extensions/v1beta1, which 1.22 removed. The cluster's 1.29 is among them already.", blocker.Detail)
	require.Equal(t, "Before upgrading the control plane to 1.30, update ExternalDNS to 0.10 (its newest patch).", blocker.Action)
	require.Equal(t, "Installed without Helm.", blocker.Evidence[1])

	// At the newest minor, the cluster as it is.
	found = findings(Evaluate(partyFacts(t, "v1.37.1", PlatformKubernetes, dns), testSupport(t), testNow), CheckComponents)
	require.Len(t, found, 1)
	require.True(t, found[0].Step.IsZero())
	require.Equal(t, "ExternalDNS v0.9.0 does not work on 1.37", found[0].Title)

	// 0.10 to 0.17 past 1.32: the table's mark, not a break (Endpoints are still served).
	dns = party("external-dns", "registry.k8s.io/external-dns/external-dns:v0.15.0", InstallSelf, "")
	found = findings(Evaluate(partyFacts(t, "v1.32.5-eks-1", PlatformEKS, dns), testSupport(t), testNow), CheckComponents)
	require.Len(t, found, 1)
	require.Equal(t, SeverityWarning, found[0].Severity)
	require.Equal(t, "ExternalDNS v0.15.0 is not declared for 1.33", found[0].Title)
	require.Equal(t, "Before upgrading the control plane to 1.33, update ExternalDNS to 0.18 (its newest patch).", found[0].Action)
}

// A version newer than the cluster is below its range on the first steps: no
// finding there, and nothing to hide the step it is too old for.
func TestThirdParty_AheadOfTheCluster(t *testing.T) {
	cm := party("cert-manager", "quay.io/jetstack/cert-manager-controller:v1.19.0", InstallHelm, "infra/cm")
	report := Evaluate(partyFacts(t, "v1.29.9-eks-1", PlatformEKS, cm), testSupport(t), testNow)
	component := componentOf(t, report, "cert-manager")
	require.Equal(t, ComponentNotDeclared, component.Steps[0].Status, "1.30 is below 1.19's 1.31–1.35")
	require.Empty(t, component.Steps[0].Wanted)
	require.Equal(t, ComponentOK, component.Steps[1].Status)
	found := findings(report, CheckComponents)
	require.Len(t, found, 1)
	require.Equal(t, minor("1.36"), found[0].Step)
	require.Equal(t, "Before upgrading the control plane to 1.36, upgrade the Helm release infra/cm so that cert-manager runs 1.21 (its newest patch).", found[0].Action)
}

// Past its range, where only older releases declare the target.
func TestThirdParty_OnlyOlderReleasesDeclareIt(t *testing.T) {
	saved := karpenterCompat.ranges
	t.Cleanup(func() { karpenterCompat.ranges = saved })
	karpenterCompat.ranges = []compatRange{declared("1.0", 30, 36), declared("1.1", 33, 35)}
	require.NoError(t, karpenterCompat.parse())
	report := Evaluate(partyFacts(t, "v1.35.3-eks-1", PlatformEKS, party("karpenter", "public.ecr.aws/karpenter/controller:1.1.0", InstallSelf, "")),
		testSupport(t), testNow)
	found := findings(report, CheckComponents)
	require.Len(t, found, 1)
	require.Equal(t, "Only Karpenter releases older than 1.1.0 declare 1.36: check its compatibility page before upgrading.", found[0].Action)
}

// A Blocker on a later step wins over a Warning on an earlier one: the one
// finding never hides it.
func TestThirdParty_BlockerFirst(t *testing.T) {
	saved := karpenterCompat.ranges
	t.Cleanup(func() { karpenterCompat.ranges = saved })
	karpenterCompat.ranges = []compatRange{
		{since: "1.0", min: k8s(30), max: k8s(34), breaks: k8s(36), statement: "Not on 1.36."},
		declared("1.1", 33, 37),
	}
	require.NoError(t, karpenterCompat.parse())
	report := Evaluate(partyFacts(t, "v1.34.2-eks-1", PlatformEKS, party("karpenter", "public.ecr.aws/karpenter/controller:1.0.2", InstallHelm, "kube-system/karpenter")),
		testSupport(t), testNow)
	require.Equal(t, map[string]ComponentStatus{"1.35": ComponentNotDeclared, "1.36": ComponentIncompatible, "1.37": ComponentIncompatible},
		stepStatuses(componentOf(t, report, "karpenter")))
	found := findings(report, CheckComponents)
	require.Len(t, found, 1)
	require.Equal(t, SeverityBlocker, found[0].Severity)
	require.Equal(t, minor("1.36"), found[0].Step)
}

// No release declares both sides of the step: right after the control plane,
// a Warning even where the project says the version breaks.
func TestThirdParty_RightAfterTheControlPlane(t *testing.T) {
	saved := karpenterCompat.ranges
	t.Cleanup(func() { karpenterCompat.ranges = saved })
	karpenterCompat.ranges = []compatRange{
		{since: "1.0", min: k8s(30), max: k8s(34), breaks: k8s(35), statement: "Not on 1.35."},
		declared("1.1", 35, 37),
	}
	require.NoError(t, karpenterCompat.parse())
	report := Evaluate(partyFacts(t, "v1.34.2-eks-1", PlatformEKS, party("karpenter", "public.ecr.aws/karpenter/controller:1.0.2", InstallHelm, "kube-system/karpenter")),
		testSupport(t), testNow)
	found := findings(report, CheckComponents)
	require.Len(t, found, 1)
	require.Equal(t, SeverityWarning, found[0].Severity)
	require.Equal(t, TimingAfterControlPlane, found[0].Timing)
	require.Equal(t, "No Karpenter release declares both 1.34 and 1.35: right after upgrading the control plane to 1.35, "+
		"upgrade the Helm release kube-system/karpenter so that Karpenter runs 1.1 (its newest patch).", found[0].Action)
}

func TestThirdParty_NoReleaseDeclaresTheTarget(t *testing.T) {
	keda := party("keda", "ghcr.io/kedacore/keda:2.21.0", InstallHelm, "keda/keda")
	report := Evaluate(partyFacts(t, "v1.36.2-gke.100", PlatformGKE, keda), testSupport(t), testNow)
	found := findings(report, CheckComponents)
	require.Len(t, found, 1)
	require.Equal(t, minor("1.37"), found[0].Step)
	require.Equal(t, TimingNone, found[0].Timing)
	require.Equal(t, "No KEDA release declares 1.37 yet (data checked 2026-12-14): check its compatibility page before upgrading.", found[0].Action)
}

func TestThirdParty_OlderThanTheData(t *testing.T) {
	karpenter := party("karpenter", "public.ecr.aws/karpenter/controller:v0.19.0", InstallSelf, "")
	report := Evaluate(partyFacts(t, "v1.33.4-eks-1", PlatformEKS, karpenter), testSupport(t), testNow)
	found := findings(report, CheckComponents)
	require.Len(t, found, 1)
	require.Equal(t, minor("1.34"), found[0].Step)
	require.Equal(t, "Its compatibility data starts at Karpenter 0.21, which declares Kubernetes 1.21 to 1.24.", found[0].Detail)
	require.Equal(t, "Before upgrading the control plane to 1.34, update Karpenter to 1.6 (its newest patch).", found[0].Action)
	require.Contains(t, coverageFor(t, report, CheckComponents).Note, "Karpenter v0.19.0 is older than any release its compatibility data "+
		"(checked 2026-12-14) knows: it is judged only past the oldest release's minors.")
}

// Newer than the table knows, or no version: not judged, and the coverage
// says why; an open-ended table judges any later version.
func TestThirdParty_UnjudgedVersions(t *testing.T) {
	newer := party("cert-manager", "quay.io/jetstack/cert-manager-controller:v1.22.0", InstallHelm, "infra/cm")
	digest := party("argo-cd", "quay.io/argoproj/argocd@sha256:abc", InstallHelm, "argocd/argo")
	alb := party("aws-load-balancer-controller", "public.ecr.aws/eks/aws-load-balancer-controller:v9.0.0", InstallHelm, "kube-system/lbc")
	report := Evaluate(partyFacts(t, "v1.35.3-gke.100", PlatformGKE, newer, digest, alb), testSupport(t), testNow)
	require.Empty(t, findings(report, CheckComponents))
	for _, id := range []string{"cert-manager", "argo-cd"} {
		for _, step := range componentOf(t, report, id).Steps {
			require.Equal(t, ComponentUnknown, step.Status, id)
		}
	}
	require.Equal(t, ComponentOK, componentOf(t, report, "aws-load-balancer-controller").Steps[0].Status)
	coverage := coverageFor(t, report, CheckComponents)
	require.Equal(t, CoverageChecked, coverage.State)
	require.Equal(t, "Argo CD: the image is named by digest alone: its version is unknown. "+
		"cert-manager v1.22.0 is newer than any release its compatibility data (checked 2026-12-14) knows.", coverage.Note)
}

func TestThirdParty_VersionFromTheChart(t *testing.T) {
	cm := party("cert-manager", "harbor.corp/library/cm-controller:v1.19.1", InstallHelm, "infra/cm")
	cm.FromChart = true
	report := Evaluate(partyFacts(t, "v1.35.3-gke.100", PlatformGKE, cm), testSupport(t), testNow)
	require.Equal(t, "The version is the Helm chart's appVersion.", componentOf(t, report, "cert-manager").VersionNote)
	found := findings(report, CheckComponents)
	require.Len(t, found, 1)
	require.Equal(t, minor("1.36"), found[0].Step)
	require.Contains(t, found[0].Evidence, "Version from the Helm chart's appVersion.")
	require.Empty(t, coverageFor(t, report, CheckComponents).Note, "a version read is no coverage gap")

	cm.Version = ""
	report = Evaluate(partyFacts(t, "v1.35.3-gke.100", PlatformGKE, cm), testSupport(t), testNow)
	require.Equal(t, "Neither the image nor its Helm chart names a version.", componentOf(t, report, "cert-manager").VersionNote)
}

// With no step left (the newest minor), a version too old for the cluster as
// it is says so, whatever the target.
func TestThirdParty_TheClusterAsItIs(t *testing.T) {
	kyverno := party("kyverno", "ghcr.io/kyverno/kyverno:v1.16.0", InstallHelm, "kyverno/kyverno")
	report := Evaluate(partyFacts(t, "v1.37.1-eks-1", PlatformEKS, kyverno), testSupport(t), testNow)
	found := findings(report, CheckComponents)
	require.Len(t, found, 1)
	require.True(t, found[0].Step.IsZero())
	require.Equal(t, SeverityWarning, found[0].Severity)
	require.Equal(t, "Kyverno v1.16.0 is not declared for 1.37", found[0].Title)
	require.Equal(t, "Upgrade the Helm release kyverno/kyverno so that Kyverno runs 1.20 (its newest patch).", found[0].Action)

	// Newer than the cluster's minor is no finding.
	kyverno = party("kyverno", "ghcr.io/kyverno/kyverno:v1.20.0", InstallHelm, "kyverno/kyverno")
	report = Evaluate(partyFacts(t, "v1.33.4-eks-1", PlatformEKS, kyverno), testSupport(t), testNow)
	require.Empty(t, findings(report, CheckComponents))
}

func TestThirdParty_ClusterAutoscalerFollowsTheControlPlane(t *testing.T) {
	// Far behind: v1.26.2 by hand on 1.34.
	ca := party(clusterAutoscaler, "registry.k8s.io/autoscaling/cluster-autoscaler:v1.26.2", InstallSelf, "")
	report := Evaluate(partyFacts(t, "v1.34.2-eks-1", PlatformEKS, ca), testSupport(t), testNow)
	component := componentOf(t, report, clusterAutoscaler)
	require.Equal(t, clusterAutoscalerData.source, component.Source)
	require.Equal(t, ComponentUpdate, component.Steps[0].Status)
	require.Equal(t, "1.35", component.Steps[0].Wanted)
	require.Equal(t, TimingAfterControlPlane, component.Steps[0].Timing)
	found := findings(report, CheckComponents)
	require.Len(t, found, 4, "the mismatch now, the update after each of 1.35, 1.36, 1.37")
	lag := found[0]
	require.True(t, lag.Step.IsZero())
	require.Equal(t, "Cluster Autoscaler 1.26 does not match the control plane", lag.Title)
	require.Equal(t, "Cluster Autoscaler v1.26.2 runs on a 1.34 control plane; the project recommends the release made for the control plane's minor.", lag.Detail)
	require.Equal(t, "Update Cluster Autoscaler to 1.34 (its newest patch).", lag.Action)
	step := found[1]
	require.Equal(t, minor("1.35"), step.Step)
	require.Equal(t, "Update Cluster Autoscaler after the control plane upgrade to 1.35", step.Title)
	require.Equal(t, "After upgrading the control plane to 1.35, update Cluster Autoscaler to 1.35 (its newest patch).", step.Action)

	// Matching: only the updates; ahead of a step: that step is not declared,
	// with no finding of its own.
	ca = party(clusterAutoscaler, "registry.k8s.io/autoscaling/cluster-autoscaler:v1.36.1", InstallHelm, "kube-system/aws-cluster-autoscaler")
	report = Evaluate(partyFacts(t, "v1.35.3-eks-1", PlatformEKS, ca), testSupport(t), testNow)
	require.Equal(t, map[string]ComponentStatus{"1.36": ComponentOK, "1.37": ComponentUpdate}, stepStatuses(componentOf(t, report, clusterAutoscaler)))
	found = findings(report, CheckComponents)
	require.Len(t, found, 2, "the mismatch now and the update after 1.37")
	require.Equal(t, "Upgrade the control plane to 1.36, the minor it is made for, or upgrade the Helm release kube-system/aws-cluster-autoscaler "+
		"so that Cluster Autoscaler runs 1.35 (its newest patch).", found[0].Action, "ahead of the control plane: not simply taken back")
	require.Equal(t, "After upgrading the control plane to 1.37, upgrade the Helm release kube-system/aws-cluster-autoscaler so that Cluster Autoscaler runs 1.37 (its newest patch).",
		found[1].Action)

	ca = party(clusterAutoscaler, "registry.k8s.io/autoscaling/cluster-autoscaler:v1.37.0", InstallSelf, "")
	report = Evaluate(partyFacts(t, "v1.35.3-eks-1", PlatformEKS, ca), testSupport(t), testNow)
	require.Equal(t, map[string]ComponentStatus{"1.36": ComponentNotDeclared, "1.37": ComponentOK}, stepStatuses(componentOf(t, report, clusterAutoscaler)))
	require.Len(t, findings(report, CheckComponents), 1, "the mismatch now")
}

func TestThirdParty_IngressNginxRetired(t *testing.T) {
	nginx := party("ingress-nginx", "registry.k8s.io/ingress-nginx/controller:v1.12.1", InstallHelm, "ingress/nginx")
	report := Evaluate(partyFacts(t, "v1.33.4-gke.100", PlatformGKE, nginx), testSupport(t), testNow)
	found := findings(report, CheckComponents)
	require.Len(t, found, 2, "retired, and not declared for 1.34")
	retired := found[0]
	require.True(t, retired.Step.IsZero())
	require.Equal(t, SeverityWarning, retired.Severity)
	require.Equal(t, "Ingress NGINX Controller is retired", retired.Title)
	require.Equal(t, "Plan a move to a Gateway API implementation or another Ingress controller.", retired.Action)
	require.Contains(t, retired.Evidence, "Announcement: https://kubernetes.io/blog/2025/11/11/ingress-nginx-retirement/")
	require.Equal(t, "Before upgrading the control plane to 1.34, upgrade the Helm release ingress/nginx so that Ingress NGINX Controller runs 1.14 (its newest patch).",
		found[1].Action)

	// Retired whatever its version says.
	nginx.Version, nginx.Image = "", "registry.k8s.io/ingress-nginx/controller@sha256:abc"
	found = findings(Evaluate(partyFacts(t, "v1.33.4-gke.100", PlatformGKE, nginx), testSupport(t), testNow), CheckComponents)
	require.Len(t, found, 1)
	require.Equal(t, "Ingress NGINX Controller is retired", found[0].Title)
}

// The load balancer controller and metrics-server declare no upper bound: an
// old one on a new minor is no finding.
func TestThirdParty_NoUpperBound(t *testing.T) {
	report := Evaluate(partyFacts(t, "v1.34.2-eks-1", PlatformEKS,
		party("aws-load-balancer-controller", "602401143452.dkr.ecr.us-west-2.amazonaws.com/amazon/aws-load-balancer-controller:v2.4.3",
			InstallHelm, "kube-system/aws-load-balancer-controller"),
		party("metrics-server", "mirror.example.com/registry-k8s-io-proxy/metrics-server/metrics-server:v0.8.0",
			InstallHelm, "kube-system/metrics-server"),
	), testSupport(t), testNow)
	require.Empty(t, findings(report, CheckComponents))
	for _, id := range []string{"aws-load-balancer-controller", "metrics-server"} {
		for _, step := range componentOf(t, report, id).Steps {
			require.Equal(t, ComponentOK, step.Status, id)
		}
	}
}

func TestThirdParty_HelmNotFullyRead(t *testing.T) {
	facts := partyFacts(t, "v1.35.3-gke.100", PlatformGKE)
	facts.HelmCoverage = Coverage{State: CoveragePartial}
	report := Evaluate(facts, testSupport(t), testNow)
	require.Equal(t, "Not every Helm release was read: a component known only by its chart may be missing.",
		coverageFor(t, report, CheckComponents).Note)
}

func TestWantedText(t *testing.T) {
	require.Equal(t, "1.17 (its newest patch)", wantedText("1.17"))
	require.Equal(t, "1.0.5 or later", wantedText("1.0.5"))
}
