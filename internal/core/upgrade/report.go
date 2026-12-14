// report.go: what the check answers — findings per upgrade step (or for the
// cluster as it is), how much of each check could be done, and the support
// dates of the current and target versions. Product text in findings is plain
// English; the UI shows it as is.
package upgrade

import "time"

// Severity of a finding.
type Severity int

const (
	SeverityInfo    Severity = iota + 1 // context
	SeverityWarning                     // a risk, or breaks later
	SeverityBlocker                     // the upgrade fails or something breaks
)

// Timing is when the action of a finding is due.
type Timing string

const (
	TimingNone               Timing = ""
	TimingBeforeControlPlane Timing = "before-control-plane"
	TimingAfterControlPlane  Timing = "after-control-plane"
	TimingBeforeNodes        Timing = "before-nodes"
)

// Signal is the evidence an API finding rests on.
type Signal string

const (
	SignalNone          Signal = ""
	SignalMetric        Signal = "metric"         // apiserver_requested_deprecated_apis
	SignalHelm          Signal = "helm"           // a release's current manifest
	SignalManagedFields Signal = "managed-fields" // a manager's last write
	SignalLastApplied   Signal = "last-applied"   // kubectl's last-applied annotation
)

// CheckID names a check; stable, the UI keys on it.
type CheckID string

const (
	CheckSupport      CheckID = "support"
	CheckNodeVersions CheckID = "node-versions"
	CheckKubeProxy    CheckID = "kube-proxy"
	// CheckRemovedAPIs is one finding per built-in API version the path
	// removes that something still uses, with every trace of the use.
	CheckRemovedAPIs CheckID = "removed-apis"
	// The sources of those traces, each with its own coverage.
	CheckAPIRequests CheckID = "api-requests"
	CheckAPIWriters  CheckID = "api-writers"
	CheckHelmAPIs    CheckID = "helm-apis"
	// CheckHelmKubeVersion: charts whose kubeVersion refuses a target.
	CheckHelmKubeVersion CheckID = "helm-kube-version"
	// CheckAddonAPIs: deprecated versions of custom resources — the add-on's
	// to remove, not the upgrade's.
	CheckAddonAPIs    CheckID = "addon-apis"
	CheckDrainPDB     CheckID = "drain-pdb"
	CheckDrainPods    CheckID = "drain-pods"
	CheckDrainVolumes CheckID = "drain-local-volumes"
	// Behaviour a newer kubelet or platform changes, decided by what the nodes
	// run (noderules.go): the container runtime, the cgroup version, the OS
	// image; and kube-proxy's mode.
	CheckNodeRuntime   CheckID = "node-runtime"
	CheckNodeCgroup    CheckID = "node-cgroup"
	CheckNodeOS        CheckID = "node-os"
	CheckKubeProxyMode CheckID = "kube-proxy-mode"
	// CheckVolumePlugins: volumes of in-tree plugins Kubernetes removed
	// (volumeplugins.go).
	CheckVolumePlugins CheckID = "volume-plugins"
	// CheckComponents: the components the check recognises and their versions
	// against each target (components.go): EKS add-ons, and third-party
	// components by their projects' compatibility (componentdata.go).
	CheckComponents CheckID = "components"
	// CheckUnservedBackends: webhooks, aggregated APIs and CRD conversions
	// nothing serves (evaluate_unserved.go).
	CheckUnservedBackends CheckID = "unserved-backends"
)

// CoverageState is how much of a check was done.
type CoverageState string

const (
	CoverageChecked       CoverageState = "checked"
	CoveragePartial       CoverageState = "partial"
	CoverageNoAccess      CoverageState = "no-access"
	CoverageNoData        CoverageState = "no-data"
	CoverageNotApplicable CoverageState = "not-applicable"
	CoverageFailed        CoverageState = "failed"
)

// Coverage of one check.
type Coverage struct {
	Check CheckID
	State CoverageState
	Note  string
	// Scanned of Total objects, when the check counts them (0/0 otherwise).
	Scanned int
	Total   int
}

