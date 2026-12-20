// cloud_job_test.go — the wizard's job without any CLI:
//   - a failed unit skips what waits for it; the job ends done and says so once;
//   - no more units run at once than the job's parallelism, and units queued
//     later still get all of it;
//   - cancelling an identity cancels its queued and running units, not others';
//   - a retry runs a failed unit again and reopens what it skipped;
//   - a disabled API is a skipped cluster list, not a success, and a failed
//     list of scopes; a notice is a success that keeps its class and message;
//   - events: rising seq, coalesced, the last one carries the end; the
//     snapshot holds what the events said;
//   - the estimate is unknown before a unit ran, and counts the quick units
//     that ran and were skipped;
//   - a scope gets one unit of a stage per identity, also when a running
//     unit adds it;
//   - the clusters a discovery adds carry its ignored marks, which change
//     while it runs.
package backend

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// eventLog records a job's events.
type eventLog struct {
	mu     sync.Mutex
	events []CloudJobEvent
}

func (l *eventLog) emit(_ string, data any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, data.(CloudJobEvent))
}

func (l *eventLog) all() []CloudJobEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]CloudJobEvent{}, l.events...)
}

func testJob(t *testing.T, parallel int) (*cloudJob, *eventLog, chan struct{}) {
	t.Helper()
	log := &eventLog{}
	job := newCloudJob(context.Background(), "j1", cloudJobDiscover, "fake", parallel, time.Now, log.emit)
	ended := make(chan struct{}, 8)
	job.onEnd = func() { ended <- struct{}{} }
	t.Cleanup(func() {
		job.cancel()
		job.wait(time.Second)
		job.close()
	})
	return job, log, ended
}

func waitEnded(t *testing.T, ended chan struct{}) {
	t.Helper()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the job did not end")
	}
}

func unitState(job *cloudJob, id string) string {
	for _, u := range job.snapshot().Units {
		if u.ID == id {
			return u.State
		}
	}
	return ""
}

func TestCloudJob_FailedUnitSkipsWaiting(t *testing.T) {
	job, _, ended := testJob(t, 2)
	ok := func(context.Context) error { return nil }
	signA := job.addUnit(cloudStageSignIn, "a", "", "", ok)
	listA := job.addUnit(cloudStageClusters, "a", "r1", "", ok)
	signB := job.addUnit(cloudStageSignIn, "b", "", "", func(context.Context) error {
		return &cloudError{Class: cloudClassSignIn, Message: "sign in"}
	})
	listB := job.addUnit(cloudStageClusters, "b", "r1", "", ok)
	signA.next = []*cloudUnit{listA}
	signB.next = []*cloudUnit{listB}
	job.begin(signA, signB)
	waitEnded(t, ended)
	snapshot := job.snapshot()
	if snapshot.State != cloudJobDone {
		t.Fatalf("state = %s", snapshot.State)
	}
	want := map[string]string{signA.ID: cloudUnitDone, listA.ID: cloudUnitDone, signB.ID: cloudUnitFailed, listB.ID: cloudUnitSkipped}
	for id, state := range want {
		if got := unitState(job, id); got != state {
			t.Errorf("unit %s = %s, want %s", id, got, state)
		}
	}
	for _, u := range snapshot.Units {
		if u.ID == listB.ID && u.Class != cloudClassSignIn {
			t.Errorf("skipped unit's class = %q, want the sign-in's", u.Class)
		}
	}
}

func TestCloudJob_Parallelism(t *testing.T) {
	job, _, ended := testJob(t, 2)
	var running, most atomic.Int32
	var units []*cloudUnit
	for i := 0; i < 6; i++ {
		units = append(units, job.addUnit(cloudStageClusters, "a", "", "", func(context.Context) error {
			now := running.Add(1)
			for {
				prev := most.Load()
				if now <= prev || most.CompareAndSwap(prev, now) {
					break
				}
			}
			time.Sleep(20 * time.Millisecond)
			running.Add(-1)
			return nil
		}))
	}
	job.begin(units...)
	waitEnded(t, ended)
	if most.Load() > 2 {
		t.Fatalf("%d units ran at once, want at most 2", most.Load())
	}
}

