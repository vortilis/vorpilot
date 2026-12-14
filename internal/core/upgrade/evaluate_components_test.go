// evaluate_components_test.go: a component the data does not list for a
// step's target blocks the first such step, with the version to move to and
// how by install; with no version for both sides it is due right after the
// control plane; kube-proxy follows the control plane after each step; an
// unjudgeable version is unknown with the coverage saying why; the report
// dates its data by the add-on data on EKS.
package upgrade

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func component(id, version string, install InstallKind) ComponentFacts {
	image := ecr + "eks/" + id + ":" + version
	return ComponentFacts{
		ID: id, Image: image, Version: version, Install: install,
		Workloads: []ObjectRef{{Kind: "Deployment", ResourceType: "apps.deployments", Namespace: "kube-system", Name: id}},
	}
}

func eksFacts(t *testing.T, version string, components ...ComponentFacts) *Facts {
	facts := testFacts(t, version, PlatformEKS)
	facts.Components = components
	facts.ComponentsCoverage = Coverage{State: CoverageChecked}
	return facts
}

func componentOf(t *testing.T, report *Report, id string) Component {
	t.Helper()
	for _, c := range report.Components {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no component %s", id)
	return Component{}
}

func TestComponents_TooOldBlocksTheFirstStepItDoesNotRunOn(t *testing.T) {
	report := Evaluate(eksFacts(t, "v1.33.4-eks-1", component("coredns", "v1.11.1-eksbuild.3", InstallAddon)), testSupport(t), testNow)
	coredns := componentOf(t, report, "coredns")
	require.Equal(t, "CoreDNS", coredns.Title)
	require.Equal(t, "v1.12.1-eksbuild.2", coredns.Default, "the current minor's default")
	statuses := map[string]ComponentStatus{}
	for _, step := range coredns.Steps {
		statuses[step.To.String()] = step.Status
	}
	require.Equal(t, map[string]ComponentStatus{"1.34": ComponentOK, "1.35": ComponentIncompatible, "1.36": ComponentIncompatible, "1.37": ComponentIncompatible}, statuses)

	found := findings(report, CheckComponents)
	require.Len(t, found, 1, "the first step it blocks says it all")
	blocker := found[0]
	require.Equal(t, SeverityBlocker, blocker.Severity)
	require.Equal(t, minor("1.35"), blocker.Step)
	require.Equal(t, TimingBeforeControlPlane, blocker.Timing)
	require.Equal(t, "CoreDNS v1.11.1-eksbuild.3 does not run on 1.35", blocker.Title)
	require.Equal(t, "EKS lists v1.12.1-eksbuild.2 and later for 1.35.", blocker.Detail)
	require.Equal(t, "Before upgrading the control plane to 1.35, update the coredns add-on to v1.12.1-eksbuild.2.", blocker.Action)
	require.Equal(t, []string{"Image " + ecr + "eks/coredns:v1.11.1-eksbuild.3.", "Installed as an EKS add-on."}, blocker.Evidence)
	require.Equal(t, "coredns", blocker.Objects[0].Name)
}

func TestComponents_AlreadyUnlistedAndNoVersionForBothSides(t *testing.T) {
	report := Evaluate(eksFacts(t, "v1.36.5-eks-1", component("coredns", "v1.8.7-eksbuild.1", InstallSelf)), testSupport(t), testNow)
	found := findings(report, CheckComponents)
	require.Len(t, found, 1)
	finding := found[0]
	require.Equal(t, minor("1.37"), finding.Step)
	require.Equal(t, "EKS lists v1.13.1-eksbuild.1 and later for 1.37. It is not a version EKS lists for 1.36 either.", finding.Detail)
	require.Equal(t, SeverityBlocker, finding.Severity, "1.37's default runs on 1.36: update before")
	require.Equal(t, "Before upgrading the control plane to 1.37, update CoreDNS to v1.13.1-eksbuild.1 (or move it to the EKS add-on).", finding.Action)

	// The newest minor: no step, so the cluster as it is says it.
	facts := eksFacts(t, "v1.37.1-eks-1", component("coredns", "v1.8.7-eksbuild.1", InstallSelf))
	found = findings(Evaluate(facts, testSupport(t), testNow), CheckComponents)
	require.Len(t, found, 1)
	require.True(t, found[0].Step.IsZero())
	require.Equal(t, SeverityWarning, found[0].Severity)
	require.Equal(t, "CoreDNS v1.8.7-eksbuild.1 is not a version EKS lists for 1.37", found[0].Title)
	require.Equal(t, "EKS lists v1.13.1-eksbuild.1 and later for 1.37.", found[0].Detail)
	require.Equal(t, "Update CoreDNS to v1.13.1-eksbuild.1 (or move it to the EKS add-on).", found[0].Action)
}

func TestComponents_NothingRunsOnBothSides(t *testing.T) {
	// EFS v2.1.0 runs up to 1.33; with no default for 1.34, the newest that
	// runs on 1.33 and 1.34 is v3.0.1. Installed by Helm, the action says so.
	efs := component("aws-efs-csi-driver", "v2.1.0-eksbuild.1", InstallHelm)
	efs.HelmRelease = "kube-system/efs"
	report := Evaluate(eksFacts(t, "v1.33.4-eks-1", efs), testSupport(t), testNow)
	found := findings(report, CheckComponents)
	require.Len(t, found, 1)
	require.Equal(t, minor("1.34"), found[0].Step)
	require.Equal(t, "Before upgrading the control plane to 1.34, upgrade the Helm release kube-system/efs so that Amazon EFS CSI driver runs v3.0.1-eksbuild.1.", found[0].Action)
	require.Equal(t, "Installed by the Helm release kube-system/efs.", found[0].Evidence[1])

	// A made-up add-on with a gap between the sides.
	data := testSupport(t)
	data.EKSAddons.addons["coredns"] = &addonVersions{
		versions: []listedVersion{
			{version: addonV(t, "v2.0.0-eksbuild.1"), minors: minorSet(1 << 35)},
			{version: addonV(t, "v1.0.0-eksbuild.1"), minors: minorSet(1 << 34)},
		},
		defaults: map[Minor]addonVersion{minor("1.35"): addonV(t, "v2.0.0-eksbuild.1")},
	}
	found = findings(Evaluate(eksFacts(t, "v1.34.2-eks-1", component("coredns", "v1.0.0-eksbuild.1", InstallAddon)), data, testNow), CheckComponents)
	require.Len(t, found, 1)
	require.Equal(t, SeverityWarning, found[0].Severity)
	require.Equal(t, TimingAfterControlPlane, found[0].Timing)
	require.Equal(t, "No version EKS lists runs on both 1.34 and 1.35: right after upgrading the control plane to 1.35, update the coredns add-on to v2.0.0-eksbuild.1.", found[0].Action)
}

func TestComponents_HoleAndBuildlessTag(t *testing.T) {
	report := Evaluate(eksFacts(t, "v1.34.2-eks-1",
		component("aws-ebs-csi-driver", "v1.48.0", InstallAddon)), testSupport(t), testNow)
	ebs := componentOf(t, report, "aws-ebs-csi-driver")
	require.Equal(t, ComponentOK, ebs.Steps[0].Status, "some build of v1.48.0 runs on 1.35")
	require.Equal(t, ComponentIncompatible, ebs.Steps[1].Status)

	report = Evaluate(eksFacts(t, "v1.34.2-eks-1",
		component("aws-ebs-csi-driver", "v1.48.0-eksbuild.1", InstallAddon)), testSupport(t), testNow)
	found := findings(report, CheckComponents)
	require.Len(t, found, 1)
	require.Equal(t, minor("1.35"), found[0].Step, "build 1 has a hole at 1.35")
	require.Equal(t, "EKS does not list it for 1.35, though it lists older and newer versions.", found[0].Detail)
}

func TestComponents_KubeProxyFollowsTheControlPlane(t *testing.T) {
	report := Evaluate(eksFacts(t, "v1.35.3-eks-1", component("kube-proxy", "v1.35.3-eksbuild.75", InstallSelf)), testSupport(t), testNow)
	found := findings(report, CheckComponents)
	require.Len(t, found, 2, "after each of 1.36 and 1.37")
	first := found[0]
	require.Equal(t, minor("1.36"), first.Step)
	require.Equal(t, SeverityWarning, first.Severity)
	require.Equal(t, TimingAfterControlPlane, first.Timing)
	require.Equal(t, "Update kube-proxy after the control plane upgrade to 1.36", first.Title)
	require.Equal(t, "After upgrading the control plane to 1.36, update kube-proxy to v1.36.0-eksbuild.71 (or move it to the EKS add-on).", first.Action)
	proxy := componentOf(t, report, "kube-proxy")
	require.Equal(t, ComponentUpdate, proxy.Steps[0].Status)
	require.Equal(t, "v1.36.0-eksbuild.71", proxy.Steps[0].Wanted)

	// Out of its window: the kube-proxy check's Blocker, not a second one.
	report = Evaluate(eksFacts(t, "v1.34.2-eks-1", component("kube-proxy", "v1.31.2-eksbuild.3", InstallAddon)), testSupport(t), testNow)
	for _, finding := range findings(report, CheckComponents) {
		require.NotEqual(t, SeverityBlocker, finding.Severity, finding.Title)
	}
	require.Equal(t, ComponentIncompatible, componentOf(t, report, "kube-proxy").Steps[0].Status)
}

// kube-proxy left on an older minor by an earlier upgrade: said whatever the target.
func TestComponents_KubeProxyLagsTheControlPlane(t *testing.T) {
	report := Evaluate(eksFacts(t, "v1.36.5-eks-1", component("kube-proxy", "v1.35.3-eksbuild.75", InstallAddon)), testSupport(t), testNow)
	found := findings(report, CheckComponents)
	require.Len(t, found, 2, "the lag now, the update after 1.37")
	lag := found[0]
	require.True(t, lag.Step.IsZero())
	require.Equal(t, SeverityWarning, lag.Severity)
	require.Equal(t, "kube-proxy lags the control plane", lag.Title)
	require.Equal(t, "kube-proxy runs v1.35.3-eksbuild.75 on a 1.36 control plane; its minor follows the control plane's.", lag.Detail)
	require.Equal(t, "Update the kube-proxy add-on to v1.36.0-eksbuild.71.", lag.Action)
	require.Equal(t, minor("1.37"), found[1].Step)
}

func TestComponents_UnknownVersions(t *testing.T) {
	digest := component("coredns", "", InstallAddon)
	digest.Image = ecr + "eks/coredns@sha256:abc"
	efs := component("aws-efs-csi-driver", "v9.9.9", InstallAddon) // not a listed version: its tag scheme is unverified
	newer := component("vpc-cni", "v1.99.0-eksbuild.1", InstallAddon)
	report := Evaluate(eksFacts(t, "v1.35.3-eks-1", digest, efs, newer), testSupport(t), testNow)
	require.Empty(t, findings(report, CheckComponents))
	for _, id := range []string{"coredns", "aws-efs-csi-driver", "vpc-cni"} {
		for _, step := range componentOf(t, report, id).Steps {
			require.Equal(t, ComponentUnknown, step.Status, id)
		}
	}
	coverage := coverageFor(t, report, CheckComponents)
	require.Equal(t, CoverageChecked, coverage.State)
	require.Equal(t, "EKS add-on versions as of 2026-11-20. Amazon EFS CSI driver: the image tag is not a version EKS lists for this add-on. "+
		"CoreDNS: the image is named by digest alone: its version is unknown. "+
		"Amazon VPC CNI v1.99.0-eksbuild.1 is newer than any version the add-on data (as of 2026-11-20) lists for 1.35, 1.36, 1.37.",
		coverage.Note, "by title, then what the data does not tell")
}

// A minor EKS does not offer yet: the data has nothing for it, so nothing is
// judged there — never a Blocker for every add-on.
func TestComponents_TargetTheDataDoesNotCover(t *testing.T) {
	support := testSupport(t)
	for _, addon := range support.EKSAddons.addons {
		for i := range addon.versions {
			addon.versions[i].minors &^= 1 << 37
		}
		delete(addon.defaults, minor("1.37"))
	}
	report := Evaluate(eksFacts(t, "v1.36.5-eks-1",
		component("coredns", "v1.13.1-eksbuild.1", InstallAddon),
		component("kube-proxy", "v1.36.0-eksbuild.71", InstallAddon)), support, testNow)
	require.Equal(t, ComponentUnknown, componentOf(t, report, "coredns").Steps[0].Status)
	for _, finding := range findings(report, CheckComponents) {
		require.NotEqual(t, SeverityBlocker, finding.Severity, finding.Title)
	}
	proxy := componentOf(t, report, "kube-proxy").Steps[0]
	require.Equal(t, ComponentUpdate, proxy.Status, "kube-proxy follows the control plane by its minor")
	require.Contains(t, coverageFor(t, report, CheckComponents).Note, "No EKS add-on versions for 1.37 yet: the EKS add-ons are not judged there.")
}

// A build the data does not list — newer than it, or withdrawn — is judged by
// its x.y.z.
func TestComponents_UnlistedBuild(t *testing.T) {
	report := Evaluate(eksFacts(t, "v1.36.5-eks-1",
		component("kube-proxy", "v1.36.0-eksbuild.99", InstallAddon),
		component("coredns", "v1.12.1-eksbuild.40", InstallAddon)), testSupport(t), testNow)
	require.Equal(t, ComponentUpdate, componentOf(t, report, "kube-proxy").Steps[0].Status)
	require.Equal(t, ComponentIncompatible, componentOf(t, report, "coredns").Steps[0].Status, "v1.12.1 runs up to 1.35")
	found := findings(report, CheckComponents)
	require.Len(t, found, 2)
	require.Equal(t, "CoreDNS v1.12.1-eksbuild.40 does not run on 1.37", found[0].Title, "the Blocker first")
	require.Contains(t, found[0].Detail, "It is not a version EKS lists for 1.36 either.")
	require.Equal(t, "Update kube-proxy after the control plane upgrade to 1.37", found[1].Title)
	require.NotContains(t, coverageFor(t, report, CheckComponents).Note, "add-on data (as of", "nothing left unjudged")
}

func TestComponents_DataDateAndPlatforms(t *testing.T) {
	report := Evaluate(eksFacts(t, "v1.35.3-eks-1"), testSupport(t), testNow)
	require.Equal(t, date("2026-11-20"), report.DataDate, "the add-on data is older than the support dates")
	report = Evaluate(testFacts(t, "v1.35.3-gke.100", PlatformGKE), testSupport(t), testNow)
	require.Equal(t, date("2026-12-01"), report.DataDate)
	coverage := coverageFor(t, report, CheckComponents)
	require.Equal(t, CoverageChecked, coverage.State, "third-party components are looked for everywhere")
	require.NotContains(t, coverage.Note, "EKS")
	require.Empty(t, report.Components)

	support := testSupport(t)
	support.EKSAddons = nil
	report = Evaluate(eksFacts(t, "v1.35.3-eks-1", component("coredns", "v1.12.1-eksbuild.2", InstallAddon)), support, testNow)
	coverage = coverageFor(t, report, CheckComponents)
	require.Equal(t, CoveragePartial, coverage.State)
	require.Contains(t, coverage.Note, "No EKS add-on data: the EKS add-ons are not judged.")
	require.Equal(t, "The add-on data has no versions of it.", componentOf(t, report, "coredns").VersionNote)
}
