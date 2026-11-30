// Package matchers provides resource relationship discovery implementations.
// This file implements ConfigMatcher for ConfigMap and Secret resources.
// Uses reverse search to find workloads referencing config resources.
package matchers

import (
	"context"
	"fmt"

	"vortilis.com/vorpilot/internal/core/topology"
)

// ConfigMatcher discovers relations for ConfigMap and Secret resources.
type ConfigMatcher struct{}

// NewConfigMatcher creates a new ConfigMatcher.
func NewConfigMatcher() *ConfigMatcher {
	return &ConfigMatcher{}
}

// Kinds returns the resource kinds this matcher handles.
func (m *ConfigMatcher) Kinds() []string {
	return []string{"ConfigMap", "Secret"}
}

// Match finds related resources for a ConfigMap or Secret node.
// Relations:
// - Up (reverse): Workloads using this config (only for root node, depth=0)
//
// Reverse search is ONLY performed when this ConfigMap/Secret is the entry point (depth=0).
// When discovered as a dependency (depth>0), we skip reverse search to avoid graph explosion.
// Example: Deployment -> Secret -> [skip finding all other Deployments using this Secret]
func (m *ConfigMatcher) Match(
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

	// Enrich root node with summary (before depth check)
	if opts.CurrentDepth == 0 {
		switch node.Kind {
		case "Secret":
			EnrichSecretSummary(node)
		case "ConfigMap":
			EnrichConfigMapSummary(node)
		}
	}

	// Skip reverse search for non-root nodes (depth > 0)
	// This prevents graph explosion when a shared Secret/ConfigMap is discovered
	if opts.CurrentDepth > 0 {
		return result, nil
	}

	configName := node.Name
	namespace := node.Namespace
	isSecret := node.Kind == "Secret"

	// List ALL workload types in parallel
	listRequests := []topology.ListRequest{
		{Key: "deployments", ResourceType: "deployments", Namespace: namespace},
		{Key: "statefulsets", ResourceType: "statefulsets", Namespace: namespace},
		{Key: "daemonsets", ResourceType: "daemonsets", Namespace: namespace},
		{Key: "cronjobs", ResourceType: "cronjobs", Namespace: namespace},
		{Key: "jobs", ResourceType: "jobs", Namespace: namespace},
	}

	// Execute all Lists in parallel
	results, errors := crawler.ListResourcesMultiple(ctx, listRequests, opts.MaxConcurrent)
	result.Errors = append(result.Errors, errors...)

	// Filter each result for references to this config (CPU-bound, no I/O)
	for _, workloads := range results {
		for _, workload := range workloads {
			if m.referencesConfig(workload, configName, isSecret) {
				result.Nodes = append(result.Nodes, workload)
				result.Edges = append(result.Edges, &topology.Edge{
					ID:       topology.MakeEdgeID(workload.ID, node.ID, topology.RelationUsesConfig),
					Source:   workload.ID,
					Target:   node.ID,
					Relation: topology.RelationUsesConfig,
					Style:    topology.StyleForRelation(topology.RelationUsesConfig),
				})
			}
		}
	}

	return result, nil
}

// referencesConfig checks if workload references the given config.
// Search locations:
// - containers[].env[].valueFrom.configMapKeyRef/secretKeyRef
// - containers[].envFrom[].configMapRef/secretRef
// - volumes[].configMap/secret
// - volumes[].projected.sources[].configMap/secret
// - initContainers (same as containers)
// - imagePullSecrets[] (Secrets only)
func (m *ConfigMatcher) referencesConfig(workload *topology.Node, configName string, isSecret bool) bool {
	spec := m.getWorkloadSpec(workload)
	if spec == nil {
		return false
	}

	for _, containerField := range []string{"containers", "initContainers"} {
		for _, container := range objectMaps(spec[containerField]) {
			if m.containerReferencesConfig(container, configName, isSecret) {
				return true
			}
		}
	}
	for _, volume := range objectMaps(spec["volumes"]) {
		if m.volumeReferencesConfig(volume, configName, isSecret) {
			return true
		}
	}
	return isSecret && mapsContainString(objectMaps(spec["imagePullSecrets"]), configName, "name")
}

// containerReferencesConfig checks if container references the config.
func (m *ConfigMatcher) containerReferencesConfig(container map[string]any, configName string, isSecret bool) bool {
	keyRef, objectRef := "configMapKeyRef", "configMapRef"
	if isSecret {
		keyRef, objectRef = "secretKeyRef", "secretRef"
	}
	return mapsContainString(objectMaps(container["env"]), configName, "valueFrom", keyRef, "name") ||
		mapsContainString(objectMaps(container["envFrom"]), configName, objectRef, "name")
}

