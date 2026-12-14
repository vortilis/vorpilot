// platform.go: which platform runs the cluster (EKS, GKE, AKS, k3s, RKE2,
// OpenShift or plain Kubernetes) and the upgrade rules that differ between them
// — how far nodes may lag the control plane, what a node upgrade does with a
// pod a PodDisruptionBudget will not let go, whether nodes are replaced.
//
// The rules follow the platforms' own documentation (checked 2026-12):
//   - Kubernetes version skew policy: kubelet and kube-proxy at most three minors
//     older than kube-apiserver from 1.28, two before; never newer.
//   - EKS (docs.aws.amazon.com/eks/latest/userguide/update-cluster.html): one minor
//     at a time; AWS asks for managed, Fargate, self-managed and hybrid nodes on
//     the control plane's minor before an update, and allows up to three minors
//     of kubelet lag. Managed node group updates fail when a pod cannot be evicted
//     within 15 minutes, unless forced (managed-node-update-behavior.html).
//     Auto Mode replaces its nodes after the update, respecting PDBs.
//   - GKE (docs.cloud.google.com/kubernetes-engine/versioning): nodes at most two
//     minors behind; node upgrades respect PDBs for up to one hour per node, then
//     evict (node-pool-upgrade-strategies).
//   - AKS (learn.microsoft.com/azure/aks/supported-kubernetes-versions): node pools
//     at most three minors behind from 1.28; by default an upgrade fails when a
//     node cannot be drained (upgrade-conceptual).
package upgrade

import "strings"

// Platform is what runs the cluster.
type Platform string

const (
	PlatformKubernetes Platform = "kubernetes"
	PlatformEKS        Platform = "eks"
	PlatformGKE        Platform = "gke"
	PlatformAKS        Platform = "aks"
	PlatformK3s        Platform = "k3s"
	PlatformRKE2       Platform = "rke2"
	PlatformOpenShift  Platform = "openshift"
)

// Title is the platform's name as the report shows it.
func (p Platform) Title() string {
	switch p {
	case PlatformEKS:
		return "EKS"
	case PlatformGKE:
		return "GKE"
	case PlatformAKS:
		return "AKS"
	case PlatformK3s:
		return "k3s"
	case PlatformRKE2:
		return "RKE2"
	case PlatformOpenShift:
		return "OpenShift"
	}
	return "Kubernetes"
}

// PoolKind is how a node is managed, which decides what upgrades it.
type PoolKind string

const (
	PoolManaged     PoolKind = "managed"      // EKS managed node group, GKE node pool, AKS node pool
	PoolFargate     PoolKind = "fargate"      // EKS Fargate: one node per pod
	PoolAutoMode    PoolKind = "auto"         // EKS Auto Mode: replaced by EKS after the update
	PoolKarpenter   PoolKind = "karpenter"    // a Karpenter NodePool
	PoolSelfManaged PoolKind = "self-managed" // anything else
)

// Node labels that name a node's pool.
const (
	labelEKSComputeType = "eks.amazonaws.com/compute-type"
	labelEKSNodegroup   = "eks.amazonaws.com/nodegroup"
	labelGKENodePool    = "cloud.google.com/gke-nodepool"
	labelAKSPool        = "kubernetes.azure.com/agentpool"
	labelAKSPoolLegacy  = "agentpool"
	labelKarpenterPool  = "karpenter.sh/nodepool"
	labelZone           = "topology.kubernetes.io/zone"
	// labelAKSOSSKU is the OS SKU an AKS node pool asked for, as asked
	// ("Ubuntu", "Ubuntu2204"): an unversioned SKU moves to a newer OS with
	// the Kubernetes version, a versioned one stays. The plain os-sku label is
	// not read: whether it holds the SKU asked for or the one in effect is not
	// documented.
	labelAKSOSSKU = "kubernetes.azure.com/os-sku-requested"
	// labelAKSFIPS is "true" on the nodes of a FIPS-enabled AKS node pool.
	labelAKSFIPS = "kubernetes.azure.com/fips_enabled"
)

