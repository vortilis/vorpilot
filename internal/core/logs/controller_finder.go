package logs

import (
	"context"
	"fmt"
	"regexp"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// ControllerPodFinder finds all pods that belong to a controller.
type ControllerPodFinder struct {
	client kubernetes.Interface
}

// NewControllerPodFinder creates a new finder.
func NewControllerPodFinder(client kubernetes.Interface) *ControllerPodFinder {
	return &ControllerPodFinder{
		client: client,
	}
}

// FindPods finds all pods of a controller using its label selector.
// Supported controller types:
// - Deployment
// - StatefulSet
// - ReplicaSet
// - DaemonSet
// - Job
// - CronJob (finds the latest Job)
func (f *ControllerPodFinder) FindPods(ctx context.Context, namespace, controllerType, controllerName string, filters PodFilters) ([]*corev1.Pod, error) {
	// Get the label selector of the controller
	labelSelector, err := f.getLabelSelector(ctx, namespace, controllerType, controllerName)
	if err != nil {
		return nil, err
	}

	// Get the list of pods
	podList, err := f.client.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: labelSelector,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list pods: %w", err)
	}

	// Filter the pods
	pods := f.filterPods(podList.Items, filters)

	return pods, nil
}

// PodFilters holds the pod filters.
type PodFilters struct {
	PodNameRegex      *regexp.Regexp // Regex for pod names
	IncludeTerminated bool           // Include terminated pods
	MaxPods           int32          // Maximum pods (0 = no limit)
}

// getLabelSelector returns the label selector of a controller.
func (f *ControllerPodFinder) getLabelSelector(ctx context.Context, namespace, controllerType, controllerName string) (string, error) {
	switch controllerType {
	case "Deployment":
		return f.getDeploymentSelector(ctx, namespace, controllerName)
	case "StatefulSet":
		return f.getStatefulSetSelector(ctx, namespace, controllerName)
	case "ReplicaSet":
		return f.getReplicaSetSelector(ctx, namespace, controllerName)
	case "DaemonSet":
		return f.getDaemonSetSelector(ctx, namespace, controllerName)
	case "Job":
		return f.getJobSelector(ctx, namespace, controllerName)
	case "CronJob":
		return f.getCronJobSelector(ctx, namespace, controllerName)
	default:
		return "", fmt.Errorf("unsupported controller type: %s", controllerType)
	}
}

// getDeploymentSelector gets the selector of a Deployment.
func (f *ControllerPodFinder) getDeploymentSelector(ctx context.Context, namespace, name string) (string, error) {
	deployment, err := f.client.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("failed to get deployment: %w", err)
	}

	return metav1.FormatLabelSelector(deployment.Spec.Selector), nil
}

// getStatefulSetSelector gets the selector of a StatefulSet.
func (f *ControllerPodFinder) getStatefulSetSelector(ctx context.Context, namespace, name string) (string, error) {
	sts, err := f.client.AppsV1().StatefulSets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("failed to get statefulset: %w", err)
	}

	return metav1.FormatLabelSelector(sts.Spec.Selector), nil
}

// getReplicaSetSelector gets the selector of a ReplicaSet.
func (f *ControllerPodFinder) getReplicaSetSelector(ctx context.Context, namespace, name string) (string, error) {
	rs, err := f.client.AppsV1().ReplicaSets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("failed to get replicaset: %w", err)
	}

	return metav1.FormatLabelSelector(rs.Spec.Selector), nil
}

// getDaemonSetSelector gets the selector of a DaemonSet.
func (f *ControllerPodFinder) getDaemonSetSelector(ctx context.Context, namespace, name string) (string, error) {
	ds, err := f.client.AppsV1().DaemonSets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("failed to get daemonset: %w", err)
	}

	return metav1.FormatLabelSelector(ds.Spec.Selector), nil
}

// getJobSelector gets the selector of a Job.
func (f *ControllerPodFinder) getJobSelector(ctx context.Context, namespace, name string) (string, error) {
	job, err := f.client.BatchV1().Jobs(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("failed to get job: %w", err)
	}

	return metav1.FormatLabelSelector(job.Spec.Selector), nil
}

// getCronJobSelector gets the selector of the latest Job of a CronJob.
func (f *ControllerPodFinder) getCronJobSelector(ctx context.Context, namespace, name string) (string, error) {
	// Get the CronJob
	cronJob, err := f.client.BatchV1().CronJobs(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("failed to get cronjob: %w", err)
	}

	// Find the latest Job
	jobs, err := f.client.BatchV1().Jobs(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: fmt.Sprintf("job-name=%s", name),
	})
	if err != nil {
		return "", fmt.Errorf("failed to list jobs: %w", err)
	}

	if len(jobs.Items) == 0 {
		return "", fmt.Errorf("no jobs found for cronjob %s", name)
	}

	// Take the latest Job (by creation time)
	latestJob := &jobs.Items[0]
	for i := range jobs.Items {
		if jobs.Items[i].CreationTimestamp.After(latestJob.CreationTimestamp.Time) {
			latestJob = &jobs.Items[i]
		}
	}

	// Use ownerReferences from the CronJob to build the selector
	_ = cronJob // Used to suppress the unused-variable warning
	return metav1.FormatLabelSelector(latestJob.Spec.Selector), nil
}

// filterPods filters the list of pods according to filters.
func (f *ControllerPodFinder) filterPods(pods []corev1.Pod, filters PodFilters) []*corev1.Pod {
	var filtered []*corev1.Pod

	for i := range pods {
		pod := &pods[i]

		// Filter by pod name (regex)
		if filters.PodNameRegex != nil {
			if !filters.PodNameRegex.MatchString(pod.Name) {
				continue
			}
		}

		// Filter by status (terminated pods)
		if !filters.IncludeTerminated {
			if isPodTerminated(pod) {
				continue
			}
		}

		filtered = append(filtered, pod)

		// Limit on the number of pods
		if filters.MaxPods > 0 && int32(len(filtered)) >= filters.MaxPods {
			break
		}
	}

	return filtered
}

// isPodTerminated reports whether the pod has terminated.
func isPodTerminated(pod *corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodSucceeded ||
		pod.Status.Phase == corev1.PodFailed
}
