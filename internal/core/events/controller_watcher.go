package events

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
)

// ControllerWatcher manages the watch of controller events with pod aggregation.
type ControllerWatcher struct {
	clientset           *kubernetes.Clientset
	clientForAttempt    func(context.Context) (*kubernetes.Clientset, error)
	maxAttempts         int
	retryTimeout        time.Duration
	credentialMayRotate bool
}

// NewControllerWatcher creates a new ControllerWatcher.
func NewControllerWatcher(clientset *kubernetes.Clientset) *ControllerWatcher {
	return &ControllerWatcher{
		clientset:    clientset,
		maxAttempts:  5,
		retryTimeout: 30 * time.Second,
	}
}

// SetRetryPolicy distinguishes a rotated credential (a cluster whose credential
// may rotate) from a terminal auth failure and bounds one uninterrupted
// reconnect episode.
func (w *ControllerWatcher) SetRetryPolicy(credentialMayRotate bool, timeout time.Duration) {
	w.credentialMayRotate = credentialMayRotate
	if timeout > 0 {
		w.retryTimeout = timeout
	}
}

func (w *ControllerWatcher) terminalError(err error) bool {
	return errors.Is(err, clusteraccess.ErrRevoked) ||
		apierrors.IsForbidden(err) || apierrors.IsNotFound(err) ||
		(!w.credentialMayRotate && apierrors.IsUnauthorized(err))
}

// SetClientForAttempt reacquires the current client on each bounded watch
// retry. It must be set before WatchControllerEvents starts.
func (w *ControllerWatcher) SetClientForAttempt(provider func(context.Context) (*kubernetes.Clientset, error), maxAttempts int) {
	w.clientForAttempt = provider
	if maxAttempts > 0 {
		w.maxAttempts = maxAttempts
	}
}

func (w *ControllerWatcher) currentClient(ctx context.Context) (*kubernetes.Clientset, error) {
	if w.clientForAttempt != nil {
		return w.clientForAttempt(ctx)
	}
	return w.clientset, nil
}

// WatchControllerEvents watches controller events with optional pod aggregation.
// It creates multiple watchers (controller + pods) and multiplexes them into one stream.
func (w *ControllerWatcher) WatchControllerEvents(
	ctx context.Context,
	req *scoutv1.ControllerEventsRequest,
	stream func(*scoutv1.EventEntry) error,
) error {
	// Validation
	if err := ValidateControllerEventsRequest(req); err != nil {
		return fmt.Errorf("validation failed: %w", err)
	}

	clientFilter := controllerEventFilter(req)

	// Channel that merges events from all watchers
	eventChan := make(chan *corev1.Event, 100)
	errChan := make(chan error, 1)

	var wg sync.WaitGroup
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// 1. Watch the controller's own events (if include_controller=true)
	if req.IncludeController {
		w.startControllerResourceWatch(watchCtx, req, eventChan, errChan, &wg, cancel)
	}

	if req.IncludePods {
		if err := w.startControllerPodWatches(watchCtx, req, eventChan, errChan, &wg, cancel); err != nil {
			cancel()
			return fmt.Errorf("failed to find controller pods: %w", err)
		}
	}

	// Goroutine that closes eventChan once all watchers finish
	go func() {
		wg.Wait()
		close(eventChan)
	}()

	// Process events from the merged channel
	return w.processEventStream(ctx, eventChan, errChan, clientFilter, stream)
}

func controllerEventFilter(req *scoutv1.ControllerEventsRequest) *ClientSideEventFilter {
	var sinceTime, untilTime *time.Time
	if req.Since != nil {
		value := req.Since.AsTime()
		sinceTime = &value
	}
	if req.Until != nil {
		value := req.Until.AsTime()
		untilTime = &value
	}
	return NewClientSideFilterForReasons(req.Reasons, sinceTime, untilTime)
}

