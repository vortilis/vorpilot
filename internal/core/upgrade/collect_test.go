// collect_test.go drives the collectors: the metric parser stops after its
// family and honours its limit; writers count only a manager's newest entry
// outside the control plane and list through a version that is not
// deprecated; Helm keeps only the objects that matter; CRD pages are followed;
// and Check runs end to end over fake clients, a refused list costing only its
// own check and a failed version read failing the whole.
package upgrade

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	metadatafake "k8s.io/client-go/metadata/fake"
	k8stesting "k8s.io/client-go/testing"

	"vortilis.com/vorpilot/internal/core/helm"
)

const metricsHead = `# HELP apiserver_request_total Counter of apiserver requests.
# TYPE apiserver_request_total counter
apiserver_request_total{code="200"} 5
# HELP apiserver_requested_deprecated_apis [STABLE] Gauge of deprecated APIs that have been requested.
# TYPE apiserver_requested_deprecated_apis gauge
apiserver_requested_deprecated_apis{group="flowcontrol.apiserver.k8s.io",removed_release="1.32",resource="flowschemas",subresource="",version="v1beta3"} 1
apiserver_requested_deprecated_apis{group="example.com",removed_release="",resource="widgets",subresource="status",version="v1\"x"} 1
apiserver_requested_deprecated_apis{group="z.example.com",removed_release="1.33",resource="zs",subresource="",version="v1beta1"} 0
# HELP apiserver_storage_objects Number of stored objects.
`

func TestParseDeprecatedRequests_StopsAfterTheFamily(t *testing.T) {
	tail := strings.Repeat("apiserver_storage_objects{resource=\"x\"} 1\n", 1000)
	requests, err := parseDeprecatedRequests(strings.NewReader(metricsHead+tail), int64(len(metricsHead)+100))
	require.NoError(t, err, "the read stops at the next family, before the limit")
	require.Len(t, requests, 2, "a series at 0 is not a request")
	require.Equal(t, DeprecatedRequest{Group: "flowcontrol.apiserver.k8s.io", Version: "v1beta3", Resource: "flowschemas", RemovedIn: minor("1.32")}, requests[0])
	require.Equal(t, `v1"x`, requests[1].Version, "escapes are undone")
	require.Equal(t, "status", requests[1].Subresource)
	require.True(t, requests[1].RemovedIn.IsZero())
}

func TestParseDeprecatedRequests_AddsTheVerbsOfPrereleaseVersions(t *testing.T) {
	requests, err := parseDeprecatedRequests(strings.NewReader(clusterMetrics), 1<<20)
	require.NoError(t, err)
	require.Len(t, requests, 2)
	require.Equal(t, map[string]int64{"WATCH": 7}, requests[0].Verbs)
	require.Equal(t, map[string]int64{"PATCH": 2}, requests[1].Verbs, "matched by subresource too")
	require.Equal(t, "status", requests[1].Subresource)
}

func TestCRDOwner(t *testing.T) {
	require.Equal(t, "Helm release kube-system/x (chart x-1.0.0)", crdOwner(
		map[string]string{helmChartLabel: "x-1.0.0"},
		map[string]string{helmReleaseNameAnnotation: "x", helmReleaseNamespaceAnnotation: "kube-system"}))
	require.Equal(t, "cert-manager", crdOwner(map[string]string{"app.kubernetes.io/name": "cert-manager"}, nil))
	require.Equal(t, "chart y-2.0.0", crdOwner(map[string]string{helmChartLabel: "y-2.0.0"}, nil))
	require.Equal(t, "", crdOwner(nil, nil))
}

func TestPlanAddonScans_OnlyWhatTheMetricNames(t *testing.T) {
	crds := []CRDFacts{
		{Name: "widgets.example.com", Group: "example.com", Kind: "Widget", Resource: "widgets", Versions: []CRDVersionFacts{
			{Name: "v1beta1", Served: true, Deprecated: true}, {Name: "v1", Served: true, Storage: true},
		}},
		{Name: "gadgets.example.com", Group: "example.com", Kind: "Gadget", Resource: "gadgets", Versions: []CRDVersionFacts{
			{Name: "v1beta1", Served: true, Deprecated: true}, {Name: "v1", Served: true, Storage: true},
		}},
		{Name: "olds.example.com", Group: "example.com", Kind: "Old", Resource: "olds", Versions: []CRDVersionFacts{
			{Name: "v1beta1", Served: true, Deprecated: true, Storage: true},
		}},
	}
	requests := []DeprecatedRequest{
		{Group: "example.com", Version: "v1beta1", Resource: "widgets", Subresource: "status"},
		{Group: "example.com", Version: "v1beta1", Resource: "olds"},
	}
	scans, skipped := planAddonScans(crds, requests, false)
	require.Len(t, scans, 1, "gadgets: no request")
	require.Equal(t, schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "widgets"}, scans[0].gvr)
	require.Contains(t, scans[0].versions, "example.com/v1beta1")
	require.Equal(t, []string{"olds.example.com"}, skipped, "served only through its deprecated version: said, not listed")

	scans, _ = planAddonScans(crds, nil, true)
	require.Len(t, scans, 2, "without the metric every deprecated served version is scanned")
}

