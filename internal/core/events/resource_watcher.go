package events

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ResourceWatcher manages the watch of events for one resource.
type ResourceWatcher struct {
	clientset           *kubernetes.Clientset
	clientForAttempt    func(context.Context) (*kubernetes.Clientset, error)
	credentialMayRotate bool
	namespace           string
	filter              *ClientSideEventFilter
	logger              *logpkg.Logger
	config              *config.EventsConfig
	recorder            Recorder // optional — nil disables dropped-events metric
}

// SetCredentialMayRotate marks a cluster whose credential may rotate: a 401
// then reacquires the current credential instead of ending the watch.
func (w *ResourceWatcher) SetCredentialMayRotate(credentialMayRotate bool) {
	w.credentialMayRotate = credentialMayRotate
}

// NewResourceWatcher creates a new ResourceWatcher.
func NewResourceWatcher(clientset *kubernetes.Clientset, namespace string, filter *ClientSideEventFilter, logger *logpkg.Logger, eventsConfig *config.EventsConfig, recorder Recorder) *ResourceWatcher {
	return &ResourceWatcher{
		clientset: clientset,
		namespace: namespace,
		filter:    filter,
		logger:    logger,
		config:    eventsConfig,
		recorder:  recorder,
	}
}

// SetClientForAttempt lets a long-lived watch reacquire the current credential on
// each retry. It must be set before WatchResourceEvents starts.
func (w *ResourceWatcher) SetClientForAttempt(provider func(context.Context) (*kubernetes.Clientset, error)) {
	w.clientForAttempt = provider
}

func (w *ResourceWatcher) currentClient(ctx context.Context) (*kubernetes.Clientset, error) {
	if w.clientForAttempt != nil {
		return w.clientForAttempt(ctx)
	}
	return w.clientset, nil
}

// WatchResourceEvents watches the events of one resource.
// It filters server-side through the fieldSelector.
func (w *ResourceWatcher) WatchResourceEvents(
	ctx context.Context,
	req *scoutv1.ResourceEventsRequest,
	stream func(*scoutv1.EventEntry) error,
) error {
	// Validation
	if err := ValidateResourceEventsRequest(req); err != nil {
		return fmt.Errorf("validation failed: %w", err)
	}

	// Build the fieldSelector
	fieldSelector, err := BuildResourceFieldSelector(req)
	if err != nil {
		return fmt.Errorf("failed to build field selector: %w", err)
	}

	// Create the client-side filter for reasons and time
	var sinceTime, untilTime *time.Time
	if req.Since != nil {
		t := req.Since.AsTime()
		sinceTime = &t
	}
	if req.Until != nil {
		t := req.Until.AsTime()
		untilTime = &t
	}

	clientFilter := NewClientSideFilterForReasons(req.Reasons, sinceTime, untilTime)

	// Namespace: taken from the request, or empty for cluster-scoped
	namespace := req.Namespace

	// Watch options
	options := metav1.ListOptions{
		FieldSelector: fieldSelector,
		Watch:         req.Follow,
	}

	// If follow=false, fetch only the existing events (List)
	if !req.Follow {
		return w.listEvents(ctx, namespace, options, clientFilter, stream)
	}

	// follow=true: watch mode
	return w.watchEvents(ctx, namespace, options, clientFilter, stream)
}

// listEvents fetches the existing events (no watch).
func (w *ResourceWatcher) listEvents(
	ctx context.Context,
	namespace string,
	options metav1.ListOptions,
	filter *ClientSideEventFilter,
	stream func(*scoutv1.EventEntry) error,
) error {
	options.Watch = false

	var eventList *corev1.EventList
	var err error
	clientset, err := w.currentClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to acquire events client: %w", err)
	}

	if namespace == "" {
		// Cluster-wide events
		eventList, err = clientset.CoreV1().Events("").List(ctx, options)
	} else {
		eventList, err = clientset.CoreV1().Events(namespace).List(ctx, options)
	}

	if err != nil {
		return fmt.Errorf("failed to list events: %w", err)
	}

	// Send the events to the stream
	for i := range eventList.Items {
		event := &eventList.Items[i]

		// Client-side filtering
		if filter != nil && !filter.ShouldIncludeEvent(event) {
			continue
		}

		entry := ConvertEventToProto(event)
		if err := stream(entry); err != nil {
			return fmt.Errorf("failed to send event: %w", err)
		}
	}

	return nil
}

// watchEvents watches events in real time with resilience.
// It uses ResilientWatcher instead of a bare watch.Interface.
func (w *ResourceWatcher) watchEvents(
	ctx context.Context,
	namespace string,
	options metav1.ListOptions,
	filter *ClientSideEventFilter,
	stream func(*scoutv1.EventEntry) error,
) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Logger for resilience
	logger := w.logger

	// WatchCreator for ResilientWatcher
	createWatch := func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
		clientset, err := w.currentClient(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to acquire events client: %w", err)
		}
		if namespace == "" {
			// Cluster-scoped events
			return clientset.CoreV1().Events("").Watch(ctx, opts)
		}
		return clientset.CoreV1().Events(namespace).Watch(ctx, opts)
	}

	// Create the ResilientWatcher with its config
	resilientWatcher := NewResilientWatcher(ResilientWatcherConfig{
		CreateWatch:         createWatch,
		StreamStatus:        true,
		MaxAttempts:         w.config.GetMaxAttemptsForAPI("RESOURCE_EVENTS"),
		Timeout:             w.config.ReconnectTimeout,
		ApiName:             "WatchResourceEvents",
		Recorder:            w.recorder,
		Logger:              logger,
		CredentialMayRotate: w.credentialMayRotate,
	})

	// Start the resilient watch (not a bare Watch())
	eventsChan, err := resilientWatcher.Watch(ctx, options)
	if err != nil {
		return fmt.Errorf("failed to start resilient watch: %w", err)
	}

	return consumeResilientEvents(ctx, eventsChan, filter, stream, logger)
}
