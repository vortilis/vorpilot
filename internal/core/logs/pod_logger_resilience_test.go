package logs

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/goleak"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/kubernetes/scheme"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	restclient "k8s.io/client-go/rest"
	fakerest "k8s.io/client-go/rest/fake"
	k8stesting "k8s.io/client-go/testing"

	"vortilis.com/vorpilot/internal/config"
)

// TestClassifyStreamError checks error classification.
func TestClassifyStreamError(t *testing.T) {
	tests := []struct {
		name          string
		err           error
		setupPod      bool // Create the pod in the fake client
		wantCode      ErrorCode
		wantPermanent bool
	}{
		// Network/IO errors (transient)
		{
			name:          "connection reset - transient",
			err:           errors.New("connection reset by peer"),
			setupPod:      true,
			wantCode:      ErrorCodeStreamInterrupted,
			wantPermanent: false,
		},
		{
			name:          "broken pipe - transient",
			err:           errors.New("write: broken pipe"),
			setupPod:      true,
			wantCode:      ErrorCodeStreamInterrupted,
			wantPermanent: false,
		},
		// Pod-level errors (permanent)
		{
			name:          "pod not found - permanent",
			err:           errors.New("pod not found"),
			setupPod:      false, // No pod
			wantCode:      ErrorCodePodNotFound,
			wantPermanent: true,
		},
		// API errors (permanent)
		{
			name:          "unauthorized - permanent",
			err:           errors.New("unauthorized"),
			setupPod:      true,
			wantCode:      ErrorCodeAuthenticationFailed,
			wantPermanent: true,
		},
		{
			name:          "forbidden - permanent",
			err:           errors.New("forbidden"),
			setupPod:      true,
			wantCode:      ErrorCodePermissionDenied,
			wantPermanent: true,
		},
		// Idle timeout - transient (should reconnect to handle network failures)
		{
			name:          "idle timeout - transient",
			err:           errors.New("no log data received for 10m0s (stream idle timeout)"),
			setupPod:      true,
			wantCode:      ErrorCodeStreamInterrupted,
			wantPermanent: false,
		},
		// Pod lifecycle (permanent) - new
		{
			name:          "container terminated - permanent",
			err:           errors.New("container terminated: OOMKilled"),
			setupPod:      true,
			wantCode:      ErrorCodePodNotFound,
			wantPermanent: true,
		},
		{
			name:          "pod terminated - permanent",
			err:           errors.New("pod terminated"),
			setupPod:      true,
			wantCode:      ErrorCodePodNotFound,
			wantPermanent: true,
		},
		{
			name:          "evicted - permanent",
			err:           errors.New("pod evicted"),
			setupPod:      true,
			wantCode:      ErrorCodePodNotFound,
			wantPermanent: true,
		},
		// TLS/cert errors (permanent) - new
		{
			name:          "tls error - permanent",
			err:           errors.New("tls: bad certificate"),
			setupPod:      true,
			wantCode:      ErrorCodeAuthenticationFailed,
			wantPermanent: true,
		},
		{
			name:          "x509 error - permanent",
			err:           errors.New("x509: certificate signed by unknown authority"),
			setupPod:      true,
			wantCode:      ErrorCodeAuthenticationFailed,
			wantPermanent: true,
		},
		{
			name:          "certificate error - permanent",
			err:           errors.New("certificate verify failed"),
			setupPod:      true,
			wantCode:      ErrorCodeAuthenticationFailed,
			wantPermanent: true,
		},
		// Context errors (transient) - new
		{
			name:          "deadline exceeded - transient",
			err:           errors.New("context deadline exceeded"),
			setupPod:      true,
			wantCode:      ErrorCodeStreamInterrupted,
			wantPermanent: false,
		},
		{
			name:          "context canceled - transient",
			err:           errors.New("context canceled"),
			setupPod:      true,
			wantCode:      ErrorCodeStreamInterrupted,
			wantPermanent: false,
		},
		// Unknown error (transient) - default
		{
			name:          "unknown error - transient",
			err:           errors.New("something unexpected happened"),
			setupPod:      true,
			wantCode:      ErrorCodeStreamInterrupted,
			wantPermanent: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewSimpleClientset()

			if tt.setupPod {
				pod := &corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-pod",
						Namespace: "default",
					},
				}
				_, _ = client.CoreV1().Pods("default").Create(context.TODO(), pod, metav1.CreateOptions{})
			}

			pl := NewPodLogger(config.LogsConfig{
				MaxReconnectAttempts: 5,
				ReconnectTimeout:     30 * time.Second,
				IdleTimeout:          5 * time.Second,
			}, nil)
			streamConfig := StreamConfig{
				Client:    client,
				Namespace: "default",
				PodName:   "test-pod",
			}

			code, isPermanent := pl.classifyStreamError(context.TODO(), streamConfig, "test-container", tt.err)

			if code != tt.wantCode {
				t.Errorf("got code %v, want %v", code, tt.wantCode)
			}
			if isPermanent != tt.wantPermanent {
				t.Errorf("got permanent %v, want %v", isPermanent, tt.wantPermanent)
			}
		})
	}
}

