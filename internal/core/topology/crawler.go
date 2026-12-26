// Package topology provides resource dependency graph building.
// This file implements ResourceCrawler for K8s API interaction.
package topology

import (
	"context"
	"fmt"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"

	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// GatewayAPIGroup is the group of the Gateway API. Its types go by their full
// name everywhere here: Istio has a "gateways" of its own.
const GatewayAPIGroup = "gateway.networking.k8s.io"

// ResourceCrawler provides K8s API access for topology building.
// It wraps ClusterManager and dynamicClient for resource fetching and parsing.
type ResourceCrawler struct {
	clusterManager *kubernetes.ClusterManager
	clusterID      string
	logger         *logpkg.Logger
}

// NewResourceCrawler creates a crawler for the given cluster.
func NewResourceCrawler(
	clusterManager *kubernetes.ClusterManager,
	clusterID string,
	logger *logpkg.Logger,
) *ResourceCrawler {
	return &ResourceCrawler{
		clusterManager: clusterManager,
		clusterID:      clusterID,
		logger:         logger,
	}
}

// GetResource fetches a single resource by type/namespace/name.
// resourceType is the plural form: "deployments", "services", "pods".
// For cluster-scoped resources, namespace should be empty string.
func (c *ResourceCrawler) GetResource(
	ctx context.Context,
	resourceType, namespace, name string,
) (*Node, error) {
	// Get dynamic client for cluster
	dynamicClient, err := c.getDynamicClient(ctx)
	if err != nil {
		return nil, err
	}

	// Parse GVR
	gvr, err := c.clusterManager.ParseGVRContext(ctx, c.clusterID, resourceType)
	if err != nil {
		return nil, fmt.Errorf("failed to parse resource type %q: %w", resourceType, err)
	}

	// Create resource interface
	var resourceInterface dynamic.ResourceInterface
	if namespace != "" {
		resourceInterface = dynamicClient.Resource(gvr).Namespace(namespace)
	} else {
		resourceInterface = dynamicClient.Resource(gvr)
	}

	// Get the resource
	obj, err := resourceInterface.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to get resource %s/%s/%s: %w", resourceType, namespace, name, err)
	}

	// Convert to Node
	return c.unstructuredToNode(obj, resourceType), nil
}

// ListResources fetches resources with optional label selector.
// For cluster-scoped resources, namespace should be empty string.
func (c *ResourceCrawler) ListResources(
	ctx context.Context,
	resourceType, namespace, labelSelector string,
) ([]*Node, error) {
	// Get dynamic client for cluster
	dynamicClient, err := c.getDynamicClient(ctx)
	if err != nil {
		return nil, err
	}

	// Parse GVR
	gvr, err := c.clusterManager.ParseGVRContext(ctx, c.clusterID, resourceType)
	if err != nil {
		return nil, fmt.Errorf("failed to parse resource type %q: %w", resourceType, err)
	}

	// Create resource interface
	var resourceInterface dynamic.ResourceInterface
	if namespace != "" {
		resourceInterface = dynamicClient.Resource(gvr).Namespace(namespace)
	} else {
		resourceInterface = dynamicClient.Resource(gvr)
	}

	// List options
	listOpts := metav1.ListOptions{}
	if labelSelector != "" {
		listOpts.LabelSelector = labelSelector
	}

	// List resources
	list, err := resourceInterface.List(ctx, listOpts)
	if err != nil {
		return nil, fmt.Errorf("failed to list resources %s in %s: %w", resourceType, namespace, err)
	}

	// Convert to Nodes
	nodes := make([]*Node, 0, len(list.Items))
	for i := range list.Items {
		nodes = append(nodes, c.unstructuredToNode(&list.Items[i], resourceType))
	}

	return nodes, nil
}

// Serves says whether the cluster has the resource type.
func (c *ResourceCrawler) Serves(ctx context.Context, resourceType string) bool {
	return c.clusterManager.ServesType(ctx, c.clusterID, resourceType)
}

// ResourceTypeOf asks the cluster's discovery for the plural of a kind.
func (c *ResourceCrawler) ResourceTypeOf(ctx context.Context, group, kind string) (string, error) {
	plural, err := c.clusterManager.ResolveKindContext(ctx, c.clusterID, group, kind)
	if err != nil {
		return "", fmt.Errorf("failed to find the type of %s in %s: %w", kind, group, err)
	}
	return group + "." + plural, nil
}

// HasAny lists at most one object of a type the cluster serves.
func (c *ResourceCrawler) HasAny(ctx context.Context, resourceType string) (bool, error) {
	dynamicClient, err := c.getDynamicClient(ctx)
	if err != nil {
		return false, err
	}
	gvr, err := c.clusterManager.ParseGVRContext(ctx, c.clusterID, resourceType)
	if err != nil {
		return false, fmt.Errorf("failed to parse resource type %q: %w", resourceType, err)
	}
	list, err := dynamicClient.Resource(gvr).List(ctx, metav1.ListOptions{Limit: 1})
	if err != nil {
		return false, fmt.Errorf("failed to list resources %s: %w", resourceType, err)
	}
	return len(list.Items) > 0, nil
}

