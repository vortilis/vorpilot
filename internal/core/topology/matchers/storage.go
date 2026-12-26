// Package matchers provides resource relationship discovery implementations.
// This file implements StorageMatcher for PVC, PV, and StorageClass resources.
// Discovers the full storage chain: PVC ↔ PV ↔ StorageClass.
package matchers

import (
	"context"
	"maps"
	"slices"
	"strings"

	"vortilis.com/vorpilot/internal/core/topology"
)

// StorageMatcher discovers relations for storage resources.
// Handles: PersistentVolumeClaim, PersistentVolume, StorageClass
type StorageMatcher struct{}

// NewStorageMatcher creates a new StorageMatcher.
func NewStorageMatcher() *StorageMatcher {
	return &StorageMatcher{}
}

// Kinds returns the resource kinds this matcher handles.
func (m *StorageMatcher) Kinds() []string {
	return []string{"PersistentVolumeClaim", "PersistentVolume", "StorageClass"}
}

// Match finds related resources for a storage node.
func (m *StorageMatcher) Match(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
) (*topology.MatchResult, error) {
	switch node.Kind {
	case "PersistentVolumeClaim":
		return m.matchPVC(ctx, node, crawler, opts)
	case "PersistentVolume":
		return m.matchPV(ctx, node, crawler, opts)
	case "StorageClass":
		return m.matchStorageClass(ctx, node, crawler, opts)
	default:
		return &topology.MatchResult{}, nil
	}
}

// matchPVC finds relations for PersistentVolumeClaim.
// Relations:
// - Down: PV (via spec.volumeName)
// - Side: StorageClass (via spec.storageClassName)
// - Up (reverse): Workloads mounting this PVC
func (m *StorageMatcher) matchPVC(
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

	// Prepare GET requests
	var getRequests []topology.ResourceRef

	// PV (via spec.volumeName)
	volumeName, _ := spec["volumeName"].(string)
	if volumeName != "" {
		getRequests = append(getRequests, topology.ResourceRef{
			ResourceType: "persistentvolumes",
			Namespace:    "", // cluster-scoped
			Name:         volumeName,
		})
	}

	// StorageClass
	storageClassName, _ := spec["storageClassName"].(string)
	if storageClassName != "" {
		getRequests = append(getRequests, topology.ResourceRef{
			ResourceType: "storageclasses",
			Namespace:    "", // cluster-scoped
			Name:         storageClassName,
		})
	}

	// Execute GET requests
	if len(getRequests) > 0 {
		nodes, errors := crawler.GetResourcesBatch(ctx, getRequests, opts.MaxConcurrent)
		result.Errors = append(result.Errors, errors...)

		for _, n := range nodes {
			result.Nodes = append(result.Nodes, n)
			result.Edges = append(result.Edges, &topology.Edge{
				ID:       topology.MakeEdgeID(node.ID, n.ID, topology.RelationUsesStorage),
				Source:   node.ID,
				Target:   n.ID,
				Relation: topology.RelationUsesStorage,
				Style:    topology.StyleForRelation(topology.RelationUsesStorage),
			})
		}
	}

	// Find workloads using this PVC (reverse search) - only for root node (depth=0)
	// Skip reverse search when PVC is discovered as a dependency to avoid graph explosion
	if opts.CurrentDepth == 0 {
		m.appendClaimUsers(ctx, node, crawler, opts, result)
	}

	// Add summary info
	m.addPVCSummary(node)

	return result, nil
}

