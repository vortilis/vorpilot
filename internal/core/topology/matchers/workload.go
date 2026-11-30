// Package matchers provides resource relationship discovery implementations.
// Each matcher handles specific resource kinds and discovers their relations.
package matchers

import (
	"context"
	"sync"

	"vortilis.com/vorpilot/internal/core/topology"
)

// WorkloadMatcher discovers relations for workload resources.
// Handles: Deployment, StatefulSet, DaemonSet, ReplicaSet, CronJob, Job, Pod
type WorkloadMatcher struct{}

type workloadReferences struct {
	configMaps     []string
	secrets        []string
	pvcs           []string
	serviceAccount string
}

// NewWorkloadMatcher creates a new WorkloadMatcher.
func NewWorkloadMatcher() *WorkloadMatcher {
	return &WorkloadMatcher{}
}

// Kinds returns the resource kinds this matcher handles.
func (m *WorkloadMatcher) Kinds() []string {
	return []string{
		"Deployment", "StatefulSet", "DaemonSet", "ReplicaSet",
		"CronJob", "Job", "Pod",
	}
}

// Match finds related resources for a workload node.
func (m *WorkloadMatcher) Match(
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

	// 1. Parse spec once (synchronous)
	spec := m.getWorkloadSpec(node)
	if spec == nil {
		return result, nil
	}

	refs := workloadReferences{
		configMaps:     m.parseConfigMapRefs(spec),
		secrets:        m.parseSecretRefs(spec),
		pvcs:           m.parsePVCRefs(spec),
		serviceAccount: m.parseServiceAccountName(spec),
	}

	// 2. Find parent controller via ownerReferences
	ownerRefs := crawler.ParseOwnerReferences(node.Object)
	if len(ownerRefs) > 0 && node.Kind != "Deployment" {
		// Only search for parent if this isn't a top-level resource
		m.addOwnerRelations(ctx, crawler, node, ownerRefs, result, opts)
	}

	getRequests := m.workloadGetRequests(node.Namespace, refs, opts)
	listRequests := m.workloadListRequests(node.Namespace, opts)
	getResults, getErrors, listResults, listErrors := m.fetchWorkloadRelations(
		ctx, crawler, getRequests, listRequests, opts.MaxConcurrent,
	)
	m.appendWorkloadDependencies(node, getResults, result)
	result.Errors = append(result.Errors, getErrors...)

	// 7. Process LIST results - filter by selector match
	// Use Pod template labels for Service matching (not metadata.labels).
	// Service selector matches Pod labels from spec.template.metadata.labels.
	podTemplateLabels := crawler.ParsePodTemplateLabels(node.Object)
	// Fallback to metadata.labels for Pods (they don't have template)
	if podTemplateLabels == nil {
		podTemplateLabels = crawler.ParseLabels(node.Object)
	}

	m.appendSelectingServices(ctx, node, crawler, listResults["services"], podTemplateLabels, result)
	m.appendScalingRelations(node, crawler, listResults, podTemplateLabels, result)

	result.Errors = append(result.Errors, listErrors...)

	return result, nil
}

func (m *WorkloadMatcher) workloadGetRequests(
	namespace string,
	refs workloadReferences,
	opts topology.BuildOptions,
) []topology.ResourceRef {
	var requests []topology.ResourceRef
	appendRefs := func(resourceType string, names []string) {
		for _, name := range names {
			requests = append(requests, topology.ResourceRef{
				ResourceType: resourceType, Namespace: namespace, Name: name,
			})
		}
	}
	if opts.IncludeConfig {
		appendRefs("configmaps", refs.configMaps)
		appendRefs("secrets", refs.secrets)
	}
	if opts.IncludeStorage {
		appendRefs("persistentvolumeclaims", refs.pvcs)
	}
	if refs.serviceAccount != "" {
		appendRefs("serviceaccounts", []string{refs.serviceAccount})
	}
	return requests
}

