// Package service - session_queries.go
//
// Query handlers for the port-forward helper APIs:
// - CanPortForward: checks whether port-forward to a pod/service is possible
// - ListExposedPorts: lists the exposed ports of a pod/service
// - ResolveServiceEndpoints: lists the pods behind a service with readiness metadata
//
// Plus private k8s query helpers:
// - canPortForwardToPod/Service: per-target readiness checks
// - listPodPorts/ServicePorts: port-list builders
// - getExternalIP: LoadBalancer / ExternalIPs extraction
//
// A cluster visibility policy not loaded yet is Unavailable on every
// handler here (visibilityNotLoadedStatus); a hidden cluster keeps the answer
// of an absent kubeconfig context.
package service

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8s "k8s.io/client-go/kubernetes"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/k8sstatus"
)

// visibilityNotLoadedStatus routes a visibility policy that is not loaded yet
// through k8sstatus — Unavailable, the message unchanged — and
// returns any other error as it is, so the port-forward handlers keep their
// existing mapping for everything else (including the absent-context answer a
// hidden cluster shares).
func visibilityNotLoadedStatus(err error, clusterID string) error {
	if errors.Is(err, clusteraccess.ErrVisibilityNotLoaded) {
		return k8sstatus.Errorf(err, clusterID, "%v", err)
	}
	return err
}

// CanPortForward checks whether port-forward to a pod/service is possible.
//
// For a pod:
// - Checks that the pod exists
// - Checks its status (Running + Ready)
//
// For a service:
// - Checks that the service exists
// - Checks the service type (ExternalName is not supported)
// - Returns the list of available_pods (ready pods)
func (s *SessionService) CanPortForward(ctx context.Context, req *pbv1.CanPortForwardRequest) (*pbv1.CanPortForwardResponse, error) {
	// 1. Get K8s clientset (as the caller)
	clientset, err := s.clusterManager.GetCallerClient(ctx, req.ClusterName)
	if errors.Is(err, clusteraccess.ErrVisibilityNotLoaded) {
		// Transient, not an answer about the target: Unavailable, not CanForward=false.
		return nil, visibilityNotLoadedStatus(portForwardClientError(req.ClusterName, err), req.ClusterName)
	}
	if err != nil {
		return &pbv1.CanPortForwardResponse{
			CanForward: false,
			Reason:     fmt.Sprintf("failed to get k8s client for cluster %s: %v", req.ClusterName, err),
		}, nil
	}

	// 2. Determine target type
	switch target := req.Target.(type) {
	case *pbv1.CanPortForwardRequest_PodName:
		// Check pod
		return s.canPortForwardToPod(ctx, clientset, req.Namespace, target.PodName)

	case *pbv1.CanPortForwardRequest_ServiceName:
		// Check service
		return s.canPortForwardToService(ctx, clientset, req.Namespace, target.ServiceName)

	default:
		return &pbv1.CanPortForwardResponse{
			CanForward: false,
			Reason:     "invalid target: must specify pod_name or service_name",
		}, nil
	}
}

// ListExposedPorts returns the exposed ports of a pod/service.
//
// For a pod:
// - Returns all containerPorts of all containers
//
// For a service:
// - Returns all service ports (with the mapping to targetPort)
func (s *SessionService) ListExposedPorts(ctx context.Context, req *pbv1.ListExposedPortsRequest) (*pbv1.ListExposedPortsResponse, error) {
	// 1. Get K8s clientset (as the caller)
	clientset, err := s.clusterManager.GetCallerClient(ctx, req.ClusterName)
	if err != nil {
		return nil, visibilityNotLoadedStatus(portForwardClientError(req.ClusterName, err), req.ClusterName)
	}

	// 2. Determine target type
	switch target := req.Target.(type) {
	case *pbv1.ListExposedPortsRequest_PodName:
		// List pod ports
		return s.listPodPorts(ctx, clientset, req.Namespace, target.PodName)

	case *pbv1.ListExposedPortsRequest_ServiceName:
		// List service ports
		return s.listServicePorts(ctx, clientset, req.Namespace, target.ServiceName)

	default:
		return nil, fmt.Errorf("invalid target: must specify pod_name or service_name")
	}
}

