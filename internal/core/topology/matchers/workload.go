// Package matchers provides resource relationship discovery implementations.
// Each matcher handles specific resource kinds and discovers their relations.
package matchers

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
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

	// A pod shown at its workload has the relations of the workload
	ownerRefs := crawler.ParseOwnerReferences(node.Object)
	if node.Kind == "Pod" && opts.IncludePods && opts.CurrentDepth > 0 && len(ownerRefs) > 0 {
		return result, nil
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
	if len(ownerRefs) > 0 && node.Kind != "Deployment" {
		// Only search for parent if this isn't a top-level resource
		m.addOwnerRelations(ctx, crawler, node, ownerRefs, result, opts)
	}

	getRequests := m.workloadGetRequests(node.Namespace, refs, opts)
	listRequests := m.workloadListRequests(node.Namespace, opts)
	if opts.IncludeStorage && len(objectMaps(nestedValue(node.Object, "spec", "volumeClaimTemplates"))) > 0 {
		listRequests = append(listRequests, topology.ListRequest{
			Key: "claims", ResourceType: "persistentvolumeclaims", Namespace: node.Namespace,
		})
	}
	getResults, getErrors, listResults, listErrors := m.fetchWorkloadRelations(
		ctx, crawler, getRequests, listRequests, opts.MaxConcurrent,
	)
	m.appendWorkloadDependencies(node, getResults, result)
	result.Errors = append(result.Errors, slices.DeleteFunc(getErrors, func(err topology.PartialError) bool {
		return err.Code == topology.ErrorNotFound && mayBeAbsent(spec, err.ResourceID)
	})...)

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

	// There may be hundreds of these: last, so that they leave room for the rest
	appendTemplateClaims(node, listResults["claims"], result)
	if opts.IncludePods && node.Kind != "Pod" {
		m.appendPods(ctx, node, crawler, opts, result)
	}

	return result, nil
}

// shownClaims is how many claims of a StatefulSet are shown. They are all alike,
// and each brings a volume.
const shownClaims = 20

// appendTemplateClaims adds the claims made from a StatefulSet's templates, those
// of the first pods first; the summary says when there are more.
func appendTemplateClaims(set *topology.Node, claims []*topology.Node, result *topology.MatchResult) {
	own := slices.DeleteFunc(slices.Clone(claims), func(claim *topology.Node) bool { return !claimTemplateOf(set, claim.Name) })
	slices.SortFunc(own, func(a, b *topology.Node) int {
		return cmp.Or(cmp.Compare(ordinalOf(a), ordinalOf(b)), cmp.Compare(a.Name, b.Name))
	})
	if len(own) > shownClaims {
		set.Summary["claims"] = fmt.Sprintf("%d, the first %d shown", len(own), shownClaims)
		own = own[:shownClaims]
	}
	for _, claim := range own {
		appendRelatedNode(result, claim, set.ID, claim.ID, topology.RelationUsesStorage)
	}
}

func ordinalOf(claim *topology.Node) int {
	ordinal, _ := strconv.Atoi(claim.Name[strings.LastIndex(claim.Name, "-")+1:])
	return ordinal
}

// appendPods adds the pods the workload runs, itself or by a ReplicaSet or Job
// of its own. The pods are asked for by selectors only: a graph may have dozens
// of workloads, and a namespace thousands of pods.
func (m *WorkloadMatcher) appendPods(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
	result *topology.MatchResult,
) {
	list := func(requests ...topology.ListRequest) map[string][]*topology.Node {
		lists, errors := crawler.ListResourcesMultiple(ctx, requests, opts.MaxConcurrent)
		result.Errors = append(result.Errors, errors...)
		return lists
	}
	selecting := []*topology.Node{node}
	if node.Kind == "CronJob" { // has no selector, its Jobs do
		const jobs = "jobs"
		selecting = slices.DeleteFunc(list(topology.ListRequest{Key: jobs, ResourceType: jobs, Namespace: node.Namespace})[jobs],
			func(job *topology.Node) bool {
				return !slices.ContainsFunc(crawler.ParseOwnerReferences(job.Object),
					func(ref topology.OwnerRef) bool { return ref.Kind == node.Kind && ref.Name == node.Name })
			})
	}
	var requests []topology.ListRequest
	for _, workload := range selecting {
		selector, err := labelSelector(nestedValue(workload.Object, "spec", "selector"))
		if err == nil && selector != "" {
			requests = append(requests, topology.ListRequest{
				Key: workload.ID, ResourceType: "pods", Namespace: node.Namespace, LabelSelector: selector,
			})
		}
	}
	lists := list(requests...)
	var pods []*topology.Node
	for _, request := range requests {
		pods = append(pods, lists[request.Key]...)
	}

	own, failed := make([]bool, len(pods)), make([]*topology.PartialError, len(pods))
	topology.InParallel(len(pods), opts.MaxConcurrent, func(i int) {
		var owners []*topology.Node
		owners, failed[i] = topology.OwnersOf(ctx, crawler, pods[i])
		own[i] = slices.ContainsFunc(owners, func(owner *topology.Node) bool { return owner.ID == node.ID })
	})
	for i, pod := range pods {
		switch {
		case own[i]:
			appendRelatedNode(result, pod, node.ID, pod.ID, topology.RelationOwns)
		case failed[i] != nil: // whose it is is not known
			result.Errors = append(result.Errors, *failed[i])
		}
	}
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

// mayBeAbsent says the pod runs without a ConfigMap or Secret, by its node ID:
// every reference to it is optional.
func mayBeAbsent(spec map[string]any, id string) bool {
	kind, name := id[:strings.Index(id+"/", "/")], id[strings.LastIndex(id, "/")+1:]
	references, optional := 0, 0
	count := func(reference any, field string) {
		if object, _ := reference.(map[string]any); object != nil && object[field] == name {
			references++
			if object["optional"] == true {
				optional++
			}
		}
	}
	prefix, volumeName := "configMap", "name"
	if kind == "Secret" {
		prefix, volumeName = "secret", "secretName"
	}
	for _, container := range slices.Concat(objectMaps(spec["containers"]), objectMaps(spec["initContainers"])) {
		for _, env := range objectMaps(container["env"]) {
			count(nestedValue(env, "valueFrom", prefix+"KeyRef"), "name")
		}
		for _, envFrom := range objectMaps(container["envFrom"]) {
			count(envFrom[prefix+"Ref"], "name")
		}
	}
	for _, volume := range objectMaps(spec["volumes"]) {
		count(volume[prefix], volumeName)
		for _, source := range objectMaps(nestedValue(volume, "projected", "sources")) {
			count(source[prefix], "name")
		}
	}
	if kind == "Secret" {
		for _, pull := range objectMaps(spec["imagePullSecrets"]) {
			count(pull, "name")
		}
	}
	return references > 0 && references == optional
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
		getRequests = append(getRequests, topology.OwnerResource(ctx, crawler, ref, node.Namespace))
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