func TestPruneHelmKeepsWhatFindingsUse(t *testing.T) {
	widgetV1beta1 := schema.GroupVersionKind{Group: "example.com", Version: "v1beta1", Kind: "Widget"}
	hpaV1 := schema.GroupVersionKind{Group: "autoscaling", Version: "v1", Kind: "HorizontalPodAutoscaler"}
	facts := testFacts(t, "v1.31.4", PlatformKubernetes)
	facts.Served.Kinds[widgetV1beta1] = "example.com.widgets"
	facts.Served.Kinds[hpaV1] = "autoscaling.horizontalpodautoscalers"
	facts.CRDs = []CRDFacts{{Group: "example.com", Kind: "Widget", Versions: []CRDVersionFacts{{Name: "v1beta1", Served: true, Deprecated: true}}}}
	facts.Helm = []HelmReleaseFacts{
		{Name: "keep", Kinds: []HelmKind{{GVK: widgetV1beta1}, {GVK: hpaV1}, {GVK: fsV1beta3}}},
		{Name: "drop", Kinds: []HelmKind{{GVK: hpaV1}}},
		{Name: "chart-range", KubeVersion: ">=1.25.0-0", Kinds: []HelmKind{{GVK: hpaV1}}},
	}
	pruneHelm(facts)
	require.Len(t, facts.Helm, 2)
	require.Equal(t, []schema.GroupVersionKind{widgetV1beta1, fsV1beta3}, []schema.GroupVersionKind{facts.Helm[0].Kinds[0].GVK, facts.Helm[0].Kinds[1].GVK})
	require.Equal(t, "chart-range", facts.Helm[1].Name, "its kubeVersion is still judged")
	require.Empty(t, facts.Helm[1].Kinds)
}

func TestMergeWriterCoverage(t *testing.T) {
	merged := mergeWriterCoverage(Coverage{State: CoverageChecked, Scanned: 3, Total: 3},
		Coverage{State: CoverageNoAccess, Note: "No permission to list widgets."})
	require.Equal(t, CoveragePartial, merged.State)
	require.Contains(t, merged.Note, "Custom resources: No permission to list widgets.")
	require.Equal(t, CoverageChecked, mergeWriterCoverage(Coverage{State: CoverageChecked}, Coverage{State: CoverageChecked, Scanned: 2, Total: 2}).State)
}

func TestParseDeprecatedRequests_AbsentFamilyAndLimit(t *testing.T) {
	text := "# HELP apiserver_request_total x\napiserver_request_total 1\n# HELP apiserver_storage_objects y\n"
	requests, err := parseDeprecatedRequests(strings.NewReader(text), 1<<20)
	require.NoError(t, err)
	require.Empty(t, requests, "no family: no deprecated request since start")
	_, err = parseDeprecatedRequests(strings.NewReader(metricsHead), 50)
	require.ErrorIs(t, err, errMetricsTooLarge)
}

func fsEntry(t *testing.T) APIVersion {
	t.Helper()
	entry, ok := lifecycle().lookup(fsV1beta3)
	require.True(t, ok)
	return entry
}

