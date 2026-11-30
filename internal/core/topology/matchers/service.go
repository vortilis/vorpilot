// Package matchers provides resource relationship discovery implementations.
// This file implements ServiceMatcher for Kubernetes Service resources.
// Discovers target pods via selector and collapses to owning controllers.
// Also discovers Ingresses that route to this Service.
package matchers

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"vortilis.com/vorpilot/internal/core/topology"
)

// ServiceMatcher discovers relations for Service resources.
type ServiceMatcher struct{}

// NewServiceMatcher creates a new ServiceMatcher.
func NewServiceMatcher() *ServiceMatcher {
	return &ServiceMatcher{}
}

// Kinds returns the resource kinds this matcher handles.
func (m *ServiceMatcher) Kinds() []string {
	return []string{"Service"}
}

// Match finds related resources for a Service node.
// Relations:
// - Down: selector → Pods (collapsed summary)
// - Down (transitive): Pods → Controller (via ownerRef)
// - Up (reverse): Ingress matching backend.service.name
// - Side: ExternalName target (if type=ExternalName)
func (m *ServiceMatcher) Match(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
) (*topology.MatchResult, error) {
	result := &topology.MatchResult{
		Nodes:  make([]*topology.Node, 0),
		Edges:  make([]*topology.Edge, 0),
		Errors: make([]topology.PartialError, 0),
	}

	spec := m.getSpec(node.Object)
	if spec == nil {
		return result, nil
	}

	// Get service selector
	selector := m.parseSelector(spec)

	// Check service type
	svcType, _ := spec["type"].(string)

	listRequests := m.serviceListRequests(node, selector, opts)
	var listResults map[string][]*topology.Node
	if len(listRequests) > 0 {
		var listErrors []topology.PartialError
		listResults, listErrors = crawler.ListResourcesMultiple(ctx, listRequests, opts.MaxConcurrent)
		result.Errors = append(result.Errors, listErrors...)
	}
	foundControllers := m.appendPodControllers(ctx, node, crawler, listResults["pods"], result, opts)
	if !foundControllers && len(selector) > 0 {
		m.appendSelectorWorkloads(ctx, node, crawler, selector, result, opts)
	}
	m.appendServiceReverseRoutes(node, listResults, result)
	endpointSlices := listResults["endpointslices"]
	for _, endpointSlice := range endpointSlices {
		appendRelatedNode(result, endpointSlice, node.ID, endpointSlice.ID, topology.RelationSelects)
	}

	// Process external endpoints (LB IPs, manual endpoints)
	if opts.IncludeNetwork {
		m.processExternalEndpoints(node, endpointSlices, result)
	}

	// Handle ExternalName type
	if svcType == "ExternalName" {
		if externalName, ok := spec["externalName"].(string); ok && externalName != "" {
			node.Summary["externalName"] = externalName
		}
	}

	// Add service type to summary
	if svcType != "" {
		node.Summary["type"] = svcType
	}

	return result, nil
}

func (m *ServiceMatcher) serviceListRequests(
	node *topology.Node,
	selector map[string]string,
	opts topology.BuildOptions,
) []topology.ListRequest {
	var requests []topology.ListRequest
	if len(selector) > 0 {
		requests = append(requests, topology.ListRequest{
			Key: "pods", ResourceType: "pods", Namespace: node.Namespace,
			LabelSelector: selectorMapToString(selector),
		})
	}
	if opts.IncludeNetwork && opts.CurrentDepth == 0 {
		requests = append(requests,
			topology.ListRequest{Key: "ingresses", ResourceType: "ingresses", Namespace: node.Namespace},
			topology.ListRequest{Key: "validatingwebhooks", ResourceType: "validatingwebhookconfigurations"},
			topology.ListRequest{Key: "mutatingwebhooks", ResourceType: "mutatingwebhookconfigurations"},
		)
	}
	if opts.IncludeNetwork {
		requests = append(requests, topology.ListRequest{
			Key: "endpointslices", ResourceType: "endpointslices", Namespace: node.Namespace,
			LabelSelector: fmt.Sprintf("kubernetes.io/service-name=%s", node.Name),
		})
	}
	return requests
}

func (m *ServiceMatcher) appendPodControllers(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	pods []*topology.Node,
	result *topology.MatchResult,
	opts topology.BuildOptions,
) bool {
	if len(pods) == 0 {
		return false
	}
	node.Summary["pods"] = summarizePods(pods)
	controllers := m.findControllers(ctx, crawler, pods, opts)
	for _, controller := range controllers {
		appendRelatedNode(result, controller, node.ID, controller.ID, topology.RelationSelects)
	}
	return len(controllers) > 0
}