// ResourceRef identifies a resource for batch operations.
type ResourceRef struct {
	ResourceType string
	Namespace    string
	Name         string
	// Kind to call it by when it cannot be read; needed only when the type does
	// not tell: an operator's.
	Kind string
}

// GetResourcesBatch fetches multiple resources in parallel.
// Returns map[nodeID]*Node and slice of partial errors.
func (c *ResourceCrawler) GetResourcesBatch(
	ctx context.Context,
	requests []ResourceRef,
	maxConcurrent int,
) (map[string]*Node, []PartialError) {
	return getAll(ctx, c, requests, maxConcurrent)
}

// ListRequest describes a List operation for parallel execution.
type ListRequest struct {
	Key           string // unique key for result map
	ResourceType  string
	Namespace     string
	LabelSelector string
}

// ListResourcesMultiple runs multiple List operations in parallel.
// Useful for reverse searches (find all Services, Ingresses, etc.)
func (c *ResourceCrawler) ListResourcesMultiple(
	ctx context.Context,
	requests []ListRequest,
	maxConcurrent int,
) (map[string][]*Node, []PartialError) {
	return listAll(ctx, c, requests, maxConcurrent)
}

// OwnerRef represents parsed ownerReference.
type OwnerRef struct {
	APIVersion string
	Kind       string
	Name       string
	UID        string
}

// ParseOwnerReferences extracts owner info from resource object.
func (c *ResourceCrawler) ParseOwnerReferences(obj map[string]any) []OwnerRef {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return nil
	}

	ownerRefs, ok := metadata["ownerReferences"].([]any)
	if !ok {
		return nil
	}

	result := make([]OwnerRef, 0, len(ownerRefs))
	for _, ref := range ownerRefs {
		refMap, ok := ref.(map[string]any)
		if !ok {
			continue
		}

		owner := OwnerRef{}
		if v, ok := refMap["apiVersion"].(string); ok {
			owner.APIVersion = v
		}
		if v, ok := refMap["kind"].(string); ok {
			owner.Kind = v
		}
		if v, ok := refMap["name"].(string); ok {
			owner.Name = v
		}
		if v, ok := refMap["uid"].(string); ok {
			owner.UID = v
		}
		result = append(result, owner)
	}

	return result
}

// ParseLabels extracts labels from resource metadata.
func (c *ResourceCrawler) ParseLabels(obj map[string]any) map[string]string {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return nil
	}

	labels, ok := metadata["labels"].(map[string]any)
	if !ok {
		return nil
	}

	result := make(map[string]string, len(labels))
	for k, v := range labels {
		if strVal, ok := v.(string); ok {
			result[k] = strVal
		}
	}

	return result
}

// ParsePodTemplateLabels extracts labels from spec.template.metadata.labels.
// Used for workloads (Deployment, StatefulSet, etc.) to get Pod labels
// that Services use for selector matching.
func (c *ResourceCrawler) ParsePodTemplateLabels(obj map[string]any) map[string]string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return nil
	}

	template, ok := spec["template"].(map[string]any)
	if !ok {
		return nil
	}

	metadata, ok := template["metadata"].(map[string]any)
	if !ok {
		return nil
	}

	labels, ok := metadata["labels"].(map[string]any)
	if !ok {
		return nil
	}

	result := make(map[string]string, len(labels))
	for k, v := range labels {
		if strVal, ok := v.(string); ok {
			result[k] = strVal
		}
	}

	return result
}

// ParseSelector extracts selector from spec (matchLabels).
// Looks for spec.selector.matchLabels or spec.selector (simple map).
func (c *ResourceCrawler) ParseSelector(obj map[string]any) map[string]string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return nil
	}

	selector, ok := spec["selector"].(map[string]any)
	if !ok {
		return nil
	}

	// Try matchLabels first (Deployments, StatefulSets, etc.)
	if matchLabels, ok := selector["matchLabels"].(map[string]any); ok {
		return c.mapToStringMap(matchLabels)
	}

	// Try simple selector (Services)
	return c.mapToStringMap(selector)
}

// MatchSelector checks if labels satisfy selector.
// All selector key-value pairs must be present in labels.
func (c *ResourceCrawler) MatchSelector(labels, selector map[string]string) bool {
	if len(selector) == 0 {
		return false // Empty selector matches nothing
	}

	for key, val := range selector {
		if labels[key] != val {
			return false
		}
	}

	return true
}

