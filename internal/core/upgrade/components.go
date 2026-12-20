// components.go: the components the check recognises in a cluster — the EKS
// add-ons, and third-party components whose projects declare the Kubernetes
// versions they support (componentdata.go) — and how. A component is known by
// the image its main container runs: the image's path after the registry host,
// whole or ending a longer path (a mirror's prefix), so the registry's account
// and region do not matter. Its version is that container's tag; an image
// named by digest alone has none. A workload of a Helm release whose image no
// rule knows (a mirror that renames paths) is known by the release's chart
// instead, its version the chart's appVersion; so is the version of a
// recognised image without one. How it was installed is read from its
// workload: the field manager "eks" is EKS managing an add-on, a Helm release
// annotation a Helm install (the label app.kubernetes.io/managed-by says Helm
// on EKS's own add-ons too, so it tells nothing), anything else an install by
// hand. A third-party workload the provider manages, or that runs the
// provider's own build (GKE's and AKS's copies of Cilium, Calico, Istio…), is
// the provider's to update, not the user's, and is left out.
//
// Only add-ons whose image tag is the add-on's version are here
// (eks-pod-identity-agent and amazon-cloudwatch-observability are not). The
// images of the first five were seen on live clusters; the others' follow the
// documentation (unverified) and are judged only when their tag is a version
// the data lists. Of the third-party images, cluster-autoscaler's,
// metrics-server's and the load balancer controller's were seen on live
// clusters; the others follow their projects' charts.
package upgrade

import (
	"slices"
	"strings"
)

// componentRule recognises one component.
type componentRule struct {
	id    string
	title string
	// images are the version container's image paths after the registry host.
	images []string
	// charts are the Helm charts that install it, for a workload whose image
	// is none of images.
	charts []string
	// platforms the component is recognised on; empty: every platform but except.
	platforms []Platform
	except    []Platform

	// addon is the EKS add-on's name in the add-on data (addondata.go); ""
	// for a third-party component.
	addon string
	// listedOnly: judge the version only when the data lists it (the image's
	// tag scheme is unverified); otherwise a version older than the oldest
	// listed is too old, listed or not.
	listedOnly bool

	// compat is a third-party component's declared compatibility; nil when it
	// is judged by a rule instead (cluster-autoscaler follows the control
	// plane's minor).
	compat *compatTable
	// retired: the project has stopped (componentdata.go).
	retired *retirement
}

// thirdParty: judged by its project's compatibility, not the EKS add-on data.
func (r *componentRule) thirdParty() bool { return r.addon == "" }

// appliesTo: the component is recognised on platform.
func (r *componentRule) appliesTo(platform Platform) bool {
	if len(r.platforms) > 0 {
		return slices.Contains(r.platforms, platform)
	}
	return !slices.Contains(r.except, platform)
}

var eksOnly = []Platform{PlatformEKS}

