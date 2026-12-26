// fake_kubelet_test.go - a kubelet for tests that applies the log options.
//
// client-go's fake clientset answers every GetLogs with "fake logs" and looks
// at no option, so a test on it cannot tell a request that loses lines from one
// that does not. This one keeps the runs of every container and answers as the
// real kubelet does:
//   - which run is read depends on the container's state: a waiting container
//     answers with its last terminated run, previous=true with the run before
//   - tailLines is counted over the raw lines first, then since is applied
//   - sinceTime travels with a precision of one second
//   - sinceTime together with sinceSeconds is refused (422)
//   - a pod without a node answers 204 with no body
//   - a followed log ends (EOF) when its run ends
//   - a long line is stored in chunks; only its first chunk carries the time
package logs

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/kubernetes/scheme"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	restclient "k8s.io/client-go/rest"
	fakerest "k8s.io/client-go/rest/fake"
)

// logEpoch is the time of second 0 of every test log (see at).
var logEpoch = time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

// at is a moment of a test log: a whole second and a number of nanoseconds.
func at(second, nano int) time.Time {
	return logEpoch.Add(time.Duration(second)*time.Second + time.Duration(nano))
}

// rawLine is one record of the log file: a line, or a chunk of a long one.
type rawLine struct {
	at      time.Time
	text    string
	partial bool // more chunks of the same line follow
}

// fakeRun is one run of a container: its log and whether it has ended.
type fakeRun struct {
	id    string
	lines []rawLine
	ended bool
	gone  bool // the runtime has removed it, though the status still names it
}

type fakeKubelet struct {
	kubernetes.Interface
	t *testing.T

	mu       sync.Mutex
	changed  chan struct{} // closed and replaced on every change
	runs     map[string]*fakeRun
	broken   int    // bumped by breakConnections: older bodies end with an error
	tornTail string // what a broken body delivers before its end
	tornWith error  // and how it ends
	refusals []int  // statuses of the next opens
	podGets  int    // requests of a pod, the test's own not counted
	requests []corev1.PodLogOptions

	refusalText string
	noFollow    string // what the kubelet says instead of following a log
	now         func() time.Time
	nextRun     int

	opensHeld, podsHeld hold
	arrived             int // log requests, the held ones included
}

// hold makes requests wait until it is closed; nil lets them pass.
type hold chan struct{}

func (h hold) wait(ctx context.Context) {
	if h != nil {
		select {
		case <-h:
		case <-ctx.Done():
		}
	}
}

// store is the API server without the fake's delays: the test's own access.
func (k *fakeKubelet) store() corev1client.PodInterface { return k.Interface.CoreV1().Pods("ns") }

// holdOpens makes log requests wait until the returned function is called.
func (k *fakeKubelet) holdOpens() (release func()) { return k.holdRequests(&k.opensHeld) }

// holdPods does the same for the requests of a pod.
func (k *fakeKubelet) holdPods() (release func()) { return k.holdRequests(&k.podsHeld) }

func (k *fakeKubelet) holdRequests(which *hold) (release func()) {
	held := make(hold)
	k.change(func() { *which = held })
	return func() { close(held) }
}

// waitQuiet waits until no log request has arrived for a while.
func (k *fakeKubelet) waitQuiet() {
	for seen := -1; seen != len(k.sentRequests()); time.Sleep(60 * time.Millisecond) {
		seen = len(k.sentRequests())
	}
}

func newFakeKubelet(t *testing.T, pods ...*corev1.Pod) *fakeKubelet {
	t.Helper()
	k := &fakeKubelet{
		Interface: fake.NewSimpleClientset(),
		t:         t,
		changed:   make(chan struct{}),
		runs:      map[string]*fakeRun{},
		now:       time.Now,
	}
	for _, pod := range pods {
		k.createPod(pod)
	}
	return k
}

// logPod is a scheduled pod of namespace "ns" with the given containers.
func logPod(name, uid string, containers ...string) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "ns", UID: types.UID(uid), Labels: map[string]string{"app": "web"},
		},
		Spec:   corev1.PodSpec{NodeName: "node-1", RestartPolicy: corev1.RestartPolicyAlways},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	for _, c := range containers {
		pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: c})
	}
	return pod
}

