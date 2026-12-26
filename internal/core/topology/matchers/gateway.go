// Package matchers provides resource relationship discovery implementations.
// This file implements GatewayMatcher for the Gateway API: classes, gateways,
// listener sets and routes, down to the Services they send traffic to.
package matchers

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"vortilis.com/vorpilot/internal/core/topology"
)

// routeKinds are the kinds that attach to a Gateway and send traffic to Services.
var routeKinds = []string{"HTTPRoute", "GRPCRoute", "TLSRoute", "TCPRoute", "UDPRoute"}

// GatewayMatcher discovers relations for Gateway API resources.
type GatewayMatcher struct{}

// NewGatewayMatcher creates a new GatewayMatcher.
func NewGatewayMatcher() *GatewayMatcher {
	return &GatewayMatcher{}
}

// Kinds returns the resource kinds this matcher handles.
func (m *GatewayMatcher) Kinds() []string {
	return append([]string{"GatewayClass", "Gateway", "ListenerSet"}, routeKinds...)
}

// Match finds related resources for a Gateway API node.
// Relations, along the traffic:
// - Gateway → ListenerSet, Gateway or ListenerSet → route, route → Service
// - Side: GatewayClass of a Gateway, TLS secrets of listeners
//
// What is attached to a Gateway is looked for when it is the root only, and to
// a ListenerSet next to the root too: a shared Gateway has the routes of
// everyone.
func (m *GatewayMatcher) Match(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
) (*topology.MatchResult, error) {
	if node.APIGroup != topology.GatewayAPIGroup {
		return &topology.MatchResult{}, nil // Istio's Gateway is another thing
	}
	EnrichGatewayAPI(node)
	result := &topology.MatchResult{}
	switch node.Kind {
	case "GatewayClass":
		result = matchReverseSpecReference(ctx, node, crawler, opts,
			crawler.KindToResourceType("Gateway"), "gatewayClassName", topology.RelationUsesConfig)
	case "Gateway":
		m.appendListenerRefs(ctx, node, crawler, opts, result, gatewayClassRef(node)...)
		if opts.IncludeNetwork && opts.CurrentDepth == 0 {
			m.appendAttached(ctx, node, crawler, opts, result, "ListenerSet", listenerSetScope(node))
			m.appendAttachedRoutes(ctx, node, crawler, opts, result)
		}
	case "ListenerSet":
		m.appendListenerRefs(ctx, node, crawler, opts, result)
		m.appendParents(ctx, node, crawler, opts, result, objectMaps([]any{nestedValue(node.Object, "spec", "parentRef")}))
		if opts.IncludeNetwork && opts.CurrentDepth <= 1 {
			m.appendAttachedRoutes(ctx, node, crawler, opts, result)
		}
	default:
		m.appendParents(ctx, node, crawler, opts, result, objectMaps(nestedValue(node.Object, "spec", "parentRefs")))
		if opts.IncludeNetwork {
			m.appendBackends(ctx, node, crawler, opts, result)
		}
	}
	for _, found := range result.Nodes {
		EnrichGatewayAPI(found)
	}
	return result, nil
}

// gatewayRef is a reference with the defaults of its place filled in.
type gatewayRef struct {
	group, kind, namespace, name string
}

func refOf(ref map[string]any, group, kind, namespace string) gatewayRef {
	out := gatewayRef{group: group, kind: kind, namespace: namespace}
	if v, ok := ref["group"].(string); ok {
		out.group = v // "" is the core group, not a default
	}
	if v, _ := ref["kind"].(string); v != "" {
		out.kind = v
	}
	if v, _ := ref["namespace"].(string); v != "" {
		out.namespace = v
	}
	out.name, _ = ref["name"].(string)
	return out
}

func parentRefOf(ref map[string]any, namespace string) gatewayRef {
	return refOf(ref, topology.GatewayAPIGroup, "Gateway", namespace)
}