func (w *ControllerWatcher) startControllerResourceWatch(
	ctx context.Context,
	req *scoutv1.ControllerEventsRequest,
	events chan<- *corev1.Event,
	errors chan<- error,
	group *sync.WaitGroup,
	cancel context.CancelFunc,
) {
	group.Add(1)
	go func() {
		defer group.Done()
		if err := w.watchControllerResource(ctx, req, events); err != nil {
			select {
			case errors <- fmt.Errorf("controller watch error: %w", err):
			default:
			}
			cancel()
		}
	}()
}

func (w *ControllerWatcher) startControllerPodWatches(
	watchCtx context.Context,
	req *scoutv1.ControllerEventsRequest,
	events chan<- *corev1.Event,
	errors chan<- error,
	group *sync.WaitGroup,
	cancel context.CancelFunc,
) error {
	pods, err := w.findControllerPodsWithRetry(watchCtx, req.Namespace, req.ControllerKind, req.ControllerName)
	if err != nil {
		return err
	}
	for _, pod := range pods {
		podName := pod.Name
		group.Add(1)
		go func() {
			defer group.Done()
			if err := w.watchPodEvents(watchCtx, req.Namespace, podName, req.Type, events); err != nil {
				select {
				case errors <- fmt.Errorf("pod event watch error: %w", err):
				default:
				}
				cancel()
			}
		}()
	}
	return nil
}

func (w *ControllerWatcher) findControllerPodsWithRetry(
	ctx context.Context, namespace, kind, name string,
) ([]corev1.Pod, error) {
	start := time.Now()
	backoff := time.Second
	for attempt := 0; ; attempt++ {
		requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		pods, err := w.findControllerPods(requestCtx, namespace, kind, name)
		cancel()
		if err == nil || ctx.Err() != nil || w.terminalError(err) {
			return pods, err
		}
		if attempt >= w.maxAttempts || time.Since(start)+backoff >= w.retryTimeout {
			return nil, fmt.Errorf("controller pod discovery retry budget exhausted: %w", err)
		}
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if backoff < 16*time.Second {
			backoff *= 2
		}
	}
}

// findControllerPods finds all pods owned by the controller.
func (w *ControllerWatcher) findControllerPods(
	ctx context.Context,
	namespace string,
	controllerKind string,
	controllerName string,
) ([]corev1.Pod, error) {
	clientset, err := w.currentClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to acquire controller discovery client: %w", err)
	}
	if controllerKind == ControllerKindCronJob {
		return w.findCronJobPods(ctx, clientset, namespace, controllerName)
	}
	labelSelector, err := w.controllerLabelSelector(ctx, clientset, namespace, controllerKind, controllerName)
	if err != nil {
		return nil, err
	}
	podList, err := clientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: labelSelector.String(),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list pods: %w", err)
	}
	return podList.Items, nil
}

func (w *ControllerWatcher) controllerLabelSelector(
	ctx context.Context,
	clientset *kubernetes.Clientset,
	namespace, controllerKind, controllerName string,
) (labels.Selector, error) {
	switch controllerKind {
	case ControllerKindDeployment:
		deployment, err := clientset.AppsV1().Deployments(namespace).Get(ctx, controllerName, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to get deployment: %w", err)
		}
		return labels.SelectorFromSet(deployment.Spec.Selector.MatchLabels), nil

	case ControllerKindStatefulSet:
		sts, err := clientset.AppsV1().StatefulSets(namespace).Get(ctx, controllerName, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to get statefulset: %w", err)
		}
		return labels.SelectorFromSet(sts.Spec.Selector.MatchLabels), nil

	case ControllerKindDaemonSet:
		ds, err := clientset.AppsV1().DaemonSets(namespace).Get(ctx, controllerName, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to get daemonset: %w", err)
		}
		return labels.SelectorFromSet(ds.Spec.Selector.MatchLabels), nil

	case ControllerKindReplicaSet:
		rs, err := clientset.AppsV1().ReplicaSets(namespace).Get(ctx, controllerName, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to get replicaset: %w", err)
		}
		return labels.SelectorFromSet(rs.Spec.Selector.MatchLabels), nil

	case ControllerKindJob:
		job, err := clientset.BatchV1().Jobs(namespace).Get(ctx, controllerName, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to get job: %w", err)
		}
		return labels.SelectorFromSet(job.Spec.Selector.MatchLabels), nil

	default:
		return nil, fmt.Errorf("unsupported controller kind: %s", controllerKind)
	}
}