// appendClaimUsers adds what uses a claim, whether it has pods now or not: by
// the pod templates and by the claim templates of StatefulSets. Only when none
// of these does, the pods are asked, all of the namespace: one on its own, or
// one of an operator's; and then the owner of the claim.
func (m *StorageMatcher) appendClaimUsers(
	ctx context.Context,
	claim *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
	result *topology.MatchResult,
) {
	usersAmong := func(resourceTypes ...string) (users []*topology.Node) {
		requests := make([]topology.ListRequest, 0, len(resourceTypes))
		for _, resourceType := range resourceTypes {
			requests = append(requests, topology.ListRequest{Key: resourceType, ResourceType: resourceType, Namespace: claim.Namespace})
		}
		lists, errors := crawler.ListResourcesMultiple(ctx, requests, opts.MaxConcurrent)
		result.Errors = append(result.Errors, errors...)
		for _, request := range requests {
			for _, workload := range lists[request.Key] {
				if m.workloadUsesPVC(workload, claim.Name) && !runOfCronJob(crawler, workload) {
					users = append(users, workload)
				}
			}
		}
		return users
	}
	users := usersAmong("deployments", "statefulsets", "daemonsets", "cronjobs", "jobs")
	if len(users) == 0 {
		found, errors := topology.TopOwners(ctx, crawler, usersAmong("pods"), opts.MaxConcurrent)
		users, result.Errors = found, append(result.Errors, errors...)
	}
	if len(users) == 0 {
		var owners []topology.ResourceRef
		for _, ref := range crawler.ParseOwnerReferences(claim.Object) {
			owners = append(owners, topology.OwnerResource(ctx, crawler, ref, claim.Namespace))
		}
		found, errors := crawler.GetResourcesBatch(ctx, owners, opts.MaxConcurrent)
		users, result.Errors = slices.Collect(maps.Values(found)), append(result.Errors, errors...)
	}
	for _, user := range users {
		appendRelatedNode(result, user, user.ID, claim.ID, topology.RelationUsesStorage)
	}
}

// runOfCronJob says a Job is one of a CronJob, which is shown itself.
func runOfCronJob(crawler topology.Crawler, workload *topology.Node) bool {
	return workload.Kind == "Job" && slices.ContainsFunc(crawler.ParseOwnerReferences(workload.Object),
		func(ref topology.OwnerRef) bool { return ref.Kind == "CronJob" })
}

// claimTemplateOf says the claim is one a StatefulSet makes from its templates:
// <template>-<set>-<ordinal>. Those of pods scaled away stay, and count.
func claimTemplateOf(set *topology.Node, claim string) bool {
	if set.Kind != "StatefulSet" {
		return false
	}
	for _, template := range objectMaps(nestedValue(set.Object, "spec", "volumeClaimTemplates")) {
		ordinal, ok := strings.CutPrefix(claim, nestedString(template, "metadata", "name")+"-"+set.Name+"-")
		if ok && ordinal != "" && strings.Trim(ordinal, "0123456789") == "" {
			return true
		}
	}
	return false
}

// matchPV finds relations for PersistentVolume.
// Relations:
// - Up: PVC bound to this PV (via claimRef), and what uses it (root only)
// - Side: StorageClass
func (m *StorageMatcher) matchPV(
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

	var getRequests []topology.ResourceRef

	// PVC from claimRef
	if claimRef, ok := spec["claimRef"].(map[string]any); ok {
		namespace, _ := claimRef["namespace"].(string)
		name, _ := claimRef["name"].(string)
		if name != "" {
			getRequests = append(getRequests, topology.ResourceRef{
				ResourceType: "persistentvolumeclaims",
				Namespace:    namespace,
				Name:         name,
			})
		}
	}

	// StorageClass
	storageClassName, _ := spec["storageClassName"].(string)
	if storageClassName != "" {
		getRequests = append(getRequests, topology.ResourceRef{
			ResourceType: "storageclasses",
			Namespace:    "", // cluster-scoped
			Name:         storageClassName,
		})
	}

	// Execute GET requests
	if len(getRequests) > 0 {
		nodes, errors := crawler.GetResourcesBatch(ctx, getRequests, opts.MaxConcurrent)
		result.Errors = append(result.Errors, errors...)

		for _, n := range nodes {
			result.Nodes = append(result.Nodes, n)

			var relType topology.RelationType
			if n.Kind == "PersistentVolumeClaim" {
				relType = topology.RelationOwns // PV is owned conceptually by PVC
				if opts.CurrentDepth == 0 {
					m.appendClaimUsers(ctx, n, crawler, opts, result)
				}
			} else {
				relType = topology.RelationUsesStorage
			}

			result.Edges = append(result.Edges, &topology.Edge{
				ID:       topology.MakeEdgeID(n.ID, node.ID, relType),
				Source:   n.ID,
				Target:   node.ID,
				Relation: relType,
				Style:    topology.StyleForRelation(relType),
			})
		}
	}

	// Add summary info
	m.addPVSummary(node)

	return result, nil
}

