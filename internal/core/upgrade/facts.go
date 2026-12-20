// facts.go: what the collectors read from a cluster, reduced to what the rules
// need — counts and a few sample objects, never whole lists — so a large
// cluster costs the check its pages, not its size. Evaluate reads only these.
package upgrade

import (
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Facts is everything Evaluate judges.
type Facts struct {
	Server   ServerVersion
	Platform Platform
	Served   ServedAPIs

	Nodes         []NodeFacts
	NodesCoverage Coverage

	KubeProxyDaemonSet KubeProxyFacts
	KubeProxyCoverage  Coverage
	// KubeProxyModeCoverage: whether the DaemonSet's proxy mode was read.
	KubeProxyModeCoverage Coverage

	// CgroupsCoverage: how many node groups told their cgroup version (the
	// versions themselves are on the nodes, NodeFacts.Cgroup).
	CgroupsCoverage Coverage

	Volumes         VolumeFacts
	VolumesCoverage Coverage

	Components         []ComponentFacts
	ComponentsCoverage Coverage

	// Unserved are the Services admission webhooks, aggregated APIs and CRD
	// conversions call that nothing serves: gone, selecting no pods, with no
	// pod ready, or that the API server cannot reach (BackendMissing);
	// OutsideBackends counts what is served from outside the cluster (an
	// address, a Service without a selector: the provider's, usually), which
	// is not followed.
	Unserved         []BackendFacts
	OutsideBackends  int
	BackendsCoverage Coverage

	Requests         []DeprecatedRequest
	RequestsCoverage Coverage

	Writers         []WriterUse
	WritersCoverage Coverage

	Helm         []HelmReleaseFacts
	HelmCoverage Coverage

	CRDs         []CRDFacts
	CRDsCoverage Coverage

	Drain DrainFacts
}

// ServedAPIs is what the cluster serves now, every version of every group.
type ServedAPIs struct {
	Groups map[string]bool
	// Kinds maps a served kind to Scout's resource key for it.
	Kinds map[schema.GroupVersionKind]string
	// Preferred is each group's preferred version.
	Preferred map[string]string
	// Failed are group versions whose discovery failed: their kinds are
	// unknown, not gone.
	Failed map[schema.GroupVersion]bool

	// resources holds what the collectors need of each served kind.
	resources map[schema.GroupVersionKind]servedResource
}

// servedResource is a served kind's resource.
type servedResource struct {
	name       string
	namespaced bool
	verbs      []string
}

func (r servedResource) can(verb string) bool {
	for _, v := range r.verbs {
		if v == verb {
			return true
		}
	}
	return false
}

// Serves reports whether gvk is served.
func (s ServedAPIs) Serves(gvk schema.GroupVersionKind) bool {
	_, ok := s.Kinds[gvk]
	return ok
}

// ResourceType is Scout's resource key of gvk, "" when not served.
func (s ServedAPIs) ResourceType(gvk schema.GroupVersionKind) string { return s.Kinds[gvk] }

// servesResource reports whether the cluster serves resource (a plural, its
// subresource aside; "*" any) of group ("*" any) in some version. A group
// whose discovery failed may serve it, so it counts.
func (s ServedAPIs) servesResource(group, resource string) bool {
	if group == "*" {
		return true
	}
	for gv := range s.Failed {
		if gv.Group == group {
			return true
		}
	}
	name, _, _ := strings.Cut(resource, "/")
	if name == "*" {
		return s.Groups[group]
	}
	for gvk, served := range s.resources {
		if gvk.Group == group && served.name == name {
			return true
		}
	}
	return false
}

// KubeProxyFacts is the kube-proxy DaemonSet, when there is one.
type KubeProxyFacts struct {
	Found bool
	Image string
	Minor Minor // zero when the tag tells no version
	// Mode is the proxy mode its flags or configuration set ("ipvs",
	// "iptables", "nftables"); "" when it could not be read.
	Mode string
}

// VolumeFacts is what the in-tree volume rules need: the PersistentVolumes and
// StorageClasses of each removed in-tree plugin, and the CSI drivers the
// cluster has.
type VolumeFacts struct {
	// InTree is keyed by the plugin's PersistentVolume source field
	// ("awsElasticBlockStore").
	InTree map[string]*InTreeUse
	// Drivers are the CSIDriver objects' names; DriversRead is false when they
	// could not be listed (a missing driver is then unknown, not missing).
	Drivers     map[string]bool
	DriversRead bool
	// PVsRead: every PersistentVolume was read, so a plugin with none has
	// none (only StorageClasses).
	PVsRead bool
}

// InTreeUse is the objects of one in-tree plugin, up to maxObjects each.
type InTreeUse struct {
	Volumes      []ObjectRef
	VolumeCount  int
	Classes      []ObjectRef
	ClassCount   int
	Provisioners []string // the StorageClasses' in-tree provisioners seen
	// Default names the cluster's default StorageClass when it is one of
	// these ("" otherwise): claims that name no class get their volume from it.
	Default string
}

// ComponentFacts is a recognised component (components.go): its workloads, and
// the version the tag of its main container's image gives.
type ComponentFacts struct {
	ID string // the rule's id
	// Image is the image the version was read from: the oldest version among
	// the component's workloads, which may run apart during a rollout.
	Image string
	// Version is the tag; "" when the image is named by digest alone.
	Version string
	// FromChart: Version is the Helm chart's appVersion, the image being one
	// no rule knows or its tag no version.
	FromChart   bool
	Install     InstallKind
	HelmRelease string
	Workloads   []ObjectRef
}

// HelmChart is the chart of a Helm release's current revision, by release
// (namespace/name).
type HelmChart struct {
	Name       string
	AppVersion string
}

// BackendKind is what calls a Service.
type BackendKind string

const (
	BackendValidating BackendKind = "validating-webhook"
	BackendMutating   BackendKind = "mutating-webhook"
	BackendAPIService BackendKind = "api-service"
	BackendConversion BackendKind = "conversion"
)

// BackendMissing is why nothing serves a backend.
type BackendMissing string

const (
	MissingNone    BackendMissing = ""
	MissingService BackendMissing = "service" // its Service does not exist
	MissingPods    BackendMissing = "pods"    // its Service selects no pods
	MissingReady   BackendMissing = "ready"   // its Service selects pods, none of them ready
	// MissingUnreachable: the API server's calls to it fail, with no other
	// cause found — an APIService it reports unavailable (its Service healthy,
	// unread or without a selector), a webhook's or conversion's headless
	// Service, or its port with nothing ready behind it.
	MissingUnreachable BackendMissing = "unreachable"
)

// UnavailableAPI is an APIService the API server reports unavailable: the
// condition's reason, and for a reason the check has no words for, its
// message on one line, without addresses.
type UnavailableAPI struct {
	Name    string
	Reason  string
	Message string
}

// BackendFacts is a Service in the cluster that admission webhooks, an
// aggregated API or CRDs' conversion call, of one kind and failure policy.
type BackendFacts struct {
	Kind BackendKind
	// Names are the webhook configurations, the APIServices or the CRDs that
	// call it (up to maxObjects); MoreNames counts the rest.
	Names     []string
	MoreNames int
	Service   string // namespace/name
	// FailClosed: webhooks whose failure policy is Fail — requests they cover
	// fail while nothing serves them.
	FailClosed bool
	// Covers are the resources the webhooks cover that the cluster serves
	// ("pods", "deployments.apps", "clusters.cluster.x-k8s.io"), up to
	// maxObjects; MoreCovered counts the rest. A rule over a resource the
	// cluster no longer serves (its CRD deleted) matches no request.
	Covers      []string
	MoreCovered int
	Missing     BackendMissing
	// Unavailable are the APIServices among Names the API server reports
	// unavailable (up to maxObjects; MoreUnavailable counts the rest).
	Unavailable     []UnavailableAPI
	MoreUnavailable int
	// Unreachable says, for a webhook or conversion the API server cannot
	// reach (MissingUnreachable), why: "the Service is headless".
	Unreachable string
	// Provider: the cloud provider manages these APIServices, so deleting
	// them is no advice.
	Provider bool
}

// ConversionFacts is a CRD whose versions a webhook converts: its Service
// (namespace/name), "" when it calls an address, and the Service port it
// calls (0: the default, 443).
type ConversionFacts struct {
	CRD     string
	Service string
	Port    int32
}

// DeprecatedRequest is one series of apiserver_requested_deprecated_apis.
type DeprecatedRequest struct {
	Group       string
	Version     string
	Resource    string
	Subresource string
	RemovedIn   Minor // zero: no removal announced (deprecated CRD versions)
	// Verbs counts the requests to it by verb (apiserver_request_total, the
	// same API server instance): WATCH and LIST point at a controller, PATCH or
	// CREATE at something that deploys.
	Verbs map[string]int64
}

// WriterUse is a manager that last wrote objects through a version the path
// removes (managedFields), or kubectl's last-applied configuration naming it.
type WriterUse struct {
	Version     APIVersion
	Manager     string // "" for last-applied
	Operation   string
	Subresource string // "status" when the manager writes the status
	LastApplied bool
	LastSeen    time.Time // newest write seen; zero for last-applied
	Count       int
	Objects     []ObjectRef // up to maxObjects
}

// HelmReleaseFacts is a release's current revision — the one `helm upgrade`
// starts from — with only the manifest kinds that matter: those the cluster
// no longer serves, those the lifecycle table lists, and deprecated versions
// of custom resources, sorted by kind.
type HelmReleaseFacts struct {
	Namespace    string
	Name         string
	Revision     int
	Status       string
	Chart        string
	ChartVersion string
	AppVersion   string
	KubeVersion  string
	Kinds        []HelmKind
}

// HelmKind is one kind of a release manifest: up to maxObjects of its objects
// and how many more there are, bounded per kind so a kind that matters is
// never crowded out by another.
type HelmKind struct {
	GVK     schema.GroupVersionKind
	Objects []HelmObject
	More    int
}

// HelmObject is one object of a release manifest.
type HelmObject struct {
	Namespace string
	Name      string
}

// CRDFacts is a CustomResourceDefinition with a deprecated served version or a
// stored version it no longer serves.
type CRDFacts struct {
	Name           string
	Group          string
	Kind           string
	Resource       string // the plural the API serves it under
	Versions       []CRDVersionFacts
	StoredVersions []string
	// Owner names what installed the CRD ("Helm release kube-system/x (chart
	// x-1.2.3)"); "" when its labels and annotations do not say.
	Owner string
	// Provider: the provider installed the CRD and keeps it updated
	// (collect_crds.go).
	Provider bool
}

// CRDVersionFacts is one version of a CRD.
type CRDVersionFacts struct {
	Name       string
	Served     bool
	Storage    bool
	Deprecated bool
	Warning    string
}

// DrainFacts is what decides whether nodes can be drained.
type DrainFacts struct {
	// PDBs are the budgets that allow no disruption now.
	PDBs        []PDBFacts
	PDBCoverage Coverage

	// MultiPDB are pods more than one budget selects: eviction refuses them.
	MultiPDB      []MultiPDBPod
	MultiPDBCount int
	// Naked are running pods no controller owns: a drain deletes them for good.
	Naked      []ObjectRef
	NakedCount int
	// DoNotDisrupt are pods Karpenter will not move (karpenter.sh/do-not-disrupt).
	DoNotDisrupt      []ObjectRef
	DoNotDisruptCount int
	PodsCoverage      Coverage

	// LocalVolume are pods on a volume bound to one node.
	LocalVolume      []LocalVolumePod
	LocalVolumeCount int
	VolumesCoverage  Coverage
}

// PDBFacts is a PodDisruptionBudget's status.
type PDBFacts struct {
	Namespace          string
	Name               string
	ExpectedPods       int32
	CurrentHealthy     int32
	DesiredHealthy     int32
	DisruptionsAllowed int32
	// Stale: the status predates the spec (observedGeneration behind).
	Stale bool
}

// MultiPDBPod is a pod and the budgets that select it.
type MultiPDBPod struct {
	Pod  ObjectRef
	PDBs []string
}

// LocalVolumePod is a pod on a node-bound volume.
type LocalVolumePod struct {
	Pod  ObjectRef
	PV   string
	Node string
}
