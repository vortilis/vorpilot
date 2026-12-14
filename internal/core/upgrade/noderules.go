// noderules.go: changes in behaviour that what a node runs decides — its
// container runtime, its cgroup version, its OS image — from a kubelet minor
// on, or from a provider's end-of-support date. Each rule names its source and
// the day it was checked against it. The minor whose release notes they were
// last read against is held to APIDataMinor by a test (nodeRulesReviewed in
// noderules_test.go): moving to a newer k8s.io/api means reviewing these rules,
// kube-proxy's and the volume plugins first. Strings the check could not see
// on a live cluster (AKS has none here) are marked "unverified" beside them.
package upgrade

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// The minors the cgroup rules turn on.
var (
	// cgroupMetricMinor: kubelets report kubelet_cgroup_version from 1.31.
	cgroupMetricMinor = Minor{Major: 1, Minor: 31}
	// cgroupRefusingMinor: kubelets refuse cgroup v1 by default from 1.35.
	cgroupRefusingMinor = Minor{Major: 1, Minor: 35}
)

// nodeRule is one change in behaviour that a node's runtime, cgroups or OS
// decide. A step rule (step set) is about the nodes whose kubelet is older
// than step: a node already running it showed the change does not break it. A
// dated rule (ends set) is about every matching node, whatever the target.
type nodeRule struct {
	id    string
	check CheckID
	// platforms the rule is about; empty: every platform but except.
	platforms []Platform
	except    []Platform
	step      Minor
	ends      time.Time
	match     func(NodeFacts) bool
	// severity and timing of a step rule; a dated rule is Info before ends and
	// a Warning after, with no timing.
	severity Severity
	timing   Timing
	// title of a step rule; a dated rule's subject ("Amazon Linux 2 nodes").
	title  string
	detail string
	action string
	// pastDetail and pastAction replace detail and action of a rule due before
	// the control plane upgrade once the control plane is past its step.
	pastDetail string
	pastAction string
	// hidesLater: once the step rule finds its nodes, the rules of later steps
	// leave them out — the node cannot get there without the change this rule
	// asks for, which also changes what they would judge.
	hidesLater bool
	// describe is a node in the evidence (describeNode when nil).
	describe func(NodeFacts) string
	source   string
	checked  string // YYYY-MM-DD
}

// appliesTo: the rule is about platform.
func (r *nodeRule) appliesTo(platform Platform) bool {
	if len(r.platforms) > 0 {
		return slices.Contains(r.platforms, platform)
	}
	return !slices.Contains(r.except, platform)
}

// Sources of the rules.
const (
	srcCgroupKEP     = "https://github.com/kubernetes/enhancements/blob/master/keps/sig-node/5573-remove-cgroup-v1/README.md"
	srcGKECgroup     = "https://docs.cloud.google.com/kubernetes-engine/docs/how-to/migrate-cgroupv2"
	srcContainerd    = "https://kubernetes.io/blog/2025/12/17/kubernetes-v1-35-release/"
	srcGKEContainerd = "https://docs.cloud.google.com/kubernetes-engine/docs/deprecations/migrate-containerd-2"
	srcEKSAL2        = "https://docs.aws.amazon.com/eks/latest/userguide/eks-ami-deprecation-faqs.html"
	srcAKSVersions   = "https://learn.microsoft.com/en-us/azure/aks/supported-kubernetes-versions"
	srcAKSOSVersion  = "https://learn.microsoft.com/en-us/azure/aks/upgrade-os-version"
	srcAKSNodeImages = "https://learn.microsoft.com/en-us/azure/aks/node-images"
	srcGKENotes      = "https://docs.cloud.google.com/kubernetes-engine/docs/release-notes"
	rulesChecked     = "2026-12-13"
)

// containerd2Changes is what containerd 2 stops doing that workloads and node
// setups notice (containerd RELEASES.md, deprecation table).
const containerd2Changes = "containerd 2 no longer pulls Docker schema 1 images and drops the CRI v1alpha2 API and some old configuration settings."

