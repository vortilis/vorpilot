// cloud_job.go — one job of the add-from-cloud wizard: units of work (an
// identity's sign-in check, the list of its scopes, a scope's cluster list, a
// cluster's entry), run by a few workers, watched by the page through a
// snapshot and events.
//
// A unit may wait for another: an identity's lists run once its sign-in check
// is done, and are skipped when it fails. A unit may also add units as it
// runs: the list of an identity's scopes adds a cluster list for each scope
// that has none yet, so running it again adds only what is new. Each unit
// names its cloud (a sync reaches several) and each identity of a cloud has a
// context of its own, so one can be cancelled while the others go on; a
// cancelled or failed unit can be run again. A job ends when no unit is open,
// one that had none to begin with too. Workers exist only while units are
// queued, at most the job's parallelism; the CLI processes they start are
// bounded again across jobs and providers (cloudProcesses).
//
// A discovery knows the clusters the person ignores (cloud_settings.go): a
// cluster it lists is marked by that set, which the person can change while
// the job runs.
//
// The page reads GetCloudJob (a snapshot) and listens to the job's channel.
// Every event carries a sequence number and the units and clusters changed
// since the last one, as whole records: applying one twice, or one the
// snapshot already holds, changes nothing, so the page subscribes, takes the
// snapshot and drops events not newer than it. Events are coalesced to a few
// per second. Neither carries a secret.
package backend

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Job kinds: the wizard's discovery and write, a sync of the entries the
// wizard wrote (cloud_sync.go) and the write of what a sync found
// (cloud_sync_write.go).
const (
	cloudJobDiscover  = "discover"
	cloudJobWrite     = "write"
	cloudJobSync      = "sync"
	cloudJobSyncWrite = "sync-write"
)

// Job states.
const (
	cloudJobRunning   = "running"
	cloudJobDone      = "done"
	cloudJobCancelled = "cancelled"
)

// Unit states.
const (
	cloudUnitPending   = "pending"
	cloudUnitRunning   = "running"
	cloudUnitDone      = "done"
	cloudUnitFailed    = "failed"
	cloudUnitSkipped   = "skipped"
	cloudUnitCancelled = "cancelled"
)

// Unit stages, in the order a job goes through them. A sync first asks each
// cloud's CLI which identities it knows, and ends confirming what its lists
// suggest.
const (
	cloudStageIdentities  = "identities"
	cloudStageSignIn      = "sign-in"
	cloudStageScopes      = "scopes"
	cloudStageClusters    = "clusters"
	cloudStageConfirm     = "confirm"
	cloudStageCredentials = "credentials"
	cloudStageWrite       = "write"
)

// cloudEventInterval spaces a job's events.
const cloudEventInterval = 250 * time.Millisecond

// CloudJobUnit is one unit of work as the page sees it.
type CloudJobUnit struct {
	ID string `json:"id"`
	// Provider is the unit's cloud: the job's, or each unit's own in a sync.
	Provider string `json:"provider"`
	Stage    string `json:"stage"`
	Identity string `json:"identity"`
	Scope    string `json:"scope"`
	// Cluster is the cluster's key, for credentials units, or the entry's
	// (cloudClusterKey of its marker) for a sync's confirm units.
	Cluster string `json:"cluster"`
	State   string `json:"state"`
	// Class and Message say why a unit failed or was skipped, or what a done
	// unit has to say (cloudNotice).
	Class      string `json:"class"`
	Message    string `json:"message"`
	DurationMs int64  `json:"durationMs"`
}

// CloudJobSnapshot is a job's whole state.
type CloudJobSnapshot struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Provider is the job's cloud; "" for a sync, which reaches every cloud.
	Provider string         `json:"provider"`
	State    string         `json:"state"`
	Seq      uint64         `json:"seq"`
	Units    []CloudJobUnit `json:"units"`
	// Clusters are those a discovery or a sync listed, or those a write writes.
	Clusters []CloudCluster    `json:"clusters"`
	Result   *CloudWriteResult `json:"result"`
	// Sync is what a finished sync found; nil while it runs.
	Sync *CloudSyncDiff `json:"sync"`
	// SourceJobID is a write's discovery or sync ("" for those).
	SourceJobID string `json:"sourceJobId"`
	// EstimateMs is the time left as the finished units suggest; -1 when unknown.
	EstimateMs int64 `json:"estimateMs"`
}