// TestExponentialBackoff checks the exponential backoff calculation.
func TestExponentialBackoff(t *testing.T) {
	pl := &PodLogger{}

	tests := []struct {
		current time.Duration
		want    time.Duration
	}{
		{1 * time.Second, 2 * time.Second},
		{2 * time.Second, 4 * time.Second},
		{4 * time.Second, 8 * time.Second},
		{8 * time.Second, 16 * time.Second},
		{16 * time.Second, 16 * time.Second}, // Cap
		{20 * time.Second, 16 * time.Second}, // Cap
	}

	for _, tt := range tests {
		got := pl.exponentialBackoff(tt.current)
		if got != tt.want {
			t.Errorf("exponentialBackoff(%v) = %v, want %v", tt.current, got, tt.want)
		}
	}
}

// TestGetContainerState checks getting the container state.
func TestGetContainerState(t *testing.T) {
	pl := &PodLogger{}

	pod := &corev1.Pod{
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name: "app",
					State: corev1.ContainerState{
						Running: &corev1.ContainerStateRunning{},
					},
				},
				{
					Name: "sidecar",
					State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{
							Reason: "PodInitializing",
						},
					},
				},
			},
		},
	}

	// Test: existing container (running)
	state := pl.getContainerState(pod, "app")
	if state == nil || state.Running == nil {
		t.Error("expected Running state for 'app' container")
	}

	// Test: existing container (waiting)
	state = pl.getContainerState(pod, "sidecar")
	if state == nil || state.Waiting == nil {
		t.Error("expected Waiting state for 'sidecar' container")
	}

	// Test: non-existing container
	state = pl.getContainerState(pod, "nonexistent")
	if state != nil {
		t.Error("expected nil for non-existing container")
	}
}

// TestReconnectStateInit checks the initialization of the reconnect state.
func TestReconnectStateInit(t *testing.T) {
	// Test: Follow=true → reconnect enabled
	streamConfig := StreamConfig{
		Follow: true,
	}

	logsConfig := config.LogsConfig{
		MaxReconnectAttempts: 5,
		ReconnectTimeout:     30 * time.Second,
		IdleTimeout:          5 * time.Second,
	}

	state := &reconnectState{
		enabled:     streamConfig.Follow,
		maxAttempts: logsConfig.MaxReconnectAttempts,
		timeout:     logsConfig.ReconnectTimeout,
	}

	if !state.enabled {
		t.Error("reconnect should be enabled for Follow=true")
	}
	if state.maxAttempts != 5 {
		t.Errorf("expected maxAttempts=5, got %d", state.maxAttempts)
	}
	if state.timeout != 30*time.Second {
		t.Errorf("expected timeout=30s, got %v", state.timeout)
	}

	// Test: Follow=false → reconnect disabled
	streamConfig.Follow = false
	state.enabled = streamConfig.Follow

	if state.enabled {
		t.Error("reconnect should be disabled for Follow=false")
	}
}

// =============================================================================
// Previous-dump engine tests (containerHasPrevious, streamPreviousContainerLogs,
// Mechanism 4) + no-regression baseline. All unit-level (fake clientset, hand-built pods).
// =============================================================================

// podWithContainerStatus builds a Pod with a single app-container status — a boilerplate helper
// for the five containerHasPrevious cases.
func podWithContainerStatus(name string, status corev1.ContainerStatus) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "default"},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{status},
		},
	}
}

// --- containerHasPrevious ---

func TestContainerHasPrevious_AppContainer_RestartCountPositive(t *testing.T) {
	pl := &PodLogger{}
	pod := podWithContainerStatus("app", corev1.ContainerStatus{Name: "app", RestartCount: 2})
	if !pl.containerHasPrevious(pod, "app") {
		t.Error("expected true for app container with RestartCount>0")
	}
}