func (m *ServiceMatcher) appendSelectorWorkloads(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	selector map[string]string,
	result *topology.MatchResult,
	opts topology.BuildOptions,
) {
	for _, workload := range m.findWorkloadsBySelector(ctx, crawler, node.Namespace, selector, opts) {
		result.Nodes = append(result.Nodes, workload)
		result.Edges = append(result.Edges, &topology.Edge{
			ID:       topology.MakeEdgeID(node.ID, workload.ID, topology.RelationSelects),
			Source:   node.ID,
			Target:   workload.ID,
			Relation: topology.RelationSelects,
			Style:    topology.EdgeDashed,
		})
	}
}

func (m *ServiceMatcher) appendServiceReverseRoutes(
	node *topology.Node,
	listResults map[string][]*topology.Node,
	result *topology.MatchResult,
) {
	for _, ingress := range listResults["ingresses"] {
		if m.ingressReferencesService(ingress.Object, node.Name) {
			appendRelatedNode(result, ingress, ingress.ID, node.ID, topology.RelationRoutes)
		}
	}
	for _, key := range []string{"validatingwebhooks", "mutatingwebhooks"} {
		for _, webhook := range listResults[key] {
			if m.webhookReferencesService(webhook.Object, node.Name, node.Namespace) {
				appendRelatedNode(result, webhook, webhook.ID, node.ID, topology.RelationRoutes)
			}
		}
	}
}

// getSpec returns the spec from service object.
func (m *ServiceMatcher) getSpec(obj map[string]any) map[string]any {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return nil
	}
	return spec
}

// parseSelector extracts selector from service spec.
func (m *ServiceMatcher) parseSelector(spec map[string]any) map[string]string {
	selector, ok := spec["selector"].(map[string]any)
	if !ok {
		return nil
	}

	result := make(map[string]string)
	for k, v := range selector {
		if strVal, ok := v.(string); ok {
			result[k] = strVal
		}
	}
	return result
}

// findControllers finds unique controllers from pods' ownerReferences.
func (m *ServiceMatcher) findControllers(
	ctx context.Context,
	crawler topology.Crawler,
	pods []*topology.Node,
	opts topology.BuildOptions,
) []*topology.Node {
	// Collect unique owner references
	ownerSet := make(map[string]topology.ResourceRef)

	for _, pod := range pods {
		ownerRefs := crawler.ParseOwnerReferences(pod.Object)
		for _, ref := range ownerRefs {
			key := fmt.Sprintf("%s/%s/%s", ref.Kind, pod.Namespace, ref.Name)
			if _, exists := ownerSet[key]; !exists {
				ownerSet[key] = topology.ResourceRef{
					ResourceType: crawler.KindToResourceType(ref.Kind),
					Namespace:    pod.Namespace,
					Name:         ref.Name,
				}
			}
		}
	}

	if len(ownerSet) == 0 {
		return nil
	}

	// Fetch all owners
	requests := make([]topology.ResourceRef, 0, len(ownerSet))
	for _, ref := range ownerSet {
		requests = append(requests, ref)
	}

	results, _ := crawler.GetResourcesBatch(ctx, requests, opts.MaxConcurrent)

	// Climb up to find top-level controllers (e.g., RS → Deployment)
	var finalControllers []*topology.Node
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, owner := range results {
		owner := owner
		wg.Add(1)
		go func() {
			defer wg.Done()
			topController := climbOwnerChain(ctx, crawler, owner, opts)
			mu.Lock()
			finalControllers = append(finalControllers, topController)
			mu.Unlock()
		}()
	}
	wg.Wait()

	return finalControllers
}

// findWorkloadsBySelector finds workloads whose selector matches Service selector.
// Used as fallback when no pods exist (scaled to 0, not yet deployed).
// Matches Service.spec.selector against Workload.spec.selector.matchLabels.
func (m *ServiceMatcher) findWorkloadsBySelector(
	ctx context.Context,
	crawler topology.Crawler,
	namespace string,
	serviceSelector map[string]string,
	opts topology.BuildOptions,
) []*topology.Node {
	// List all workload types in namespace
	listRequests := []topology.ListRequest{
		{Key: "deployments", ResourceType: "deployments", Namespace: namespace},
		{Key: "statefulsets", ResourceType: "statefulsets", Namespace: namespace},
		{Key: "daemonsets", ResourceType: "daemonsets", Namespace: namespace},
	}

	results, _ := crawler.ListResourcesMultiple(ctx, listRequests, opts.MaxConcurrent)

	var matched []*topology.Node
	for _, key := range []string{"deployments", "statefulsets", "daemonsets"} {
		for _, workload := range results[key] {
			if m.workloadMatchesSelector(ctx, crawler, workload, namespace, serviceSelector) {
				matched = append(matched, workload)
			}
		}
	}

	return matched
}

