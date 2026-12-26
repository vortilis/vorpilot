// Package matchers provides test helpers for matcher unit tests.
package matchers

import (
	"context"
	"fmt"

	"vortilis.com/vorpilot/internal/core/topology"
)

// MockCrawler is a configurable mock for ResourceCrawler.
// It allows tests to specify expected responses without real K8s cluster.
// Implements topology.Crawler interface.
type MockCrawler struct {
	// GetResourceFunc returns mock response for GetResource calls
	GetResourceFunc func(ctx context.Context, resourceType, namespace, name string) (*topology.Node, error)

	// ListResourcesFunc returns mock response for ListResources calls
	ListResourcesFunc func(ctx context.Context, resourceType, namespace, labelSelector string) ([]*topology.Node, error)

	// GetResourcesBatchFunc returns mock response for batch GET calls
	GetResourcesBatchFunc func(ctx context.Context, requests []topology.ResourceRef, maxConcurrent int) (map[string]*topology.Node, []topology.PartialError)

	// ListResourcesMultipleFunc returns mock response for batch LIST calls
	ListResourcesMultipleFunc func(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError)

	// ServesFunc says which types the cluster has; nil: none beyond the usual
	ServesFunc func(resourceType string) bool

	// ParseOwnerReferencesFunc extracts owner refs from object
	ParseOwnerReferencesFunc func(obj map[string]any) []topology.OwnerRef

	// ParseLabelsFunc extracts labels from object
	ParseLabelsFunc func(obj map[string]any) map[string]string

	// ParsePodTemplateLabelsFunc extracts labels from spec.template.metadata.labels
	ParsePodTemplateLabelsFunc func(obj map[string]any) map[string]string

	// ParseSelectorFunc extracts selector from object spec
	ParseSelectorFunc func(obj map[string]any) map[string]string

	// MatchSelectorFunc checks if labels match selector
	MatchSelectorFunc func(labels, selector map[string]string) bool

	// KindToResourceTypeFunc converts Kind to resource type
	KindToResourceTypeFunc func(kind string) string

	// ResourceTypeToKindFunc converts resource type to Kind
	ResourceTypeToKindFunc func(resourceType string) string
}

// ensure MockCrawler implements topology.Crawler
var _ topology.Crawler = (*MockCrawler)(nil)

// GetResource implements topology.Crawler.
func (m *MockCrawler) GetResource(ctx context.Context, resourceType, namespace, name string) (*topology.Node, error) {
	if m.GetResourceFunc != nil {
		return m.GetResourceFunc(ctx, resourceType, namespace, name)
	}
	return nil, fmt.Errorf("resource not found: %s/%s/%s", resourceType, namespace, name)
}

// ListResources implements topology.Crawler.
func (m *MockCrawler) ListResources(ctx context.Context, resourceType, namespace, labelSelector string) ([]*topology.Node, error) {
	if m.ListResourcesFunc != nil {
		return m.ListResourcesFunc(ctx, resourceType, namespace, labelSelector)
	}
	return nil, nil
}

// GetResourcesBatch implements topology.Crawler.
func (m *MockCrawler) GetResourcesBatch(ctx context.Context, requests []topology.ResourceRef, maxConcurrent int) (map[string]*topology.Node, []topology.PartialError) {
	if m.GetResourcesBatchFunc != nil {
		return m.GetResourcesBatchFunc(ctx, requests, maxConcurrent)
	}
	return make(map[string]*topology.Node), nil
}

// ListResourcesMultiple implements topology.Crawler.
func (m *MockCrawler) ListResourcesMultiple(ctx context.Context, requests []topology.ListRequest, maxConcurrent int) (map[string][]*topology.Node, []topology.PartialError) {
	if m.ListResourcesMultipleFunc != nil {
		return m.ListResourcesMultipleFunc(ctx, requests, maxConcurrent)
	}
	return make(map[string][]*topology.Node), nil
}

// Serves implements topology.Crawler.
func (m *MockCrawler) Serves(_ context.Context, resourceType string) bool {
	return m.ServesFunc != nil && m.ServesFunc(resourceType)
}

// HasAny implements topology.Crawler.
func (m *MockCrawler) HasAny(context.Context, string) (bool, error) {
	return false, nil
}

// ResourceTypeOf implements topology.Crawler.
func (m *MockCrawler) ResourceTypeOf(_ context.Context, group, kind string) (string, error) {
	return "", fmt.Errorf("no %s in %s", kind, group)
}

// ParseOwnerReferences implements topology.Crawler.
func (m *MockCrawler) ParseOwnerReferences(obj map[string]any) []topology.OwnerRef {
	if m.ParseOwnerReferencesFunc != nil {
		return m.ParseOwnerReferencesFunc(obj)
	}
	return parseOwnerRefsDefault(obj)
}