// Units queued when their parent ends run at the full parallelism: the
// parent's worker counts as idle again, not as one more busy.
func TestCloudJob_WaitingUnitsUseAllWorkers(t *testing.T) {
	job, _, ended := testJob(t, 4)
	var running atomic.Int32
	all := make(chan struct{})
	parent := job.addUnit(cloudStageSignIn, "a", "", "", func(context.Context) error { return nil })
	for i := 0; i < 4; i++ {
		parent.next = append(parent.next, job.addUnit(cloudStageClusters, "a", "", "", func(context.Context) error {
			if running.Add(1) == 4 {
				close(all)
			}
			select {
			case <-all:
				return nil
			case <-time.After(2 * time.Second):
				return errors.New("the four units never ran together")
			}
		}))
	}
	job.begin(parent)
	waitEnded(t, ended)
	for _, u := range job.snapshot().Units {
		if u.State != cloudUnitDone {
			t.Fatalf("unit %s: %s %s", u.ID, u.State, u.Message)
		}
	}
}

func TestCloudJob_CancelIdentity(t *testing.T) {
	job, _, ended := testJob(t, 1)
	started := make(chan struct{})
	running := job.addUnit(cloudStageClusters, "a", "r1", "", func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return errCloudCancelled
	})
	queued := job.addUnit(cloudStageClusters, "a", "r2", "", func(context.Context) error { return nil })
	other := job.addUnit(cloudStageClusters, "b", "r1", "", func(context.Context) error { return nil })
	// The same name in another cloud is another identity.
	twin := job.addOnce("other", cloudStageClusters, "a", "r1", "", func(context.Context) error { return nil })
	job.begin(running, queued, other, twin)
	<-started
	job.cancelIdentity("fake", "a")
	waitEnded(t, ended)
	want := map[string]string{running.ID: cloudUnitCancelled, queued.ID: cloudUnitCancelled, other.ID: cloudUnitDone, twin.ID: cloudUnitDone}
	for id, state := range want {
		if got := unitState(job, id); got != state {
			t.Errorf("unit %s = %s, want %s", id, got, state)
		}
	}
	if job.snapshot().State != cloudJobDone {
		t.Errorf("the job ended %s: only an identity was cancelled", job.snapshot().State)
	}
}

func TestCloudJob_RetryReopensWaiting(t *testing.T) {
	job, _, ended := testJob(t, 2)
	var attempts atomic.Int32
	sign := job.addUnit(cloudStageSignIn, "a", "", "", func(context.Context) error {
		if attempts.Add(1) == 1 {
			return errors.New("first time fails")
		}
		return nil
	})
	list := job.addUnit(cloudStageClusters, "a", "r1", "", func(context.Context) error { return nil })
	sign.next = []*cloudUnit{list}
	job.begin(sign)
	waitEnded(t, ended)
	if unitState(job, list.ID) != cloudUnitSkipped {
		t.Fatalf("list = %s before the retry", unitState(job, list.ID))
	}
	if job.retry([]string{list.ID}) {
		t.Fatal("a skipped unit was retried on its own")
	}
	if !job.retry([]string{sign.ID}) {
		t.Fatal("the failed unit was not retried")
	}
	waitEnded(t, ended)
	if unitState(job, sign.ID) != cloudUnitDone || unitState(job, list.ID) != cloudUnitDone {
		t.Fatalf("after the retry: sign-in %s, list %s", unitState(job, sign.ID), unitState(job, list.ID))
	}
}

func TestCloudJob_RetryAfterIdentityCancel(t *testing.T) {
	job, _, ended := testJob(t, 1)
	unit := job.addUnit(cloudStageClusters, "a", "r1", "", func(ctx context.Context) error { return ctx.Err() })
	job.cancelIdentity("fake", "a") // before it runs
	job.begin(unit)
	waitEnded(t, ended)
	if !job.retry([]string{unit.ID}) {
		t.Fatal("the cancelled unit was not retried")
	}
	waitEnded(t, ended)
	if got := unitState(job, unit.ID); got != cloudUnitDone {
		t.Fatalf("retried unit = %s: it kept the cancelled context", got)
	}
}

func TestCloudJob_APIDisabledIsSkipped(t *testing.T) {
	job, _, ended := testJob(t, 1)
	unit := job.addUnit(cloudStageClusters, "a", "p1", "", func(context.Context) error {
		return &cloudError{Class: cloudClassAPIDisabled, Message: "the API is not enabled"}
	})
	// The list of an identity's projects refused so is a failure: no scope
	// was skipped, the person must learn why.
	scopes := job.addUnit(cloudStageScopes, "a", "", "", func(context.Context) error {
		return &cloudError{Class: cloudClassAPIDisabled, Message: "the API is not enabled"}
	})
	job.begin(unit, scopes)
	waitEnded(t, ended)
	if got := unitState(job, unit.ID); got != cloudUnitSkipped {
		t.Fatalf("unit = %s, want skipped", got)
	}
	if got := unitState(job, scopes.ID); got != cloudUnitFailed {
		t.Fatalf("list of scopes = %s, want failed", got)
	}
}