var componentRules = []componentRule{
	{id: "vpc-cni", addon: "vpc-cni", title: "Amazon VPC CNI", images: []string{"amazon-k8s-cni"}, platforms: eksOnly},
	{id: "coredns", addon: "coredns", title: "CoreDNS", images: []string{"eks/coredns"}, platforms: eksOnly},
	{id: kubeProxyAddon, addon: kubeProxyAddon, title: "kube-proxy", images: []string{"eks/kube-proxy"}, platforms: eksOnly},
	{id: "aws-ebs-csi-driver", addon: "aws-ebs-csi-driver", title: "Amazon EBS CSI driver", images: []string{"eks/aws-ebs-csi-driver"}, platforms: eksOnly},
	{id: "aws-guardduty-agent", addon: "aws-guardduty-agent", title: "Amazon GuardDuty agent", images: []string{"aws-guardduty-agent"}, platforms: eksOnly},
	{id: "aws-efs-csi-driver", addon: "aws-efs-csi-driver", title: "Amazon EFS CSI driver", images: []string{"eks/aws-efs-csi-driver"}, platforms: eksOnly, listedOnly: true},
	{id: "snapshot-controller", addon: "snapshot-controller", title: "CSI snapshot controller", images: []string{"eks/snapshot-controller"}, platforms: eksOnly, listedOnly: true},
	{id: "aws-mountpoint-s3-csi-driver", addon: "aws-mountpoint-s3-csi-driver", title: "Mountpoint for Amazon S3 CSI driver", images: []string{"aws-mountpoint-s3-csi-driver"}, platforms: eksOnly, listedOnly: true},
	{id: "eks-node-monitoring-agent", addon: "eks-node-monitoring-agent", title: "EKS node monitoring agent", images: []string{"eks/eks-node-monitoring-agent"}, platforms: eksOnly, listedOnly: true},
	// EKS's build: the upstream metrics-server is the third-party one below.
	{id: "eks-metrics-server", addon: "metrics-server", title: "Metrics Server (EKS add-on)", images: []string{"eks/metrics-server"}, platforms: eksOnly, listedOnly: true},

	// Third-party components. Bitnami's images carry the version too, with a
	// suffix ("0.14.0-debian-12-r1").
	{id: "karpenter", title: "Karpenter", images: []string{"karpenter/controller"}, charts: []string{"karpenter"},
		// AKS's Karpenter is another provider with its own versions.
		except: []Platform{PlatformAKS}, compat: &karpenterCompat},
	{id: clusterAutoscaler, title: "Cluster Autoscaler", images: []string{"autoscaling/cluster-autoscaler", "bitnami/cluster-autoscaler"},
		charts: []string{"cluster-autoscaler"}},
	{id: "keda", title: "KEDA", images: []string{"kedacore/keda", "kedacore/keda-metrics-apiserver", "kedacore/keda-admission-webhooks"},
		charts: []string{"keda"}, compat: &kedaCompat},
	{id: "metrics-server", title: "Metrics Server", images: []string{"metrics-server/metrics-server", "metrics-server-amd64", "bitnami/metrics-server"},
		charts: []string{"metrics-server"}, compat: &metricsServerCompat},
	{id: "aws-load-balancer-controller", title: "AWS Load Balancer Controller",
		images: []string{"eks/aws-load-balancer-controller", "amazon/aws-load-balancer-controller"},
		charts: []string{"aws-load-balancer-controller"}, compat: &awsLBCCompat},
	{id: "ingress-nginx", title: "Ingress NGINX Controller",
		images: []string{"ingress-nginx/controller", "ingress-nginx/controller-chroot", "kubernetes-ingress-controller/nginx-ingress-controller"},
		charts: []string{"ingress-nginx"}, compat: &ingressNginxCompat, retired: &ingressNginxRetired},
	{id: "external-dns", title: "ExternalDNS", images: []string{"external-dns/external-dns", "teapot/external-dns", "bitnami/external-dns"},
		charts: []string{"external-dns"}, compat: &externalDNSCompat},
	{id: "cilium", title: "Cilium", images: []string{"cilium/cilium"}, charts: []string{"cilium"}, compat: &ciliumCompat},
	// The Tigera operator has versions of its own: Calico's are its nodes'.
	{id: "calico", title: "Calico", images: []string{"calico/node", "calico/kube-controllers", "calico/typha"}, compat: &calicoCompat},
	{id: "istio", title: "Istio", images: []string{"istio/pilot", "istio-release/pilot"}, charts: []string{"istiod"}, compat: &istioCompat},
	{id: "cert-manager", title: "cert-manager",
		images: []string{"jetstack/cert-manager-controller", "jetstack/cert-manager-webhook", "jetstack/cert-manager-cainjector"},
		charts: []string{"cert-manager"}, compat: &certManagerCompat},
	{id: "kyverno", title: "Kyverno",
		images: []string{"kyverno/kyverno", "kyverno/background-controller", "kyverno/cleanup-controller", "kyverno/reports-controller"},
		charts: []string{"kyverno"}, compat: &kyvernoCompat},
	{id: "gatekeeper", title: "Gatekeeper", images: []string{"openpolicyagent/gatekeeper"}, charts: []string{"gatekeeper"}, compat: &gatekeeperCompat},
	{id: "argo-cd", title: "Argo CD", images: []string{"argoproj/argocd"}, charts: []string{"argo-cd"}, compat: &argoCDCompat},
	{id: "prometheus-operator", title: "Prometheus Operator",
		images: []string{"prometheus-operator/prometheus-operator", "coreos/prometheus-operator", "bitnami/prometheus-operator"},
		charts: []string{"kube-prometheus-stack"}, compat: &prometheusOperatorCompat},
}

