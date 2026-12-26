// Package topology provides resource dependency graph building.
// This file checks the NetworkPolicies of a built graph (BuildOptions.
// CheckNetworkPolicies): who is let in to the ports of each Service, which
// workloads of its namespace are, and which policies apply to which workload.
// The rules are core/netpolicy. Without the option nothing of this runs.
//
// What is not known is said in PolicyCheck: an edge without a mark reads as
// "nothing limits it".
package topology

import (
	"context"
	"fmt"
	"slices"
	"strings"

	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"

	"vortilis.com/vorpilot/internal/core/netpolicy"
)

// otherPolicies are the kinds of policies not looked at, by what to call them.
// Of several types the first the cluster has is asked: Calico's own API shows
// the NetworkPolicies too when its objects are kept in the other group.
var otherPolicies = []struct {
	name  string
	types []string
}{
	{"AdminNetworkPolicy", []string{"policy.networking.k8s.io.adminnetworkpolicies"}},
	{"BaselineAdminNetworkPolicy", []string{"policy.networking.k8s.io.baselineadminnetworkpolicies"}},
	{"ClusterNetworkPolicy", []string{"policy.networking.k8s.io.clusternetworkpolicies"}},
	{"CiliumNetworkPolicy", []string{"cilium.io.ciliumnetworkpolicies"}},
	{"CiliumClusterwideNetworkPolicy", []string{"cilium.io.ciliumclusterwidenetworkpolicies"}},
	{"Calico NetworkPolicy", []string{"crd.projectcalico.org.networkpolicies", "projectcalico.org.networkpolicies"}},
	{"Calico GlobalNetworkPolicy", []string{"crd.projectcalico.org.globalnetworkpolicies", "projectcalico.org.globalnetworkpolicies"}},
	{"Antrea NetworkPolicy", []string{"crd.antrea.io.networkpolicies"}},
	{"Antrea ClusterNetworkPolicy", []string{"crd.antrea.io.clusternetworkpolicies"}},
	{"EKS ClusterNetworkPolicy", []string{"networking.k8s.aws.clusternetworkpolicies"}},
	{"EKS ApplicationNetworkPolicy", []string{"networking.k8s.aws.applicationnetworkpolicies"}},
}

// accessCheck is one check of a built graph.
type accessCheck struct {
	graph    *Graph
	crawler  Crawler
	opts     BuildOptions
	out      *PolicyCheck
	policies map[string]netpolicy.Policies // by namespace; none for one not read
	nodes    map[string]*Node              // the policies' nodes, by ID
	pods     map[string][]servedPod        // by Service ID; none for one not read
	behind   map[string][]netpolicy.Pod    // the pods of a workload known from its Services, by ID
	limited  []limitedService
}

// limitedService is a Service only some are let in to.
type limitedService struct {
	node   *Node
	access netpolicy.Access
}

func checkAccess(ctx context.Context, graph *Graph, crawler Crawler, opts BuildOptions) {
	c := &accessCheck{
		graph: graph, crawler: crawler, opts: opts, out: &PolicyCheck{},
		policies: map[string]netpolicy.Policies{}, nodes: map[string]*Node{},
		pods: map[string][]servedPod{}, behind: map[string][]netpolicy.Pod{},
	}
	graph.Policies = c.out
	c.read(ctx)
	c.noteOtherPolicies(ctx)
	for _, node := range c.sorted() {
		if isSelectingService(node) {
			c.checkService(node)
		}
	}
	c.addPolicies()
	c.addNeighbours(ctx)
	slices.Sort(c.out.Failures)
}