// KindToResourceType converts Kind to resource type (plural).
// "Deployment" → "deployments", "NetworkPolicy" → "networkpolicies"
func (c *ResourceCrawler) KindToResourceType(kind string) string {
	// Common mappings
	kindToResource := map[string]string{
		// Core resources
		"Pod":                   "pods",
		"Service":               "services",
		"ConfigMap":             "configmaps",
		"Secret":                "secrets",
		"Namespace":             "namespaces",
		"Node":                  "nodes",
		"PersistentVolume":      "persistentvolumes",
		"PersistentVolumeClaim": "persistentvolumeclaims",
		"ServiceAccount":        "serviceaccounts",
		"Endpoints":             "endpoints",
		"EndpointSlice":         "endpointslices",
		// Apps resources
		"Deployment":  "deployments",
		"ReplicaSet":  "replicasets",
		"StatefulSet": "statefulsets",
		"DaemonSet":   "daemonsets",
		// Batch resources
		"Job":     "jobs",
		"CronJob": "cronjobs",
		// Networking resources
		"Ingress":       "ingresses",
		"IngressClass":  "ingressclasses",
		"NetworkPolicy": "networkpolicies",
		"GatewayClass":  GatewayAPIGroup + ".gatewayclasses",
		"Gateway":       GatewayAPIGroup + ".gateways",
		"ListenerSet":   GatewayAPIGroup + ".listenersets",
		"HTTPRoute":     GatewayAPIGroup + ".httproutes",
		"GRPCRoute":     GatewayAPIGroup + ".grpcroutes",
		"TLSRoute":      GatewayAPIGroup + ".tlsroutes",
		"TCPRoute":      GatewayAPIGroup + ".tcproutes",
		"UDPRoute":      GatewayAPIGroup + ".udproutes",
		// RBAC resources
		"Role":               "roles",
		"ClusterRole":        "clusterroles",
		"RoleBinding":        "rolebindings",
		"ClusterRoleBinding": "clusterrolebindings",
		// Storage resources
		"StorageClass": "storageclasses",
		// Autoscaling resources
		"HorizontalPodAutoscaler": "horizontalpodautoscalers",
		// Policy resources
		"PodDisruptionBudget": "poddisruptionbudgets",
		// Webhook resources
		"ValidatingWebhookConfiguration": "validatingwebhookconfigurations",
		"MutatingWebhookConfiguration":   "mutatingwebhookconfigurations",
	}

	if resourceType, ok := kindToResource[kind]; ok {
		return resourceType
	}

	// Fallback: lowercase and add 's'
	// This is a simplified conversion that works for many resources
	lower := strings.ToLower(kind)
	if strings.HasSuffix(lower, "s") {
		return lower + "es"
	}
	if strings.HasSuffix(lower, "y") {
		return lower[:len(lower)-1] + "ies"
	}
	return lower + "s"
}

// ResourceTypeToKind converts resource type to Kind.
// "deployments" → "Deployment"
func (c *ResourceCrawler) ResourceTypeToKind(resourceType string) string {
	// Common mappings
	resourceToKind := map[string]string{
		// Core resources
		"pods":                   "Pod",
		"services":               "Service",
		"configmaps":             "ConfigMap",
		"secrets":                "Secret",
		"namespaces":             "Namespace",
		"nodes":                  "Node",
		"persistentvolumes":      "PersistentVolume",
		"persistentvolumeclaims": "PersistentVolumeClaim",
		"serviceaccounts":        "ServiceAccount",
		"endpoints":              "Endpoints",
		"endpointslices":         "EndpointSlice",
		// Apps resources
		"deployments":  "Deployment",
		"replicasets":  "ReplicaSet",
		"statefulsets": "StatefulSet",
		"daemonsets":   "DaemonSet",
		// Batch resources
		"jobs":     "Job",
		"cronjobs": "CronJob",
		// Networking resources
		"ingresses":       "Ingress",
		"ingressclasses":  "IngressClass",
		"networkpolicies": "NetworkPolicy",

		GatewayAPIGroup + ".gatewayclasses": "GatewayClass",
		GatewayAPIGroup + ".gateways":       "Gateway",
		GatewayAPIGroup + ".listenersets":   "ListenerSet",
		GatewayAPIGroup + ".httproutes":     "HTTPRoute",
		GatewayAPIGroup + ".grpcroutes":     "GRPCRoute",
		GatewayAPIGroup + ".tlsroutes":      "TLSRoute",
		GatewayAPIGroup + ".tcproutes":      "TCPRoute",
		GatewayAPIGroup + ".udproutes":      "UDPRoute",
		// RBAC resources
		"roles":               "Role",
		"clusterroles":        "ClusterRole",
		"rolebindings":        "RoleBinding",
		"clusterrolebindings": "ClusterRoleBinding",
		// Storage resources
		"storageclasses": "StorageClass",
		// Autoscaling resources
		"horizontalpodautoscalers": "HorizontalPodAutoscaler",
		// Policy resources
		"poddisruptionbudgets": "PodDisruptionBudget",
		// Webhook resources
		"validatingwebhookconfigurations": "ValidatingWebhookConfiguration",
		"mutatingwebhookconfigurations":   "MutatingWebhookConfiguration",
	}

	if kind, ok := resourceToKind[resourceType]; ok {
		return kind
	}

	// Fallback: capitalize first letter and remove trailing 's'
	if resourceType == "" {
		return ""
	}
	kind := strings.TrimSuffix(resourceType, "s")
	if len(kind) == 0 {
		return resourceType
	}
	return strings.ToUpper(string(kind[0])) + kind[1:]
}

