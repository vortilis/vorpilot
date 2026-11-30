// nodes.go — which Kubernetes node of THIS cluster a series belongs to.
//
// Stores name nodes differently:
//   - plain prometheus / victoria-metrics-single charts add a `node` label to
//     node_exporter and keep `instance` = node name for kubelet / cAdvisor;
//   - kube-prometheus-stack and victoria-metrics-k8s-stack (ServiceMonitor,
//     VMServiceScrape) give node_exporter only `instance` = IP:9100, kubelet a
//     `node` label;
//   - node_uname_info carries the machine's hostname in `nodename` everywhere,
//     which is not always the node's name: a node registered under its FQDN
//     has the short hostname there.
//
// So the chain is: `node` label → node_uname_info's nodename for the series'
// instance, as a node name, else among the nodes' addresses (the short
// hostname is the node's Hostname address), else by the instance's host →
// instance itself when it is a name (no port) → the instance's host among the
// nodes' addresses.
//
// A store may hold several clusters (Thanos, Mimir, a shared VictoriaMetrics):
// a name found that way is kept only if it is a node of this cluster, from the
// node index the API gives. Without the index (the nodes could not be listed)
// names are taken as they come and address lookups are impossible; detection
// already refuses a store that labels several clusters (detect.go).
package metricsstore

import (
	"net"
)

// nodeIndex is this cluster's nodes, from the API (Cluster.Nodes).
type nodeIndex struct {
	names     map[string]bool
	byAddress map[string]string // InternalIP, ExternalIP, Hostname → node name
}

// nodeResolver resolves series to nodes for one collection.
type nodeResolver struct {
	// unameByInstance: instance label → node_uname_info nodename.
	unameByInstance map[string]string
	// index is nil when the nodes are unknown.
	index *nodeIndex
	// missed is set when a series named a node or an address the index does
	// not know — a node added since the index was built, or another cluster's;
	// the caller may rebuild the index and resolve again.
	missed bool
}

func newNodeResolver(uname []Sample, index *nodeIndex) *nodeResolver {
	resolver := &nodeResolver{unameByInstance: make(map[string]string, len(uname)), index: index}
	for _, sample := range uname {
		if instance, nodename := sample.Labels["instance"], sample.Labels["nodename"]; instance != "" && nodename != "" {
			resolver.unameByInstance[instance] = nodename
		}
	}
	return resolver
}

// resolve returns the node of this cluster a series belongs to, or false.
func (r *nodeResolver) resolve(labels map[string]string) (string, bool) {
	name, ok := r.candidate(labels)
	if !ok {
		return "", false
	}
	if r.index == nil || r.index.names[name] {
		return name, true
	}
	r.missed = true
	return "", false
}

// candidate names the node a series claims, before checking it is ours.
func (r *nodeResolver) candidate(labels map[string]string) (string, bool) {
	if node := labels["node"]; node != "" {
		return node, true
	}
	instance := labels["instance"]
	if instance == "" {
		return "", false
	}
	host, _, err := net.SplitHostPort(instance)
	bareName := err != nil && net.ParseIP(instance) == nil
	if err != nil {
		host = instance
	}
	if nodename := r.unameByInstance[instance]; nodename != "" {
		return r.nodeOfHostname(nodename, host), true
	}
	if bareName {
		return instance, true // kubelet / cAdvisor of the plain charts
	}
	// An IP, or a hostname with a port: look it up among the node addresses.
	if r.index == nil {
		return "", false
	}
	if name := r.index.byAddress[host]; name != "" {
		return name, true
	}
	r.missed = true
	return "", false
}

// nodeOfHostname names the node of a machine reporting nodename at host. A
// hostname no index entry explains stays as it is: resolve then counts it as
// a miss, and foreignKubelets as a node outside this cluster.
func (r *nodeResolver) nodeOfHostname(nodename, host string) string {
	if r.index == nil || r.index.names[nodename] {
		return nodename
	}
	if name := r.index.byAddress[nodename]; name != "" {
		return name
	}
	if name := r.index.byAddress[host]; name != "" {
		return name
	}
	return nodename
}