// ubuntu2204Ends is what AKS's end of Ubuntu 22.04 support takes away.
const ubuntu2204Ends = "From 2027-06-30 AKS creates no node pools on Ubuntu 22.04 and releases no node images or security patches for it; on 2028-04-30 it removes its node images, and scaling these node pools fails."

// noFIPSUbuntu2404 is why FIPS-enabled pools cannot take the way the others
// take off Ubuntu 22.04 (node-images: FIPS not yet supported on 24.04).
const noFIPSUbuntu2404 = "Ubuntu 24.04 has no FIPS image yet, so these FIPS-enabled node pools cannot move to it"

// al2HidesLater says what the Amazon Linux 2 rules leave out (hidesLater).
const al2HidesLater = "Findings for later versions leave these nodes out: check again once they run the new OS."

func date(text string) time.Time {
	t, err := time.Parse(time.DateOnly, text)
	if err != nil {
		panic("bad rule date " + text)
	}
	return t
}

var nodeRules = []nodeRule{
	// cgroup v1.
	{
		id: "cgroup-v1", check: CheckNodeCgroup, except: []Platform{PlatformGKE}, step: cgroupRefusingMinor,
		match:    func(n NodeFacts) bool { return cgroupCandidate(n) && cgroupVersion(n) == 1 },
		severity: SeverityBlocker, timing: TimingBeforeNodes,
		title:    "Nodes on cgroup v1",
		detail:   "From 1.35 the kubelet refuses to start on cgroup v1 unless its configuration sets failCgroupV1 to false; a later release removes cgroup v1 support.",
		action:   "Move these nodes to an OS image on cgroup v2 before upgrading them to 1.35.",
		describe: describeCgroup, source: srcCgroupKEP, checked: rulesChecked,
	},
	{
		id: "cgroup-v1-gke", check: CheckNodeCgroup, platforms: []Platform{PlatformGKE}, step: cgroupRefusingMinor,
		match:    func(n NodeFacts) bool { return cgroupCandidate(n) && cgroupVersion(n) == 1 },
		severity: SeverityBlocker, timing: TimingBeforeNodes,
		title:    "Nodes on cgroup v1",
		detail:   "GKE does not upgrade node pools set to cgroup v1 to 1.35: from 1.35 the kubelet refuses to start on cgroup v1.",
		action:   "Switch these node pools to cgroup v2 (the cgroup mode of their Linux node configuration) before upgrading them to 1.35.",
		describe: describeCgroup, source: srcGKECgroup, checked: rulesChecked,
	},
	{
		id: "cgroup-unknown", check: CheckNodeCgroup, step: cgroupRefusingMinor,
		match:    func(n NodeFacts) bool { return cgroupCandidate(n) && cgroupVersion(n) == 0 },
		severity: SeverityWarning, timing: TimingBeforeNodes,
		title:    "Nodes whose cgroup version is not known",
		detail:   "From 1.35 the kubelet refuses to start on cgroup v1 by default. The cgroup version of these nodes could not be read: see the coverage of the cgroup check.",
		action:   "Check these nodes before upgrading them to 1.35: on cgroup v2, stat -fc %T /sys/fs/cgroup/ prints cgroup2fs.",
		describe: describeCgroup, source: srcCgroupKEP, checked: rulesChecked,
	},

	// containerd 1.x. k3s and RKE2 ship containerd in their own binary.
	{
		id: "containerd-1-self-managed", check: CheckNodeRuntime, except: []Platform{PlatformK3s, PlatformRKE2}, step: Minor{Major: 1, Minor: 36},
		match:    func(n NodeFacts) bool { return containerd1(n) && n.PoolKind == PoolSelfManaged },
		severity: SeverityBlocker, timing: TimingBeforeNodes,
		title:  "Nodes on containerd 1.x",
		detail: "Kubernetes 1.35 is the last release to support containerd 1.x.",
		action: "Upgrade containerd on these nodes to 2.x before upgrading them to 1.36. " + containerd2Changes,
		source: srcContainerd, checked: rulesChecked,
	},
	{
		id: "containerd-1-managed", check: CheckNodeRuntime, except: []Platform{PlatformK3s, PlatformRKE2, PlatformGKE}, step: Minor{Major: 1, Minor: 36},
		match: func(n NodeFacts) bool {
			return containerd1(n) && (n.PoolKind == PoolManaged || n.PoolKind == PoolKarpenter)
		},
		severity: SeverityWarning, timing: TimingBeforeNodes,
		title:  "Nodes on containerd 1.x",
		detail: "Kubernetes 1.35 is the last release to support containerd 1.x, so node images for 1.36 come with containerd 2. " + containerd2Changes,
		action: "Check that the images and the node setup (custom images, bootstrap settings) work with containerd 2 before upgrading these nodes to 1.36.",
		source: srcContainerd, checked: rulesChecked,
	},
	{
		id: "containerd-2-gke", check: CheckNodeRuntime, platforms: []Platform{PlatformGKE}, step: Minor{Major: 1, Minor: 33},
		match:    containerd1,
		severity: SeverityWarning, timing: TimingBeforeNodes,
		title:  "Nodes on containerd 1.x",
		detail: "GKE node images for 1.33 come with containerd 2, which no longer pulls Docker schema 1 images and drops the CRI v1alpha2 API. GKE pauses automatic upgrades to 1.33 while the cluster uses them.",
		action: "Fix what the cluster's deprecation insights in the Google Cloud console list before upgrading these nodes to 1.33.",
		source: srcGKEContainerd, checked: rulesChecked,
	},

	// EKS: Amazon Linux 2. Fargate and Auto Mode nodes are AWS's to move.
	{
		id: "eks-al2-no-ami", check: CheckNodeOS, platforms: []Platform{PlatformEKS}, step: Minor{Major: 1, Minor: 33},
		match: func(n NodeFacts) bool {
			return isAL2(n.OSImage) && (n.PoolKind == PoolManaged || n.PoolKind == PoolSelfManaged)
		},
		severity: SeverityBlocker, timing: TimingBeforeNodes, hidesLater: true,
		title:  "Nodes on Amazon Linux 2",
		detail: "EKS publishes no Amazon Linux 2 AMIs for 1.33 or later. " + al2HidesLater,
		action: "Move these node groups to Amazon Linux 2023 or Bottlerocket before upgrading them to 1.33.",
		source: srcEKSAL2, checked: rulesChecked,
	},
	{
		id: "eks-al2-no-ami-karpenter", check: CheckNodeOS, platforms: []Platform{PlatformEKS}, step: Minor{Major: 1, Minor: 33},
		match:    func(n NodeFacts) bool { return isAL2(n.OSImage) && n.PoolKind == PoolKarpenter },
		severity: SeverityBlocker, timing: TimingBeforeControlPlane, hidesLater: true,
		title:      "Karpenter nodes on Amazon Linux 2",
		detail:     "EKS publishes no Amazon Linux 2 AMIs for 1.33 or later: an EC2NodeClass that picks the latest AMI for the cluster's version finds none once the control plane is on 1.33, and Karpenter launches no new nodes. " + al2HidesLater,
		action:     "Move the EC2NodeClass to Amazon Linux 2023 or Bottlerocket before upgrading the control plane to 1.33.",
		pastDetail: "EKS publishes no Amazon Linux 2 AMIs for 1.33 or later: with the control plane on 1.33 or later, an EC2NodeClass that picks the latest AMI for the cluster's version finds none, and Karpenter launches no new nodes. " + al2HidesLater,
		pastAction: "Move the EC2NodeClass to Amazon Linux 2023 or Bottlerocket.",
		source:     srcEKSAL2, checked: rulesChecked,
	},
	{
		id: "eks-al2-support", check: CheckNodeOS, platforms: []Platform{PlatformEKS}, ends: date("2026-06-30"),
		match:  func(n NodeFacts) bool { return isAL2(n.OSImage) && !platformRun(n) },
		title:  "Amazon Linux 2 nodes",
		detail: "AWS stopped releasing EKS AMIs on Amazon Linux 2 on 2025-11-26: these nodes get no fixes.",
		action: "Move these node groups to Amazon Linux 2023 or Bottlerocket.",
		source: srcEKSAL2, checked: rulesChecked,
	},

	// AKS (no live cluster: the OS image strings, Windows builds, and the OS
	// SKU and FIPS label values follow the documentation, unverified).
	{
		id: "aks-windows-2019", check: CheckNodeOS, platforms: []Platform{PlatformAKS}, step: Minor{Major: 1, Minor: 33},
		match:    func(n NodeFacts) bool { return windowsBuild(n, windows2019Build) },
		severity: SeverityBlocker, timing: TimingBeforeNodes,
		title:  "Nodes on Windows Server 2019",
		detail: "AKS does not run Windows Server 2019 on 1.33 or later.",
		action: "Move these node pools to a newer Windows Server before upgrading them to 1.33.",
		source: srcAKSVersions, checked: rulesChecked,
	},
	{
		id: "aks-windows-2019-support", check: CheckNodeOS, platforms: []Platform{PlatformAKS}, ends: date("2026-03-01"),
		match:  func(n NodeFacts) bool { return windowsBuild(n, windows2019Build) },
		title:  "Windows Server 2019 nodes",
		detail: "AKS retired Windows Server 2019: its node images get no updates.",
		action: "Move these node pools to a newer Windows Server.",
		source: srcAKSVersions, checked: rulesChecked,
	},
	{
		id: "aks-windows-2022", check: CheckNodeOS, platforms: []Platform{PlatformAKS}, step: Minor{Major: 1, Minor: 37},
		match:    func(n NodeFacts) bool { return windowsBuild(n, windows2022Build) },
		severity: SeverityBlocker, timing: TimingBeforeNodes,
		title:  "Nodes on Windows Server 2022",
		detail: "AKS does not support Windows Server 2022 on 1.37 or later.",
		action: "Move these node pools to a newer Windows Server before upgrading them to 1.37.",
		source: srcAKSOSVersion, checked: rulesChecked,
	},
	{
		id: "aks-azure-linux-2-support", check: CheckNodeOS, platforms: []Platform{PlatformAKS}, ends: date("2025-11-30"),
		match:  func(n NodeFacts) bool { return strings.HasPrefix(n.OSImage, azureLinux2Image) },
		title:  "Azure Linux 2.0 nodes",
		detail: "AKS no longer supports Azure Linux 2.0 or provides security updates for it; its node image is frozen.",
		action: "Move these node pools to Azure Linux 3.0.",
		source: srcAKSNodeImages, checked: rulesChecked,
	},
	{
		id: "aks-ubuntu-2004-support", check: CheckNodeOS, platforms: []Platform{PlatformAKS}, ends: date("2027-03-17"),
		match:  func(n NodeFacts) bool { return strings.HasPrefix(n.OSImage, "Ubuntu 20.04") },
		title:  "Ubuntu 20.04 nodes",
		detail: "AKS retires its Ubuntu 20.04 node images.",
		action: "Move these node pools to a newer Ubuntu.",
		source: srcAKSOSVersion, checked: rulesChecked,
	},
	// FIPS-enabled pools have no way to Ubuntu 24.04 (no FIPS image for it):
	// their rules keep the facts and drop that advice.
	{
		id: "aks-ubuntu-2204-support", check: CheckNodeOS, platforms: []Platform{PlatformAKS}, ends: date("2027-06-30"),
		match:  func(n NodeFacts) bool { return strings.HasPrefix(n.OSImage, "Ubuntu 22.04") && !n.FIPS },
		title:  "Ubuntu 22.04 nodes",
		detail: ubuntu2204Ends,
		action: "Move these node pools to Ubuntu 24.04: the Ubuntu2404 OS SKU (Kubernetes 1.32 or later), or the Ubuntu OS SKU on Kubernetes 1.35 or later.",
		source: srcAKSNodeImages, checked: rulesChecked,
	},
	{
		id: "aks-ubuntu-2204-support-fips", check: CheckNodeOS, platforms: []Platform{PlatformAKS}, ends: date("2027-06-30"),
		match:  func(n NodeFacts) bool { return strings.HasPrefix(n.OSImage, "Ubuntu 22.04") && n.FIPS },
		title:  "FIPS-enabled Ubuntu 22.04 nodes",
		detail: ubuntu2204Ends,
		action: noFIPSUbuntu2404 + ": move them to a FIPS image that AKS supports (see AKS's FIPS documentation).",
		source: srcAKSNodeImages, checked: rulesChecked,
	},
	// The OS SKU a pool asked for decides whether it moves to a newer OS with
	// the Kubernetes version. Ubuntu2404 is supported up to 1.38: its rule
	// waits for API data that reaches 1.39.
	{
		id: "aks-ubuntu-2404", check: CheckNodeOS, platforms: []Platform{PlatformAKS}, step: Minor{Major: 1, Minor: 35},
		match:    func(n NodeFacts) bool { return aksUbuntu2204(n) && !n.FIPS && strings.EqualFold(n.OSSKU, "Ubuntu") },
		severity: SeverityInfo, timing: TimingBeforeNodes,
		title:  "Ubuntu 22.04 nodes move to Ubuntu 24.04",
		detail: "From 1.35 AKS runs node pools on the Ubuntu OS SKU on Ubuntu 24.04: upgrading these nodes to 1.35 moves them to it.",
		action: "Check that what is installed on the nodes (monitoring and security tools, kernel modules) works on Ubuntu 24.04.",
		source: srcAKSOSVersion, checked: rulesChecked,
	},
	{
		id: "aks-ubuntu-2404-sku-unknown", check: CheckNodeOS, platforms: []Platform{PlatformAKS}, step: Minor{Major: 1, Minor: 35},
		match:    func(n NodeFacts) bool { return aksUbuntu2204(n) && !n.FIPS && n.OSSKU == "" },
		severity: SeverityInfo, timing: TimingBeforeNodes,
		title:  "Ubuntu 22.04 nodes may move to Ubuntu 24.04",
		detail: "From 1.35 AKS runs node pools on the Ubuntu OS SKU on Ubuntu 24.04; pools on the Ubuntu2204 SKU stay on 22.04, which AKS supports up to 1.36. These nodes do not say which SKU their pool asked for.",
		action: "Check that what is installed on the nodes (monitoring and security tools, kernel modules) works on Ubuntu 24.04.",
		source: srcAKSOSVersion, checked: rulesChecked,
	},
	{
		id: "aks-ubuntu-2204-sku", check: CheckNodeOS, platforms: []Platform{PlatformAKS}, step: Minor{Major: 1, Minor: 37},
		match:    func(n NodeFacts) bool { return strings.EqualFold(n.OSSKU, "Ubuntu2204") && !n.FIPS },
		severity: SeverityBlocker, timing: TimingBeforeNodes,
		title:  "Node pools on the Ubuntu2204 OS SKU",
		detail: "AKS supports the Ubuntu2204 OS SKU up to 1.36.",
		action: "Move these node pools to the Ubuntu or Ubuntu2404 OS SKU before upgrading them to 1.37: a Linux node pool can change its OS SKU in place.",
		source: srcAKSOSVersion, checked: rulesChecked,
	},
	{
		id: "aks-ubuntu-2204-sku-fips", check: CheckNodeOS, platforms: []Platform{PlatformAKS}, step: Minor{Major: 1, Minor: 37},
		match:    func(n NodeFacts) bool { return strings.EqualFold(n.OSSKU, "Ubuntu2204") && n.FIPS },
		severity: SeverityBlocker, timing: TimingBeforeNodes,
		title:  "FIPS-enabled node pools on the Ubuntu2204 OS SKU",
		detail: "AKS supports the Ubuntu2204 OS SKU up to 1.36.",
		action: noFIPSUbuntu2404 + ": find a FIPS image that AKS supports on 1.37 (see AKS's FIPS documentation) before upgrading them to 1.37.",
		source: srcAKSOSVersion, checked: rulesChecked,
	},
	{
		id: "aks-azure-linux-3-sku", check: CheckNodeOS, platforms: []Platform{PlatformAKS}, step: Minor{Major: 1, Minor: 37},
		match:    func(n NodeFacts) bool { return strings.EqualFold(n.OSSKU, "AzureLinux3") },
		severity: SeverityBlocker, timing: TimingBeforeNodes,
		title:  "Node pools on the AzureLinux3 OS SKU",
		detail: "AKS supports the AzureLinux3 OS SKU up to 1.36.",
		action: "Move these node pools to the AzureLinux OS SKU, which is not tied to one Azure Linux version, or to another OS SKU that AKS supports on 1.37, before upgrading them to 1.37: a Linux node pool can change its OS SKU in place.",
		source: srcAKSOSVersion, checked: rulesChecked,
	},

	// GKE: Windows Server.
	{
		id: "gke-windows-1-35", check: CheckNodeOS, platforms: []Platform{PlatformGKE}, step: Minor{Major: 1, Minor: 35},
		match:    func(n NodeFacts) bool { return n.OS == osWindows },
		severity: SeverityInfo, timing: TimingBeforeNodes,
		title:  "Windows Server nodes",
		detail: "GKE pauses automatic upgrades of Windows Server nodes to 1.35.",
		action: "Upgrade these node pools to 1.35 by hand.",
		source: srcGKENotes, checked: rulesChecked,
	},
}

