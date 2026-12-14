// components_test.go: recognition by image path whatever the registry
// (regions, mirrors), never by a prefix, and only on the rule's platforms;
// the main container's tag is the version, the oldest across a component's
// workloads; how it was installed comes from the field manager or the Helm
// release annotation, not the managed-by label; a provider's own copy is left
// out; a release's chart tells a component no image does, and its appVersion
// a version no tag does.
package upgrade

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestImagePath(t *testing.T) {
	for image, want := range map[string]string{
		"602401143452.dkr.ecr.us-east-1.amazonaws.com/eks/coredns:v1.12.1-eksbuild.2": "eks/coredns",
		"590381155156.dkr.ecr.eu-south-1.amazonaws.com/amazon-k8s-cni:v1.20.2":        "amazon-k8s-cni",
		"localhost:5000/eks/coredns@sha256:abc":                                       "eks/coredns",
		"registry.local:5000/mirror/eks/kube-proxy:v1.31.2-eksbuild.3":                "mirror/eks/kube-proxy",
		"nginx:1.27":       "nginx",
		"library/nginx":    "library/nginx",
		"eks/coredns:v1.0": "eks/coredns",
	} {
		require.Equal(t, want, imagePath(image), image)
	}
}

func TestRecognise(t *testing.T) {
	for image, want := range map[string]string{
		"602401143452.dkr.ecr.ca-central-1.amazonaws.com/eks/coredns:v1.9.3-eksbuild.2":       "coredns",
		"590381155156.dkr.ecr.eu-south-1.amazonaws.com/eks/aws-ebs-csi-driver:v1.62.0":        "aws-ebs-csi-driver",
		"590381155156.dkr.ecr.eu-south-1.amazonaws.com/aws-guardduty-agent:v1.17.4":           "aws-guardduty-agent",
		"602401143452.dkr.ecr.us-east-1.amazonaws.com/amazon-k8s-cni:v1.20.4-eksbuild.2":      "vpc-cni",
		"registry.local/proxy/eks/kube-proxy:v1.31.2-eksbuild.3":                              "kube-proxy",
		"602401143452.dkr.ecr.us-east-1.amazonaws.com/eks/metrics-server:v0.7.2-eksbuild.1":   "eks-metrics-server",
		"602401143452.dkr.ecr.us-east-1.amazonaws.com/amazon-k8s-cni-init:v1.10.1-eksbuild.1": "",
		"602401143452.dkr.ecr.us-east-1.amazonaws.com/eks/csi-snapshotter:v8.6.0-eksbuild.4":  "",
		"602401143452.dkr.ecr.us-east-1.amazonaws.com/amazon/aws-network-policy-agent:v1.2.7": "",
		"602401143452.dkr.ecr.us-east-1.amazonaws.com/eks/not-coredns:v1.0.0":                 "",

		// Third-party images as their projects publish them, and as mirrors
		// and older registries name them.
		"public.ecr.aws/karpenter/controller:1.15.0@sha256:abc":                                               "karpenter",
		"registry.k8s.io/autoscaling/cluster-autoscaler:v1.26.2":                                              "cluster-autoscaler",
		"mirror.example.com/registry-k8s-io-proxy/autoscaling/cluster-autoscaler:v1.36.1":                     "cluster-autoscaler",
		"ghcr.io/kedacore/keda-metrics-apiserver:2.21.1":                                                      "keda",
		"mirror.example.com/registry-k8s-io-proxy/metrics-server/metrics-server:v0.8.0":                       "metrics-server",
		"k8s.gcr.io/metrics-server-amd64:v0.3.6":                                                              "metrics-server",
		"public.ecr.aws/eks/aws-load-balancer-controller:v3.4.2":                                              "aws-load-balancer-controller",
		"602401143452.dkr.ecr.us-west-2.amazonaws.com/amazon/aws-load-balancer-controller:v2.4.3":             "aws-load-balancer-controller",
		"registry.k8s.io/ingress-nginx/controller:v1.10.0@sha256:abc":                                         "ingress-nginx",
		"registry.k8s.io/external-dns/external-dns:v0.14.0":                                                   "external-dns",
		"docker.io/bitnami/external-dns:0.14.2-debian-12-r4":                                                  "external-dns",
		"quay.io/cilium/cilium:v1.15.1@sha256:abc":                                                            "cilium",
		"docker.io/calico/node:v3.27.0":                                                                       "calico",
		"gcr.io/istio-release/pilot:1.21.0-distroless":                                                        "istio",
		"quay.io/jetstack/cert-manager-cainjector:v1.14.4":                                                    "cert-manager",
		"ghcr.io/kyverno/background-controller:v1.12.0":                                                       "kyverno",
		"openpolicyagent/gatekeeper:v3.16.0":                                                                  "gatekeeper",
		"quay.io/argoproj/argocd:v2.11.0":                                                                     "argo-cd",
		"quay.io/prometheus-operator/prometheus-operator:v0.73.0":                                             "prometheus-operator",
		"quay.io/tigera/operator:v1.32.3":                                                                     "",
		"quay.io/prometheus-operator/prometheus-config-reloader:v0.73.0":                                      "",
		"registry.k8s.io/autoscaling/vpa-recommender:1.8.0":                                                   "",
		"nginx/nginx-ingress:3.5.0":                                                                           "",
		"quay.io/cilium/operator-generic:v1.15.1":                                                             "",
		"registry.k8s.io/ingress-nginx/kube-webhook-certgen:v1.4.0":                                           "",
		"docker.io/istio/proxyv2:1.21.0":                                                                      "",
		"rancher/mirrored-metrics-server:v0.7.2":                                                              "",
		"mcr.microsoft.com/oss/kubernetes/autoscaler/cluster-autoscaler:v1.30.0":                              "",
		"gke.gcr.io/prometheus-engine/operator:v0.15.3-gke.0":                                                 "",
		"mirror.example.com/registry-k8s-io-proxy/autoscaling/not-the-cluster-autoscaler:v1.36.1":             "",
		"gke.gcr.io/cilium/cilium:v1.15.1-gke.3":                                                              "cilium",
		"mcr.microsoft.com/oss/calico/node:v3.28.1":                                                           "calico",
		"602401143452.dkr.ecr.us-east-1.amazonaws.com/eks/aws-load-balancer-controller-something-else:v1.0.0": "",
	} {
		rule := recognise(image, PlatformEKS)
		if want == "" {
			require.Nil(t, rule, image)
			continue
		}
		require.NotNil(t, rule, image)
		require.Equal(t, want, rule.id, image)
	}

	require.Nil(t, recognise(ecr+"eks/coredns:v1.9.3-eksbuild.2", PlatformGKE), "EKS add-ons only on EKS")
	require.Equal(t, "cert-manager", recognise("quay.io/jetstack/cert-manager-controller:v1.14.4", PlatformGKE).id, "third-party everywhere")
	require.Nil(t, recognise("mcr.microsoft.com/aks/karpenter/controller:1.4.0", PlatformAKS), "AKS's Karpenter is another provider")
}