func (r gatewayRef) isService() bool { return r.group == "" && r.kind == "Service" }

func (r gatewayRef) id() string { return topology.MakeNodeID(r.kind, r.namespace, r.name) }

func (r gatewayRef) request(crawler topology.Crawler) topology.ResourceRef {
	return topology.ResourceRef{ResourceType: crawler.KindToResourceType(r.kind), Namespace: r.namespace, Name: r.name}
}

func gatewayClassRef(node *topology.Node) []topology.ResourceRef {
	name := nestedString(node.Object, "spec", "gatewayClassName")
	if name == "" {
		return nil
	}
	return []topology.ResourceRef{{ResourceType: topology.GatewayAPIGroup + ".gatewayclasses", Name: name}}
}

// appendListenerRefs adds what the listeners use: the class and the TLS secrets.
func (m *GatewayMatcher) appendListenerRefs(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
	result *topology.MatchResult,
	requests ...topology.ResourceRef,
) {
	if opts.IncludeConfig {
		for _, listener := range objectMaps(nestedValue(node.Object, "spec", "listeners")) {
			for _, certificate := range objectMaps(nestedValue(listener, "tls", "certificateRefs")) {
				ref := refOf(certificate, "", "Secret", node.Namespace)
				if ref.group == "" && ref.kind == "Secret" {
					requests = append(requests, ref.request(crawler))
				}
			}
		}
	}
	found, errors := crawler.GetResourcesBatch(ctx, unique(requests), opts.MaxConcurrent)
	result.Errors = append(result.Errors, errors...)
	for _, resource := range found {
		if resource.Kind == "Secret" {
			EnrichSecretSummary(resource)
		}
		appendRelatedNode(result, resource, node.ID, resource.ID, topology.RelationUsesConfig)
	}
}

// appendParents adds what a route or a listener set is attached to. A Service
// is a parent in a mesh: its traffic goes by the route.
func (m *GatewayMatcher) appendParents(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
	result *topology.MatchResult,
	parents []map[string]any,
) {
	var requests []topology.ResourceRef
	var others []string
	for _, parent := range parents {
		ref := parentRefOf(parent, node.Namespace)
		switch {
		case ref.isService() || ref.group == topology.GatewayAPIGroup && (ref.kind == "Gateway" || ref.kind == "ListenerSet"):
			requests = append(requests, ref.request(crawler))
		case ref.name != "":
			others = append(others, ref.kind+"/"+ref.name)
		}
	}
	nameOthers(node, "otherParents", others)
	found, errors := crawler.GetResourcesBatch(ctx, unique(requests), opts.MaxConcurrent)
	result.Errors = append(result.Errors, errors...)
	for _, resource := range found {
		appendRelatedNode(result, resource, resource.ID, node.ID, topology.RelationRoutes)
	}
}

// appendBackends adds the Services a route sends traffic to. A backend of
// another kind has no node: the summary names it.
func (m *GatewayMatcher) appendBackends(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
	result *topology.MatchResult,
) {
	var requests []topology.ResourceRef
	var others []string
	for _, ref := range backendRefs(node) {
		if ref.isService() {
			requests = append(requests, ref.request(crawler))
		} else {
			others = append(others, ref.kind+"/"+ref.name)
		}
	}
	nameOthers(node, "otherBackends", others)
	found, errors := crawler.GetResourcesBatch(ctx, unique(requests), opts.MaxConcurrent)
	result.Errors = append(result.Errors, errors...)
	for _, resource := range found {
		appendRelatedNode(result, resource, node.ID, resource.ID, topology.RelationRoutes)
	}
}

// nameOthers names in the summary what is referred to and has no node.
func nameOthers(node *topology.Node, key string, others []string) {
	if len(others) > 0 {
		slices.Sort(others)
		node.Summary[key] = strings.Join(slices.Compact(others), ", ")
	}
}

