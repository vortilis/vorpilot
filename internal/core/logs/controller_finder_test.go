package logs

import (
	"context"
	"regexp"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// TestControllerPodFinder_FindPods_Deployment tests finding the pods of a Deployment.
func TestControllerPodFinder_FindPods_Deployment(t *testing.T) {
	client := fake.NewSimpleClientset()
	finder := NewControllerPodFinder(client)

	// Create the Deployment
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "nginx-deployment",
			Namespace: "default",
		},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"app": "nginx",
				},
			},
		},
	}
	_, err := client.AppsV1().Deployments("default").Create(context.Background(), deployment, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create deployment: %v", err)
	}

	// Create pods with the matching labels
	for i := 0; i < 3; i++ {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "nginx-pod-" + string(rune('a'+i)),
				Namespace: "default",
				Labels: map[string]string{
					"app": "nginx",
				},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		}
		_, err := client.CoreV1().Pods("default").Create(context.Background(), pod, metav1.CreateOptions{})
		if err != nil {
			t.Fatalf("Failed to create pod: %v", err)
		}
	}

	// Act
	pods, err := finder.FindPods(context.Background(), "default", "Deployment", "nginx-deployment", PodFilters{})

	// Assert
	if err != nil {
		t.Fatalf("FindPods failed: %v", err)
	}

	if len(pods) != 3 {
		t.Errorf("Expected 3 pods, got %d", len(pods))
	}
}

// TestControllerPodFinder_FindPods_StatefulSet tests finding the pods of a StatefulSet.
func TestControllerPodFinder_FindPods_StatefulSet(t *testing.T) {
	client := fake.NewSimpleClientset()
	finder := NewControllerPodFinder(client)

	// Create the StatefulSet
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "redis-sts",
			Namespace: "default",
		},
		Spec: appsv1.StatefulSetSpec{
			Selector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"app": "redis",
				},
			},
		},
	}
	_, err := client.AppsV1().StatefulSets("default").Create(context.Background(), sts, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create statefulset: %v", err)
	}

	// Create the pods
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "redis-0",
			Namespace: "default",
			Labels: map[string]string{
				"app": "redis",
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
		},
	}
	_, err = client.CoreV1().Pods("default").Create(context.Background(), pod, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create pod: %v", err)
	}

	// Act
	pods, err := finder.FindPods(context.Background(), "default", "StatefulSet", "redis-sts", PodFilters{})

	// Assert
	if err != nil {
		t.Fatalf("FindPods failed: %v", err)
	}

	if len(pods) != 1 {
		t.Errorf("Expected 1 pod, got %d", len(pods))
	}
}

// TestControllerPodFinder_FindPods_DaemonSet tests finding the pods of a DaemonSet.
func TestControllerPodFinder_FindPods_DaemonSet(t *testing.T) {
	client := fake.NewSimpleClientset()
	finder := NewControllerPodFinder(client)

	// Create the DaemonSet
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fluentd-ds",
			Namespace: "kube-system",
		},
		Spec: appsv1.DaemonSetSpec{
			Selector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"app": "fluentd",
				},
			},
		},
	}
	_, err := client.AppsV1().DaemonSets("kube-system").Create(context.Background(), ds, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create daemonset: %v", err)
	}

	// Create pods on different nodes
	nodes := []string{"node-1", "node-2"}
	for _, node := range nodes {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "fluentd-" + node,
				Namespace: "kube-system",
				Labels: map[string]string{
					"app": "fluentd",
				},
			},
			Spec: corev1.PodSpec{
				NodeName: node,
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		}
		_, err := client.CoreV1().Pods("kube-system").Create(context.Background(), pod, metav1.CreateOptions{})
		if err != nil {
			t.Fatalf("Failed to create pod: %v", err)
		}
	}

	// Act
	pods, err := finder.FindPods(context.Background(), "kube-system", "DaemonSet", "fluentd-ds", PodFilters{})

	// Assert
	if err != nil {
		t.Fatalf("FindPods failed: %v", err)
	}

	if len(pods) != 2 {
		t.Errorf("Expected 2 pods, got %d", len(pods))
	}
}

// TestControllerPodFinder_FindPods_Job tests finding the pods of a Job.
func TestControllerPodFinder_FindPods_Job(t *testing.T) {
	client := fake.NewSimpleClientset()
	finder := NewControllerPodFinder(client)

	// Create the Job
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "backup-job",
			Namespace: "default",
		},
		Spec: batchv1.JobSpec{
			Selector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"job-name": "backup-job",
				},
			},
		},
	}
	_, err := client.BatchV1().Jobs("default").Create(context.Background(), job, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create job: %v", err)
	}

	// Create the pod
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "backup-job-abc123",
			Namespace: "default",
			Labels: map[string]string{
				"job-name": "backup-job",
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodSucceeded,
		},
	}
	_, err = client.CoreV1().Pods("default").Create(context.Background(), pod, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create pod: %v", err)
	}

	// Act - without including terminated pods
	pods, err := finder.FindPods(context.Background(), "default", "Job", "backup-job", PodFilters{
		IncludeTerminated: false,
	})

	// Assert - a pod in Succeeded status must not be included
	if err != nil {
		t.Fatalf("FindPods failed: %v", err)
	}

	if len(pods) != 0 {
		t.Errorf("Expected 0 pods (terminated excluded), got %d", len(pods))
	}

	// Act - including terminated pods
	pods, err = finder.FindPods(context.Background(), "default", "Job", "backup-job", PodFilters{
		IncludeTerminated: true,
	})

	// Assert
	if err != nil {
		t.Fatalf("FindPods failed: %v", err)
	}

	if len(pods) != 1 {
		t.Errorf("Expected 1 pod (terminated included), got %d", len(pods))
	}
}