// NodeFacts is what the check keeps of a node. The nodeInfo fields beyond the
// kubelet are kept for rules on the nodes' OS and runtime.
type NodeFacts struct {
	Name          string
	Kubelet       string // status.nodeInfo.kubeletVersion
	KubeletMinor  Minor  // zero when the version does not parse
	ProviderID    string
	Pool          string // the pool's name; "" for a node in no named pool
	PoolKind      PoolKind
	Zone          string
	OSImage       string
	KernelVersion string
	Runtime       string // status.nodeInfo.containerRuntimeVersion
	OS            string
	Arch          string
	Ready         bool
	// OSSKU is the OS SKU an AKS node pool asked for (labelAKSOSSKU); "" off
	// AKS or without the label. FIPS: the AKS node pool is FIPS-enabled.
	OSSKU string
	FIPS  bool
	// Cgroup is the cgroup version (1 or 2) the kubelet of a node of the same
	// group reports (CgroupFrom names it); 0 when no kubelet told.
	Cgroup     int
	CgroupFrom string
}

// PoolOf names a node's pool and its kind from its labels.
func PoolOf(labels map[string]string) (string, PoolKind) {
	switch labels[labelEKSComputeType] {
	case "fargate":
		return "Fargate", PoolFargate
	case "auto":
		return firstNonEmpty(labels[labelKarpenterPool], "Auto Mode"), PoolAutoMode
	}
	if name := labels[labelEKSNodegroup]; name != "" {
		return name, PoolManaged
	}
	if name := labels[labelGKENodePool]; name != "" {
		return name, PoolManaged
	}
	if name := firstNonEmpty(labels[labelAKSPool], labels[labelAKSPoolLegacy]); name != "" {
		return name, PoolManaged
	}
	if name := labels[labelKarpenterPool]; name != "" {
		return name, PoolKarpenter
	}
	return "", PoolSelfManaged
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// openShiftGroup is served only by OpenShift.
const openShiftGroup = "config.openshift.io"

// DetectPlatform names the platform from the GitVersion suffix, the nodes'
// provider IDs and the served API groups.
func DetectPlatform(version ServerVersion, nodes []NodeFacts, servedGroups map[string]bool) Platform {
	suffix := strings.ToLower(version.Suffix)
	switch {
	case servedGroups[openShiftGroup]:
		return PlatformOpenShift
	case strings.Contains(suffix, "-eks-"):
		return PlatformEKS
	case strings.Contains(suffix, "-gke."):
		return PlatformGKE
	case strings.Contains(suffix, "+k3s"):
		return PlatformK3s
	case strings.Contains(suffix, "+rke2"):
		return PlatformRKE2
	}
	// AKS reports a plain version: its nodes tell. (EKS and GKE always carry
	// their suffix; a node on AWS or GCE alone may be kops or kubeadm.)
	for _, node := range nodes {
		if strings.HasPrefix(node.ProviderID, "azure://") && node.PoolKind == PoolManaged {
			return PlatformAKS
		}
	}
	return PlatformKubernetes
}

// Rules are the upgrade rules of a platform.
type Rules struct {
	// gkeNodeWindow: nodes at most two minors behind (GKE) instead of the
	// upstream three (NodeWindow).
	gkeNodeWindow bool
	// NodesMatchBeforeUpdate: the platform asks nodes on the control plane's
	// minor before the next update (EKS).
	NodesMatchBeforeUpdate bool
	// DrainForcesAfterTimeout: a node upgrade evicts a pod a PDB protects after a
	// timeout instead of failing (GKE: one hour per node).
	DrainForcesAfterTimeout bool
	// ReplacesNodes: a node upgrade replaces the node (managed platforms), so data
	// on a node-local volume does not survive it.
	ReplacesNodes bool
	// Product is the support-data product of the platform.
	Product string
}

// RulesFor returns the rules of platform.
func RulesFor(platform Platform) Rules {
	switch platform {
	case PlatformEKS:
		return Rules{NodesMatchBeforeUpdate: true, ReplacesNodes: true, Product: productEKS}
	case PlatformGKE:
		return Rules{gkeNodeWindow: true, DrainForcesAfterTimeout: true, ReplacesNodes: true, Product: productGKE}
	case PlatformAKS:
		return Rules{ReplacesNodes: true, Product: productAKS}
	}
	return Rules{Product: productKubernetes}
}

// NodeWindow is how many minors a kubelet (or kube-proxy) may lag a control
// plane at target.
func (r Rules) NodeWindow(target Minor) int {
	if r.gkeNodeWindow {
		return 2
	}
	if target.Less(Minor{Major: 1, Minor: 28}) {
		return 2
	}
	return 3
}
