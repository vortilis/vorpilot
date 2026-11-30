// detect.go — finding the store of a cluster.
//
// Candidates come, in this order, from:
//  1. the operators' custom resources — Prometheus (service prometheus-operated,
//     its routePrefix), VMSingle (vmsingle-<name>), VMCluster (vmselect-<name>,
//     /select/0/prometheus);
//  2. Services by one server-side label selector per kind —
//     operated-prometheus=true (the Prometheus Operator's governing service,
//     which kube-prometheus-stack installs), the common app.kubernetes.io/name
//     values of the plain charts, the Mimir / Cortex query frontend.
//
// A candidate counts only after a real collection from it: labels and ports
// say where a store may be, the answer says whether it has node or PVC data
// of THIS cluster's nodes. Several usable candidates (a cluster store and an
// application store, say) are ranked by the cluster nodes they cover. A store
// whose series name several clusters is left out (holdsSeveralClusters).
//
// Failures of the listing itself are told apart (review m2): a refusal, an
// outage, or — the only signal for the cluster sign-in — a 401 from the API
// server on these list calls.
package metricsstore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// customSources: the operator resources that name a store. The port is not
// named here: operators name it differently across versions (the Prometheus
// Operator's governing service has "web" or "http-web"), so it is read from
// the Service itself (customEndpoints).
var customSources = []struct {
	path     string
	endpoint func(customItem) Endpoint
}{
	{"/apis/monitoring.coreos.com/v1/prometheuses", func(item customItem) Endpoint {
		return Endpoint{Kind: KindPrometheus, Namespace: item.Namespace, Service: "prometheus-operated",
			PathPrefix: normalizePrefix(item.RoutePrefix)}
	}},
	{"/apis/operator.victoriametrics.com/v1beta1/vmsingles", func(item customItem) Endpoint {
		return Endpoint{Kind: KindVictoriaMetrics, Namespace: item.Namespace, Service: "vmsingle-" + item.Name}
	}},
	{"/apis/operator.victoriametrics.com/v1beta1/vmclusters", func(item customItem) Endpoint {
		return Endpoint{Kind: KindVictoriaMetrics, Namespace: item.Namespace, Service: "vmselect-" + item.Name,
			PathPrefix: "/select/0/prometheus"}
	}},
}

// serviceSources: one server-side selector each.
var serviceSources = []struct {
	selector string
	kind     func(*corev1.Service) (Kind, string)
}{
	{"operated-prometheus=true", func(*corev1.Service) (Kind, string) { return KindPrometheus, "" }},
	{"app.kubernetes.io/name in (prometheus,victoria-metrics-single,vmsingle,vmselect,thanos-query)", kindByNameLabel},
	{"app.kubernetes.io/name in (mimir,cortex),app.kubernetes.io/component=query-frontend",
		func(*corev1.Service) (Kind, string) { return KindMimir, "/prometheus" }},
}

func kindByNameLabel(service *corev1.Service) (Kind, string) {
	switch service.Labels["app.kubernetes.io/name"] {
	case "vmselect":
		return KindVictoriaMetrics, "/select/0/prometheus"
	case "victoria-metrics-single", "vmsingle":
		return KindVictoriaMetrics, ""
	case "thanos-query":
		return KindThanos, ""
	default:
		return KindPrometheus, ""
	}
}

// servicePortNames: the query API port by name, most specific first.
var servicePortNames = []string{"http-web", "web", "http", "http-metrics"}

// listProblems is what went wrong while listing candidates.
type listProblems struct {
	forbidden   bool  // a source refused by RBAC
	unavailable bool  // a source failed otherwise (an API or tunnel outage)
	unauthErr   error // the API server refused the base credential itself (401)
}

// note classifies one failed list. Only these calls — the cluster's own API,
// never the store behind the service proxy — speak for the base credential:
// a store's own 401 (no tenant header, basic auth, kube-rbac-proxy) says
// nothing about the cluster sign-in.
func (p *listProblems) note(err error) {
	switch {
	case apierrors.IsUnauthorized(err):
		p.unauthErr = err
	case isForbidden(err):
		p.forbidden = true
	default:
		p.unavailable = true
	}
}