// componentRuleOf is the rule of a component id (nil when none).
func componentRuleOf(id string) *componentRule {
	for i := range componentRules {
		if componentRules[i].id == id {
			return &componentRules[i]
		}
	}
	return nil
}

// recognise is the rule an image belongs to on platform (nil when none).
func recognise(image string, platform Platform) *componentRule {
	path := imagePath(image)
	for i := range componentRules {
		rule := &componentRules[i]
		if !rule.appliesTo(platform) {
			continue
		}
		for _, want := range rule.images {
			if path == want || strings.HasSuffix(path, "/"+want) {
				return rule
			}
		}
	}
	return nil
}

// recogniseChart is the third-party rule a Helm chart installs on platform
// (nil when none).
func recogniseChart(chart string, platform Platform) *componentRule {
	for i := range componentRules {
		rule := &componentRules[i]
		if rule.appliesTo(platform) && slices.Contains(rule.charts, chart) {
			return rule
		}
	}
	return nil
}

// imagePath is an image reference without its registry host, tag and digest
// ("602401143452.dkr.ecr.eu-west-1.amazonaws.com/eks/coredns:v1.11.1" →
// "eks/coredns"). The first part is a host when it has a dot or a colon, or is
// localhost, as the reference grammar has it.
func imagePath(image string) string {
	if at := strings.Index(image, "@"); at >= 0 {
		image = image[:at]
	}
	if slash := strings.LastIndex(image, "/"); strings.LastIndex(image, ":") > slash {
		image = image[:strings.LastIndex(image, ":")]
	}
	if first, rest, ok := strings.Cut(image, "/"); ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return rest
	}
	return image
}

// installOf is how a workload was installed: by EKS as an add-on, by Helm
// (and which release), or by hand.
func installOf(managers []string, annotations map[string]string) (InstallKind, string) {
	if slices.Contains(managers, managerEKS) {
		return InstallAddon, ""
	}
	if release := helmReleaseOf(annotations); release != "" {
		return InstallHelm, release
	}
	return InstallSelf, ""
}

// helmReleaseOf is the Helm release that owns a workload, namespace/name ("" none).
func helmReleaseOf(annotations map[string]string) string {
	name := annotations["meta.helm.sh/release-name"]
	if name == "" {
		return ""
	}
	if namespace := annotations["meta.helm.sh/release-namespace"]; namespace != "" {
		return namespace + "/" + name
	}
	return name
}

// Labels a provider puts on the workloads it manages and reconciles: GKE's and
// AKS's add-on manager; AKS's own mark (unverified: no AKS cluster seen).
const (
	labelAddonManager = "addonmanager.kubernetes.io/mode"
	labelAKSManagedBy = "kubernetes.azure.com/managedby"
)

// providerManaged: the provider installed the workload and keeps it updated.
func providerManaged(labels map[string]string) bool {
	return labels[labelAddonManager] != "" || labels[labelAKSManagedBy] == "aks"
}

// providerBuild: the image is the provider's own build of a project — GKE's
// registry, AKS's copies of open-source images — which the provider's add-on
// runs even in workloads its operators create without its labels (AKS's
// Calico nodes). Unverified for AKS: no AKS cluster seen.
func providerBuild(image string) bool {
	host, rest, ok := strings.Cut(image, "/")
	return ok && (host == "gke.gcr.io" || host == "mcr.microsoft.com" && strings.HasPrefix(rest, "oss/"))
}
