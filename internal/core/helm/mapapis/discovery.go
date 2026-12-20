// discovery.go: Served over a cluster's discovery, for one mapping or one
// check. Each group/version is asked once (ServerResourcesForGroupVersion:
// one request to an uncached client, not the whole discovery), the group list
// once, all under the caller's context. A group/version the cluster does not
// serve answers NotFound — or, from a cached client, the cache's own "not
// found" — which is "not served"; any other failure is the group's discovery
// failing, and is returned.
package mapapis

import (
	"context"
	"errors"
	"strings"
	"sync"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
)

// Discovery is Served over a discovery client, its answers kept for its life.
type Discovery struct {
	ctx    context.Context
	client discovery.DiscoveryInterfaceWithContext

	mu        sync.Mutex
	resources map[schema.GroupVersion]resourcesAnswer
	groups    *metav1.APIGroupList
	groupsErr error
}

type resourcesAnswer struct {
	kinds map[string]bool // nil: not served
	err   error
}

// NewDiscovery returns Served over client, asking under ctx.
func NewDiscovery(ctx context.Context, client discovery.DiscoveryInterface) *Discovery {
	return &Discovery{
		ctx: ctx, client: discovery.ToDiscoveryInterfaceWithContext(client),
		resources: map[schema.GroupVersion]resourcesAnswer{},
	}
}

// Serves implements Served.
func (d *Discovery) Serves(gvk schema.GroupVersionKind) (bool, error) {
	answer := d.resourcesOf(gvk.GroupVersion())
	if answer.err != nil {
		return false, answer.err
	}
	return answer.kinds[gvk.Kind], nil
}

// VersionsOf implements Served.
func (d *Discovery) VersionsOf(group, kind string) ([]string, error) {
	groups, err := d.serverGroups()
	if err != nil {
		return nil, err
	}
	var versions []string
	for _, g := range groups.Groups {
		if g.Name != group {
			continue
		}
		ordered := []string{g.PreferredVersion.Version}
		for _, v := range g.Versions {
			if v.Version != g.PreferredVersion.Version {
				ordered = append(ordered, v.Version)
			}
		}
		for _, version := range ordered {
			ok, err := d.Serves(schema.GroupVersionKind{Group: group, Version: version, Kind: kind})
			if err != nil {
				return nil, err
			}
			if ok {
				versions = append(versions, version)
			}
		}
	}
	return versions, nil
}

func (d *Discovery) resourcesOf(gv schema.GroupVersion) resourcesAnswer {
	d.mu.Lock()
	defer d.mu.Unlock()
	if answer, ok := d.resources[gv]; ok {
		return answer
	}
	var answer resourcesAnswer
	list, err := d.client.ServerResourcesForGroupVersionWithContext(d.ctx, gv.String())
	switch {
	case apierrors.IsNotFound(err), errors.Is(err, memory.ErrCacheNotFound):
	case err != nil:
		answer.err = err
	default:
		answer.kinds = map[string]bool{}
		for _, resource := range list.APIResources {
			// A subresource (deployments/scale) names a kind (Scale) the
			// group/version does not serve as an object of its own.
			if !strings.Contains(resource.Name, "/") {
				answer.kinds[resource.Kind] = true
			}
		}
	}
	d.resources[gv] = answer
	return answer
}

func (d *Discovery) serverGroups() (*metav1.APIGroupList, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.groups == nil && d.groupsErr == nil {
		d.groups, d.groupsErr = d.client.ServerGroupsWithContext(d.ctx)
	}
	return d.groups, d.groupsErr
}