// Node OS facts the rules match.
const (
	osLinux   = "linux"
	osWindows = "windows"
	// Windows Server builds, the start of a Windows node's kernelVersion.
	windows2019Build = "10.0.17763"
	windows2022Build = "10.0.20348"
	// azureLinux2Image and azureLinux3Image start the osImage of Azure Linux
	// 2.0 (CBL-Mariner) and 3.0 nodes (unverified).
	azureLinux2Image = "CBL-Mariner"
	azureLinux3Image = "Microsoft Azure Linux 3"
)

// platformRun: the platform runs the node (EKS Fargate, EKS Auto Mode): its OS
// and runtime are the provider's to move.
func platformRun(n NodeFacts) bool { return n.PoolKind == PoolFargate || n.PoolKind == PoolAutoMode }

// cgroupCandidate: a node the cgroup rules are about — Linux, not run by the
// platform, on a kubelet that does not refuse cgroup v1 yet.
func cgroupCandidate(n NodeFacts) bool {
	return n.OS == osLinux && !platformRun(n) && !n.KubeletMinor.IsZero() && n.KubeletMinor.Less(cgroupRefusingMinor)
}

// cgroupVersion is a node's cgroup version: what its group's kubelet
// reported, else what its OS image is known to run; 0 when unknown.
func cgroupVersion(n NodeFacts) int {
	if n.Cgroup != 0 {
		return n.Cgroup
	}
	return cgroupOfImage(n.OSImage)
}

