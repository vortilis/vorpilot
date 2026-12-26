// container_watch_test.go - a container whose pod is known from a watch that can
// be late, or from requests that can fail, and nodes that answer only in part.
package logs

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// lateWatch gives the pod as it was at the last catchUp.
type lateWatch struct {
	k   *fakeKubelet
	pod atomic.Pointer[corev1.Pod]
}

func newLateWatch(k *fakeKubelet) *lateWatch {
	watch := &lateWatch{k: k}
	watch.catchUp()
	return watch
}

func (w *lateWatch) catchUp() {
	pod, err := w.k.store().Get(context.Background(), "web-1", metav1.GetOptions{})
	if err != nil {
		w.k.t.Fatal(err)
	}
	w.pod.Store(pod)
}

func (w *lateWatch) use(c *StreamConfig) { c.Pod, c.CurrentPod = w.pod.Load(), w.pod.Load }

// A request finds what the watch does not know yet, and its answer is used.
func TestAWatchThatIsLateHoldsNothingBack(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.write(run, at(0, 0), "run 1")
	watch := newLateWatch(k)
	lines := watchPod(t, k, fastLogger(), watch.use)
	lines.wait("run 1")
	k.write(run, at(1, 0), "last words")
	k.exit("web-1", "app", 1)
	second := k.start("web-1", "app")
	k.write(second, at(5, 0), "run 2")
	lines.wait("run 1", "last words", "run 2")
	k.write(second, at(6, 0), "live")
	watch.catchUp()
	lines.settled("run 1", "last words", "run 2", "live")
}

// Nothing can be handed on before it is known whose lines they are. That is
// said, and passes with the trouble.
func TestAPodThatCannotBeAskedForIsReported(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.write(run, at(0, 0), "run 1")
	watch := newLateWatch(k)
	var away atomic.Bool
	away.Store(true)
	lines := watchPod(t, k, fastLogger(), watch.use, func(c *StreamConfig) {
		c.PodClient = func(context.Context) (kubernetes.Interface, error) {
			if away.Load() {
				return nil, errors.New("timeout")
			}
			return k, nil
		}
	})
	lines.wait("run 1")
	k.exit("web-1", "app", 1)
	watch.catchUp()
	k.waitQuiet()
	k.write(k.start("web-1", "app"), at(5, 0), "run 2")
	watch.catchUp()
	deadline := time.Now().Add(5 * time.Second)
	for lines.count(EventTypeError) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("nothing was said; got %q", lines.messages())
		}
		time.Sleep(time.Millisecond)
	}
	away.Store(false)
	lines.settled("run 1", "run 2")
}

// The view is opened while the kubelet does not answer, and the container
// restarts before it does.
func TestARunIsNotLostBehindFailedFirstOpens(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	k.write(k.start("web-1", "app"), at(0, 0), "run 1")
	k.refuse(slices.Repeat([]int{http.StatusBadGateway}, 3)...)
	lines := watchPod(t, k, fastLogger(), withTail(1000), func(c *StreamConfig) { c.IncludePrevious = true })
	k.waitRequests(1)
	release := k.holdPods()
	k.exit("web-1", "app", 1)
	k.write(k.start("web-1", "app"), at(10, 0), "run 2")
	release()
	lines.settled("run 1", "run 2")
}

// Its log ended without an error, but only the connection was cut: the container
// wrote on where nobody could read it, and restarted twice.
func TestALossBehindACleanCutIsSaid(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.write(run, at(0, 0), "run 1")
	lines := watchPod(t, k, fastLogger())
	lines.wait("run 1")
	seen := len(k.sentRequests())
	k.refuse(slices.Repeat([]int{http.StatusBadGateway}, 3)...)
	k.cutConnections("")
	k.waitRequests(seen + 1)
	release := k.holdPods()
	k.write(run, at(1, 0), "unread")
	k.exit("web-1", "app", 1)
	k.write(k.start("web-1", "app"), at(10, 0), "run 2")
	k.exit("web-1", "app", 1)
	k.write(k.start("web-1", "app"), at(20, 0), "run 3")
	release()
	lines.settled("run 1", "GAP", "run 2", "run 3")
}