func TestCloudJob_NoticeIsDone(t *testing.T) {
	job, _, ended := testJob(t, 1)
	unit := job.addUnit(cloudStageCredentials, "a", "p1", "k", func(context.Context) error {
		return &cloudNotice{Class: cloudNoticeVersionedPath, Message: "mind the path"}
	})
	next := job.addUnit(cloudStageWrite, "", "", "", func(context.Context) error { return nil })
	unit.next = []*cloudUnit{next}
	job.begin(unit)
	waitEnded(t, ended)
	for _, u := range job.snapshot().Units {
		if u.State != cloudUnitDone {
			t.Fatalf("unit %s = %s: a notice is a success", u.ID, u.State)
		}
		if u.ID == unit.ID && (u.Class != cloudNoticeVersionedPath || u.Message != "mind the path") {
			t.Fatalf("the notice is lost: %+v", u)
		}
	}
}

func TestCloudJob_EstimateCountsQuickSkips(t *testing.T) {
	job, _, _ := testJob(t, 1)
	job.mu.Lock()
	defer job.mu.Unlock()
	add := func(state string, ms int64) {
		job.units = append(job.units, &cloudUnit{CloudJobUnit: CloudJobUnit{State: state, DurationMs: ms}})
	}
	add(cloudUnitDone, 900)
	add(cloudUnitSkipped, 100) // ran: the API is off
	add(cloudUnitSkipped, 0)   // never ran: counts for nothing
	job.open = 2
	if got := job.estimate(); got != 1000 {
		t.Fatalf("estimate = %d ms, want 2 × 500", got)
	}
}

func TestCloudJob_EventsAndSnapshot(t *testing.T) {
	job, log, ended := testJob(t, 3)
	var units []*cloudUnit
	for i := 0; i < 20; i++ {
		key := string(rune('a' + i))
		units = append(units, job.addUnit(cloudStageClusters, "a", key, "", func(context.Context) error {
			job.addClusters([]CloudCluster{{Key: key, Name: key}})
			return nil
		}))
	}
	job.begin(units...)
	waitEnded(t, ended)
	deadline := time.Now().Add(3 * time.Second)
	for {
		events := log.all()
		if n := len(events); n > 0 && events[n-1].State == cloudJobDone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no final event")
		}
		time.Sleep(20 * time.Millisecond)
	}
	events := log.all()
	clusters := map[string]bool{}
	for i, event := range events {
		if event.Seq != uint64(i+1) {
			t.Fatalf("event %d has seq %d", i, event.Seq)
		}
		for _, c := range event.Clusters {
			clusters[c.Key] = true
		}
	}
	if len(events) > 15 {
		t.Errorf("%d events for 20 units: not coalesced", len(events))
	}
	snapshot := job.snapshot()
	if snapshot.Seq != events[len(events)-1].Seq || len(snapshot.Clusters) != 20 || len(clusters) != 20 {
		t.Fatalf("snapshot seq %d clusters %d, events carried %d clusters", snapshot.Seq, len(snapshot.Clusters), len(clusters))
	}
}

func TestCloudJob_Estimate(t *testing.T) {
	job, _, ended := testJob(t, 1)
	release := make(chan struct{})
	first := job.addUnit(cloudStageClusters, "a", "1", "", func(context.Context) error {
		time.Sleep(10 * time.Millisecond)
		return nil
	})
	second := job.addUnit(cloudStageClusters, "a", "2", "", func(context.Context) error {
		<-release
		return nil
	})
	if got := job.snapshot().EstimateMs; got != -1 {
		t.Fatalf("estimate before any unit ran = %d", got)
	}
	job.begin(first, second)
	deadline := time.Now().Add(3 * time.Second)
	for unitState(job, first.ID) != cloudUnitDone && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := job.snapshot().EstimateMs; got < 10 {
		t.Errorf("estimate with one unit left = %d ms, want about the first one's", got)
	}
	close(release)
	waitEnded(t, ended)
	if got := job.snapshot().EstimateMs; got != 0 {
		t.Errorf("estimate after the end = %d", got)
	}
}

