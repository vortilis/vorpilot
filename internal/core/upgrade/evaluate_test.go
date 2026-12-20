// evaluate_test.go drives Evaluate on plain facts: the path and the targets a
// platform does not offer yet, node and kube-proxy skew per platform, API
// findings by evidence (metric and Helm block, writers warn, later removals
// inform), chart constraints in the cluster's version shape, CRDs, drains per
// platform, and coverage of collectors that never ran.
package upgrade

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestEvaluate_PathAndAvailability(t *testing.T) {
	report := Evaluate(testFacts(t, "v1.31.4-eks-a737599", PlatformEKS), testSupport(t), testNow)
	require.Len(t, report.Steps, 6, "1.31 → 1.37")
	last := report.Steps[len(report.Steps)-1]
	require.Equal(t, minor("1.37"), last.To)
	require.False(t, last.Available, "the test data has no EKS 1.37")
	require.True(t, report.Steps[0].Available)
	require.False(t, report.Steps[0].NoAPIData)
	notOut := findings(report, CheckSupport)
	require.NotEmpty(t, notOut)
	require.Len(t, report.Support, 7, "current + six targets")
	require.Equal(t, "Amazon EKS", report.Support[0].Product)
	require.Equal(t, minor("1.37"), APIDataMinor, "the table caps the path")
}

func TestEvaluate_OpenShiftDoesNotApply(t *testing.T) {
	report := Evaluate(testFacts(t, "v1.31.4", PlatformOpenShift), testSupport(t), testNow)
	require.NotEmpty(t, report.NotApplicable)
	require.Empty(t, report.Steps)
	require.Empty(t, report.Findings)
}

func TestEvaluate_NodeSkewOnEKS(t *testing.T) {
	facts := testFacts(t, "v1.31.4-eks-a737599", PlatformEKS)
	facts.Nodes = []NodeFacts{
		{Name: "a", KubeletMinor: minor("1.31"), Pool: "ng-1", PoolKind: PoolManaged},
		{Name: "b", KubeletMinor: minor("1.31"), Pool: "auto", PoolKind: PoolAutoMode},
	}
	report := Evaluate(facts, testSupport(t), testNow)
	byStep := map[string][]Finding{}
	for _, f := range findings(report, CheckNodeVersions) {
		byStep[f.Step.String()] = append(byStep[f.Step.String()], f)
	}
	require.Empty(t, byStep["1.32"], "nodes on the current minor")
	require.Len(t, byStep["1.33"], 1)
	require.Equal(t, SeverityWarning, byStep["1.33"][0].Severity, "AWS asks for matching nodes")
	require.Len(t, byStep["1.33"][0].Objects, 1, "Auto Mode nodes are EKS's to replace")
	require.Equal(t, SeverityBlocker, byStep["1.35"][0].Severity, "1.31 kubelets are outside 1.35's window")
	require.Contains(t, byStep["1.35"][0].Action, "1.32")
}

func TestEvaluate_NodeSkewOnGKEIsTwoMinors(t *testing.T) {
	facts := testFacts(t, "v1.31.4-gke.100", PlatformGKE)
	facts.Nodes = []NodeFacts{{Name: "a", KubeletMinor: minor("1.30"), Pool: "default-pool", PoolKind: PoolManaged}}
	report := Evaluate(facts, testSupport(t), testNow)
	nodes := findings(report, CheckNodeVersions)
	require.NotEmpty(t, nodes)
	require.Equal(t, minor("1.33"), nodes[0].Step, "1.30 nodes are fine at 1.32, out at 1.33")
	require.Equal(t, SeverityBlocker, nodes[0].Severity)
	require.Contains(t, nodes[0].Detail, "default-pool")
}

func TestEvaluate_KubeProxyBlocksItsFirstStepOnly(t *testing.T) {
	facts := testFacts(t, "v1.31.4", PlatformKubernetes)
	facts.KubeProxyDaemonSet = KubeProxyFacts{Found: true, Image: "registry.k8s.io/kube-proxy:v1.28.1", Minor: minor("1.28")}
	report := Evaluate(facts, testSupport(t), testNow)
	proxy := findings(report, CheckKubeProxy)
	require.Len(t, proxy, 1)
	require.Equal(t, minor("1.32"), proxy[0].Step)
	require.Equal(t, SeverityBlocker, proxy[0].Severity)
}