func (k *fakeKubelet) createPod(pod *corev1.Pod) {
	k.t.Helper()
	if _, err := k.store().Create(context.Background(), pod, metav1.CreateOptions{}); err != nil {
		k.t.Fatalf("create pod: %v", err)
	}
}

func (k *fakeKubelet) deletePod(name string) {
	k.t.Helper()
	if err := k.store().Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil {
		k.t.Fatalf("delete pod: %v", err)
	}
}

// updatePod changes the pod as the API server keeps it.
func (k *fakeKubelet) updatePod(name string, change func(*corev1.Pod)) {
	k.t.Helper()
	pod, err := k.store().Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		k.t.Fatalf("get pod: %v", err)
	}
	pod = pod.DeepCopy()
	change(pod)
	if _, err := k.store().Update(context.Background(), pod, metav1.UpdateOptions{}); err != nil {
		k.t.Fatalf("update pod: %v", err)
	}
}

// fakeContainerStatus is the container's status, created when the pod has none.
func fakeContainerStatus(pod *corev1.Pod, container string) *corev1.ContainerStatus {
	for _, statuses := range [][]corev1.ContainerStatus{
		pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses, pod.Status.EphemeralContainerStatuses,
	} {
		for i := range statuses {
			if statuses[i].Name == container {
				return &statuses[i]
			}
		}
	}
	list := &pod.Status.ContainerStatuses
	for _, c := range pod.Spec.InitContainers {
		if c.Name == container {
			list = &pod.Status.InitContainerStatuses
		}
	}
	for _, c := range pod.Spec.EphemeralContainers {
		if c.Name == container {
			list = &pod.Status.EphemeralContainerStatuses
		}
	}
	*list = append(*list, corev1.ContainerStatus{Name: container})
	return &(*list)[len(*list)-1]
}

// runningPod is logPod with its container "app" already running, for a pod that
// has to appear with all of it at once.
func (k *fakeKubelet) runningPod(name, uid string) (*corev1.Pod, *fakeRun) {
	pod, run := logPod(name, uid, "app"), &fakeRun{id: "containerd://" + uid}
	k.change(func() { k.runs[run.id] = run })
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name: "app", ContainerID: run.id, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
	}}
	return pod, run
}

// start begins a new run of the container; the ended one becomes the previous.
func (k *fakeKubelet) start(podName, container string) *fakeRun {
	k.t.Helper()
	k.mu.Lock()
	k.nextRun++
	run := &fakeRun{id: fmt.Sprintf("containerd://run-%d", k.nextRun)}
	k.runs[run.id] = run
	k.mu.Unlock()
	k.updatePod(podName, func(pod *corev1.Pod) {
		status := fakeContainerStatus(pod, container)
		if status.State.Terminated != nil {
			status.LastTerminationState = status.State
		}
		if status.ContainerID != "" {
			status.RestartCount++
		}
		status.ContainerID = run.id
		status.State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	})
	return run
}

// exit ends the container's run: the log first, then the status, as a real
// kubelet does (the API server learns of the end after the log has ended).
func (k *fakeKubelet) exit(podName, container string, code int32) {
	k.t.Helper()
	k.updatePod(podName, func(pod *corev1.Pod) {
		status := fakeContainerStatus(pod, container)
		k.change(func() { k.runs[status.ContainerID].ended = true })
		status.State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			ExitCode: code, ContainerID: status.ContainerID,
		}}
	})
}

// backOff puts an ended container into CrashLoopBackOff.
func (k *fakeKubelet) backOff(podName, container string) {
	k.t.Helper()
	k.updatePod(podName, func(pod *corev1.Pod) {
		status := fakeContainerStatus(pod, container)
		status.LastTerminationState = status.State
		status.State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}
	})
}

func (k *fakeKubelet) change(apply func()) {
	k.mu.Lock()
	defer k.mu.Unlock()
	apply()
	close(k.changed)
	k.changed = make(chan struct{})
}

func (k *fakeKubelet) write(run *fakeRun, when time.Time, text string) {
	k.change(func() { run.lines = append(run.lines, rawLine{at: when, text: text}) })
}