func (w *ControllerWatcher) findCronJobPods(
	ctx context.Context,
	clientset *kubernetes.Clientset,
	namespace, controllerName string,
) ([]corev1.Pod, error) {
	jobs, err := clientset.BatchV1().Jobs(namespace).List(ctx, metav1.ListOptions{LabelSelector: "job-name"})
	if err != nil {
		return nil, fmt.Errorf("failed to list jobs for cronjob: %w", err)
	}
	var allPods []corev1.Pod
	for _, job := range jobs.Items {
		if !ownedByController(job.OwnerReferences, "CronJob", controllerName) {
			continue
		}
		selector := labels.SelectorFromSet(job.Spec.Selector.MatchLabels)
		pods, err := clientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
			LabelSelector: selector.String(),
		})
		if err != nil {
			return nil, fmt.Errorf("failed to list pods for cronjob job %s: %w", job.Name, err)
		}
		allPods = append(allPods, pods.Items...)
	}
	return allPods, nil
}

func ownedByController(owners []metav1.OwnerReference, kind, name string) bool {
	for _, owner := range owners {
		if owner.Kind == kind && owner.Name == name {
			return true
		}
	}
	return false
}

// watchControllerResource creates a watcher for the controller's own events.
func (w *ControllerWatcher) watchControllerResource(
	ctx context.Context,
	req *scoutv1.ControllerEventsRequest,
	eventChan chan<- *corev1.Event,
) error {
	fieldSelector, err := BuildControllerFieldSelector(req.ControllerKind, req.ControllerName, req.Type)
	if err != nil {
		return err
	}

	options := metav1.ListOptions{
		FieldSelector: fieldSelector,
		Watch:         req.Follow,
	}

	if !req.Follow {
		return w.listControllerEvents(ctx, req.Namespace, options, eventChan)
	}

	return w.watchEventsWithRetry(ctx, req.Namespace, options, eventChan)
}