// flowSchemaWriters are flux applying FlowSchemas through v1beta3 and kubectl's
// last-applied configuration naming it.
func flowSchemaWriters(t *testing.T, seen time.Time) []WriterUse {
	entry, ok := lifecycle().lookup(fsV1beta3)
	require.True(t, ok)
	return []WriterUse{
		{Version: entry, Manager: "flux", Operation: "Apply", LastSeen: seen, Count: 3, Objects: []ObjectRef{{Kind: "FlowSchema", Name: "a"}}},
		{Version: entry, Manager: "flowcontrol-ctl", Operation: "Update", Subresource: "status", LastSeen: seen.Add(-time.Hour), Count: 1, Objects: []ObjectRef{{Kind: "FlowSchema", Name: "a"}}},
		{Version: entry, LastApplied: true, Count: 1, Objects: []ObjectRef{{Kind: "FlowSchema", Name: "b"}}},
	}
}

func TestEvaluate_RemovedAPIIsOneFindingWithEveryTrace(t *testing.T) {
	facts := testFacts(t, "v1.31.4", PlatformKubernetes)
	seen := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	facts.Requests = []DeprecatedRequest{
		{Group: "flowcontrol.apiserver.k8s.io", Version: "v1beta3", Resource: "flowschemas", RemovedIn: minor("1.32"),
			Verbs: map[string]int64{"WATCH": 1204, "LIST": 12}},
		{Group: "flowcontrol.apiserver.k8s.io", Version: "v1beta3", Resource: "flowschemas", Subresource: "status", RemovedIn: minor("1.32"),
			Verbs: map[string]int64{"PATCH": 3}},
	}
	facts.Writers = flowSchemaWriters(t, seen)
	facts.Helm = []HelmReleaseFacts{{Namespace: "apps", Name: "web", Revision: 4, Kinds: []HelmKind{{GVK: fsV1beta3, Objects: []HelmObject{{Name: "a"}}}}}}
	report := Evaluate(facts, testSupport(t), testNow)

	removed := findings(report, CheckRemovedAPIs)
	require.Len(t, removed, 1, "one finding per version, every trace inside")
	f := removed[0]
	require.Equal(t, SeverityBlocker, f.Severity)
	require.Equal(t, minor("1.32"), f.Step)
	require.Equal(t, "FlowSchema flowcontrol.apiserver.k8s.io/v1beta3 is removed in 1.32", f.Title)
	require.Equal(t, SignalMetric, f.Signal)
	require.Equal(t, seen, f.LastSeen)
	require.Equal(t, []string{
		"Requests since the API server started: WATCH 1204, LIST 12, PATCH (status) 3.",
		"Written by flux (Apply), last on 2026-11-01 10:00 UTC, 3 objects.",
		"Status written by flowcontrol-ctl (Update), last on 2026-11-01 09:00 UTC, 1 object.",
		"Applied with kubectl as flowcontrol.apiserver.k8s.io/v1beta3: 1 object.",
		"Declared in the manifests of Helm release apps/web (revision 4).",
	}, f.Evidence)
	require.True(t, strings.HasPrefix(f.Action, "Move flux, flowcontrol-ctl, the manifests applied with kubectl and the Helm releases"), f.Action)
	require.Contains(t, f.Action, "to FlowSchema flowcontrol.apiserver.k8s.io/v1.")
	require.Equal(t, 2, f.MoreObjects, "flux wrote 3, one listed")
	require.Len(t, f.Objects, 2, "each object once")
	require.Empty(t, findings(report, CheckHelmAPIs), "a served version is the API finding's, not Helm's")
}

// A controller writes the spec and the status of the same 80 objects: the
// unlisted ones are counted once, not once per writer.
func TestAPIUseCountsOverlappingWritersOnce(t *testing.T) {
	var refs []ObjectRef
	for i := range maxObjects {
		refs = append(refs, ObjectRef{Kind: "FlowSchema", Name: string(rune('a'+i%26)) + string(rune('a'+i/26))})
	}
	use := &apiUse{writers: []WriterUse{
		{Manager: "ctl", Count: 80, Objects: refs},
		{Manager: "ctl", Subresource: "status", Count: 80, Objects: refs},
	}}
	var f Finding
	use.addObjects(&f)
	require.Len(t, f.Objects, maxObjects)
	require.Equal(t, 30, f.MoreObjects)
}