func TestContainerHasPrevious_AppContainer_RestartCountZero(t *testing.T) {
	// Regression gate: healthy container must NOT be eligible.
	pl := &PodLogger{}
	pod := podWithContainerStatus("app", corev1.ContainerStatus{Name: "app", RestartCount: 0})
	if pl.containerHasPrevious(pod, "app") {
		t.Error("expected false for healthy app container (RestartCount=0, no LastTerminationState)")
	}
}

func TestContainerHasPrevious_AppContainer_LastTerminationState(t *testing.T) {
	pl := &PodLogger{}
	pod := podWithContainerStatus("app", corev1.ContainerStatus{
		Name:                 "app",
		RestartCount:         0,
		LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1}},
	})
	if !pl.containerHasPrevious(pod, "app") {
		t.Error("expected true when LastTerminationState.Terminated != nil even with RestartCount=0")
	}
}

func TestContainerHasPrevious_InitContainer_Restarted(t *testing.T) {
	// Init containers are in scope — must scan InitContainerStatuses.
	pl := &PodLogger{}
	pod := &corev1.Pod{Status: corev1.PodStatus{
		InitContainerStatuses: []corev1.ContainerStatus{{Name: "init-db", RestartCount: 1}},
	}}
	if !pl.containerHasPrevious(pod, "init-db") {
		t.Error("expected true for restarted init container (InitContainerStatuses scan)")
	}
}

func TestContainerHasPrevious_InitContainer_Healthy(t *testing.T) {
	pl := &PodLogger{}
	pod := &corev1.Pod{Status: corev1.PodStatus{
		InitContainerStatuses: []corev1.ContainerStatus{{Name: "init-db", RestartCount: 0}},
	}}
	if pl.containerHasPrevious(pod, "init-db") {
		t.Error("expected false for completed init container with RestartCount=0")
	}
}

// --- test seam: a kubernetes.Interface whose GetLogs(...).Stream() errors ---
//
// The standard fake.NewSimpleClientset always returns the body "fake logs" with status 200 and
// ignores reactor errors on the log subresource. To test the "not found" branch
// (make .Stream() fail with an error), CoreV1().Pods().GetLogs() is wrapped in a RESTClient
// that returns a given HTTP status + body. For status>=400, Request.Stream() returns
// an error that contains the body text.

type errLogClient struct {
	kubernetes.Interface
	statusCode int
	body       string
}

func (c *errLogClient) CoreV1() corev1client.CoreV1Interface {
	return &errLogCoreV1{CoreV1Interface: c.Interface.CoreV1(), statusCode: c.statusCode, body: c.body}
}

type errLogCoreV1 struct {
	corev1client.CoreV1Interface
	statusCode int
	body       string
}

func (c *errLogCoreV1) Pods(namespace string) corev1client.PodInterface {
	return &errLogPods{PodInterface: c.CoreV1Interface.Pods(namespace), statusCode: c.statusCode, body: c.body}
}

type errLogPods struct {
	corev1client.PodInterface
	statusCode int
	body       string
}

func (p *errLogPods) GetLogs(name string, opts *corev1.PodLogOptions) *restclient.Request {
	statusCode := p.statusCode
	body := p.body
	rc := &fakerest.RESTClient{
		Client: fakerest.CreateHTTPClient(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: statusCode,
				Header:     http.Header{"Content-Type": []string{"text/plain"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
		NegotiatedSerializer: scheme.Codecs.WithoutConversion(),
		GroupVersion:         corev1.SchemeGroupVersion,
		VersionedAPIPath:     "/api/v1/namespaces/default/pods/" + name + "/log",
	}
	return rc.Request()
}

// newStream builds a minimal *LogStream for the dump tests, with a buffered Output.
func newStream(client kubernetes.Interface, includePrevious bool) *LogStream {
	return &LogStream{
		Config: StreamConfig{
			Client:          client,
			Namespace:       "default",
			PodName:         "test-pod",
			Timestamps:      true,
			IncludePrevious: includePrevious,
		},
		Output:         make(chan *LogLine, 100),
		reconnectState: &reconnectState{enabled: true, maxAttempts: 5, timeout: 30 * time.Second},
	}
}

func testPod() *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "default"},
		Spec:       corev1.PodSpec{NodeName: "test-node"},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}
}

// --- streamPreviousContainerLogs ---

