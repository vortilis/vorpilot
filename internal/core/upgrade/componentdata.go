// componentdata.go: what the projects of third-party components declare about
// the Kubernetes minors their versions support, read by hand from each
// project's page (source) on the day it was checked — few publish it in a form
// a program could read. A table maps ranges of a component's versions to the
// minors declared for each; where a project says outright that a range does
// not work from some minor on, the range says so and where. Most projects
// only say what they test, so a minor outside the declared ones is a Warning
// (it may work); only such a statement is a Blocker. The minor the tables were
// last reviewed for is held to APIDataMinor by a test (componentDataReviewed
// in componentdata_test.go): moving to a newer k8s.io/api means reading these
// pages again.
//
// cluster-autoscaler has no table: its minor follows the control plane's
// (evaluate_thirdparty.go). ingress-nginx, besides its table, is retired: a
// finding of its own.
package upgrade

import (
	"fmt"
	"strings"
)

// compatRange is a range of a component's versions — from since up to the
// next range's since — and what its project declares for it.
type compatRange struct {
	// since is the range's first version: "1.17" for 1.17.0, or "1.0.5".
	since string
	// min and max are the Kubernetes minors declared for the range; a zero
	// max: no upper bound ("1.22+").
	min, max Minor
	// breaks: the project says the range does not work from this minor on, as
	// statement puts it. Zero when it says nothing of the kind.
	breaks    Minor
	statement string

	from addonVersion // since, parsed
}

// compatTable is one component's declared compatibility.
type compatTable struct {
	source  string
	checked string // YYYY-MM-DD
	ranges  []compatRange
	// openEnded: the newest range covers every later version ("v2.5.0+");
	// otherwise only its own x.y, and a later one is newer than the data.
	openEnded bool
}

// retirement is a project that has stopped: no releases, no security fixes.
type retirement struct {
	detail string
	action string
	source string
}

// clusterAutoscaler is the component whose minor follows the control plane's.
const clusterAutoscaler = "cluster-autoscaler"

// clusterAutoscalerData: the newest cluster-autoscaler minor released, for a
// target with no release yet — read from the project's releases
// (cluster-autoscaler-1.37.0); the README's table lags behind them.
var clusterAutoscalerData = struct {
	source  string
	checked string
	newest  Minor
}{
	source:  "https://github.com/kubernetes/autoscaler/tree/master/cluster-autoscaler#releases",
	checked: "2026-12-14",
	newest:  k8s(37),
}

// k8s is Kubernetes 1.minor.
func k8s(minor int) Minor { return Minor{Major: 1, Minor: minor} }

// declared is a range declaring min to max.
func declared(since string, minor, maxMinor int) compatRange {
	return compatRange{since: since, min: k8s(minor), max: k8s(maxMinor)}
}

// declaredFrom is a range declaring min and every later minor.
func declaredFrom(since string, minor int) compatRange {
	return compatRange{since: since, min: k8s(minor)}
}