// CloudJobEvent is what changed since the job's previous event. Sync is the
// job's whole finding, nil while it runs (a retry runs it again).
type CloudJobEvent struct {
	Seq        uint64            `json:"seq"`
	State      string            `json:"state"`
	Units      []CloudJobUnit    `json:"units"`
	Clusters   []CloudCluster    `json:"clusters"`
	Result     *CloudWriteResult `json:"result"`
	Sync       *CloudSyncDiff    `json:"sync"`
	EstimateMs int64             `json:"estimateMs"`
}

// cloudUnit is a unit and what it does.
type cloudUnit struct {
	CloudJobUnit
	run func(ctx context.Context) error
	// next wait for this unit: queued when it is done, skipped when it is not.
	next    []*cloudUnit
	started time.Time
}

// cloudJob is one job. Its fields after mu are guarded by mu.
type cloudJob struct {
	id, kind, provider string
	// source is a write's discovery or sync job (set before the job begins).
	source   string
	parallel int
	ctx      context.Context
	cancel   context.CancelFunc
	now      func() time.Time
	emit     func(name string, data any)
	// onEnd runs (outside mu) each time the job's last open unit ends.
	onEnd func()
	// onUnitEnd runs under mu for every unit that ends (done, failed,
	// skipped or cancelled); it must not call the job.
	onUnitEnd func(*cloudUnit)
	// wg counts the running workers.
	wg sync.WaitGroup

	mu         sync.Mutex
	state      string
	seq        uint64
	units      []*cloudUnit
	byID       map[string]*cloudUnit
	queue      []*cloudUnit
	workers    int // running workers
	busy       int // workers running a unit
	open       int // units pending or running
	identities map[string]*identityRun
	clusters   []CloudCluster
	clusterAt  map[string]int
	// ignored marks the clusters addClusters adds; nil leaves their mark as
	// it comes (a write's clusters come from its discovery).
	ignored cloudIgnored
	result  *CloudWriteResult
	sync    *CloudSyncDiff
	changed jobChanges

	dirty     chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
}

// identityRun is an identity's context within a job.
type identityRun struct {
	ctx    context.Context
	cancel context.CancelFunc
}

// identityKey names an identity of a cloud within a job: the same name can
// be an AWS profile and a gcloud account.
func identityKey(provider, identity string) string {
	return provider + "\x00" + identity
}

// jobChanges is what changed since the last event.
type jobChanges struct {
	units    map[string]bool
	clusters map[string]bool
	any      bool
}

// newCloudJob makes a job under parent; it emits on "cloud:job:<id>".
func newCloudJob(parent context.Context, id, kind, provider string, parallel int, now func() time.Time, emit func(string, any)) *cloudJob {
	ctx, cancel := context.WithCancel(parent)
	j := &cloudJob{
		id: id, kind: kind, provider: provider, parallel: max(1, parallel),
		ctx: ctx, cancel: cancel, now: now, emit: emit, onEnd: func() {}, onUnitEnd: func(*cloudUnit) {},
		state: cloudJobRunning, byID: map[string]*cloudUnit{}, identities: map[string]*identityRun{},
		clusterAt: map[string]int{}, changed: newJobChanges(),
		dirty: make(chan struct{}, 1), closed: make(chan struct{}),
	}
	go j.emitLoop(cloudEventInterval)
	return j
}

func newJobChanges() jobChanges {
	return jobChanges{units: map[string]bool{}, clusters: map[string]bool{}}
}

// eventName is the job's event channel.
func (j *cloudJob) eventName() string { return "cloud:job:" + j.id }

// addUnit adds a unit of the job's cloud; it runs once begin queues it or
// its parent is done.
func (j *cloudJob) addUnit(stage, identity, scope, cluster string, run func(context.Context) error) *cloudUnit {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.addUnitLocked(j.provider, stage, identity, scope, cluster, run)
}

// addUnitFor adds a unit of provider (a sync's write reaches several clouds).
func (j *cloudJob) addUnitFor(provider, stage, identity, scope, cluster string, run func(context.Context) error) *cloudUnit {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.addUnitLocked(provider, stage, identity, scope, cluster, run)
}

// addOnce adds a unit of provider unless the job has one of the same cloud,
// stage, identity, scope and cluster; nil when it has. A unit run again adds
// what it adds once.
func (j *cloudJob) addOnce(provider, stage, identity, scope, cluster string, run func(context.Context) error) *cloudUnit {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, u := range j.units {
		if u.Provider == provider && u.Stage == stage && u.Identity == identity && u.Scope == scope && u.Cluster == cluster {
			return nil
		}
	}
	return j.addUnitLocked(provider, stage, identity, scope, cluster, run)
}

