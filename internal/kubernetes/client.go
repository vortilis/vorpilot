// Package kubernetes provides a client for working with the Kubernetes API.
// It includes methods for fetching single resources and resource lists, converted to protobuf.
package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/structpb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	metricsclientset "k8s.io/metrics/pkg/client/clientset/versioned"
)

// KubernetesClient provides an interface to the Kubernetes API.
//
// It is stateful and knows its clusterID, which it uses with
// ClusterManager.ParseGVR (3-tier architecture).
type KubernetesClient struct {
	clientset      *kubernetes.Clientset
	dynamicClient  dynamic.Interface
	restConfig     *rest.Config
	clusterManager *ClusterManager // for access to the unified ParseGVR
	clusterID      string          // cluster ID for ParseGVR
}

// ResourceRequest is a request for a Kubernetes resource.
type ResourceRequest struct {
	ClusterID     string
	Namespace     string
	ResourceType  string
	Name          string
	LabelSelector string
	FieldSelector string
}

// ListOptions are the options for listing resources.
type ListOptions struct {
	LabelSelector string
	FieldSelector string
	Limit         int64
	Continue      string
}

// NewKubernetesClient creates a new client for the Kubernetes API.
//
// The constructor takes clusterManager and clusterID for the unified ParseGVR.
//
// Parameters:
//   - restConfig: rest.Config used to connect to the Kubernetes API
//   - clusterManager: ClusterManager for access to the unified 3-tier ParseGVR
//   - clusterID: cluster ID (used in ParseGVR)
//
// Returns:
//   - *KubernetesClient: the created client
//   - error: set if the clientset or dynamicClient could not be created
func NewKubernetesClient(
	restConfig *rest.Config,
	clusterManager *ClusterManager,
	clusterID string,
) (*KubernetesClient, error) {
	// Set timeouts for reliability
	restConfig.Timeout = 30 * time.Second

	clientset, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create kubernetes clientset: %w", err)
	}

	dynamicClient, err := dynamic.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create dynamic client: %w", err)
	}

	return &KubernetesClient{
		clientset:      clientset,
		dynamicClient:  dynamicClient,
		restConfig:     restConfig,
		clusterManager: clusterManager,
		clusterID:      clusterID,
	}, nil
}

// GetResource fetches a single Kubernetes resource by name.
func (c *KubernetesClient) GetResource(ctx context.Context, req *ResourceRequest) (*structpb.Struct, error) {
	if req.Name == "" {
		return nil, fmt.Errorf("resource name is required")
	}

	// Use the unified 3-tier ClusterManager.ParseGVR
	gvr, err := c.clusterManager.ParseGVRContext(ctx, c.clusterID, req.ResourceType)
	if err != nil {
		return nil, fmt.Errorf("failed to parse resource type %q: %w", req.ResourceType, err)
	}

	// Create a client for the resource
	var resourceClient dynamic.ResourceInterface
	if req.Namespace != "" {
		resourceClient = c.dynamicClient.Resource(gvr).Namespace(req.Namespace)
	} else {
		resourceClient = c.dynamicClient.Resource(gvr)
	}

	// Get the resource
	obj, err := resourceClient.Get(ctx, req.Name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to get resource %s/%s: %w", req.ResourceType, req.Name, err)
	}

	// Convert to a protobuf struct
	pbStruct, err := convertToProtobufStruct(obj)
	if err != nil {
		return nil, fmt.Errorf("failed to convert resource to protobuf: %w", err)
	}

	return pbStruct, nil
}

