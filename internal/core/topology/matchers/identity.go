// Package matchers provides resource relationship discovery implementations.
// This file implements IdentityMatcher for RBAC resources.
// Handles ServiceAccount, Role, ClusterRole, RoleBinding, ClusterRoleBinding.
package matchers

import (
	"context"

	"vortilis.com/vorpilot/internal/core/topology"
)

// IdentityMatcher discovers relations for identity/RBAC resources.
// Handles: ServiceAccount, Role, ClusterRole, RoleBinding, ClusterRoleBinding
type IdentityMatcher struct{}

type bindingRoleRef struct {
	bindingID string
	roleKind  string
	ref       topology.ResourceRef
}

// NewIdentityMatcher creates a new IdentityMatcher.
func NewIdentityMatcher() *IdentityMatcher {
	return &IdentityMatcher{}
}

// Kinds returns the resource kinds this matcher handles.
func (m *IdentityMatcher) Kinds() []string {
	return []string{
		"ServiceAccount", "Role", "ClusterRole",
		"RoleBinding", "ClusterRoleBinding",
	}
}

// Match finds related resources for an identity/RBAC node.
func (m *IdentityMatcher) Match(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
) (*topology.MatchResult, error) {
	switch node.Kind {
	case "ServiceAccount":
		return m.matchServiceAccount(ctx, node, crawler, opts)
	case "Role":
		return m.matchRole(ctx, node, crawler, opts)
	case "ClusterRole":
		return m.matchClusterRole(ctx, node, crawler, opts)
	case "RoleBinding":
		return m.matchRoleBinding(ctx, node, crawler, opts)
	case "ClusterRoleBinding":
		return m.matchClusterRoleBinding(ctx, node, crawler, opts)
	default:
		return &topology.MatchResult{}, nil
	}
}

// matchServiceAccount finds relations for ServiceAccount.
// Relations:
// - Up (reverse): Workloads using this SA (only for root node, depth=0)
// - Side: RoleBindings where SA in subjects (if include_rbac)
// - Side: ClusterRoleBindings where SA in subjects (if include_rbac)
// - Down (via Binding): Roles from roleRef (if include_rbac)
//
// Reverse workload search is ONLY performed when SA is the entry point (depth=0).
// When SA is discovered as a dependency (depth>0), we skip reverse search to avoid graph explosion.
// Example: Deployment -> ServiceAccount -> [skip finding all other Deployments using this SA]
func (m *IdentityMatcher) matchServiceAccount(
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

	requests := m.serviceAccountListRequests(node.Namespace, opts)
	results, errors := crawler.ListResourcesMultiple(ctx, requests, opts.MaxConcurrent)
	result.Errors = append(result.Errors, errors...)
	if opts.CurrentDepth == 0 {
		m.appendServiceAccountWorkloads(node, results, result)
	}
	if opts.IncludeConfig {
		m.appendServiceAccountSecrets(ctx, node, crawler, result)
	}
	if opts.IncludeRBAC {
		m.appendServiceAccountRBAC(ctx, node, crawler, results, result, opts.MaxConcurrent)
	}

	return result, nil
}

func (m *IdentityMatcher) serviceAccountListRequests(
	namespace string,
	opts topology.BuildOptions,
) []topology.ListRequest {
	var requests []topology.ListRequest
	if opts.CurrentDepth == 0 {
		requests = append(requests,
			topology.ListRequest{Key: "deployments", ResourceType: "deployments", Namespace: namespace},
			topology.ListRequest{Key: "statefulsets", ResourceType: "statefulsets", Namespace: namespace},
			topology.ListRequest{Key: "daemonsets", ResourceType: "daemonsets", Namespace: namespace},
		)
	}
	if opts.IncludeRBAC {
		requests = append(requests,
			topology.ListRequest{Key: "rolebindings", ResourceType: "rolebindings", Namespace: namespace},
			topology.ListRequest{Key: "clusterrolebindings", ResourceType: "clusterrolebindings"},
		)
	}
	return requests
}

func (m *IdentityMatcher) appendServiceAccountWorkloads(
	node *topology.Node,
	results map[string][]*topology.Node,
	result *topology.MatchResult,
) {
	for _, key := range []string{"deployments", "statefulsets", "daemonsets"} {
		for _, workload := range results[key] {
			if m.workloadUsesSA(workload, node.Name) {
				appendRelatedNode(result, workload, workload.ID, node.ID, topology.RelationUsesIdentity)
			}
		}
	}
}