func TestEvaluate_RemovedAPISeverityFollowsTheEvidence(t *testing.T) {
	facts := testFacts(t, "v1.31.4", PlatformKubernetes)
	facts.Writers = flowSchemaWriters(t, testNow)
	report := Evaluate(facts, testSupport(t), testNow)
	f := findings(report, CheckRemovedAPIs)
	require.Len(t, f, 1)
	require.Equal(t, SeverityWarning, f[0].Severity, "writes only: they may still use it")

	facts = testFacts(t, "v1.31.4", PlatformKubernetes)
	facts.Requests = []DeprecatedRequest{{Group: "flowcontrol.apiserver.k8s.io", Version: "v1beta3", Resource: "flowschemas",
		RemovedIn: minor("1.32"), Verbs: map[string]int64{"WATCH": 5}}}
	report = Evaluate(facts, testSupport(t), testNow)
	f = findings(report, CheckRemovedAPIs)
	require.Len(t, f, 1)
	require.Equal(t, SeverityBlocker, f[0].Severity)
	require.Contains(t, f[0].Evidence[1], "Only reads were seen", "reads only point at the audit log")
	require.True(t, strings.HasPrefix(f[0].Action, "Find the client in the API server's audit log"), f[0].Action)

	for name, verbs := range map[string]map[string]int64{"a write": {"WATCH": 5, "PATCH": 1}, "unknown verbs": nil} {
		facts = testFacts(t, "v1.31.4", PlatformKubernetes)
		facts.Requests = []DeprecatedRequest{{Group: "flowcontrol.apiserver.k8s.io", Version: "v1beta3", Resource: "flowschemas",
			RemovedIn: minor("1.32"), Verbs: verbs}}
		f = findings(Evaluate(facts, testSupport(t), testNow), CheckRemovedAPIs)
		require.Len(t, f, 1, name)
		for _, line := range f[0].Evidence {
			require.NotContains(t, line, "Only reads", name)
		}
	}

	facts = testFacts(t, "v1.31.4", PlatformKubernetes)
	facts.Requests = []DeprecatedRequest{
		{Group: "future.k8s.io", Version: "v1beta1", Resource: "things", RemovedIn: minor("1.40")},
		{Version: "v1", Resource: "endpoints"}, // deprecated, no removal: not a finding
	}
	report = Evaluate(facts, testSupport(t), testNow)
	f = findings(report, CheckRemovedAPIs)
	require.Len(t, f, 1)
	require.Equal(t, SeverityInfo, f[0].Severity, "removed past the newest target")
	require.True(t, f[0].Step.IsZero())
	require.Equal(t, "things.future.k8s.io/v1beta1 is removed in 1.40", f[0].Title, "named by its resource when the kind is unknown")

	require.Empty(t, findings(Evaluate(testFacts(t, "v1.31.4", PlatformKubernetes), testSupport(t), testNow), CheckRemovedAPIs),
		"a served version nothing uses is no finding")
}

func TestEvaluate_HelmReleaseUsingGoneKinds(t *testing.T) {
	facts := testFacts(t, "v1.31.4", PlatformKubernetes)
	ingress := schema.GroupVersionKind{Group: "extensions", Version: "v1beta1", Kind: "Ingress"}
	unknown := schema.GroupVersionKind{Group: "broken.example.com", Version: "v1", Kind: "Thing"}
	facts.Served.Failed[unknown.GroupVersion()] = true
	facts.Helm = []HelmReleaseFacts{{
		Namespace: "apps", Name: "web", Revision: 4,
		Kinds: []HelmKind{
			{GVK: ingress, Objects: []HelmObject{{Namespace: "apps", Name: "old"}}, More: 4},
			{GVK: fsV1beta3, Objects: []HelmObject{{Name: "fs"}}},
			{GVK: unknown, Objects: []HelmObject{{Name: "x"}}},
		},
	}}
	report := Evaluate(facts, testSupport(t), testNow)
	helm := findings(report, CheckHelmAPIs)
	require.Len(t, helm, 1)
	require.True(t, helm[0].Step.IsZero(), "already broken, whatever the target")
	require.Equal(t, SeverityBlocker, helm[0].Severity)
	require.Len(t, helm[0].Objects, 2, "a group whose discovery failed is unknown, not gone")
	require.Equal(t, ObjectRef{Kind: "Helm release", ResourceType: HelmReleaseType, Namespace: "apps", Name: "web"}, helm[0].Objects[0],
		"the release comes first, linking to its page")
	require.Equal(t, "old", helm[0].Objects[1].Name)
	require.Equal(t, 4, helm[0].MoreObjects, "the kind's objects past the cap are counted")

	facts.Helm[0].Kinds = facts.Helm[0].Kinds[1:]
	require.Empty(t, findings(Evaluate(facts, testSupport(t), testNow), CheckHelmAPIs), "only served or unknown kinds: no finding")
	removed := findings(report, CheckRemovedAPIs)
	require.Len(t, removed, 1)
	require.Equal(t, "flowcontrol.apiserver.k8s.io.flowschemas", removed[0].Objects[0].ResourceType)
}

