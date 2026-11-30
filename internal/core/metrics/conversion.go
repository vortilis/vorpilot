// Package metrics - conversion.go
//
// Targeted extraction of Pod SPEC metrics from unstructured objects
// without expensive reflection-based full conversion.
//
// Performance optimization:
// - Full conversion: ~11ms per pod (500+ fields, deep reflection)
// - Targeted extraction: ~0.5ms per pod (8 fields, direct map access)
// - Speedup: 20x+ faster
//
// IMPORTANT: This module extracts ONLY SPEC metrics (requests/limits/PodCount).
// USAGE metrics (actual CPU/Memory usage) come from PodMetrics API separately.
//
// These are the event path's: the recalculations read a pod's request sums
// from its cached summary (informer.PodSummary), whose rule
// podSpecMetricsFromPod shares (informer.PodRequestSums).

package metrics

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// PodSpecMetrics holds ONLY the SPEC fields of a Pod (NOT usage!)
// Usage metrics come separately from the PodMetrics API (metrics.k8s.io/v1beta1)
type PodSpecMetrics struct {
	Namespace string
	Name      string
	NodeName  string
	Phase     corev1.PodPhase

	// SPEC metrics (aggregated per pod across all regular containers)
	// KEP-753 native sidecars (initContainers with restartPolicy=Always)
	// are classified as regular containers — their resources persist for pod lifetime.
	CPURequests    resource.Quantity
	MemoryRequests resource.Quantity
	CPULimits      resource.Quantity
	MemoryLimits   resource.Quantity

	// Init container requests (classic init containers only, NOT KEP-753 sidecars).
	// Used by NamespaceMetricsAggregator for namespace-level init container aggregation.
	// Node-level aggregation does not read these fields — it sums each pod's summary,
	// computed with component-helpers PodRequests/PodLimits, which fold init natively.
	InitCPURequests    resource.Quantity
	InitMemoryRequests resource.Quantity
}

// extractPodSpecMetrics extracts SPEC metrics from an unstructured Pod
// using direct map access WITHOUT reflection
//
// Performance:
// - Full conversion: ~11ms per pod (runtime.DefaultUnstructuredConverter)
// - Targeted extraction: ~0.5ms per pod (direct map access)
// - Speedup: 20x+ faster
//
// IMPORTANT: This function does NOT extract USAGE metrics!
// Usage comes from the PodMetrics API and is handled in recalculateNodeUsage()
//
// Parameters:
// - obj: Pod object from the informer cache (always *unstructured.Unstructured)
// - logger: Logger for error reporting
//
// Returns:
// - PodSpecMetrics with aggregated requests/limits
// - error if critical fields are missing (namespace, name)
func extractPodSpecMetrics(obj interface{}, logger *logpkg.Logger) (*PodSpecMetrics, error) {
	// Typed pods come from typed delivery.
	if pod, ok := obj.(*corev1.Pod); ok {
		return podSpecMetricsFromPod(pod), nil
	}
	unstructuredObj, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return nil, fmt.Errorf("expected *unstructured.Unstructured or *corev1.Pod, got %T", obj)
	}

	data := unstructuredObj.Object
	metrics := newPodSpecMetrics()
	if err := extractPodMetadata(data, metrics); err != nil {
		return nil, err
	}
	spec, ok := data["spec"].(map[string]interface{})
	if !ok {
		logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"pod": metrics.Namespace + "/" + metrics.Name,
		}).Warn("Pod missing spec field")
		return metrics, nil
	}
	if nodeName, ok := spec["nodeName"].(string); ok {
		metrics.NodeName = nodeName
	}
	containers, ok := spec["containers"].([]interface{})
	if !ok {
		logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"pod": metrics.Namespace + "/" + metrics.Name,
		}).Warn("Pod missing spec.containers")
		return metrics, nil
	}
	extractRegularContainerResources(containers, metrics, logger)
	extractInitContainerResources(spec, metrics)
	extractPodPhase(data, metrics)
	return metrics, nil
}

// podSpecMetricsFromPod is extractPodSpecMetrics for a typed pod,
// on the event path: the request sums the recalculations read from a pod's
// summary (informer.PodRequestSums — one rule) plus the regular
// containers' limits, which only the event path compares.
func podSpecMetricsFromPod(pod *corev1.Pod) *PodSpecMetrics {
	metrics := newPodSpecMetrics()
	metrics.Namespace, metrics.Name = pod.Namespace, pod.Name
	metrics.NodeName, metrics.Phase = pod.Spec.NodeName, pod.Status.Phase
	metrics.CPURequests, metrics.MemoryRequests, metrics.InitCPURequests, metrics.InitMemoryRequests =
		informer.PodRequestSums(pod)
	for i := range pod.Spec.Containers {
		limits := pod.Spec.Containers[i].Resources.Limits
		addQuantity(&metrics.CPULimits, limits, corev1.ResourceCPU)
		addQuantity(&metrics.MemoryLimits, limits, corev1.ResourceMemory)
	}
	return metrics
}

func addQuantity(target *resource.Quantity, list corev1.ResourceList, name corev1.ResourceName) {
	if quantity, ok := list[name]; ok {
		target.Add(quantity)
	}
}

