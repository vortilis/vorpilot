// api_groups.go — Wails binding for Scout DiscoveryService.GetApiGroups: a
// cluster's API groups in one answer, for the cluster page (installed add-ons,
// metrics) without the discovery stream.
package backend

import (
	"context"
	"time"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// ApiGroup - one API group the cluster serves (matches types-core.ts ApiGroup)
type ApiGroup struct {
	Name          string `json:"name"` // "" for the core group
	Version       string `json:"version"`
	ResourceCount int    `json:"resourceCount"`
}

// ApiGroupsResponse - a cluster's API groups (matches types-core.ts ApiGroupsResponse)
type ApiGroupsResponse struct {
	Groups []ApiGroup `json:"groups"`
	// UpdatedAt (RFC3339) — when the discovery cache was refreshed; "" if never
	UpdatedAt string `json:"updatedAt"`
}

// GetApiGroups returns the cluster's API groups, sorted by name (core first).
func (b *ScoutBackend) GetApiGroups(clusterId string) (ApiGroupsResponse, error) {
	resp, err := b.discoveryClient.GetApiGroups(context.Background(), &scoutv1.GetApiGroupsRequest{ClusterId: clusterId})
	if err != nil {
		return ApiGroupsResponse{}, err
	}
	return convertApiGroups(resp), nil
}

func convertApiGroups(resp *scoutv1.GetApiGroupsResponse) ApiGroupsResponse {
	result := ApiGroupsResponse{Groups: make([]ApiGroup, 0, len(resp.GetGroups()))}
	for _, group := range resp.GetGroups() {
		result.Groups = append(result.Groups, ApiGroup{
			Name:          group.GetName(),
			Version:       group.GetVersion(),
			ResourceCount: int(group.GetResourceCount()),
		})
	}
	if resp.GetUpdatedAt() != nil {
		result.UpdatedAt = resp.GetUpdatedAt().AsTime().UTC().Format(time.RFC3339)
	}
	return result
}
