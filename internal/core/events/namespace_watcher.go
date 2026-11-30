package events

import (
	"context"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// NamespaceWatcher manages the watch of all namespace events, with filtering.
type NamespaceWatcher struct {
	clientset           *kubernetes.Clientset
	clientForAttempt    func(context.Context) (*kubernetes.Clientset, error)
	credentialMayRotate bool
	logger              *logpkg.Logger
	config              *config.EventsConfig
	recorder            Recorder // optional — nil disables dropped-events metric
}

// SetCredentialMayRotate marks a cluster whose credential may rotate: a 401
// then reacquires the current credential instead of ending the watch.
func (w *NamespaceWatcher) SetCredentialMayRotate(credentialMayRotate bool) {
	w.credentialMayRotate = credentialMayRotate
}

// NewNamespaceWatcher creates a new NamespaceWatcher.
func NewNamespaceWatcher(clientset *kubernetes.Clientset, logger *logpkg.Logger, eventsConfig *config.EventsConfig, recorder Recorder) *NamespaceWatcher {
	return &NamespaceWatcher{
		clientset: clientset,
		logger:    logger,
		config:    eventsConfig,
		recorder:  recorder,
	}
}

// SetClientForAttempt lets a long-lived watch reacquire the current credential on
// each retry. It must be set before WatchNamespaceEvents starts.
func (w *NamespaceWatcher) SetClientForAttempt(provider func(context.Context) (*kubernetes.Clientset, error)) {
	w.clientForAttempt = provider
}

func (w *NamespaceWatcher) currentClient(ctx context.Context) (*kubernetes.Clientset, error) {
	if w.clientForAttempt != nil {
		return w.clientForAttempt(ctx)
	}
	return w.clientset, nil
}

// WatchNamespaceEvents watches all namespace events with client-side filtering.
// It uses one watcher per namespace with server-side filtering by type only.
func (w *NamespaceWatcher) WatchNamespaceEvents(
	ctx context.Context,
	req *scoutv1.NamespaceEventsRequest,
	stream func(*scoutv1.EventEntry) error,
) error {
	// Validation
	if err := ValidateNamespaceEventsRequest(req); err != nil {
		return fmt.Errorf("validation failed: %w", err)
	}

	// Build the server-side fieldSelector (type only)
	fieldSelector, err := BuildNamespaceFieldSelector(req.Filter)
	if err != nil {
		return fmt.Errorf("failed to build field selector: %w", err)
	}

	// Create the client-side filter for the remaining parameters
	var sinceTime, untilTime *time.Time
	if req.Since != nil {
		t := req.Since.AsTime()
		sinceTime = &t
	}
	if req.Until != nil {
		t := req.Until.AsTime()
		untilTime = &t
	}

	clientFilter := NewClientSideFilter(req.Filter, sinceTime, untilTime)

	// Determine the namespace to watch
	namespace := req.Namespace
	if req.AllNamespaces {
		namespace = "" // empty namespace = all namespaces
	}

	// Watch options
	options := metav1.ListOptions{
		FieldSelector: fieldSelector,
		Watch:         req.Follow,
	}

	// If follow=false, fetch only the existing events
	if !req.Follow {
		return w.listEvents(ctx, namespace, options, clientFilter, stream)
	}

	// follow=true: watch mode
	return w.watchEvents(ctx, namespace, options, clientFilter, stream)
}

// listEvents fetches the existing events (no watch).
func (w *NamespaceWatcher) listEvents(
	ctx context.Context,
	namespace string,
	options metav1.ListOptions,
	filter *ClientSideEventFilter,
	stream func(*scoutv1.EventEntry) error,
) error {
	options.Watch = false

	clientset, err := w.currentClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to acquire events client: %w", err)
	}
	eventList, err := clientset.CoreV1().Events(namespace).List(ctx, options)
	if err != nil {
		return fmt.Errorf("failed to list events: %w", err)
	}

	// Send the events to the stream with client-side filtering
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
func (w *NamespaceWatcher) watchEvents(
	ctx context.Context,
	namespace string,
	options metav1.ListOptions,
	filter *ClientSideEventFilter,
	stream func(*scoutv1.EventEntry) error,
) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// WatchCreator for ResilientWatcher
	createWatch := func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
		clientset, err := w.currentClient(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to acquire events client: %w", err)
		}
		return clientset.CoreV1().Events(namespace).Watch(ctx, opts)
	}

	// Create the ResilientWatcher with its config
	resilientWatcher := NewResilientWatcher(ResilientWatcherConfig{
		CreateWatch:         createWatch,
		StreamStatus:        true,
		MaxAttempts:         w.config.GetMaxAttemptsForAPI("NAMESPACE_EVENTS"),
		Timeout:             w.config.ReconnectTimeout,
		ApiName:             "WatchNamespaceEvents",
		Recorder:            w.recorder,
		Logger:              w.logger,
		CredentialMayRotate: w.credentialMayRotate,
	})

	// Start the resilient watch (not a bare Watch())
	eventsChan, err := resilientWatcher.Watch(ctx, options)
	if err != nil {
		return fmt.Errorf("failed to start resilient watch: %w", err)
	}

	return consumeResilientEvents(ctx, eventsChan, filter, stream, w.logger)
}
