// Package kubernetes contains the Scout integration with the Kubernetes API.
//
// DiscoveryCache provides thread-safe caching of data from the
// Kubernetes Discovery API for:
//  1. ParseGVR - fast O(1) lookup resource type → GVR
//  2. WatchApiDiscovery - full API resources snapshots
//
// The cache is updated inline in the health validator (every 60s; only on the leader
// where a leader is elected), automatically on kubeconfig changes, and as the last layer
// of ParseGVRContext for a direct cluster (gvr_resolve.go). DiscoverySnapshot without
// a cache is the replica's discovery source for remote clusters.
//
// Data is kept in several views for different use cases,
// but updated atomically for consistency.
//
// Extended GVR Format Support:
// ParseGVR supports two resource_type formats:
//   - Simple (legacy): "events" → the preferred API is chosen (core wins)
//   - Extended: "events.k8s.io.events" → explicit group.resource
//
// This lets a client explicitly request a resource from a specific API group
// when names collide (for example events in core vs events.k8s.io).
package kubernetes

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ServerPreferredResourcesInterface defines the minimal interface for the Discovery API.
// It simplifies testing (no need to mock the whole discovery.DiscoveryInterface).
type ServerPreferredResourcesInterface interface {
	ServerPreferredResources() ([]*metav1.APIResourceList, error)
}

type discoveredResources struct {
	byType            map[string]schema.GroupVersionResource
	byGroup           map[string]schema.GroupVersionResource
	namespaced        map[string]bool // by plain name, follows the preferred GVR of byType
	namespacedByGroup map[string]bool // by "{group}.{resource}", like byGroup
	apiResources      []APIResourceInfo
}

func newDiscoveredResources() *discoveredResources {
	return &discoveredResources{
		byType:            make(map[string]schema.GroupVersionResource),
		byGroup:           make(map[string]schema.GroupVersionResource),
		namespaced:        make(map[string]bool),
		namespacedByGroup: make(map[string]bool),
		apiResources:      make([]APIResourceInfo, 0),
	}
}

// lookupResourceType resolves resourceType in both formats (see ParseGVR): an
// extended "{group}.{resource}" key first, then the plain name. It is the one
// lookup rule shared by DiscoveryCache and DiscoverySnapshot, for GVRs and for
// scopes alike, so every tier answers a type the same way.
func lookupResourceType[V any](byGroup, byType map[string]V, resourceType string) (V, bool) {
	if strings.Contains(resourceType, ".") {
		if value, ok := byGroup[resourceType]; ok {
			return value, true
		}
		// Not an extended key (e.g. a plain CRD plural with dots): try the plain map.
	}
	value, ok := byType[resourceType]
	return value, ok
}

func (resources *discoveredResources) addGroup(logger *logpkg.Logger, group *metav1.APIResourceList) {
	gv, err := schema.ParseGroupVersion(group.GroupVersion)
	if err != nil {
		logger.TypedWarnf(logpkg.LogTypeKubernetes,
			"Failed to parse GroupVersion %s: %v", group.GroupVersion, err)
		return
	}
	for _, apiResource := range group.APIResources {
		if strings.Contains(apiResource.Name, "/") {
			continue
		}
		resources.addResource(logger, gv, apiResource)
	}
}

func (resources *discoveredResources) addResource(
	logger *logpkg.Logger,
	gv schema.GroupVersion,
	apiResource metav1.APIResource,
) {
	gvr := schema.GroupVersionResource{Group: gv.Group, Version: gv.Version, Resource: apiResource.Name}
	existingGVR, exists := resources.byType[apiResource.Name]
	if !exists || shouldPreferGVR(gvr, existingGVR) {
		resources.byType[apiResource.Name] = gvr
		resources.namespaced[apiResource.Name] = apiResource.Namespaced
		if exists {
			logger.TypedDebugf(logpkg.LogTypeKubernetes,
				"Discovery cache: preferring %s/%s/%s over %s/%s/%s for resource %q",
				gvr.Group, gvr.Version, gvr.Resource,
				existingGVR.Group, existingGVR.Version, existingGVR.Resource,
				apiResource.Name)
		}
	}
	groupKey := buildGroupResourceKey(gv.Group, apiResource.Name)
	resources.byGroup[groupKey] = gvr
	resources.namespacedByGroup[groupKey] = apiResource.Namespaced
	resources.apiResources = append(resources.apiResources, APIResourceInfo{
		Group: gv.Group, Version: gv.Version, Kind: apiResource.Kind, Name: apiResource.Name,
		Namespaced: apiResource.Namespaced, Verbs: apiResource.Verbs,
	})
}

