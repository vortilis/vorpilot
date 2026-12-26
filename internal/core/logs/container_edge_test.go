// container_edge_test.go - the less common ways a container's log can be
// repeated or lost: bursts of lines with one time, runs that come and go while
// nobody looks, statuses that are late, answers with no line in them.
package logs

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"vortilis.com/vorpilot/internal/config"
)

// numbered writes n lines and returns them; when gives the time of each.
func numbered(k *fakeKubelet, run *fakeRun, n int, when func(i int) time.Time) []string {
	var want []string
	for i := range n {
		want = append(want, fmt.Sprintf("line %d", i))
		k.write(run, when(i), want[i])
	}
	return want
}

// Some runtimes give one time to everything they read from the container at
// once, so the time tells nothing about lines of one burst.
func TestABurstOfLinesWithOneTimeIsNotRepeated(t *testing.T) {
	tests := []struct {
		name  string
		lines int
		when  func(i int) time.Time
	}{
		{"one burst longer than the position remembers", 300, func(int) time.Time { return at(5, 0) }},
		{"bursts of forty", 400, func(i int) time.Time { return at(5, i/40*1000) }},
		{"neighbours swapped at the edge of the memory", 303, func(i int) time.Time { return at(5, i^1) }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			k := newFakeKubelet(t, appPod())
			run := k.start("web-1", "app")
			want := numbered(k, run, test.lines, test.when)
			lines := watchPod(t, k, fastLogger())
			lines.wait(want...)
			for range 3 {
				k.breakConnections("")
				time.Sleep(20 * time.Millisecond)
			}
			k.write(run, at(9, 0), "next")
			lines.settled(append(want, "next")...)
		})
	}
	t.Run("blank lines in a burst", func(t *testing.T) {
		k := newFakeKubelet(t, appPod())
		run := k.start("web-1", "app")
		var want []string
		for i := range 300 {
			text := fmt.Sprintf("line %d", i)
			if i%10 == 9 {
				text = ""
			}
			want = append(want, text)
			k.write(run, at(5, 0), text)
		}
		lines := watchPod(t, k, fastLogger())
		lines.wait(want...)
		k.breakConnections("")
		k.write(run, at(5, 0), "same time")
		k.write(run, at(6, 0), "next")
		lines.settled(append(want, "same time", "next")...)
	})
	t.Run("equal lines", func(t *testing.T) {
		k := newFakeKubelet(t, appPod())
		run := k.start("web-1", "app")
		want := slices.Repeat([]string{"."}, 500)
		for range want {
			k.write(run, at(5, 0), ".")
		}
		lines := watchPod(t, k, fastLogger())
		lines.wait(want...)
		k.breakConnections("")
		lines.settled(want...)
	})
}

// The log has ended and the API server does not know yet: that is no reason to
// ask again and again.
func TestALateStatusIsWaitedForWithPauses(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	want := numbered(k, run, 300, func(int) time.Time { return at(5, 0) })
	logger := fastLogger()
	logger.retryUnit = time.Second
	lines := watchPod(t, k, logger)
	lines.wait(want...)
	k.change(func() { run.ended = true })
	time.Sleep(300 * time.Millisecond)
	lines.wait(want...)
	if n := len(k.sentRequests()); n > 3 {
		t.Errorf("%d log requests in the first moment", n)
	}
}

// The view is open before the container has run at all.
func TestRunsBeforeTheFirstLookAreReadOrSaid(t *testing.T) {
	for runs, want := range map[int][]string{
		1: {"run 1"},
		2: {"run 1", "run 2"},
		4: {"GAP", "run 3", "run 4"},
	} {
		t.Run(fmt.Sprintf("%d runs", runs), func(t *testing.T) {
			pod := appPod()
			pod.Status.Phase = corev1.PodPending
			k := newFakeKubelet(t, pod)
			lines := watchPod(t, k, fastLogger(), withTail(1000), func(c *StreamConfig) { c.IncludePrevious = true })
			time.Sleep(20 * time.Millisecond)
			release := k.holdPods()
			k.updatePod("web-1", func(pod *corev1.Pod) { pod.Status.Phase = corev1.PodRunning })
			for run := 1; run <= runs; run++ {
				k.write(k.start("web-1", "app"), at(10*run, 0), fmt.Sprintf("run %d", run))
				if run < runs {
					k.exit("web-1", "app", 1)
				}
			}
			release()
			lines.settled(want...)
		})
	}
}

// What a container writes after the view was opened is new, however much it is.
func TestANewContainerHasNoTail(t *testing.T) {
	pod := appPod()
	pod.Status.Phase = corev1.PodPending
	k := newFakeKubelet(t, pod)
	lines := watchPod(t, k, fastLogger(), withTail(3))
	time.Sleep(20 * time.Millisecond)
	release := k.holdPods()
	k.updatePod("web-1", func(pod *corev1.Pod) { pod.Status.Phase = corev1.PodRunning })
	want := numbered(k, k.start("web-1", "app"), 10, func(i int) time.Time { return at(i, 0) })
	release()
	lines.settled(want...)
}