func (m *ServiceMatcher) workloadMatchesSelector(
	ctx context.Context,
	crawler topology.Crawler,
	workload *topology.Node,
	namespace string,
	serviceSelector map[string]string,
) bool {
	podLabels := crawler.ParsePodTemplateLabels(workload.Object)
	if podLabels != nil && crawler.MatchSelector(podLabels, serviceSelector) {
		return true
	}
	workloadSelector := crawler.ParseSelector(workload.Object)
	if len(workloadSelector) == 0 {
		return false
	}
	pods, err := crawler.ListResources(
		ctx, "pods", namespace, selectorMapToString(workloadSelector),
	)
	if err != nil || len(pods) == 0 {
		return false
	}
	podLabelUnion := make(map[string]string)
	for _, pod := range pods {
		for key, value := range crawler.ParseLabels(pod.Object) {
			podLabelUnion[key] = value
		}
	}
	return crawler.MatchSelector(podLabelUnion, serviceSelector)
}

// ingressReferencesService checks if ingress references the given service name.
func (m *ServiceMatcher) ingressReferencesService(obj map[string]any, serviceName string) bool {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return false
	}

	if defaultBackend, ok := spec["defaultBackend"].(map[string]any); ok {
		if m.backendMatchesService(defaultBackend, serviceName) {
			return true
		}
	}
	for _, rule := range objectMaps(spec["rules"]) {
		for _, path := range objectMaps(nestedValue(rule, "http", "paths")) {
			backend, _ := path["backend"].(map[string]any)
			if m.backendMatchesService(backend, serviceName) {
				return true
			}
		}
	}

	return false
}

// backendMatchesService checks if backend references the given service name.
func (m *ServiceMatcher) backendMatchesService(backend map[string]any, serviceName string) bool {
	service, ok := backend["service"].(map[string]any)
	if !ok {
		return false
	}
	name, ok := service["name"].(string)
	return ok && name == serviceName
}

// webhookReferencesService checks if webhook references the given service.
// Webhooks are cluster-scoped, so we must check both service name AND namespace.
func (m *ServiceMatcher) webhookReferencesService(obj map[string]any, serviceName, serviceNamespace string) bool {
	webhooks, ok := obj["webhooks"].([]any)
	if !ok {
		return false
	}

	for _, w := range webhooks {
		webhook, ok := w.(map[string]any)
		if !ok {
			continue
		}
		clientConfig, ok := webhook["clientConfig"].(map[string]any)
		if !ok {
			continue
		}
		// Skip URL-based webhooks (external)
		if _, hasURL := clientConfig["url"]; hasURL {
			continue
		}
		service, ok := clientConfig["service"].(map[string]any)
		if !ok {
			continue
		}
		name, _ := service["name"].(string)
		namespace, _ := service["namespace"].(string)
		if name == serviceName && namespace == serviceNamespace {
			return true
		}
	}

	return false
}

// processExternalEndpoints creates External virtual nodes for LB and manual endpoints.
// Called after EndpointSlice processing.
func (m *ServiceMatcher) processExternalEndpoints(
	node *topology.Node,
	endpointSlices []*topology.Node,
	result *topology.MatchResult,
) {
	spec := m.getSpec(node.Object)
	if spec == nil {
		return
	}

	svcType, _ := spec["type"].(string)

	// 1. LoadBalancer — managed external (GroupExternal)
	// Edge: Service → External (data from Service.status.loadBalancer)
	if svcType == "LoadBalancer" {
		if endpoints := m.collectLoadBalancerEndpoints(node); len(endpoints) > 0 {
			m.addExternalNodeFromService(result, node, endpoints, "managed", "LoadBalancer", topology.GroupExternal)
		}
	}

	// 2. Manual/Headless — manual external (GroupExternalManual)
	// Edge: EndpointSlice → External (data from EndpointSlice.endpoints)
	sourceType := "Manual"
	if svcType == "ClusterIP" && m.isHeadless(spec) {
		sourceType = "Headless"
	}

	manualPerEPS := m.collectManualEndpointsPerEPS(endpointSlices)
	for eps, addresses := range manualPerEPS {
		m.addExternalNodeFromEPS(result, eps, addresses, sourceType, topology.GroupExternalManual)
	}
}