// ResolveServiceEndpoints returns the pods behind a service.
//
// Returns:
// - The list of endpoints (pods) with their metadata (IP, ready status, node, ports)
// - Service metadata (type, clusterIP, externalIP)
func (s *SessionService) ResolveServiceEndpoints(ctx context.Context, req *pbv1.ResolveServiceEndpointsRequest) (*pbv1.ResolveServiceEndpointsResponse, error) {
	// Get K8s clientset (as the caller)
	clientset, err := s.clusterManager.GetCallerClient(ctx, req.ClusterName)
	if err != nil {
		return nil, visibilityNotLoadedStatus(portForwardClientError(req.ClusterName, err), req.ClusterName)
	}

	// Get service
	service, err := clientset.CoreV1().Services(req.Namespace).Get(ctx, req.ServiceName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to get service: %w", err)
	}

	// Check if service has selector
	if len(service.Spec.Selector) == 0 {
		return &pbv1.ResolveServiceEndpointsResponse{
			Endpoints:   []*pbv1.ServiceEndpoint{},
			ServiceType: string(service.Spec.Type),
			ClusterIp:   service.Spec.ClusterIP,
			ExternalIp:  getExternalIP(service),
		}, nil
	}

	// Get pods for service
	labelSelector := metav1.FormatLabelSelector(&metav1.LabelSelector{
		MatchLabels: service.Spec.Selector,
	})

	pods, err := clientset.CoreV1().Pods(req.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: labelSelector,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list pods for service: %w", err)
	}

	// Collect service ports for the endpoints
	var servicePorts []int32
	for _, port := range service.Spec.Ports {
		servicePorts = append(servicePorts, port.Port)
	}

	// Build endpoints list
	var endpoints []*pbv1.ServiceEndpoint
	for _, pod := range pods.Items {
		// Check if pod is ready
		isReady := false
		if pod.Status.Phase == corev1.PodRunning {
			for _, condition := range pod.Status.Conditions {
				if condition.Type == corev1.PodReady {
					isReady = condition.Status == corev1.ConditionTrue
					break
				}
			}
		}

		endpoints = append(endpoints, &pbv1.ServiceEndpoint{
			PodName:  pod.Name,
			PodIp:    pod.Status.PodIP,
			IsReady:  isReady,
			NodeName: pod.Spec.NodeName,
			Ports:    servicePorts,
		})
	}

	return &pbv1.ResolveServiceEndpointsResponse{
		Endpoints:   endpoints,
		ServiceType: string(service.Spec.Type),
		ClusterIp:   service.Spec.ClusterIP,
		ExternalIp:  getExternalIP(service),
	}, nil
}

// ============= Helper API Implementation =============

// canPortForwardToPod checks whether port-forward to a pod is possible.
func (s *SessionService) canPortForwardToPod(ctx context.Context, clientset k8s.Interface, namespace, podName string) (*pbv1.CanPortForwardResponse, error) {
	// Get pod
	pod, err := clientset.CoreV1().Pods(namespace).Get(ctx, podName, metav1.GetOptions{})
	if err != nil {
		return &pbv1.CanPortForwardResponse{
			CanForward: false,
			Reason:     fmt.Sprintf("pod not found: %v", err),
		}, nil
	}

	// Check pod phase
	if pod.Status.Phase != corev1.PodRunning {
		return &pbv1.CanPortForwardResponse{
			CanForward: false,
			Reason:     fmt.Sprintf("pod is not running (phase: %s)", pod.Status.Phase),
		}, nil
	}

	// Check pod ready condition
	ready := false
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			ready = condition.Status == corev1.ConditionTrue
			break
		}
	}

	if !ready {
		return &pbv1.CanPortForwardResponse{
			CanForward: false,
			Reason:     "pod is not ready",
		}, nil
	}

	return &pbv1.CanPortForwardResponse{
		CanForward: true,
		Reason:     "pod is ready for port-forward",
	}, nil
}

