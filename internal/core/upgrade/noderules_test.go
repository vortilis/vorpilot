// noderules_test.go: the node rules — the table is complete and was reviewed
// against the API data's minor; each rule finds its nodes and only them, on
// its step, on the cluster as it is once the control plane passed the step,
// or by its date; the AKS OS SKU rules; a rule hiding its nodes from later
// steps; kube-proxy's IPVS mode; the coverage of the node checks.
package upgrade

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNodeRulesAreComplete(t *testing.T) {
	ids := map[string]bool{}
	for _, rule := range nodeRules {
		require.False(t, ids[rule.id], "duplicate id %s", rule.id)
		ids[rule.id] = true
		require.NotEmpty(t, rule.check, rule.id)
		require.NotNil(t, rule.match, rule.id)
		require.True(t, strings.HasPrefix(rule.source, "https://"), rule.id)
		require.NotPanics(t, func() { date(rule.checked) }, rule.id)
		require.NotEmpty(t, rule.title, rule.id)
		require.NotEmpty(t, rule.detail, rule.id)
		require.NotEmpty(t, rule.action, rule.id)
		require.NotEqual(t, rule.step.IsZero(), rule.ends.IsZero(), "%s: a step or a date, not both", rule.id)
		if !rule.step.IsZero() {
			require.NotZero(t, rule.severity, rule.id)
			require.False(t, APIDataMinor.Less(rule.step), "%s: past the data the path reaches", rule.id)
		}
		require.False(t, rule.hidesLater && rule.step.IsZero(), "%s: only a step rule hides later steps", rule.id)
	}
	require.False(t, rulesDate().IsZero())
}

// nodeRulesReviewed is the minor whose "Urgent Upgrade Notes" and the
// providers' pages the node, kube-proxy and volume rules (noderules.go,
// evaluate_noderules.go, volumeplugins.go) were last checked against.
var nodeRulesReviewed = Minor{Major: 1, Minor: 37}

// The rules were read against the newest minor's notes; a newer k8s.io/api
// asks for them to be read again.
func TestNodeRulesReviewedForTheAPIData(t *testing.T) {
	require.Equal(t, APIDataMinor, nodeRulesReviewed,
		"review the node, kube-proxy and volume rules against the Urgent Upgrade Notes of %s and the providers' pages, then move nodeRulesReviewed", APIDataMinor)
}

func TestNodeFactParsers(t *testing.T) {
	name, major := runtimeOf("containerd://1.7.27-k3s1")
	require.Equal(t, "containerd", name)
	require.Equal(t, 1, major)
	name, major = runtimeOf("cri-o://v1.30.1")
	require.Equal(t, "cri-o", name)
	require.Equal(t, 1, major)
	name, _ = runtimeOf("docker")
	require.Empty(t, name)

	require.True(t, isAL2("Amazon Linux 2"))
	require.False(t, isAL2("Amazon Linux 2023.6.20250115"))
	require.Equal(t, 1, cgroupOfImage("Amazon Linux 2"))
	require.Equal(t, 2, cgroupOfImage("Amazon Linux 2023.6.20250115"))
	require.Equal(t, 2, cgroupOfImage("Bottlerocket OS 1.30.0 (aws-k8s-1.31)"))
	require.Equal(t, 0, cgroupOfImage("Ubuntu 22.04.5 LTS"))

	windows := NodeFacts{OS: osWindows, KernelVersion: "10.0.17763.6532"}
	require.True(t, windowsBuild(windows, windows2019Build))
	require.False(t, windowsBuild(windows, windows2022Build))
	require.False(t, windowsBuild(NodeFacts{OS: osLinux, KernelVersion: "10.0.17763.1"}, windows2019Build))
}