// writeChunks writes one long line the way a runtime stores it: in chunks.
func (k *fakeKubelet) writeChunks(run *fakeRun, when time.Time, chunks ...string) {
	k.change(func() {
		for i, chunk := range chunks {
			run.lines = append(run.lines, rawLine{at: when, text: chunk, partial: i < len(chunks)-1})
		}
	})
}

// rotate drops the first n records: the kubelet reads only the newest file.
func (k *fakeKubelet) rotate(run *fakeRun, n int) {
	k.change(func() { run.lines = run.lines[n:] })
}

// breakConnections cuts every open log, tail being what still gets through.
func (k *fakeKubelet) breakConnections(tail string) {
	k.change(func() { k.broken++; k.tornTail, k.tornWith = tail, io.ErrUnexpectedEOF })
}

// cutConnections does the same with a clean end: the API server ends its answer
// like that when it has lost the kubelet.
func (k *fakeKubelet) cutConnections(tail string) {
	k.change(func() { k.broken++; k.tornTail, k.tornWith = tail, io.EOF })
}

// refuse answers the next opens with these HTTP statuses and a text. With 200
// that is a kubelet that has lost the container's files.
func (k *fakeKubelet) refuse(statuses ...int) { k.refuseWith("refused by the test", statuses...) }

func (k *fakeKubelet) refuseWith(text string, statuses ...int) {
	k.change(func() { k.refusals, k.refusalText = append(k.refusals, statuses...), text })
}

func (k *fakeKubelet) sentRequests() []corev1.PodLogOptions {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]corev1.PodLogOptions(nil), k.requests...)
}