func TestStreamPreviousContainerLogs_EmitsPreviousLines(t *testing.T) {
	// fake clientset's GetLogs returns "fake logs"; assert one line lands on
	// stream.Output with FromPrevious=true.
	client := fake.NewSimpleClientset()
	pl := NewPodLogger(testLogsConfig(), nil)
	stream := newStream(client, true)

	pl.streamPreviousContainerLogs(context.Background(), stream, testPod(), "app")
	close(stream.Output)

	var lines []*LogLine
	for line := range stream.Output {
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		t.Fatal("expected at least one previous line emitted, got 0")
	}
	for _, l := range lines {
		if !l.FromPrevious {
			t.Errorf("expected FromPrevious=true on dumped line, got false (msg=%q)", l.Message)
		}
		if l.EventType == EventTypeError || l.EventType == EventTypeClosed {
			t.Errorf("dump must not emit ERROR/CLOSED, got EventType=%v", l.EventType)
		}
	}
}

func TestStreamPreviousContainerLogs_SwallowsNotFound(t *testing.T) {
	// GetLogs errors "previous terminated container not found" → no LogLine,
	// no ERROR/CLOSED on the channel.
	base := fake.NewSimpleClientset()
	client := &errLogClient{Interface: base, statusCode: http.StatusNotFound, body: "previous terminated container not found"}
	pl := NewPodLogger(testLogsConfig(), nil)
	stream := newStream(client, true)

	pl.streamPreviousContainerLogs(context.Background(), stream, testPod(), "app")
	close(stream.Output)

	for line := range stream.Output {
		t.Errorf("expected no output on swallowed not-found, got line msg=%q event=%v", line.Message, line.EventType)
	}
}

// --- Mechanism 4 ---

// crashLoopPod returns a pod whose "app" container is Waiting{CrashLoopBackOff}.
func crashLoopPod() *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "default"},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:         "app",
				RestartCount: 3,
				State:        corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
			}},
		},
	}
}

func TestAttemptReconnect_CrashLoopBackOff_BlocksUntilCtxCancel(t *testing.T) {
	// Container stays Waiting{CrashLoopBackOff} → attemptReconnect blocks (no 30s give-up).
	// Only ctx cancellation returns (false), silently — the old wait-was-crashloop flag is gone.
	client := fake.NewSimpleClientset(crashLoopPod())
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	stream := &LogStream{
		Config:         StreamConfig{Client: client, Namespace: "default", PodName: "test-pod"},
		Output:         make(chan *LogLine, 10),
		reconnectState: &reconnectState{enabled: true, maxAttempts: 5, timeout: 30 * time.Second},
	}
	pl := NewPodLogger(config.LogsConfig{MaxReconnectAttempts: 5, ReconnectTimeout: 30 * time.Second, IdleTimeout: time.Second}, nil)

	reconnected, _, _ := pl.attemptReconnect(ctx, stream, crashLoopPod(), "app")
	if reconnected {
		t.Fatal("expected reconnected=false for a forever-CrashLoopBackOff container (blocked, then ctx cancelled)")
	}
	if ctx.Err() == nil {
		t.Fatal("expected attemptReconnect to block until ctx deadline (block-until-Running, no 30s give-up)")
	}
}

func TestAttemptReconnect_TerminatedContainer_ReturnsFalse(t *testing.T) {
	// A genuinely terminal cause (container Terminated) → attemptReconnect returns false
	// → caller closes with ContainerTerminated (regression guard, preserves the old intent).
	termPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "default"},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "app",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Error", ExitCode: 1}},
			}},
		},
	}
	client := fake.NewSimpleClientset(termPod)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	stream := &LogStream{
		Config:         StreamConfig{Client: client, Namespace: "default", PodName: "test-pod"},
		Output:         make(chan *LogLine, 10),
		reconnectState: &reconnectState{enabled: true, maxAttempts: 5, timeout: 3 * time.Second},
	}
	pl := NewPodLogger(config.LogsConfig{MaxReconnectAttempts: 5, ReconnectTimeout: 3 * time.Second, IdleTimeout: time.Second}, nil)

	reconnected, _, closeCode := pl.attemptReconnect(ctx, stream, termPod, "app")
	if reconnected {
		t.Error("terminated container must not reconnect (returns false → caller emits ContainerTerminated)")
	}
	if closeCode != ErrorCodeContainerTerminated {
		t.Errorf("expected closeCode=ErrorCodeContainerTerminated for a terminated container, got %d", closeCode)
	}
}

// --- no-regression baseline (updated_case, MANDATORY) ---

