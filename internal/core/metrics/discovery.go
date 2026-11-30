// Package metrics - discovery.go
//
// Discovery API utilities for checking metrics-server availability.
// Used by both MetricsAggregator and NamespaceMetricsAggregator.
package metrics

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clientgo "k8s.io/client-go/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// checkMetricsServerAPI checks whether the metrics.k8s.io API group
// is available in the cluster via Discovery API.
// Returns (available, error) — error is non-nil only for client access failures,
// missing API is (false, nil).
func checkMetricsServerAPI(
	ctx context.Context,
	clusterManager *kubernetes.ClusterManager,
	clusterName string,
	logger *logpkg.Logger,
) (bool, error) {
	if clusterManager == nil {
		return false, fmt.Errorf("cluster manager not available")
	}

	// Eager Background build: metrics-server discovery is a background
	// check. release frees a remote cluster's per-check private transport.
	restConfig, release, err := clusterManager.BackgroundRestConfig(ctx, clusterName)
	if err != nil {
		return false, fmt.Errorf("failed to get rest config: %w", err)
	}
	defer release()
	clientset, err := clientgo.NewForConfig(restConfig)
	if err != nil {
		return false, fmt.Errorf("failed to get kubernetes clientset: %w", err)
	}

	// Get the Discovery client
	discoveryClient := clientset.Discovery()

	// Get the list of all API resources
	_, apiResourceList, err := discoveryClient.ServerGroupsAndResources()
	if err != nil {
		// Failing to get the resources does not mean metrics.k8s.io is unavailable
		// It may be a partial error from other APIs
		logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": clusterName,
			"error":   err.Error(),
		}).Warn("Failed to get all API resources, checking metrics.k8s.io specifically")
	}

	if metricsAPIResourcesAvailable(apiResourceList) {
		logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster": clusterName,
		}).Info("metrics.k8s.io/v1beta1 API is available")
		return true, nil
	}

	logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster": clusterName,
	}).Info("metrics.k8s.io/v1beta1 API is not available")

	return false, nil
}

func metricsAPIResourcesAvailable(resourceLists []*metav1.APIResourceList) bool {
	for _, apiGroup := range resourceLists {
		if apiGroup.GroupVersion != "metrics.k8s.io/v1beta1" {
			continue
		}
		hasPods := false
		hasNodes := false
		for _, apiResource := range apiGroup.APIResources {
			hasPods = hasPods || apiResource.Name == "pods"
			hasNodes = hasNodes || apiResource.Name == "nodes"
		}
		if hasPods && hasNodes {
			return true
		}
	}
	return false
}
