// container_stream_test.go - reading one container against the fake kubelet:
// what the first open asks for, how reading goes on after a broken connection,
// a restart and a rotation, and when it ends. A test compares the lines the
// client got with the lines the container wrote.
package logs

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	"k8s.io/client-go/kubernetes/fake"

	"vortilis.com/vorpilot/internal/config"
)

func testLogsConfig() config.LogsConfig {
	return config.LogsConfig{
		MaxReconnectAttempts: 5,
		ReconnectTimeout:     30 * time.Second,
		IdleTimeout:          5 * time.Second,
	}
}

// fastLogger waits milliseconds where the real one waits seconds.
func fastLogger(change ...func(*config.LogsConfig)) *PodLogger {
	settings := testLogsConfig()
	for _, apply := range change {
		apply(&settings)
	}
	logger := NewPodLogger(settings, nil)
	logger.retryUnit = 5 * time.Millisecond
	logger.deletedPodRest = 500 * time.Millisecond
	return logger
}

// received collects what a stream sends.
type received struct {
	t     *testing.T
	mu    sync.Mutex
	lines []*LogLine
	done  chan struct{} // closed with the stream's output
}

func collect(t *testing.T, output <-chan *LogLine) *received {
	r := &received{t: t, done: make(chan struct{})}
	go func() {
		defer close(r.done)
		for line := range output {
			r.mu.Lock()
			r.lines = append(r.lines, line)
			r.mu.Unlock()
		}
	}()
	return r
}

func (r *received) all() []*LogLine {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.lines)
}

// messages are the log lines, with a gap shown as "GAP".
func (r *received) messages() []string {
	var messages []string
	for _, line := range r.all() {
		switch line.EventType {
		case EventTypeLog:
			messages = append(messages, line.Message)
		case EventTypeGap:
			messages = append(messages, "GAP")
		}
	}
	return messages
}

func (r *received) count(event EventType) int {
	count := 0
	for _, line := range r.all() {
		if line.EventType == event {
			count++
		}
	}
	return count
}