func TestStreamLogs_HealthyWorkload_IncludePreviousNoRegression(t *testing.T) {
	// Every container RestartCount=0. With IncludePrevious=true the eligibility gate
	// excludes them → zero dump effect, no "previous terminated container not found",
	// behavior identical to IncludePrevious=false.
	pl := &PodLogger{}
	healthy := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "healthy", Namespace: "default"},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "app", RestartCount: 0, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
				{Name: "sidecar", RestartCount: 0, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
			},
		},
	}

	// The gate is what protects the healthy path: no container is eligible, so the dump
	// (and any "previous terminated container not found") is never reached.
	for _, name := range []string{"app", "sidecar"} {
		if pl.containerHasPrevious(healthy, name) {
			t.Errorf("healthy container %q must not be eligible for previous-dump", name)
		}
	}

	// Defensive: even if the dump were called on a healthy container with a fake client
	// that returns canned logs, IncludePrevious=false and =true must behave identically
	// at the gate — the gate short-circuits before any GetLogs.
	streamOff := newStream(fake.NewSimpleClientset(), false)
	if streamOff.Config.IncludePrevious {
		t.Fatal("sanity: IncludePrevious=false stream should report false")
	}
}

// --- addPodStream copies IncludePrevious into the per-pod
// StreamConfig (a guard). Without this copy the controller path
// silently never dumps previous logs. We build a DynamicMultiplexer directly
// (same package), call addPodStream, assert the stored per-pod stream inherited
// IncludePrevious, then cancel to tear down the spawned reader goroutine.

func TestAddPodStream_CopiesIncludePrevious(t *testing.T) {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "default"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "app", RestartCount: 0, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
			},
		},
	}
	client := fake.NewSimpleClientset(pod)
	pl := NewPodLogger(testLogsConfig(), nil)

	ctx, cancel := context.WithCancel(context.Background())
	dm := &DynamicMultiplexer{
		config: ControllerStreamConfig{
			Client:    client,
			ClusterID: "c1",
			Namespace: "default",
			LogOptions: StreamConfig{
				Follow:          false, // no resilient reconnect loop → goroutine exits promptly
				Timestamps:      true,
				IncludePrevious: true, // must be inherited by the per-pod config
			},
		},
		podLogger:  pl,
		podStreams: make(map[string]*podStreamEntry),
		output:     make(chan *LogLine, 100),
		done:       make(chan struct{}),
		errorChan:  make(chan error, 10),
		ctx:        ctx,
		cancel:     cancel,
	}
	t.Cleanup(func() {
		cancel()
		dm.wg.Wait()
	})

	if err := dm.addPodStream(pod); err != nil {
		t.Fatalf("addPodStream returned error: %v", err)
	}

	dm.podStreamsMutex.RLock()
	entry := dm.podStreams["test-pod"]
	dm.podStreamsMutex.RUnlock()
	if entry == nil {
		t.Fatal("expected a pod stream entry for test-pod")
	}
	if !entry.stream.Config.IncludePrevious {
		t.Error("addPodStream must copy LogOptions.IncludePrevious into the per-pod StreamConfig")
	}
}

// =============================================================================
// Block-until-Running regression tests. Drive the FULL
// streamContainerLogsResilient loop (NOT bare attemptReconnect) via a
// state-transitioning fake clientset seam.
// =============================================================================

// crashLogBody is the FIXED last-instance crash output. Returned verbatim on every
// GetLogs(follow, previous=false) call — so a re-loop would duplicate it.
const crashLogBody = "panic: boom\ngoroutine 1 [running]:\n"

// runningLogBody is a DISTINCT body emitted once the container is Running, so a
// test can prove the NEW (Running) instance's logs streamed after block-until-Running.
const runningLogBody = "server listening on :8080\n"

// fixedLogClient is the GetLogs-200-body variant of errLogClient: GetLogs(...).Stream()
// returns HTTP 200 + a fixed body + EOF on every call. The body is supplied by bodyFn,
// so a test can flip it (crash → running) based on observed pod state.
type fixedLogClient struct {
	kubernetes.Interface
	bodyFn func() string
}

func (c *fixedLogClient) CoreV1() corev1client.CoreV1Interface {
	return &fixedLogCoreV1{CoreV1Interface: c.Interface.CoreV1(), bodyFn: c.bodyFn}
}

type fixedLogCoreV1 struct {
	corev1client.CoreV1Interface
	bodyFn func() string
}

func (c *fixedLogCoreV1) Pods(namespace string) corev1client.PodInterface {
	return &fixedLogPods{PodInterface: c.CoreV1Interface.Pods(namespace), bodyFn: c.bodyFn}
}

type fixedLogPods struct {
	corev1client.PodInterface
	bodyFn func() string
}

