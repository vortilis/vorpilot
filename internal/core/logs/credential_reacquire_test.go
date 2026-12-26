package logs

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/identity"
)

// Stand-ins for the credential registry's sentinels: the core sees only
// their clusteraccess categories.
var (
	errCredentialRevoked     = clusteraccess.Mark(clusteraccess.ErrRevoked, "access credential epoch is tombstoned")
	errCredentialUnavailable = clusteraccess.Mark(clusteraccess.ErrUnavailable, "remote access credential is unavailable")
)

// The client of the first attempts is stale: its log requests are refused. The
// stream takes a current one for every attempt and goes on with it.
func TestPodLoggerStreamRecoversWithTheCurrentClient(t *testing.T) {
	tests := []struct {
		name      string
		refusal   int
		mayRotate bool
	}{
		{"an unavailable credential", http.StatusServiceUnavailable, false},
		{"a 401 of a credential that rotates", http.StatusUnauthorized, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stale := newFakeKubelet(t, appPod())
			stale.start("web-1", "app")
			stale.refuse(test.refusal, test.refusal, test.refusal)
			fresh := newFakeKubelet(t, appPod())
			fresh.write(fresh.start("web-1", "app"), at(0, 0), "one")
			var acquired atomic.Int32
			lines := watchPod(t, stale, fastLogger(), func(c *StreamConfig) {
				c.CredentialMayRotate = test.mayRotate
				c.ClientForAttempt = func(context.Context) (kubernetes.Interface, error) {
					if acquired.Add(1) <= 2 {
						return stale, nil
					}
					return fresh, nil
				}
			})
			lines.settled("one")
			require.Len(t, stale.sentRequests(), 1)
			require.Equal(t, EventTypeReconnected, lines.all()[0].EventType, "the client is told before the first line")
		})
	}
}

func TestARefusedCredentialIsTerminal(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	k.start("web-1", "app")
	k.refuse(http.StatusUnauthorized)
	watchPod(t, k, fastLogger()).requireClosed(ErrorCodeAuthenticationFailed)

	pl := NewPodLogger(testLogsConfig(), nil)
	code, permanent := pl.classifyStreamError(StreamConfig{CredentialMayRotate: true}, errCredentialRevoked)
	require.Equal(t, ErrorCodeAuthenticationFailed, code)
	require.True(t, permanent)
}

func TestControllerPodWatcherUsesCurrentClientForInformer(t *testing.T) {
	selector := map[string]string{"app": "demo"}
	initial := fake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: selector}},
	})
	current := fake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-1", Namespace: "default", Labels: selector},
	})
	var acquired atomic.Int32
	provider := func(context.Context) (kubernetes.Interface, error) {
		acquired.Add(1)
		return current, nil
	}
	watcher, err := NewPodWatcherWithClientProvider(context.Background(), initial, provider, true, "default", "Deployment", "demo", 0)
	require.NoError(t, err)
	defer watcher.Stop()

	started := make(chan error, 1)
	go func() { started <- watcher.Start() }()
	select {
	case err := <-started:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("controller pod informer did not sync")
	}
	require.Eventually(t, func() bool { return acquired.Load() >= 2 }, 2*time.Second, 20*time.Millisecond)
	require.True(t, watcher.podInformer.HasSynced())
}

// The informer's List/Watch context carries no request values; the
// provider must still see the caller's OIDC identity, or impersonation is
// skipped and the request runs as Scout's own credential.
func TestControllerPodWatcherAcquiresClientsWithTheRequestIdentity(t *testing.T) {
	selector := map[string]string{"app": "demo"}
	initial := fake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: selector}},
	})
	current := fake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-1", Namespace: "default", Labels: selector},
	})
	var acquired, anonymous atomic.Int32
	provider := func(ctx context.Context) (kubernetes.Interface, error) {
		acquired.Add(1)
		if identity.UserFromContext(ctx) != "alice@example.com" || len(identity.GroupsFromContext(ctx)) != 1 {
			anonymous.Add(1)
		}
		return current, nil
	}
	requestCtx := identity.ContextWithIdentity(context.Background(), "alice@example.com", []string{"devs"})
	watcher, err := NewPodWatcherWithClientProvider(requestCtx, initial, provider, true, "default", "Deployment", "demo", 0)
	require.NoError(t, err)
	defer watcher.Stop()

	started := make(chan error, 1)
	go func() { started <- watcher.Start() }()
	select {
	case err := <-started:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("controller pod informer did not sync")
	}
	require.Eventually(t, func() bool { return acquired.Load() >= 2 }, 2*time.Second, 20*time.Millisecond)
	require.Zero(t, anonymous.Load(), "a List/Watch client was acquired without the request identity")
}

func TestPodWatcherStopWaitsForDispatchedCallbacks(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	pw := &PodWatcher{ctx: ctx, cancel: cancel}
	started := make(chan struct{})
	release := make(chan struct{})
	go pw.runCallback(func() {
		close(started)
		<-release
	})
	<-started
	stopped := make(chan struct{})
	go func() {
		pw.Stop()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("Stop returned while a callback could still publish into closed channels")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("Stop did not finish after callback exit")
	}
}