// cgroupOfImage is the cgroup version an OS image is known to run: Amazon
// Linux 2 runs v1, Amazon Linux 2023 and Bottlerocket v2 (the EKS AMI pages);
// 0 for others, which depend on how the node was set up.
func cgroupOfImage(osImage string) int {
	switch {
	case isAL2(osImage):
		return 1
	case strings.HasPrefix(osImage, "Amazon Linux 2023"), strings.HasPrefix(osImage, "Bottlerocket"):
		return 2
	}
	return 0
}

// isAL2: Amazon Linux 2, not 2023 ("Amazon Linux 2", "Amazon Linux 2023.6.20250115").
func isAL2(osImage string) bool {
	rest, ok := strings.CutPrefix(osImage, "Amazon Linux 2")
	return ok && (rest == "" || rest[0] < '0' || rest[0] > '9')
}

// aksUbuntu2204: a node of an AKS node pool on Ubuntu 22.04.
func aksUbuntu2204(n NodeFacts) bool {
	return strings.HasPrefix(n.OSImage, "Ubuntu 22.04") && n.PoolKind == PoolManaged
}

// aksSKUQuestion: an AKS node whose OS SKU an SKU rule would need — on
// Ubuntu 22.04 or Azure Linux 3.0, on a kubelet older than the 1.37 step.
// Nodes on other images (virtual nodes among them) have no SKU question.
func aksSKUQuestion(n NodeFacts) bool {
	onImage := aksUbuntu2204(n) || (strings.HasPrefix(n.OSImage, azureLinux3Image) && n.PoolKind == PoolManaged)
	return onImage && !n.KubeletMinor.IsZero() && n.KubeletMinor.Less(Minor{Major: 1, Minor: 37})
}