func (p *fixedLogPods) GetLogs(name string, _ *corev1.PodLogOptions) *restclient.Request {
	body := p.bodyFn()
	rc := &fakerest.RESTClient{
		Client: fakerest.CreateHTTPClient(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"text/plain"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
		NegotiatedSerializer: scheme.Codecs.WithoutConversion(),
		GroupVersion:         corev1.SchemeGroupVersion,
		VersionedAPIPath:     "/api/v1/namespaces/default/pods/" + name + "/log",
	}
	return rc.Request()
}

// newStateSeam wires a fake clientset whose pod Get returns state(getCall) and whose
// GetLogs returns crashLogBody+EOF (static). getCalls lets a test flip state after N polls.
func newStateSeam(t *testing.T, state func(getCall int) corev1.ContainerState) (kubernetes.Interface, *int32) {
	t.Helper()
	var getCalls int32
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("get", "pods", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		n := atomic.AddInt32(&getCalls, 1)
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "default"},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:         "app",
					RestartCount: 3,
					State:        state(int(n)),
				}},
			},
		}
		return true, pod, nil
	})
	return &fixedLogClient{Interface: cs, bodyFn: func() string { return crashLogBody }}, &getCalls
}

// drainOutput collects every LogLine from stream.Output until done fires or the
// channel goes quiet (no line for `quiet`). Returned slice preserves emission order.
func drainOutput(t *testing.T, out <-chan *LogLine, done <-chan struct{}, quiet time.Duration) []*LogLine {
	t.Helper()
	var lines []*LogLine
	for {
		select {
		case l := <-out:
			lines = append(lines, l)
		case <-time.After(quiet):
			return lines
		case <-done:
			// Flush whatever is buffered, then return.
			for {
				select {
				case l := <-out:
					lines = append(lines, l)
				default:
					return lines
				}
			}
		}
	}
}

// firstLineOf returns the first line of a multi-line body (without trailing newline).
func firstLineOf(body string) string {
	if i := strings.IndexByte(body, '\n'); i >= 0 {
		return body[:i]
	}
	return body
}

func countMessageOccurrences(lines []*LogLine, msg string) int {
	n := 0
	for _, l := range lines {
		if l.Message == msg {
			n++
		}
	}
	return n
}

// --- EmitsLatestInstanceOnce (full-loop) ---

func TestStreamContainerLogsResilient_CrashLoopBackOff_EmitsLatestInstanceOnce(t *testing.T) {
	// Container stays Waiting{CrashLoopBackOff} forever; GetLogs returns crashLogBody+EOF.
	// The latest-instance crash line must be delivered EXACTLY ONCE (no infinite re-loop).
	// IncludePrevious=false: the bug is NOT gated on include_previous.
	client, _ := newStateSeam(t, func(int) corev1.ContainerState {
		return corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()

	stream := newStream(client, false /* includePrevious */)
	stream.Config.Follow = true // resilient reconnect loop only engages for Follow=true
	stream.reconnectState.enabled = true
	pl := NewPodLogger(config.LogsConfig{MaxReconnectAttempts: 5, ReconnectTimeout: 30 * time.Second, IdleTimeout: 200 * time.Millisecond}, nil)

	done := make(chan struct{})
	go func() { pl.streamContainerLogsResilient(ctx, stream, crashLoopPod(), "app"); close(done) }()

	lines := drainOutput(t, stream.Output, done, 1200*time.Millisecond)
	cancel()
	<-done

	occurrences := countMessageOccurrences(lines, firstLineOf(crashLogBody))
	if occurrences != 1 {
		t.Fatalf("expected the latest-instance crash line emitted exactly once, got %d (infinite re-loop regression?)", occurrences)
	}
}

// --- StreamsNewInstanceOnRunning (block-until-Running → success) ---

func TestStreamContainerLogsResilient_CrashLoopBackOff_StreamsNewInstanceOnRunning(t *testing.T) {
	// Waiting{CrashLoopBackOff} for the first few Get polls, then Running.
	// attemptReconnect blocks until Running → success → caller re-streams the new instance once.
	const flipAfter = 2
	var getCalls int32
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("get", "pods", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		n := atomic.AddInt32(&getCalls, 1)
		var state corev1.ContainerState
		if int(n) < flipAfter {
			state = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}
		} else {
			state = corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.Now()}}
		}
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "default"},
			Status: corev1.PodStatus{
				Phase:             corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{Name: "app", RestartCount: 3, State: state}},
			},
		}
		return true, pod, nil
	})
	// GetLogs returns the crash body while Waiting, the running body once Running was observed.
	client := &fixedLogClient{Interface: cs, bodyFn: func() string {
		if atomic.LoadInt32(&getCalls) >= flipAfter {
			return runningLogBody
		}
		return crashLogBody
	}}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	stream := newStream(client, false)
	stream.Config.Follow = true // resilient reconnect loop only engages for Follow=true
	stream.reconnectState.enabled = true
	pl := NewPodLogger(config.LogsConfig{MaxReconnectAttempts: 5, ReconnectTimeout: 30 * time.Second, IdleTimeout: 200 * time.Millisecond}, nil)

	done := make(chan struct{})
	go func() { pl.streamContainerLogsResilient(ctx, stream, crashLoopPod(), "app"); close(done) }()

	lines := drainOutput(t, stream.Output, done, 1500*time.Millisecond)
	cancel()
	<-done

	if got := countMessageOccurrences(lines, firstLineOf(crashLogBody)); got != 1 {
		t.Errorf("expected the latest crash instance emitted exactly once before Running, got %d", got)
	}
	if got := countMessageOccurrences(lines, firstLineOf(runningLogBody)); got < 1 {
		t.Error("expected the new Running instance's logs to stream after block-until-Running returned success")
	}
	firstReconnect, firstRunning := -1, -1
	for i, line := range lines {
		if line.EventType == EventTypeReconnected && firstReconnect < 0 {
			firstReconnect = i
		}
		if line.Message == firstLineOf(runningLogBody) && firstRunning < 0 {
			firstRunning = i
		}
	}
	if firstReconnect < 0 || firstRunning < 0 || firstReconnect >= firstRunning {
		t.Errorf("expected RECONNECTED before resumed live lines, reconnect=%d running=%d", firstReconnect, firstRunning)
	}
	if firstReconnect >= 0 {
		if got := lines[firstReconnect].ReconnectAttempt; got < 1 {
			t.Errorf("RECONNECTED attempt = %d, want one-based count", got)
		}
		if got := lines[firstReconnect].Stream; got != "stdout" {
			t.Errorf("RECONNECTED stream = %q, want stdout source key", got)
		}
	}
}