func TestARunThatCouldNotBeOpenedIsReadLater(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	k.write(k.start("web-1", "app"), at(0, 0), "run 1")
	lines := watchPod(t, k, fastLogger())
	lines.wait("run 1")
	k.exit("web-1", "app", 1)
	k.waitQuiet()

	seen := len(k.sentRequests())
	k.refuse(slices.Repeat([]int{http.StatusBadGateway}, 3)...)
	k.write(k.start("web-1", "app"), at(10, 0), "run 2")
	k.waitRequests(seen + 1)
	release := k.holdPods()
	k.exit("web-1", "app", 1)
	k.write(k.start("web-1", "app"), at(20, 0), "run 3")
	release()
	lines.settled("run 1", "run 2", "run 3")
}

// The current run must not wait for ever for one that cannot be read.
func TestAPreviousRunThatCannotBeReadIsGivenUp(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	k.write(k.start("web-1", "app"), at(0, 0), "run 1")
	lines := watchPod(t, k, fastLogger())
	lines.wait("run 1")
	k.exit("web-1", "app", 1)
	k.waitQuiet()
	release := k.holdPods()
	k.write(k.start("web-1", "app"), at(10, 0), "run 2")
	k.exit("web-1", "app", 1)
	k.write(k.start("web-1", "app"), at(20, 0), "run 3")
	k.refuse(slices.Repeat([]int{http.StatusInternalServerError}, 5)...)
	release()
	lines.settled("run 1", "GAP", "run 3")
}

// The runtime removes a run as soon as the next one has ended, while the status
// still names it: the kubelet accepts the request and answers with its words.
func TestARemovedPreviousRunIsNotAskedForAgain(t *testing.T) {
	t.Run("at the open it is ordinary", func(t *testing.T) {
		k := newFakeKubelet(t, appPod())
		old := k.start("web-1", "app")
		k.write(old, at(0, 0), "run 1")
		k.exit("web-1", "app", 1)
		k.write(k.start("web-1", "app"), at(10, 0), "run 2")
		k.change(func() { old.gone = true })
		lines := watchPod(t, k, fastLogger(), func(c *StreamConfig) { c.IncludePrevious = true })
		lines.settled("run 2")
	})
	t.Run("after a run that was shown it is a gap", func(t *testing.T) {
		k := newFakeKubelet(t, appPod())
		k.write(k.start("web-1", "app"), at(0, 0), "run 1")
		lines := watchPod(t, k, fastLogger())
		lines.wait("run 1")
		k.exit("web-1", "app", 1)
		k.waitQuiet()
		release := k.holdPods()
		missed := k.start("web-1", "app")
		k.write(missed, at(10, 0), "run 2")
		k.exit("web-1", "app", 1)
		k.write(k.start("web-1", "app"), at(20, 0), "run 3")
		k.change(func() { missed.gone = true })
		seen := len(k.sentRequests())
		release()
		lines.settled("run 1", "GAP", "run 3")
		if asked := len(k.sentRequests()) - seen; asked != 2 {
			t.Errorf("%d requests, want one for the removed run and one for the current", asked)
		}
	})
}

// Run A was read whole while its status still said running; B has died since.
func TestNoGapIsSaidWhenNothingIsMissing(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.write(run, at(0, 0), "run A")
	lines := watchPod(t, k, fastLogger())
	lines.wait("run A")
	seen := len(k.sentRequests())
	k.change(func() { run.ended = true })
	k.waitRequests(seen + 1)
	release := k.holdPods()
	k.exit("web-1", "app", 1)
	k.write(k.start("web-1", "app"), at(1, 0), "run B")
	k.exit("web-1", "app", 1)
	k.backOff("web-1", "app")
	release()
	lines.settled("run A", "run B")
}

func TestAFirstOpenThatGaveNothingKeepsTheTail(t *testing.T) {
	t.Run("the kubelet's error text came instead of the log", func(t *testing.T) {
		k := newFakeKubelet(t, appPod())
		want := numbered(k, k.start("web-1", "app"), 50, func(i int) time.Time { return at(i, 0) })
		k.refuse(http.StatusOK)
		lines := watchPod(t, k, fastLogger(), withTail(3))
		lines.settled(want[47:]...)
	})
	t.Run("the connection broke at once", func(t *testing.T) {
		k := newFakeKubelet(t, appPod())
		run := k.start("web-1", "app")
		logger := fastLogger()
		logger.retryUnit = 100 * time.Millisecond
		lines := watchPod(t, k, logger, withTail(3))
		k.waitRequests(1)
		k.change(func() { // the lines were there, and the answer did not get to them
			k.broken++
			for i := range 50 {
				run.lines = append(run.lines, rawLine{at: at(i, 0), text: fmt.Sprintf("line %d", i)})
			}
		})
		lines.settled("line 47", "line 48", "line 49")
	})
}

// An open that found nothing in the range: later lines are asked for with the
// range as it was then.
func TestTheRangeOfAnEmptyFirstOpenIsKept(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.write(run, time.Now().Add(-time.Hour), "too old")
	lines := watchPod(t, k, fastLogger(), func(c *StreamConfig) { seconds := int64(60); c.SinceSeconds = &seconds })
	k.waitRequests(1)
	time.Sleep(50 * time.Millisecond)
	k.breakConnections("")
	k.write(run, time.Now(), "new")
	lines.settled("new")
}