// addScoped adds, in order, a unit of stage for each of scopes that
// provider's identity has no such unit for yet, and returns the new ones; run
// makes a scope's func. Units a running unit adds go to begin; none is added
// twice, however often the unit runs.
func (j *cloudJob) addScoped(provider, stage, identity string, scopes []string, run func(scope string) func(context.Context) error) []*cloudUnit {
	j.mu.Lock()
	defer j.mu.Unlock()
	have := map[string]bool{}
	for _, u := range j.units {
		if u.Provider == provider && u.Stage == stage && u.Identity == identity {
			have[u.Scope] = true
		}
	}
	var added []*cloudUnit
	for _, scope := range scopes {
		if have[scope] {
			continue
		}
		have[scope] = true
		added = append(added, j.addUnitLocked(provider, stage, identity, scope, "", run(scope)))
	}
	return added
}

// addUnitLocked adds a unit of provider. Holds mu.
func (j *cloudJob) addUnitLocked(provider, stage, identity, scope, cluster string, run func(context.Context) error) *cloudUnit {
	u := &cloudUnit{
		CloudJobUnit: CloudJobUnit{
			ID: fmt.Sprintf("u%d", len(j.units)+1), Provider: provider, Stage: stage, Identity: identity,
			Scope: scope, Cluster: cluster, State: cloudUnitPending,
		},
		run: run,
	}
	j.units = append(j.units, u)
	j.byID[u.ID] = u
	j.open++
	j.markUnit(u)
	return u
}

// begin queues units (the ones nothing waits for). A job left with no open
// unit ends here: one that had nothing to do (a sync whose every entry is of
// a cloud this version does not know) would otherwise run forever.
func (j *cloudJob) begin(units ...*cloudUnit) {
	j.mu.Lock()
	j.queueUnits(units)
	ended := j.endIfIdle()
	j.mu.Unlock()
	if ended {
		j.onEnd()
	}
}

// queueUnits puts pending units in the queue and starts workers while the
// idle ones are fewer than the queued units. Holds mu.
func (j *cloudJob) queueUnits(units []*cloudUnit) {
	j.queue = append(j.queue, units...)
	for j.workers < j.parallel && j.workers-j.busy < len(j.queue) {
		j.workers++
		j.wg.Add(1)
		go j.work()
	}
	j.notify()
}

// work runs queued units until the queue is empty.
func (j *cloudJob) work() {
	defer j.wg.Done()
	for {
		u, ctx := j.take()
		if u == nil {
			return
		}
		var err error
		if ctx.Err() != nil {
			err = context.Canceled
		} else {
			err = u.run(ctx)
		}
		j.complete(u, err, ctx)
	}
}

// take pops a unit and marks it running; nil when the queue is empty, and
// the worker leaves.
func (j *cloudJob) take() (*cloudUnit, context.Context) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.queue) == 0 {
		j.workers--
		return nil, nil
	}
	u := j.queue[0]
	j.queue = j.queue[1:]
	j.busy++
	u.State, u.started = cloudUnitRunning, j.now()
	j.markUnit(u)
	return u, j.identityCtx(identityKey(u.Provider, u.Identity))
}

// identityCtx is the context of the identity of key (identityKey); a retry
// replaces a cancelled one. Holds mu.
func (j *cloudJob) identityCtx(key string) context.Context {
	run := j.identities[key]
	if run == nil {
		ctx, cancel := context.WithCancel(j.ctx)
		run = &identityRun{ctx: ctx, cancel: cancel}
		j.identities[key] = run
	}
	return run.ctx
}

// complete records how u ended and queues or skips what waits for it.
func (j *cloudJob) complete(u *cloudUnit, err error, ctx context.Context) {
	j.mu.Lock()
	j.busy--
	u.DurationMs = j.now().Sub(u.started).Milliseconds()
	j.settle(u, err, ctx)
	j.open--
	j.markUnit(u)
	j.onUnitEnd(u)
	if u.State == cloudUnitDone {
		j.queueUnits(u.next)
	} else {
		j.skipWaiting(u)
	}
	ended := j.endIfIdle()
	j.mu.Unlock()
	if ended {
		j.onEnd()
	}
}