func TestRecogniseChart(t *testing.T) {
	require.Equal(t, "cert-manager", recogniseChart("cert-manager", PlatformGKE).id)
	require.Equal(t, "prometheus-operator", recogniseChart("kube-prometheus-stack", PlatformEKS).id)
	require.Nil(t, recogniseChart("tigera-operator", PlatformEKS), "the operator's versions are not Calico's")
	require.Nil(t, recogniseChart("karpenter", PlatformAKS))
	require.Nil(t, recogniseChart("aws-vpc-cni", PlatformEKS), "EKS add-ons are not told by charts")
	require.Nil(t, recogniseChart("", PlatformEKS))
}

func TestProviderManaged(t *testing.T) {
	require.True(t, providerManaged(map[string]string{"addonmanager.kubernetes.io/mode": "Reconcile"}))
	require.True(t, providerManaged(map[string]string{"kubernetes.azure.com/managedby": "aks"}))
	require.False(t, providerManaged(map[string]string{"app.kubernetes.io/managed-by": "Helm"}))
	require.False(t, providerManaged(nil))

	require.True(t, providerBuild("gke.gcr.io/cilium/cilium:v1.15.1-gke.3"))
	require.True(t, providerBuild("mcr.microsoft.com/oss/calico/node:v3.28.1"))
	require.False(t, providerBuild("mcr.microsoft.com/aks/karpenter/controller:1.4.0"), "only AKS's copies of open-source images")
	require.False(t, providerBuild("quay.io/cilium/cilium:v1.15.1"))
	require.False(t, providerBuild("602401143452.dkr.ecr.us-west-2.amazonaws.com/amazon/aws-load-balancer-controller:v2.4.3"), "AWS's registry hosts user installs too")
	require.False(t, providerBuild("cilium"))
}