// candidates lists the endpoints worth probing, deduplicated by service: at
// most limit from the operator resources and at most limit from the Service
// selectors, so many team Prometheus resources cannot crowd the cluster's
// store out of the probe.
func candidates(ctx context.Context, cluster Cluster, limit int) ([]Endpoint, listProblems) {
	var problems listProblems
	var endpoints []Endpoint
	seen := make(map[string]bool)
	adder := func() func(Endpoint) {
		added := 0
		return func(endpoint Endpoint) {
			key := endpoint.Namespace + "/" + endpoint.Service
			if seen[key] || added >= limit {
				return
			}
			seen[key] = true
			added++
			endpoints = append(endpoints, endpoint)
		}
	}
	addCustom := adder()
	for _, source := range customSources {
		for _, endpoint := range customEndpoints(ctx, cluster, source.path, source.endpoint, limit, &problems) {
			addCustom(endpoint)
		}
	}
	addService := adder()
	for _, source := range serviceSources {
		services, err := cluster.ListServices(ctx, source.selector, int64(limit))
		if err != nil {
			problems.note(err)
			continue
		}
		for i := range services {
			if endpoint, ok := serviceEndpoint(&services[i], source.kind); ok {
				addService(endpoint)
			}
		}
	}
	return endpoints, problems
}

// customEndpoints resolves the operator resources at path to endpoints, the
// port read from the named Service; a resource whose Service is missing is
// skipped (the operator has not created it yet).
func customEndpoints(ctx context.Context, cluster Cluster, path string, endpointOf func(customItem) Endpoint,
	limit int, problems *listProblems) (endpoints []Endpoint) {
	items, err := cluster.ListCustom(ctx, path, int64(limit))
	if err != nil {
		problems.note(err)
		return nil
	}
	for _, item := range items {
		wanted := endpointOf(item)
		service, err := cluster.GetService(ctx, wanted.Namespace, wanted.Service)
		if err != nil {
			problems.note(err)
			continue
		}
		if service == nil {
			continue
		}
		kindOf := func(*corev1.Service) (Kind, string) { return wanted.Kind, wanted.PathPrefix }
		if endpoint, ok := serviceEndpoint(service, kindOf); ok {
			endpoints = append(endpoints, endpoint)
		}
	}
	return endpoints
}

// serviceEndpoint addresses a candidate Service, or false when it cannot
// serve the query API (ExternalName, no fitting port).
func serviceEndpoint(service *corev1.Service, kindOf func(*corev1.Service) (Kind, string)) (Endpoint, bool) {
	if service.Spec.Type == corev1.ServiceTypeExternalName {
		return Endpoint{}, false
	}
	port, ok := queryPort(service)
	if !ok {
		return Endpoint{}, false
	}
	kind, prefix := kindOf(service)
	return Endpoint{Kind: kind, Namespace: service.Namespace, Service: service.Name,
		Scheme: "http", Port: port, PathPrefix: prefix}, true
}

// queryPort picks the service port of the query API: by name, else the only
// port. A port without a name is addressed by number.
func queryPort(service *corev1.Service) (string, bool) {
	for _, name := range servicePortNames {
		for _, port := range service.Spec.Ports {
			if port.Name == name {
				return name, true
			}
		}
	}
	if len(service.Spec.Ports) == 1 {
		port := service.Spec.Ports[0]
		if port.Name != "" {
			return port.Name, true
		}
		return fmt.Sprint(port.Port), true
	}
	return "", false
}

// normalizePrefix turns a routePrefix into a path prefix: leading slash, no
// trailing one, "" for the root.
func normalizePrefix(prefix string) string {
	prefix = strings.Trim(prefix, "/")
	if prefix == "" {
		return ""
	}
	return "/" + prefix
}

// coverage ranks a collection: nodes with CPU and memory, then nodes with a
// disk, then PVC data. Zero everywhere: nothing usable.
type coverage struct{ cpuMemory, fs, pvc int }

func coverageOf(result *Result) coverage {
	var c coverage
	for _, usage := range result.Nodes {
		if usage.HasCPUMemory {
			c.cpuMemory++
		}
		if usage.HasFS {
			c.fs++
		}
	}
	if result.PVCFamily {
		c.pvc = 1
	}
	return c
}

func (c coverage) usable() bool { return c.cpuMemory > 0 || c.fs > 0 || c.pvc > 0 }

func (c coverage) better(other coverage) bool {
	if c.cpuMemory != other.cpuMemory {
		return c.cpuMemory > other.cpuMemory
	}
	if c.fs != other.fs {
		return c.fs > other.fs
	}
	return c.pvc > other.pvc
}