// ParseLabels implements topology.Crawler.
func (m *MockCrawler) ParseLabels(obj map[string]any) map[string]string {
	if m.ParseLabelsFunc != nil {
		return m.ParseLabelsFunc(obj)
	}
	return parseLabelsDefault(obj)
}

// ParsePodTemplateLabels implements topology.Crawler.
func (m *MockCrawler) ParsePodTemplateLabels(obj map[string]any) map[string]string {
	if m.ParsePodTemplateLabelsFunc != nil {
		return m.ParsePodTemplateLabelsFunc(obj)
	}
	return parsePodTemplateLabelsDefault(obj)
}

// ParseSelector implements topology.Crawler.
func (m *MockCrawler) ParseSelector(obj map[string]any) map[string]string {
	if m.ParseSelectorFunc != nil {
		return m.ParseSelectorFunc(obj)
	}
	return parseSelectorDefault(obj)
}

// MatchSelector implements topology.Crawler.
func (m *MockCrawler) MatchSelector(labels, selector map[string]string) bool {
	if m.MatchSelectorFunc != nil {
		return m.MatchSelectorFunc(labels, selector)
	}
	return matchSelectorDefault(labels, selector)
}

// KindToResourceType implements topology.Crawler.
func (m *MockCrawler) KindToResourceType(kind string) string {
	if m.KindToResourceTypeFunc != nil {
		return m.KindToResourceTypeFunc(kind)
	}
	return kindToResourceTypeDefault(kind)
}

// ResourceTypeToKind implements topology.Crawler.
func (m *MockCrawler) ResourceTypeToKind(resourceType string) string {
	if m.ResourceTypeToKindFunc != nil {
		return m.ResourceTypeToKindFunc(resourceType)
	}
	return resourceTypeToKindDefault(resourceType)
}

// parseOwnerRefsDefault is the default implementation for parsing owner references.
func parseOwnerRefsDefault(obj map[string]any) []topology.OwnerRef {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return nil
	}

	ownerRefs, ok := metadata["ownerReferences"].([]any)
	if !ok {
		return nil
	}

	var result []topology.OwnerRef
	for _, ref := range ownerRefs {
		refMap, ok := ref.(map[string]any)
		if !ok {
			continue
		}
		result = append(result, topology.OwnerRef{
			Kind: getString(refMap, "kind"),
			Name: getString(refMap, "name"),
			UID:  getString(refMap, "uid"),
		})
	}
	return result
}

// parseLabelsDefault is the default implementation for parsing labels.
func parseLabelsDefault(obj map[string]any) map[string]string {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return nil
	}

	labels, ok := metadata["labels"].(map[string]any)
	if !ok {
		return nil
	}

	result := make(map[string]string)
	for k, v := range labels {
		if strVal, ok := v.(string); ok {
			result[k] = strVal
		}
	}
	return result
}

// parsePodTemplateLabelsDefault extracts spec.template.metadata.labels from object.
func parsePodTemplateLabelsDefault(obj map[string]any) map[string]string {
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

	result := make(map[string]string)
	for k, v := range labels {
		if strVal, ok := v.(string); ok {
			result[k] = strVal
		}
	}
	return result
}

// parseSelectorDefault extracts spec.selector.matchLabels or spec.selector from object.
// Works for both Deployments (matchLabels) and Services (simple selector).
func parseSelectorDefault(obj map[string]any) map[string]string {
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
		result := make(map[string]string)
		for k, v := range matchLabels {
			if strVal, ok := v.(string); ok {
				result[k] = strVal
			}
		}
		return result
	}

	// Simple selector (Services)
	result := make(map[string]string)
	for k, v := range selector {
		if strVal, ok := v.(string); ok {
			result[k] = strVal
		}
	}
	return result
}

// matchSelectorDefault checks if labels match selector.
func matchSelectorDefault(labels, selector map[string]string) bool {
	if len(selector) == 0 {
		return false
	}
	for key, val := range selector {
		if labels[key] != val {
			return false
		}
	}
	return true
}

// kindToResourceTypeDefault is the default Kind to resource type mapping.
func kindToResourceTypeDefault(kind string) string {
	mapping := map[string]string{
		"Deployment":                     "deployments",
		"StatefulSet":                    "statefulsets",
		"DaemonSet":                      "daemonsets",
		"ReplicaSet":                     "replicasets",
		"Pod":                            "pods",
		"Service":                        "services",
		"ConfigMap":                      "configmaps",
		"Secret":                         "secrets",
		"ServiceAccount":                 "serviceaccounts",
		"PersistentVolumeClaim":          "persistentvolumeclaims",
		"PersistentVolume":               "persistentvolumes",
		"StorageClass":                   "storageclasses",
		"Ingress":                        "ingresses",
		"IngressClass":                   "ingressclasses",
		"Role":                           "roles",
		"ClusterRole":                    "clusterroles",
		"RoleBinding":                    "rolebindings",
		"ClusterRoleBinding":             "clusterrolebindings",
		"HorizontalPodAutoscaler":        "horizontalpodautoscalers",
		"PodDisruptionBudget":            "poddisruptionbudgets",
		"NetworkPolicy":                  "networkpolicies",
		"Job":                            "jobs",
		"CronJob":                        "cronjobs",
		"ValidatingWebhookConfiguration": "validatingwebhookconfigurations",
		"MutatingWebhookConfiguration":   "mutatingwebhookconfigurations",
	}
	if rt, ok := mapping[kind]; ok {
		return rt
	}
	return kind
}

