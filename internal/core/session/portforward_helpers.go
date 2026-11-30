// Package session - PortForward helper functions
//
// Utilities for PortForwardSession:
// - Session ID generation
// - Config validation
// - Service to Pod resolution
package session

import (
	"context"
	"fmt"
	"math/rand"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// generateSessionID generates a unique ID for a port-forward session.
//
// Format: pf-<timestamp>-<random>
// Example: pf-1697123456789-a3f2
func generateSessionID() string {
	timestamp := time.Now().UnixNano()
	random := rand.Intn(0xFFFF)
	return fmt.Sprintf("pf-%d-%04x", timestamp, random)
}

// validateConfig checks that the config is valid.
func validateConfig(cfg *PortForwardConfig) error {
	if cfg == nil {
		return fmt.Errorf("config cannot be nil")
	}
	if cfg.ClusterName == "" {
		return fmt.Errorf("cluster_name is required")
	}
	if cfg.Namespace == "" {
		return fmt.Errorf("namespace is required")
	}
	if err := validatePortForwardTarget(cfg); err != nil {
		return err
	}
	if cfg.LocalPort < 0 {
		return fmt.Errorf("local_port cannot be negative")
	}
	return validatePortForwardRuntime(cfg)
}

func validatePortForwardTarget(cfg *PortForwardConfig) error {
	if cfg.PodName == "" && cfg.ServiceName == "" {
		return fmt.Errorf("either pod_name or service_name must be specified")
	}
	if cfg.PodName != "" && cfg.ServiceName != "" {
		return fmt.Errorf("cannot specify both pod_name and service_name")
	}
	if cfg.PodName != "" && cfg.PodPort <= 0 {
		return fmt.Errorf("pod_port must be positive")
	}
	if cfg.ServiceName != "" && cfg.ServicePort <= 0 {
		return fmt.Errorf("service_port must be positive")
	}
	return nil
}

func validatePortForwardRuntime(cfg *PortForwardConfig) error {
	if cfg.Mode != ModeEmbedded && cfg.Mode != ModeRemote {
		return fmt.Errorf("invalid mode: %s (must be 'embedded' or 'remote')", cfg.Mode)
	}
	if cfg.Clientset == nil {
		return fmt.Errorf("clientset is required")
	}
	if cfg.RestConfig == nil {
		return fmt.Errorf("rest_config is required")
	}

	return nil
}

// resolveServiceToPod turns a service name into a pod name and resolves targetPort.
//
// Strategies:
// - first_available: picks the first ready pod
// - round_robin: round-robin between ready pods (TODO)
//
// Returns:
// - the pod name if a ready pod is found
// - targetPort (the container port) to connect to
// - an error if the service is not found or has no ready pods
func (pfs *PortForwardSession) resolveServiceToPod() (podName string, targetPort int32, err error) {
	ctx, cancel := context.WithTimeout(pfs.ctx, 10*time.Second)
	defer cancel()

	// 1. Get the Service object
	service, err := pfs.clientset.CoreV1().Services(pfs.namespace).Get(ctx, pfs.targetName, metav1.GetOptions{})
	if err != nil {
		return "", 0, fmt.Errorf("failed to get service: %w", err)
	}

	// 2. Check the service type
	// ExternalName is not supported
	if service.Spec.Type == "ExternalName" {
		return "", 0, fmt.Errorf("ExternalName services are not supported for port-forward")
	}

	// 3. Resolve targetPort from service ports
	targetPort, err = pfs.resolveTargetPort(service)
	if err != nil {
		return "", 0, fmt.Errorf("failed to resolve targetPort: %w", err)
	}

	// 4. Get the service selector
	if len(service.Spec.Selector) == 0 {
		return "", 0, fmt.Errorf("service %s has no selector (cannot resolve pods)", pfs.targetName)
	}

	// 5. Convert the selector to a label selector string
	labelSelector := metav1.FormatLabelSelector(&metav1.LabelSelector{
		MatchLabels: service.Spec.Selector,
	})

	// 6. List the pods by selector
	pods, err := pfs.clientset.CoreV1().Pods(pfs.namespace).List(ctx, metav1.ListOptions{
		LabelSelector: labelSelector,
	})
	if err != nil {
		return "", 0, fmt.Errorf("failed to list pods for service: %w", err)
	}

	if len(pods.Items) == 0 {
		return "", 0, fmt.Errorf("service %s has no pods", pfs.targetName)
	}

	// 7. Keep only ready pods
	var readyPods []string
	for _, pod := range pods.Items {
		if isPodReady(&pod) {
			readyPods = append(readyPods, pod.Name)
		}
	}

	if len(readyPods) == 0 {
		return "", 0, fmt.Errorf("service %s has no ready pods", pfs.targetName)
	}

	// 8. Pick a pod by strategy
	switch pfs.serviceStrategy {
	case ServiceStrategyFirstAvailable:
		// Take the first ready pod
		return readyPods[0], targetPort, nil

	case ServiceStrategyRoundRobin:
		// TODO: Implement round-robin
		// For now use first_available
		return readyPods[0], targetPort, nil

	default:
		return "", 0, fmt.Errorf("unknown service strategy: %s", pfs.serviceStrategy)
	}
}

// resolveTargetPort resolves targetPort from Service.Spec.Ports.
//
// Logic:
//  1. Find the ServicePort by pfs.servicePort
//  2. If TargetPort is a number (IntVal), use it
//  3. If TargetPort is a name (StrVal), fall back to the ServicePort
//     (full resolution through the Pod spec is not implemented, to keep it simple)
//
// Returns:
// - targetPort (int32) to connect to the container
// - an error if servicePort is not found in Service.Spec.Ports
func (pfs *PortForwardSession) resolveTargetPort(service *corev1.Service) (int32, error) {
	for _, sp := range service.Spec.Ports {
		if sp.Port == pfs.servicePort {
			// Parse targetPort (can be int or string)
			if sp.TargetPort.Type == intstr.Int {
				if sp.TargetPort.IntVal > 0 {
					return sp.TargetPort.IntVal, nil
				}
				// TargetPort not specified - defaults to Port
				return sp.Port, nil
			}
			// Named port - fallback to service port
			// Full resolution would require pod spec lookup
			return sp.Port, nil
		}
	}

	return 0, fmt.Errorf("service port %d not found in service %s",
		pfs.servicePort, pfs.targetName)
}

// isPodReady checks whether a pod is ready for port-forward.
//
// A pod is ready if:
// - Phase = Running
// - Condition Ready = True
//
// Returns true if the pod is ready to accept connections.
func isPodReady(pod *corev1.Pod) bool {
	// Check the Phase
	if pod.Status.Phase != corev1.PodRunning {
		return false
	}

	// Check the Ready condition
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}

	return false
}