func TestEvaluate_ChartKubeVersionInTheClusterShape(t *testing.T) {
	facts := testFacts(t, "v1.31.4-eks-a737599", PlatformEKS)
	facts.Helm = []HelmReleaseFacts{
		{Namespace: "a", Name: "no-prerelease", Chart: "old", ChartVersion: "1.0.0", KubeVersion: ">=1.23.0"},
		{Namespace: "b", Name: "capped", Chart: "capped", ChartVersion: "2.0.0", KubeVersion: ">=1.25.0-0 <1.33.0"},
		{Namespace: "c", Name: "open", Chart: "open", ChartVersion: "3.0.0", KubeVersion: ">=1.25.0-0"},
	}
	report := Evaluate(facts, testSupport(t), testNow)
	charts := findings(report, CheckHelmKubeVersion)
	require.Len(t, charts, 2)
	require.True(t, charts[0].Step.IsZero())
	require.Contains(t, charts[0].Title, "old 1.0.0", "an EKS version is a prerelease to a constraint without -0")
	require.Equal(t, minor("1.33"), charts[1].Step, "<1.33.0 accepts 1.33.0-eks but not a later patch")
	require.Contains(t, charts[1].Title, "capped 2.0.0")
}

func TestEvaluate_AddonAPIsNameTheOwnerAndTheUse(t *testing.T) {
	facts := testFacts(t, "v1.31.4", PlatformKubernetes)
	widget := schema.GroupVersionKind{Group: "example.com", Version: "v1beta1", Kind: "Widget"}
	facts.Served.resources[widget] = servedResource{name: "widgets", verbs: []string{"list"}}
	facts.Served.Kinds[widget] = "example.com.widgets"
	facts.CRDs = []CRDFacts{
		{
			Name: "widgets.example.com", Group: "example.com", Kind: "Widget", Resource: "widgets",
			Owner:          "Helm release kube-system/widget-operator (chart widget-operator-1.2.0)",
			Versions:       []CRDVersionFacts{{Name: "v1beta1", Served: true, Deprecated: true, Warning: "use v1"}, {Name: "v1", Served: true, Storage: true}, {Name: "v1alpha1"}},
			StoredVersions: []string{"v1alpha1", "v1"},
		},
		{
			Name: "gadgets.example.com", Group: "example.com", Kind: "Gadget", Resource: "gadgets",
			Versions: []CRDVersionFacts{{Name: "v1beta1", Served: true, Deprecated: true}, {Name: "v1", Served: true, Storage: true}},
		},
	}
	facts.Requests = []DeprecatedRequest{{Group: "example.com", Version: "v1beta1", Resource: "widgets", Verbs: map[string]int64{"WATCH": 40}}}
	facts.Writers = []WriterUse{{Version: APIVersion{GVK: widget}, Manager: "widget-operator", Operation: "Update", Subresource: "status", Count: 2}}
	report := Evaluate(facts, testSupport(t), testNow)

	addons := map[string]Finding{}
	for _, f := range findings(report, CheckAddonAPIs) {
		require.Equal(t, SeverityInfo, f.Severity, "the add-on's to remove, not the upgrade's")
		require.True(t, f.Step.IsZero())
		addons[f.Title] = f
	}
	require.Len(t, addons, 3)
	used := addons["Widget example.com/v1beta1 is deprecated and still used"]
	require.Equal(t, []string{
		"Installed by Helm release kube-system/widget-operator (chart widget-operator-1.2.0).",
		"Requests since the API server started: WATCH 40.",
		"Status written by widget-operator (Update), 2 objects.",
	}, used.Evidence)
	require.Contains(t, used.Detail, "use v1")
	require.True(t, strings.HasPrefix(used.Action, "Move widget-operator to Widget example.com/v1."), used.Action)
	require.Contains(t, used.Action, "check its release notes")
	unused := addons["Gadget example.com/v1beta1 is deprecated"]
	require.Equal(t, []string{"No request or write through this version was seen since the API server started."}, unused.Evidence)
	require.Contains(t, addons, "widgets.example.com may still store objects as v1alpha1")
	require.Empty(t, findings(report, CheckRemovedAPIs), "a custom resource's version is never the upgrade's removal")
}