// ListResources lists Kubernetes resources with filtering.
func (c *KubernetesClient) ListResources(ctx context.Context, req *ResourceRequest, opts *ListOptions) ([]*structpb.Struct, string, error) {
	// Use the unified 3-tier ClusterManager.ParseGVR
	gvr, err := c.clusterManager.ParseGVRContext(ctx, c.clusterID, req.ResourceType)
	if err != nil {
		return nil, "", fmt.Errorf("failed to parse resource type %q: %w", req.ResourceType, err)
	}

	// Create a client for the resource
	var resourceClient dynamic.ResourceInterface
	if req.Namespace != "" {
		resourceClient = c.dynamicClient.Resource(gvr).Namespace(req.Namespace)
	} else {
		resourceClient = c.dynamicClient.Resource(gvr)
	}

	// Prepare the request options
	listOptions := metav1.ListOptions{}
	if opts != nil {
		if opts.LabelSelector != "" {
			listOptions.LabelSelector = opts.LabelSelector
		}
		if opts.FieldSelector != "" {
			listOptions.FieldSelector = opts.FieldSelector
		}
		if opts.Limit > 0 {
			listOptions.Limit = opts.Limit
		}
		if opts.Continue != "" {
			listOptions.Continue = opts.Continue
		}
	}

	// Apply the selectors from the request when opts does not set them
	if listOptions.LabelSelector == "" && req.LabelSelector != "" {
		listOptions.LabelSelector = req.LabelSelector
	}
	if listOptions.FieldSelector == "" && req.FieldSelector != "" {
		listOptions.FieldSelector = req.FieldSelector
	}

	// Get the resource list
	list, err := resourceClient.List(ctx, listOptions)
	if err != nil {
		return nil, "", fmt.Errorf("failed to list resources %s: %w", req.ResourceType, err)
	}

	// Convert each object to a protobuf struct
	var pbStructs []*structpb.Struct
	for i := range list.Items {
		pbStruct, err := convertToProtobufStruct(&list.Items[i])
		if err != nil {
			return nil, "", fmt.Errorf("failed to convert resource %d to protobuf: %w", i, err)
		}
		pbStructs = append(pbStructs, pbStruct)
	}

	// Return the result with the continue token
	return pbStructs, list.GetContinue(), nil
}

// parseResourceType was removed: the logic is centralized in
// ClusterManager.ParseGVR (3-tier architecture), see cluster.go:ParseGVR.

// convertToProtobufStruct converts a Kubernetes object to a protobuf Struct.
func convertToProtobufStruct(obj *unstructured.Unstructured) (*structpb.Struct, error) {
	// Get the object's raw JSON
	jsonBytes, err := obj.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("failed to marshal object to JSON: %w", err)
	}

	// Parse the JSON into a map to build the protobuf struct
	var objMap map[string]interface{}
	if err := json.Unmarshal(jsonBytes, &objMap); err != nil {
		return nil, fmt.Errorf("failed to unmarshal JSON to map: %w", err)
	}

	// Create the protobuf struct
	pbStruct, err := structpb.NewStruct(objMap)
	if err != nil {
		return nil, fmt.Errorf("failed to create protobuf struct: %w", err)
	}

	return pbStruct, nil
}

// GetClientset returns the standard Kubernetes clientset.
func (c *KubernetesClient) GetClientset() *kubernetes.Clientset {
	return c.clientset
}

// GetDynamicClient returns the dynamic client.
func (c *KubernetesClient) GetDynamicClient() dynamic.Interface {
	return c.dynamicClient
}

// GetRestConfig returns the rest config.
func (c *KubernetesClient) GetRestConfig() *rest.Config {
	return c.restConfig
}

// HealthCheck checks that the Kubernetes API is reachable.
func (c *KubernetesClient) HealthCheck(ctx context.Context) error {
	// A simple check: fetch the server version
	_, err := c.clientset.Discovery().ServerVersion()
	if err != nil {
		return fmt.Errorf("kubernetes API health check failed: %w", err)
	}
	return nil
}

// GetMetricsClient creates a client for the metrics.k8s.io API.
// It returns an error if metrics-server is unavailable.
func (c *KubernetesClient) GetMetricsClient() (metricsclientset.Interface, error) {
	if c.restConfig == nil {
		return nil, fmt.Errorf("rest config is nil")
	}

	metricsClient, err := metricsclientset.NewForConfig(c.restConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create metrics client: %w", err)
	}
	return metricsClient, nil
}

// GetSupportedResourceTypes returns the list of supported resource types.
func (c *KubernetesClient) GetSupportedResourceTypes() []string {
	return []string{
		// Core resources
		"pods", "services", "configmaps", "secrets", "namespaces", "nodes",
		"persistentvolumes", "persistentvolumeclaims", "events",
		// Apps resources
		"deployments", "replicasets", "daemonsets", "statefulsets",
		// Batch resources
		"jobs", "cronjobs",
		// Networking resources
		"ingresses", "networkpolicies", "ingressclasses",
		// RBAC resources
		"roles", "clusterroles", "rolebindings", "clusterrolebindings",
		// Storage resources
		"storageclasses",
		// Autoscaling resources
		"horizontalpodautoscalers",
	}
}
