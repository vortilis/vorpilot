// dynamic_multiplexer_test.go - the logs of a controller whose pods come, go and
// are replaced, against the fake kubelet and a real informer.
package logs

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/goleak"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func webKubelet(t *testing.T, pods ...*corev1.Pod) *fakeKubelet {
	t.Helper()
	k := newFakeKubelet(t, pods...)
	_, err := k.AppsV1().Deployments("ns").Create(context.Background(), &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "ns"},
		Spec:       appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func openWeb(t *testing.T, k *fakeKubelet, change ...func(*ControllerStreamConfig)) *MultiLogStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	config := ControllerStreamConfig{
		Client: k, ClusterID: "c1", Namespace: "ns", ControllerType: "Deployment", ControllerName: "web",
		IncludeTerminated: true, Context: ctx, LogOptions: StreamConfig{Follow: true, IncludePrevious: true},
	}
	for _, apply := range change {
		apply(&config)
	}
	stream, err := (&ControllerLogger{podLogger: fastLogger()}).StreamLogs(ctx, config)
	if err != nil {
		cancel()
		t.Fatalf("StreamLogs: %v", err)
	}
	t.Cleanup(func() {
		stream.Close()
		cancel()
	})
	return stream
}

func watchWeb(t *testing.T, k *fakeKubelet, change ...func(*ControllerStreamConfig)) *received {
	t.Helper()
	return collect(t, openWeb(t, k, change...).Output)
}

// story shows everything a pod sent, in order: its lines and its events.
func (r *received) story(pod string) []string {
	names := map[EventType]string{
		EventTypeError: "ERROR", EventTypeReconnected: "RECONNECTED", EventTypeClosed: "CLOSED",
		EventTypePodAdded: "ADDED", EventTypePodRemoved: "REMOVED", EventTypeGap: "GAP",
	}
	var story []string
	for _, line := range r.all() {
		if line.PodName != pod || line.EventType == EventTypeReconnected {
			continue
		}
		if line.EventType == EventTypeLog {
			story = append(story, line.Message)
		} else {
			story = append(story, names[line.EventType])
		}
	}
	return story
}