// The provider's CRDs: a version nothing uses, and one stored but no longer
// served, are counted, not said; a used one is said, as the upgrade's risk.
func TestEvaluate_AddonAPIsOfTheProvider(t *testing.T) {
	facts := testFacts(t, "v1.35.9-gke.100", PlatformGKE)
	certificates := schema.GroupVersionKind{Group: "networking.gke.io", Version: "v1beta2", Kind: "ManagedCertificate"}
	facts.Served.resources[certificates] = servedResource{name: "managedcertificates", namespaced: true, verbs: []string{"list"}}
	facts.Served.Kinds[certificates] = "networking.gke.io.managedcertificates"
	facts.CRDs = []CRDFacts{
		{Name: "trustconfigs.security.cloud.google.com", Group: "security.cloud.google.com", Kind: "TrustConfig", Provider: true,
			Versions: []CRDVersionFacts{{Name: "v1alpha1", Served: true, Storage: true, Deprecated: true}}, StoredVersions: []string{"v1alpha1"}},
		{Name: "capacityrequests.internal.autoscaling.gke.io", Group: "internal.autoscaling.gke.io", Kind: "CapacityRequest", Provider: true,
			Versions: []CRDVersionFacts{{Name: "v1beta1", Served: true, Storage: true}}, StoredVersions: []string{"v1alpha1", "v1beta1"}},
		{Name: "managedcertificates.networking.gke.io", Group: "networking.gke.io", Kind: "ManagedCertificate", Provider: true,
			Versions: []CRDVersionFacts{{Name: "v1beta2", Served: true, Deprecated: true}, {Name: "v1", Served: true, Storage: true}}},
	}
	facts.Requests = []DeprecatedRequest{{Group: "networking.gke.io", Version: "v1beta2", Resource: "managedcertificates", Verbs: map[string]int64{"PATCH": 2}}}
	report := Evaluate(facts, testSupport(t), testNow)
	addons := findings(report, CheckAddonAPIs)
	require.Len(t, addons, 1, "only the version something uses")
	require.Equal(t, "ManagedCertificate networking.gke.io/v1beta2 is deprecated and still used", addons[0].Title)
	require.Contains(t, addons[0].Detail, "The provider keeps this CRD and updates it with the cluster: an upgrade may remove this version.")
	require.True(t, strings.HasSuffix(addons[0].Action, "Do it before the upgrade: the provider decides when this version goes."), addons[0].Action)
	require.Equal(t, TimingBeforeControlPlane, addons[0].Timing, "the upgrade's risk, not an add-on's own update")
	require.Equal(t, "Left out: 2 versions of CRDs the provider keeps and updates itself, with nothing seen using them.",
		coverageFor(t, report, CheckAddonAPIs).Note)

	facts.RequestsCoverage = Coverage{State: CoverageNoAccess}
	facts.Requests = nil
	report = Evaluate(facts, testSupport(t), testNow)
	require.Empty(t, findings(report, CheckAddonAPIs))
	require.Equal(t, "Left out: 3 versions of CRDs the provider keeps and updates itself, with no write through them seen (requests could not be read).",
		coverageFor(t, report, CheckAddonAPIs).Note, "nothing seen is not said to be nothing")
}