// backendRefs are the backends of all rules, those that get a copy included.
func backendRefs(route *topology.Node) []gatewayRef {
	var refs []gatewayRef
	add := func(backends ...map[string]any) {
		for _, backend := range backends {
			if ref := refOf(backend, "", "Service", route.Namespace); ref.name != "" {
				refs = append(refs, ref)
			}
		}
	}
	mirrors := func(filters any) {
		for _, filter := range objectMaps(filters) {
			add(objectMaps([]any{nestedValue(filter, "requestMirror", "backendRef")})...)
		}
	}
	for _, rule := range objectMaps(nestedValue(route.Object, "spec", "rules")) {
		backends := objectMaps(rule["backendRefs"])
		add(backends...)
		mirrors(rule["filters"])
		for _, backend := range backends {
			mirrors(backend["filters"])
		}
	}
	return refs
}

// scope is where objects may attach from.
type scope int

const (
	scopeNone scope = iota
	scopeSame
	scopeAll
)

func scopeOf(from string, byDefault scope) scope {
	switch from {
	case "None":
		return scopeNone
	case "Same":
		return scopeSame
	case "All", "Selector":
		return scopeAll
	}
	return byDefault
}

func listenerSetScope(gateway *topology.Node) scope {
	return scopeOf(nestedString(gateway.Object, "spec", "allowedListeners", "namespaces", "from"), scopeNone)
}

func routeScope(node *topology.Node) scope {
	widest := scopeSame
	for _, listener := range objectMaps(nestedValue(node.Object, "spec", "listeners")) {
		widest = max(widest, scopeOf(nestedString(listener, "allowedRoutes", "namespaces", "from"), scopeSame))
	}
	return widest
}

func (m *GatewayMatcher) appendAttachedRoutes(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
	result *topology.MatchResult,
) {
	from := routeScope(node)
	for _, kind := range routeKinds {
		m.appendAttached(ctx, node, crawler, opts, result, kind, from)
	}
}

// appendAttached adds the objects of a kind that name the node as their parent.
// A caller who may not list a type in the whole cluster gets those of the
// node's namespace, and the refusal among the errors.
func (m *GatewayMatcher) appendAttached(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
	result *topology.MatchResult,
	kind string,
	from scope,
) {
	resourceType := crawler.KindToResourceType(kind)
	if from == scopeNone || !crawler.Serves(ctx, resourceType) {
		return
	}
	namespaces := []string{node.Namespace}
	if from == scopeAll {
		namespaces = []string{"", node.Namespace}
	}
	for _, namespace := range namespaces {
		found, errors := crawler.ListResourcesMultiple(ctx,
			[]topology.ListRequest{{Key: kind, ResourceType: resourceType, Namespace: namespace}}, opts.MaxConcurrent)
		result.Errors = append(result.Errors, errors...)
		if len(errors) > 0 {
			continue
		}
		for _, object := range found[kind] {
			if slices.ContainsFunc(parentsOf(object), func(ref gatewayRef) bool {
				return ref.group == topology.GatewayAPIGroup && ref.id() == node.ID
			}) {
				appendRelatedNode(result, object, node.ID, object.ID, topology.RelationRoutes)
			}
		}
		return
	}
}

// parentsOf are the parents of a route, or the one of a listener set.
func parentsOf(node *topology.Node) []gatewayRef {
	parents := objectMaps(nestedValue(node.Object, "spec", "parentRefs"))
	parents = append(parents, objectMaps([]any{nestedValue(node.Object, "spec", "parentRef")})...)
	refs := make([]gatewayRef, 0, len(parents))
	for _, parent := range parents {
		refs = append(refs, parentRefOf(parent, node.Namespace))
	}
	return refs
}

func unique(requests []topology.ResourceRef) []topology.ResourceRef {
	seen := map[topology.ResourceRef]bool{}
	return slices.DeleteFunc(requests, func(ref topology.ResourceRef) bool {
		repeated := seen[ref] || ref.Name == ""
		seen[ref] = true
		return repeated
	})
}

