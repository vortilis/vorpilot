package events

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/config"
)

// Stand-ins for the credential registry's sentinels: the core sees only
// their clusteraccess category.
var (
	errCredentialRevoked = clusteraccess.Mark(clusteraccess.ErrRevoked, "access credential epoch is tombstoned")
	errCredentialDeleted = clusteraccess.Mark(clusteraccess.ErrRevoked, "remote access credential registration was deleted")
)

func emptyEventWatchClient(t *testing.T, requests *atomic.Int32) *kubernetes.Clientset {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	client, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	require.NoError(t, err)
	return client
}

func eventWatchClientWithStatus(t *testing.T, status int, requests *atomic.Int32) *kubernetes.Clientset {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(status)
		if status != http.StatusOK {
			_, _ = writer.Write([]byte(`{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"Unauthorized","code":401}`))
		}
	}))
	t.Cleanup(server.Close)
	client, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	require.NoError(t, err)
	return client
}

func TestControllerEventRetryDistinguishesRotating401AndDirect401(t *testing.T) {
	var rejected, accepted atomic.Int32
	stale := eventWatchClientWithStatus(t, http.StatusUnauthorized, &rejected)
	fresh := emptyEventWatchClient(t, &accepted)
	options := metav1.ListOptions{Watch: true}
	direct := NewControllerWatcher(stale)
	direct.SetRetryPolicy(false, time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := direct.watchEventsWithRetry(ctx, "default", options, nil)
	require.True(t, apierrors.IsUnauthorized(err), "%v", err)
	require.Equal(t, int32(1), rejected.Load())

	rotating := NewControllerWatcher(stale)
	rotating.SetRetryPolicy(true, 4*time.Second)
	var acquired atomic.Int32
	rotating.SetClientForAttempt(func(context.Context) (*kubernetes.Clientset, error) {
		if acquired.Add(1) == 1 {
			return stale, nil
		}
		return fresh, nil
	}, 5)
	done := make(chan error, 1)
	go func() { done <- rotating.watchEventsWithRetry(ctx, "default", options, nil) }()
	require.Eventually(t, func() bool { return accepted.Load() > 0 }, 3*time.Second, 20*time.Millisecond)
	cancel()
	require.NoError(t, <-done)

	terminal := NewControllerWatcher(stale)
	terminal.SetClientForAttempt(func(context.Context) (*kubernetes.Clientset, error) {
		return nil, errCredentialRevoked
	}, 5)
	terminal.SetRetryPolicy(true, time.Second)
	err = terminal.watchEventsWithRetry(context.Background(), "default", options, nil)
	require.ErrorIs(t, err, errCredentialRevoked)
	require.True(t, errors.Is(err, errCredentialRevoked))
}

func TestControllerPodDiscoveryUsesCurrentClient(t *testing.T) {
	var staleRequests, currentRequests atomic.Int32
	stale := eventWatchClientWithStatus(t, http.StatusUnauthorized, &staleRequests)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		currentRequests.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/apis/apps/v1/namespaces/default/deployments/demo":
			_, _ = writer.Write([]byte(`{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"demo"},"spec":{"selector":{"matchLabels":{"app":"demo"}}}}`))
		case "/api/v1/namespaces/default/pods":
			_, _ = writer.Write([]byte(`{"apiVersion":"v1","kind":"PodList","items":[{"metadata":{"name":"demo-1","namespace":"default"}}]}`))
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	current, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	require.NoError(t, err)
	watcher := NewControllerWatcher(stale)
	watcher.SetClientForAttempt(func(context.Context) (*kubernetes.Clientset, error) { return current, nil }, 5)
	watcher.SetRetryPolicy(true, 3*time.Second)
	pods, err := watcher.findControllerPodsWithRetry(context.Background(), "default", ControllerKindDeployment, "demo")
	require.NoError(t, err)
	require.Len(t, pods, 1)
	require.Equal(t, "demo-1", pods[0].Name)
	require.Zero(t, staleRequests.Load())
	require.Equal(t, int32(2), currentRequests.Load())
}

func TestCronJobPodDiscoveryRetriesAfterRotating401(t *testing.T) {
	jobsJSON := `{"apiVersion":"batch/v1","kind":"JobList","items":[{"metadata":{"name":"demo-job","ownerReferences":[{"kind":"CronJob","name":"demo"}]},"spec":{"selector":{"matchLabels":{"job-name":"demo-job"}}}}]}`
	makeClient := func(podStatus int) *kubernetes.Clientset {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.Header().Set("Content-Type", "application/json")
			switch request.URL.Path {
			case "/apis/batch/v1/namespaces/default/jobs":
				_, _ = writer.Write([]byte(jobsJSON))
			case "/api/v1/namespaces/default/pods":
				writer.WriteHeader(podStatus)
				if podStatus == http.StatusOK {
					_, _ = writer.Write([]byte(`{"apiVersion":"v1","kind":"PodList","items":[{"metadata":{"name":"demo-pod","namespace":"default"}}]}`))
				} else {
					_, _ = writer.Write([]byte(`{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"Unauthorized","code":401}`))
				}
			default:
				writer.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(server.Close)
		client, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
		require.NoError(t, err)
		return client
	}
	stale := makeClient(http.StatusUnauthorized)
	current := makeClient(http.StatusOK)
	var acquired atomic.Int32
	watcher := NewControllerWatcher(stale)
	watcher.SetClientForAttempt(func(context.Context) (*kubernetes.Clientset, error) {
		if acquired.Add(1) == 1 {
			return stale, nil
		}
		return current, nil
	}, 3)
	watcher.SetRetryPolicy(true, 4*time.Second)
	pods, err := watcher.findControllerPodsWithRetry(context.Background(), "default", ControllerKindCronJob, "demo")
	require.NoError(t, err)
	require.Len(t, pods, 1)
	require.Equal(t, "demo-pod", pods[0].Name)
	require.Equal(t, int32(2), acquired.Load())
}

func TestResilientEventWatchRotating401RetriesDirect401Stops(t *testing.T) {
	for _, rotating := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "rotating"}[rotating], func(t *testing.T) {
			var calls atomic.Int32
			current := watch.NewFake()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			rw := NewResilientWatcher(ResilientWatcherConfig{
				CredentialMayRotate: rotating, Logger: testLogger(), MaxAttempts: 2, Timeout: 3 * time.Second,
				CreateWatch: func(context.Context, metav1.ListOptions) (watch.Interface, error) {
					if calls.Add(1) == 1 {
						return nil, apierrors.NewUnauthorized("old bearer")
					}
					return current, nil
				},
			})
			events, err := rw.Watch(ctx, metav1.ListOptions{})
			require.NoError(t, err)
			if !rotating {
				for range events {
				}
				require.Equal(t, int32(1), calls.Load())
				return
			}
			require.Eventually(t, func() bool { return calls.Load() >= 2 }, 2*time.Second, 20*time.Millisecond)
			go current.Add(&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "recovered"}})
			select {
			case event := <-events:
				require.Equal(t, "recovered", event.Event.Object.(*corev1.Event).Name)
			case <-ctx.Done():
				t.Fatal("rotating event watch did not recover after 401")
			}
			cancel()
			for range events {
			}
		})
	}
	require.True(t, isPermanentWatchError(errCredentialRevoked, true))
	require.True(t, isPermanentWatchError(errCredentialDeleted, true))
}