func TestEvaluate_AddonAPIsWithoutTheMetricOrTheCRDs(t *testing.T) {
	gadgets := CRDFacts{Name: "gadgets.example.com", Group: "example.com", Kind: "Gadget", Resource: "gadgets",
		Versions: []CRDVersionFacts{{Name: "v1beta1", Served: true, Deprecated: true}, {Name: "v1", Served: true, Storage: true}}}

	facts := testFacts(t, "v1.31.4", PlatformKubernetes)
	facts.CRDs = []CRDFacts{gadgets}
	facts.RequestsCoverage = Coverage{State: CoverageNoAccess}
	f := findings(Evaluate(facts, testSupport(t), testNow), CheckAddonAPIs)
	require.Len(t, f, 1)
	require.Equal(t, []string{"Requests to it could not be read (see What was checked), and no write through it was found."}, f[0].Evidence,
		"without the metric, nothing seen is not said to be nothing")
	require.NotContains(t, f[0].Action, "Nothing to move")

	facts = testFacts(t, "v1.31.4", PlatformKubernetes)
	facts.CRDsCoverage = Coverage{State: CoverageNoAccess}
	facts.Requests = []DeprecatedRequest{{Group: "example.com", Version: "v1beta1", Resource: "gadgets", Verbs: map[string]int64{"LIST": 3}}}
	f = findings(Evaluate(facts, testSupport(t), testNow), CheckAddonAPIs)
	require.Len(t, f, 1, "requests to an unexplained deprecated version still show")
	require.Equal(t, "gadgets.example.com/v1beta1 is deprecated and still used", f[0].Title)
	require.Contains(t, f[0].Detail, "could not be read")
	require.Contains(t, f[0].Evidence[0], "LIST 3")
}

func TestEvaluate_DrainPerPlatform(t *testing.T) {
	pdbs := []PDBFacts{
		{Namespace: "a", Name: "all-up", ExpectedPods: 2, CurrentHealthy: 2, DesiredHealthy: 2},
		{Namespace: "a", Name: "recovering", ExpectedPods: 3, CurrentHealthy: 1, DesiredHealthy: 2},
		{Namespace: "a", Name: "scaled-to-zero", ExpectedPods: 0},
		{Namespace: "a", Name: "stale", ExpectedPods: 1, DesiredHealthy: 1, Stale: true},
	}
	for platform, want := range map[Platform]Severity{PlatformEKS: SeverityBlocker, PlatformAKS: SeverityBlocker, PlatformGKE: SeverityWarning, PlatformK3s: SeverityBlocker} {
		facts := testFacts(t, "v1.31.4", platform)
		facts.Drain.PDBs = pdbs
		report := Evaluate(facts, testSupport(t), testNow)
		got := map[string]Finding{}
		for _, f := range findings(report, CheckDrainPDB) {
			require.Len(t, f.Objects, 1, platform)
			require.Equal(t, TimingBeforeNodes, f.Timing)
			got[f.Objects[0].Name] = f
		}
		require.Len(t, got, 2, platform)
		require.Equal(t, want, got["all-up"].Severity, platform)
		require.Contains(t, got["all-up"].Title, "never allow", platform)
		require.Equal(t, SeverityWarning, got["recovering"].Severity, platform)
	}
}

func TestEvaluate_DrainPodsAndVolumes(t *testing.T) {
	pod := ObjectRef{Kind: "Pod", ResourceType: "pods", Namespace: "a", Name: "p"}
	drain := DrainFacts{
		MultiPDB: []MultiPDBPod{{Pod: pod, PDBs: []string{"one", "two"}}}, MultiPDBCount: 1,
		Naked: []ObjectRef{pod}, NakedCount: 7,
		DoNotDisrupt: []ObjectRef{pod}, DoNotDisruptCount: 1,
		LocalVolume: []LocalVolumePod{{Pod: pod, PV: "pv-1", Node: "n1"}}, LocalVolumeCount: 1,
		PDBCoverage: Coverage{State: CoverageChecked}, PodsCoverage: Coverage{State: CoverageChecked}, VolumesCoverage: Coverage{State: CoverageChecked},
	}
	facts := testFacts(t, "v1.31.4-eks-a737599", PlatformEKS)
	facts.Drain = drain
	report := Evaluate(facts, testSupport(t), testNow)
	pods := findings(report, CheckDrainPods)
	require.Len(t, pods, 2, "no Karpenter nodes: do-not-disrupt does not matter")
	require.Equal(t, SeverityBlocker, pods[0].Severity)
	require.Contains(t, pods[0].Detail, "a/one, a/two")
	require.Equal(t, 6, pods[1].MoreObjects)
	require.Len(t, findings(report, CheckDrainVolumes), 1, "EKS replaces nodes")

	facts.Nodes = []NodeFacts{{Name: "k", KubeletMinor: minor("1.31"), PoolKind: PoolKarpenter}}
	report = Evaluate(facts, testSupport(t), testNow)
	require.Len(t, findings(report, CheckDrainPods), 3)

	k3s := testFacts(t, "v1.31.4+k3s1", PlatformK3s)
	k3s.Drain = drain
	report = Evaluate(k3s, testSupport(t), testNow)
	require.Empty(t, findings(report, CheckDrainVolumes), "k3s upgrades nodes in place")
}