// matchStorageClass finds relations for StorageClass.
// Relations:
// - Up (reverse): PVCs using this class (only for root node, depth=0)
//
// Reverse search is ONLY performed when StorageClass is the entry point (depth=0).
// When discovered as a dependency (depth>0), we skip reverse search to avoid graph explosion.
func (m *StorageMatcher) matchStorageClass(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
) (*topology.MatchResult, error) {
	return matchReverseSpecReference(
		ctx, node, crawler, opts,
		"persistentvolumeclaims", "storageClassName", topology.RelationUsesStorage,
	), nil
}

// getSpec returns the spec from object.
func (m *StorageMatcher) getSpec(obj map[string]any) map[string]any {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return nil
	}
	return spec
}

// workloadUsesPVC checks if workload uses the given PVC.
func (m *StorageMatcher) workloadUsesPVC(workload *topology.Node, pvcName string) bool {
	if claimTemplateOf(workload, pvcName) {
		return true
	}
	spec := m.getWorkloadSpec(workload)
	if spec == nil {
		return false
	}

	volumes, ok := spec["volumes"].([]any)
	if !ok {
		return false
	}

	for _, v := range volumes {
		volume, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if pvc, ok := volume["persistentVolumeClaim"].(map[string]any); ok {
			if name, _ := pvc["claimName"].(string); name == pvcName {
				return true
			}
		}
	}

	return false
}

// getWorkloadSpec returns the pod spec from workload object.
func (m *StorageMatcher) getWorkloadSpec(node *topology.Node) map[string]any {
	obj := node.Object
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return nil
	}

	switch node.Kind {
	case "Pod":
		return spec

	case "CronJob":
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
		template, ok := spec["template"].(map[string]any)
		if !ok {
			return nil
		}
		podSpec, _ := template["spec"].(map[string]any)
		return podSpec
	}
}

// addPVCSummary adds summary info to PVC node.
func (m *StorageMatcher) addPVCSummary(node *topology.Node) {
	spec, ok := node.Object["spec"].(map[string]any)
	if !ok {
		return
	}

	// Access modes
	if accessModes, ok := spec["accessModes"].([]any); ok {
		var modes []string
		for _, am := range accessModes {
			if mode, ok := am.(string); ok {
				modes = append(modes, mode)
			}
		}
		if len(modes) > 0 {
			node.Summary["accessModes"] = strings.Join(modes, ",")
		}
	}

	// Status
	if status, ok := node.Object["status"].(map[string]any); ok {
		if phase, ok := status["phase"].(string); ok {
			node.Summary["phase"] = phase
		}
	}
}

// addPVSummary adds summary info to PV node.
func (m *StorageMatcher) addPVSummary(node *topology.Node) {
	spec, ok := node.Object["spec"].(map[string]any)
	if !ok {
		return
	}

	// Capacity
	if capacity, ok := spec["capacity"].(map[string]any); ok {
		if storage, ok := capacity["storage"].(string); ok {
			node.Summary["capacity"] = storage
		}
	}

	// Status
	if status, ok := node.Object["status"].(map[string]any); ok {
		if phase, ok := status["phase"].(string); ok {
			node.Summary["phase"] = phase
		}
	}

	// Reclaim policy
	if reclaimPolicy, ok := spec["persistentVolumeReclaimPolicy"].(string); ok {
		node.Summary["reclaimPolicy"] = reclaimPolicy
	}
}

// ensure StorageMatcher implements Matcher interface
var _ topology.Matcher = (*StorageMatcher)(nil)