func (m *IdentityMatcher) appendServiceAccountSecrets(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	result *topology.MatchResult,
) {
	secrets, err := crawler.ListResources(ctx, "secrets", node.Namespace, "")
	if err != nil {
		result.Errors = append(result.Errors, topology.PartialError{
			ResourceID: node.ID, Message: err.Error(), Code: topology.ErrorAPIError,
		})
		return
	}
	for _, secret := range secrets {
		if m.secretBelongsToSA(secret, node.Name) {
			EnrichSecretSummary(secret)
			appendRelatedNode(result, secret, node.ID, secret.ID, topology.RelationOwns)
		}
	}
}

func (m *IdentityMatcher) appendServiceAccountRBAC(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	results map[string][]*topology.Node,
	result *topology.MatchResult,
	maxConcurrent int,
) {
	var bindingRefs []bindingRoleRef
	bindingRefs = m.appendMatchingBindings(
		node, results["rolebindings"], node.Namespace, result, bindingRefs,
	)
	bindingRefs = m.appendMatchingBindings(
		node, results["clusterrolebindings"], "", result, bindingRefs,
	)
	if len(bindingRefs) == 0 {
		return
	}

	roleRefs := make([]topology.ResourceRef, len(bindingRefs))
	for i, bindingRef := range bindingRefs {
		roleRefs[i] = bindingRef.ref
	}
	roles, errors := crawler.GetResourcesBatch(ctx, roleRefs, maxConcurrent)
	result.Errors = append(result.Errors, errors...)
	roleByID := make(map[string]*topology.Node)
	for _, role := range roles {
		roleByID[role.ID] = role
		result.Nodes = append(result.Nodes, role)
	}
	for _, bindingRef := range bindingRefs {
		roleID := topology.MakeNodeID(bindingRef.roleKind, bindingRef.ref.Namespace, bindingRef.ref.Name)
		if _, found := roleByID[roleID]; found {
			result.Edges = append(result.Edges, &topology.Edge{
				ID:       topology.MakeEdgeID(bindingRef.bindingID, roleID, topology.RelationBinds),
				Source:   bindingRef.bindingID,
				Target:   roleID,
				Relation: topology.RelationBinds,
				Style:    topology.StyleForRelation(topology.RelationBinds),
			})
		}
	}
}

func (m *IdentityMatcher) appendMatchingBindings(
	node *topology.Node,
	bindings []*topology.Node,
	roleNamespace string,
	result *topology.MatchResult,
	refs []bindingRoleRef,
) []bindingRoleRef {
	for _, binding := range bindings {
		if !m.bindingHasSubject(binding.Object, node.Name, node.Namespace) {
			continue
		}
		appendRelatedNode(result, binding, binding.ID, node.ID, topology.RelationGrants)
		if ref, kind := m.parseRoleRefWithKind(binding.Object, roleNamespace); ref != nil {
			refs = append(refs, bindingRoleRef{bindingID: binding.ID, roleKind: kind, ref: *ref})
		}
	}
	return refs
}

// matchRole finds relations for Role.
// Relations:
// - Up (reverse): RoleBindings referencing this role
func (m *IdentityMatcher) matchRole(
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

	if !opts.IncludeRBAC {
		return result, nil
	}

	// List RoleBindings in same namespace
	bindings, err := crawler.ListResources(ctx, "rolebindings", node.Namespace, "")
	if err != nil {
		result.Errors = append(result.Errors, topology.PartialError{
			ResourceID: node.ID,
			Message:    err.Error(),
			Code:       topology.ErrorAPIError,
		})
		return result, nil
	}

	for _, binding := range bindings {
		if m.bindingReferencesRole(binding.Object, "Role", node.Name) {
			result.Nodes = append(result.Nodes, binding)
			result.Edges = append(result.Edges, &topology.Edge{
				ID:       topology.MakeEdgeID(binding.ID, node.ID, topology.RelationBinds),
				Source:   binding.ID,
				Target:   node.ID,
				Relation: topology.RelationBinds,
				Style:    topology.StyleForRelation(topology.RelationBinds),
			})
		}
	}

	return result, nil
}