// lookupKind finds the plural resource name of a Kind in a group by a linear
// pass over the resource list (apply resolves a manifest by its
// apiVersion + kind). Applies are rare and the list holds a few hundred
// entries, so no extra map is kept per cluster. ServerPreferredResources lists
// each group/resource once; two different resources of one Kind in a group
// resolve to the first listed.
func lookupKind(apiResources []APIResourceInfo, group, kind string) (string, bool) {
	for i := range apiResources {
		if apiResources[i].Group == group && apiResources[i].Kind == kind {
			return apiResources[i].Name, true
		}
	}
	return "", false
}

// APIResourceInfo holds information about a Kubernetes API resource
// for WatchApiDiscovery snapshots.
type APIResourceInfo struct {
	Group      string   // API group (empty for core)
	Version    string   // API version (e.g., "v1")
	Kind       string   // Resource kind (e.g., "Pod")
	Name       string   // Resource name plural (e.g., "pods")
	Namespaced bool     // true if the resource is namespaced
	Verbs      []string // Supported verbs (get, list, watch, create, etc.)
}

// DiscoveryCache caches data from the Kubernetes Discovery API.
// Thread-safe for concurrent reads/writes.
type DiscoveryCache struct {
	clusterID string
	logger    *logpkg.Logger

	mu sync.RWMutex

	// Four views of the data (updated atomically):

	// 1. Map for ParseGVR, simple format (O(1) lookup)
	// Key: resource name (e.g., "events", "pods")
	// On a name collision: core API wins (shouldPreferGVR)
	resourceTypeToGVR map[string]schema.GroupVersionResource

	// 2. Map for ParseGVR, extended format (O(1) lookup)
	// Key: "{group}.{resource}" (e.g., "events.k8s.io.events", "apps.deployments")
	// For the core API: just "{resource}" (e.g., "pods", "services")
	// NO collisions - every group.resource is unique
	groupResourceToGVR map[string]schema.GroupVersionResource

	// 3. Maps for IsNamespaced (O(1) lookup), the same two formats as ParseGVR
	resourceTypeToNamespaced  map[string]bool
	groupResourceToNamespaced map[string]bool

	// 4. List for WatchApiDiscovery (full snapshots)
	apiResources []APIResourceInfo

	// Metadata
	lastUpdated time.Time
	// validatedAt is when the health validator last filled the cache
	// (markValidated): the type resolution trusts a direct cache only while it
	// is that fresh (gvr_resolve.go). Fills of other writers do not move it.
	validatedAt time.Time

	// Notifier for WatchApiDiscovery subscribers (optional)
	// nil if no notifier is needed (for example, in unit tests)
	notifier *DiscoveryNotifier
}

// NewDiscoveryCache creates a new Discovery cache for a cluster.
func NewDiscoveryCache(clusterID string, logger *logpkg.Logger) *DiscoveryCache {
	return &DiscoveryCache{
		clusterID:                 clusterID,
		logger:                    logger,
		resourceTypeToGVR:         make(map[string]schema.GroupVersionResource),
		groupResourceToGVR:        make(map[string]schema.GroupVersionResource),
		resourceTypeToNamespaced:  make(map[string]bool),
		groupResourceToNamespaced: make(map[string]bool),
		apiResources:              make([]APIResourceInfo, 0),
		lastUpdated:               time.Time{}, // Zero time
		notifier:                  nil,         // Notifier is set via SetNotifier()
	}
}

