/**
 * permissions.go - Desktop backend wrapper for Scout AuthService
 *
 * Provides Go bindings for permission report API:
 * - GetAllPermissions: the full report, or some of its namespaces
 * - GetPermissionsSummary: quick cluster-scope only
 * - CheckCreateAccess: may the caller create one resource type in one
 *   namespace (the create form) — one review, no license feature
 */
package backend

import (
	"context"

	"google.golang.org/grpc"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// Types for frontend (matches types.ts)

type PermissionSet struct {
	ResourceRules []ResourceRule `json:"resourceRules"`
	Incomplete    bool           `json:"incomplete"`
}

type ResourceRule struct {
	Verbs         []string `json:"verbs"`
	ApiGroups     []string `json:"apiGroups"`
	Resources     []string `json:"resources"`
	ResourceNames []string `json:"resourceNames,omitempty"`
}

// AllPermissionsResponse - full permissions report (fields: auth.proto)
type AllPermissionsResponse struct {
	ClusterScope        PermissionSet            `json:"clusterScope"`
	Namespaces          map[string]PermissionSet `json:"namespaces"`
	NamespaceCount      int                      `json:"namespaceCount"`
	UncheckedNamespaces []string                 `json:"uncheckedNamespaces"`
	NamespacesLimited   bool                     `json:"namespacesLimited"`
	NamespacesTruncated bool                     `json:"namespacesTruncated"`
	NamespacesProblem   string                   `json:"namespacesProblem"`
}

// PermissionsSummaryResponse - quick cluster-scope only
type PermissionsSummaryResponse struct {
	ClusterScope PermissionSet `json:"clusterScope"`
}

// maxPermissionsReport bounds the report's message within this process. At
// gRPC's own 4 MiB the report of a cluster admin with a long list of rules
// fails from about 760 namespaces on.
const maxPermissionsReport = 128 << 20

// GetAllPermissions - full report; namespaces: only these (empty = all)
func (b *ScoutBackend) GetAllPermissions(clusterId string, namespaces []string) (AllPermissionsResponse, error) {
	resp, err := b.authClient.GetAllPermissions(
		context.Background(),
		&scoutv1.GetAllPermissionsRequest{ClusterId: clusterId, Namespaces: namespaces},
		grpc.MaxCallRecvMsgSize(maxPermissionsReport),
	)
	if err != nil {
		return AllPermissionsResponse{}, err
	}

	return convertAllPermissionsResponse(resp), nil
}

// GetPermissionsSummary - quick check, cluster-scope only (fast)
func (b *ScoutBackend) GetPermissionsSummary(clusterId string) (PermissionsSummaryResponse, error) {
	resp, err := b.authClient.GetPermissionsSummary(
		context.Background(),
		&scoutv1.GetPermissionsSummaryRequest{ClusterId: clusterId},
	)
	if err != nil {
		return PermissionsSummaryResponse{}, err
	}

	return PermissionsSummaryResponse{ClusterScope: convertPermissionSet(resp.ClusterScope)}, nil
}

// CreateAccessResponse - answer of CheckCreateAccess (matches types.ts)
type CreateAccessResponse struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"`
}

// CheckCreateAccess asks whether the caller may create resource of group in
// namespace ("" = cluster-scoped / cluster-wide). An undecided review comes
// back as an error (Unavailable); the frontend then lets the dry-run decide.
func (b *ScoutBackend) CheckCreateAccess(clusterId, group, resource, namespace string) (CreateAccessResponse, error) {
	resp, err := b.authClient.CheckCreateAccess(
		context.Background(),
		&scoutv1.CheckCreateAccessRequest{
			ClusterId: clusterId, Group: group, Resource: resource, Namespace: namespace,
		},
	)
	if err != nil {
		return CreateAccessResponse{}, err
	}
	return CreateAccessResponse{Allowed: resp.Allowed, Reason: resp.Reason}, nil
}

func convertAllPermissionsResponse(resp *scoutv1.GetAllPermissionsResponse) AllPermissionsResponse {
	result := AllPermissionsResponse{
		ClusterScope:        convertPermissionSet(resp.ClusterScope),
		Namespaces:          make(map[string]PermissionSet, len(resp.Namespaces)),
		NamespaceCount:      int(resp.NamespaceCount),
		UncheckedNamespaces: append([]string{}, resp.UncheckedNamespaces...), // [] in JSON, not null
		NamespacesLimited:   resp.NamespacesLimited,
		NamespacesTruncated: resp.NamespacesTruncated,
		NamespacesProblem:   resp.NamespacesProblem,
	}

	for ns, ps := range resp.Namespaces {
		result.Namespaces[ns] = convertPermissionSet(ps)
	}

	return result
}

func convertPermissionSet(ps *scoutv1.PermissionSet) PermissionSet {
	if ps == nil {
		return PermissionSet{ResourceRules: []ResourceRule{}}
	}

	result := PermissionSet{
		Incomplete:    ps.Incomplete,
		ResourceRules: make([]ResourceRule, 0, len(ps.ResourceRules)),
	}

	for _, rule := range ps.ResourceRules {
		result.ResourceRules = append(result.ResourceRules, ResourceRule{
			Verbs:         rule.Verbs,
			ApiGroups:     rule.ApiGroups,
			Resources:     rule.Resources,
			ResourceNames: rule.ResourceNames,
		})
	}

	return result
}