func TestControllerPodWatcherReportsPostSyncRevocation(t *testing.T) {
	selector := map[string]string{"app": "demo"}
	initial := fake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: selector}},
	})
	current := fake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-1", Namespace: "default", Labels: selector},
	})
	watchStarted := make(chan *watch.FakeWatcher, 1)
	current.PrependWatchReactor("pods", func(ktesting.Action) (bool, watch.Interface, error) {
		fakeWatch := watch.NewFake()
		watchStarted <- fakeWatch
		return true, fakeWatch, nil
	})
	var acquired atomic.Int32
	provider := func(context.Context) (kubernetes.Interface, error) {
		if acquired.Add(1) > 2 {
			return nil, errCredentialRevoked
		}
		return current, nil
	}
	watcher, err := NewPodWatcherWithClientProvider(context.Background(), initial, provider, true, "default", "Deployment", "demo", 0)
	require.NoError(t, err)
	defer watcher.Stop()
	started := make(chan error, 1)
	go func() { started <- watcher.Start() }()
	select {
	case err := <-started:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("informer did not sync before rotation")
	}
	select {
	case fakeWatch := <-watchStarted:
		fakeWatch.Stop()
	case <-time.After(5 * time.Second):
		t.Fatal("informer watch did not start")
	}
	select {
	case err := <-watcher.Errors():
		require.ErrorIs(t, err, ErrPodWatcherTerminal)
		require.ErrorIs(t, err, errCredentialRevoked)
	case <-time.After(5 * time.Second):
		t.Fatal("post-sync revoke did not terminate informer")
	}
}

func TestControllerPodWatcherBoundsPostSyncUnavailableCredential(t *testing.T) {
	selector := map[string]string{"app": "demo"}
	initial := fake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: selector}},
	})
	current := fake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-1", Namespace: "default", Labels: selector},
	})
	watchStarted := make(chan *watch.FakeWatcher, 1)
	current.PrependWatchReactor("pods", func(ktesting.Action) (bool, watch.Interface, error) {
		fakeWatch := watch.NewFake()
		watchStarted <- fakeWatch
		return true, fakeWatch, nil
	})
	var acquired atomic.Int32
	provider := func(context.Context) (kubernetes.Interface, error) {
		if acquired.Add(1) > 2 {
			return nil, errCredentialUnavailable
		}
		return current, nil
	}
	watcher, err := NewPodWatcherWithClientProvider(context.Background(), initial, provider, true, "default", "Deployment", "demo", 0)
	require.NoError(t, err)
	watcher.SetUnavailableTimeout(50 * time.Millisecond)
	defer watcher.Stop()
	started := make(chan error, 1)
	go func() { started <- watcher.Start() }()
	select {
	case err := <-started:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("informer did not sync before unavailable credential")
	}
	select {
	case fakeWatch := <-watchStarted:
		fakeWatch.Stop()
	case <-time.After(5 * time.Second):
		t.Fatal("informer watch did not start")
	}
	select {
	case err := <-watcher.Errors():
		require.ErrorIs(t, err, ErrPodWatcherTerminal)
		require.ErrorIs(t, err, errCredentialUnavailable)
	case <-time.After(5 * time.Second):
		t.Fatal("unavailable credential did not terminate informer")
	}
}

func TestPodWatcherUnavailableEpisodeResetsOnRecovery(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	pw := &PodWatcher{
		ctx: ctx, cancel: cancel, terminalErrors: make(chan error, 1),
		unavailableTimeout: 25 * time.Millisecond,
	}
	defer pw.resetUnavailable()
	pw.reportTerminal(errCredentialUnavailable)
	pw.reportTerminal(nil)
	select {
	case err := <-pw.Errors():
		t.Fatalf("recovered credential terminated watcher: %v", err)
	case <-time.After(75 * time.Millisecond):
	}
	require.NoError(t, ctx.Err())
}

func TestPodWatcherUnavailableBudgetSurvivesTransientErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	pw := &PodWatcher{
		ctx: ctx, cancel: cancel, terminalErrors: make(chan error, 1),
		unavailableTimeout: 40 * time.Millisecond, credentialMayRotate: true,
	}
	defer pw.resetUnavailable()
	pw.reportTerminal(errCredentialUnavailable)
	pw.reportTerminal(apierrors.NewUnauthorized("stale remote bearer"))
	pw.reportTerminal(errors.New("transient API failure"))
	pw.reportTerminal(errCredentialUnavailable)
	select {
	case err := <-pw.Errors():
		require.ErrorIs(t, err, ErrPodWatcherTerminal)
		require.ErrorIs(t, err, errCredentialUnavailable)
	case <-time.After(time.Second):
		t.Fatal("transient errors reset the unavailable budget")
	}
}