// TestControllerPodFinder_FindPods_WithFilters tests filtering of pods.
func TestControllerPodFinder_FindPods_WithFilters(t *testing.T) {
	client := fake.NewSimpleClientset()
	finder := NewControllerPodFinder(client)

	// Create the Deployment
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "app-deployment",
			Namespace: "default",
		},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"app": "myapp",
				},
			},
		},
	}
	_, err := client.AppsV1().Deployments("default").Create(context.Background(), deployment, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create deployment: %v", err)
	}

	// Create pods with different names
	podNames := []string{"myapp-web-abc123", "myapp-worker-def456", "myapp-web-ghi789"}
	for _, name := range podNames {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: "default",
				Labels: map[string]string{
					"app": "myapp",
				},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		}
		_, err := client.CoreV1().Pods("default").Create(context.Background(), pod, metav1.CreateOptions{})
		if err != nil {
			t.Fatalf("Failed to create pod: %v", err)
		}
	}

	// Test 1: Regex filter by name (web pods only)
	podNameRegex := regexp.MustCompile(".*-web-.*")
	pods, err := finder.FindPods(context.Background(), "default", "Deployment", "app-deployment", PodFilters{
		PodNameRegex: podNameRegex,
	})

	if err != nil {
		t.Fatalf("FindPods failed: %v", err)
	}

	if len(pods) != 2 {
		t.Errorf("Expected 2 web pods, got %d", len(pods))
	}

	// Test 2: MaxPods limit
	pods, err = finder.FindPods(context.Background(), "default", "Deployment", "app-deployment", PodFilters{
		MaxPods: 2,
	})

	if err != nil {
		t.Fatalf("FindPods failed: %v", err)
	}

	if len(pods) != 2 {
		t.Errorf("Expected 2 pods (limited), got %d", len(pods))
	}
}

// TestControllerPodFinder_UnsupportedControllerType tests handling of unsupported types.
func TestControllerPodFinder_UnsupportedControllerType(t *testing.T) {
	client := fake.NewSimpleClientset()
	finder := NewControllerPodFinder(client)

	// Act
	_, err := finder.FindPods(context.Background(), "default", "UnsupportedType", "test", PodFilters{})

	// Assert
	if err == nil {
		t.Error("Expected error for unsupported controller type")
	}
}

// TestIsPodTerminated tests detection of terminated pods.
func TestIsPodTerminated(t *testing.T) {
	tests := []struct {
		name       string
		phase      corev1.PodPhase
		terminated bool
	}{
		{
			name:       "Running pod",
			phase:      corev1.PodRunning,
			terminated: false,
		},
		{
			name:       "Pending pod",
			phase:      corev1.PodPending,
			terminated: false,
		},
		{
			name:       "Succeeded pod",
			phase:      corev1.PodSucceeded,
			terminated: true,
		},
		{
			name:       "Failed pod",
			phase:      corev1.PodFailed,
			terminated: true,
		},
		{
			name:       "Unknown pod",
			phase:      corev1.PodUnknown,
			terminated: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: tt.phase,
				},
			}

			result := isPodTerminated(pod)
			if result != tt.terminated {
				t.Errorf("Expected %v for phase %v, got %v", tt.terminated, tt.phase, result)
			}
		})
	}
}

// TestControllerPodFinder_ReplicaSet tests finding the pods of a ReplicaSet.
func TestControllerPodFinder_ReplicaSet(t *testing.T) {
	client := fake.NewSimpleClientset()
	finder := NewControllerPodFinder(client)

	// Create the ReplicaSet
	rs := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "nginx-rs",
			Namespace: "default",
		},
		Spec: appsv1.ReplicaSetSpec{
			Selector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"app":     "nginx",
					"version": "v1",
				},
			},
		},
	}
	_, err := client.AppsV1().ReplicaSets("default").Create(context.Background(), rs, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create replicaset: %v", err)
	}

	// Create the pod
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "nginx-rs-abc123",
			Namespace: "default",
			Labels: map[string]string{
				"app":     "nginx",
				"version": "v1",
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
		},
	}
	_, err = client.CoreV1().Pods("default").Create(context.Background(), pod, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("Failed to create pod: %v", err)
	}

	// Act
	pods, err := finder.FindPods(context.Background(), "default", "ReplicaSet", "nginx-rs", PodFilters{})

	// Assert
	if err != nil {
		t.Fatalf("FindPods failed: %v", err)
	}

	if len(pods) != 1 {
		t.Errorf("Expected 1 pod, got %d", len(pods))
	}
}