// canPortForwardToService checks whether port-forward to a service is possible.
func (s *SessionService) canPortForwardToService(ctx context.Context, clientset k8s.Interface, namespace, serviceName string) (*pbv1.CanPortForwardResponse, error) {
	// Get service
	service, err := clientset.CoreV1().Services(namespace).Get(ctx, serviceName, metav1.GetOptions{})
	if err != nil {
		return &pbv1.CanPortForwardResponse{
			CanForward: false,
			Reason:     fmt.Sprintf("service not found: %v", err),
		}, nil
	}

	// Check service type
	if service.Spec.Type == corev1.ServiceTypeExternalName {
		return &pbv1.CanPortForwardResponse{
			CanForward: false,
			Reason:     "ExternalName services are not supported for port-forward",
		}, nil
	}

	// Check if service has selector
	if len(service.Spec.Selector) == 0 {
		return &pbv1.CanPortForwardResponse{
			CanForward: false,
			Reason:     "service has no selector (cannot resolve pods)",
		}, nil
	}

	// Get pods for service
	labelSelector := metav1.FormatLabelSelector(&metav1.LabelSelector{
		MatchLabels: service.Spec.Selector,
	})

	pods, err := clientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: labelSelector,
	})
	if err != nil {
		return &pbv1.CanPortForwardResponse{
			CanForward: false,
			Reason:     fmt.Sprintf("failed to list pods for service: %v", err),
		}, nil
	}

	if len(pods.Items) == 0 {
		return &pbv1.CanPortForwardResponse{
			CanForward: false,
			Reason:     "service has no pods",
		}, nil
	}

	availablePods, readyCount := servicePodEndpoints(pods.Items)
	if readyCount == 0 {
		return &pbv1.CanPortForwardResponse{
			CanForward:    false,
			Reason:        "service has no ready pods",
			AvailablePods: availablePods,
		}, nil
	}

	return &pbv1.CanPortForwardResponse{
		CanForward:    true,
		Reason:        fmt.Sprintf("service has %d ready pod(s)", len(availablePods)),
		AvailablePods: availablePods,
	}, nil
}

func servicePodEndpoints(pods []corev1.Pod) ([]*pbv1.PodEndpoint, int) {
	endpoints := make([]*pbv1.PodEndpoint, 0, len(pods))
	readyCount := 0
	for i := range pods {
		ready := podReady(&pods[i])
		if ready {
			readyCount++
		}
		endpoints = append(endpoints, &pbv1.PodEndpoint{
			PodName: pods[i].Name, PodIp: pods[i].Status.PodIP, IsReady: ready,
		})
	}
	return endpoints, readyCount
}

func podReady(pod *corev1.Pod) bool {
	if pod.Status.Phase != corev1.PodRunning {
		return false
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

// listPodPorts returns the exposed ports of a pod.
func (s *SessionService) listPodPorts(ctx context.Context, clientset k8s.Interface, namespace, podName string) (*pbv1.ListExposedPortsResponse, error) {
	// Get pod
	pod, err := clientset.CoreV1().Pods(namespace).Get(ctx, podName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to get pod: %w", err)
	}

	// Collect ports from all containers
	var ports []*pbv1.ExposedPort
	for _, container := range pod.Spec.Containers {
		for _, containerPort := range container.Ports {
			ports = append(ports, &pbv1.ExposedPort{
				Port:          containerPort.ContainerPort,
				Name:          containerPort.Name,
				Protocol:      string(containerPort.Protocol),
				TargetPort:    0, // Not applicable to pods
				ContainerName: container.Name,
			})
		}
	}

	return &pbv1.ListExposedPortsResponse{
		Ports: ports,
	}, nil
}

// listServicePorts returns the ports of a service.
func (s *SessionService) listServicePorts(ctx context.Context, clientset k8s.Interface, namespace, serviceName string) (*pbv1.ListExposedPortsResponse, error) {
	// Get service
	service, err := clientset.CoreV1().Services(namespace).Get(ctx, serviceName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to get service: %w", err)
	}

	// Collect service ports
	var ports []*pbv1.ExposedPort
	for _, servicePort := range service.Spec.Ports {
		// Parse targetPort
		var targetPort int32
		if servicePort.TargetPort.Type == 0 { // IntVal
			targetPort = servicePort.TargetPort.IntVal
		} else {
			// TargetPort is named port - we can't resolve it without pod spec
			// Use service port as fallback
			targetPort = servicePort.Port
		}

		ports = append(ports, &pbv1.ExposedPort{
			Port:          servicePort.Port,
			Name:          servicePort.Name,
			Protocol:      string(servicePort.Protocol),
			TargetPort:    targetPort,
			ContainerName: "", // Not applicable to services
		})
	}

	return &pbv1.ListExposedPortsResponse{
		Ports: ports,
	}, nil
}

// getExternalIP extracts the external IP from a service (for LoadBalancer).
func getExternalIP(service *corev1.Service) string {
	if service.Spec.Type == corev1.ServiceTypeLoadBalancer {
		if externalIP := loadBalancerExternalIP(service); externalIP != "" {
			return externalIP
		}
	}

	// For services with ExternalIPs
	if len(service.Spec.ExternalIPs) > 0 {
		return service.Spec.ExternalIPs[0]
	}

	return ""
}

func loadBalancerExternalIP(service *corev1.Service) string {
	if len(service.Status.LoadBalancer.Ingress) == 0 {
		return ""
	}
	ingress := service.Status.LoadBalancer.Ingress[0]
	if ingress.IP != "" {
		return ingress.IP
	}
	return ingress.Hostname
}