// appendGatewayRoutes adds the routes that send traffic to a Service: of its
// namespace, and of those a ReferenceGrant lets refer to it; and in a mesh the
// ones its own traffic goes by. Where the graph ends at the routes, what they
// are attached to comes with them: a route alone says little.
func appendGatewayRoutes(
	ctx context.Context,
	service *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
	result *topology.MatchResult,
) {
	var served []string
	for _, kind := range routeKinds {
		if crawler.Serves(ctx, crawler.KindToResourceType(kind)) {
			served = append(served, kind)
		}
	}
	if len(served) == 0 {
		return
	}
	lists, errors := crawler.ListResourcesMultiple(ctx, routeLists(ctx, service, served, crawler, opts, result), opts.MaxConcurrent)
	result.Errors = append(result.Errors, errors...)
	for _, routes := range lists {
		for _, route := range routes {
			if appendRouteOf(service, route, result) && opts.CurrentDepth+1 >= opts.MaxDepth {
				NewGatewayMatcher().appendParents(ctx, route, crawler, opts, result, objectMaps(nestedValue(route.Object, "spec", "parentRefs")))
			}
		}
	}
	for _, found := range result.Nodes {
		EnrichGatewayAPI(found)
	}
}

// appendRouteOf adds a route that has to do with the Service, and says whether
// it does.
func appendRouteOf(service, route *topology.Node, result *topology.MatchResult) bool {
	isService := func(ref gatewayRef) bool { return ref.isService() && ref.id() == service.ID }
	sends, attached := slices.ContainsFunc(backendRefs(route), isService), slices.ContainsFunc(parentsOf(route), isService)
	if sends {
		appendRelatedNode(result, route, route.ID, service.ID, topology.RelationRoutes)
	}
	if attached {
		appendRelatedNode(result, route, service.ID, route.ID, topology.RelationRoutes)
	}
	return sends || attached
}

// routeLists are the lists of routes that may name the Service.
func routeLists(
	ctx context.Context,
	service *topology.Node,
	served []string,
	crawler topology.Crawler,
	opts topology.BuildOptions,
	result *topology.MatchResult,
) []topology.ListRequest {
	requests := make([]topology.ListRequest, 0, len(served))
	add := func(kind, namespace string) {
		request := topology.ListRequest{
			Key: kind + "/" + namespace, ResourceType: crawler.KindToResourceType(kind), Namespace: namespace,
		}
		if slices.Contains(served, kind) && !slices.Contains(requests, request) {
			requests = append(requests, request)
		}
	}
	for _, kind := range served {
		add(kind, service.Namespace)
	}
	const grants = topology.GatewayAPIGroup + ".referencegrants"
	if !crawler.Serves(ctx, grants) {
		return requests
	}
	found, errors := crawler.ListResourcesMultiple(ctx,
		[]topology.ListRequest{{Key: grants, ResourceType: grants, Namespace: service.Namespace}}, opts.MaxConcurrent)
	result.Errors = append(result.Errors, errors...)
	for _, grant := range found[grants] {
		for _, from := range grantedTo(grant, service.Name) {
			add(from.kind, from.namespace)
		}
	}
	return requests
}

// grantedTo are the kinds and namespaces a ReferenceGrant lets refer to a Service.
func grantedTo(grant *topology.Node, service string) []gatewayRef {
	if !slices.ContainsFunc(objectMaps(nestedValue(grant.Object, "spec", "to")), func(to map[string]any) bool {
		ref := refOf(to, "", "", "")
		return ref.isService() && (ref.name == "" || ref.name == service)
	}) {
		return nil
	}
	var out []gatewayRef
	for _, from := range objectMaps(nestedValue(grant.Object, "spec", "from")) {
		if ref := refOf(from, "", "", ""); ref.group == topology.GatewayAPIGroup && ref.namespace != "" {
			out = append(out, ref)
		}
	}
	return out
}