func TestResilientEventWatchErrorEventsStayBounded(t *testing.T) {
	var calls atomic.Int32
	rw := NewResilientWatcher(ResilientWatcherConfig{
		CredentialMayRotate: true, Logger: testLogger(), MaxAttempts: 1, Timeout: 3 * time.Second,
		CreateWatch: func(context.Context, metav1.ListOptions) (watch.Interface, error) {
			calls.Add(1)
			fakeWatch := watch.NewFake()
			go func() {
				fakeWatch.Error(&metav1.Status{Status: metav1.StatusFailure, Reason: metav1.StatusReasonUnauthorized, Code: 401})
				fakeWatch.Stop()
			}()
			return fakeWatch, nil
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	events, err := rw.Watch(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	for range events {
	}
	require.Equal(t, int32(2), calls.Load())
}

func TestEventWatchersReacquireClientOnRetry(t *testing.T) {
	for _, name := range []string{"resource", "namespace", "controller"} {
		t.Run(name, func(t *testing.T) {
			var oldRequests, newRequests atomic.Int32
			oldClient := emptyEventWatchClient(t, &oldRequests)
			newClient := emptyEventWatchClient(t, &newRequests)
			var acquired atomic.Int32
			provider := func(context.Context) (*kubernetes.Clientset, error) {
				if acquired.Add(1) == 1 {
					return oldClient, nil
				}
				return newClient, nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			done := make(chan struct{})
			options := metav1.ListOptions{Watch: true}
			go func() {
				defer close(done)
				switch name {
				case "resource":
					watcher := NewResourceWatcher(oldClient, "default", nil, testLogger(), &config.EventsConfig{}, nil)
					watcher.SetClientForAttempt(provider)
					_ = watcher.watchEvents(ctx, "default", options, nil, func(_ *scoutv1.EventEntry) error { return nil })
				case "namespace":
					watcher := NewNamespaceWatcher(oldClient, testLogger(), &config.EventsConfig{}, nil)
					watcher.SetClientForAttempt(provider)
					_ = watcher.watchEvents(ctx, "default", options, nil, func(_ *scoutv1.EventEntry) error { return nil })
				case "controller":
					watcher := NewControllerWatcher(oldClient)
					watcher.SetClientForAttempt(provider, 5)
					_ = watcher.watchEventsWithRetry(ctx, "default", options, nil)
				}
			}()
			require.Eventually(t, func() bool { return newRequests.Load() > 0 }, 4*time.Second, 20*time.Millisecond)
			require.GreaterOrEqual(t, acquired.Load(), int32(2))
			require.GreaterOrEqual(t, oldRequests.Load(), int32(1))
			cancel()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("watcher did not stop after cancellation")
			}
		})
	}
}
