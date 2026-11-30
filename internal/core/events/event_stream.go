// event_stream.go provides shared filtering and delivery for resilient event watchers.
package events

import (
	"context"
	"fmt"
	"io"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/watch"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func consumeResilientEvents(
	ctx context.Context,
	events <-chan WatchDelivery,
	filter *ClientSideEventFilter,
	stream func(*scoutv1.EventEntry) error,
	logger *logpkg.Logger,
) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case delivery, ok := <-events:
			if !ok {
				logger.TypedInfo(logpkg.LogTypeSystem, "Watch channel closed")
				return nil
			}
			done, err := streamDelivery(delivery, filter, stream)
			if done || err != nil {
				return err
			}
		}
	}
}

func streamDelivery(
	delivery WatchDelivery,
	filter *ClientSideEventFilter,
	stream func(*scoutv1.EventEntry) error,
) (bool, error) {
	if delivery.Status != nil {
		if err := stream(delivery.Status); err != nil {
			if err == io.EOF || err == context.Canceled {
				return true, nil
			}
			return true, fmt.Errorf("failed to send status: %w", err)
		}
		return false, nil
	}
	if delivery.Event == nil {
		return false, nil
	}
	return streamWatchEvent(*delivery.Event, filter, stream)
}

func streamWatchEvent(
	watchEvent watch.Event,
	filter *ClientSideEventFilter,
	stream func(*scoutv1.EventEntry) error,
) (bool, error) {
	event, ok := watchEvent.Object.(*corev1.Event)
	if !ok || filter != nil && !filter.ShouldIncludeEvent(event) {
		return false, nil
	}
	entry := ConvertEventToProto(event)
	entry.StreamEventType = scoutv1.EventEntry_STREAM_EVENT_TYPE_EVENT
	if err := stream(entry); err != nil {
		if err == io.EOF || err == context.Canceled {
			return true, nil
		}
		return true, fmt.Errorf("failed to send event: %w", err)
	}
	return false, nil
}