// ObjectRef is an object a finding names. ResourceType is Scout's resource
// key ("pods", "flowcontrol.apiserver.k8s.io.flowschemas") so the UI links it;
// "" when the cluster does not serve the kind.
type ObjectRef struct {
	Kind         string
	ResourceType string
	Namespace    string
	Name         string
}

// maxObjects bounds the objects one finding lists; the rest are counted.
const maxObjects = 50

// Finding is one thing the upgrade would break or put at risk.
type Finding struct {
	Check    CheckID
	Severity Severity
	// Step is the minor the finding's step upgrades to; zero for a finding about
	// the cluster as it is, whatever the target.
	Step   Minor
	Title  string
	Detail string
	Action string
	// Evidence lists what was seen, one plain sentence each: requests by verb,
	// who wrote through a version, which releases declare it, who installed it.
	Evidence    []string
	Timing      Timing
	Signal      Signal
	LastSeen    time.Time
	Objects     []ObjectRef
	MoreObjects int
}

// addObject lists ref, or counts it past maxObjects.
func (f *Finding) addObject(ref ObjectRef) {
	if len(f.Objects) < maxObjects {
		f.Objects = append(f.Objects, ref)
		return
	}
	f.MoreObjects++
}

// StepInfo is one step of the path.
type StepInfo struct {
	Step
	// Available: the platform offers the target minor, by the support data.
	Available bool
	// NoAPIData: the API lifecycle table does not cover this step.
	NoAPIData bool
}

// SupportInfo is the support of one minor on the cluster's platform.
type SupportInfo struct {
	Minor    Minor
	Product  string // the product's title ("Amazon EKS")
	Listed   bool   // the data knows the minor
	Released time.Time
	Phases   []SupportPhase
}

// SupportPhase is one support phase and when it ends (zero: unknown).
type SupportPhase struct {
	Name string
	End  time.Time
}

// InstallKind is how a component was installed.
type InstallKind string

const (
	InstallAddon InstallKind = "addon" // an EKS add-on EKS manages
	InstallHelm  InstallKind = "helm"
	InstallSelf  InstallKind = "self" // by hand or by a tool the check does not tell
)

// ComponentStatus is how a component fares on a step.
type ComponentStatus string

const (
	ComponentOK     ComponentStatus = "ok"
	ComponentUpdate ComponentStatus = "update" // runs, but is to follow the control plane
	// ComponentIncompatible: the data says it does not run there (EKS lists no
	// such version, or the project says it does not work).
	ComponentIncompatible ComponentStatus = "incompatible"
	// ComponentNotDeclared: the project does not declare the target among the
	// versions it supports; it may work, untested.
	ComponentNotDeclared ComponentStatus = "not-declared"
	ComponentUnknown     ComponentStatus = "unknown"
)

// Component is a recognised component and how it fares on each step.
type Component struct {
	ID    string
	Title string
	// Version is as its image's tag says, or its chart's appVersion; "" when
	// unknown. VersionNote says why it is unknown, or where it was read from
	// when not the image.
	Version     string
	VersionNote string
	Image       string
	Install     InstallKind
	HelmRelease string // namespace/name, for a Helm install
	Workloads   []ObjectRef
	// Default is the version EKS installs by default on the current minor ("" none).
	Default string
	// Source is the page the compatibility data comes from.
	Source string
	Steps  []ComponentStep
}

// ComponentStep is a component on one step: its status, the version to move
// to and when.
type ComponentStep struct {
	To     Minor
	Status ComponentStatus
	Wanted string
	Timing Timing
}

// Report is the check's answer.
type Report struct {
	Server   ServerVersion
	Platform Platform
	// NotApplicable explains why the check does not apply ("" when it does).
	NotApplicable string
	Steps         []StepInfo
	Findings      []Finding
	Coverage      []Coverage
	// Components are the recognised components, by title.
	Components []Component
	// Support holds the current minor first, then each step's target.
	Support      []SupportInfo
	DataDate     time.Time
	APIDataMinor Minor
	// RulesDate is when the node, kube-proxy and volume rules and the
	// third-party components' compatibility were last checked against their
	// sources: the oldest of their dates.
	RulesDate time.Time
	CheckedAt time.Time
}
