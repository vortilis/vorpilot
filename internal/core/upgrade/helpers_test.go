// helpers_test.go: fixtures shared by the package's tests — support data that
// does not move with the embedded file, a fixed clock, and facts of a cluster
// that serves flowcontrol v1beta3 next to v1 (removed in 1.32).
package upgrade

import (
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

var testNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

// testSupportJSON: upstream lists 1.29–1.37, EKS 1.29–1.36 (1.37 not out),
// GKE and AKS 1.30–1.37. EKS 1.31's standard support ended before testNow.
const testSupportJSON = `{
 "date": "2026-12-01",
 "products": {
  "kubernetes": {"title": "Kubernetes", "phases": ["Active support", "Maintenance support"], "releases": [
   {"minor": "1.37", "released": "2026-08-26", "ends": ["2027-08-28", "2027-10-28"]},
   {"minor": "1.36", "released": "2026-04-22", "ends": ["2027-04-28", "2027-06-28"]},
   {"minor": "1.35", "released": "2025-12-17", "ends": ["2026-12-28", "2027-02-28"]},
   {"minor": "1.34", "released": "2025-08-27", "ends": ["2026-08-27", "2026-10-27"]},
   {"minor": "1.33", "released": "2025-04-23", "ends": ["2026-04-28", "2026-06-28"]},
   {"minor": "1.32", "released": "2024-12-11", "ends": ["2025-12-28", "2026-02-28"]},
   {"minor": "1.31", "released": "2024-08-13", "ends": ["2025-08-28", "2025-10-28"]},
   {"minor": "1.30", "released": "2024-04-17", "ends": ["2025-04-28", "2025-06-28"]},
   {"minor": "1.29", "released": "2023-12-13", "ends": ["2024-12-28", "2025-02-28"]}
  ]},
  "amazon-eks": {"title": "Amazon EKS", "phases": ["Standard support", "Extended support"], "releases": [
   {"minor": "1.36", "released": "2026-06-02", "ends": ["2027-08-02", "2028-08-02"]},
   {"minor": "1.35", "released": "2026-01-28", "ends": ["2027-03-27", "2028-03-27"]},
   {"minor": "1.34", "released": "2025-10-06", "ends": ["2026-12-02", "2027-12-02"]},
   {"minor": "1.33", "released": "2025-05-29", "ends": ["2026-07-29", "2027-07-29"]},
   {"minor": "1.32", "released": "2025-01-23", "ends": ["2026-03-23", "2027-03-23"]},
   {"minor": "1.31", "released": "2024-09-26", "ends": ["2025-11-26", "2026-11-26"]},
   {"minor": "1.30", "released": "2024-05-23", "ends": ["2025-07-23", "2026-07-23"]},
   {"minor": "1.29", "released": "2024-01-23", "ends": ["2025-03-23", "2026-03-23"]}
  ]},
  "google-kubernetes-engine": {"title": "GKE", "phases": ["Standard support", "Maintenance support"], "releases": [
   {"minor": "1.37", "released": "2026-10-22", "ends": ["2027-10-31", "2027-12-22"]},
   {"minor": "1.36", "released": "2026-06-09", "ends": ["2027-06-30", "2027-08-09"]},
   {"minor": "1.35", "released": "2026-02-11", "ends": ["2027-02-28", "2027-04-11"]},
   {"minor": "1.34", "released": "2025-11-26", "ends": ["2026-11-30", "2027-01-25"]},
   {"minor": "1.33", "released": "2025-06-26", "ends": ["2026-07-31", "2026-08-26"]},
   {"minor": "1.32", "released": "2025-02-11", "ends": ["2026-02-28", "2026-04-11"]},
   {"minor": "1.31", "released": "2024-10-02", "ends": ["2025-10-31", "2025-12-02"]},
   {"minor": "1.30", "released": "2024-07-02", "ends": ["2025-07-31", "2025-09-30"]}
  ]},
  "azure-kubernetes-service": {"title": "AKS", "phases": ["Standard support", "Long-term support"], "releases": [
   {"minor": "1.37", "released": "2026-10-25", "ends": ["2027-10-31", "2028-10-31"]},
   {"minor": "1.31", "released": "2024-10-01", "ends": ["2025-11-30", null]},
   {"minor": "1.30", "released": "2024-07-01", "ends": ["2025-07-31", "2026-07-31"]}
  ]}
 }
}`

// testAddonsJSON: EKS add-on versions that do not move with the embedded
// file, dated before the support data. CoreDNS v1.8.7 runs on nothing the
// path reaches; EBS CSI v1.48.0-eksbuild.1 has a hole at 1.35 that its next
// build fills; kube-proxy follows a three-minor window.
const testAddonsJSON = `{
 "date": "2026-11-20",
 "addons": {
  "coredns": {
   "defaults": {"1.31": "v1.11.1-eksbuild.3", "1.32": "v1.11.1-eksbuild.3", "1.33": "v1.12.1-eksbuild.2", "1.34": "v1.12.1-eksbuild.2",
                "1.35": "v1.12.1-eksbuild.2", "1.36": "v1.13.1-eksbuild.1", "1.37": "v1.13.1-eksbuild.1"},
   "versions": [
    {"version": "v1.13.1-eksbuild.1", "minors": ["1.33", "1.34", "1.35", "1.36", "1.37"]},
    {"version": "v1.12.1-eksbuild.2", "minors": ["1.31", "1.32", "1.33", "1.34", "1.35"]},
    {"version": "v1.11.1-eksbuild.3", "minors": ["1.29", "1.30", "1.31", "1.32", "1.33", "1.34"]},
    {"version": "v1.8.7-eksbuild.1", "minors": ["1.21", "1.22", "1.23", "1.24", "1.25"]}
   ]
  },
  "kube-proxy": {
   "defaults": {"1.31": "v1.31.2-eksbuild.3", "1.32": "v1.32.0-eksbuild.2", "1.33": "v1.33.0-eksbuild.2", "1.34": "v1.34.0-eksbuild.2",
                "1.35": "v1.35.3-eksbuild.75", "1.36": "v1.36.0-eksbuild.71", "1.37": "v1.37.0-eksbuild.45"},
   "versions": [
    {"version": "v1.37.0-eksbuild.45", "minors": ["1.37"]},
    {"version": "v1.36.0-eksbuild.71", "minors": ["1.36", "1.37"]},
    {"version": "v1.35.3-eksbuild.75", "minors": ["1.35", "1.36", "1.37"]},
    {"version": "v1.34.0-eksbuild.2", "minors": ["1.34", "1.35", "1.36", "1.37"]},
    {"version": "v1.33.0-eksbuild.2", "minors": ["1.33", "1.34", "1.35", "1.36"]},
    {"version": "v1.32.0-eksbuild.2", "minors": ["1.32", "1.33", "1.34", "1.35"]},
    {"version": "v1.31.2-eksbuild.3", "minors": ["1.31", "1.32", "1.33", "1.34"]}
   ]
  },
  "aws-ebs-csi-driver": {
   "defaults": {"1.31": "v1.62.0-eksbuild.1", "1.35": "v1.62.0-eksbuild.1", "1.37": "v1.62.0-eksbuild.1"},
   "versions": [
    {"version": "v1.62.0-eksbuild.1", "minors": ["1.31", "1.32", "1.33", "1.34", "1.35", "1.36", "1.37"]},
    {"version": "v1.48.0-eksbuild.2", "minors": ["1.31", "1.32", "1.33", "1.34", "1.35"]},
    {"version": "v1.48.0-eksbuild.1", "minors": ["1.31", "1.32", "1.33", "1.34"]},
    {"version": "v1.40.0-eksbuild.1", "minors": ["1.31", "1.32", "1.33", "1.34", "1.35", "1.36"]}
   ]
  },
  "vpc-cni": {
   "defaults": {"1.31": "v1.20.2-eksbuild.1", "1.37": "v1.20.2-eksbuild.1"},
   "versions": [
    {"version": "v1.20.2-eksbuild.1", "minors": ["1.30", "1.31", "1.32", "1.33", "1.34", "1.35", "1.36", "1.37"]},
    {"version": "v1.17.1-eksbuild.1", "minors": ["1.29", "1.30", "1.31", "1.32", "1.33"]}
   ]
  },
  "aws-efs-csi-driver": {
   "defaults": {"1.37": "v3.0.1-eksbuild.1"},
   "versions": [
    {"version": "v3.0.1-eksbuild.1", "minors": ["1.31", "1.32", "1.33", "1.34", "1.35", "1.36", "1.37"]},
    {"version": "v2.1.0-eksbuild.1", "minors": ["1.29", "1.30", "1.31", "1.32", "1.33"]}
   ]
  }
 }
}`

func testSupport(t *testing.T) *SupportData {
	t.Helper()
	support, err := parseSupport([]byte(testSupportJSON))
	if err != nil {
		t.Fatal(err)
	}
	if support.EKSAddons, err = parseAddonData([]byte(testAddonsJSON)); err != nil {
		t.Fatal(err)
	}
	return support
}

var (
	fsV1beta3 = schema.GroupVersionKind{Group: "flowcontrol.apiserver.k8s.io", Version: "v1beta3", Kind: "FlowSchema"}
	fsV1      = schema.GroupVersionKind{Group: "flowcontrol.apiserver.k8s.io", Version: "v1", Kind: "FlowSchema"}
	podV1     = schema.GroupVersionKind{Version: "v1", Kind: "Pod"}
)

// testServed serves flowcontrol v1beta3 and v1 (v1 preferred), pods, PDBs.
func testServed() ServedAPIs {
	served := ServedAPIs{
		Groups:    map[string]bool{"": true, "flowcontrol.apiserver.k8s.io": true, "policy": true},
		Kinds:     map[schema.GroupVersionKind]string{},
		Preferred: map[string]string{"": "v1", "flowcontrol.apiserver.k8s.io": "v1", "policy": "v1"},
		Failed:    map[schema.GroupVersion]bool{},
		resources: map[schema.GroupVersionKind]servedResource{},
	}
	add := func(gvk schema.GroupVersionKind, resource string, namespaced bool) {
		served.Kinds[gvk] = resourceKey(gvk.Group, resource)
		served.resources[gvk] = servedResource{name: resource, namespaced: namespaced, verbs: []string{"get", "list", "watch"}}
	}
	add(fsV1beta3, "flowschemas", false)
	add(fsV1, "flowschemas", false)
	add(podV1, "pods", true)
	add(pdbGVK, "poddisruptionbudgets", true)
	return served
}

// testFacts is a cluster at git on platform with every collector done.
func testFacts(t *testing.T, git string, platform Platform) *Facts {
	t.Helper()
	server, err := ParseServerVersion(git)
	if err != nil {
		t.Fatal(err)
	}
	checked := Coverage{State: CoverageChecked}
	return &Facts{
		Server: server, Platform: platform, Served: testServed(),
		NodesCoverage: checked, KubeProxyCoverage: checked, KubeProxyModeCoverage: checked, CgroupsCoverage: checked, BackendsCoverage: checked,
		RequestsCoverage: checked, WritersCoverage: checked, HelmCoverage: checked, CRDsCoverage: checked, ComponentsCoverage: checked,
		Volumes:         VolumeFacts{InTree: map[string]*InTreeUse{}, Drivers: map[string]bool{}, DriversRead: true, PVsRead: true},
		VolumesCoverage: checked,
		Drain:           DrainFacts{PDBCoverage: checked, PodsCoverage: checked, VolumesCoverage: checked},
	}
}

// linuxNode is a Ready Linux node of pool (kind) on kubelet, osImage and
// runtime.
func linuxNode(name, pool string, kind PoolKind, kubelet, osImage, runtime string) NodeFacts {
	node := NodeFacts{
		Name: name, Pool: pool, PoolKind: kind, Kubelet: kubelet, OSImage: osImage, Runtime: runtime,
		KernelVersion: "6.1.0", OS: osLinux, Arch: "amd64", Ready: true,
	}
	node.KubeletMinor, _ = MinorOfTag(kubelet)
	return node
}

// findings returns the findings of a check.
func findings(report *Report, check CheckID) []Finding {
	var out []Finding
	for _, finding := range report.Findings {
		if finding.Check == check {
			out = append(out, finding)
		}
	}
	return out
}

func minor(text string) Minor {
	m, ok := ParseMinor(text)
	if !ok {
		panic("bad minor " + text)
	}
	return m
}