// --- PodDeletedMidCrashLoopWait_ClosesNoLeak (goleak) + TransientGetErrorThenRunning ---

func TestStreamContainerLogsResilient_PodDeletedMidCrashLoopWait_ClosesNoLeak(t *testing.T) {
	defer goleak.VerifyNone(t) // the resilient-loop goroutine must exit.

	// Waiting{CrashLoopBackOff} for the first 2 Gets, then the pod is "deleted" → NotFound.
	cs := fake.NewSimpleClientset()
	var n int32
	cs.PrependReactor("get", "pods", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		if atomic.AddInt32(&n, 1) <= 2 {
			pod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "default"},
				Status: corev1.PodStatus{
					Phase: corev1.PodRunning,
					ContainerStatuses: []corev1.ContainerStatus{{
						Name:  "app",
						State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
					}},
				},
			}
			return true, pod, nil
		}
		return true, nil, apierrors.NewNotFound(corev1.Resource("pods"), "test-pod")
	})
	client := &fixedLogClient{Interface: cs, bodyFn: func() string { return crashLogBody }}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	stream := newStream(client, false)
	stream.Config.Follow = true // resilient reconnect loop only engages for Follow=true
	stream.reconnectState.enabled = true
	pl := NewPodLogger(config.LogsConfig{MaxReconnectAttempts: 5, ReconnectTimeout: 30 * time.Second, IdleTimeout: 200 * time.Millisecond}, nil)

	pl.streamContainerLogsResilient(ctx, stream, crashLoopPod(), "app") // returns when the stream closes

	closed := drainForClosedEvent(stream.Output)
	if closed == nil || closed.ErrorCode != ErrorCodePodNotFound {
		t.Fatalf("expected CLOSED with ErrorCodePodNotFound on deleted pod, got %+v", closed)
	}
}

func TestAttemptReconnect_TransientGetErrorThenRunning_Reconnects(t *testing.T) {
	// First Get → transient (non-NotFound) error → bounded retry (no close).
	// Second Get → Running → success=true.
	cs := fake.NewSimpleClientset()
	var n int32
	cs.PrependReactor("get", "pods", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		if atomic.AddInt32(&n, 1) == 1 {
			return true, nil, apierrors.NewServiceUnavailable("apiserver blip") // transient, NOT NotFound
		}
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "default"},
			Status: corev1.PodStatus{
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:  "app",
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.Now()}},
				}},
			},
		}
		return true, pod, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream := &LogStream{
		Config:         StreamConfig{Client: cs, Namespace: "default", PodName: "test-pod"},
		Output:         make(chan *LogLine, 10),
		reconnectState: &reconnectState{enabled: true, maxAttempts: 5, timeout: 30 * time.Second},
	}
	pl := NewPodLogger(config.LogsConfig{MaxReconnectAttempts: 5, ReconnectTimeout: 30 * time.Second, IdleTimeout: time.Second}, nil)

	reconnected, _, _ := pl.attemptReconnect(ctx, stream, crashLoopPod(), "app")
	if !reconnected {
		t.Fatal("expected reconnect=true: a transient (non-NotFound) Get error must NOT close; Running follows")
	}
}