func (m *WorkloadMatcher) workloadListRequests(
	namespace string,
	opts topology.BuildOptions,
) []topology.ListRequest {
	var requests []topology.ListRequest
	if opts.IncludeNetwork {
		requests = append(requests, topology.ListRequest{
			Key: "services", ResourceType: "services", Namespace: namespace,
		})
	}
	if opts.IncludeScaling {
		requests = append(requests,
			topology.ListRequest{Key: "hpas", ResourceType: "horizontalpodautoscalers", Namespace: namespace},
			topology.ListRequest{Key: "pdbs", ResourceType: "poddisruptionbudgets", Namespace: namespace},
		)
	}
	return requests
}

func (m *WorkloadMatcher) fetchWorkloadRelations(
	ctx context.Context,
	crawler topology.Crawler,
	getRequests []topology.ResourceRef,
	listRequests []topology.ListRequest,
	maxConcurrent int,
) (map[string]*topology.Node, []topology.PartialError, map[string][]*topology.Node, []topology.PartialError) {
	var getResults map[string]*topology.Node
	var getErrors []topology.PartialError
	var listResults map[string][]*topology.Node
	var listErrors []topology.PartialError
	var wg sync.WaitGroup
	if len(getRequests) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			getResults, getErrors = crawler.GetResourcesBatch(ctx, getRequests, maxConcurrent)
		}()
	}
	if len(listRequests) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			listResults, listErrors = crawler.ListResourcesMultiple(ctx, listRequests, maxConcurrent)
		}()
	}
	wg.Wait()
	return getResults, getErrors, listResults, listErrors
}

func (m *WorkloadMatcher) appendWorkloadDependencies(
	node *topology.Node,
	dependencies map[string]*topology.Node,
	result *topology.MatchResult,
) {
	for _, dependency := range dependencies {
		if dependency.Kind == "Secret" {
			EnrichSecretSummary(dependency)
		}
		relation := workloadDependencyRelation(dependency.Kind)
		appendRelatedNode(result, dependency, node.ID, dependency.ID, relation)
	}
}

func workloadDependencyRelation(kind string) topology.RelationType {
	switch kind {
	case "ConfigMap", "Secret":
		return topology.RelationUsesConfig
	case "PersistentVolumeClaim":
		return topology.RelationUsesStorage
	case "ServiceAccount":
		return topology.RelationUsesIdentity
	default:
		return topology.RelationUnspecified
	}
}

func (m *WorkloadMatcher) appendSelectingServices(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	services []*topology.Node,
	podTemplateLabels map[string]string,
	result *topology.MatchResult,
) {
	var unmatched []*topology.Node
	for _, service := range services {
		if crawler.MatchSelector(podTemplateLabels, crawler.ParseSelector(service.Object)) {
			appendRelatedNode(result, service, service.ID, node.ID, topology.RelationSelects)
		} else {
			unmatched = append(unmatched, service)
		}
	}
	if node.Kind == "Pod" || len(unmatched) == 0 {
		return
	}
	m.appendPodMatchedServices(ctx, node, crawler, unmatched, result)
}

func (m *WorkloadMatcher) appendPodMatchedServices(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	services []*topology.Node,
	result *topology.MatchResult,
) {
	workloadSelector := crawler.ParseSelector(node.Object)
	if len(workloadSelector) == 0 {
		return
	}
	pods, err := crawler.ListResources(ctx, "pods", node.Namespace, selectorMapToString(workloadSelector))
	if err != nil || len(pods) == 0 {
		return
	}
	podLabelUnion := make(map[string]string)
	for _, pod := range pods {
		for key, value := range crawler.ParseLabels(pod.Object) {
			podLabelUnion[key] = value
		}
	}
	for _, service := range services {
		if crawler.MatchSelector(podLabelUnion, crawler.ParseSelector(service.Object)) {
			appendRelatedNode(result, service, service.ID, node.ID, topology.RelationSelects)
		}
	}
}