func TestCloudJob_CancelWholeJob(t *testing.T) {
	job, _, ended := testJob(t, 1)
	started := make(chan struct{})
	unit := job.addUnit(cloudStageClusters, "a", "1", "", func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	job.begin(unit)
	<-started
	job.cancelIdentity("", "")
	waitEnded(t, ended)
	if s := job.snapshot(); s.State != cloudJobCancelled || s.Units[0].State != cloudUnitCancelled {
		t.Fatalf("state %s, unit %s", s.State, s.Units[0].State)
	}
	if job.retry([]string{unit.ID}) {
		t.Fatal("a cancelled job ran a unit again")
	}
}

// TestCloudJob_AddScoped: a scope gets one unit of a stage per identity,
// however often it is asked for; a running unit's additions run.
func TestCloudJob_AddScoped(t *testing.T) {
	job, _, ended := testJob(t, 2)
	var ran atomic.Int32
	run := func(string) func(context.Context) error {
		return func(context.Context) error {
			ran.Add(1)
			return nil
		}
	}
	first := job.addScoped("fake", cloudStageClusters, "a", []string{"r1", "r2", "r1"}, run)
	if len(first) != 2 || first[0].Scope != "r1" || first[1].Scope != "r2" || first[0].Provider != "fake" {
		t.Fatalf("first = %+v, want r1 and r2 once, in order", first)
	}
	lister := job.addUnit(cloudStageScopes, "a", "", "", func(context.Context) error {
		job.begin(job.addScoped("fake", cloudStageClusters, "a", []string{"r2", "r3"}, run)...)
		return nil
	})
	other := job.addScoped("fake", cloudStageClusters, "b", []string{"r1"}, run)
	twin := job.addScoped("other", cloudStageClusters, "a", []string{"r1"}, run)
	job.begin(append(append(append(first, lister), other...), twin...)...)
	waitEnded(t, ended)
	if got := ran.Load(); got != 5 {
		t.Fatalf("%d lists ran, want a's r1 r2 r3, b's r1 and the other cloud's a's r1", got)
	}
	if again := job.addScoped("fake", cloudStageClusters, "a", []string{"r1", "r3"}, run); len(again) != 0 {
		t.Fatalf("added again: %+v", again)
	}
	if once := job.addOnce("fake", cloudStageConfirm, "a", "r1", "k", run("")); once == nil {
		t.Fatal("addOnce added nothing new")
	}
	if again := job.addOnce("fake", cloudStageConfirm, "a", "r1", "k", run("")); again != nil {
		t.Fatalf("addOnce added again: %+v", again)
	}
}

// TestCloudJob_Ignored: the clusters a discovery adds are marked by its set,
// which can change while it runs; a job without the set keeps their marks.
func TestCloudJob_Ignored(t *testing.T) {
	job, log, _ := testJob(t, 1)
	keyed := func(clusters []CloudCluster) []CloudCluster {
		for i := range clusters {
			clusters[i].Key = fakeKey("a", clusters[i].Name)
		}
		return clusters
	}
	job.useIgnored(newCloudIgnored([]CloudIgnoredCluster{{Provider: "fake", ID: "id-one"}}))
	job.addClusters(keyed(fakeClusters("a", "r1", "one", "two")))
	marks := func() map[string]bool {
		out := map[string]bool{}
		for _, c := range job.snapshot().Clusters {
			out[c.Name] = c.Ignored
		}
		return out
	}
	if got := marks(); !reflect.DeepEqual(got, map[string]bool{"one": true, "two": false}) {
		t.Fatalf("marks = %v", got)
	}
	// The page follows the events: after one with the clusters as listed,
	// another carries the change alone.
	sentOne := func(ignored bool) func() bool {
		return func() bool {
			for _, e := range log.all() {
				for _, c := range e.Clusters {
					if c.Key == fakeKey("a", "one") && c.Ignored == ignored {
						return true
					}
				}
			}
			return false
		}
	}
	waitFor(t, sentOne(true))
	job.setIgnored("fake", "id-one", false)
	waitFor(t, sentOne(false))
	job.setIgnored("fake", "id-three", true)
	job.addClusters(keyed(fakeClusters("a", "r2", "three")))
	if got := marks(); !reflect.DeepEqual(got, map[string]bool{"one": false, "two": false, "three": true}) {
		t.Fatalf("marks after the change = %v", got)
	}

	write, _, _ := testJob(t, 1)
	clusters := fakeClusters("a", "r1", "one")
	clusters[0].Ignored = true
	write.addClusters(clusters)
	if !write.snapshot().Clusters[0].Ignored {
		t.Fatal("a job without the set dropped a cluster's mark")
	}
}