func TestInstallOf(t *testing.T) {
	kind, release := installOf([]string{"kube-controller-manager", "eks"}, map[string]string{"meta.helm.sh/release-name": "x"})
	require.Equal(t, InstallAddon, kind, "EKS's own add-on, even rendered from a chart")
	require.Empty(t, release)
	kind, release = installOf([]string{"helm"}, map[string]string{"meta.helm.sh/release-name": "cni", "meta.helm.sh/release-namespace": "kube-system"})
	require.Equal(t, InstallHelm, kind)
	require.Equal(t, "kube-system/cni", release)
	kind, _ = installOf([]string{"kubectl-edit", "kubectl-set"}, nil)
	require.Equal(t, InstallSelf, kind)
}

func addonWorkload(kind, namespace, name string, managers []string, annotations map[string]string, init string, images ...string) runtime.Object {
	return labelledWorkload(kind, namespace, name, managers, nil, annotations, init, images...)
}

func labelledWorkload(kind, namespace, name string, managers []string, labels, annotations map[string]string, init string, images ...string) runtime.Object {
	meta := metav1.ObjectMeta{Namespace: namespace, Name: name, Labels: labels, Annotations: annotations}
	for _, manager := range managers {
		meta.ManagedFields = append(meta.ManagedFields, metav1.ManagedFieldsEntry{Manager: manager})
	}
	spec := corev1.PodSpec{}
	if init != "" {
		spec.InitContainers = []corev1.Container{{Name: "init", Image: init}}
	}
	for _, image := range images {
		spec.Containers = append(spec.Containers, corev1.Container{Name: "c", Image: image})
	}
	template := corev1.PodTemplateSpec{Spec: spec}
	if kind == "DaemonSet" {
		return &appsv1.DaemonSet{ObjectMeta: meta, Spec: appsv1.DaemonSetSpec{Template: template}}
	}
	return &appsv1.Deployment{ObjectMeta: meta, Spec: appsv1.DeploymentSpec{Template: template}}
}

const ecr = "602401143452.dkr.ecr.us-east-1.amazonaws.com/"

func TestCollectComponents(t *testing.T) {
	core := kubefake.NewClientset(
		addonWorkload("DaemonSet", "kube-system", "aws-node", []string{"eks"}, map[string]string{"meta.helm.sh/release-name": "aws-vpc-cni"},
			ecr+"amazon-k8s-cni-init:v1.10.1-eksbuild.1", ecr+"amazon-k8s-cni:v1.20.2-eksbuild.1", ecr+"amazon/aws-network-policy-agent:v1.2.7-eksbuild.1"),
		addonWorkload("Deployment", "kube-system", "coredns", []string{"kubectl-edit"}, nil, "", ecr+"eks/coredns:v1.8.7-eksbuild.1"),
		addonWorkload("Deployment", "kube-system", "ebs-csi-controller", []string{"eks"}, nil, "", ecr+"eks/aws-ebs-csi-driver:v1.62.0", ecr+"eks/csi-provisioner:v6.3.0-eksbuild.1"),
		addonWorkload("DaemonSet", "kube-system", "ebs-csi-node", []string{"eks"}, nil, "", ecr+"eks/aws-ebs-csi-driver:v1.48.0"),
		addonWorkload("Deployment", "kube-system", "metrics-server", []string{"helm"},
			map[string]string{"meta.helm.sh/release-name": "metrics-server", "meta.helm.sh/release-namespace": "kube-system"}, "",
			"registry.k8s.io/metrics-server/metrics-server:v0.8.0"),
		addonWorkload("Deployment", "apps", "web", nil, nil, "", "nginx"),
		// The provider's own Cilium and Calico: the provider's to update, by
		// its label or, without one (created by its operator), by its build.
		labelledWorkload("DaemonSet", "kube-system", "anetd", nil, map[string]string{"addonmanager.kubernetes.io/mode": "Reconcile"}, nil, "",
			"quay.io/cilium/cilium:v1.15.1"),
		addonWorkload("DaemonSet", "calico-system", "calico-node", nil, nil, "", "mcr.microsoft.com/oss/calico/node:v3.28.1"),
	)
	scan, coverage := collectComponents(context.Background(), core, testServed(), PlatformEKS, Options{}.withDefaults())
	require.Equal(t, CoverageChecked, coverage.State)
	require.Equal(t, 8, coverage.Scanned)
	byID := map[string]ComponentFacts{}
	for _, c := range scan.withCharts(nil) {
		byID[c.ID] = c
	}
	require.Len(t, byID, 4, "vpc-cni, coredns, EBS CSI, the upstream metrics-server; not nginx or the provider's Cilium and Calico")

	cni := byID["vpc-cni"]
	require.Equal(t, "v1.20.2-eksbuild.1", cni.Version, "the main container, not the init one")
	require.Equal(t, InstallAddon, cni.Install)
	require.Equal(t, InstallSelf, byID["coredns"].Install)

	ebs := byID["aws-ebs-csi-driver"]
	require.Equal(t, "v1.48.0", ebs.Version, "the oldest of its workloads")
	require.Len(t, ebs.Workloads, 2)

	require.Equal(t, "kube-system/metrics-server", byID["metrics-server"].HelmRelease)

	scan, _ = collectComponents(context.Background(), core, testServed(), PlatformGKE, Options{}.withDefaults())
	ids := []string{}
	for _, c := range scan.withCharts(nil) {
		ids = append(ids, c.ID)
	}
	require.Equal(t, []string{"metrics-server"}, ids, "no EKS add-ons on GKE")
}