func (w *ControllerWatcher) listControllerEvents(
	ctx context.Context,
	namespace string,
	options metav1.ListOptions,
	events chan<- *corev1.Event,
) error {
	clientset, err := w.currentClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to acquire events client: %w", err)
	}
	eventList, err := clientset.CoreV1().Events(namespace).List(ctx, options)
	if err != nil {
		return fmt.Errorf("failed to list events: %w", err)
	}
	for i := range eventList.Items {
		select {
		case events <- &eventList.Items[i]:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func forwardControllerEvents(
	ctx context.Context,
	watcher watch.Interface,
	events chan<- *corev1.Event,
	resourceVersion string,
) (string, bool, error) {
	hadEvent := false
	for {
		select {
		case <-ctx.Done():
			return resourceVersion, hadEvent, ctx.Err()
		case watchEvent, ok := <-watcher.ResultChan():
			if !ok {
				return resourceVersion, hadEvent, nil
			}
			version, event, err := controllerWatchEvent(watchEvent, resourceVersion)
			resourceVersion = version
			if err != nil {
				return resourceVersion, hadEvent, err
			}
			if event == nil {
				continue
			}
			hadEvent = true
			select {
			case events <- event:
			case <-ctx.Done():
				return resourceVersion, hadEvent, ctx.Err()
			}
		}
	}
}

func controllerWatchEvent(watchEvent watch.Event, resourceVersion string) (string, *corev1.Event, error) {
	if watchEvent.Type == watch.Error {
		status, ok := watchEvent.Object.(*metav1.Status)
		if !ok {
			return resourceVersion, nil, fmt.Errorf("watch error: %v", watchEvent.Object)
		}
		if status.Code == 410 {
			resourceVersion = ""
		}
		return resourceVersion, nil, apierrors.FromObject(status)
	}
	event, ok := watchEvent.Object.(*corev1.Event)
	if !ok {
		return resourceVersion, nil, nil
	}
	if version := event.GetResourceVersion(); version != "" {
		resourceVersion = version
	}
	return resourceVersion, event, nil
}

// watchPodEvents creates a watcher for the events of one pod.
func (w *ControllerWatcher) watchPodEvents(
	ctx context.Context,
	namespace string,
	podName string,
	eventType string,
	eventChan chan<- *corev1.Event,
) error {
	fieldSelector, err := BuildPodFieldSelector(podName, eventType)
	if err != nil {
		return err
	}

	options := metav1.ListOptions{
		FieldSelector: fieldSelector,
		Watch:         true, // always watch for pods
	}

	return w.watchEventsWithRetry(ctx, namespace, options, eventChan)
}

func (w *ControllerWatcher) watchEventsWithRetry(
	ctx context.Context,
	namespace string,
	options metav1.ListOptions,
	events chan<- *corev1.Event,
) error {
	attempts := 0
	backoff := time.Second
	retryStart := time.Now()
	for {
		var hadEvent bool
		var err error
		options.ResourceVersion, hadEvent, err = w.watchEventsOnce(ctx, namespace, options, events)
		if hadEvent {
			attempts = 0
			backoff = time.Second
			retryStart = time.Now()
		}
		if ctx.Err() != nil {
			return nil
		}
		if err != nil && w.terminalError(err) {
			return err
		}
		attempts++
		if attempts > w.maxAttempts || time.Since(retryStart)+backoff >= w.retryTimeout {
			if err == nil {
				err = fmt.Errorf("watch closed repeatedly")
			}
			return fmt.Errorf("event watch retry budget exhausted: %w", err)
		}
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return nil
		}
		if backoff < 16*time.Second {
			backoff *= 2
		}
	}
}

func (w *ControllerWatcher) watchEventsOnce(
	ctx context.Context, namespace string, options metav1.ListOptions, events chan<- *corev1.Event,
) (string, bool, error) {
	clientset, err := w.currentClient(ctx)
	if err != nil {
		return options.ResourceVersion, false, err
	}
	watcher, err := clientset.CoreV1().Events(namespace).Watch(ctx, options)
	if err != nil {
		return options.ResourceVersion, false, err
	}
	defer watcher.Stop()
	return forwardControllerEvents(ctx, watcher, events, options.ResourceVersion)
}

// processEventStream processes events from the merged channel.
func (w *ControllerWatcher) processEventStream(
	ctx context.Context,
	eventChan <-chan *corev1.Event,
	errChan <-chan error,
	filter *ClientSideEventFilter,
	stream func(*scoutv1.EventEntry) error,
) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()

		case err := <-errChan:
			if err != nil {
				return err
			}

		case event, ok := <-eventChan:
			if !ok {
				return nil
			}
			done, err := streamControllerEvent(event, filter, stream)
			if done || err != nil {
				return err
			}
		}
	}
}

func streamControllerEvent(
	event *corev1.Event,
	filter *ClientSideEventFilter,
	stream func(*scoutv1.EventEntry) error,
) (bool, error) {
	if filter != nil && !filter.ShouldIncludeEvent(event) {
		return false, nil
	}
	if err := stream(ConvertEventToProto(event)); err != nil {
		if err == io.EOF || err == context.Canceled {
			return true, nil
		}
		return true, fmt.Errorf("failed to send event: %w", err)
	}
	return false, nil
}