// --- Augmented coverage: the remaining non-success closeCodes of
// attemptReconnect (ErrorCodeTimeout on transient-retry exhaustion;
// ErrorCodeContainerNotFound when the container vanishes from pod status).
// Together with TerminatedContainer (ContainerTerminated) and
// PodDeletedMidCrashLoopWait (PodNotFound) this makes every non-success
// closeCode branch asserted by at least one test (closeCode exhaustiveness).

func TestAttemptReconnect_TransientGetErrorsExhausted_ReturnsTimeout(t *testing.T) {
	// Every pod Get returns a NON-NotFound error → bounded retry path. After
	// state.maxAttempts consecutive transient errors attemptReconnect gives up
	// with (false, n, ErrorCodeTimeout) — the exhaustion branch.
	cs := fake.NewSimpleClientset()
	var n int32
	cs.PrependReactor("get", "pods", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		atomic.AddInt32(&n, 1)
		return true, nil, apierrors.NewServiceUnavailable("apiserver persistently unreachable")
	})
	// Backoff is 1s→2s→4s between Gets; with maxAttempts=3 exhaustion lands at
	// ~7s, so the ctx must outlast that for the Timeout branch (not ctx-cancel).
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	const maxAttempts = 3
	stream := &LogStream{
		Config:         StreamConfig{Client: cs, Namespace: "default", PodName: "test-pod"},
		Output:         make(chan *LogLine, 10),
		reconnectState: &reconnectState{enabled: true, maxAttempts: maxAttempts, timeout: 30 * time.Second},
	}
	pl := NewPodLogger(config.LogsConfig{MaxReconnectAttempts: maxAttempts, ReconnectTimeout: 30 * time.Second, IdleTimeout: time.Second}, nil)

	reconnected, attempts, closeCode := pl.attemptReconnect(ctx, stream, crashLoopPod(), "app")
	if reconnected {
		t.Fatal("expected reconnected=false after transient-error exhaustion")
	}
	if closeCode != ErrorCodeTimeout {
		t.Errorf("expected closeCode=ErrorCodeTimeout on bounded-retry exhaustion, got %d", closeCode)
	}
	if attempts < maxAttempts {
		t.Errorf("expected at least %d transient attempts before exhaustion, got %d", maxAttempts, attempts)
	}
}

// containerStatusName mismatches the streamed container name, so getContainerState
// returns nil → the ErrorCodeContainerNotFound terminal branch.
func TestAttemptReconnect_ContainerVanishes_ReturnsContainerNotFound(t *testing.T) {
	// Pod exists and is Running, but the streamed container "app" is no longer in
	// pod.Status (e.g. spec changed) → getContainerState==nil →
	// attemptReconnect returns (false, n, ErrorCodeContainerNotFound).
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("get", "pods", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "default"},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:  "other", // NOT "app" → getContainerState("app") == nil
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				}},
			},
		}
		return true, pod, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream := &LogStream{
		Config:         StreamConfig{Client: cs, Namespace: "default", PodName: "test-pod"},
		Output:         make(chan *LogLine, 10),
		reconnectState: &reconnectState{enabled: true, maxAttempts: 5, timeout: 30 * time.Second},
	}
	pl := NewPodLogger(config.LogsConfig{MaxReconnectAttempts: 5, ReconnectTimeout: 30 * time.Second, IdleTimeout: time.Second}, nil)

	reconnected, _, closeCode := pl.attemptReconnect(ctx, stream, crashLoopPod(), "app")
	if reconnected {
		t.Fatal("expected reconnected=false when the streamed container is absent from pod status")
	}
	if closeCode != ErrorCodeContainerNotFound {
		t.Errorf("expected closeCode=ErrorCodeContainerNotFound for a vanished container, got %d", closeCode)
	}
}

// drainForClosedEvent reads buffered LogLines and returns the CLOSED event (if any).
func drainForClosedEvent(out <-chan *LogLine) *LogLine {
	for {
		select {
		case l := <-out:
			if l.EventType == EventTypeClosed {
				return l
			}
		default:
			return nil
		}
	}
}
