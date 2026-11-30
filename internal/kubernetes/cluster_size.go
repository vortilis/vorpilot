// cluster_size.go counts a cluster's objects of one resource for the size
// metric (ops.ClusterSizeSampler): a metadata-only LIST with limit=1 under
// Scout's own background credential, total = the objects returned plus the
// server's remainingItemCount. A consistent read (no resourceVersion) so the
// server pages and reports the count; the watch cache would ignore the limit.
package kubernetes

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/metadata"
)

// CountResource returns how many objects of resource (a core v1 resource:
// nodes, pods, namespaces) clusterID holds. ctx must carry no caller identity.
func (cm *ClusterManager) CountResource(ctx context.Context, clusterID, resource string) (int64, error) {
	config, release, err := cm.BackgroundRestConfig(ctx, clusterID)
	if err != nil {
		return 0, err
	}
	defer release()
	client, err := metadata.NewForConfig(config)
	if err != nil {
		return 0, fmt.Errorf("metadata client for %s: %w", clusterID, err)
	}
	list, err := client.Resource(schema.GroupVersionResource{Version: "v1", Resource: resource}).
		List(ctx, metav1.ListOptions{Limit: 1})
	if err != nil {
		return 0, err
	}
	n := int64(len(list.Items))
	if remaining := list.GetRemainingItemCount(); remaining != nil {
		n += *remaining
	} else if list.GetContinue() != "" {
		return 0, fmt.Errorf("%s of %s: more pages and no remaining count", resource, clusterID)
	}
	return n, nil
}