// A release whose image no rule knows is told by its chart, its version the
// chart's appVersion; a recognised image without a version takes it from its
// own chart; a second install by chart is weighed like any other (the oldest
// speaks); of an umbrella chart, only the workloads named like the component.
func TestCollectComponents_Charts(t *testing.T) {
	release := func(name string) map[string]string {
		return map[string]string{"meta.helm.sh/release-name": name, "meta.helm.sh/release-namespace": "infra"}
	}
	core := kubefake.NewClientset(
		addonWorkload("Deployment", "infra", "cm-controller", []string{"helm"}, release("cm"), "", "harbor.corp/library/cm-controller:v1.14.4"),
		addonWorkload("Deployment", "infra", "cm-webhook", []string{"helm"}, release("cm"), "", "harbor.corp/library/cm-webhook:v1.14.4"),
		addonWorkload("Deployment", "infra", "argocd-server", []string{"helm"}, release("argo"), "", "quay.io/argoproj/argocd@sha256:abc"),
		addonWorkload("Deployment", "infra", "kyverno", []string{"helm"}, release("kyverno"), "", "ghcr.io/kyverno/kyverno:v1.12.0"),
		addonWorkload("Deployment", "infra", "kyverno-extra", []string{"helm"}, release("kyverno-2"), "", "harbor.corp/library/kyverno:v1.11.0"),
		addonWorkload("Deployment", "infra", "app", []string{"helm"}, release("app"), "", "harbor.corp/library/app:1.0"),
		addonWorkload("DaemonSet", "infra", "mon-node-exporter", []string{"helm"}, release("mon"), "", "harbor.corp/library/node-exporter:v1.8.0"),
		addonWorkload("Deployment", "infra", "mon-grafana", []string{"helm"}, release("mon"), "", "harbor.corp/library/grafana:11.0.0"),
		addonWorkload("Deployment", "infra", "mon-operator", []string{"helm"}, release("mon"), "", "harbor.corp/library/prometheus-operator:v0.73.0"),
	)
	scan, _ := collectComponents(context.Background(), core, testServed(), PlatformGKE, Options{}.withDefaults())
	charts := map[string]HelmChart{
		"infra/cm":        {Name: "cert-manager", AppVersion: "v1.14.4"},
		"infra/argo":      {Name: "argo-cd", AppVersion: "v2.11.0"},
		"infra/kyverno":   {Name: "kyverno", AppVersion: "v1.12.0"},
		"infra/kyverno-2": {Name: "kyverno", AppVersion: "v1.11.0"},
		"infra/app":       {Name: "app", AppVersion: "1.0"},
		"infra/mon":       {Name: "kube-prometheus-stack", AppVersion: "v0.73.0"},
	}
	byID := map[string]ComponentFacts{}
	for _, c := range scan.withCharts(charts) {
		byID[c.ID] = c
	}
	require.Len(t, byID, 4, "cert-manager by its chart, Argo CD, Kyverno, the Prometheus Operator; not the app")

	cm := byID["cert-manager"]
	require.Equal(t, "v1.14.4", cm.Version)
	require.True(t, cm.FromChart)
	require.Equal(t, InstallHelm, cm.Install)
	require.Equal(t, "infra/cm", cm.HelmRelease)
	require.Len(t, cm.Workloads, 2, "no workload of it is named like cert-manager's images: all of the release")

	argo := byID["argo-cd"]
	require.Equal(t, "v2.11.0", argo.Version, "the digest says no version; its own chart does")
	require.True(t, argo.FromChart)

	kyverno := byID["kyverno"]
	require.Equal(t, "v1.11.0", kyverno.Version, "the older install speaks, even one told by its chart")
	require.True(t, kyverno.FromChart)
	require.Equal(t, "infra/kyverno-2", kyverno.HelmRelease)
	require.Equal(t, "harbor.corp/library/kyverno:v1.11.0", kyverno.Image)
	require.Len(t, kyverno.Workloads, 2)

	operator := byID["prometheus-operator"]
	require.Equal(t, "harbor.corp/library/prometheus-operator:v0.73.0", operator.Image, "not node-exporter's")
	require.Equal(t, []ObjectRef{{Kind: "Deployment", Namespace: "infra", Name: "mon-operator"}}, operator.Workloads)
}