// settle sets u's state, class and message from err. Holds mu.
func (j *cloudJob) settle(u *cloudUnit, err error, ctx context.Context) {
	var notice *cloudNotice
	switch {
	case err == nil:
		u.State, u.Class, u.Message = cloudUnitDone, "", ""
		return
	case errors.As(err, &notice):
		u.State, u.Class, u.Message = cloudUnitDone, notice.Class, notice.Message
		return
	}
	class, message := classifyCloudError(err)
	switch {
	case ctx.Err() != nil:
		u.State, class, message = cloudUnitCancelled, cloudClassCancelled, "cancelled"
	case class == cloudClassAPIDisabled && u.Stage == cloudStageClusters:
		// A scope without the API (a project, a region not enabled): nothing
		// listed, but nothing known either, so not a success; and not a
		// failure. Any other stage refused so fails, with its reason and a
		// retry (an identity's list of projects with the API off).
		u.State = cloudUnitSkipped
	default:
		u.State = cloudUnitFailed
	}
	u.Class, u.Message = class, message
}

// skipWaiting skips, transitively, what waits for u, which did not succeed. Holds mu.
func (j *cloudJob) skipWaiting(u *cloudUnit) {
	for _, next := range u.next {
		if next.State != cloudUnitPending {
			continue
		}
		next.State, next.Class = cloudUnitSkipped, u.Class
		next.Message = "not run: the " + u.Stage + " step did not succeed"
		j.open--
		j.markUnit(next)
		j.onUnitEnd(next)
		j.skipWaiting(next)
	}
}

// endIfIdle ends the job when no unit is open. Holds mu.
func (j *cloudJob) endIfIdle() bool {
	if j.open > 0 || j.state != cloudJobRunning {
		return false
	}
	j.state = cloudJobDone
	if j.ctx.Err() != nil {
		j.state = cloudJobCancelled
	}
	j.changed.any = true
	j.notify()
	return true
}

// cancelIdentity cancels the units of provider's identity: the running ones
// through their context, the queued ones at once (identity "" cancels the
// whole job).
func (j *cloudJob) cancelIdentity(provider, identity string) {
	if identity == "" {
		j.cancel()
		return
	}
	key := identityKey(provider, identity)
	j.mu.Lock()
	j.identityCtx(key) // a unit taken later must see the cancel too
	j.identities[key].cancel()
	kept := j.queue[:0]
	for _, u := range j.queue {
		if u.Provider != provider || u.Identity != identity {
			kept = append(kept, u)
			continue
		}
		u.State, u.Class, u.Message = cloudUnitCancelled, cloudClassCancelled, "cancelled"
		j.open--
		j.markUnit(u)
		j.onUnitEnd(u)
		j.skipWaiting(u)
	}
	j.queue = kept
	ended := j.endIfIdle()
	j.mu.Unlock()
	if ended {
		j.onEnd()
	}
}

// retry runs failed and cancelled units again; false when none could be
// (the job was cancelled, or none of ids is such a unit).
func (j *cloudJob) retry(ids []string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.ctx.Err() != nil {
		return false
	}
	var again []*cloudUnit
	for _, id := range ids {
		u := j.byID[id]
		if u == nil || (u.State != cloudUnitFailed && u.State != cloudUnitCancelled) {
			continue
		}
		if key := identityKey(u.Provider, u.Identity); j.identities[key] != nil && j.identities[key].ctx.Err() != nil {
			delete(j.identities, key) // cancelled before: a fresh context
		}
		u.State, u.Class, u.Message = cloudUnitPending, "", ""
		j.open++
		j.markUnit(u)
		j.reopenWaiting(u)
		again = append(again, u)
	}
	if len(again) == 0 {
		return false
	}
	j.state = cloudJobRunning
	j.sync = nil // found anew once the job ends again
	j.changed.any = true
	j.queueUnits(again)
	return true
}

// reopenWaiting makes skipped units waiting for u pending again. Holds mu.
func (j *cloudJob) reopenWaiting(u *cloudUnit) {
	for _, next := range u.next {
		if next.State != cloudUnitSkipped && next.State != cloudUnitCancelled {
			continue
		}
		next.State, next.Class, next.Message = cloudUnitPending, "", ""
		j.open++
		j.markUnit(next)
		j.reopenWaiting(next)
	}
}

// addClusters adds or replaces clusters by key, marking the ignored ones
// when the job knows them.
func (j *cloudJob) addClusters(clusters []CloudCluster) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, c := range clusters {
		if j.ignored != nil {
			c.Ignored = j.ignored.has(c.Provider, c.ID)
		}
		if i, ok := j.clusterAt[c.Key]; ok {
			j.clusters[i] = c
		} else {
			j.clusterAt[c.Key] = len(j.clusters)
			j.clusters = append(j.clusters, c)
		}
		j.changed.clusters[c.Key] = true
		j.changed.any = true
	}
	j.notify()
}