// addExternalNodeFromService creates External node with edge from Service.
// Used for LoadBalancer IPs (data comes from Service.status.loadBalancer).
func (m *ServiceMatcher) addExternalNodeFromService(
	result *topology.MatchResult,
	svc *topology.Node,
	endpoints []string,
	variant, sourceType string,
	group topology.NodeGroup,
) {
	externalNode := &topology.Node{
		ID:        fmt.Sprintf("External/%s/%s/%s", svc.Namespace, svc.Name, variant),
		Name:      "External",
		Kind:      "External",
		Namespace: svc.Namespace,
		Group:     group,
		Summary: map[string]string{
			"endpoints": strings.Join(endpoints, ", "),
			"type":      sourceType,
			"variant":   variant,
		},
		Object: map[string]any{}, // Virtual node, no K8s object
	}

	result.Nodes = append(result.Nodes, externalNode)
	result.Edges = append(result.Edges, &topology.Edge{
		ID:       topology.MakeEdgeID(svc.ID, externalNode.ID, topology.RelationRoutes),
		Source:   svc.ID,
		Target:   externalNode.ID,
		Relation: topology.RelationRoutes,
		Style:    topology.EdgeDashed,
	})
}

// addExternalNodeFromEPS creates External node with edge from EndpointSlice.
// Used for manual endpoints (data comes from EndpointSlice.endpoints without targetRef).
func (m *ServiceMatcher) addExternalNodeFromEPS(
	result *topology.MatchResult,
	eps *topology.Node,
	endpoints []string,
	sourceType string,
	group topology.NodeGroup,
) {
	externalNode := &topology.Node{
		ID:        fmt.Sprintf("External/%s/%s/manual", eps.Namespace, eps.Name),
		Name:      "External",
		Kind:      "External",
		Namespace: eps.Namespace,
		Group:     group,
		Summary: map[string]string{
			"endpoints": strings.Join(endpoints, ", "),
			"type":      sourceType,
			"source":    eps.Name,
		},
		Object: map[string]any{}, // Virtual node, no K8s object
	}

	result.Nodes = append(result.Nodes, externalNode)
	result.Edges = append(result.Edges, &topology.Edge{
		ID:       topology.MakeEdgeID(eps.ID, externalNode.ID, topology.RelationRoutes),
		Source:   eps.ID,
		Target:   externalNode.ID,
		Relation: topology.RelationRoutes,
		Style:    topology.EdgeDashed,
	})
}

// collectLoadBalancerEndpoints extracts IPs/hostnames from LoadBalancer status.
func (m *ServiceMatcher) collectLoadBalancerEndpoints(node *topology.Node) []string {
	var endpoints []string

	status, ok := node.Object["status"].(map[string]any)
	if !ok {
		return endpoints
	}

	lb, ok := status["loadBalancer"].(map[string]any)
	if !ok {
		return endpoints
	}

	ingress, ok := lb["ingress"].([]any)
	if !ok {
		return endpoints
	}

	for _, i := range ingress {
		ing, ok := i.(map[string]any)
		if !ok {
			continue
		}
		if ip, _ := ing["ip"].(string); ip != "" {
			endpoints = append(endpoints, ip)
		}
		if hostname, _ := ing["hostname"].(string); hostname != "" {
			endpoints = append(endpoints, hostname)
		}
	}

	return endpoints
}

// collectManualEndpointsPerEPS finds endpoints without targetRef per EndpointSlice.
// Returns map of EndpointSlice → addresses for External node creation.
func (m *ServiceMatcher) collectManualEndpointsPerEPS(endpointSlices []*topology.Node) map[*topology.Node][]string {
	result := make(map[*topology.Node][]string)

	for _, eps := range endpointSlices {
		addresses := manualEndpointAddresses(objectMaps(eps.Object["endpoints"]))
		if len(addresses) > 0 {
			result[eps] = addresses
		}
	}

	return result
}

func manualEndpointAddresses(endpoints []map[string]any) []string {
	var addresses []string
	for _, endpoint := range endpoints {
		if _, hasTargetRef := endpoint["targetRef"]; hasTargetRef {
			continue
		}
		items, ok := endpoint["addresses"].([]any)
		if !ok {
			continue
		}
		for _, item := range items {
			if address, ok := item.(string); ok {
				addresses = append(addresses, address)
			}
		}
	}
	return addresses
}

// isHeadless checks if service is headless (clusterIP=None).
func (m *ServiceMatcher) isHeadless(spec map[string]any) bool {
	clusterIP, _ := spec["clusterIP"].(string)
	return clusterIP == "None"
}

// ensure ServiceMatcher implements Matcher interface
var _ topology.Matcher = (*ServiceMatcher)(nil)