func (m *WorkloadMatcher) appendScalingRelations(
	node *topology.Node,
	crawler topology.Crawler,
	listResults map[string][]*topology.Node,
	podTemplateLabels map[string]string,
	result *topology.MatchResult,
) {
	for _, hpa := range listResults["hpas"] {
		if m.hpaTargets(hpa.Object, node) {
			appendRelatedNode(result, hpa, hpa.ID, node.ID, topology.RelationScales)
		}
	}
	for _, pdb := range listResults["pdbs"] {
		if crawler.MatchSelector(podTemplateLabels, m.parsePDBSelector(pdb.Object)) {
			appendRelatedNode(result, pdb, pdb.ID, node.ID, topology.RelationProtects)
		}
	}
}

func appendRelatedNode(
	result *topology.MatchResult,
	relatedNode *topology.Node,
	sourceID string,
	targetID string,
	relation topology.RelationType,
) {
	result.Nodes = append(result.Nodes, relatedNode)
	result.Edges = append(result.Edges, &topology.Edge{
		ID:       topology.MakeEdgeID(sourceID, targetID, relation),
		Source:   sourceID,
		Target:   targetID,
		Relation: relation,
		Style:    topology.StyleForRelation(relation),
	})
}

// getWorkloadSpec returns the pod spec from workload object.
// For Deployment/StatefulSet/DaemonSet: spec.template.spec
// For ReplicaSet: spec.template.spec
// For CronJob: spec.jobTemplate.spec.template.spec
// For Job: spec.template.spec
// For Pod: spec
func (m *WorkloadMatcher) getWorkloadSpec(node *topology.Node) map[string]any {
	obj := node.Object
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return nil
	}

	switch node.Kind {
	case "Pod":
		return spec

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
		return m.getMapField(template, "spec")

	default:
		// Deployment, StatefulSet, DaemonSet, ReplicaSet, Job
		// spec.template.spec
		template, ok := spec["template"].(map[string]any)
		if !ok {
			return nil
		}
		return m.getMapField(template, "spec")
	}
}

// parseConfigMapRefs extracts ConfigMap names from pod spec.
func (m *WorkloadMatcher) parseConfigMapRefs(spec map[string]any) []string {
	return m.parseConfigRefs(spec, "configMapKeyRef", "configMapRef", "configMap", "name", false)
}

// parseSecretRefs extracts Secret names from pod spec.
func (m *WorkloadMatcher) parseSecretRefs(spec map[string]any) []string {
	return m.parseConfigRefs(spec, "secretKeyRef", "secretRef", "secret", "secretName", true)
}

func (m *WorkloadMatcher) parseConfigRefs(
	spec map[string]any,
	keyRef string,
	objectRef string,
	volumeKey string,
	volumeNameKey string,
	includeImagePullSecrets bool,
) []string {
	refs := make(map[string]bool)
	for _, containerField := range []string{"containers", "initContainers"} {
		for _, container := range objectMaps(spec[containerField]) {
			m.parseConfigRefsFromContainer(container, refs, keyRef, objectRef)
		}
	}
	for _, volume := range objectMaps(spec["volumes"]) {
		m.parseConfigRefsFromVolume(volume, refs, volumeKey, volumeNameKey)
	}
	if includeImagePullSecrets {
		addNamedRefs(refs, objectMaps(spec["imagePullSecrets"]), "name")
	}

	result := make([]string, 0, len(refs))
	for name := range refs {
		result = append(result, name)
	}
	return result
}

func (m *WorkloadMatcher) parseConfigRefsFromContainer(
	container map[string]any,
	refs map[string]bool,
	keyRef string,
	objectRef string,
) {
	for _, envVar := range objectMaps(container["env"]) {
		addNamedRef(refs, nestedValue(envVar, "valueFrom", keyRef), "name")
	}
	for _, envFrom := range objectMaps(container["envFrom"]) {
		addNamedRef(refs, envFrom[objectRef], "name")
	}
}

func (m *WorkloadMatcher) parseConfigRefsFromVolume(
	volume map[string]any,
	refs map[string]bool,
	volumeKey string,
	volumeNameKey string,
) {
	addNamedRef(refs, volume[volumeKey], volumeNameKey)
	for _, source := range objectMaps(nestedValue(volume, "projected", "sources")) {
		addNamedRef(refs, source[volumeKey], "name")
	}
}

