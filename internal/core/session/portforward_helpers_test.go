package session

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"
)

// TestResolveTargetPort_IntegerTargetPort checks resolving an integer targetPort
func TestResolveTargetPort_IntegerTargetPort(t *testing.T) {
	// Setup: Service with port=80, targetPort=8080
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-service",
			Namespace: "default",
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": "test"},
			Ports: []corev1.ServicePort{
				{
					Port:       80,
					TargetPort: intstr.FromInt(8080),
				},
			},
		},
	}

	pfs := &PortForwardSession{
		servicePort: 80,
		targetName:  "test-service",
	}

	targetPort, err := pfs.resolveTargetPort(service)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	if targetPort != 8080 {
		t.Errorf("Expected targetPort 8080, got %d", targetPort)
	}
}

// TestResolveTargetPort_NamedTargetPort checks the fallback for a named port
func TestResolveTargetPort_NamedTargetPort(t *testing.T) {
	// Setup: Service with port=80, targetPort="http" (named)
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-service",
			Namespace: "default",
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": "test"},
			Ports: []corev1.ServicePort{
				{
					Port:       80,
					TargetPort: intstr.FromString("http"),
				},
			},
		},
	}

	pfs := &PortForwardSession{
		servicePort: 80,
		targetName:  "test-service",
	}

	// Named port should fallback to service port
	targetPort, err := pfs.resolveTargetPort(service)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	if targetPort != 80 {
		t.Errorf("Expected targetPort 80 (fallback), got %d", targetPort)
	}
}

// TestResolveTargetPort_NoTargetPortSpecified checks the default behavior
func TestResolveTargetPort_NoTargetPortSpecified(t *testing.T) {
	// Setup: Service with port=80, no targetPort (defaults to Port)
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-service",
			Namespace: "default",
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": "test"},
			Ports: []corev1.ServicePort{
				{
					Port: 80,
					// TargetPort not specified - IntVal will be 0
				},
			},
		},
	}

	pfs := &PortForwardSession{
		servicePort: 80,
		targetName:  "test-service",
	}

	targetPort, err := pfs.resolveTargetPort(service)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	// When targetPort not specified, should default to Port
	if targetPort != 80 {
		t.Errorf("Expected targetPort 80 (same as port), got %d", targetPort)
	}
}

// TestResolveTargetPort_ServicePortNotFound checks the error case
func TestResolveTargetPort_ServicePortNotFound(t *testing.T) {
	// Setup: Service with port=80, but request port=443
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-service",
			Namespace: "default",
		},
		Spec: corev1.ServiceSpec{
			Ports: []corev1.ServicePort{
				{
					Port:       80,
					TargetPort: intstr.FromInt(8080),
				},
			},
		},
	}

	pfs := &PortForwardSession{
		servicePort: 443, // Requesting non-existent port
		targetName:  "test-service",
	}

	_, err := pfs.resolveTargetPort(service)
	if err == nil {
		t.Error("Expected error for non-existent service port")
	}
}

// TestResolveTargetPort_MultipleServicePorts checks that the right port is chosen
func TestResolveTargetPort_MultipleServicePorts(t *testing.T) {
	// Setup: Service with multiple ports
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-service",
			Namespace: "default",
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": "test"},
			Ports: []corev1.ServicePort{
				{
					Name:       "http",
					Port:       80,
					TargetPort: intstr.FromInt(8080),
				},
				{
					Name:       "https",
					Port:       443,
					TargetPort: intstr.FromInt(8443),
				},
			},
		},
	}

	// Test selecting first port
	pfs := &PortForwardSession{
		servicePort: 80,
		targetName:  "test-service",
	}

	targetPort, err := pfs.resolveTargetPort(service)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}
	if targetPort != 8080 {
		t.Errorf("Expected targetPort 8080, got %d", targetPort)
	}

	// Test selecting second port
	pfs.servicePort = 443
	targetPort, err = pfs.resolveTargetPort(service)
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}
	if targetPort != 8443 {
		t.Errorf("Expected targetPort 8443, got %d", targetPort)
	}
}

// TestResolveServiceToPod_WithTargetPort checks the full flow
func TestResolveServiceToPod_WithTargetPort(t *testing.T) {
	// Setup: Service + Ready Pod
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-service",
			Namespace: "default",
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": "test"},
			Ports: []corev1.ServicePort{
				{
					Port:       80,
					TargetPort: intstr.FromInt(8080),
				},
			},
		},
	}

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "default",
			Labels:    map[string]string{"app": "test"},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			Conditions: []corev1.PodCondition{
				{
					Type:   corev1.PodReady,
					Status: corev1.ConditionTrue,
				},
			},
		},
	}

	fakeClient := fake.NewSimpleClientset(service, pod)
	ctx := context.Background()

	pfs := &PortForwardSession{
		ctx:             ctx,
		namespace:       "default",
		targetName:      "test-service",
		servicePort:     80,
		serviceStrategy: ServiceStrategyFirstAvailable,
		clientset:       fakeClient,
	}

	podName, targetPort, err := pfs.resolveServiceToPod()
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	if podName != "test-pod" {
		t.Errorf("Expected pod name 'test-pod', got %s", podName)
	}

	if targetPort != 8080 {
		t.Errorf("Expected targetPort 8080, got %d", targetPort)
	}
}

// TestResolveServiceToPod_DifferentLocalAndTargetPort checks the main bug scenario
func TestResolveServiceToPod_DifferentLocalAndTargetPort(t *testing.T) {
	// Setup: the scenario from the bug report
	// Service: port=80, targetPort=8080
	// User request: localPort=9000
	// Expected podPort: 8080 (NOT 9000!)
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "my-service",
			Namespace: "default",
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": "my-app"},
			Ports: []corev1.ServicePort{
				{
					Port:       80,                   // Service port
					TargetPort: intstr.FromInt(8080), // Container port
				},
			},
		},
	}

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "my-app-pod-abc123",
			Namespace: "default",
			Labels:    map[string]string{"app": "my-app"},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			Conditions: []corev1.PodCondition{
				{
					Type:   corev1.PodReady,
					Status: corev1.ConditionTrue,
				},
			},
		},
	}

	fakeClient := fake.NewSimpleClientset(service, pod)
	ctx := context.Background()

	pfs := &PortForwardSession{
		ctx:             ctx,
		namespace:       "default",
		targetName:      "my-service",
		servicePort:     80,   // User requests service port 80
		localPort:       9000, // User's local port (SHOULD NOT affect podPort)
		serviceStrategy: ServiceStrategyFirstAvailable,
		clientset:       fakeClient,
	}

	_, targetPort, err := pfs.resolveServiceToPod()
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	// CRITICAL: targetPort must be 8080, NOT 9000 (localPort)
	if targetPort != 8080 {
		t.Errorf("BUG REPRODUCED: Expected targetPort 8080 (container port), got %d (this was the bug - using localPort instead)", targetPort)
	}

	if targetPort == pfs.localPort {
		t.Error("BUG: targetPort equals localPort, should equal service targetPort instead")
	}
}