// buildGroupResourceKey builds the key for the groupResourceToGVR map.
// Format: "{group}.{resource}", or just "{resource}" for the core API.
//
// Examples:
//   - buildGroupResourceKey("", "pods") → "pods"
//   - buildGroupResourceKey("apps", "deployments") → "apps.deployments"
//   - buildGroupResourceKey("events.k8s.io", "events") → "events.k8s.io.events"
func buildGroupResourceKey(group, resource string) string {
	if group == "" {
		return resource
	}
	return group + "." + resource
}

// SetNotifier sets the notifier for WatchApiDiscovery.
// It must be called after the cache is created if notifications are needed.
func (dc *DiscoveryCache) SetNotifier(notifier *DiscoveryNotifier) {
	dc.mu.Lock()
	defer dc.mu.Unlock()
	dc.notifier = notifier
}

// GetNotifier returns the current notifier (may be nil).
func (dc *DiscoveryCache) GetNotifier() *DiscoveryNotifier {
	dc.mu.RLock()
	defer dc.mu.RUnlock()
	return dc.notifier
}

// shouldPreferGVR decides the priority between two GVRs with the same resource name.
// It returns true if newGVR should replace existingGVR in the cache.
//
// Priority (highest to lowest):
//  1. Core API (group="") is preferred over any other group
//  2. Stable versions (v1) are preferred over beta/alpha
//  3. Beta versions are preferred over alpha
//  4. Newer beta/alpha versions (v1beta2 > v1beta1, v1alpha2 > v1alpha1)
//
// Examples:
//   - "v1/pods" (core) > "metrics.k8s.io/v1beta1/pods" (metrics API)
//   - "apps/v1/deployments" > "apps/v1beta1/deployments"
//   - "v1/services" > "v1beta1/services"
func shouldPreferGVR(newGVR, existingGVR schema.GroupVersionResource) bool {
	// Rule 1: Core API (group="") is always preferred
	if newGVR.Group == "" && existingGVR.Group != "" {
		return true // new is core, existing is not → prefer new
	}
	if newGVR.Group != "" && existingGVR.Group == "" {
		return false // existing is core, new is not → keep existing
	}

	// Rule 2: If the groups are the same, compare versions
	if newGVR.Group == existingGVR.Group {
		// Parse version stability: v1 > v1betaN > v1alphaN
		newStability := parseVersionStability(newGVR.Version)
		existingStability := parseVersionStability(existingGVR.Version)

		if newStability > existingStability {
			return true // new is more stable → prefer new
		}
		if newStability < existingStability {
			return false // existing is more stable → keep existing
		}

		// Same stability → keep existing (first wins)
		return false
	}

	// Different non-core groups → keep existing (first wins)
	return false
}

// parseVersionStability returns the numeric version stability priority.
// Higher = more stable version.
//
// Priority:
//   - v1, v2, v3, ... → 1000 + number
//   - v1beta2, v1beta1 → 500 + beta_number
//   - v1alpha2, v1alpha1 → 100 + alpha_number
//   - unknown format → 0
func parseVersionStability(version string) int {
	// Stable: v1, v2, v3, ...
	if strings.HasPrefix(version, "v") && !strings.Contains(version, "alpha") && !strings.Contains(version, "beta") {
		// Try parse number after 'v'
		versionNum := 1 // default v1
		_, _ = fmt.Sscanf(version, "v%d", &versionNum)
		return 1000 + versionNum
	}

	// Beta: v1beta1, v1beta2, ...
	if strings.Contains(version, "beta") {
		betaNum := 1 // default beta1
		_, _ = fmt.Sscanf(version, "v%dbeta%d", new(int), &betaNum)
		return 500 + betaNum
	}

	// Alpha: v1alpha1, v1alpha2, ...
	if strings.Contains(version, "alpha") {
		alphaNum := 1 // default alpha1
		_, _ = fmt.Sscanf(version, "v%dalpha%d", new(int), &alphaNum)
		return 100 + alphaNum
	}

	// Unknown format
	return 0
}