func TestRecordWriters(t *testing.T) {
	early := metav1.NewTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	late := metav1.NewTime(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
	old := "flowcontrol.apiserver.k8s.io/v1beta3"
	object := &metav1.ObjectMeta{
		Name: "fs",
		ManagedFields: []metav1.ManagedFieldsEntry{
			{Manager: "flux", Operation: metav1.ManagedFieldsOperationApply, APIVersion: old, Time: &late},
			{Manager: "old-tool", Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: old, Time: &early},
			{Manager: "old-tool", Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: "flowcontrol.apiserver.k8s.io/v1", Time: &late},
			{Manager: "api-priority-and-fairness-config-producer-v1", Operation: metav1.ManagedFieldsOperationApply, APIVersion: old, Time: &late},
		},
		Annotations: map[string]string{lastAppliedAnnotation: `{"apiVersion":"flowcontrol.apiserver.k8s.io/v1beta3","kind":"FlowSchema"}`},
	}
	scan := writerScan{
		gvr: fsV1.GroupVersion().WithResource("flowschemas"), kind: "FlowSchema",
		versions: map[string]APIVersion{old: fsEntry(t)},
	}
	uses := map[string]*WriterUse{}
	recordWriters(object, scan, uses)
	recordWriters(object, scan, uses)
	list := writerList(uses)
	require.Len(t, list, 2, "old-tool moved on; the bootstrap manager is the API server's")
	require.Equal(t, "flux", list[0].Manager)
	require.Equal(t, 2, list[0].Count)
	require.Equal(t, late.Time, list[0].LastSeen)
	require.Equal(t, "flowcontrol.apiserver.k8s.io.flowschemas", list[0].Objects[0].ResourceType)
	require.True(t, list[1].LastApplied)
}

func TestPlanWriterScans(t *testing.T) {
	served := testServed()
	scans, skipped := planWriterScans(served, minor("1.31"), minor("1.37"))
	require.Empty(t, skipped)
	require.Len(t, scans, 1)
	require.Equal(t, fsV1.GroupVersion().WithResource("flowschemas"), scans[0].gvr, "listed through v1, not the removed version")
	require.Contains(t, scans[0].versions, "flowcontrol.apiserver.k8s.io/v1beta3")

	delete(served.Kinds, fsV1)
	delete(served.resources, fsV1)
	served.Preferred["flowcontrol.apiserver.k8s.io"] = "v1beta3"
	scans, skipped = planWriterScans(served, minor("1.31"), minor("1.37"))
	require.Empty(t, scans)
	require.Equal(t, []string{"flowschemas.flowcontrol.apiserver.k8s.io/v1beta3"}, skipped)

	scans, _ = planWriterScans(testServed(), minor("1.32"), minor("1.37"))
	require.Empty(t, scans, "a version removed at the current minor is not on the path")
}

func TestHelmFactsKeepsWhatMatters(t *testing.T) {
	release := helm.CurrentRelease{
		Namespace: "apps", Name: "web", Revision: 2, Status: "deployed",
		Chart: helm.ChartMetadata{Name: "web", Version: "1.0.0"},
		Objects: []helm.ManifestObject{
			{APIVersion: "flowcontrol.apiserver.k8s.io/v1", Kind: "FlowSchema", Name: "fine"},
			{APIVersion: "flowcontrol.apiserver.k8s.io/v1beta3", Kind: "FlowSchema", Name: "old"},
			{APIVersion: "extensions/v1beta1", Kind: "Ingress", Name: "gone", Namespace: "apps"},
			{APIVersion: "v1", Kind: "Pod", Name: "served"},
		},
	}
	facts, keep := helmFacts(release, testServed(), lifecycle())
	require.True(t, keep)
	require.Len(t, facts.Kinds, 2)
	require.Equal(t, "extensions/v1beta1, Kind=Ingress", facts.Kinds[0].GVK.String())
	require.Equal(t, []HelmObject{{Namespace: "apps", Name: "gone"}}, facts.Kinds[0].Objects)
	require.Equal(t, "old", facts.Kinds[1].Objects[0].Name)

	release.Objects = release.Objects[:1]
	_, keep = helmFacts(release, testServed(), lifecycle())
	require.False(t, keep, "nothing to judge without kubeVersion or suspicious objects")
}

// A kind the cluster no longer serves is never crowded out by many objects
// of another kind: the cap is per kind.
func TestHelmFactsCapsEachKind(t *testing.T) {
	release := helm.CurrentRelease{Namespace: "apps", Name: "big"}
	for i := range maxObjects + 10 {
		release.Objects = append(release.Objects, helm.ManifestObject{
			APIVersion: "flowcontrol.apiserver.k8s.io/v1beta3", Kind: "FlowSchema", Name: fmt.Sprintf("fs-%d", i),
		})
	}
	release.Objects = append(release.Objects, helm.ManifestObject{APIVersion: "extensions/v1beta1", Kind: "Ingress", Name: "gone"})
	facts, _ := helmFacts(release, testServed(), lifecycle())
	require.Len(t, facts.Kinds, 2)
	require.Equal(t, "gone", facts.Kinds[0].Objects[0].Name)
	require.Len(t, facts.Kinds[1].Objects, maxObjects)
	require.Equal(t, 10, facts.Kinds[1].More)
}

func TestCollectCRDsFollowsPages(t *testing.T) {
	pages := map[string]string{
		"": `{"metadata":{"continue":"next"},"items":[
			{"metadata":{"name":"a.example.com"},"spec":{"group":"example.com","names":{"kind":"A"},"versions":[{"name":"v1","served":true,"storage":true,"schema":{"openAPIV3Schema":{"type":"object"}}}]},"status":{"storedVersions":["v1"]}}]}`,
		"next": `{"metadata":{},"items":[
			{"metadata":{"name":"b.example.com"},"spec":{"group":"example.com","names":{"kind":"B"},"versions":[{"name":"v1beta1","served":true,"deprecated":true,"deprecationWarning":"use v1"},{"name":"v1","served":true,"storage":true}],
				"conversion":{"strategy":"Webhook","webhook":{"clientConfig":{"service":{"namespace":"ops","name":"b-webhook"}}}}},"status":{"storedVersions":["v1"]}},
			{"metadata":{"name":"c.example.com"},"spec":{"group":"example.com","names":{"kind":"C"},"versions":[{"name":"v1beta1","served":true},{"name":"v1","served":true,"storage":true}],
				"conversion":{"strategy":"Webhook","webhook":{"clientConfig":{"url":"https://c.example.com/convert"}}}},"status":{"storedVersions":["v1"]}},
			{"metadata":{"name":"d.example.com"},"spec":{"group":"example.com","names":{"kind":"D"},"versions":[{"name":"v1","served":true,"storage":true}],
				"conversion":{"strategy":"None"}},"status":{"storedVersions":["v1"]}},
			{"metadata":{"name":"e.example.com"},"spec":{"group":"example.com","names":{"kind":"E"},"versions":[{"name":"v1","served":true,"storage":true}],
				"conversion":{"strategy":"Webhook","webhook":{"clientConfig":{"service":{"namespace":"gone","name":"e-webhook"}}}}},"status":{"storedVersions":["v1"]}},
			{"metadata":{"name":"trustconfigs.security.cloud.google.com","labels":{"addonmanager.kubernetes.io/mode":"Reconcile"}},
				"spec":{"group":"security.cloud.google.com","names":{"kind":"TrustConfig"},"versions":[{"name":"v1alpha1","served":true,"storage":true,"deprecated":true}]},"status":{"storedVersions":["v1alpha1"]}},
			{"metadata":{"name":"serviceattachments.networking.gke.io","managedFields":[{"manager":"glbc"}]},
				"spec":{"group":"networking.gke.io","names":{"kind":"ServiceAttachment"},"versions":[{"name":"v1beta1","served":true,"deprecated":true},{"name":"v1","served":true,"storage":true}]},"status":{"storedVersions":["v1"]}}]}`,
	}
	raw := func(_ context.Context, path string, params url.Values, _ string) (io.ReadCloser, error) {
		require.Equal(t, crdPath, path)
		return io.NopCloser(strings.NewReader(pages[params.Get("continue")])), nil
	}
	scan, coverage := collectCRDs(context.Background(), raw, PlatformGKE, Options{}.withDefaults())
	require.Equal(t, CoverageChecked, coverage.State)
	require.Equal(t, 7, coverage.Scanned)
	require.Len(t, scan.crds, 3)
	require.Equal(t, "b.example.com", scan.crds[0].Name)
	require.Equal(t, "use v1", scan.crds[0].Versions[0].Warning)
	require.False(t, scan.crds[0].Provider)
	require.True(t, scan.crds[1].Provider, "the add-on manager reconciles it")
	require.True(t, scan.crds[2].Provider, "written by GKE's load balancer controller")
	require.Equal(t, []ConversionFacts{{CRD: "b.example.com", Service: "ops/b-webhook"}, {CRD: "c.example.com"}}, scan.conversions,
		"a webhook's, by Service or address; not the CRD converting nothing, nor one with a single version")

	scan, _ = collectCRDs(context.Background(), raw, PlatformKubernetes, Options{}.withDefaults())
	require.False(t, scan.crds[1].Provider, "no provider: a copied manifest's label")
	require.False(t, scan.crds[2].Provider)
}

func TestProviderCRD(t *testing.T) {
	item := func(labels map[string]string, managers ...string) *crdItem {
		var crd crdItem
		crd.Metadata.Labels = labels
		for _, manager := range managers {
			crd.Metadata.ManagedFields = append(crd.Metadata.ManagedFields, struct {
				Manager string `json:"manager"`
			}{manager})
		}
		return &crd
	}
	require.True(t, providerCRD(item(map[string]string{labelAKSManagedBy: "aks"}), PlatformAKS))
	require.True(t, providerCRD(item(map[string]string{labelAddonManager: "Reconcile"}), PlatformAKS))
	require.False(t, providerCRD(item(map[string]string{labelAddonManager: "EnsureExists"}), PlatformGKE), "created once, not kept")
	require.False(t, providerCRD(item(nil, "glbc"), PlatformAKS), "GKE's controller elsewhere")
	require.False(t, providerCRD(item(map[string]string{labelAddonManager: "Reconcile"}), PlatformEKS))
}

// fakeHelm serves fixed releases.
type fakeHelm struct{ releases []helm.CurrentRelease }

func (f fakeHelm) CurrentReleases(_ context.Context, _ int, visit func(helm.CurrentRelease)) (helm.ReleaseScan, error) {
	for _, release := range f.releases {
		visit(release)
	}
	return helm.ReleaseScan{Releases: len(f.releases), Read: len(f.releases)}, nil
}

// clusterMetrics: a watch of FlowSchemas through v1beta3, and status patches
// of widgets through their deprecated v1beta1.
const clusterMetrics = `# HELP apiserver_request_total Counter of apiserver requests.
apiserver_request_total{code="200",group="flowcontrol.apiserver.k8s.io",resource="flowschemas",scope="cluster",subresource="",verb="WATCH",version="v1beta3"} 7
apiserver_request_total{code="200",group="example.com",resource="widgets",scope="namespace",subresource="status",verb="PATCH",version="v1beta1"} 2
apiserver_request_total{code="200",group="",resource="pods",scope="namespace",subresource="",verb="LIST",version="v1"} 900
# HELP apiserver_requested_deprecated_apis Gauge of deprecated APIs that have been requested.
apiserver_requested_deprecated_apis{group="flowcontrol.apiserver.k8s.io",removed_release="1.32",resource="flowschemas",subresource="",version="v1beta3"} 1
apiserver_requested_deprecated_apis{group="example.com",removed_release="",resource="widgets",subresource="status",version="v1beta1"} 1
# HELP apiserver_storage_objects Number of stored objects.
`

// kubeletMetrics: a kubelet on cgroup v2; the families after it are never read.
const kubeletMetrics = `# HELP kubelet_active_pods [ALPHA] The number of pods the kubelet considers active.
kubelet_active_pods{static=""} 12
# HELP kubelet_cgroup_manager_duration_seconds [ALPHA] Duration in seconds for cgroup manager operations.
kubelet_cgroup_manager_duration_seconds_count{operation_type="update"} 7
# HELP kubelet_cgroup_version [ALPHA] cgroup version on the hosts.
# TYPE kubelet_cgroup_version gauge
kubelet_cgroup_version 2
# HELP kubelet_container_log_filesystem_used_bytes [ALPHA] Bytes used by the container's logs on the filesystem.
`

// widgetCRDPage: an add-on's CRD, installed by its Helm release, still
// serving a deprecated v1beta1.
const widgetCRDPage = `{"metadata":{},"items":[{
	"metadata":{"name":"widgets.example.com","labels":{"helm.sh/chart":"widget-operator-1.2.0"},
		"annotations":{"meta.helm.sh/release-name":"widget-operator","meta.helm.sh/release-namespace":"kube-system"}},
	"spec":{"group":"example.com","names":{"kind":"Widget"},"versions":[
		{"name":"v1beta1","served":true,"deprecated":true},{"name":"v1","served":true,"storage":true}]},
	"status":{"storedVersions":["v1"]}}]}`

// testCluster is an EKS cluster at 1.31 with one naked pod, a pod on a local
// volume, a FlowSchema flux writes through v1beta3, a Helm release using it,
// and an add-on's widgets whose operator writes their status through v1beta1.
func testCluster(t *testing.T) Sources {
	t.Helper()
	core := kubefake.NewClientset(
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "n1", Labels: map[string]string{labelEKSNodegroup: "ng-1"}},
			Spec:       corev1.NodeSpec{ProviderID: "aws:///eu-west-1a/i-1"},
			Status: corev1.NodeStatus{
				NodeInfo: corev1.NodeSystemInfo{
					KubeletVersion: "v1.31.2-eks-1", OperatingSystem: "linux", Architecture: "amd64",
					OSImage: "Amazon Linux 2023.6.20250115", KernelVersion: "6.1.124", ContainerRuntimeVersion: "containerd://1.7.27",
				},
				Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
			},
		},
		&appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{Name: kubeProxyName, Namespace: kubeSystem},
			Spec: appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{
					Name: kubeProxyName, Image: "602401143452.dkr.ecr.eu-west-1.amazonaws.com/eks/kube-proxy:v1.31.2-eksbuild.3",
					Command:      []string{"kube-proxy", "--v=2", "--config=/var/lib/kube-proxy-config/config", "--hostname-override=$(NODE_NAME)"},
					VolumeMounts: []corev1.VolumeMount{{Name: "config", MountPath: "/var/lib/kube-proxy-config/"}},
				}},
				Volumes: []corev1.Volume{{Name: "config", VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "kube-proxy-config"}},
				}}},
			}}},
		},
		// cert-manager from a mirror that renames its images: told by its chart.
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "cm", Namespace: "infra",
				Annotations: map[string]string{"meta.helm.sh/release-name": "cm", "meta.helm.sh/release-namespace": "infra"}},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "controller", Image: "harbor.example.com/library/cm-controller:v1.15.3"}},
			}}},
		},
		// Left behind by a removed operator: its Service is gone.
		&admissionregistrationv1.ValidatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: "gone-operator"},
			Webhooks: []admissionregistrationv1.ValidatingWebhook{{Name: "g.example.com", ClientConfig: webhookService("gone-system", "gone-webhook"),
				Rules: rulesOn("", "pods")}}},
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: "kube-proxy-config", Namespace: kubeSystem},
			Data:       map[string]string{"config": "apiVersion: kubeproxy.config.k8s.io/v1alpha1\nkind: KubeProxyConfiguration\nmode: \"iptables\"\n"},
		},
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "gp2"}, Provisioner: "kubernetes.io/aws-ebs"},
		&storagev1.CSIDriver{ObjectMeta: metav1.ObjectMeta{Name: "ebs.csi.aws.com"}},
		&policyv1.PodDisruptionBudget{
			ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "db"},
			Spec:       policyv1.PodDisruptionBudgetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "db"}}},
			Status:     policyv1.PodDisruptionBudgetStatus{ExpectedPods: 1, CurrentHealthy: 1, DesiredHealthy: 1},
		},
		&corev1.PersistentVolume{
			ObjectMeta: metav1.ObjectMeta{Name: "pv-local"},
			Spec: corev1.PersistentVolumeSpec{
				PersistentVolumeSource: corev1.PersistentVolumeSource{Local: &corev1.LocalVolumeSource{Path: "/data"}},
				ClaimRef:               &corev1.ObjectReference{Namespace: "db", Name: "data"},
			},
			Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeBound},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "db-0", Namespace: "db", Labels: map[string]string{"app": "db"}},
			Spec: corev1.PodSpec{Volumes: []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data"},
			}}}},
		},
	)
	disco := core.Discovery().(*fakediscovery.FakeDiscovery)
	disco.FakedServerVersion = &version.Info{GitVersion: "v1.31.4-eks-a737599"}
	disco.Resources = []*metav1.APIResourceList{
		{GroupVersion: "v1", APIResources: []metav1.APIResource{
			{Name: "pods", Kind: "Pod", Namespaced: true, Verbs: []string{"list"}},
			{Name: "nodes", Kind: "Node", Verbs: []string{"list"}},
			{Name: "persistentvolumes", Kind: "PersistentVolume", Verbs: []string{"list"}},
		}},
		{GroupVersion: "apps/v1", APIResources: []metav1.APIResource{{Name: "daemonsets", Kind: "DaemonSet", Namespaced: true, Verbs: []string{"get"}}}},
		{GroupVersion: "storage.k8s.io/v1", APIResources: []metav1.APIResource{
			{Name: "storageclasses", Kind: "StorageClass", Verbs: []string{"list"}},
			{Name: "csidrivers", Kind: "CSIDriver", Verbs: []string{"list"}},
		}},
		{GroupVersion: "policy/v1", APIResources: []metav1.APIResource{{Name: "poddisruptionbudgets", Kind: "PodDisruptionBudget", Namespaced: true, Verbs: []string{"list"}}}},
		{GroupVersion: "flowcontrol.apiserver.k8s.io/v1", APIResources: []metav1.APIResource{{Name: "flowschemas", Kind: "FlowSchema", Verbs: []string{"list"}}}},
		{GroupVersion: "flowcontrol.apiserver.k8s.io/v1beta3", APIResources: []metav1.APIResource{{Name: "flowschemas", Kind: "FlowSchema", Verbs: []string{"list"}}}},
		{GroupVersion: "example.com/v1", APIResources: []metav1.APIResource{{Name: "widgets", Kind: "Widget", Namespaced: true, Verbs: []string{"list"}}}},
		{GroupVersion: "example.com/v1beta1", APIResources: []metav1.APIResource{{Name: "widgets", Kind: "Widget", Namespaced: true, Verbs: []string{"list"}}}},
	}

	scheme := runtime.NewScheme()
	require.NoError(t, metav1.AddMetaToScheme(scheme))
	seen := metav1.NewTime(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	controller := true
	meta := metadatafake.NewSimpleMetadataClient(scheme,
		&metav1.PartialObjectMetadata{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
			ObjectMeta: metav1.ObjectMeta{Name: "naked", Namespace: "apps"},
		},
		&metav1.PartialObjectMetadata{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
			ObjectMeta: metav1.ObjectMeta{Name: "db-0", Namespace: "db", Labels: map[string]string{"app": "db"},
				OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet", Name: "db", UID: "u", Controller: &controller}}},
		},
		&metav1.PartialObjectMetadata{
			TypeMeta: metav1.TypeMeta{APIVersion: "flowcontrol.apiserver.k8s.io/v1", Kind: "FlowSchema"},
			ObjectMeta: metav1.ObjectMeta{Name: "fs", ManagedFields: []metav1.ManagedFieldsEntry{
				{Manager: "flux", Operation: metav1.ManagedFieldsOperationApply, APIVersion: "flowcontrol.apiserver.k8s.io/v1beta3", Time: &seen},
			}},
		},
		&metav1.PartialObjectMetadata{
			TypeMeta: metav1.TypeMeta{APIVersion: "example.com/v1", Kind: "Widget"},
			ObjectMeta: metav1.ObjectMeta{Name: "w", Namespace: "apps", ManagedFields: []metav1.ManagedFieldsEntry{
				{Manager: "widget-operator", Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: "example.com/v1beta1", Subresource: "status", Time: &seen},
			}},
		},
	)
	raw := func(_ context.Context, path string, _ url.Values, _ string) (io.ReadCloser, error) {
		switch path {
		case "/metrics":
			return io.NopCloser(strings.NewReader(clusterMetrics)), nil
		case crdPath:
			return io.NopCloser(strings.NewReader(widgetCRDPage)), nil
		case "/api/v1/nodes/n1/proxy/metrics":
			return io.NopCloser(strings.NewReader(kubeletMetrics)), nil
		}
		return nil, apierrors.NewNotFound(schema.GroupResource{}, path)
	}
	helmSource := fakeHelm{releases: []helm.CurrentRelease{{
		Namespace: "apps", Name: "web", Revision: 3, Status: "deployed", Chart: helm.ChartMetadata{Name: "web", Version: "1.0.0"},
		Objects: []helm.ManifestObject{{APIVersion: "flowcontrol.apiserver.k8s.io/v1beta3", Kind: "FlowSchema", Name: "fs"}},
	}, {
		Namespace: "infra", Name: "cm", Revision: 1, Status: "deployed",
		Chart: helm.ChartMetadata{Name: "cert-manager", Version: "v1.15.3", AppVersion: "v1.15.3"},
	}}}
	return Sources{Core: core, Metadata: meta, Raw: raw, Helm: helmSource}
}

func TestCheck_EndToEnd(t *testing.T) {
	report, err := Check(context.Background(), testCluster(t), testSupport(t), Options{Now: testNow})
	require.NoError(t, err)
	require.Equal(t, PlatformEKS, report.Platform)
	require.Equal(t, minor("1.32"), report.Steps[0].To)
	for _, coverage := range report.Coverage {
		require.Contains(t, []CoverageState{CoverageChecked}, coverage.State, "%s: %s", coverage.Check, coverage.Note)
	}
	checks := map[CheckID]Severity{}
	for _, f := range report.Findings {
		if f.Severity > checks[f.Check] {
			checks[f.Check] = f.Severity
		}
	}
	removed := findings(report, CheckRemovedAPIs)
	require.Len(t, removed, 1)
	require.Equal(t, SeverityBlocker, removed[0].Severity)
	require.Equal(t, []string{
		"Requests since the API server started: WATCH 7.",
		"Written by flux (Apply), last on 2026-11-01 00:00 UTC, 1 object.",
		"Declared in the manifests of Helm release apps/web (revision 3).",
	}, removed[0].Evidence)
	addons := findings(report, CheckAddonAPIs)
	require.Len(t, addons, 1)
	require.Equal(t, "Widget example.com/v1beta1 is deprecated and still used", addons[0].Title)
	require.Equal(t, []string{
		"Installed by Helm release kube-system/widget-operator (chart widget-operator-1.2.0).",
		"Requests since the API server started: PATCH (status) 2.",
		"Status written by widget-operator (Update), last on 2026-11-01 00:00 UTC, 1 object.",
	}, addons[0].Evidence, "the second pass found the writer the metric asked about")
	require.Equal(t, SeverityBlocker, checks[CheckDrainPDB], "minAvailable = replicas on EKS")
	require.Equal(t, SeverityWarning, checks[CheckDrainPods], "the naked pod")
	require.Equal(t, SeverityBlocker, checks[CheckDrainVolumes], "EKS replaces the node under db-0")
	proxy := findings(report, CheckKubeProxy)
	require.Len(t, proxy, 1)
	require.Equal(t, minor("1.35"), proxy[0].Step, "kube-proxy 1.31 leaves the window at 1.35")
	require.Empty(t, findings(report, CheckKubeProxyMode), "iptables")
	require.Empty(t, findings(report, CheckNodeCgroup), "the kubelet reports cgroup v2")
	runtime := findings(report, CheckNodeRuntime)
	require.Len(t, runtime, 1)
	require.Equal(t, minor("1.36"), runtime[0].Step)
	require.Equal(t, SeverityWarning, runtime[0].Severity, "a managed node group gets containerd 2 with the 1.36 image")
	require.Equal(t, []string{"Pool ng-1, 1 node: Amazon Linux 2023.6.20250115, containerd://1.7.27."}, runtime[0].Evidence)
	require.Empty(t, findings(report, CheckVolumePlugins), "gp2 is served through CSI migration")
	byCheck := map[CheckID]Coverage{}
	for _, coverage := range report.Coverage {
		byCheck[coverage.Check] = coverage
	}
	require.Equal(t, 1, byCheck[CheckNodeCgroup].Scanned)
	require.Contains(t, byCheck[CheckVolumePlugins].Note, "Served through CSI migration: awsElasticBlockStore (1 StorageClass) by ebs.csi.aws.com.")
	require.Contains(t, byCheck[CheckVolumePlugins].Note, "Volumes declared inline in pods are not checked.")
	require.Equal(t, rulesDate(), report.RulesDate)
	require.Len(t, report.Components, 2, "cert-manager by its chart, kube-proxy by its EKS image")
	certManager := report.Components[0]
	require.Equal(t, "cert-manager", certManager.ID)
	require.Equal(t, "v1.15.3", certManager.Version, "the chart's appVersion, put together after the collectors")
	require.Equal(t, "infra/cm", certManager.HelmRelease)
	recognised := report.Components[1]
	require.Equal(t, "kube-proxy", recognised.ID)
	require.Equal(t, "v1.31.2-eksbuild.3", recognised.Version)
	require.Equal(t, InstallSelf, recognised.Install, "no eks field manager")
	unserved := findings(report, CheckUnservedBackends)
	require.Len(t, unserved, 1)
	require.Equal(t, "Nothing in gone-system serves 1 webhook configuration", unserved[0].Title, "followed once the CRDs were in")
	require.Equal(t, date("2026-11-20"), report.DataDate, "dated by the older add-on data on EKS")
}

func TestCheck_RefusedListCostsItsCheckOnly(t *testing.T) {
	src := testCluster(t)
	src.Core.(*kubefake.Clientset).PrependReactor("list", "poddisruptionbudgets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "policy", Resource: "poddisruptionbudgets"}, "", errors.New("no"))
	})
	report, err := Check(context.Background(), src, testSupport(t), Options{Now: testNow})
	require.NoError(t, err)
	for _, coverage := range report.Coverage {
		switch coverage.Check {
		case CheckDrainPDB:
			require.Equal(t, CoverageNoAccess, coverage.State)
		case CheckDrainPods:
			require.Equal(t, CoveragePartial, coverage.State, "pods several budgets select cannot be found without the budgets")
		default:
			require.Equal(t, CoverageChecked, coverage.State, coverage.Check)
		}
	}
}