// useIgnored sets the ignored clusters the job marks those it lists by.
func (j *cloudJob) useIgnored(ignored cloudIgnored) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.ignored = ignored
}

// setIgnored marks provider's cluster id ignored or not: among the clusters
// the job holds, and among those it lists from now on (when it knows the set).
func (j *cloudJob) setIgnored(provider, id string, on bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.ignored != nil {
		j.ignored.set(provider, id, on)
	}
	for i := range j.clusters {
		c := &j.clusters[i]
		if c.Provider == provider && c.ID == id && c.Ignored != on {
			c.Ignored = on
			j.changed.clusters[c.Key] = true
			j.changed.any = true
		}
	}
	j.notify()
}

// setResult records a write job's result.
func (j *cloudJob) setResult(result *CloudWriteResult) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.result = result
	j.changed.any = true
	j.notify()
}

// setSync records what a sync found, unless the job runs again meanwhile (a
// retry): its finding then waits for its next end.
func (j *cloudJob) setSync(diff *CloudSyncDiff) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.state == cloudJobRunning {
		return
	}
	j.sync = diff
	j.changed.any = true
	j.notify()
}

// markUnit notes u changed. Holds mu.
func (j *cloudJob) markUnit(u *cloudUnit) {
	j.changed.units[u.ID] = true
	j.changed.any = true
	j.notify()
}

// notify wakes the event loop without blocking.
func (j *cloudJob) notify() {
	select {
	case j.dirty <- struct{}{}:
	default:
	}
}

// close stops the job's events (its units may still be ending).
func (j *cloudJob) close() {
	j.closeOnce.Do(func() { close(j.closed) })
}

// emitLoop sends coalesced events until close, at most one per interval.
func (j *cloudJob) emitLoop(interval time.Duration) {
	for {
		select {
		case <-j.dirty:
			j.flush()
			select {
			case <-time.After(interval):
			case <-j.closed:
				return
			}
		case <-j.closed:
			return
		}
	}
}

// flush emits what changed since the last event, if anything did.
func (j *cloudJob) flush() {
	j.mu.Lock()
	if !j.changed.any {
		j.mu.Unlock()
		return
	}
	j.seq++
	event := CloudJobEvent{Seq: j.seq, State: j.state, Result: j.result, Sync: j.sync, EstimateMs: j.estimate()}
	for _, u := range j.units {
		if j.changed.units[u.ID] {
			event.Units = append(event.Units, u.CloudJobUnit)
		}
	}
	for _, c := range j.clusters {
		if j.changed.clusters[c.Key] {
			event.Clusters = append(event.Clusters, c)
		}
	}
	j.changed = newJobChanges()
	j.mu.Unlock()
	j.emit(j.eventName(), event)
}

// snapshot is the job's whole state; Seq is that of the last event sent.
func (j *cloudJob) snapshot() CloudJobSnapshot {
	j.mu.Lock()
	defer j.mu.Unlock()
	s := CloudJobSnapshot{
		ID: j.id, Kind: j.kind, Provider: j.provider, State: j.state, Seq: j.seq,
		Units: make([]CloudJobUnit, 0, len(j.units)), Clusters: append([]CloudCluster{}, j.clusters...),
		Result: j.result, Sync: j.sync, SourceJobID: j.source, EstimateMs: j.estimate(),
	}
	for _, u := range j.units {
		s.Units = append(s.Units, u.CloudJobUnit)
	}
	return s
}

// estimate is the time left: the mean duration of the units that ran times
// the open units, over the parallelism; -1 before any unit ran. The mean
// takes in the quick ones that ran and were skipped (a project without the
// API answers at once): the open units will have about the same share of
// them, so leaving them out would overstate the rest. A unit skipped without
// running has no duration and counts for nothing. Holds mu.
func (j *cloudJob) estimate() int64 {
	if j.open == 0 {
		return 0
	}
	var total, count int64
	for _, u := range j.units {
		ran := u.State == cloudUnitDone || u.State == cloudUnitFailed || u.State == cloudUnitSkipped
		if ran && u.DurationMs > 0 {
			total += u.DurationMs
			count++
		}
	}
	if count == 0 {
		return -1
	}
	return total / count * int64(j.open) / int64(j.parallel)
}

// running tells whether any unit is open.
func (j *cloudJob) running() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.state == cloudJobRunning
}

// wait waits for the job's workers to leave, at most timeout; false when
// some are still running.
func (j *cloudJob) wait(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		j.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}