// resourceTypeToKindDefault is the default resource type to Kind mapping.
func resourceTypeToKindDefault(resourceType string) string {
	mapping := map[string]string{
		"deployments":                     "Deployment",
		"statefulsets":                    "StatefulSet",
		"daemonsets":                      "DaemonSet",
		"replicasets":                     "ReplicaSet",
		"pods":                            "Pod",
		"services":                        "Service",
		"configmaps":                      "ConfigMap",
		"secrets":                         "Secret",
		"serviceaccounts":                 "ServiceAccount",
		"persistentvolumeclaims":          "PersistentVolumeClaim",
		"persistentvolumes":               "PersistentVolume",
		"storageclasses":                  "StorageClass",
		"ingresses":                       "Ingress",
		"ingressclasses":                  "IngressClass",
		"roles":                           "Role",
		"clusterroles":                    "ClusterRole",
		"rolebindings":                    "RoleBinding",
		"clusterrolebindings":             "ClusterRoleBinding",
		"horizontalpodautoscalers":        "HorizontalPodAutoscaler",
		"poddisruptionbudgets":            "PodDisruptionBudget",
		"networkpolicies":                 "NetworkPolicy",
		"jobs":                            "Job",
		"cronjobs":                        "CronJob",
		"validatingwebhookconfigurations": "ValidatingWebhookConfiguration",
		"mutatingwebhookconfigurations":   "MutatingWebhookConfiguration",
	}
	if kind, ok := mapping[resourceType]; ok {
		return kind
	}
	return resourceType
}

// getString safely gets a string from map.
func getString(m map[string]any, key string) string {
	if val, ok := m[key].(string); ok {
		return val
	}
	return ""
}

// MakeNode creates a Node with common fields.
func MakeNode(kind, namespace, name string) *topology.Node {
	return &topology.Node{
		ID:        topology.MakeNodeID(kind, namespace, name),
		Kind:      kind,
		Name:      name,
		Namespace: namespace,
		Summary:   make(map[string]string),
		Object:    make(map[string]any),
	}
}

// MakeDeployment creates a Deployment node with spec.
func MakeDeployment(namespace, name string, replicas int, labels map[string]string) *topology.Node {
	node := MakeNode("Deployment", namespace, name)
	node.Object = map[string]any{
		"metadata": map[string]any{
			"name":      name,
			"namespace": namespace,
		},
		"spec": map[string]any{
			"replicas": float64(replicas),
			"selector": map[string]any{
				"matchLabels": toAnyMap(labels),
			},
			"template": map[string]any{
				"metadata": map[string]any{
					"labels": toAnyMap(labels),
				},
				"spec": map[string]any{
					"containers": []any{
						map[string]any{
							"name":  "main",
							"image": "nginx:latest",
						},
					},
				},
			},
		},
	}
	return node
}

// MakePod creates a Pod node with owner reference.
func MakePod(namespace, name, ownerKind, ownerName string, labels map[string]string) *topology.Node {
	node := MakeNode("Pod", namespace, name)
	node.Object = map[string]any{
		"metadata": map[string]any{
			"name":      name,
			"namespace": namespace,
			"labels":    toAnyMap(labels),
			"ownerReferences": []any{
				map[string]any{
					"kind": ownerKind,
					"name": ownerName,
					"uid":  "test-uid",
				},
			},
		},
		"status": map[string]any{
			"phase": "Running",
		},
	}
	return node
}

// MakeService creates a Service node with selector.
func MakeService(namespace, name string, selector map[string]string) *topology.Node {
	node := MakeNode("Service", namespace, name)
	node.Object = map[string]any{
		"metadata": map[string]any{
			"name":      name,
			"namespace": namespace,
		},
		"spec": map[string]any{
			"selector": toAnyMap(selector),
			"type":     "ClusterIP",
			"ports": []any{
				map[string]any{
					"port":       float64(80),
					"targetPort": float64(8080),
				},
			},
		},
	}
	return node
}