// clusterLabelValues counts the distinct values of the `cluster` label on
// node-level series (no label counts as one value). Not on `up`: the plain
// charts copy pod and Service labels onto their targets, so one workload
// labelled `cluster: x` would make a single-cluster store look like two.
const clusterLabelValues = `count(count by (cluster) (kubelet_node_name or node_uname_info))`

// holdsSeveralClusters reports a store whose series name more than one
// cluster. Such a store (Thanos, Mimir, a shared VictoriaMetrics) is left
// out: node names and private addresses repeat across clusters, so this
// cluster's nodes and claims cannot be told from another's with certainty.
func holdsSeveralClusters(ctx context.Context, query Querier, endpoint Endpoint) bool {
	samples, err := query.Query(ctx, endpoint, clusterLabelValues)
	return err == nil && len(samples) == 1 && samples[0].Value > 1
}

// detection is the outcome of one detection.
type detection struct {
	result    *Result    // the best collection, or a StatusNone result
	nodes     *nodeIndex // the node index the collections used, rebuilt or not
	unauthErr error      // the API server refused the base credential; reported by the store
}

// detect probes every candidate and keeps the best collection.
// newCollector builds a collector for an endpoint over the given node index.
func detect(ctx context.Context, query Querier, newCollector func(Endpoint, *nodeIndex) *collector,
	cluster Cluster, limit int, nodes *nodeIndex, now time.Time) detection {
	endpoints, problems := candidates(ctx, cluster, limit)
	out := detection{nodes: nodes, unauthErr: problems.unauthErr}
	if len(endpoints) == 0 {
		reason, detail := noCandidateReason(problems)
		out.result = noneResult(reason, detail, now)
		return out
	}
	var best *Result
	var bestCoverage coverage
	var failures []string
	reasons := make(map[string]int)
	for _, endpoint := range endpoints {
		if holdsSeveralClusters(ctx, query, endpoint) {
			reasons[ReasonNotFound]++
			failures = append(failures, describe(endpoint)+": holds several clusters (label cluster), left out")
			continue
		}
		c := newCollector(endpoint, out.nodes)
		result, used, err := c.collect(ctx, FamilyNone)
		out.nodes = used
		if err != nil {
			reasons[reasonOf(err)]++
			failures = append(failures, describe(endpoint)+": "+err.Error())
			continue
		}
		if result.foreignKubelets > 0 {
			reasons[ReasonNotFound]++
			failures = append(failures, describe(endpoint)+": scrapes kubelets of another cluster, left out")
			continue
		}
		if c := coverageOf(result); c.usable() && (best == nil || c.better(bestCoverage)) {
			best, bestCoverage = result, c
		} else if !c.usable() {
			reasons[ReasonNotFound]++
			failures = append(failures, describe(endpoint)+": no node or PVC data")
		}
		if ctx.Err() != nil {
			break
		}
	}
	if best != nil {
		out.result = best
		return out
	}
	out.result = noneResult(pickReason(reasons), strings.Join(failures, "; "), now)
	return out
}

// noCandidateReason explains an empty candidate list (review m2): a cluster
// that could not be listed is not a cluster without a store.
func noCandidateReason(problems listProblems) (string, string) {
	switch {
	case problems.unauthErr != nil:
		return ReasonForbidden, "the cluster refused the credentials: " + problems.unauthErr.Error()
	case problems.unavailable:
		return ReasonUnavailable, "candidates could not be listed (the cluster did not answer)"
	case problems.forbidden:
		return ReasonForbidden, "no store found; some sources could not be listed (permissions)"
	default:
		return ReasonNotFound, "no Prometheus-compatible store found"
	}
}

// pickReason: a store that answered without data says more than one that did
// not answer; a refusal says more than an outage.
func pickReason(reasons map[string]int) string {
	for _, reason := range []string{ReasonNotFound, ReasonForbidden, ReasonUnavailable} {
		if reasons[reason] > 0 {
			return reason
		}
	}
	return ReasonError
}

func reasonOf(err error) string {
	var queryErr *QueryError
	if errors.As(err, &queryErr) {
		return queryErr.Reason
	}
	return ReasonError
}

// describe names an endpoint in diagnostics.
func describe(endpoint Endpoint) string {
	return fmt.Sprintf("%s %s/%s:%s%s", endpoint.Kind, endpoint.Namespace, endpoint.Service, endpoint.Port, endpoint.PathPrefix)
}