// checkService marks the lines from a Service to its workloads, each by the
// pods of that workload. Pods whose workload is not on the graph count on the
// lines to the Service's EndpointSlices, and where the graph ends at the
// Service, on the lines that lead to it.
func (c *accessCheck) checkService(service *Node) {
	pods, read := c.pods[service.ID]
	policies, known := c.policies[service.Namespace]
	if !read || !known {
		return
	}
	ports := servicePorts(service)
	toWorkloads, toSlices, from := c.linesOf(service)
	for _, line := range toWorkloads {
		own := podsOf(c.graph.Nodes[line.Target], pods)
		c.behind[line.Target] = append(c.behind[line.Target], own...)
		c.mark(service, line, policies.Check(own, ports))
	}

	all, unseen := make([]netpolicy.Pod, 0, len(pods)), false
	for _, pod := range pods {
		all = append(all, pod.Pod)
		unseen = unseen || !slices.ContainsFunc(toWorkloads, func(line *Edge) bool { return slices.Contains(pod.runBy, line.Target) })
	}
	if !unseen {
		return
	}
	lines := toSlices
	if len(toWorkloads)+len(lines) == 0 {
		lines = from
	}
	access := policies.Check(all, ports)
	for _, line := range lines {
		c.mark(service, line, access)
	}
	limited := access.State == netpolicy.Limited || access.State == netpolicy.Closed
	if limited && len(toWorkloads)+len(lines) == 0 {
		c.failed(fmt.Sprintf("Service %s of namespace %s: policies limit it, but its pods are not on the graph", service.Name, service.Namespace))
	}
}

// linesOf are the lines of a Service: to what runs its pods, to its
// EndpointSlices, and from what sends it traffic.
func (c *accessCheck) linesOf(service *Node) (toWorkloads, toSlices, from []*Edge) {
	for _, edge := range c.graph.Edges {
		switch {
		case edge.Relation == RelationSelects && edge.Source == service.ID && c.graph.Nodes[edge.Target].Kind == "EndpointSlice":
			toSlices = append(toSlices, edge)
		case edge.Relation == RelationSelects && edge.Source == service.ID:
			toWorkloads = append(toWorkloads, edge)
		case edge.Relation == RelationRoutes && edge.Target == service.ID:
			from = append(from, edge)
		}
	}
	return toWorkloads, toSlices, from
}

// mark puts the answer on a line. It is blocked only when that is certain: the
// policies not looked at may let someone in. A Service that leads nowhere is
// said to, and is not blocked: that is not the policies' doing.
func (c *accessCheck) mark(service *Node, line *Edge, access netpolicy.Access) {
	switch access.State {
	case netpolicy.NoPort:
	case netpolicy.Limited:
		if line.Relation == RelationSelects {
			c.limited = append(c.limited, limitedService{service, access})
		}
	case netpolicy.Closed:
		if len(c.out.Ignored) == 0 {
			line.Blocked, line.Style = true, EdgeBlocked
		}
	default:
		return
	}
	line.Access = &access
}

// read lists the policies of the namespaces in the graph and the pods of its
// Services.
func (c *accessCheck) read(ctx context.Context) {
	const policies = "networkpolicies"
	var requests []ListRequest
	for _, node := range c.sorted() {
		if node.Group == GroupWorkload || isSelectingService(node) {
			request := ListRequest{Key: policies + "/" + node.Namespace, ResourceType: policies, Namespace: node.Namespace}
			if !slices.Contains(requests, request) {
				requests = append(requests, request)
			}
		}
	}
	for _, node := range c.sorted() {
		if isSelectingService(node) {
			requests = append(requests, ListRequest{
				Key: node.ID, ResourceType: "pods", Namespace: node.Namespace,
				LabelSelector: labels.SelectorFromSet(c.crawler.ParseSelector(node.Object)).String(),
			})
		}
	}
	lists, errors := c.crawler.ListResourcesMultiple(ctx, requests, c.opts.MaxConcurrent)
	c.notListed(errors)
	for _, request := range requests {
		found, ok := lists[request.Key]
		switch {
		case !ok: // among the errors
		case request.ResourceType == policies:
			c.readPolicies(request.Namespace, found)
		default:
			c.pods[request.Key] = servedPods(ctx, c.crawler, found, c.opts.MaxConcurrent)
		}
	}
}