// DiscoverySnapshot is a fetched discovery document that is not applied to
// any cache yet. The split fetch/apply lets an extension's populator of remote
// clusters fetch outside every lock and apply only while the cluster is
// still served, so a fetch that raced a revocation is discarded instead of
// resurrecting a removed cache. Immutable once built; one snapshot is applied
// to at most one cache. ApplySnapshot adopts its maps and no cache writes into
// them, so whoever fetched it may keep reading it (the direct discovery
// resolver keeps the snapshot it hands to a direct cache).
type DiscoverySnapshot struct {
	resources *discoveredResources
	// failedGroups / incomplete describe a partial answer (see Covers).
	failedGroups map[string]struct{}
	incomplete   bool
}

// ResourceCount returns the number of distinct resource types in the snapshot.
func (s *DiscoverySnapshot) ResourceCount() int {
	return len(s.resources.byType)
}

// LookupGVR resolves resourceType in the snapshot by the same rule as
// DiscoveryCache.ParseGVR. Read-only: safe before and after the snapshot is
// applied to a cache.
func (s *DiscoverySnapshot) LookupGVR(resourceType string) (schema.GroupVersionResource, bool) {
	return lookupResourceType(s.resources.byGroup, s.resources.byType, resourceType)
}

// LookupNamespaced resolves the scope of resourceType by the same rule as
// DiscoveryCache.IsNamespaced. Read-only, like LookupGVR.
func (s *DiscoverySnapshot) LookupNamespaced(resourceType string) (namespaced, found bool) {
	return lookupResourceType(s.resources.namespacedByGroup, s.resources.namespaced, resourceType)
}

// LookupKind resolves the plural resource name of a Kind in a group. Read-only,
// like LookupGVR.
func (s *DiscoverySnapshot) LookupKind(group, kind string) (string, bool) {
	return lookupKind(s.resources.apiResources, group, kind)
}

// CoversGroup reports whether a miss of a type in group means the cluster does
// not serve it — Covers for a caller that knows the group (a Kind lookup)
// instead of deriving it from a "{group}.{resource}" key.
func (s *DiscoverySnapshot) CoversGroup(group string) bool {
	if !s.Partial() {
		return true
	}
	if s.incomplete {
		return false
	}
	_, failed := s.failedGroups[group]
	return !failed
}

// Partial reports whether some API groups were missing from the answer the
// snapshot was built from.
func (s *DiscoverySnapshot) Partial() bool {
	return s.incomplete || len(s.failedGroups) > 0
}

// Covers reports whether a miss of resourceType in the snapshot means the
// cluster does not serve it. A partial snapshot does not cover a type
// of a group whose discovery failed — a stale APIService (metrics-server down)
// must read as "discovery unavailable", not "no such type" — nor a plain name,
// whose group is unknown, nor anything when the failure named no group.
func (s *DiscoverySnapshot) Covers(resourceType string) bool {
	if !s.Partial() {
		return true
	}
	dot := strings.LastIndex(resourceType, ".")
	if dot < 0 {
		return false
	}
	return s.CoversGroup(resourceType[:dot])
}

// FetchDiscoverySnapshot calls the Discovery API and builds the cache views
// without touching any cache. A partial failure with data is accepted (some
// API groups may be unavailable) and recorded in the snapshot (Partial,
// Covers); no data at all is an error.
// ServerPreferredResources() is context-less (client-go has no ctx-honoring variant),
// so the timeout is set through restConfig.Timeout where the client is built
// (updateDiscoveryCache / NewDiscoveryClient).
func FetchDiscoverySnapshot(
	clusterID string,
	discoveryClient ServerPreferredResourcesInterface,
	logger *logpkg.Logger,
) (*DiscoverySnapshot, error) {
	apiGroupResources, err := discoveryClient.ServerPreferredResources()
	snapshot := &DiscoverySnapshot{}
	if err != nil {
		// Partial failures OK (some API groups may be unavailable)
		logger.TypedWarnf(logpkg.LogTypeKubernetes,
			"Discovery API partial failure for cluster %s: %v", clusterID, err)

		// Continue with partial data
		if apiGroupResources == nil {
			return nil, fmt.Errorf("discovery API returned no resources: %w", err)
		}
		snapshot.recordFailure(err)
	}

	resources := newDiscoveredResources()
	for _, apiGroupResource := range apiGroupResources {
		resources.addGroup(logger, apiGroupResource)
	}
	snapshot.resources = resources
	return snapshot, nil
}