func (r *received) wait(want ...string) {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !slices.Equal(r.messages(), want) {
		if time.Now().After(deadline) {
			r.t.Fatalf("got lines  %q\nwant lines %q", r.messages(), want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// settled checks the lines after a pause: nothing more may come.
func (r *received) settled(want ...string) {
	r.t.Helper()
	r.wait(want...)
	time.Sleep(100 * time.Millisecond)
	r.wait(want...)
}

// ended waits for the end of the stream and returns its last event.
func (r *received) ended() *LogLine {
	r.t.Helper()
	select {
	case <-r.done:
	case <-time.After(10 * time.Second):
		r.t.Fatalf("the stream did not end; got %q", r.messages())
	}
	lines := r.all()
	if len(lines) == 0 {
		return &LogLine{}
	}
	return lines[len(lines)-1]
}

func (r *received) requireClosed(code ErrorCode) {
	r.t.Helper()
	last := r.ended()
	if last.EventType != EventTypeClosed || last.ErrorCode != code {
		r.t.Fatalf("the stream ended with event %d, code %d (%s); want CLOSED, code %d",
			last.EventType, last.ErrorCode, last.Message, code)
	}
	if n := r.count(EventTypeClosed); n != 1 {
		r.t.Errorf("got %d CLOSED events, want 1", n)
	}
}

// watchPod follows pod web-1 of the fake kubelet.
func watchPod(t *testing.T, k *fakeKubelet, logger *PodLogger, change ...func(*StreamConfig)) *received {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	config := StreamConfig{
		Client: k, ClusterID: "c1", Namespace: "ns", PodName: "web-1", Follow: true, Context: ctx,
	}
	for _, apply := range change {
		apply(&config)
	}
	stream, err := logger.StreamLogs(ctx, config)
	if err != nil {
		cancel()
		t.Fatalf("StreamLogs: %v", err)
	}
	lines := collect(t, stream.Output)
	t.Cleanup(func() {
		cancel()
		<-lines.done
	})
	return lines
}

func appPod() *corev1.Pod { return logPod("web-1", "a", "app") }

func setRestartPolicy(policy corev1.RestartPolicy) func(*corev1.Pod) {
	return func(pod *corev1.Pod) { pod.Spec.RestartPolicy = policy }
}

func withTail(n int64) func(*StreamConfig) { return func(c *StreamConfig) { c.TailLines = n } }

func TestFollowTakesTheTailAndGoesOn(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	for i := range 10 {
		k.write(run, at(i, 0), fmt.Sprintf("old %d", i))
	}
	lines := watchPod(t, k, fastLogger(), withTail(3))
	lines.wait("old 7", "old 8", "old 9")
	k.write(run, at(20, 0), "live")
	lines.settled("old 7", "old 8", "old 9", "live")

	opts := k.sentRequests()[0]
	if !opts.Follow || !opts.Timestamps || opts.TailLines == nil || *opts.TailLines != 3 {
		t.Errorf("the first request was %+v", opts)
	}
	if got := lines.all()[0].Timestamp; !got.Equal(at(7, 0)) {
		t.Errorf("a line has the time %s, want its own", got)
	}
}

// The kubelet refuses the two time options together, and a cursor of the client
// is more exact than its range.
func TestTheClientsCursorWinsOverItsRange(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.write(run, at(0, 0), "before")
	k.write(run, at(10, 0), "after")
	lines := watchPod(t, k, fastLogger(), func(c *StreamConfig) {
		cursor, seconds := at(5, 0), int64(300)
		c.SinceTime, c.SinceSeconds = &cursor, &seconds
	})
	lines.settled("after")
}

func TestABrokenConnectionLosesAndRepeatsNothing(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.write(run, at(0, 1), "one")
	k.write(run, at(0, 2), "same")
	k.write(run, at(0, 2), "same") // two equal lines of one moment are two lines
	lines := watchPod(t, k, fastLogger(), withTail(1000))
	lines.wait("one", "same", "same")

	k.refuse(http.StatusBadGateway, http.StatusBadGateway)
	// It breaks inside a line: the piece is not a line, and the whole one comes.
	k.breakConnections("2026-12-25T10:00:01.000000000Z tw")
	k.write(run, at(1, 0), "two")
	k.write(run, at(2, 0), "three")
	lines.settled("one", "same", "same", "two", "three")

	last := k.sentRequests()[len(k.sentRequests())-1]
	if last.TailLines != nil || last.SinceTime == nil {
		t.Errorf("a reopened log must start at the last line and have no tail: %+v", last)
	}
	if lines.count(EventTypeReconnected) != 1 {
		t.Errorf("got %d RECONNECTED events, want 1", lines.count(EventTypeReconnected))
	}
}

// A clean end proves nothing: the kubelet can be gone while the container writes
// on, or writes its last lines and exits.
func TestALogCutWithACleanEndIsReadOn(t *testing.T) {
	pod := appPod()
	setRestartPolicy(corev1.RestartPolicyNever)(pod)
	k := newFakeKubelet(t, pod)
	run := k.start("web-1", "app")
	k.write(run, at(0, 0), "one")
	lines := watchPod(t, k, fastLogger())
	lines.wait("one")
	k.cutConnections("2026-12-25T10:00:01.000000000Z tw")
	k.write(run, at(1, 0), "two")
	lines.settled("one", "two")

	release := k.holdPods()
	k.cutConnections("")
	k.write(run, at(2, 0), "the last line")
	k.exit("web-1", "app", 1)
	release()
	lines.requireClosed(ErrorCodeContainerTerminated)
	lines.wait("one", "two", "the last line")
}

// stdout and stderr are stamped apart, so the file is out of order by a little.
func TestLinesOutOfOrderSurviveABrokenConnection(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.write(run, at(5, 0), "b")
	k.write(run, at(4, 999_999_000), "a")
	lines := watchPod(t, k, fastLogger())
	lines.wait("b", "a")
	k.breakConnections("")
	k.write(run, at(4, 999_999_500), "late")
	k.write(run, at(6, 0), "next")
	lines.settled("b", "a", "late", "next")
}

// A range or a tail that found nothing must not hide what came after the open.
func TestAnEmptyFirstOpenMissesNothingLater(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	lines := watchPod(t, k, fastLogger(), withTail(1))
	k.waitRequests(1)
	time.Sleep(50 * time.Millisecond) // open for a while: there was nothing
	k.breakConnections("")
	k.write(run, at(1, 0), "one")
	k.write(run, at(2, 0), "two")
	k.write(run, at(3, 0), "three")
	lines.settled("one", "two", "three")
}

func TestASilentLogIsReopenedAtItsLastLine(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.write(run, at(0, 0), "one")
	k.write(run, at(100, 0), "two")
	lines := watchPod(t, k, fastLogger(func(c *config.LogsConfig) { c.IdleTimeout = 30 * time.Millisecond }))
	lines.wait("one", "two")
	k.waitRequests(3)
	k.write(run, at(200, 0), "three")
	lines.settled("one", "two", "three")
}

func TestAnUnfinishedLineWaitsForItsEnd(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.write(run, at(0, 0), "one")
	k.writeChunks(run, at(1, 0), "begin ")
	k.change(func() { run.lines[1].partial = true })
	lines := watchPod(t, k, fastLogger())
	lines.settled("one")
	k.breakConnections("")
	k.writeChunks(run, at(1, 0), "end")
	lines.settled("one", "begin end")
}

func TestARestartIsReadToTheEndAndOn(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.write(run, at(0, 0), "first run")
	lines := watchPod(t, k, fastLogger(), withTail(1000))
	lines.wait("first run")
	k.write(run, at(1, 0), "panic")
	k.exit("web-1", "app", 2)
	k.backOff("web-1", "app")
	lines.settled("first run", "panic")
	k.write(k.start("web-1", "app"), at(5, 0), "second run")
	lines.settled("first run", "panic", "second run")
}

// The connection is down while the container dies and starts again: the end of
// the dead run is read with previous=true.
func TestTheEndOfARunMissedWhileDisconnected(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.write(run, at(0, 0), "alive")
	lines := watchPod(t, k, fastLogger())
	lines.wait("alive")

	release := k.holdOpens()
	k.breakConnections("")
	k.waitRequests(2) // asked for the first run, answered with the second
	k.write(run, at(1, 0), "panic")
	k.exit("web-1", "app", 2)
	k.write(k.start("web-1", "app"), at(5, 0), "again")
	release()
	lines.settled("alive", "panic", "again")
}

func TestARunBetweenTwoLooksIsReadOrSaid(t *testing.T) {
	tests := []struct {
		name     string
		restarts int
		want     []string
	}{
		{"one whole run", 2, []string{"run 0", "run 1", "run 2"}},
		{"two whole runs: the kubelet keeps only the last of them", 3, []string{"run 0", "GAP", "run 2", "run 3"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			k := newFakeKubelet(t, appPod())
			k.write(k.start("web-1", "app"), at(0, 0), "run 0")
			lines := watchPod(t, k, fastLogger())
			lines.wait("run 0")
			k.exit("web-1", "app", 1)
			k.waitQuiet() // read to its end

			release := k.holdPods()
			for i := range test.restarts {
				k.write(k.start("web-1", "app"), at(10*(i+1), 0), fmt.Sprintf("run %d", i+1))
				if i < test.restarts-1 {
					k.exit("web-1", "app", 1)
				}
			}
			release()
			lines.settled(test.want...)
		})
	}
}

func TestARotatedLogIsSaid(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.write(run, at(0, 0), "one")
	lines := watchPod(t, k, fastLogger())
	lines.wait("one")

	release := k.holdOpens()
	k.breakConnections("")
	for i := range 5 {
		k.write(run, at(10+i, 0), fmt.Sprintf("line %d", i))
	}
	k.rotate(run, 4) // the last line shown and what followed it are gone
	release()
	lines.settled("one", "GAP", "line 3", "line 4")
}

func TestAWaitingContainerShowsItsLastRunOnce(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	k.write(k.start("web-1", "app"), at(0, 0), "panic")
	k.exit("web-1", "app", 1)
	k.backOff("web-1", "app")
	lines := watchPod(t, k, fastLogger(), func(c *StreamConfig) { c.IncludePrevious = true })
	lines.settled("panic")
	k.write(k.start("web-1", "app"), at(10, 0), "again")
	lines.settled("panic", "again")
}

func TestThePreviousRunComesFirstAndMarked(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	old := k.start("web-1", "app")
	for i := range 5 {
		k.write(old, at(i, 0), fmt.Sprintf("old %d", i))
	}
	k.exit("web-1", "app", 1)
	current := k.start("web-1", "app")
	for i := range 5 {
		k.write(current, at(10+i, 0), fmt.Sprintf("new %d", i))
	}
	lines := watchPod(t, k, fastLogger(), withTail(2), func(c *StreamConfig) { c.IncludePrevious = true })
	lines.settled("old 3", "old 4", "new 3", "new 4")
	for i, line := range lines.all() {
		if line.EventType != EventTypeLog || line.FromPrevious != (i < 2) {
			t.Errorf("line %q: event %d, from the previous run %v", line.Message, line.EventType, line.FromPrevious)
		}
	}
}

// The runtime has dropped the previous run: ordinary, and not worth a word.
func TestAMissingPreviousRunIsNoError(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	k.write(k.start("web-1", "app"), at(0, 0), "one")
	k.updatePod("web-1", func(pod *corev1.Pod) { pod.Status.ContainerStatuses[0].RestartCount = 3 })
	lines := watchPod(t, k, fastLogger(), func(c *StreamConfig) { c.IncludePrevious = true })
	lines.settled("one")
	if len(lines.all()) != 1 {
		t.Errorf("got %d entries, want only the line", len(lines.all()))
	}
}

func TestAPodIsWaitedForUntilItRuns(t *testing.T) {
	pod := appPod()
	pod.Spec.NodeName, pod.Status.Phase = "", corev1.PodPending
	k := newFakeKubelet(t, pod)
	lines := watchPod(t, k, fastLogger())
	time.Sleep(50 * time.Millisecond)
	if len(lines.all()) != 0 || len(k.sentRequests()) != 0 {
		t.Fatalf("a pod without a node: %d entries, %d log requests", len(lines.all()), len(k.sentRequests()))
	}
	k.updatePod("web-1", func(pod *corev1.Pod) {
		pod.Spec.NodeName, pod.Status.Phase = "node-1", corev1.PodRunning
	})
	k.write(k.start("web-1", "app"), at(0, 0), "hello")
	lines.settled("hello")
}

func TestPodChangedEndsAPause(t *testing.T) {
	pod := appPod()
	pod.Spec.NodeName, pod.Status.Phase = "", corev1.PodPending
	k := newFakeKubelet(t, pod)
	logger := fastLogger()
	logger.retryUnit = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := logger.StreamLogs(ctx, StreamConfig{
		Client: k, ClusterID: "c1", Namespace: "ns", PodName: "web-1", Follow: true, Context: ctx,
	})
	if err != nil {
		t.Fatal(err)
	}
	lines := collect(t, stream.Output)
	time.Sleep(50 * time.Millisecond) // the first look, and into the pause
	k.updatePod("web-1", func(pod *corev1.Pod) {
		pod.Spec.NodeName, pod.Status.Phase = "node-1", corev1.PodRunning
	})
	k.write(k.start("web-1", "app"), at(0, 0), "hello")
	stream.PodChanged()
	lines.wait("hello")
}

func TestTheStreamEndsWithTheContainer(t *testing.T) {
	t.Run("a container that will not run again", func(t *testing.T) {
		pod := appPod()
		setRestartPolicy(corev1.RestartPolicyOnFailure)(pod)
		k := newFakeKubelet(t, pod)
		run := k.start("web-1", "app")
		k.write(run, at(0, 0), "work")
		lines := watchPod(t, k, fastLogger())
		lines.wait("work")
		k.write(run, at(1, 0), "done")
		k.exit("web-1", "app", 0)
		lines.requireClosed(ErrorCodeContainerTerminated)
		lines.wait("work", "done")
	})
	t.Run("the pod is deleted", func(t *testing.T) {
		k := newFakeKubelet(t, appPod())
		run := k.start("web-1", "app")
		k.write(run, at(0, 0), "work")
		lines := watchPod(t, k, fastLogger())
		lines.wait("work")
		k.write(run, at(1, 0), "bye")
		k.change(func() { run.ended = true })
		k.deletePod("web-1")
		lines.requireClosed(ErrorCodePodNotFound)
		lines.wait("work", "bye")
	})
	t.Run("the pod is being deleted and has stopped", func(t *testing.T) {
		k := newFakeKubelet(t, appPod())
		run := k.start("web-1", "app")
		lines := watchPod(t, k, fastLogger())
		k.updatePod("web-1", func(pod *corev1.Pod) {
			deadline := metav1.NewTime(time.Now().Add(30 * time.Second))
			pod.DeletionTimestamp = &deadline
		})
		k.write(run, at(1, 0), "bye")
		k.exit("web-1", "app", 0)
		lines.requireClosed(ErrorCodePodDeleted)
		lines.wait("bye")
	})
	// The kubelet answers 200 and says in the body that the log is gone.
	t.Run("the log of a deleted pod is gone already", func(t *testing.T) {
		k := newFakeKubelet(t, appPod())
		run := k.start("web-1", "app")
		k.write(run, at(0, 0), "bye")
		lines := watchPod(t, k, fastLogger())
		lines.wait("bye")
		k.refuse(slices.Repeat([]int{http.StatusOK}, 3)...)
		k.exit("web-1", "app", 0)
		k.waitRequests(3)
		k.deletePod("web-1")
		lines.requireClosed(ErrorCodePodNotFound)
		lines.wait("bye")
	})
	t.Run("another pod has taken the name", func(t *testing.T) {
		k := newFakeKubelet(t, appPod())
		run := k.start("web-1", "app")
		k.write(run, at(0, 0), "old pod")
		lines := watchPod(t, k, fastLogger())
		lines.wait("old pod")
		release := k.holdPods()
		k.change(func() { run.ended = true })
		k.deletePod("web-1")
		k.createPod(logPod("web-1", "b", "app"))
		k.write(k.start("web-1", "app"), at(5, 0), "new pod")
		release()
		lines.requireClosed(ErrorCodePodNotFound)
		lines.wait("old pod")
	})
	t.Run("the node of a pod being deleted is lost", func(t *testing.T) {
		pod := appPod()
		k := newFakeKubelet(t, pod)
		k.write(k.start("web-1", "app"), at(0, 0), "work")
		lines := watchPod(t, k, fastLogger())
		lines.wait("work")
		k.updatePod("web-1", func(pod *corev1.Pod) {
			deadline := metav1.NewTime(time.Now().Add(-terminatingGrace - time.Second))
			pod.DeletionTimestamp = &deadline
		})
		k.refuse(slices.Repeat([]int{http.StatusBadGateway}, 20)...)
		k.breakConnections("")
		lines.requireClosed(ErrorCodePodDeleted)
	})
	t.Run("the container is not in the pod", func(t *testing.T) {
		k := newFakeKubelet(t, appPod())
		lines := watchPod(t, k, fastLogger(), func(c *StreamConfig) { c.Container = "other" })
		lines.requireClosed(ErrorCodeContainerNotFound)
	})
	for _, status := range []int{http.StatusInternalServerError, http.StatusOK} {
		t.Run(fmt.Sprintf("the log of a finished container cannot be read (%d)", status), func(t *testing.T) {
			pod := appPod()
			setRestartPolicy(corev1.RestartPolicyNever)(pod)
			k := newFakeKubelet(t, pod)
			k.start("web-1", "app")
			k.exit("web-1", "app", 1)
			k.refuse(slices.Repeat([]int{status}, 20)...)
			lines := watchPod(t, k, fastLogger())
			lines.requireClosed(ErrorCodeContainerTerminated)
			lines.wait("GAP")
		})
	}
}

func TestAnErrorIsReported(t *testing.T) {
	t.Run("refused rights end the stream", func(t *testing.T) {
		k := newFakeKubelet(t, appPod())
		k.start("web-1", "app")
		k.refuse(http.StatusForbidden)
		lines := watchPod(t, k, fastLogger())
		lines.requireClosed(ErrorCodePermissionDenied)
		if lines.count(EventTypeError) != 1 {
			t.Errorf("got %d ERROR events, want 1", lines.count(EventTypeError))
		}
	})
	t.Run("a kubelet that does not answer is told once and waited for", func(t *testing.T) {
		k := newFakeKubelet(t, appPod())
		k.write(k.start("web-1", "app"), at(0, 0), "one")
		k.refuse(slices.Repeat([]int{http.StatusBadGateway}, 6)...)
		lines := watchPod(t, k, fastLogger())
		lines.settled("one")
		if lines.count(EventTypeError) != 1 || lines.count(EventTypeClosed) != 0 {
			t.Errorf("got %d ERROR and %d CLOSED events, want 1 and 0",
				lines.count(EventTypeError), lines.count(EventTypeClosed))
		}
	})
}

// failPodGets makes the next pod requests fail as an API server that is away.
func failPodGets(k *fakeKubelet, times int) {
	left := times
	k.Interface.(*fake.Clientset).PrependReactor("get", "pods",
		func(k8stesting.Action) (bool, runtime.Object, error) {
			if left <= 0 {
				return false, nil, nil
			}
			left--
			return true, nil, fmt.Errorf("etcdserver: request timed out")
		})
}

func TestAnAPIServerThatIsAway(t *testing.T) {
	t.Run("for a moment", func(t *testing.T) {
		k := newFakeKubelet(t, appPod())
		run := k.start("web-1", "app")
		k.write(run, at(0, 0), "one")
		lines := watchPod(t, k, fastLogger())
		lines.wait("one")
		failPodGets(k, 3)
		k.breakConnections("")
		k.write(run, at(1, 0), "two")
		lines.settled("one", "two")
	})
	t.Run("for good", func(t *testing.T) {
		k := newFakeKubelet(t, appPod())
		k.write(k.start("web-1", "app"), at(0, 0), "one")
		lines := watchPod(t, k, fastLogger())
		lines.wait("one")
		failPodGets(k, 1000)
		k.breakConnections("")
		lines.requireClosed(ErrorCodeTimeout)
	})
}

func TestARequestThatDoesNotFollowEndsInSilence(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	for i := range 5 {
		k.write(run, at(i, 0), fmt.Sprintf("line %d", i))
	}
	lines := watchPod(t, k, fastLogger(), withTail(2), func(c *StreamConfig) { c.Follow = false })
	lines.ended()
	lines.wait("line 3", "line 4")
	if len(lines.all()) != 2 {
		t.Errorf("got %d entries, want the two lines", len(lines.all()))
	}
}

func TestALongLineIsCutAndReadingGoesOn(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.write(run, at(0, 0), strings.Repeat("x", maxLineSize+100))
	k.write(run, at(1, 0), "next")
	lines := watchPod(t, k, fastLogger())
	deadline := time.Now().Add(5 * time.Second)
	for len(lines.messages()) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("got %d lines, want 2", len(lines.messages()))
		}
		time.Sleep(5 * time.Millisecond)
	}
	got := lines.messages()
	if !strings.HasSuffix(got[0], lineCutMark) || len(got[0]) > maxLineSize+len(lineCutMark) || got[1] != "next" {
		t.Errorf("got lines of %d and %d bytes", len(got[0]), len(got[1]))
	}
}

func TestASlowReaderLosesNothingAndNoGoroutineStays(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	var want []string
	for i := range 400 {
		// More than the buffers between the kubelet and the reader hold.
		want = append(want, fmt.Sprintf("line %d %s", i, strings.Repeat("x", 1000)))
		k.write(run, at(i, 0), want[i])
	}
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := fastLogger(func(c *config.LogsConfig) { c.IdleTimeout = 50 * time.Millisecond }).StreamLogs(ctx,
		StreamConfig{Client: k, ClusterID: "c1", Namespace: "ns", PodName: "web-1", Follow: true, Context: ctx})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // longer than the idle timeout: the reader is slow, not the log
	var got []string
	for len(got) < len(want) {
		if line := <-stream.Output; line.EventType == EventTypeLog {
			got = append(got, line.Message)
		} else {
			t.Errorf("got event %d while the reader was slow", line.EventType)
		}
	}
	if !slices.Equal(got, want) {
		t.Error("the lines differ from what the container wrote")
	}
	stream.Close()
	for range stream.Output { // closed by its owner
	}
	cancel()
}