// readPolicies takes the policies of a namespace: all, or none when one of them
// cannot be read, as it may be the one that lets someone in.
func (c *accessCheck) readPolicies(namespace string, found []*Node) {
	policies := make(netpolicy.Policies, 0, len(found))
	for _, node := range found {
		policy := &networkingv1.NetworkPolicy{}
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(node.Object, policy); err != nil {
			c.failed(fmt.Sprintf("network policies of namespace %s: %s cannot be read: %v", namespace, node.Name, err))
			return
		}
		policies = append(policies, policy)
	}
	for _, node := range found {
		c.nodes[node.ID] = node
	}
	c.policies[namespace] = policies
}

// notListed says which lists were not made, in words.
func (c *accessCheck) notListed(errors []PartialError) {
	for _, err := range errors {
		kind, namespace, _ := strings.Cut(err.ResourceID, "/")
		if kind == "networkpolicies" {
			kind = "network policies"
		}
		c.failed(fmt.Sprintf("%s of namespace %s: %s", kind, namespace, whyNot(err, "them")))
	}
}

// whyNot is the reason in words; what is "it" or "them".
func whyNot(err PartialError, what string) string {
	switch err.Code {
	case ErrorForbidden:
		return "no permission to read " + what
	case ErrorTimeout:
		return "the cluster did not answer in time"
	}
	return err.Message
}

// failed notes what could not be told, once.
func (c *accessCheck) failed(what string) {
	if !slices.Contains(c.out.Failures, what) {
		c.out.Failures = append(c.out.Failures, what)
	}
}

// noteOtherPolicies names the other kinds of policies the cluster has any of,
// or may have: one that cannot be listed.
func (c *accessCheck) noteOtherPolicies(ctx context.Context) {
	for _, other := range otherPolicies {
		for _, resourceType := range other.types {
			if !c.crawler.Serves(ctx, resourceType) {
				continue
			}
			if found, err := c.crawler.HasAny(ctx, resourceType); found || err != nil {
				c.out.Ignored = append(c.out.Ignored, other.name)
			}
			break
		}
	}
}

// addPolicies adds the policies that apply to the workloads of the graph. One
// owned by another node is skipped when the owner has the pods too: they are
// the same ones.
func (c *accessCheck) addPolicies() {
	pods := map[string][]netpolicy.Pod{}
	for _, node := range c.graph.Nodes {
		pods[node.ID] = c.behind[node.ID]
		if node.Group == GroupWorkload {
			pods[node.ID] = append(slices.Clone(pods[node.ID]), templateOf(node)...)
		}
	}
	shownAtOwner := map[string]bool{}
	for _, edge := range c.graph.Edges {
		if edge.Relation == RelationOwns && len(pods[edge.Source]) > 0 {
			shownAtOwner[edge.Target] = true
		}
	}
	for _, workload := range c.sorted() {
		if shownAtOwner[workload.ID] {
			continue
		}
		for _, pod := range pods[workload.ID] {
			for _, policy := range c.policies[workload.Namespace].Selecting(pod) {
				c.addPolicy(policy, workload)
			}
		}
	}
}

func (c *accessCheck) addPolicy(policy *networkingv1.NetworkPolicy, workload *Node) {
	node := c.nodes[MakeNodeID("NetworkPolicy", policy.Namespace, policy.Name)]
	if node == nil || !c.addNode(node) {
		return
	}
	c.graph.AddEdge(&Edge{
		ID:     MakeEdgeID(node.ID, workload.ID, RelationIsolates),
		Source: node.ID, Target: workload.ID,
		Relation: RelationIsolates, Style: StyleForRelation(RelationIsolates),
	})
}

// addNode says whether the node is on the graph now.
func (c *accessCheck) addNode(node *Node) bool {
	if !c.graph.HasNode(node.ID) {
		if c.graph.NodeCount() >= c.opts.MaxNodes {
			c.graph.Truncated = true
			return false
		}
		c.graph.AddNode(node)
	}
	return true
}

// sorted are the nodes in a stable order.
func (c *accessCheck) sorted() []*Node {
	nodes := make([]*Node, 0, len(c.graph.Nodes))
	for _, node := range c.graph.Nodes {
		nodes = append(nodes, node)
	}
	slices.SortFunc(nodes, func(a, b *Node) int { return strings.Compare(a.ID, b.ID) })
	return nodes
}