func newPodSpecMetrics() *PodSpecMetrics {
	return &PodSpecMetrics{
		CPURequests:        *resource.NewQuantity(0, resource.DecimalSI),
		MemoryRequests:     *resource.NewQuantity(0, resource.BinarySI),
		CPULimits:          *resource.NewQuantity(0, resource.DecimalSI),
		MemoryLimits:       *resource.NewQuantity(0, resource.BinarySI),
		InitCPURequests:    *resource.NewQuantity(0, resource.DecimalSI),
		InitMemoryRequests: *resource.NewQuantity(0, resource.BinarySI),
	}
}

func extractPodMetadata(data map[string]interface{}, metrics *PodSpecMetrics) error {
	metadata, ok := data["metadata"].(map[string]interface{})
	if !ok {
		return fmt.Errorf("missing metadata field")
	}
	if ns, ok := metadata["namespace"].(string); ok {
		metrics.Namespace = ns
	} else {
		return fmt.Errorf("missing metadata.namespace")
	}
	if name, ok := metadata["name"].(string); ok {
		metrics.Name = name
	} else {
		return fmt.Errorf("missing metadata.name")
	}
	return nil
}

func extractRegularContainerResources(containers []interface{}, metrics *PodSpecMetrics, logger *logpkg.Logger) {
	for idx, rawContainer := range containers {
		container, ok := rawContainer.(map[string]interface{})
		if !ok {
			logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"pod":            metrics.Namespace + "/" + metrics.Name,
				"containerIndex": idx,
			}).Warn("Invalid container object")
			continue
		}

		resources, ok := container["resources"].(map[string]interface{})
		if !ok {
			continue
		}
		addResourceList(resources, "requests", metrics, idx, logger)
		addResourceList(resources, "limits", metrics, idx, logger)
	}
}

func addResourceList(
	resources map[string]interface{},
	listName string,
	metrics *PodSpecMetrics,
	containerIndex int,
	logger *logpkg.Logger,
) {
	values, ok := resources[listName].(map[string]interface{})
	if !ok {
		return
	}
	if listName == "requests" {
		addResourceQuantity(values, "cpu", &metrics.CPURequests, "cpuRequest", "Failed to parse CPU request", metrics, containerIndex, logger)
		addResourceQuantity(values, "memory", &metrics.MemoryRequests, "memoryRequest", "Failed to parse memory request", metrics, containerIndex, logger)
		return
	}
	addResourceQuantity(values, "cpu", &metrics.CPULimits, "cpuLimit", "Failed to parse CPU limit", metrics, containerIndex, logger)
	addResourceQuantity(values, "memory", &metrics.MemoryLimits, "memoryLimit", "Failed to parse memory limit", metrics, containerIndex, logger)
}

func addResourceQuantity(
	values map[string]interface{},
	resourceName string,
	target *resource.Quantity,
	logField string,
	logMessage string,
	metrics *PodSpecMetrics,
	containerIndex int,
	logger *logpkg.Logger,
) {
	raw, ok := values[resourceName].(string)
	if !ok {
		return
	}
	quantity, err := resource.ParseQuantity(raw)
	if err != nil {
		logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"pod":            metrics.Namespace + "/" + metrics.Name,
			"containerIndex": containerIndex,
			logField:         raw,
			"error":          err.Error(),
		}).Error(logMessage)
		return
	}
	target.Add(quantity)
}

func extractInitContainerResources(spec map[string]interface{}, metrics *PodSpecMetrics) {
	initContainers, ok := spec["initContainers"].([]interface{})
	if !ok {
		return
	}
	for _, rawContainer := range initContainers {
		container, ok := rawContainer.(map[string]interface{})
		if !ok {
			continue
		}
		resources, ok := container["resources"].(map[string]interface{})
		if !ok {
			continue
		}
		requests, ok := resources["requests"].(map[string]interface{})
		if !ok {
			continue
		}
		isSidecar := container["restartPolicy"] == "Always"
		addInitResourceQuantity(requests, "cpu", isSidecar, &metrics.CPURequests, &metrics.InitCPURequests)
		addInitResourceQuantity(requests, "memory", isSidecar, &metrics.MemoryRequests, &metrics.InitMemoryRequests)
	}
}

func addInitResourceQuantity(
	requests map[string]interface{},
	resourceName string,
	isSidecar bool,
	regularTarget, initTarget *resource.Quantity,
) {
	raw, ok := requests[resourceName].(string)
	if !ok {
		return
	}
	quantity, err := resource.ParseQuantity(raw)
	if err != nil {
		return
	}
	if isSidecar {
		regularTarget.Add(quantity)
		return
	}
	initTarget.Add(quantity)
}

func extractPodPhase(data map[string]interface{}, metrics *PodSpecMetrics) {
	if status, ok := data["status"].(map[string]interface{}); ok {
		if phase, ok := status["phase"].(string); ok {
			metrics.Phase = corev1.PodPhase(phase)
		}
	}
}

// isPodTerminatedPhase reports whether a pod is terminated, by its Phase
func isPodTerminatedPhase(phase corev1.PodPhase) bool {
	return phase == corev1.PodSucceeded || phase == corev1.PodFailed
}
