// Package resources holds definitions and helper functions for working with
// Kubernetes resources in Scout.
//
// Fallback Static Mapping:
//
// This package provides a static fallback for parsing resource types into
// GroupVersionResource (GVR). The fallback is used when the Discovery API is
// unavailable or the cluster is unhealthy.
//
// 15 critical resources are supported:
//   - Core (v1): pods, services, namespaces, nodes, configmaps, secrets,
//     persistentvolumes, persistentvolumeclaims, endpoints
//   - Apps (apps/v1): deployments, replicasets, statefulsets, daemonsets
//   - Batch (batch/v1): jobs, cronjobs
//
// Usage example:
//
//	gvr, err := resources.ParseGVRFallback("pods")
//	if err != nil {
//	    // Resource is not in the fallback mapping
//	    return err
//	}
//	// gvr = {Group: "", Version: "v1", Resource: "pods"}
//
// The fallback does NOT support:
//   - Custom Resource Definitions (CRDs)
//   - Non-critical built-in resources (ingresses, limitranges, etc.)
//   - API aggregation resources
//
// For full resource support use the Discovery API through
// ClusterManager.ParseGVR(), which falls back to the static mapping automatically.
package resources

import (
	"fmt"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

// FallbackResourceTypeToGVR holds the minimal set of critical resources
// for graceful degradation when the Discovery API is unavailable.
//
// This map includes only basic Kubernetes resources that are critical for
// Scout's main operations. All resources use stable API versions (v1 for
// core, apps/v1, batch/v1).
//
// Supported resources:
//   - Core (v1): 9 resources - pods, services, namespaces, nodes, configmaps,
//     secrets, persistentvolumes, persistentvolumeclaims, endpoints
//   - Apps (apps/v1): 4 resources - deployments, replicasets, statefulsets, daemonsets
//   - Batch (batch/v1): 2 resources - jobs, cronjobs
//
// It does NOT include CRDs, non-critical resources, or API groups such as
// networking.k8s.io, rbac.authorization.k8s.io, etc.
var FallbackResourceTypeToGVR = map[string]schema.GroupVersionResource{
	// Core resources (v1) - an empty group means the "core" API group
	"pods":                   {Group: "", Version: "v1", Resource: "pods"},
	"services":               {Group: "", Version: "v1", Resource: "services"},
	"namespaces":             {Group: "", Version: "v1", Resource: "namespaces"},
	"nodes":                  {Group: "", Version: "v1", Resource: "nodes"},
	"configmaps":             {Group: "", Version: "v1", Resource: "configmaps"},
	"secrets":                {Group: "", Version: "v1", Resource: "secrets"},
	"persistentvolumes":      {Group: "", Version: "v1", Resource: "persistentvolumes"},
	"persistentvolumeclaims": {Group: "", Version: "v1", Resource: "persistentvolumeclaims"},
	"endpoints":              {Group: "", Version: "v1", Resource: "endpoints"},

	// Apps resources (apps/v1)
	"deployments":  {Group: "apps", Version: "v1", Resource: "deployments"},
	"replicasets":  {Group: "apps", Version: "v1", Resource: "replicasets"},
	"statefulsets": {Group: "apps", Version: "v1", Resource: "statefulsets"},
	"daemonsets":   {Group: "apps", Version: "v1", Resource: "daemonsets"},

	// Batch resources (batch/v1)
	"jobs":     {Group: "batch", Version: "v1", Resource: "jobs"},
	"cronjobs": {Group: "batch", Version: "v1", Resource: "cronjobs"},
}

// FallbackGroupResourceToGVR holds the extended fallback mapping
// with keys in the "{group}.{resource}" format.
//
// It is used to name the API group explicitly when resource names collide.
// For example, "events" exists in the core API (v1) and in events.k8s.io.
//
// Key for the core API: just "{resource}" (e.g., "pods")
// Key for other groups: "{group}.{resource}" (e.g., "apps.deployments")
var FallbackGroupResourceToGVR = map[string]schema.GroupVersionResource{
	// Core resources (v1) - key without a group
	"pods":                   {Group: "", Version: "v1", Resource: "pods"},
	"services":               {Group: "", Version: "v1", Resource: "services"},
	"namespaces":             {Group: "", Version: "v1", Resource: "namespaces"},
	"nodes":                  {Group: "", Version: "v1", Resource: "nodes"},
	"configmaps":             {Group: "", Version: "v1", Resource: "configmaps"},
	"secrets":                {Group: "", Version: "v1", Resource: "secrets"},
	"events":                 {Group: "", Version: "v1", Resource: "events"},
	"persistentvolumes":      {Group: "", Version: "v1", Resource: "persistentvolumes"},
	"persistentvolumeclaims": {Group: "", Version: "v1", Resource: "persistentvolumeclaims"},
	"endpoints":              {Group: "", Version: "v1", Resource: "endpoints"},

	// Apps resources - key with a group
	"apps.deployments":  {Group: "apps", Version: "v1", Resource: "deployments"},
	"apps.replicasets":  {Group: "apps", Version: "v1", Resource: "replicasets"},
	"apps.statefulsets": {Group: "apps", Version: "v1", Resource: "statefulsets"},
	"apps.daemonsets":   {Group: "apps", Version: "v1", Resource: "daemonsets"},

	// Batch resources - key with a group
	"batch.jobs":     {Group: "batch", Version: "v1", Resource: "jobs"},
	"batch.cronjobs": {Group: "batch", Version: "v1", Resource: "cronjobs"},

	// Events.k8s.io - the key case for the collision with core events
	"events.k8s.io.events": {Group: "events.k8s.io", Version: "v1", Resource: "events"},

	// Networking resources
	"networking.k8s.io.ingresses":       {Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"},
	"networking.k8s.io.networkpolicies": {Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"},
}

// ParseGVRFallback returns the GVR for a resource type from the fallback mapping.
// It supports two formats:
//   - Simple (legacy): "events", "pods" → uses FallbackResourceTypeToGVR
//   - Extended: "events.k8s.io.events", "apps.deployments" → uses FallbackGroupResourceToGVR
//
// The lookup is O(1) and works fully offline (no Kubernetes API calls).
//
// Parameters:
//   - resourceType: the resource type name (for example, "pods", "events.k8s.io.events")
//
// Returns:
//   - schema.GroupVersionResource: the GVR for the given resource type
//   - error: if the resource type is not found in the fallback mapping
//
// Examples:
//
//	gvr, _ := ParseGVRFallback("deployments")
//	// gvr = {Group: "apps", Version: "v1", Resource: "deployments"}
//
//	gvr, _ := ParseGVRFallback("events.k8s.io.events")
//	// gvr = {Group: "events.k8s.io", Version: "v1", Resource: "events"}
func ParseGVRFallback(resourceType string) (schema.GroupVersionResource, error) {
	// Check the extended format (contains a dot)
	if strings.Contains(resourceType, ".") {
		// Try to find it in FallbackGroupResourceToGVR
		if gvr, ok := FallbackGroupResourceToGVR[resourceType]; ok {
			return gvr, nil
		}
		// Not found - fall back to the simple map
	}

	// Simple format or fallback
	gvr, ok := FallbackResourceTypeToGVR[resourceType]
	if !ok {
		return schema.GroupVersionResource{}, fmt.Errorf(
			"resource type %q not found in fallback mapping (only %d critical resources supported)",
			resourceType, len(FallbackResourceTypeToGVR))
	}
	return gvr, nil
}

// fallbackKinds indexes FallbackGroupResourceToGVR by "{group}/{Kind}" (core:
// "/{Kind}"), the key a manifest names (apiVersion + kind). It points into the
// table above instead of repeating GVRs (kinds_test.go checks every entry
// resolves, in its own group); a Kind
// is matched together with its group, so a CRD reusing a built-in Kind in its
// own group never resolves to the built-in resource.
var fallbackKinds = map[string]string{
	"/Pod":                   "pods",
	"/Service":               "services",
	"/Namespace":             "namespaces",
	"/Node":                  "nodes",
	"/ConfigMap":             "configmaps",
	"/Secret":                "secrets",
	"/Event":                 "events",
	"/PersistentVolume":      "persistentvolumes",
	"/PersistentVolumeClaim": "persistentvolumeclaims",
	"/Endpoints":             "endpoints",

	"apps/Deployment":  "apps.deployments",
	"apps/ReplicaSet":  "apps.replicasets",
	"apps/StatefulSet": "apps.statefulsets",
	"apps/DaemonSet":   "apps.daemonsets",

	"batch/Job":     "batch.jobs",
	"batch/CronJob": "batch.cronjobs",

	"events.k8s.io/Event": "events.k8s.io.events",

	"networking.k8s.io/Ingress":       "networking.k8s.io.ingresses",
	"networking.k8s.io/NetworkPolicy": "networking.k8s.io.networkpolicies",
}

// FallbackResourceForKind returns the plural resource name of a Kind in a group
// from the static mapping; ok is false for a Kind the mapping does not hold.
func FallbackResourceForKind(group, kind string) (resource string, ok bool) {
	key, ok := fallbackKinds[group+"/"+kind]
	if !ok {
		return "", false
	}
	gvr, ok := FallbackGroupResourceToGVR[key]
	return gvr.Resource, ok
}

// fallbackClusterScoped are the cluster-scoped core resources of the fallback
// mapping; every other fallback resource is namespaced.
var fallbackClusterScoped = map[string]struct{}{
	"namespaces":        {},
	"nodes":             {},
	"persistentvolumes": {},
}

// FallbackNamespaced reports the scope of a fallback resource type in either
// format; ok is false when the type is not in the fallback mapping. It lets the
// scope of a static type be answered without a discovery fetch (the
// first watch of pods on a replica without discovery must not wait for one).
func FallbackNamespaced(resourceType string) (namespaced, ok bool) {
	gvr, err := ParseGVRFallback(resourceType)
	if err != nil {
		return false, false
	}
	_, clusterScoped := fallbackClusterScoped[gvr.Resource]
	return gvr.Group != "" || !clusterScoped, true
}

// FallbackResourceTypes returns all resource types supported by the fallback
// mapping. Useful for validation and documentation.
//
// The list is sorted alphabetically for consistency and easier debugging.
//
// Returns:
//   - []string: the sorted list of all resource types in the fallback
//
// Example:
//
//	types := FallbackResourceTypes()
//	// types = ["configmaps", "cronjobs", "daemonsets", "deployments", ...]
//	fmt.Printf("Fallback supports %d resource types\n", len(types))
func FallbackResourceTypes() []string {
	types := make([]string, 0, len(FallbackResourceTypeToGVR))
	for resourceType := range FallbackResourceTypeToGVR {
		types = append(types, resourceType)
	}
	// Sort for consistency
	sort.Strings(types)
	return types
}

// IsInFallback reports whether a resource type is supported by the fallback
// mapping. It returns true if the resource is in the fallback, false otherwise.
//
// Useful for a quick check that a resource is in the fallback before parsing
// it with ParseGVRFallback.
//
// Parameters:
//   - resourceType: the resource type name to check
//
// Returns:
//   - bool: true if the resource is supported in the fallback, false otherwise
//
// Example:
//
//	if IsInFallback("pods") {
//	    fmt.Println("Pods are supported in fallback")
//	}
//	if !IsInFallback("customresources") {
//	    fmt.Println("Custom resources require Discovery API")
//	}
func IsInFallback(resourceType string) bool {
	_, ok := FallbackResourceTypeToGVR[resourceType]
	return ok
}

// GetFallbackCount returns the number of resources in the fallback mapping.
//
// Useful for metrics, debugging, and documentation.
//
// Returns:
//   - int: the number of supported resource types in the fallback
//
// Example:
//
//	count := GetFallbackCount()
//	// count = 15
//	fmt.Printf("Fallback supports %d critical resources\n", count)
func GetFallbackCount() int {
	return len(FallbackResourceTypeToGVR)
}