func TestNodeRules_CgroupV1OnTheStepThatRefusesIt(t *testing.T) {
	facts := testFacts(t, "v1.33.4", PlatformKubernetes)
	reported := linuxNode("a", "", PoolSelfManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5")
	reported.Cgroup, reported.CgroupFrom = 1, "a"
	byImage := linuxNode("b", "", PoolSelfManaged, "v1.30.9", "Amazon Linux 2", "containerd://1.7.27")
	alreadyOn := linuxNode("c", "", PoolSelfManaged, "v1.35.0", "Ubuntu 22.04.5 LTS", "containerd://2.0.5")
	alreadyOn.Cgroup = 1 // a kubelet that runs 1.35 on v1 was told to
	unknown := linuxNode("d", "", PoolSelfManaged, "v1.33.1", "Debian GNU/Linux 12", "containerd://2.0.5")
	v2 := linuxNode("e", "", PoolSelfManaged, "v1.33.1", "Ubuntu 24.04.1 LTS", "containerd://2.0.5")
	v2.Cgroup, v2.CgroupFrom = 2, "e"
	facts.Nodes = []NodeFacts{reported, byImage, alreadyOn, unknown, v2}
	report := Evaluate(facts, testSupport(t), testNow)

	cgroup := findings(report, CheckNodeCgroup)
	require.Len(t, cgroup, 2)
	v1 := cgroup[0]
	require.Equal(t, "Nodes on cgroup v1", v1.Title)
	require.Equal(t, SeverityBlocker, v1.Severity)
	require.Equal(t, minor("1.35"), v1.Step)
	require.Equal(t, TimingBeforeNodes, v1.Timing)
	require.Equal(t, []string{
		"1 node: Amazon Linux 2, containerd://1.7.27, cgroup v1 (by its OS image).",
		"1 node: Ubuntu 22.04.5 LTS, containerd://2.0.5, cgroup v1 (reported by the kubelet of a).",
	}, v1.Evidence)
	require.Len(t, v1.Objects, 2)
	require.Equal(t, "Nodes whose cgroup version is not known", cgroup[1].Title)
	require.Equal(t, SeverityWarning, cgroup[1].Severity)
	require.Equal(t, []string{"1 node: Debian GNU/Linux 12, containerd://2.0.5, kubelet v1.33.1, cgroup version not reported."}, cgroup[1].Evidence)
}

func TestNodeRules_PastTheControlPlaneTheyAreAboutTheClusterAsItIs(t *testing.T) {
	facts := testFacts(t, "v1.35.2", PlatformKubernetes)
	lagging := linuxNode("a", "workers", PoolSelfManaged, "v1.34.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5")
	lagging.Cgroup, lagging.CgroupFrom = 1, "a"
	facts.Nodes = []NodeFacts{lagging}
	report := Evaluate(facts, testSupport(t), testNow)
	cgroup := findings(report, CheckNodeCgroup)
	require.Len(t, cgroup, 1)
	require.True(t, cgroup[0].Step.IsZero(), "the control plane is past 1.35; the node is not")
	require.Equal(t, TimingBeforeNodes, cgroup[0].Timing)
	require.Equal(t, "Pool workers, 1 node: Ubuntu 22.04.5 LTS, containerd://2.0.5, cgroup v1 (reported by the kubelet of a).", cgroup[0].Evidence[0])
}

func TestNodeRules_CgroupV1OnGKESaysGKEBlocksIt(t *testing.T) {
	facts := testFacts(t, "v1.33.5-gke.100", PlatformGKE)
	node := linuxNode("a", "pool-1", PoolManaged, "v1.33.5-gke.100", "Container-Optimized OS from Google", "containerd://2.0.5")
	node.Cgroup, node.CgroupFrom = 1, "a"
	facts.Nodes = []NodeFacts{node}
	cgroup := findings(Evaluate(facts, testSupport(t), testNow), CheckNodeCgroup)
	require.Len(t, cgroup, 1)
	require.Contains(t, cgroup[0].Detail, "GKE does not upgrade node pools set to cgroup v1")
}

func TestNodeRules_Containerd1(t *testing.T) {
	selfManaged := linuxNode("a", "", PoolSelfManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://1.7.27")
	managed := linuxNode("b", "ng", PoolManaged, "v1.33.1", "Amazon Linux 2023.6.20250115", "containerd://1.7.27")
	fargate := linuxNode("c", "Fargate", PoolFargate, "v1.33.1", "Amazon Linux 2", "containerd://1.7.27")
	newer := linuxNode("d", "", PoolSelfManaged, "v1.33.1", "Ubuntu 22.04.5 LTS", "containerd://2.0.5")

	facts := testFacts(t, "v1.33.4-eks-1", PlatformEKS)
	facts.Nodes = []NodeFacts{selfManaged, managed, fargate, newer}
	runtime := findings(Evaluate(facts, testSupport(t), testNow), CheckNodeRuntime)
	require.Len(t, runtime, 2)
	require.Equal(t, SeverityBlocker, runtime[0].Severity)
	require.Equal(t, minor("1.36"), runtime[0].Step)
	require.Equal(t, "a", runtime[0].Objects[0].Name)
	require.Equal(t, SeverityWarning, runtime[1].Severity, "the node image for 1.36 brings containerd 2")
	require.Equal(t, "b", runtime[1].Objects[0].Name)

	k3s := testFacts(t, "v1.33.4+k3s1", PlatformK3s)
	k3s.Nodes = []NodeFacts{selfManaged}
	report := Evaluate(k3s, testSupport(t), testNow)
	require.Empty(t, findings(report, CheckNodeRuntime), "k3s brings its own containerd")
	require.Equal(t, CoverageNotApplicable, coverageFor(t, report, CheckNodeRuntime).State)

	gke := testFacts(t, "v1.32.4-gke.100", PlatformGKE)
	gke.Nodes = []NodeFacts{linuxNode("g", "pool-1", PoolManaged, "v1.32.4-gke.100", "Container-Optimized OS from Google", "containerd://1.7.27")}
	runtime = findings(Evaluate(gke, testSupport(t), testNow), CheckNodeRuntime)
	require.Len(t, runtime, 1, "GKE moves to containerd 2 at 1.33, not 1.36")
	require.Equal(t, minor("1.33"), runtime[0].Step)
	require.Contains(t, runtime[0].Detail, "GKE pauses automatic upgrades to 1.33")
}

func TestNodeRules_AmazonLinux2OnEKS(t *testing.T) {
	facts := testFacts(t, "v1.32.4-eks-1", PlatformEKS)
	facts.Nodes = []NodeFacts{
		linuxNode("a", "ng-al2", PoolManaged, "v1.32.1", "Amazon Linux 2", "containerd://1.7.27"),
		linuxNode("b", "default", PoolKarpenter, "v1.32.1", "Amazon Linux 2", "containerd://1.7.27"),
		linuxNode("c", "Fargate", PoolFargate, "v1.32.1", "Amazon Linux 2", "containerd://1.7.27"),
		linuxNode("d", "ng-new", PoolManaged, "v1.32.1", "Amazon Linux 2023.6.20250115", "containerd://1.7.27"),
	}
	os := findings(Evaluate(facts, testSupport(t), testNow), CheckNodeOS)
	require.Len(t, os, 3)
	require.Equal(t, "Amazon Linux 2 nodes: support ended on 2026-06-30", os[0].Title, "dated, about the cluster as it is")
	require.Equal(t, SeverityWarning, os[0].Severity)
	require.True(t, os[0].Step.IsZero())
	require.Len(t, os[0].Objects, 2, "Fargate is AWS's to move")
	byTitle := map[string]Finding{}
	for _, finding := range os[1:] {
		require.Equal(t, minor("1.33"), finding.Step)
		require.Equal(t, SeverityBlocker, finding.Severity)
		byTitle[finding.Title] = finding
	}
	require.Equal(t, TimingBeforeNodes, byTitle["Nodes on Amazon Linux 2"].Timing)
	require.Equal(t, TimingBeforeControlPlane, byTitle["Karpenter nodes on Amazon Linux 2"].Timing)
}

// Once the control plane is past 1.33, Karpenter on Amazon Linux 2 already
// launches nothing: no timing, no "before the control plane upgrade".
func TestNodeRules_KarpenterAL2PastTheControlPlane(t *testing.T) {
	facts := testFacts(t, "v1.33.4-eks-1", PlatformEKS)
	facts.Nodes = []NodeFacts{linuxNode("k", "default", PoolKarpenter, "v1.32.1", "Amazon Linux 2", "containerd://1.7.27")}
	var karpenter *Finding
	report := Evaluate(facts, testSupport(t), testNow)
	for i, finding := range report.Findings {
		if finding.Title == "Karpenter nodes on Amazon Linux 2" {
			karpenter = &report.Findings[i]
		}
	}
	require.NotNil(t, karpenter)
	require.True(t, karpenter.Step.IsZero())
	require.Equal(t, TimingNone, karpenter.Timing)
	require.Contains(t, karpenter.Detail, "with the control plane on 1.33 or later")
	require.Equal(t, "Move the EC2NodeClass to Amazon Linux 2023 or Bottlerocket.", karpenter.Action)
}

func TestNodeRules_AutoModeIsAWSsToMove(t *testing.T) {
	facts := testFacts(t, "v1.32.4-eks-1", PlatformEKS)
	auto := linuxNode("a", "general-purpose", PoolAutoMode, "v1.32.1", "Amazon Linux 2", "containerd://1.7.27")
	auto.Cgroup, auto.CgroupFrom = 1, "a"
	facts.Nodes = []NodeFacts{auto}
	report := Evaluate(facts, testSupport(t), testNow)
	require.Empty(t, findings(report, CheckNodeOS))
	require.Empty(t, findings(report, CheckNodeCgroup))
	require.Empty(t, findings(report, CheckNodeRuntime))
}

func TestNodeRules_DatedRuleOnItsDay(t *testing.T) {
	facts := testFacts(t, "v1.32.4-eks-1", PlatformEKS)
	facts.Nodes = []NodeFacts{linuxNode("a", "ng", PoolManaged, "v1.32.1", "Amazon Linux 2", "containerd://1.7.27")}
	os := findings(Evaluate(facts, testSupport(t), date("2026-06-30")), CheckNodeOS)
	require.Equal(t, "Amazon Linux 2 nodes: support ended on 2026-06-30", os[0].Title, "the end day itself is past support")
	require.Equal(t, SeverityWarning, os[0].Severity)
	os = findings(Evaluate(facts, testSupport(t), date("2026-06-29")), CheckNodeOS)
	require.Equal(t, "Amazon Linux 2 nodes: support ends on 2026-06-30", os[0].Title)
	require.Equal(t, SeverityInfo, os[0].Severity)
}

// The kubelets asked are picked among the nodes read: without the nodes the
// cgroup check says what the nodes' list says, with some of them it is partial.
func TestCgroupCoverageOfTheNodesRead(t *testing.T) {
	refused := Coverage{State: CoverageNoAccess, Note: "No permission to list nodes."}
	none := Coverage{State: CoverageNotApplicable, Note: "No node to ask."}
	coverage := cgroupCoverageOf(none, refused, 0)
	require.Equal(t, CoverageNoAccess, coverage.State)
	require.Equal(t, CheckNodeCgroup, coverage.Check)
	require.Equal(t, "No permission to list nodes.", coverage.Note)

	some := Coverage{State: CoveragePartial, Note: "Too many nodes to read them all."}
	coverage = cgroupCoverageOf(Coverage{State: CoverageChecked, Scanned: 2, Total: 2}, some, 20000)
	require.Equal(t, CoveragePartial, coverage.State)
	require.Equal(t, "Nodes: Too many nodes to read them all.", coverage.Note)

	coverage = cgroupCoverageOf(Coverage{State: CoverageChecked}, Coverage{State: CoverageChecked}, 3)
	require.Equal(t, CoverageChecked, coverage.State)
}

func TestNodeRules_AKS(t *testing.T) {
	facts := testFacts(t, "v1.32.4", PlatformAKS)
	ws2019 := NodeFacts{Name: "w19", Pool: "win19", PoolKind: PoolManaged, Kubelet: "v1.32.4", OS: osWindows,
		OSImage: "Windows Server 2019 Datacenter", KernelVersion: "10.0.17763.6532", Runtime: "containerd://1.7.20"}
	ws2022 := ws2019
	ws2022.Name, ws2022.Pool, ws2022.OSImage, ws2022.KernelVersion = "w22", "win22", "Windows Server 2022 Datacenter", "10.0.20348.2966"
	for _, node := range []*NodeFacts{&ws2019, &ws2022} {
		node.KubeletMinor = minor("1.32")
	}
	facts.Nodes = []NodeFacts{
		ws2019, ws2022,
		linuxNode("m", "mariner", PoolManaged, "v1.32.4", "CBL-Mariner/Linux", "containerd://1.6.26"),
		linuxNode("u20", "focal", PoolManaged, "v1.32.4", "Ubuntu 20.04.6 LTS", "containerd://1.7.15"),
		linuxNode("u22", "jammy", PoolManaged, "v1.32.4", "Ubuntu 22.04.5 LTS", "containerd://1.7.15"),
	}
	byTitle := map[string]Finding{}
	for _, finding := range findings(Evaluate(facts, testSupport(t), testNow), CheckNodeOS) {
		byTitle[finding.Title] = finding
	}
	require.Equal(t, minor("1.33"), byTitle["Nodes on Windows Server 2019"].Step)
	require.Equal(t, "w19", byTitle["Nodes on Windows Server 2019"].Objects[0].Name)
	require.Equal(t, []string{"Pool win19, 1 node: Windows Server 2019 Datacenter, kernel 10.0.17763.6532, containerd://1.7.20."},
		byTitle["Nodes on Windows Server 2019"].Evidence)
	require.Equal(t, SeverityWarning, byTitle["Windows Server 2019 nodes: support ended on 2026-03-01"].Severity)
	require.Equal(t, minor("1.37"), byTitle["Nodes on Windows Server 2022"].Step)
	require.Equal(t, "w22", byTitle["Nodes on Windows Server 2022"].Objects[0].Name)
	require.Equal(t, SeverityWarning, byTitle["Azure Linux 2.0 nodes: support ended on 2025-11-30"].Severity)
	require.Equal(t, SeverityInfo, byTitle["Ubuntu 20.04 nodes: support ends on 2027-03-17"].Severity, "not yet")
	require.Equal(t, minor("1.35"), byTitle["Ubuntu 22.04 nodes may move to Ubuntu 24.04"].Step, "no OS SKU label: may")
	require.Equal(t, SeverityInfo, byTitle["Ubuntu 22.04 nodes: support ends on 2027-06-30"].Severity)
	require.Len(t, byTitle, 7)
}

// The OS SKU the pool asked for decides whether Ubuntu 22.04 moves at 1.35
// or blocks at 1.37; nodes that do not say are named in the coverage.
func TestNodeRules_AKSOSSKU(t *testing.T) {
	facts := testFacts(t, "v1.34.2", PlatformAKS)
	withSKU := func(node NodeFacts, sku string) NodeFacts {
		node.OSSKU = sku
		return node
	}
	facts.Nodes = []NodeFacts{
		withSKU(linuxNode("moves", "ubuntu", PoolManaged, "v1.34.2", "Ubuntu 22.04.5 LTS", "containerd://1.7.15"), "Ubuntu"),
		withSKU(linuxNode("stays", "jammy", PoolManaged, "v1.34.2", "Ubuntu 22.04.5 LTS", "containerd://1.7.15"), "Ubuntu2204"),
		withSKU(linuxNode("azl", "azl3", PoolManaged, "v1.34.2", "Microsoft Azure Linux 3.0", "containerd://2.0.0"), "AzureLinux3"),
		withSKU(linuxNode("noble", "noble", PoolManaged, "v1.34.2", "Ubuntu 24.04.2 LTS", "containerd://2.0.0"), "Ubuntu2404"),
		linuxNode("unsaid", "old", PoolManaged, "v1.34.2", "Ubuntu 22.04.5 LTS", "containerd://1.7.15"),
		linuxNode("azl-unsaid", "azl", PoolManaged, "v1.34.2", "Microsoft Azure Linux 3.0", "containerd://2.0.0"),
		// No SKU question for these: an image no SKU rule is about, a virtual node.
		linuxNode("noble-unsaid", "noble2", PoolManaged, "v1.34.2", "Ubuntu 24.04.2 LTS", "containerd://2.0.0"),
		linuxNode("virtual", "aci", PoolManaged, "v1.34.2", "", ""),
	}
	report := Evaluate(facts, testSupport(t), testNow)
	byTitle := map[string]Finding{}
	for _, finding := range findings(report, CheckNodeOS) {
		byTitle[finding.Title] = finding
	}
	moves := byTitle["Ubuntu 22.04 nodes move to Ubuntu 24.04"]
	require.Equal(t, minor("1.35"), moves.Step)
	require.Equal(t, SeverityInfo, moves.Severity)
	require.Equal(t, []ObjectRef{{Kind: "Node", ResourceType: "nodes", Name: "moves"}}, moves.Objects, "the Ubuntu2204 SKU stays on 22.04")
	require.Equal(t, "unsaid", byTitle["Ubuntu 22.04 nodes may move to Ubuntu 24.04"].Objects[0].Name)

	ubuntu2204 := byTitle["Node pools on the Ubuntu2204 OS SKU"]
	require.Equal(t, minor("1.37"), ubuntu2204.Step)
	require.Equal(t, SeverityBlocker, ubuntu2204.Severity)
	require.Equal(t, TimingBeforeNodes, ubuntu2204.Timing)
	require.Equal(t, "stays", ubuntu2204.Objects[0].Name)
	azureLinux3 := byTitle["Node pools on the AzureLinux3 OS SKU"]
	require.Equal(t, minor("1.37"), azureLinux3.Step)
	require.Equal(t, "azl", azureLinux3.Objects[0].Name)

	require.Len(t, byTitle["Ubuntu 22.04 nodes: support ends on 2027-06-30"].Objects, 3, "by the OS image, whatever the SKU")
	require.Len(t, byTitle, 5, "nothing for Ubuntu2404 before 1.39")
	require.Equal(t, "2 Linux nodes carry no kubernetes.azure.com/os-sku-requested label: the OS SKU rules could not judge them.",
		coverageFor(t, report, CheckNodeOS).Note)
}

// FIPS-enabled pools have no Ubuntu 24.04 to move to: no "moves to 24.04"
// for them, and their Ubuntu 22.04 findings say so instead of advising it.
func TestNodeRules_AKSFIPS(t *testing.T) {
	facts := testFacts(t, "v1.34.2", PlatformAKS)
	fips := func(name, sku string) NodeFacts {
		node := linuxNode(name, name, PoolManaged, "v1.34.2", "Ubuntu 22.04.5 LTS", "containerd://1.7.15")
		node.OSSKU, node.FIPS = sku, true
		return node
	}
	facts.Nodes = []NodeFacts{fips("fips-ubuntu", "Ubuntu"), fips("fips-2204", "Ubuntu2204"), fips("fips-unsaid", "")}
	byTitle := map[string]Finding{}
	for _, finding := range findings(Evaluate(facts, testSupport(t), testNow), CheckNodeOS) {
		byTitle[finding.Title] = finding
	}
	require.Len(t, byTitle, 2, "neither 'moves' nor 'may move' to 24.04, nor the advice for pools that can")
	blocker := byTitle["FIPS-enabled node pools on the Ubuntu2204 OS SKU"]
	require.Equal(t, minor("1.37"), blocker.Step)
	require.Equal(t, SeverityBlocker, blocker.Severity)
	require.Equal(t, "fips-2204", blocker.Objects[0].Name)
	require.True(t, strings.HasPrefix(blocker.Action, "Ubuntu 24.04 has no FIPS image yet"), blocker.Action)
	dated := byTitle["FIPS-enabled Ubuntu 22.04 nodes: support ends on 2027-06-30"]
	require.Len(t, dated.Objects, 3)
	require.NotContains(t, dated.Action, "Ubuntu2404 OS SKU")
}

func TestNodeRules_AKSUbuntu2204SupportEnds(t *testing.T) {
	facts := testFacts(t, "v1.34.2", PlatformAKS)
	node := linuxNode("u", "jammy", PoolManaged, "v1.34.2", "Ubuntu 22.04.5 LTS", "containerd://1.7.15")
	node.OSSKU = "Ubuntu2204"
	facts.Nodes = []NodeFacts{node}
	dated := func(now string) Finding {
		for _, finding := range findings(Evaluate(facts, testSupport(t), date(now)), CheckNodeOS) {
			if finding.Step.IsZero() {
				return finding
			}
		}
		t.Fatalf("no dated finding on %s", now)
		return Finding{}
	}
	require.Equal(t, SeverityInfo, dated("2027-06-29").Severity)
	ended := dated("2027-06-30")
	require.Equal(t, SeverityWarning, ended.Severity)
	require.Equal(t, "Ubuntu 22.04 nodes: support ended on 2027-06-30", ended.Title)
}

// A node the 1.33 Amazon Linux 2 rule finds is left out of the rules of
// later steps; a node it does not find stays in them.
func TestNodeRules_AmazonLinux2HidesLaterSteps(t *testing.T) {
	al2 := linuxNode("al2", "ng-al2", PoolManaged, "v1.32.1", "Amazon Linux 2", "containerd://1.7.27")
	karpenter := linuxNode("k", "default", PoolKarpenter, "v1.32.1", "Amazon Linux 2", "containerd://1.7.27")
	ubuntu := linuxNode("u", "", PoolSelfManaged, "v1.32.1", "Ubuntu 22.04.5 LTS", "containerd://1.7.27")
	ubuntu.Cgroup, ubuntu.CgroupFrom = 1, "u"
	// An Amazon Linux 2 node already on 1.33 (a custom AMI): the 1.33 rule is
	// not about it, so it hides nothing.
	custom := linuxNode("custom", "ng-custom", PoolSelfManaged, "v1.33.1", "Amazon Linux 2", "containerd://1.7.27")

	for _, version := range []string{"v1.32.4-eks-1", "v1.33.4-eks-1"} {
		facts := testFacts(t, version, PlatformEKS)
		facts.Nodes = []NodeFacts{al2, karpenter, ubuntu, custom}
		report := Evaluate(facts, testSupport(t), testNow)
		for _, check := range []CheckID{CheckNodeCgroup, CheckNodeRuntime} {
			later := findings(report, check)
			require.NotEmpty(t, later, "%s %s", version, check)
			for _, finding := range later {
				var names []string
				for _, object := range finding.Objects {
					names = append(names, object.Name)
				}
				require.ElementsMatch(t, []string{"u", "custom"}, names, "%s %s: %s", version, check, finding.Title)
			}
		}
		os := findings(report, CheckNodeOS)
		require.Len(t, os, 3, "%s: the dated rule and both 1.33 rules stay", version)
		for _, finding := range os {
			if !strings.Contains(finding.Title, "support ended") {
				require.Contains(t, finding.Detail, "Findings for later versions leave these nodes out", finding.Title)
			}
		}
	}
}

func TestNodeRules_WindowsOnGKE(t *testing.T) {
	facts := testFacts(t, "v1.34.2-gke.100", PlatformGKE)
	facts.Nodes = []NodeFacts{{Name: "w", Pool: "win", PoolKind: PoolManaged, Kubelet: "v1.34.2-gke.100", KubeletMinor: minor("1.34"),
		OS: osWindows, OSImage: "Windows Server 2022 Datacenter", KernelVersion: "10.0.20348.2966"}}
	os := findings(Evaluate(facts, testSupport(t), testNow), CheckNodeOS)
	require.Len(t, os, 1)
	require.Equal(t, SeverityInfo, os[0].Severity)
	require.Equal(t, minor("1.35"), os[0].Step)
}

func TestKubeProxyIPVS(t *testing.T) {
	facts := testFacts(t, "v1.34.1", PlatformKubernetes)
	facts.KubeProxyDaemonSet = KubeProxyFacts{Found: true, Mode: "ipvs", Minor: minor("1.34")}
	mode := findings(Evaluate(facts, testSupport(t), testNow), CheckKubeProxyMode)
	require.Len(t, mode, 1)
	require.Equal(t, minor("1.35"), mode[0].Step)
	require.Equal(t, SeverityInfo, mode[0].Severity)
	require.Contains(t, mode[0].Detail, "deprecated from 1.35, and its removal is planned for 1.40")

	facts = testFacts(t, "v1.36.0", PlatformKubernetes)
	facts.KubeProxyDaemonSet = KubeProxyFacts{Found: true, Mode: "ipvs", Minor: minor("1.36")}
	mode = findings(Evaluate(facts, testSupport(t), testNow), CheckKubeProxyMode)
	require.Len(t, mode, 1)
	require.True(t, mode[0].Step.IsZero(), "already deprecated on this cluster")

	facts.KubeProxyDaemonSet.Mode = "iptables"
	require.Empty(t, findings(Evaluate(facts, testSupport(t), testNow), CheckKubeProxyMode))
}

func TestNodeRulesCoverage(t *testing.T) {
	report := Evaluate(testFacts(t, "v1.33.4", PlatformKubernetes), testSupport(t), testNow)
	require.Equal(t, CoverageNotApplicable, coverageFor(t, report, CheckNodeOS).State, "no OS rules for plain Kubernetes")
	require.Equal(t, CoverageChecked, coverageFor(t, report, CheckNodeRuntime).State)
	report = Evaluate(testFacts(t, "v1.33.4-eks-1", PlatformEKS), testSupport(t), testNow)
	require.Equal(t, CoverageChecked, coverageFor(t, report, CheckNodeOS).State)
}

// coverageFor is the report's coverage of check.
func coverageFor(t *testing.T, report *Report, check CheckID) Coverage {
	t.Helper()
	for _, coverage := range report.Coverage {
		if coverage.Check == check {
			return coverage
		}
	}
	t.Fatalf("no coverage of %s", check)
	return Coverage{}
}