// A node out of inotify watches sends what is there and an error, every time.
func TestAKubeletThatCannotFollowIsAskedWithPauses(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.change(func() { k.noFollow = "failed to create fsnotify watcher: too many open files" })
	logger := fastLogger()
	logger.retryUnit = 100 * time.Millisecond
	lines := watchPod(t, k, logger)
	var want []string
	for i := range 50 { // half a second
		want = append(want, fmt.Sprintf("line %d", i))
		k.write(run, at(i, 0), want[i])
		time.Sleep(10 * time.Millisecond)
	}
	lines.wait(want...)
	if n := len(k.sentRequests()); n > 12 {
		t.Errorf("%d log requests in half a second", n)
	}
	// Nothing has to be followed once the run is over.
	k.exit("web-1", "app", 0)
	deadline := time.Now().Add(5 * time.Second)
	for requests := k.sentRequests(); requests[len(requests)-1].Follow; requests = k.sentRequests() {
		if time.Now().After(deadline) {
			t.Fatal("the log of a run that is over was only followed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	lines.settled(want...)
}

// Force deletion: the pod is gone from the API while its containers still run.
func TestOnlyTheLastContainerOfAForceDeletedPodSaysSo(t *testing.T) {
	k := newFakeKubelet(t, logPod("web-1", "a", "app", "sidecar"))
	app, sidecar := k.start("web-1", "app"), k.start("web-1", "sidecar")
	k.write(app, at(0, 0), "one")
	lines := watchPod(t, k, fastLogger())
	lines.wait("one")
	k.waitRequests(2)
	k.deletePod("web-1")
	k.change(func() { sidecar.ended = true })
	deadline := time.Now().Add(5 * time.Second)
	for lines.count(EventTypeClosed) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	k.write(app, at(1, 0), "two")
	lines.wait("one", "two")
	k.change(func() { app.ended = true })
	lines.ended()
	var codes []ErrorCode
	for _, line := range lines.all() {
		if line.EventType == EventTypeClosed {
			codes = append(codes, line.ErrorCode)
		}
	}
	if !slices.Equal(codes, []ErrorCode{ErrorCodeContainerTerminated, ErrorCodePodNotFound}) {
		t.Errorf("the containers closed with %v", codes)
	}
}

// The init container has failed, and the reason is in its log. The others never
// ran: that is no error of the request.
func TestAOneShotReadPassesOverContainersThatNeverRan(t *testing.T) {
	pod := appPod()
	pod.Spec.InitContainers = []corev1.Container{{Name: "init"}}
	pod.Spec.RestartPolicy = corev1.RestartPolicyNever
	k := newFakeKubelet(t, pod)
	k.write(k.start("web-1", "init"), at(0, 0), "the reason")
	k.exit("web-1", "init", 1)
	k.updatePod("web-1", func(pod *corev1.Pod) {
		pod.Status.Phase = corev1.PodFailed
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
			Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "PodInitializing"}},
		}}
	})
	once := func(c *StreamConfig) { c.Follow = false }
	lines := watchPod(t, k, fastLogger(), once)
	lines.ended()
	if got := lines.all(); len(got) != 1 || got[0].Message != "the reason" {
		t.Errorf("got %d entries, first %+v", len(got), got[0])
	}

	// Asked for by name, its refusal is the answer.
	watchPod(t, k, fastLogger(), once, func(c *StreamConfig) { c.Container = "app" }).requireClosed(ErrorCodeStreamInterrupted)
}

// A container in a long pause learns of its pod's deletion at once.
func TestADeletionEndsAPause(t *testing.T) {
	pod := appPod()
	pod.Status.Phase = corev1.PodPending
	k := webKubelet(t, pod)
	logger := fastLogger()
	logger.retryUnit, logger.deletedPodRest = time.Hour, time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := (&ControllerLogger{podLogger: logger}).StreamLogs(ctx, ControllerStreamConfig{
		Client: k, ClusterID: "c1", Namespace: "ns", ControllerType: "Deployment", ControllerName: "web",
		IncludeTerminated: true, Context: ctx, LogOptions: StreamConfig{Follow: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	lines := collect(t, stream.Output)
	lines.waitStory("web-1", "ADDED")
	time.Sleep(50 * time.Millisecond) // into the pause
	k.deletePod("web-1")
	lines.waitStory("web-1", "ADDED", "REMOVED")
}