// recordFailure remembers which groups a partial answer lacks. client-go names
// them in ErrGroupDiscoveryFailed; any other error leaves them unknown.
func (s *DiscoverySnapshot) recordFailure(err error) {
	var groupErr *discovery.ErrGroupDiscoveryFailed
	if !errors.As(err, &groupErr) || len(groupErr.Groups) == 0 {
		s.incomplete = true
		return
	}
	s.failedGroups = make(map[string]struct{}, len(groupErr.Groups))
	for gv := range groupErr.Groups {
		s.failedGroups[gv.Group] = struct{}{}
	}
}

// ApplySnapshot atomically replaces the cache content with the snapshot and
// triggers the debounced notification of WatchKubernetesApiDiscovery
// subscribers.
func (dc *DiscoveryCache) ApplySnapshot(snapshot *DiscoverySnapshot) {
	dc.mu.Lock()
	notifier := dc.applyLocked(snapshot)
	dc.mu.Unlock()
	notify(notifier)
}

// applySnapshotIfOlder is ApplySnapshot only when the cache is empty or was
// last updated before fetchStarted — decided under the same lock as the
// apply, so a fill that landed meanwhile is never replaced by an older answer.
// Reports whether it applied.
func (dc *DiscoveryCache) applySnapshotIfOlder(snapshot *DiscoverySnapshot, fetchStarted time.Time) bool {
	dc.mu.Lock()
	if len(dc.resourceTypeToGVR) > 0 && !dc.lastUpdated.Before(fetchStarted) {
		dc.mu.Unlock()
		return false
	}
	notifier := dc.applyLocked(snapshot)
	dc.mu.Unlock()
	notify(notifier)
	return true
}

// applyLocked replaces the cache content with the snapshot and returns the
// notifier to trigger once the lock is released. CALLER HOLDS dc.mu.
func (dc *DiscoveryCache) applyLocked(snapshot *DiscoverySnapshot) *DiscoveryNotifier {
	resources := snapshot.resources
	dc.resourceTypeToGVR = resources.byType
	dc.groupResourceToGVR = resources.byGroup
	dc.resourceTypeToNamespaced = resources.namespaced
	dc.groupResourceToNamespaced = resources.namespacedByGroup
	dc.apiResources = resources.apiResources
	dc.lastUpdated = time.Now()
	return dc.notifier
}

// notify triggers the debounced notification (non-blocking); the notifier may
// be nil (for example, in unit tests).
func notify(notifier *DiscoveryNotifier) {
	if notifier != nil {
		notifier.NotifyDebounced()
	}
}

// UpdateFromCluster updates the cache from the Kubernetes Discovery API
// (FetchDiscoverySnapshot + ApplySnapshot).
func (dc *DiscoveryCache) UpdateFromCluster(
	discoveryClient ServerPreferredResourcesInterface,
) error {
	dc.logger.TypedDebugf(logpkg.LogTypeKubernetes,
		"Updating Discovery cache for cluster: %s", dc.clusterID)

	startTime := time.Now()
	snapshot, err := FetchDiscoverySnapshot(dc.clusterID, discoveryClient, dc.logger)
	if err != nil {
		return err
	}
	dc.ApplySnapshot(snapshot)

	dc.logger.TypedDebugf(logpkg.LogTypeKubernetes,
		"Discovery cache updated for cluster %s: %d resources, took %v",
		dc.clusterID, snapshot.ResourceCount(), time.Since(startTime))
	return nil
}