// What a container died of is worth showing however long ago it was.
func TestThePreviousRunIsNotBoundByTheRange(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	k.write(k.start("web-1", "app"), time.Now().Add(-time.Hour), "panic")
	k.exit("web-1", "app", 1)
	k.write(k.start("web-1", "app"), time.Now(), "running")
	lines := watchPod(t, k, fastLogger(), func(c *StreamConfig) {
		seconds := int64(60)
		c.SinceSeconds, c.IncludePrevious = &seconds, true
	})
	lines.settled("panic", "running")
}

// The time a reopened log starts at can lie inside a long line.
func TestTheRestOfALongLineIsNotALine(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.change(func() {
		run.lines = append(run.lines,
			rawLine{at: at(4, 999_999_000), text: "begin ", partial: true},
			rawLine{at: at(5, 1_000), text: "end"})
	})
	k.write(run, at(6, 5), "last")
	lines := watchPod(t, k, fastLogger())
	lines.wait("begin end", "last")
	k.breakConnections("")
	lines.settled("begin end", "last")
}

// After progress the next look comes at once, whatever the pauses before it.
func TestProgressResetsThePause(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.refuse(slices.Repeat([]int{http.StatusBadGateway}, 4)...) // up to a pause of 8 units
	logger := fastLogger()
	logger.retryUnit = 40 * time.Millisecond
	k.write(run, at(0, 0), "one")
	lines := watchPod(t, k, logger)
	lines.wait("one")
	time.Sleep(60 * time.Millisecond) // it was open for longer than a unit
	k.breakConnections("")
	k.write(run, at(1, 0), "two")
	began := time.Now()
	lines.wait("one", "two")
	if took := time.Since(began); took > 200*time.Millisecond {
		t.Errorf("the log was reopened after %s", took)
	}
}

// The others still write: only the last one says that the pod is gone.
func TestTheLastContainerSaysThatThePodIsDeleted(t *testing.T) {
	pod := appPod()
	pod.Spec.InitContainers = []corev1.Container{{Name: "init"}}
	k := newFakeKubelet(t, pod)
	k.write(k.start("web-1", "init"), at(0, 0), "init")
	k.exit("web-1", "init", 0)
	run := k.start("web-1", "app")
	k.updatePod("web-1", func(pod *corev1.Pod) {
		deadline := metav1.NewTime(time.Now().Add(30 * time.Second))
		pod.DeletionTimestamp = &deadline
	})
	lines := watchPod(t, k, fastLogger())
	k.waitQuiet()
	k.write(run, at(1, 0), "bye")
	k.exit("web-1", "app", 0)
	lines.ended()
	var codes []ErrorCode
	for _, line := range lines.all() {
		if line.EventType == EventTypeClosed {
			codes = append(codes, line.ErrorCode)
		}
	}
	if !slices.Equal(codes, []ErrorCode{ErrorCodeContainerTerminated, ErrorCodePodDeleted}) {
		t.Errorf("the containers closed with %v", codes)
	}
}

// Only a stream that has sent lines of the container can promise new ones.
func TestReconnectedSaysWhetherLinesMayRepeat(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	run := k.start("web-1", "app")
	k.write(run, at(0, 0), "one")
	k.refuse(http.StatusBadGateway)
	lines := watchPod(t, k, fastLogger())
	lines.wait("one")
	k.breakConnections("")
	k.write(run, at(1, 0), "two")
	lines.wait("one", "two")
	var resumed []bool
	for _, line := range lines.all() {
		if line.EventType == EventTypeReconnected {
			resumed = append(resumed, line.Resumed)
		}
	}
	if !slices.Equal(resumed, []bool{false, true}) {
		t.Errorf("RECONNECTED said %v, want false for the first open and true after a line", resumed)
	}
}

// A stopped stream still hands over the event that is ready to go.
func TestAnEventTriesToLeaveBeforeTheStreamStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for range 50 {
		stream := &LogStream{Output: make(chan *LogLine, 1)}
		stream.sendEvent(ctx, &LogLine{EventType: EventTypeClosed})
		if len(stream.Output) != 1 {
			t.Fatal("the event was dropped although there was room for it")
		}
	}
}

// One node with a bad certificate is not a lost cluster.
func TestACertificateErrorOfAKubeletIsRetried(t *testing.T) {
	k := newFakeKubelet(t, appPod())
	k.write(k.start("web-1", "app"), at(0, 0), "one")
	k.refuseWith("Get \"https://10.0.0.7:10250/containerLogs\": remote error: tls: internal error", http.StatusInternalServerError)
	watchPod(t, k, fastLogger()).settled("one")

	_, permanent := NewPodLogger(config.LogsConfig{}, nil).classifyStreamError(StreamConfig{},
		errors.New("x509: certificate signed by unknown authority"))
	if !permanent {
		t.Error("the certificate of the cluster itself is final")
	}
}
