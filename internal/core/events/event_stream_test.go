//go:build !integration

// event_stream_test.go verifies shared event delivery and controller watcher lifecycle contracts.
package events

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestConsumeResilientEvents(t *testing.T) {
	t.Run("filters then closes", func(t *testing.T) {
		events := make(chan WatchDelivery, 1)
		events <- WatchDelivery{Event: &watch.Event{Type: watch.Added, Object: testCoreEvent("Ignored")}}
		close(events)
		filter := &ClientSideEventFilter{Reasons: map[string]bool{"Allowed": true}}
		var calls atomic.Int32

		err := consumeResilientEvents(context.Background(), events, filter, func(*scoutv1.EventEntry) error {
			calls.Add(1)
			return nil
		}, testLogger())

		require.NoError(t, err)
		assert.Zero(t, calls.Load())
	})

	t.Run("streams event with explicit type", func(t *testing.T) {
		events := make(chan WatchDelivery, 1)
		events <- WatchDelivery{Event: &watch.Event{Type: watch.Added, Object: testCoreEvent("Allowed")}}
		close(events)
		var streamed *scoutv1.EventEntry

		err := consumeResilientEvents(context.Background(), events, nil, func(entry *scoutv1.EventEntry) error {
			streamed = entry
			return nil
		}, testLogger())

		require.NoError(t, err)
		require.NotNil(t, streamed)
		assert.Equal(t, scoutv1.EventEntry_STREAM_EVENT_TYPE_EVENT, streamed.StreamEventType)
	})

	t.Run("stops on EOF", func(t *testing.T) {
		events := make(chan WatchDelivery, 2)
		events <- WatchDelivery{Event: &watch.Event{Type: watch.Added, Object: testCoreEvent("First")}}
		events <- WatchDelivery{Event: &watch.Event{Type: watch.Added, Object: testCoreEvent("Second")}}
		var calls atomic.Int32

		err := consumeResilientEvents(context.Background(), events, nil, func(*scoutv1.EventEntry) error {
			calls.Add(1)
			return io.EOF
		}, testLogger())

		require.NoError(t, err)
		assert.EqualValues(t, 1, calls.Load())
	})

	t.Run("stops on stream cancellation", func(t *testing.T) {
		events := make(chan WatchDelivery, 1)
		events <- WatchDelivery{Event: &watch.Event{Type: watch.Added, Object: testCoreEvent("Canceled")}}

		err := consumeResilientEvents(context.Background(), events, nil, func(*scoutv1.EventEntry) error {
			return context.Canceled
		}, testLogger())

		require.NoError(t, err)
	})

	t.Run("returns send error", func(t *testing.T) {
		events := make(chan WatchDelivery, 1)
		events <- WatchDelivery{Event: &watch.Event{Type: watch.Added, Object: testCoreEvent("Failed")}}
		sendErr := errors.New("send failed")

		err := consumeResilientEvents(context.Background(), events, nil, func(*scoutv1.EventEntry) error {
			return sendErr
		}, testLogger())

		require.ErrorIs(t, err, sendErr)
		assert.Contains(t, err.Error(), "failed to send event")
	})

	t.Run("returns cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		err := consumeResilientEvents(ctx, make(chan WatchDelivery), nil, func(*scoutv1.EventEntry) error {
			return nil
		}, testLogger())

		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestResilientDeliveryOrdersEventsAndDiagnostics(t *testing.T) {
	first, second := watch.NewFake(), watch.NewFake()
	var calls atomic.Int32
	rw := NewResilientWatcher(ResilientWatcherConfig{
		Logger: testLogger(), CredentialMayRotate: true, StreamStatus: true,
		MaxAttempts: 2, Timeout: time.Second,
		CreateWatch: func(context.Context, metav1.ListOptions) (watch.Interface, error) {
			if calls.Add(1) == 1 {
				return first, nil
			}
			go second.Add(testCoreEvent("Second"))
			return second, nil
		},
	})
	rw.initialBackoff = time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	deliveries, err := rw.Watch(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	go func() {
		first.Add(testCoreEvent("First"))
		first.Error(&metav1.Status{Code: http.StatusUnauthorized, Reason: metav1.StatusReasonUnauthorized})
	}()
	var got []string
	err = consumeResilientEvents(ctx, deliveries, nil, func(entry *scoutv1.EventEntry) error {
		switch entry.StreamEventType {
		case scoutv1.EventEntry_STREAM_EVENT_TYPE_EVENT:
			got = append(got, entry.Reason)
		case scoutv1.EventEntry_STREAM_EVENT_TYPE_ERROR:
			got = append(got, "ERROR")
		case scoutv1.EventEntry_STREAM_EVENT_TYPE_RECONNECTED:
			got = append(got, "RECONNECTED")
		}
		if len(got) == 4 {
			return io.EOF
		}
		return nil
	}, testLogger())
	require.NoError(t, err)
	require.Equal(t, []string{"First", "ERROR", "RECONNECTED", "Second"}, got)
}

func TestResilientWatcherDoesNotReportReconnectBeforeSuccessfulWatch(t *testing.T) {
	var calls, reconnected atomic.Int32
	rw := NewResilientWatcher(ResilientWatcherConfig{
		Logger: testLogger(), MaxAttempts: 2, Timeout: time.Second,
		CreateWatch: func(context.Context, metav1.ListOptions) (watch.Interface, error) {
			calls.Add(1)
			return nil, fmt.Errorf("still unavailable")
		},
		OnReconnected: func(int, string) { reconnected.Add(1) },
	})
	rw.initialBackoff = time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	deliveries, err := rw.Watch(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	for range deliveries {
	}
	require.EqualValues(t, 3, calls.Load())
	require.Zero(t, reconnected.Load())
}

func TestConsumeResilientStatusSendFailure(t *testing.T) {
	deliveries := make(chan WatchDelivery, 1)
	deliveries <- WatchDelivery{Status: &scoutv1.EventEntry{StreamEventType: scoutv1.EventEntry_STREAM_EVENT_TYPE_ERROR}}
	close(deliveries)
	sendErr := errors.New("send status failed")
	err := consumeResilientEvents(context.Background(), deliveries, nil, func(*scoutv1.EventEntry) error {
		return sendErr
	}, testLogger())
	require.ErrorIs(t, err, sendErr)
}

func TestControllerEventStreamStopsOnEOF(t *testing.T) {
	events := make(chan *corev1.Event, 2)
	events <- testCoreEvent("First")
	events <- testCoreEvent("Second")
	var calls atomic.Int32

	err := (&ControllerWatcher{}).processEventStream(
		context.Background(),
		events,
		make(chan error),
		nil,
		func(*scoutv1.EventEntry) error {
			calls.Add(1)
			return io.EOF
		},
	)

	require.NoError(t, err)
	assert.EqualValues(t, 1, calls.Load())
}

func TestControllerWatcher_ListLifecycle(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		assert.Equal(t, "/api/v1/namespaces/default/events", request.URL.Path)
		writer.Header().Set("Content-Type", "application/json")
		_, err := writer.Write([]byte(`{
			"apiVersion":"v1","kind":"EventList","items":[{
				"apiVersion":"v1","kind":"Event",
				"metadata":{"name":"event-1","namespace":"default"},
				"reason":"Scheduled",
				"involvedObject":{"kind":"Deployment","name":"demo"}
			}]}`))
		require.NoError(t, err)
	}))
	defer server.Close()

	clientset, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	require.NoError(t, err)
	watcher := NewControllerWatcher(clientset)
	request := &scoutv1.ControllerEventsRequest{
		ClusterId:         "cluster",
		Namespace:         "default",
		ControllerKind:    ControllerKindDeployment,
		ControllerName:    "demo",
		IncludeController: true,
		Follow:            false,
	}
	var entries []*scoutv1.EventEntry

	err = watcher.WatchControllerEvents(context.Background(), request, func(entry *scoutv1.EventEntry) error {
		entries = append(entries, entry)
		return nil
	})

	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "Scheduled", entries[0].Reason)
}

func testCoreEvent(reason string) *corev1.Event {
	return &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{Name: "event"},
		Reason:     reason,
		InvolvedObject: corev1.ObjectReference{
			Kind: "Pod",
			Name: "pod",
		},
	}
}
