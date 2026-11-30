// Package matchers provides resource relationship discovery implementations.
// This file implements WebhookMatcher for ValidatingWebhookConfiguration
// and MutatingWebhookConfiguration resources.
package matchers

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"vortilis.com/vorpilot/internal/core/objnum"
	"vortilis.com/vorpilot/internal/core/topology"
)

// WebhookMatcher discovers relations for webhook configuration resources.
type WebhookMatcher struct{}

// NewWebhookMatcher creates a new WebhookMatcher.
func NewWebhookMatcher() *WebhookMatcher {
	return &WebhookMatcher{}
}

// Kinds returns the resource kinds this matcher handles.
func (m *WebhookMatcher) Kinds() []string {
	return []string{"ValidatingWebhookConfiguration", "MutatingWebhookConfiguration"}
}

// serviceRef represents a reference to a Service from webhook config.
type serviceRef struct {
	Name      string
	Namespace string
	Port      int
}

// Match finds related resources for a webhook configuration node.
// Relations:
// - Down: Services referenced by webhooks (via clientConfig.service)
func (m *WebhookMatcher) Match(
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

	// Parse webhook services from object
	services := m.parseWebhookServices(node.Object)

	// Populate summary
	m.addSummary(node)

	if len(services) == 0 {
		return result, nil
	}

	// Build batch GET requests for services
	getRequests := make([]topology.ResourceRef, 0, len(services))
	for _, svc := range services {
		getRequests = append(getRequests, topology.ResourceRef{
			ResourceType: "services",
			Namespace:    svc.Namespace,
			Name:         svc.Name,
		})
	}

	// Execute batch GET
	nodes, errors := crawler.GetResourcesBatch(ctx, getRequests, opts.MaxConcurrent)
	result.Errors = append(result.Errors, errors...)

	for _, svcNode := range nodes {
		result.Nodes = append(result.Nodes, svcNode)
		result.Edges = append(result.Edges, &topology.Edge{
			ID:       topology.MakeEdgeID(node.ID, svcNode.ID, topology.RelationRoutes),
			Source:   node.ID,
			Target:   svcNode.ID,
			Relation: topology.RelationRoutes,
			Style:    topology.StyleForRelation(topology.RelationRoutes),
		})
	}

	return result, nil
}

// parseWebhookServices extracts service references from webhook configuration.
// Skips webhooks with URL-based clientConfig (external webhooks).
func (m *WebhookMatcher) parseWebhookServices(obj map[string]any) []serviceRef {
	webhooks, ok := obj["webhooks"].([]any)
	if !ok {
		return nil
	}

	// Use map to deduplicate services
	serviceMap := make(map[string]serviceRef)

	for _, w := range webhooks {
		webhook, ok := w.(map[string]any)
		if !ok {
			continue
		}

		clientConfig, ok := webhook["clientConfig"].(map[string]any)
		if !ok {
			continue
		}

		// Skip if URL-based (external webhook)
		if _, hasURL := clientConfig["url"].(string); hasURL {
			continue
		}

		service, ok := clientConfig["service"].(map[string]any)
		if !ok {
			continue
		}

		name, _ := service["name"].(string)
		namespace, _ := service["namespace"].(string)
		if name == "" || namespace == "" {
			continue
		}

		// Default HTTPS port; the field is int64 or float64.
		port := 443
		if p, ok := objnum.Int64(service["port"]); ok {
			port = int(p)
		}

		key := fmt.Sprintf("%s/%s", namespace, name)
		serviceMap[key] = serviceRef{
			Name:      name,
			Namespace: namespace,
			Port:      port,
		}
	}

	// Convert map to slice
	result := make([]serviceRef, 0, len(serviceMap))
	for _, svc := range serviceMap {
		result = append(result, svc)
	}
	return result
}

// addSummary populates the node's Summary with webhook information.
func (m *WebhookMatcher) addSummary(node *topology.Node) {
	webhooks, ok := node.Object["webhooks"].([]any)
	if !ok {
		return
	}

	// Count webhooks
	node.Summary["webhookCount"] = fmt.Sprintf("%d", len(webhooks))

	failurePolicies, resourceSet := webhookSummarySets(webhooks)
	setFailurePolicySummary(node, failurePolicies)
	setWebhookRulesSummary(node, resourceSet)
}

func webhookSummarySets(webhooks []any) (map[string]bool, map[string]bool) {
	failurePolicies := make(map[string]bool)
	resources := make(map[string]bool)
	for _, w := range webhooks {
		webhook, ok := w.(map[string]any)
		if !ok {
			continue
		}
		if policy, ok := webhook["failurePolicy"].(string); ok {
			failurePolicies[policy] = true
		}
		for _, rule := range objectMaps(webhook["rules"]) {
			for _, resource := range stringItems(rule["resources"]) {
				if resource != "*" {
					resources[resource] = true
				}
			}
		}
	}
	return failurePolicies, resources
}

func stringItems(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	strings := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			strings = append(strings, text)
		}
	}
	return strings
}

func setFailurePolicySummary(node *topology.Node, failurePolicies map[string]bool) {
	policies := make([]string, 0, len(failurePolicies))
	for p := range failurePolicies {
		policies = append(policies, p)
	}
	sort.Strings(policies)
	if len(policies) == 1 {
		node.Summary["failurePolicy"] = policies[0]
	} else if len(policies) > 1 {
		node.Summary["failurePolicy"] = "Mixed"
	}
}

func setWebhookRulesSummary(node *topology.Node, resourceSet map[string]bool) {
	if len(resourceSet) > 0 {
		resources := make([]string, 0, len(resourceSet))
		for r := range resourceSet {
			resources = append(resources, r)
		}
		sort.Strings(resources)
		node.Summary["rules"] = strings.Join(resources, ",")
	}
}

// ensure WebhookMatcher implements Matcher interface
var _ topology.Matcher = (*WebhookMatcher)(nil)