// MakeConfigMap creates a ConfigMap node.
func MakeConfigMap(namespace, name string) *topology.Node {
	node := MakeNode("ConfigMap", namespace, name)
	node.Object = map[string]any{
		"metadata": map[string]any{
			"name":      name,
			"namespace": namespace,
		},
		"data": map[string]any{
			"key": "value",
		},
	}
	return node
}

// MakeSecret creates a Secret node.
func MakeSecret(namespace, name string) *topology.Node {
	node := MakeNode("Secret", namespace, name)
	node.Object = map[string]any{
		"metadata": map[string]any{
			"name":      name,
			"namespace": namespace,
		},
		"type": "Opaque",
	}
	return node
}

// MakeHPA creates an HPA node targeting a workload.
func MakeHPA(namespace, name, targetKind, targetName string) *topology.Node {
	node := MakeNode("HorizontalPodAutoscaler", namespace, name)
	node.Object = map[string]any{
		"metadata": map[string]any{
			"name":      name,
			"namespace": namespace,
		},
		"spec": map[string]any{
			"scaleTargetRef": map[string]any{
				"apiVersion": "apps/v1",
				"kind":       targetKind,
				"name":       targetName,
			},
			"minReplicas": float64(1),
			"maxReplicas": float64(10),
		},
	}
	return node
}

// MakeSecretWithType creates a Secret node with specific type.
func MakeSecretWithType(namespace, name, secretType string) *topology.Node {
	node := MakeNode("Secret", namespace, name)
	node.Object = map[string]any{
		"metadata": map[string]any{
			"name":      name,
			"namespace": namespace,
		},
		"type": secretType,
		"data": map[string]any{
			"key1": "dmFsdWUx", // base64 "value1"
		},
	}
	return node
}

// MakeTLSSecret creates a TLS Secret node.
func MakeTLSSecret(namespace, name string) *topology.Node {
	node := MakeSecretWithType(namespace, name, "kubernetes.io/tls")
	node.Object["data"] = map[string]any{
		"tls.crt": "Y2VydA==",
		"tls.key": "a2V5",
	}
	return node
}

// MakeServiceAccountTokenSecret creates a ServiceAccount token Secret.
func MakeServiceAccountTokenSecret(namespace, name, saName string) *topology.Node {
	node := MakeSecretWithType(namespace, name, "kubernetes.io/service-account-token")
	node.Object["metadata"] = map[string]any{
		"name":      name,
		"namespace": namespace,
		"annotations": map[string]any{
			"kubernetes.io/service-account.name": saName,
		},
	}
	return node
}

// MakeValidatingWebhookConfiguration creates a ValidatingWebhookConfiguration node.
// Webhooks are cluster-scoped, so namespace is empty.
func MakeValidatingWebhookConfiguration(name, serviceName, serviceNamespace string) *topology.Node {
	node := MakeNode("ValidatingWebhookConfiguration", "", name)
	node.Object = map[string]any{
		"metadata": map[string]any{
			"name": name,
		},
		"webhooks": []any{
			map[string]any{
				"name": "webhook1",
				"clientConfig": map[string]any{
					"service": map[string]any{
						"name":      serviceName,
						"namespace": serviceNamespace,
						"port":      float64(443),
					},
				},
				"failurePolicy": "Fail",
				"rules": []any{
					map[string]any{
						"apiGroups":  []any{""},
						"resources":  []any{"pods"},
						"operations": []any{"CREATE", "UPDATE"},
					},
				},
			},
		},
	}
	return node
}

// MakeMutatingWebhookConfiguration creates a MutatingWebhookConfiguration node.
func MakeMutatingWebhookConfiguration(name, serviceName, serviceNamespace string) *topology.Node {
	node := MakeNode("MutatingWebhookConfiguration", "", name)
	node.Object = map[string]any{
		"metadata": map[string]any{
			"name": name,
		},
		"webhooks": []any{
			map[string]any{
				"name": "webhook1",
				"clientConfig": map[string]any{
					"service": map[string]any{
						"name":      serviceName,
						"namespace": serviceNamespace,
						"port":      float64(443),
					},
				},
				"failurePolicy": "Ignore",
			},
		},
	}
	return node
}

// toAnyMap converts string map to any map.
func toAnyMap(m map[string]string) map[string]any {
	if m == nil {
		return nil
	}
	result := make(map[string]any)
	for k, v := range m {
		result[k] = v
	}
	return result
}

// DefaultBuildOptions returns default options for testing.
func DefaultBuildOptions() topology.BuildOptions {
	return topology.BuildOptions{
		MaxDepth:       2,
		MaxNodes:       100,
		MaxConcurrent:  5,
		IncludePods:    false,
		IncludeRBAC:    true,
		IncludeNetwork: true,
		IncludeStorage: true,
		IncludeConfig:  true,
		IncludeScaling: true,
	}
}