// The tables. Ranges are oldest first.
var (
	// The page's matrix is generated from hack/docs/compatibilitymatrix_gen/
	// compatibility.yaml, which keeps every release: 1.0.5 added 1.31 to 1.0.
	karpenterCompat = compatTable{
		source: "https://karpenter.sh/docs/upgrading/compatibility/", checked: "2026-12-14",
		ranges: []compatRange{
			declared("0.21", 21, 24), declared("0.25", 21, 25), declared("0.28", 23, 27), declared("0.31", 23, 28),
			declared("0.34", 23, 29), declared("0.37", 23, 30), declared("1.0", 25, 30), declared("1.0.5", 25, 31),
			declared("1.2", 25, 32), declared("1.5", 26, 33), declared("1.6", 26, 34), declared("1.9", 26, 35),
			declared("1.13", 26, 36), declared("1.15", 26, 37),
		},
	}
	// "Tested" windows.
	kedaCompat = compatTable{
		source: "https://keda.sh/docs/2.21/operate/cluster/#kubernetes-compatibility", checked: "2026-12-14",
		ranges: []compatRange{
			declared("2.7", 17, 25), declared("2.9", 23, 25), declared("2.10", 24, 26), declared("2.11", 25, 27),
			declared("2.12", 26, 28), declared("2.13", 27, 29), declared("2.15", 28, 30), declared("2.16", 29, 31),
			declared("2.17", 30, 32), declared("2.18", 31, 33), declared("2.19", 32, 34), declared("2.20", 33, 35),
			declared("2.21", 34, 36),
		},
	}
	// "Supported Kubernetes version": 1.31+ and the like, no upper bound but
	// for 0.3.
	metricsServerCompat = compatTable{
		source: "https://github.com/kubernetes-sigs/metrics-server#compatibility-matrix", checked: "2026-12-14",
		ranges: []compatRange{
			declared("0.3", 8, 21), declaredFrom("0.4", 8), declaredFrom("0.6", 25), declaredFrom("0.7", 27),
			declaredFrom("0.8", 31), declaredFrom("0.9", 34),
		},
	}
	// "v2.5.0+ requires Kubernetes 1.22+"; v3.x release notes say the same.
	awsLBCCompat = compatTable{
		source:    "https://kubernetes-sigs.github.io/aws-load-balancer-controller/latest/deploy/installation/#supported-kubernetes-versions",
		checked:   "2026-12-14",
		ranges:    []compatRange{declared("2.0", 15, 21), declared("2.2", 16, 21), declaredFrom("2.4", 19), declaredFrom("2.5", 22)},
		openEnded: true,
	}
	// The table lists some patches of the older lines (v1.6.4, v1.8.4): taken
	// for the whole line. v1.15 is the last release.
	ingressNginxCompat = compatTable{
		source: "https://github.com/kubernetes/ingress-nginx#supported-versions-table", checked: "2026-12-14",
		ranges: []compatRange{
			declared("1.3", 20, 24), declared("1.4", 22, 25), declared("1.5", 23, 25), declared("1.6", 23, 26),
			declared("1.7", 24, 27), declared("1.9", 25, 28), declared("1.9.6", 25, 29), declared("1.10", 26, 29),
			declared("1.10.1", 26, 30), declared("1.12", 28, 32), declared("1.13", 29, 33), declared("1.14", 30, 34),
			declared("1.15", 31, 35),
		},
	}
	ingressNginxRetired = retirement{
		detail: "The project stopped in March 2026: no further releases, bug fixes or security fixes. Installations keep working.",
		action: "Plan a move to a Gateway API implementation or another Ingress controller.",
		source: "https://kubernetes.io/blog/2025/11/11/ingress-nginx-retirement/",
	}
	// The table marks ranges as not working on some minors. Only 0.9's mark is
	// a break: it reads Ingresses through extensions/v1beta1, which 1.22
	// removed. 0.10 to 0.17 read Endpoints, which 1.33 deprecates but still
	// serves: past 1.32 they are merely not declared.
	externalDNSCompat = compatTable{
		source: "https://github.com/kubernetes-sigs/external-dns#kubernetes-version-compatibility", checked: "2026-12-14",
		ranges: []compatRange{
			{since: "0.0", max: k8s(21), breaks: k8s(22),
				statement: "The project's compatibility table marks ExternalDNS 0.9 and older as not working on Kubernetes 1.22 and later: they read Ingresses through extensions/v1beta1, which 1.22 removed."},
			declared("0.10", 19, 32),
			declaredFrom("0.18", 21),
		},
		openEnded: true,
	}
	// "e2e tested and guaranteed to be compatible"; each branch's own page.
	ciliumCompat = compatTable{
		source: "https://docs.cilium.io/en/stable/network/kubernetes/compatibility/", checked: "2026-12-14",
		ranges: []compatRange{
			declared("1.13", 16, 26), declared("1.14", 19, 27), declared("1.15", 26, 29), declared("1.16", 27, 30),
			declared("1.17", 29, 32), declared("1.18", 30, 33), declared("1.19", 32, 35), declared("1.20", 33, 36),
		},
	}
	// "We test Calico against the following Kubernetes versions"; the pages of
	// 3.25 to 3.30 are in the docs repository's history.
	calicoCompat = compatTable{
		source: "https://docs.tigera.io/calico/latest/getting-started/kubernetes/requirements#supported-versions", checked: "2026-12-14",
		ranges: []compatRange{
			declared("3.25", 23, 28), declared("3.26", 24, 28), declared("3.27", 27, 29), declared("3.28", 27, 30),
			declared("3.29", 29, 32), declared("3.30", 31, 35), declared("3.31", 32, 35), declared("3.32", 34, 36),
			declared("3.33", 35, 37),
		},
	}
	// "Supported Kubernetes Versions" (data/compatibility/supportStatus.yml).
	istioCompat = compatTable{
		source: "https://istio.io/latest/docs/releases/supported-releases/#support-status-of-istio-releases", checked: "2026-12-14",
		ranges: []compatRange{
			declared("1.14", 21, 24), declared("1.15", 22, 25), declared("1.17", 23, 26), declared("1.18", 24, 27),
			declared("1.19", 25, 28), declared("1.20", 25, 29), declared("1.21", 26, 29), declared("1.22", 27, 30),
			declared("1.24", 28, 31), declared("1.25", 29, 32), declared("1.26", 29, 33), declared("1.28", 30, 34),
			declared("1.29", 31, 35), declared("1.30", 32, 36), declared("1.31", 32, 37), declared("1.32", 33, 37),
		},
	}
	// "Supported Kubernetes versions", current and past releases.
	certManagerCompat = compatTable{
		source: "https://cert-manager.io/docs/releases/", checked: "2026-12-14",
		ranges: []compatRange{
			declared("1.0", 11, 21), declared("1.2", 16, 21), declared("1.5", 16, 22), declared("1.6", 17, 22),
			declared("1.7", 18, 23), declared("1.8", 19, 24), declared("1.9", 20, 24), declared("1.10", 20, 26),
			declared("1.11", 21, 27), declared("1.12", 22, 32), declared("1.13", 21, 27), declared("1.14", 24, 31),
			declared("1.15", 25, 32), declared("1.17", 29, 33), declared("1.19", 31, 35), declared("1.20", 32, 35),
			declared("1.21", 33, 36),
		},
	}
	// The page shows the current release; past ones are in its history and
	// the former compatibility matrix.
	kyvernoCompat = compatTable{
		source: "https://kyverno.io/docs/installation/releases/", checked: "2026-12-14",
		ranges: []compatRange{
			declared("1.8", 23, 25), declared("1.9", 24, 26), declared("1.11", 25, 28), declared("1.12", 26, 29),
			declared("1.13", 28, 31), declared("1.14", 29, 32), declared("1.15", 30, 33), declared("1.16", 31, 34),
			declared("1.17", 32, 35), declared("1.18", 33, 35), declared("1.19", 33, 36), declared("1.20", 34, 37),
		},
	}
	// No table: the project assumes its supported releases (the newest two)
	// compatible with the Kubernetes minors supported meanwhile. Each range
	// is the minors upstream supported between its release and the release
	// two minors later (or the day checked).
	gatekeeperCompat = compatTable{
		source:  "https://github.com/open-policy-agent/gatekeeper/blob/master/docs/Release_Management.md#supported-kubernetes-versions",
		checked: "2026-12-14",
		ranges: []compatRange{
			declared("3.14", 26, 30), declared("3.15", 26, 31), declared("3.16", 27, 32), declared("3.17", 28, 32),
			declared("3.18", 29, 33), declared("3.19", 30, 34), declared("3.20", 31, 35), declared("3.21", 32, 36),
			declared("3.22", 33, 37), declared("3.23", 34, 37), declared("3.24", 35, 37),
		},
	}
	// "Tested versions", each release branch's own table.
	argoCDCompat = compatTable{
		source: "https://argo-cd.readthedocs.io/en/stable/operator-manual/tested-kubernetes-versions/", checked: "2026-12-14",
		ranges: []compatRange{
			declared("2.6", 22, 24), declared("2.7", 23, 26), declared("2.8", 24, 27), declared("2.9", 25, 28),
			declared("2.11", 25, 29), declared("2.12", 26, 29), declared("2.13", 27, 30), declared("2.14", 28, 31),
			declared("3.0", 29, 32), declared("3.1", 31, 34), declared("3.3", 32, 35), declared("3.5", 33, 36),
			declared("3.6", 34, 37),
		},
	}
	// Requirements only ("requires Kubernetes >= v1.25.0"); beyond them it
	// follows client-go's compatibility.
	prometheusOperatorCompat = compatTable{
		source:    "https://prometheus-operator.dev/docs/getting-started/compatibility/",
		checked:   "2026-12-14",
		ranges:    []compatRange{declaredFrom("0.0", 16), declaredFrom("0.84", 25)},
		openEnded: true,
	}
)