// matchClusterRole finds relations for ClusterRole.
// Relations:
// - Up (reverse): ClusterRoleBindings and RoleBindings referencing this role
func (m *IdentityMatcher) matchClusterRole(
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

	if !opts.IncludeRBAC {
		return result, nil
	}

	// List ClusterRoleBindings
	bindings, err := crawler.ListResources(ctx, "clusterrolebindings", "", "")
	if err != nil {
		result.Errors = append(result.Errors, topology.PartialError{
			ResourceID: node.ID,
			Message:    err.Error(),
			Code:       topology.ErrorAPIError,
		})
		return result, nil
	}

	for _, binding := range bindings {
		if m.bindingReferencesRole(binding.Object, "ClusterRole", node.Name) {
			result.Nodes = append(result.Nodes, binding)
			result.Edges = append(result.Edges, &topology.Edge{
				ID:       topology.MakeEdgeID(binding.ID, node.ID, topology.RelationBinds),
				Source:   binding.ID,
				Target:   node.ID,
				Relation: topology.RelationBinds,
				Style:    topology.StyleForRelation(topology.RelationBinds),
			})
		}
	}

	return result, nil
}

// matchRoleBinding finds relations for RoleBinding.
// Relations:
// - Up: ServiceAccounts in subjects
// - Down: Role from roleRef
func (m *IdentityMatcher) matchRoleBinding(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
) (*topology.MatchResult, error) {
	return m.matchBinding(ctx, node, crawler, opts, false)
}

// matchClusterRoleBinding finds relations for ClusterRoleBinding.
// Relations:
// - Up: ServiceAccounts in subjects
// - Down: ClusterRole from roleRef
func (m *IdentityMatcher) matchClusterRoleBinding(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
) (*topology.MatchResult, error) {
	return m.matchBinding(ctx, node, crawler, opts, true)
}

// matchBinding is shared logic for RoleBinding and ClusterRoleBinding.
func (m *IdentityMatcher) matchBinding(
	ctx context.Context,
	node *topology.Node,
	crawler topology.Crawler,
	opts topology.BuildOptions,
	isClusterBinding bool,
) (*topology.MatchResult, error) {
	result := &topology.MatchResult{
		Nodes:  make([]*topology.Node, 0),
		Edges:  make([]*topology.Edge, 0),
		Errors: make([]topology.PartialError, 0),
	}

	var getRequests []topology.ResourceRef

	// Get subjects (ServiceAccounts)
	subjects := m.parseSubjects(node.Object)
	for _, subj := range subjects {
		if subj.Kind == "ServiceAccount" {
			getRequests = append(getRequests, topology.ResourceRef{
				ResourceType: "serviceaccounts",
				Namespace:    subj.Namespace,
				Name:         subj.Name,
			})
		}
	}

	// Get role from roleRef
	if opts.IncludeRBAC {
		namespace := node.Namespace
		if isClusterBinding {
			namespace = ""
		}
		if ref := m.parseRoleRef(node.Object, namespace); ref != nil {
			getRequests = append(getRequests, *ref)
		}
	}

	// Execute batch GET
	if len(getRequests) > 0 {
		nodes, errors := crawler.GetResourcesBatch(ctx, getRequests, opts.MaxConcurrent)
		result.Errors = append(result.Errors, errors...)

		for _, n := range nodes {
			result.Nodes = append(result.Nodes, n)

			var relType topology.RelationType
			if n.Kind == "ServiceAccount" {
				relType = topology.RelationGrants
			} else {
				relType = topology.RelationBinds
			}

			result.Edges = append(result.Edges, &topology.Edge{
				ID:       topology.MakeEdgeID(node.ID, n.ID, relType),
				Source:   node.ID,
				Target:   n.ID,
				Relation: relType,
				Style:    topology.StyleForRelation(relType),
			})
		}
	}

	return result, nil
}

// workloadUsesSA checks if workload uses the given ServiceAccount.
func (m *IdentityMatcher) workloadUsesSA(workload *topology.Node, saName string) bool {
	spec := m.getWorkloadSpec(workload)
	if spec == nil {
		return false
	}

	sa, ok := spec["serviceAccountName"].(string)
	if !ok || sa == "" {
		sa = "default"
	}
	return sa == saName
}