// refusingHelm refuses to list release Secrets.
type refusingHelm struct{}

func (refusingHelm) CurrentReleases(context.Context, int, func(helm.CurrentRelease)) (helm.ReleaseScan, error) {
	return helm.ReleaseScan{}, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "", errors.New("no"))
}

func TestCheck_RefusedMetricsAndSecretsAreNoAccess(t *testing.T) {
	src := testCluster(t)
	clusterRaw := src.Raw
	src.Raw = func(ctx context.Context, path string, params url.Values, accept string) (io.ReadCloser, error) {
		if path == "/metrics" {
			return nil, apierrors.NewForbidden(schema.GroupResource{}, "/metrics", errors.New("no"))
		}
		return clusterRaw(ctx, path, params, accept)
	}
	src.Helm = refusingHelm{}
	report, err := Check(context.Background(), src, testSupport(t), Options{Now: testNow})
	require.NoError(t, err)
	byCheck := map[CheckID]Coverage{}
	for _, coverage := range report.Coverage {
		byCheck[coverage.Check] = coverage
	}
	require.Equal(t, CoverageNoAccess, byCheck[CheckAPIRequests].State)
	require.Equal(t, CoverageNoAccess, byCheck[CheckHelmAPIs].State)
	require.Equal(t, CoverageNoAccess, byCheck[CheckHelmKubeVersion].State)
	removed := findings(report, CheckRemovedAPIs)
	require.Len(t, removed, 1, "the writers still show the use")
	require.Equal(t, SeverityWarning, removed[0].Severity, "without the metric and Helm, writes alone warn")
	addons := findings(report, CheckAddonAPIs)
	require.Len(t, addons, 1)
	require.Equal(t, "Widget example.com/v1beta1 is deprecated and still used", addons[0].Title,
		"without the metric the add-on pass scans every deprecated version and finds the writer")
}