func addNamedRefs(refs map[string]bool, objects []map[string]any, field string) {
	for _, object := range objects {
		addNamedRef(refs, object, field)
	}
}

func addNamedRef(refs map[string]bool, value any, field string) {
	object, ok := value.(map[string]any)
	if !ok {
		return
	}
	if name, _ := object[field].(string); name != "" {
		refs[name] = true
	}
}

// parsePVCRefs extracts PVC names from pod spec volumes.
func (m *WorkloadMatcher) parsePVCRefs(spec map[string]any) []string {
	var refs []string

	volumes, ok := spec["volumes"].([]any)
	if !ok {
		return refs
	}

	for _, v := range volumes {
		volume, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if pvc, ok := volume["persistentVolumeClaim"].(map[string]any); ok {
			if name, ok := pvc["claimName"].(string); ok && name != "" {
				refs = append(refs, name)
			}
		}
	}

	return refs
}

// parseServiceAccountName extracts ServiceAccount name from pod spec.
func (m *WorkloadMatcher) parseServiceAccountName(spec map[string]any) string {
	if name, ok := spec["serviceAccountName"].(string); ok && name != "" {
		return name
	}
	// Default SA
	return "default"
}

// addOwnerRelations adds owner nodes and edges from ownerReferences.
func (m *WorkloadMatcher) addOwnerRelations(
	ctx context.Context,
	crawler topology.Crawler,
	node *topology.Node,
	ownerRefs []topology.OwnerRef,
	result *topology.MatchResult,
	opts topology.BuildOptions,
) {
	var getRequests []topology.ResourceRef

	for _, ref := range ownerRefs {
		resourceType := crawler.KindToResourceType(ref.Kind)
		getRequests = append(getRequests, topology.ResourceRef{
			ResourceType: resourceType,
			Namespace:    node.Namespace,
			Name:         ref.Name,
		})
	}

	owners, errors := crawler.GetResourcesBatch(ctx, getRequests, opts.MaxConcurrent)
	result.Errors = append(result.Errors, errors...)

	for _, owner := range owners {
		result.Nodes = append(result.Nodes, owner)
		result.Edges = append(result.Edges, &topology.Edge{
			ID:       topology.MakeEdgeID(owner.ID, node.ID, topology.RelationOwns),
			Source:   owner.ID,
			Target:   node.ID,
			Relation: topology.RelationOwns,
			Style:    topology.StyleForRelation(topology.RelationOwns),
		})
	}
}

// hpaTargets checks if HPA targets the given workload.
func (m *WorkloadMatcher) hpaTargets(hpaObj map[string]any, workload *topology.Node) bool {
	spec, ok := hpaObj["spec"].(map[string]any)
	if !ok {
		return false
	}

	scaleTargetRef, ok := spec["scaleTargetRef"].(map[string]any)
	if !ok {
		return false
	}

	kind, _ := scaleTargetRef["kind"].(string)
	name, _ := scaleTargetRef["name"].(string)

	return kind == workload.Kind && name == workload.Name
}

// parsePDBSelector parses selector from PDB spec.
func (m *WorkloadMatcher) parsePDBSelector(pdbObj map[string]any) map[string]string {
	spec, ok := pdbObj["spec"].(map[string]any)
	if !ok {
		return nil
	}

	selector, ok := spec["selector"].(map[string]any)
	if !ok {
		return nil
	}

	matchLabels, ok := selector["matchLabels"].(map[string]any)
	if !ok {
		return nil
	}

	result := make(map[string]string)
	for k, v := range matchLabels {
		if strVal, ok := v.(string); ok {
			result[k] = strVal
		}
	}
	return result
}

// getMapField safely gets a map field from object.
func (m *WorkloadMatcher) getMapField(obj map[string]any, field string) map[string]any {
	if val, ok := obj[field].(map[string]any); ok {
		return val
	}
	return nil
}

// ensure WorkloadMatcher implements Matcher interface
var _ topology.Matcher = (*WorkloadMatcher)(nil)