func (r *received) waitStory(pod string, want ...string) {
	r.t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for !slices.Equal(r.story(pod), want) {
		if time.Now().After(deadline) {
			r.t.Fatalf("pod %s sent %q\nwant %q", pod, r.story(pod), want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// A new pod is seen before it has a node, when the kubelet has nothing to say.
func TestANewPodIsReadFromItsFirstLine(t *testing.T) {
	k := webKubelet(t)
	lines := watchWeb(t, k)
	pod := appPod()
	pod.Spec.NodeName, pod.Status.Phase = "", corev1.PodPending
	k.createPod(pod)
	lines.waitStory("web-1", "ADDED")
	k.updatePod("web-1", func(pod *corev1.Pod) {
		pod.Spec.NodeName, pod.Status.Phase = "node-1", corev1.PodRunning
	})
	k.write(k.start("web-1", "app"), at(0, 0), "hello")
	lines.waitStory("web-1", "ADDED", "hello")
}

func TestADeletedPodIsReadToItsEnd(t *testing.T) {
	k := webKubelet(t, appPod(), logPod("web-2", "b", "app"))
	run := k.start("web-1", "app")
	k.write(run, at(0, 0), "work")
	k.write(k.start("web-2", "app"), at(0, 0), "other")
	lines := watchWeb(t, k)
	lines.waitStory("web-1", "ADDED", "work")
	lines.waitStory("web-2", "ADDED", "other")

	k.updatePod("web-1", func(pod *corev1.Pod) { // terminating: it still writes
		deadline := metav1.NewTime(time.Now().Add(30 * time.Second))
		pod.DeletionTimestamp = &deadline
	})
	time.Sleep(20 * time.Millisecond)
	want := []string{"ADDED", "work"}
	for i := range 8 {
		want = append(want, fmt.Sprintf("bye %d", i))
		k.write(run, at(1+i, 0), want[len(want)-1])
	}
	k.change(func() { run.ended = true })
	k.deletePod("web-1")
	lines.waitStory("web-1", append(want, "REMOVED")...)
	time.Sleep(50 * time.Millisecond)
	lines.waitStory("web-1", append(want, "REMOVED")...)
	lines.waitStory("web-2", "ADDED", "other")
	for _, line := range lines.all() {
		if line.EventType == EventTypePodRemoved && line.PodLifecycle.TotalPods != 1 {
			t.Errorf("POD_REMOVED counts %d pods, want 1", line.PodLifecycle.TotalPods)
		}
	}
}

// A StatefulSet replaces its pod with one of the same name.
func TestAReplacedPodIsReadOnce(t *testing.T) {
	k := webKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.write(run, at(0, 0), "old")
	lines := watchWeb(t, k)
	lines.waitStory("web-1", "ADDED", "old")

	// The old pod is still being read when the new one appears, and nothing
	// changes about the new one later.
	replacement, next := k.runningPod("web-1", "b")
	k.write(next, at(5, 0), "new")
	k.deletePod("web-1")
	k.createPod(replacement)
	time.Sleep(50 * time.Millisecond)
	k.write(run, at(1, 0), "bye")
	k.change(func() { run.ended = true })
	want := []string{"ADDED", "old", "bye", "REMOVED", "ADDED", "new"}
	lines.waitStory("web-1", want...)
	time.Sleep(50 * time.Millisecond)
	lines.waitStory("web-1", want...)
}

// The pod was replaced after the watch reported it and before its log was
// opened: the new one is not read under the old one's entry.
func TestAPodReplacedBeforeTheOpenIsReadOnce(t *testing.T) {
	k := webKubelet(t, appPod())
	k.write(k.start("web-1", "app"), at(0, 0), "old")
	release := k.holdOpens()
	lines := watchWeb(t, k)
	k.waitRequests(1)
	replacement, next := k.runningPod("web-1", "b")
	k.write(next, at(5, 0), "new 1")
	time.Sleep(20 * time.Millisecond)
	k.deletePod("web-1")
	k.createPod(replacement)
	release()
	lines.waitStory("web-1", "ADDED", "REMOVED", "ADDED", "new 1")
	k.write(next, at(6, 0), "new 2")
	lines.waitStory("web-1", "ADDED", "REMOVED", "ADDED", "new 1", "new 2")
}

// A pod whose log never ends (its node is gone) is let go some time after its
// deletion.
func TestADeletedPodThatStaysSilentIsLetGo(t *testing.T) {
	k := webKubelet(t, appPod())
	k.write(k.start("web-1", "app"), at(0, 0), "work")
	lines := watchWeb(t, k)
	lines.waitStory("web-1", "ADDED", "work")
	k.deletePod("web-1")
	began := time.Now()
	time.Sleep(100 * time.Millisecond)
	lines.waitStory("web-1", "ADDED", "work") // its last lines may be on their way
	lines.waitStory("web-1", "ADDED", "work", "REMOVED")
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("only the idle timeout of the log let it go, after %s", took)
	}
}

// The watch tells a controller about its pods: hundreds of waiting containers
// must not ask for them one by one.
func TestTheContainersOfAControllerDoNotAskForTheirPods(t *testing.T) {
	var pods []*corev1.Pod
	for i := range 20 {
		pod := logPod(fmt.Sprintf("web-%d", i), fmt.Sprintf("u%d", i), "app")
		pod.Status.Phase = corev1.PodPending
		pods = append(pods, pod)
	}
	k := webKubelet(t, pods...)
	lines := watchWeb(t, k)
	time.Sleep(200 * time.Millisecond)
	k.updatePod("web-7", func(pod *corev1.Pod) { pod.Status.Phase = corev1.PodRunning })
	k.write(k.start("web-7", "app"), at(0, 0), "hello")
	lines.waitStory("web-7", "ADDED", "hello")
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.podGets > 1 {
		t.Errorf("%d requests of a pod", k.podGets)
	}
}

func TestARequestThatDoesNotFollowEndsWithItsPods(t *testing.T) {
	k := webKubelet(t, appPod(), logPod("web-2", "b", "app"))
	k.write(k.start("web-1", "app"), at(0, 0), "one")
	k.write(k.start("web-2", "app"), at(0, 0), "two")
	once := func(c *ControllerStreamConfig) { c.LogOptions.Follow = false }
	lines := watchWeb(t, k, once)
	lines.ended()
	lines.waitStory("web-1", "ADDED", "one")
	lines.waitStory("web-2", "ADDED", "two")

	watchWeb(t, webKubelet(t), once).ended() // no pods at all
}

// The bookkeeping of pods that come and go before anything is read, or while a
// pod of the same name is still being read.
func TestPodsNotedAndForgotten(t *testing.T) {
	first, second := appPod(), logPod("web-1", "b", "app")
	t.Run("deleted before the first list is complete", func(t *testing.T) {
		dm := &DynamicMultiplexer{pods: map[string]*podEntry{}}
		dm.onPod(first)
		dm.onPodDeleted(first)
		if len(dm.pods) != 0 {
			t.Error("the pod is still announced")
		}
	})
	t.Run("the next pod of the name is deleted too", func(t *testing.T) {
		dm := &DynamicMultiplexer{pods: map[string]*podEntry{}, started: true}
		dm.pods["web-1"] = &podEntry{pod: first, latest: first, gone: make(chan struct{})}
		dm.onPod(second)
		if dm.pods["web-1"].next != second || dm.currentPod(dm.pods["web-1"]) != nil {
			t.Fatal("the second pod does not wait for the first one to end")
		}
		dm.onPodDeleted(second)
		if dm.pods["web-1"].next != nil {
			t.Error("a deleted pod would be opened")
		}
	})
}

func TestFilters(t *testing.T) {
	k := webKubelet(t, logPod("web-1", "a", "app", "sidecar"), logPod("web-11", "b", "app", "sidecar"), logPod("web-2", "c", "app"))
	for _, name := range []string{"web-1", "web-11", "web-2"} {
		k.write(k.start(name, "app"), at(0, 0), name+" app")
		if name != "web-2" {
			k.write(k.start(name, "sidecar"), at(0, 0), name+" sidecar")
		}
	}
	t.Run("a pod: its exact name, the events of all", func(t *testing.T) {
		lines := watchWeb(t, k, func(c *ControllerStreamConfig) {
			c.PodNameFilter, c.ContainerFilter = "web-1", "app"
		})
		lines.waitStory("web-1", "ADDED", "web-1 app")
		lines.waitStory("web-11", "ADDED")
		lines.waitStory("web-2", "ADDED")
	})
	t.Run("a container: a pod without it is no error", func(t *testing.T) {
		lines := watchWeb(t, k, func(c *ControllerStreamConfig) { c.ContainerFilter = "sidecar" })
		lines.waitStory("web-1", "ADDED", "web-1 sidecar")
		lines.waitStory("web-11", "ADDED", "web-11 sidecar")
		lines.waitStory("web-2", "ADDED")
	})
}

// The number of the first pods decides how many lines each may send, so Start
// must not return before every one of them was reported.
func TestThePodWatcherReportsTheFirstListBeforeItReturns(t *testing.T) {
	k := webKubelet(t, logPod("web-1", "a", "app"), logPod("web-2", "b", "app"), logPod("web-3", "c", "app"))
	watcher, err := NewPodWatcher(k, "ns", "Deployment", "web", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Stop()
	var reported atomic.Int32
	watcher.SetCallbacks(func(*corev1.Pod) {
		time.Sleep(100 * time.Millisecond)
		reported.Add(1)
	}, nil, nil)
	if err := watcher.Start(); err != nil {
		t.Fatal(err)
	}
	if got := reported.Load(); got != 3 {
		t.Errorf("%d of 3 pods were reported", got)
	}
}

func TestTheFirstPodsShareTheirLines(t *testing.T) {
	for _, test := range []struct {
		asked      int64
		containers int
		want       int64
	}{{1000, 1, 1000}, {1000, 20, 1000}, {1000, 40, 500}, {5000, 400, 50}, {1000, 5000, 20}, {10, 5000, 10}, {0, 5000, 0}, {1000, 0, 1000}} {
		if got := firstTail(test.asked, test.containers); got != test.want {
			t.Errorf("%d lines of %d containers: got %d, want %d", test.asked, test.containers, got, test.want)
		}
	}

	pod := logPod("web-1", "a")
	for i := range 40 {
		pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: fmt.Sprintf("c%d", i)})
	}
	k := webKubelet(t, pod)
	for _, c := range pod.Spec.Containers {
		k.start("web-1", c.Name)
	}
	watchWeb(t, k, func(c *ControllerStreamConfig) { c.LogOptions.TailLines = 1000 })
	k.waitRequests(40)
	k.createPod(logPod("web-2", "b", "app"))
	k.start("web-2", "app")
	k.waitRequests(41)
	requests := k.sentRequests()
	if first, later := *requests[0].TailLines, *requests[40].TailLines; first != 500 || later != 1000 {
		t.Errorf("a pod of the first list asked for %d lines, a later one for %d; want 500 and 1000", first, later)
	}
}

func TestASlowClientLosesNoLineOfAController(t *testing.T) {
	pods := []*corev1.Pod{appPod(), logPod("web-2", "b", "app"), logPod("web-3", "c", "app")}
	k := webKubelet(t, pods...)
	want := map[string][]string{}
	for _, pod := range pods {
		run := k.start(pod.Name, "app")
		for i := range 300 {
			line := fmt.Sprintf("%s %d", pod.Name, i)
			k.write(run, at(i, 0), line)
			want[pod.Name] = append(want[pod.Name], line)
		}
	}
	stream := openWeb(t, k)
	time.Sleep(300 * time.Millisecond) // every buffer is full by now
	got := map[string][]string{}
	for count := 0; count < 900; {
		select {
		case line := <-stream.Output:
			if line.EventType == EventTypeLog {
				got[line.PodName] = append(got[line.PodName], line.Message)
				count++
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d of 900 lines came", count)
		}
	}
	for name, lines := range want {
		if !slices.Equal(got[name], lines) {
			t.Errorf("the lines of %s are not the ones it wrote", name)
		}
	}
}

func TestClosingAControllerStreamLeavesNothingBehind(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	k := webKubelet(t, appPod(), logPod("web-2", "b", "app"))
	for _, name := range []string{"web-1", "web-2"} {
		run := k.start(name, "app")
		for i := range 500 {
			k.write(run, at(i, 0), strings.Repeat("x", 10))
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := (&ControllerLogger{podLogger: fastLogger()}).StreamLogs(ctx, ControllerStreamConfig{
		Client: k, ClusterID: "c1", Namespace: "ns", ControllerType: "Deployment", ControllerName: "web",
		Context: ctx, LogOptions: StreamConfig{Follow: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	k.waitRequests(2)
	k.deletePod("web-1") // its goroutine waits for a reader who never comes
	stream.Close()
	stream.Close()
	for range stream.Output { // closed by its owner
	}
	cancel()
}

// What is known only at the end of a pod must not look like an error of the
// controller.
func TestEndOfDeletedPod(t *testing.T) {
	tests := []struct {
		line    LogLine
		deleted bool
		want    bool
	}{
		{LogLine{EventType: EventTypeLog}, true, false},
		{LogLine{EventType: EventTypeClosed, ErrorCode: ErrorCodeContainerTerminated}, false, false},
		{LogLine{EventType: EventTypeClosed, ErrorCode: ErrorCodeContainerTerminated}, true, true},
		{LogLine{EventType: EventTypeClosed, ErrorCode: ErrorCodePodNotFound}, false, true},
		{LogLine{EventType: EventTypeClosed, ErrorCode: ErrorCodeTimeout}, false, false},
		{LogLine{EventType: EventTypeError, ErrorCode: ErrorCodeStreamInterrupted}, true, true},
	}
	for _, test := range tests {
		if got := endOfDeletedPod(&test.line, test.deleted); got != test.want {
			t.Errorf("event %d, code %d, deleted %v: got %v", test.line.EventType, test.line.ErrorCode, test.deleted, got)
		}
	}
}