// Two installs: the oldest version speaks, with its own install and release.
func TestCollectComponents_TwoInstalls(t *testing.T) {
	core := kubefake.NewClientset(
		addonWorkload("Deployment", "ingress-a", "internal", []string{"helm"},
			map[string]string{"meta.helm.sh/release-name": "internal", "meta.helm.sh/release-namespace": "ingress-a"}, "",
			"registry.k8s.io/ingress-nginx/controller:v1.12.1"),
		addonWorkload("Deployment", "ingress-b", "external", []string{"helm"},
			map[string]string{"meta.helm.sh/release-name": "external", "meta.helm.sh/release-namespace": "ingress-b"}, "",
			"registry.k8s.io/ingress-nginx/controller:v1.9.0"),
	)
	scan, _ := collectComponents(context.Background(), core, testServed(), PlatformGKE, Options{}.withDefaults())
	components := scan.withCharts(nil)
	require.Len(t, components, 1)
	require.Equal(t, "v1.9.0", components[0].Version)
	require.Equal(t, "ingress-b/external", components[0].HelmRelease, "the release that runs the oldest")
	require.Len(t, components[0].Workloads, 2)
}

// Past the object limit the rest is counted, not read; a refused list costs
// only itself.
func TestCollectComponents_LimitAndRefusal(t *testing.T) {
	var objects []runtime.Object
	for i := range 5 {
		objects = append(objects, addonWorkload("Deployment", "apps", fmt.Sprintf("web-%d", i), nil, nil, "", "nginx"))
	}
	objects = append(objects, addonWorkload("DaemonSet", "kube-system", "kube-proxy", nil, nil, "", ecr+"eks/kube-proxy:v1.31.2-eksbuild.3"))
	core := kubefake.NewClientset(objects...)
	// Pages of two with 3 more left after the first, as a server that honours limit says.
	core.PrependReactor("list", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		left := int64(3)
		return true, &appsv1.DeploymentList{ListMeta: metav1.ListMeta{Continue: "next", RemainingItemCount: &left},
			Items: []appsv1.Deployment{*objects[0].(*appsv1.Deployment), *objects[1].(*appsv1.Deployment)}}, nil
	})
	scan, coverage := collectComponents(context.Background(), core, testServed(), PlatformEKS, Options{ObjectLimit: 2, PageSize: 2}.withDefaults())
	require.Len(t, scan.withCharts(nil), 1, "kube-proxy, from the DaemonSets read whole")
	require.Equal(t, CoveragePartial, coverage.State)
	require.Equal(t, "Too many workloads to read them all.", coverage.Note)
	require.Equal(t, 3, coverage.Scanned, "one DaemonSet and two Deployments")
	require.Equal(t, 6, coverage.Total)

	core.PrependReactor("list", "daemonsets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "apps", Resource: "daemonsets"}, "", errors.New("no"))
	})
	_, coverage = collectComponents(context.Background(), core, testServed(), PlatformEKS, Options{ObjectLimit: 2, PageSize: 2}.withDefaults())
	require.Equal(t, CoveragePartial, coverage.State, "the Deployments were read")
	require.Contains(t, coverage.Note, "No permission to list DaemonSets.")

	core.PrependReactor("list", "deployments", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "apps", Resource: "deployments"}, "", errors.New("no"))
	})
	_, coverage = collectComponents(context.Background(), core, testServed(), PlatformEKS, Options{}.withDefaults())
	require.Equal(t, CoverageNoAccess, coverage.State, "nothing read")
}

func TestOlderTag(t *testing.T) {
	require.True(t, olderTag("v1.48.0", "v1.62.0"))
	require.False(t, olderTag("v1.62.0", "v1.48.0"))
	require.True(t, olderTag("v1.62.0", ""), "anything beats no version")
	require.False(t, olderTag("", "v1.62.0"), "no version never replaces one")
}