func TestEvaluate_CoverageOfCollectorsThatNeverRan(t *testing.T) {
	facts := testFacts(t, "v1.31.4", PlatformKubernetes)
	facts.CRDsCoverage = Coverage{}
	facts.HelmCoverage = Coverage{State: CoveragePartial, Note: "Only the first 500 releases."}
	report := Evaluate(facts, testSupport(t), testNow)
	byCheck := map[CheckID]Coverage{}
	for _, c := range report.Coverage {
		byCheck[c.Check] = c
	}
	require.Len(t, report.Coverage, 18)
	require.Len(t, byCheck, 18, "one coverage per check")
	require.Equal(t, CoverageFailed, byCheck[CheckAddonAPIs].State)
	require.Equal(t, CoveragePartial, byCheck[CheckHelmKubeVersion].State, "charts share the Helm read")
	require.Equal(t, CoverageChecked, byCheck[CheckSupport].State)
}

func TestFindingListsAtMostMaxObjects(t *testing.T) {
	var f Finding
	for range maxObjects + 3 {
		f.addObject(ObjectRef{Kind: "Pod", Name: "p"})
	}
	require.Len(t, f.Objects, maxObjects)
	require.Equal(t, 3, f.MoreObjects)
}

func TestBoundFindingsKeepsTheReportSmall(t *testing.T) {
	findings := make([]Finding, maxReportObjects/maxObjects+2)
	for i := range findings {
		findings[i].Severity = SeverityInfo
		for range maxObjects {
			findings[i].addObject(ObjectRef{Kind: "Pod", Name: "p"})
		}
	}
	last := len(findings) - 1
	findings[last].Severity = SeverityBlocker // last in report order, first in the bound's
	findings[0].Evidence = make([]string, maxEvidencePerFinding+5)
	boundFindings(findings)
	listed := 0
	for _, f := range findings {
		listed += len(f.Objects)
	}
	require.Equal(t, maxReportObjects, listed)
	require.Len(t, findings[last].Objects, maxObjects, "a blocker keeps its list before any info")
	require.Len(t, findings[0].Objects, maxObjects, "then the findings in report order")
	require.Empty(t, findings[last-1].Objects)
	require.Equal(t, maxObjects, findings[last-1].MoreObjects, "counted, not lost")
	require.Len(t, findings[0].Evidence, maxEvidencePerFinding)
	require.Equal(t, "And 6 more.", findings[0].Evidence[maxEvidencePerFinding-1])
}

func TestEvaluate_FindingsAreOrdered(t *testing.T) {
	facts := testFacts(t, "v1.31.4", PlatformKubernetes)
	facts.Requests = []DeprecatedRequest{{Group: "flowcontrol.apiserver.k8s.io", Version: "v1beta3", Resource: "flowschemas", RemovedIn: minor("1.32")}}
	facts.Drain.NakedCount = 1
	facts.Drain.Naked = []ObjectRef{{Kind: "Pod", Name: "p"}}
	report := Evaluate(facts, testSupport(t), testNow)
	var lastStep Minor
	for _, f := range report.Findings {
		require.False(t, f.Step.Less(lastStep), "findings by step")
		lastStep = f.Step
	}
	require.True(t, report.Findings[0].Step.IsZero(), "target-free findings first")
}