func TestCheck_LocalVolumesOfARefusedNamespaceCostThatNamespace(t *testing.T) {
	src := testCluster(t)
	core := src.Core.(*kubefake.Clientset)
	_, err := core.CoreV1().PersistentVolumes().Create(context.Background(), &corev1.PersistentVolume{
		ObjectMeta: metav1.ObjectMeta{Name: "pv-locked"},
		Spec: corev1.PersistentVolumeSpec{
			PersistentVolumeSource: corev1.PersistentVolumeSource{Local: &corev1.LocalVolumeSource{Path: "/x"}},
			ClaimRef:               &corev1.ObjectReference{Namespace: "locked", Name: "data"},
		},
		Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeBound},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	core.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetNamespace() == "locked" {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "", errors.New("no"))
		}
		return false, nil, nil
	})
	report, err := Check(context.Background(), src, testSupport(t), Options{Now: testNow})
	require.NoError(t, err)
	for _, coverage := range report.Coverage {
		if coverage.Check == CheckDrainVolumes {
			require.Equal(t, CoveragePartial, coverage.State)
			require.Contains(t, coverage.Note, "locked")
		}
	}
	require.Len(t, findings(report, CheckDrainVolumes), 1, "db's pod is still found")
}

func TestCheck_WithoutNodesSaysThePlatformIsAGuess(t *testing.T) {
	src := testCluster(t)
	core := src.Core.(*kubefake.Clientset)
	core.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{GitVersion: "v1.31.4"}
	core.PrependReactor("list", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "nodes"}, "", errors.New("no"))
	})
	report, err := Check(context.Background(), src, testSupport(t), Options{Now: testNow})
	require.NoError(t, err)
	require.Equal(t, PlatformKubernetes, report.Platform)
	for _, coverage := range report.Coverage {
		switch coverage.Check {
		case CheckNodeVersions:
			require.Equal(t, CoverageNoAccess, coverage.State)
			require.Contains(t, coverage.Note, "Without nodes, the platform is read from the version alone.")
		case CheckNodeRuntime, CheckNodeCgroup:
			require.Equal(t, CoverageNoAccess, coverage.State, "%s says nothing without the nodes", coverage.Check)
		}
	}
}

func TestCheck_VersionFailureFailsTheCheck(t *testing.T) {
	src := testCluster(t)
	src.Core.(*kubefake.Clientset).Discovery().(*fakediscovery.FakeDiscovery).PrependReactor("get", "version", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewUnauthorized("expired")
	})
	_, err := Check(context.Background(), src, testSupport(t), Options{Now: testNow})
	require.True(t, apierrors.IsUnauthorized(err), err)
}