// EnrichGatewayAPI sets the status of a Gateway API node and what is worth
// seeing on it; other nodes are left alone.
func EnrichGatewayAPI(node *topology.Node) {
	if node.APIGroup != topology.GatewayAPIGroup {
		return
	}
	node.Status, node.Summary["problem"] = gatewayStatus(node)
	if node.Summary["problem"] == "" {
		delete(node.Summary, "problem")
	}
	if hostnames, _ := nestedValue(node.Object, "spec", "hostnames").([]any); len(hostnames) > 0 {
		node.Summary["hostnames"] = strings.Join(strings.Fields(strings.Trim(fmt.Sprint(hostnames), "[]")), ", ")
	}
	if addresses := objectMaps(nestedValue(node.Object, "status", "addresses")); len(addresses) > 0 {
		node.Summary["address"], _ = addresses[0]["value"].(string)
	}
}

// conditionProblems are the conditions that are there to be True, and what it
// means when they are not.
var conditionProblems = map[string]string{
	"Accepted":     "Not accepted",
	"Programmed":   "Not programmed",
	"ResolvedRefs": "Some references do not resolve",
}

// gatewayStatus reads the conditions the controllers set: on the object, on
// each listener, and on a route for each parent. The first thing that is wrong
// is named; nobody having set any is a warning, as such an object does nothing.
func gatewayStatus(node *topology.Node) (topology.NodeStatus, string) {
	status, _ := node.Object["status"].(map[string]any)
	parts := append([]map[string]any{status}, objectMaps(status["listeners"])...)
	parts = append(parts, objectMaps(status["parents"])...)

	seen, doubt := false, ""
	for _, part := range parts {
		for _, condition := range objectMaps(part["conditions"]) {
			state, problem := conditionProblem(condition)
			if state == topology.StatusError {
				return state, problem
			}
			seen = seen || state != topology.StatusUnspecified
			doubt = cmp.Or(doubt, problem)
		}
	}
	if !seen {
		return topology.StatusWarning, "No controller has accepted it"
	}
	if parent := unansweredParent(node); doubt == "" && parent != "" {
		doubt = "No controller has accepted it for " + parent
	}
	if doubt != "" {
		return topology.StatusWarning, doubt
	}
	return topology.StatusHealthy, ""
}

// conditionProblem is what one condition says; StatusUnspecified for one that
// is of no interest here.
func conditionProblem(condition map[string]any) (topology.NodeStatus, string) {
	kind, _ := condition["type"].(string)
	state, _ := condition["status"].(string)
	reason, _ := condition["reason"].(string)
	problem, expected := conditionProblems[kind]
	switch {
	case expected && state == "False":
		return topology.StatusError, problem + ": " + reason
	case expected && state == "Unknown":
		return topology.StatusWarning, kind + " is not known yet: " + reason
	case expected:
		return topology.StatusHealthy, ""
	case kind == "Conflicted" && state == "True":
		return topology.StatusError, "Conflicts with another: " + reason
	case kind == "PartiallyInvalid" && state == "True":
		return topology.StatusWarning, "Some of its rules are not used: " + reason
	}
	return topology.StatusUnspecified, ""
}

// unansweredParent is a parent of a route no controller has set a status for.
func unansweredParent(route *topology.Node) string {
	if !slices.Contains(routeKinds, route.Kind) {
		return ""
	}
	answered := map[gatewayRef]bool{}
	for _, parent := range objectMaps(nestedValue(route.Object, "status", "parents")) {
		ref, _ := parent["parentRef"].(map[string]any)
		answered[parentRefOf(ref, route.Namespace)] = true
	}
	for _, ref := range parentsOf(route) {
		if !answered[ref] {
			return ref.kind + "/" + ref.name
		}
	}
	return ""
}

// ensure GatewayMatcher implements Matcher interface
var _ topology.Matcher = (*GatewayMatcher)(nil)
