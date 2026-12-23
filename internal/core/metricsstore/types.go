// Package metricsstore reads Cluster Dashboard usage — node CPU, memory and disk,
// PVC fill — from a Prometheus-compatible store found in the cluster itself:
// Prometheus (plain or through the Prometheus Operator),
// VictoriaMetrics single / cluster, Thanos Query, Mimir / Cortex query API.
//
// Everything goes through the cluster's API server — the store through the
// service proxy, the candidates through the core and custom-resource APIs —
// so direct clusters, remote clusters and Desktop share one path.
// Reads use the cluster's base identity (Scout's ServiceAccount, a remote
// cluster's own access identity, the Desktop kubeconfig), never a caller's: one result per
// cluster serves every viewer, and the service filters it per caller.
//
// types.go: the result model shared by the store, the collector and the
// service.
package metricsstore

import "time"

// Kind names the store's query API. It decides the path prefix and how the
// UI names the source; the query language is the same PromQL subset.
type Kind string

const (
	KindPrometheus      Kind = "prometheus"
	KindVictoriaMetrics Kind = "victoriametrics"
	KindThanos          Kind = "thanos"
	KindMimir           Kind = "mimir"
)

// Endpoint addresses a store through the API server's service proxy:
// /api/v1/namespaces/<Namespace>/services/<Scheme>:<Service>:<Port>/proxy<PathPrefix>/api/v1/query.
type Endpoint struct {
	Kind       Kind
	Namespace  string
	Service    string
	Scheme     string // "http" or "https"
	Port       string // the service port, by name or number
	PathPrefix string // "" or "/select/0/prometheus", "/prometheus", a routePrefix; no trailing slash
}

// Family is the metric family node CPU and memory came from.
type Family string

const (
	FamilyNone Family = ""
	// FamilyCAdvisor: the root cgroup of kubelet's cAdvisor endpoint — the
	// same numbers as kubelet's /stats/summary (working set memory).
	FamilyCAdvisor Family = "cadvisor"
	// FamilyNodeExporter: node_exporter — CPU from non-idle time, memory as
	// MemTotal − MemAvailable (not the working set).
	FamilyNodeExporter Family = "node_exporter"
)

// Status is what a result says about the store.
type Status int

const (
	// StatusNone: no usable store; Reason says why.
	StatusNone Status = iota
	// StatusStore: data from Endpoint.
	StatusStore
	// StatusDetecting: a detection is running and took longer than the
	// request may wait; the next request gets its outcome.
	StatusDetecting
)

// Reason codes of a StatusNone result. Stable strings: they travel to the
// client and to /debug/metrics-store.
const (
	ReasonDisabled    = "disabled"    // SCOUT_METRICS_STORE_ENABLED=false
	ReasonNotFound    = "not_found"   // no candidate, or none with node or PVC data
	ReasonForbidden   = "forbidden"   // a candidate exists but the base identity may not reach it
	ReasonUnavailable = "unavailable" // the store or the cluster did not answer
	ReasonError       = "error"       // anything else; Detail has the text
)

// NodeUsage is one node's usage. Each pair is present only when the store
// covers it for this node with fresh samples; the client reads the rest of
// the node from kubelet.
type NodeUsage struct {
	CPUNanoCores uint64
	MemoryBytes  uint64
	HasCPUMemory bool // both CPU and memory present

	FSUsedBytes     uint64
	FSCapacityBytes uint64
	HasFS           bool
}

// PVCUsage is one PersistentVolumeClaim's fill, from kubelet volume stats.
type PVCUsage struct {
	Namespace     string
	Name          string
	UsedBytes     uint64
	CapacityBytes uint64
}

// Result is one collection for a cluster. It is shared by every viewer and
// never mutated after it is published.
type Result struct {
	Status   Status
	Reason   string // StatusNone only
	Detail   string // human-readable detail of Reason; diagnostics only
	Endpoint Endpoint

	// CPUMemoryFamily is the family node CPU and memory came from.
	CPUMemoryFamily Family
	// Nodes holds the nodes covered by at least one pair, by node name.
	Nodes map[string]NodeUsage
	// PVCFamily: the store has kubelet volume stats. False means the client
	// reads every PVC from kubelet.
	PVCFamily bool
	PVCs      []PVCUsage

	CollectedAt time.Time

	// foreignKubelets counts kubelets in the store that are not nodes of this
	// cluster (by a fresh node index): a store holding another cluster without
	// a `cluster` label. Internal: such a result is never used.
	foreignKubelets int

	// nodeMatchers: for each covered node, the label matcher its series
	// resolved by, so a node's history selects the same series.
	nodeMatchers map[string]nodeMatcher
}

// nodeMatcher selects one node's series in each family of a result.
type nodeMatcher struct {
	cpuMem string // e.g. node="worker-1" or instance="10.0.0.5:9100"; "" when not covered
	fs     string
	mount  string // the filesystem's mountpoint
}

// noneResult is a StatusNone result with its reason.
func noneResult(reason, detail string, at time.Time) *Result {
	return &Result{Status: StatusNone, Reason: reason, Detail: detail, CollectedAt: at}
}