// waitRequests waits until n log requests have arrived; a held one counts.
func (k *fakeKubelet) waitRequests(n int) {
	k.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		k.mu.Lock()
		arrived := k.arrived
		k.mu.Unlock()
		if arrived >= n {
			return
		}
		if time.Now().After(deadline) {
			k.t.Fatalf("got %d log requests, want %d", arrived, n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// answer is the kubelet's reply to one log request.
func (k *fakeKubelet) answer(ctx context.Context, podName string, opts *corev1.PodLogOptions) (int, io.ReadCloser) {
	k.mu.Lock()
	k.arrived++
	held := k.opensHeld
	k.mu.Unlock()
	held.wait(ctx)
	k.mu.Lock()
	k.requests = append(k.requests, *opts.DeepCopy())
	if len(k.refusals) > 0 {
		status := k.refusals[0]
		k.refusals = k.refusals[1:]
		text := k.refusalText
		k.mu.Unlock()
		return status, plainBody(text)
	}
	k.mu.Unlock()
	if opts.SinceTime != nil && opts.SinceSeconds != nil {
		return http.StatusUnprocessableEntity, plainBody("at most one of `sinceTime` or `sinceSeconds` may be specified")
	}
	pod, err := k.store().Get(ctx, podName, metav1.GetOptions{})
	if err != nil {
		return http.StatusNotFound, plainBody(fmt.Sprintf("pods %q not found", podName))
	}
	if pod.Spec.NodeName == "" {
		return http.StatusNoContent, plainBody("")
	}
	id, err := kubeletRun(pod, opts.Container, opts.Previous)
	if err != nil {
		return http.StatusBadRequest, plainBody(err.Error())
	}
	k.mu.Lock()
	gone := k.runs[id].gone
	k.mu.Unlock()
	if gone {
		return http.StatusOK, plainBody("unable to retrieve container logs for containerd://" + id)
	}
	reader, writer := io.Pipe()
	go k.serve(ctx, writer, id, opts)
	return http.StatusOK, reader
}

// kubeletRun follows validateContainerLogStatus of the kubelet.
func kubeletRun(pod *corev1.Pod, container string, previous bool) (string, error) {
	var status *corev1.ContainerStatus
	for _, statuses := range [][]corev1.ContainerStatus{
		pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses, pod.Status.EphemeralContainerStatuses,
	} {
		for i := range statuses {
			if statuses[i].Name == container {
				status = &statuses[i]
			}
		}
	}
	if status == nil {
		return "", fmt.Errorf("container %q in pod %q is not available", container, pod.Name)
	}
	last := status.LastTerminationState.Terminated
	switch {
	case previous:
		if last == nil {
			return "", fmt.Errorf("previous terminated container %q in pod %q not found", container, pod.Name)
		}
		return last.ContainerID, nil
	case status.State.Running != nil:
		return status.ContainerID, nil
	case status.State.Terminated != nil:
		return status.State.Terminated.ContainerID, nil
	case last != nil:
		return last.ContainerID, nil
	default:
		return "", fmt.Errorf("container %q in pod %q is waiting to start: ContainerCreating", container, pod.Name)
	}
}

// serve writes the log of one run with the options applied.
func (k *fakeKubelet) serve(ctx context.Context, out *io.PipeWriter, id string, opts *corev1.PodLogOptions) {
	defer context.AfterFunc(ctx, func() { _ = out.CloseWithError(ctx.Err()) })()
	k.mu.Lock()
	run, broken := k.runs[id], k.broken
	next := 0
	if opts.TailLines != nil {
		next = max(0, len(run.lines)-int(*opts.TailLines))
	}
	var since time.Time
	if opts.SinceSeconds != nil {
		since = k.now().Add(-time.Duration(*opts.SinceSeconds) * time.Second)
	}
	if opts.SinceTime != nil {
		since = opts.SinceTime.Truncate(time.Second)
	}
	newLine := true
	for {
		var text strings.Builder
		for ; next < len(run.lines); next++ {
			line := run.lines[next]
			if !line.at.Before(since) {
				if newLine && opts.Timestamps {
					text.WriteString(line.at.Format("2006-01-02T15:04:05.000000000Z07:00") + " ")
				}
				text.WriteString(line.text)
				if !line.partial {
					text.WriteByte('\n')
				}
			}
			newLine = !line.partial
		}
		torn, ended, changed := k.broken != broken, run.ended || !opts.Follow, k.changed
		tail, end, noFollow := k.tornTail, k.tornWith, k.noFollow
		k.mu.Unlock()

		if torn {
			_, _ = io.WriteString(out, tail)
			_ = out.CloseWithError(end)
			return
		}
		if text.Len() > 0 {
			if _, err := io.WriteString(out, text.String()); err != nil {
				return
			}
		}
		if ended || noFollow != "" {
			if !ended {
				_, _ = io.WriteString(out, noFollow)
			}
			_ = out.Close()
			return
		}
		select {
		case <-changed:
		case <-ctx.Done():
			_ = out.CloseWithError(ctx.Err())
			return
		}
		k.mu.Lock()
		next = min(next, len(run.lines)) // rotated under the reader
	}
}

func plainBody(text string) io.ReadCloser { return io.NopCloser(strings.NewReader(text)) }

func (k *fakeKubelet) CoreV1() corev1client.CoreV1Interface {
	return &kubeletCoreV1{CoreV1Interface: k.Interface.CoreV1(), kubelet: k}
}

type kubeletCoreV1 struct {
	corev1client.CoreV1Interface
	kubelet *fakeKubelet
}

func (c *kubeletCoreV1) Pods(namespace string) corev1client.PodInterface {
	return &kubeletPods{PodInterface: c.CoreV1Interface.Pods(namespace), kubelet: c.kubelet}
}

type kubeletPods struct {
	corev1client.PodInterface
	kubelet *fakeKubelet
}

func (p *kubeletPods) Get(ctx context.Context, name string, opts metav1.GetOptions) (*corev1.Pod, error) {
	p.kubelet.mu.Lock()
	p.kubelet.podGets++
	held := p.kubelet.podsHeld
	p.kubelet.mu.Unlock()
	held.wait(ctx)
	return p.PodInterface.Get(ctx, name, opts)
}

func (p *kubeletPods) GetLogs(name string, opts *corev1.PodLogOptions) *restclient.Request {
	rc := &fakerest.RESTClient{
		Client: fakerest.CreateHTTPClient(func(request *http.Request) (*http.Response, error) {
			status, body := p.kubelet.answer(request.Context(), name, opts)
			return &http.Response{
				StatusCode: status,
				Header:     http.Header{"Content-Type": []string{"text/plain"}},
				Body:       body,
			}, nil
		}),
		NegotiatedSerializer: scheme.Codecs.WithoutConversion(),
		GroupVersion:         corev1.SchemeGroupVersion,
		VersionedAPIPath:     "/api/v1/namespaces/ns/pods/" + name + "/log",
	}
	return rc.Request()
}

// readFakeLog reads a log request of the fake kubelet to its end.
func readFakeLog(t *testing.T, k *fakeKubelet, opts corev1.PodLogOptions) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	body, err := k.CoreV1().Pods("ns").GetLogs("web-1", &opts).Stream(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = body.Close() }()
	text, err := io.ReadAll(body)
	return string(text), err
}

func TestFakeKubeletAppliesTheOptions(t *testing.T) {
	tail := func(n int64) *int64 { return &n }
	since := func(when time.Time) *metav1.Time { value := metav1.NewTime(when); return &value }

	k := newFakeKubelet(t, logPod("web-1", "a", "app"))
	first := k.start("web-1", "app")
	k.write(first, at(0, 1), "a0")
	k.exit("web-1", "app", 1)
	second := k.start("web-1", "app")
	for i := range 4 {
		k.write(second, at(1+i, 500), fmt.Sprintf("b%d", i))
	}
	k.writeChunks(second, at(9, 0), "long-", "line")
	k.exit("web-1", "app", 1)

	tests := []struct {
		name string
		opts corev1.PodLogOptions
		want string
	}{
		{"whole run", corev1.PodLogOptions{}, "b0\nb1\nb2\nb3\nlong-line\n"},
		{"previous run", corev1.PodLogOptions{Previous: true}, "a0\n"},
		{"tail counts chunks", corev1.PodLogOptions{TailLines: tail(3)}, "b3\nlong-line\n"},
		{"tail comes before since", corev1.PodLogOptions{TailLines: tail(3), SinceTime: since(at(1, 0))}, "b3\nlong-line\n"},
		{"since is rounded to a second", corev1.PodLogOptions{SinceTime: since(at(4, 900))}, "b3\nlong-line\n"},
		{"follow ends with the run", corev1.PodLogOptions{Follow: true, TailLines: tail(2)}, "long-line\n"},
		{"timestamps", corev1.PodLogOptions{Timestamps: true, TailLines: tail(2)}, "2026-12-25T10:00:09.000000000Z long-line\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			test.opts.Container = "app"
			got, err := readFakeLog(t, k, test.opts)
			if err != nil || got != test.want {
				t.Errorf("got %q (%v), want %q", got, err, test.want)
			}
		})
	}

	t.Run("both since options are refused", func(t *testing.T) {
		if _, err := readFakeLog(t, k, corev1.PodLogOptions{
			Container: "app", SinceTime: since(at(0, 0)), SinceSeconds: tail(5),
		}); err == nil {
			t.Error("the request was accepted")
		}
	})
	t.Run("a waiting container answers with its last run", func(t *testing.T) {
		k.backOff("web-1", "app")
		got, err := readFakeLog(t, k, corev1.PodLogOptions{Container: "app", TailLines: tail(2)})
		if err != nil || got != "long-line\n" {
			t.Errorf("got %q (%v)", got, err)
		}
	})
	t.Run("a pod without a node has no body", func(t *testing.T) {
		k.updatePod("web-1", func(pod *corev1.Pod) { pod.Spec.NodeName = "" })
		got, err := readFakeLog(t, k, corev1.PodLogOptions{Container: "app"})
		if err != nil || got != "" {
			t.Errorf("got %q (%v)", got, err)
		}
	})
}

func TestFakeKubeletBreaksInsideALine(t *testing.T) {
	k := newFakeKubelet(t, logPod("web-1", "a", "app"))
	k.write(k.start("web-1", "app"), at(0, 1), "one")
	go func() {
		k.waitRequests(1)
		time.Sleep(50 * time.Millisecond)
		k.breakConnections("2026-12-25T10:00:01.0000")
	}()
	got, err := readFakeLog(t, k, corev1.PodLogOptions{Container: "app", Follow: true})
	if err == nil || got != "one\n2026-12-25T10:00:01.0000" {
		t.Errorf("got %q, error %v; want a torn tail and an error", got, err)
	}
}