// ParseGVR returns the GVR for a resource type from the cache.
// It supports two formats:
//   - Simple (legacy): "events", "pods" → the preferred API is used (core wins on a collision)
//   - Extended: "events.k8s.io.events", "apps.deployments" → explicit group.resource
//
// Algorithm:
//  1. If it contains "." → try groupResourceToGVR first (extended format)
//  2. Fall back to resourceTypeToGVR (simple / legacy format)
//
// Thread-safe read operation
func (dc *DiscoveryCache) ParseGVR(resourceType string) (schema.GroupVersionResource, error) {
	dc.mu.RLock()
	defer dc.mu.RUnlock()

	gvr, ok := lookupResourceType(dc.groupResourceToGVR, dc.resourceTypeToGVR, resourceType)
	if !ok {
		return schema.GroupVersionResource{}, fmt.Errorf(
			"resource type %q not found in Discovery cache for cluster %s (total %d resources)",
			resourceType, dc.clusterID, len(dc.resourceTypeToGVR))
	}

	return gvr, nil
}

// IsNamespaced returns true if the resource is namespaced, false if cluster-scoped.
// Both resource type formats work, as in ParseGVR ("discovery.k8s.io.endpointslices"
// used to be missed, and the namespace column of group types disappeared).
// It returns an error if the resource is not found in the cache.
// Thread-safe read operation.
func (dc *DiscoveryCache) IsNamespaced(resourceType string) (bool, error) {
	dc.mu.RLock()
	defer dc.mu.RUnlock()

	namespaced, ok := lookupResourceType(dc.groupResourceToNamespaced, dc.resourceTypeToNamespaced, resourceType)
	if !ok {
		return false, fmt.Errorf(
			"resource type %q not found in Discovery cache for cluster %s",
			resourceType, dc.clusterID)
	}

	return namespaced, nil
}

// LookupKind resolves the plural resource name of a Kind in a group (see
// lookupKind). Thread-safe read operation.
func (dc *DiscoveryCache) LookupKind(group, kind string) (string, bool) {
	dc.mu.RLock()
	defer dc.mu.RUnlock()
	return lookupKind(dc.apiResources, group, kind)
}

// GetSnapshot returns the full list of API resources for WatchApiDiscovery.
// Thread-safe read operation with a deep copy.
func (dc *DiscoveryCache) GetSnapshot() []APIResourceInfo {
	dc.mu.RLock()
	defer dc.mu.RUnlock()

	// Deep copy for safety (the caller cannot modify the cache)
	snapshot := make([]APIResourceInfo, len(dc.apiResources))
	for i, resource := range dc.apiResources {
		snapshot[i] = APIResourceInfo{
			Group:      resource.Group,
			Version:    resource.Version,
			Kind:       resource.Kind,
			Name:       resource.Name,
			Namespaced: resource.Namespaced,
			Verbs:      append([]string(nil), resource.Verbs...), // Copy verbs slice
		}
	}

	return snapshot
}

// LastUpdated returns the timestamp of the last update.
func (dc *DiscoveryCache) LastUpdated() time.Time {
	dc.mu.RLock()
	defer dc.mu.RUnlock()
	return dc.lastUpdated
}

// markValidated stamps a fill by the health validator (updateDiscoveryCache).
// The stamp only moves forward: a straggler whose fetch began earlier (an
// abandoned worker, a single validation) never makes a newer fill look older.
func (dc *DiscoveryCache) markValidated(at time.Time) {
	dc.mu.Lock()
	defer dc.mu.Unlock()
	if at.After(dc.validatedAt) {
		dc.validatedAt = at
	}
}

// ValidatedAt returns when the health validator last filled the cache; zero
// when it never did.
func (dc *DiscoveryCache) ValidatedAt() time.Time {
	dc.mu.RLock()
	defer dc.mu.RUnlock()
	return dc.validatedAt
}

// ResourceCount returns the number of resources in the cache.
func (dc *DiscoveryCache) ResourceCount() int {
	dc.mu.RLock()
	defer dc.mu.RUnlock()
	return len(dc.resourceTypeToGVR)
}

// IsEmpty reports whether the cache is empty (never updated).
func (dc *DiscoveryCache) IsEmpty() bool {
	dc.mu.RLock()
	defer dc.mu.RUnlock()
	return len(dc.resourceTypeToGVR) == 0
}
