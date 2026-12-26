// Package topology provides resource dependency graph building.
// This file is the pods of the check of the NetworkPolicies (access.go): whose
// the pods of a Service are, and which workloads the policies let in to it.
package topology

import (
	"context"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"

	"vortilis.com/vorpilot/internal/core/netpolicy"
)

// servedPod is a pod of a Service and the IDs of the nodes it may be on the
// graph as: its own and those of its owners. Labels do not tell whose a pod is:
// those of a CronJob and of two Deployments may well be alike.
type servedPod struct {
	netpolicy.Pod
	runBy []string
}

// servedPods reads the pods that run or are about to. An owner that could not
// be read is not among runBy.
func servedPods(ctx context.Context, crawler Crawler, found []*Node, limit int) []servedPod {
	found = slices.DeleteFunc(slices.Clone(found), isOver)
	pods := make([]servedPod, len(found))
	InParallel(len(found), limit, func(i int) {
		owners, _ := OwnersOf(ctx, crawler, found[i])
		runBy := []string{found[i].ID}
		for _, owner := range owners {
			runBy = append(runBy, owner.ID)
		}
		pods[i] = servedPod{runBy: runBy}
		if own := templateOf(found[i]); len(own) > 0 {
			pods[i].Pod = own[0]
		}
	})
	return pods
}

func isOver(pod *Node) bool {
	status, _ := pod.Object["status"].(map[string]any)
	return status["phase"] == string(corev1.PodSucceeded) || status["phase"] == string(corev1.PodFailed)
}

// podsOf are the pods that are the workload's; without any, what its template
// would make.
func podsOf(workload *Node, served []servedPod) []netpolicy.Pod {
	var pods []netpolicy.Pod
	for _, pod := range served {
		if slices.Contains(pod.runBy, workload.ID) {
			pods = append(pods, pod.Pod)
		}
	}
	if len(pods) == 0 {
		return templateOf(workload)
	}
	return pods
}

// templateOf is the pod itself, or the one the workload's template makes; none
// for a kind without a template.
func templateOf(workload *Node) []netpolicy.Pod {
	object := workload.Object
	if workload.Kind != "Pod" {
		spec, _ := object["spec"].(map[string]any)
		if job, ok := spec["jobTemplate"].(map[string]any); ok {
			spec, _ = job["spec"].(map[string]any)
		}
		template, ok := spec["template"].(map[string]any)
		if !ok {
			return nil
		}
		object = template
	}
	template := &corev1.PodTemplateSpec{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object, template); err != nil {
		return nil
	}
	return []netpolicy.Pod{netpolicy.PodOf(template.Labels, template.Spec)}
}

// addNeighbours adds the workloads of its namespace that rules let in to a
// limited Service by their labels. It is a permission: whether they come is not
// known. A rule for the whole namespace adds none (netpolicy.Neighbour).
func (c *accessCheck) addNeighbours(ctx context.Context) {
	allowed := map[string]*Edge{}
	for _, service := range c.limited {
		var open []string // the ports a neighbour may be let in to
		for _, port := range service.access.Ports {
			if port.State != netpolicy.NoPort {
				open = append(open, port.Port)
			}
		}
		serves, _, _ := c.linesOf(service.node)
		for _, neighbour := range service.access.Neighbours {
			for _, workload := range c.workloadsOf(ctx, service.node.Namespace, neighbour.Selector) {
				own := slices.ContainsFunc(serves, func(line *Edge) bool { return line.Target == workload.ID })
				if own || !c.addNode(workload) {
					continue
				}
				id := MakeEdgeID(workload.ID, service.node.ID, RelationAllowed)
				if allowed[id] == nil {
					allowed[id] = &Edge{
						ID: id, Source: workload.ID, Target: service.node.ID, Relation: RelationAllowed,
						Style: StyleForRelation(RelationAllowed), Access: &netpolicy.Access{State: netpolicy.Limited},
					}
					c.graph.AddEdge(allowed[id])
				}
				addPorts(allowed[id], neighbour.Ports, open)
			}
		}
	}
}

// addPorts adds the ports of one rule to those the edge names; when these are
// all there are, or any port, none is named.
func addPorts(edge *Edge, ports, all []string) {
	if edge.Access == nil {
		return
	}
	named := func(port string) bool {
		return slices.ContainsFunc(edge.Access.Ports, func(p netpolicy.PortAccess) bool { return p.Port == port })
	}
	for _, port := range ports {
		if !named(port) {
			edge.Access.Ports = append(edge.Access.Ports, netpolicy.PortAccess{Port: port, State: netpolicy.Open})
		}
	}
	if named("") || !slices.ContainsFunc(all, func(port string) bool { return !named(port) }) {
		edge.Access = nil
	}
}

// workloadsOf are the workloads of a namespace whose pods the selector is of,
// running now or not. Pods in their node's network are not among them: their
// traffic comes from the node, and rules do not know them by their labels.
func (c *accessCheck) workloadsOf(ctx context.Context, namespace, selector string) []*Node {
	parsed, err := labels.Parse(selector)
	if err != nil {
		return nil // it comes from a selector that was read
	}
	requests := []ListRequest{{Key: "pods", ResourceType: "pods", Namespace: namespace, LabelSelector: selector}}
	for _, resourceType := range []string{"deployments", "statefulsets", "daemonsets", "cronjobs"} {
		requests = append(requests, ListRequest{Key: resourceType, ResourceType: resourceType, Namespace: namespace})
	}
	lists, errors := c.crawler.ListResourcesMultiple(ctx, requests, c.opts.MaxConcurrent)
	c.notListed(errors)
	var found []*Node
	for _, request := range requests {
		for _, node := range lists[request.Key] {
			template := templateOf(node)
			if !isOver(node) && len(template) > 0 && !template[0].HostNetwork && parsed.Matches(labels.Set(template[0].Labels)) {
				found = append(found, node)
			}
		}
	}
	workloads, errors := TopOwners(ctx, c.crawler, found, c.opts.MaxConcurrent)
	for _, err := range errors {
		owner := strings.SplitN(err.ResourceID, "/", 3) // kind, namespace, name
		c.failed(fmt.Sprintf("%s %s of namespace %s: %s", owner[0], owner[2], owner[1], whyNot(err, "it")))
	}
	return workloads
}

func isSelectingService(node *Node) bool {
	if node.Kind != "Service" || node.APIGroup != "" {
		return false
	}
	spec, _ := node.Object["spec"].(map[string]any)
	selector, _ := spec["selector"].(map[string]any)
	return len(selector) > 0 && spec["type"] != string(corev1.ServiceTypeExternalName)
}

func servicePorts(node *Node) []corev1.ServicePort {
	service := &corev1.Service{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(node.Object, service); err != nil {
		return nil
	}
	return service.Spec.Ports
}