// windowsBuild: a Windows node on the Windows Server build.
func windowsBuild(n NodeFacts, build string) bool {
	return n.OS == osWindows && (n.KernelVersion == build || strings.HasPrefix(n.KernelVersion, build+"."))
}

// containerd1: the node runs containerd 1.x ("containerd://1.7.27").
func containerd1(n NodeFacts) bool {
	name, major := runtimeOf(n.Runtime)
	return name == "containerd" && major == 1
}

// runtimeOf reads containerRuntimeVersion ("containerd://1.7.27-k3s1",
// "cri-o://1.30.1") into the runtime's name and major version (0 when it
// does not parse).
func runtimeOf(version string) (string, int) {
	name, rest, ok := strings.Cut(version, "://")
	if !ok {
		return "", 0
	}
	rest = strings.TrimPrefix(rest, "v")
	major := 0
	for i := 0; i < len(rest) && rest[i] >= '0' && rest[i] <= '9'; i++ {
		major = major*10 + int(rest[i]-'0')
	}
	return name, major
}

// describeNode is a node in the evidence: its OS image (with the build on
// Windows) and runtime.
func describeNode(n NodeFacts) string {
	parts := []string{firstNonEmpty(n.OSImage, "unknown OS image")}
	if n.OS == osWindows && n.KernelVersion != "" {
		parts = append(parts, "kernel "+n.KernelVersion)
	}
	if n.Runtime != "" {
		parts = append(parts, n.Runtime)
	}
	return strings.Join(parts, ", ")
}

// describeCgroup adds the cgroup version and where it was read.
func describeCgroup(n NodeFacts) string {
	text := describeNode(n)
	switch {
	case n.Cgroup != 0:
		return fmt.Sprintf("%s, cgroup v%d (reported by the kubelet of %s)", text, n.Cgroup, n.CgroupFrom)
	case cgroupOfImage(n.OSImage) != 0:
		return fmt.Sprintf("%s, cgroup v%d (by its OS image)", text, cgroupOfImage(n.OSImage))
	}
	return fmt.Sprintf("%s, kubelet %s, cgroup version not reported", text, n.Kubelet)
}

// rulesDate is the oldest date the node, kube-proxy and volume rules and the
// third-party components' compatibility were checked on.
func rulesDate() time.Time {
	oldest := date(kubeProxyIPVSChecked)
	for _, checked := range append(append(ruleDates(), volumePluginsChecked), componentDataDates()...) {
		if t := date(checked); t.Before(oldest) {
			oldest = t
		}
	}
	return oldest
}

func ruleDates() []string {
	dates := make([]string, 0, len(nodeRules))
	for i := range nodeRules {
		dates = append(dates, nodeRules[i].checked)
	}
	return dates
}