// getWorkloadSpec returns the pod spec from workload object.
func (m *IdentityMatcher) getWorkloadSpec(node *topology.Node) map[string]any {
	obj := node.Object
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return nil
	}

	template, ok := spec["template"].(map[string]any)
	if !ok {
		return nil
	}
	podSpec, _ := template["spec"].(map[string]any)
	return podSpec
}

// Subject represents a binding subject.
type Subject struct {
	Kind      string
	Name      string
	Namespace string
}

// parseSubjects extracts subjects from binding object.
func (m *IdentityMatcher) parseSubjects(obj map[string]any) []Subject {
	subjects, ok := obj["subjects"].([]any)
	if !ok {
		return nil
	}

	var result []Subject
	for _, s := range subjects {
		subj, ok := s.(map[string]any)
		if !ok {
			continue
		}
		result = append(result, Subject{
			Kind:      m.getString(subj, "kind"),
			Name:      m.getString(subj, "name"),
			Namespace: m.getString(subj, "namespace"),
		})
	}
	return result
}

// bindingHasSubject checks if binding has subject matching SA name and namespace.
func (m *IdentityMatcher) bindingHasSubject(obj map[string]any, saName, saNamespace string) bool {
	subjects := m.parseSubjects(obj)
	for _, subj := range subjects {
		if subj.Kind == "ServiceAccount" && subj.Name == saName {
			// For RoleBinding, subject namespace must match (or be empty for all)
			// For ClusterRoleBinding, check namespace field
			if subj.Namespace == "" || subj.Namespace == saNamespace {
				return true
			}
		}
	}
	return false
}

// parseRoleRef extracts role reference from binding.
func (m *IdentityMatcher) parseRoleRef(obj map[string]any, defaultNamespace string) *topology.ResourceRef {
	ref, _ := m.parseRoleRefWithKind(obj, defaultNamespace)
	return ref
}

// parseRoleRefWithKind extracts role reference and kind from binding.
// Returns (ref, kind) where kind is "Role" or "ClusterRole".
func (m *IdentityMatcher) parseRoleRefWithKind(obj map[string]any, defaultNamespace string) (*topology.ResourceRef, string) {
	roleRef, ok := obj["roleRef"].(map[string]any)
	if !ok {
		return nil, ""
	}

	kind := m.getString(roleRef, "kind")
	name := m.getString(roleRef, "name")
	if kind == "" || name == "" {
		return nil, ""
	}

	namespace := ""
	if kind == "Role" {
		namespace = defaultNamespace
	}

	var resourceType string
	switch kind {
	case "Role":
		resourceType = "roles"
	case "ClusterRole":
		resourceType = "clusterroles"
	default:
		return nil, ""
	}

	return &topology.ResourceRef{
		ResourceType: resourceType,
		Namespace:    namespace,
		Name:         name,
	}, kind
}

// bindingReferencesRole checks if binding references the given role.
func (m *IdentityMatcher) bindingReferencesRole(obj map[string]any, expectedKind, expectedName string) bool {
	roleRef, ok := obj["roleRef"].(map[string]any)
	if !ok {
		return false
	}
	kind := m.getString(roleRef, "kind")
	name := m.getString(roleRef, "name")
	return kind == expectedKind && name == expectedName
}

// getString safely gets a string field from map.
func (m *IdentityMatcher) getString(obj map[string]any, field string) string {
	if val, ok := obj[field].(string); ok {
		return val
	}
	return ""
}

// secretBelongsToSA checks if secret is a token for the given ServiceAccount.
// Checks:
// 1. type == "kubernetes.io/service-account-token"
// 2. annotation "kubernetes.io/service-account.name" == saName
func (m *IdentityMatcher) secretBelongsToSA(secret *topology.Node, saName string) bool {
	// Check type
	secretType, _ := secret.Object["type"].(string)
	if secretType != "kubernetes.io/service-account-token" {
		return false
	}

	// Check annotation
	metadata, ok := secret.Object["metadata"].(map[string]any)
	if !ok {
		return false
	}
	annotations, ok := metadata["annotations"].(map[string]any)
	if !ok {
		return false
	}
	annotatedSA, _ := annotations["kubernetes.io/service-account.name"].(string)
	return annotatedSA == saName
}

// ensure IdentityMatcher implements Matcher interface
var _ topology.Matcher = (*IdentityMatcher)(nil)