// getDynamicClient returns dynamic client for the cluster.
// ctx is used for impersonation (OIDC identity from gRPC context).
func (c *ResourceCrawler) getDynamicClient(ctx context.Context) (dynamic.Interface, error) {
	// Eager Background build: impersonation (OIDC from ctx) stamped inside
	// GetExecRestConfig; fork-RT no longer used.
	restConfig, err := c.clusterManager.GetExecRestConfig(ctx, c.clusterID, kubernetes.ExecIntentBackground)
	if err != nil {
		return nil, fmt.Errorf("failed to get rest config for cluster %s: %w", c.clusterID, err)
	}

	// Create dynamic client
	dynamicClient, err := dynamic.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create dynamic client for cluster %s: %w", c.clusterID, err)
	}

	return dynamicClient, nil
}

// unstructuredToNode converts unstructured object to Node.
func (c *ResourceCrawler) unstructuredToNode(obj *unstructured.Unstructured, resourceType string) *Node {
	kind := obj.GetKind()
	if kind == "" {
		kind = c.ResourceTypeToKind(resourceType)
	}

	// Parse API group and version
	gv := obj.GetAPIVersion()
	apiGroup, apiVersion := parseAPIVersion(gv)

	node := &Node{
		ID:         MakeNodeID(kind, obj.GetNamespace(), obj.GetName()),
		Kind:       kind,
		Name:       obj.GetName(),
		Namespace:  obj.GetNamespace(),
		APIGroup:   apiGroup,
		APIVersion: apiVersion,
		Group:      NodeGroupOf(kind),
		Status:     StatusUnknown, // Will be determined by matchers
		Summary:    make(map[string]string),
		Object:     obj.Object,
	}

	return node
}

// parseAPIVersion splits "apps/v1" into ("apps", "v1") or "v1" into ("", "v1").
func parseAPIVersion(apiVersion string) (group, version string) {
	parts := strings.Split(apiVersion, "/")
	if len(parts) == 2 {
		return parts[0], parts[1]
	}
	return "", apiVersion
}

// NodeGroupOf returns the visual group of a kind.
func NodeGroupOf(kind string) NodeGroup {
	switch kind {
	case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet",
		"Pod", "Job", "CronJob":
		return GroupWorkload
	case "Service", "Ingress", "IngressClass", "NetworkPolicy",
		"Endpoints", "EndpointSlice",
		"GatewayClass", "Gateway", "ListenerSet",
		"HTTPRoute", "GRPCRoute", "TLSRoute", "TCPRoute", "UDPRoute",
		"ValidatingWebhookConfiguration", "MutatingWebhookConfiguration":
		return GroupNetwork
	case "ConfigMap", "Secret":
		return GroupConfig
	case "PersistentVolumeClaim", "PersistentVolume", "StorageClass":
		return GroupStorage
	case "ServiceAccount", "Role", "ClusterRole",
		"RoleBinding", "ClusterRoleBinding":
		return GroupIdentity
	case "HorizontalPodAutoscaler", "PodDisruptionBudget":
		return GroupScaling
	default:
		return GroupUnspecified
	}
}

// mapToStringMap converts map[string]any to map[string]string.
func (c *ResourceCrawler) mapToStringMap(m map[string]any) map[string]string {
	result := make(map[string]string, len(m))
	for k, v := range m {
		if strVal, ok := v.(string); ok {
			result[k] = strVal
		}
	}
	return result
}

// classifyError converts error to ErrorCode.
func classifyError(err error) ErrorCode {
	if err == nil {
		return ErrorUnknown
	}

	errStr := err.Error()
	switch {
	case strings.Contains(errStr, "not found") || strings.Contains(errStr, "could not find the requested resource"):
		return ErrorNotFound
	case strings.Contains(errStr, "forbidden") || strings.Contains(errStr, "403"):
		return ErrorForbidden
	case strings.Contains(errStr, "timeout") || strings.Contains(errStr, "deadline exceeded"):
		return ErrorTimeout
	case strings.Contains(errStr, "500") || strings.Contains(errStr, "server error"):
		return ErrorAPIError
	default:
		return ErrorUnknown
	}
}