// compatTables are every table, for their parsing and dates.
var compatTables = []*compatTable{
	&karpenterCompat, &kedaCompat, &metricsServerCompat, &awsLBCCompat, &ingressNginxCompat, &externalDNSCompat,
	&ciliumCompat, &calicoCompat, &istioCompat, &certManagerCompat, &kyvernoCompat, &gatekeeperCompat,
	&argoCDCompat, &prometheusOperatorCompat,
}

func init() {
	for _, table := range compatTables {
		if err := table.parse(); err != nil {
			panic(err)
		}
	}
}

// parse reads each range's since.
func (t *compatTable) parse() error {
	for i := range t.ranges {
		from, ok := parseAddonVersion(versionText(t.ranges[i].since))
		if !ok {
			return fmt.Errorf("componentdata: bad version %q in %s", t.ranges[i].since, t.source)
		}
		t.ranges[i].from = from
	}
	return nil
}

// versionText completes "1.17" to "1.17.0".
func versionText(since string) string {
	if strings.Count(since, ".") == 1 {
		return since + ".0"
	}
	return since
}

// componentDataDates are the days the tables and rules were checked.
func componentDataDates() []string {
	dates := []string{clusterAutoscalerData.checked}
	for _, table := range compatTables {
		dates = append(dates, table.checked)
	}
	return dates
}