// volumeReferencesConfig checks if volume references the config.
func (m *ConfigMatcher) volumeReferencesConfig(volume map[string]any, configName string, isSecret bool) bool {
	volumeKey, volumeNameKey, projectedKey := "configMap", "name", "configMap"
	if isSecret {
		volumeKey, volumeNameKey, projectedKey = "secret", "secretName", "secret"
	}
	if nestedString(volume, volumeKey, volumeNameKey) == configName {
		return true
	}
	return mapsContainString(
		objectMaps(nestedValue(volume, "projected", "sources")), configName, projectedKey, "name",
	)
}

func objectMaps(value any) []map[string]any {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if object, ok := item.(map[string]any); ok {
			result = append(result, object)
		}
	}
	return result
}

func mapsContainString(items []map[string]any, expected string, path ...string) bool {
	for _, item := range items {
		if nestedString(item, path...) == expected {
			return true
		}
	}
	return false
}

func nestedString(object map[string]any, path ...string) string {
	value, _ := nestedValue(object, path...).(string)
	return value
}

func nestedValue(object map[string]any, path ...string) any {
	var current any = object
	for _, key := range path {
		currentMap, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = currentMap[key]
	}
	return current
}

// getWorkloadSpec returns the pod spec from workload object.
func (m *ConfigMatcher) getWorkloadSpec(node *topology.Node) map[string]any {
	obj := node.Object
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return nil
	}

	switch node.Kind {
	case "CronJob":
		// spec.jobTemplate.spec.template.spec
		jobTemplate, ok := spec["jobTemplate"].(map[string]any)
		if !ok {
			return nil
		}
		jobSpec, ok := jobTemplate["spec"].(map[string]any)
		if !ok {
			return nil
		}
		template, ok := jobSpec["template"].(map[string]any)
		if !ok {
			return nil
		}
		podSpec, _ := template["spec"].(map[string]any)
		return podSpec

	default:
		// Deployment, StatefulSet, DaemonSet, ReplicaSet, Job
		// spec.template.spec
		template, ok := spec["template"].(map[string]any)
		if !ok {
			return nil
		}
		podSpec, _ := template["spec"].(map[string]any)
		return podSpec
	}
}

// EnrichSecretSummary populates Summary and adjusts Group for Secret nodes.
func EnrichSecretSummary(node *topology.Node) {
	if node.Kind != "Secret" {
		return
	}

	secretType, _ := node.Object["type"].(string)
	if secretType == "" {
		secretType = "Opaque"
	}

	// Set secretType display name
	switch secretType {
	case "kubernetes.io/service-account-token":
		node.Summary["secretType"] = "ServiceAccountToken"
		node.Group = topology.GroupIdentity
	case "kubernetes.io/tls":
		node.Summary["secretType"] = "TLSCertificate"
		// GroupConfig (default)
	case "kubernetes.io/dockerconfigjson", "kubernetes.io/dockercfg":
		node.Summary["secretType"] = "ImagePullSecret"
		// GroupConfig (default)
	case "kubernetes.io/basic-auth":
		node.Summary["secretType"] = "BasicAuth"
		node.Group = topology.GroupIdentity
	case "kubernetes.io/ssh-auth":
		node.Summary["secretType"] = "SSHKey"
		node.Group = topology.GroupIdentity
	default:
		node.Summary["secretType"] = "Opaque"
	}

	// Key count
	if data, ok := node.Object["data"].(map[string]any); ok {
		node.Summary["keyCount"] = fmt.Sprintf("%d", len(data))
	}

	// Immutable flag
	if immutable, ok := node.Object["immutable"].(bool); ok && immutable {
		node.Summary["immutable"] = "true"
	}
}

// EnrichConfigMapSummary populates Summary for ConfigMap nodes.
func EnrichConfigMapSummary(node *topology.Node) {
	if node.Kind != "ConfigMap" {
		return
	}

	count := 0
	if data, ok := node.Object["data"].(map[string]any); ok {
		count += len(data)
	}
	if binaryData, ok := node.Object["binaryData"].(map[string]any); ok {
		count += len(binaryData)
	}
	node.Summary["keyCount"] = fmt.Sprintf("%d", count)

	if immutable, ok := node.Object["immutable"].(bool); ok && immutable {
		node.Summary["immutable"] = "true"
	}
}

// ensure ConfigMatcher implements Matcher interface
var _ topology.Matcher = (*ConfigMatcher)(nil)
