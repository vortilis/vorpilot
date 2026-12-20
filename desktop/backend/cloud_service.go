// cloud_service.go — the add-from-cloud wizard in the app: its providers, the
// CLI runner and its process limits, the shell's cloud variables, one job at
// a time, one sign-in at a time, and their end when the app quits.
//
// A discovery job checks each chosen identity's sign-in and lists its chosen
// scopes, or all of them; it marks the clusters the person ignores
// (cloud_settings.go). A write job has the CLI write each chosen cluster's
// entry into the job's private directory, prepares the entries
// (cloud_entries.go) and adds them to the target file in one edit
// (kubeconfig_edit_cloud.go), then puts the file in the selection
// (cloud_write.go). Starting a job ends the one
// before; a finished job stays readable for cloudJobTTL, so the page finds it
// again after it was left. A write keeps the clusters of the discovery it
// replaced, so a refused write (a file changed meanwhile) can be previewed
// and written again, and more of them written after it, without listing
// everything anew. Closing the write keeps them for another cloudJobTTL; a
// new discovery, closing the discovery, or the end of that time lets them go.
//
// Every CLI the wizard starts — in a job or in a direct call (tools,
// identities, scopes, sign-in) — runs on the wizard's context and is counted:
// stop, when the app quits, kills them all and waits a moment for them, and
// nothing starts after it.
package backend

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"
)

// Bounds of the wizard's state.
const (
	cloudJobTTL   = 30 * time.Minute
	cloudStopWait = time.Second
	// cloudStaleDirAge: a younger directory may belong to another running
	// copy of the app (macOS can run two).
	cloudStaleDirAge  = 24 * time.Hour
	cloudDirPrefix    = "vorpilot-cloud-"
	cloudEntryMaxSize = 1 << 20
)

// Refusals of the wizard's bindings, each with the class the page acts on
// (cloud_bindings.go hands them over as "<class>: <sentence>").
var (
	errCloudProvider         = &cloudError{Class: "provider-unavailable", Message: "this cloud is not available"}
	errCloudNoJob            = &cloudError{Class: "no-job", Message: "that job is no longer here"}
	errCloudJobRunning       = &cloudError{Class: "job-running", Message: "another job is running"}
	errCloudSignInActive     = &cloudError{Class: "sign-in-active", Message: "a sign-in is already running"}
	errCloudRequest          = &cloudError{Class: "request", Message: "the request names nothing to do"}
	errCloudDiscoveryRunning = &cloudError{Class: "discovery-running", Message: "the clusters are still being listed"}
	errCloudNoPreview        = &cloudError{Class: "no-preview", Message: "preview the write first"}
	errCloudStopped          = &cloudError{Class: "stopped", Message: "the app is quitting"}
)

// cloudService is the wizard's state. Fields after mu are guarded by it.
type cloudService struct {
	providers map[string]cloudProvider
	runner    *cloudRunner
	shell     *cloudShellEnv
	procs     *cloudProcesses
	editor    *kubeconfigEditor
	emit      func(string, any)
	now       func() time.Time
	lookPath  func(string) (string, error)
	ttl       time.Duration
	tempDir   string

	ctx       context.Context
	cancel    context.CancelFunc
	startOnce sync.Once
	// calls counts the direct calls running CLIs (not a job's).
	calls sync.WaitGroup
	// ignoreMu keeps each change of the ignored clusters whole, saved and
	// applied, so two at once leave config.json and the jobs agreeing.
	ignoreMu sync.Mutex

	mu           sync.Mutex
	job          *cloudJob
	jobDir       string
	jobTimer     *time.Timer
	signInCancel context.CancelFunc
	// signInStates are the identities' sign-in states as read, by target
	// (cloud_context_signin.go); nil before the first.
	signInStates map[string]cloudSignInStateRead
	// syncRun is the active job's sync state, when it is a sync (cloud_sync.go).
	syncRun *cloudSync
	// discovered are the clusters of the discovery or sync a write replaced.
	discovered *cloudDiscovered
	// discoveredTimer forgets discovered once no write holds it for the TTL.
	discoveredTimer *time.Timer
}

// cloudDiscovered is a finished discovery's or sync's clusters, by its job's
// id, and a sync's state.
type cloudDiscovered struct {
	jobID    string
	clusters []CloudCluster
	sync     *cloudSync // nil for a discovery
}

func newCloudService(providers map[string]cloudProvider, editor *kubeconfigEditor, emit func(string, any)) *cloudService {
	ctx, cancel := context.WithCancel(context.Background())
	shell := newCloudShellEnv()
	return &cloudService{
		providers: providers, runner: newCloudRunner(shell), shell: shell, procs: newCloudProcesses(providers),
		editor: editor, emit: emit, now: time.Now, lookPath: exec.LookPath, ttl: cloudJobTTL,
		tempDir: os.TempDir(), ctx: ctx, cancel: cancel,
	}
}

// cloudProviders are the clouds the wizard knows, by the name the page uses.
func cloudProviders() map[string]cloudProvider {
	return map[string]cloudProvider{awsProvider: newAWSCloud(), gcpProvider: newGCPCloud()}
}

// begin does, once, the removal of directories crashed runs left. It runs at
// the wizard's first call rather than at the app's start, which it would slow.
// The shell's variables come from the read at the start (cloud_shellenv.go).
func (s *cloudService) begin() {
	s.startOnce.Do(func() {
		removeStaleCloudDirs(s.tempDir, s.now())
	})
}

// removeStaleCloudDirs removes the wizard's directories older than
// cloudStaleDirAge: a crash can leave one, possibly holding a cluster's key.
func removeStaleCloudDirs(dir string, now time.Time) {
	matches, _ := filepath.Glob(filepath.Join(dir, cloudDirPrefix+"*"))
	for _, match := range matches {
		if info, err := os.Stat(match); err == nil && info.IsDir() && now.Sub(info.ModTime()) > cloudStaleDirAge {
			_ = os.RemoveAll(match)
		}
	}
}

// provider is the named provider; it also begins the wizard (begin).
func (s *cloudService) provider(name string) (cloudProvider, error) {
	s.begin()
	if p := s.providers[name]; p != nil {
		return p, nil
	}
	return nil, errCloudProvider
}

// withScratch runs fn, counted as a direct call, with a caller of provider
// whose calls get a private, throw-away KUBECONFIG. Refused once stopped.
func (s *cloudService) withScratch(provider string, fn func(cloudCaller) error) error {
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		return errCloudStopped
	}
	s.calls.Add(1) // under mu: stop cancels under mu, then waits
	s.mu.Unlock()
	defer s.calls.Done()
	dir, err := os.MkdirTemp(s.tempDir, cloudDirPrefix)
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	return fn(s.caller(provider, filepath.Join(dir, "kubeconfig")))
}

// caller is provider's caller whose calls without a KUBECONFIG get scratch.
func (s *cloudService) caller(provider, scratch string) cloudCaller {
	call := s.procs.caller(s.runner, provider)
	return func(ctx context.Context, c cloudCall) (cloudResult, error) {
		if c.Kubeconfig == "" {
			c.Kubeconfig = scratch
		}
		return call(ctx, c)
	}
}

// infos are the providers' tools, in name order.
func (s *cloudService) infos() []CloudProviderInfo {
	s.begin()
	names := make([]string, 0, len(s.providers))
	for name := range s.providers {
		names = append(names, name)
	}
	sort.Strings(names)
	infos := make([]CloudProviderInfo, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = s.withScratch(name, func(call cloudCaller) error {
				infos[i] = s.providers[name].info(s.ctx, call)
				return nil
			})
		}()
	}
	wg.Wait()
	return infos
}

// identities lists provider's identities.
func (s *cloudService) identities(provider string) (CloudIdentities, error) {
	p, err := s.provider(provider)
	if err != nil {
		return CloudIdentities{}, err
	}
	var out CloudIdentities
	err = s.withScratch(provider, func(call cloudCaller) error {
		out, err = p.identities(s.ctx, call, s.shell.values(s.ctx))
		return err
	})
	return out, err
}

// scopes lists identity's scopes.
func (s *cloudService) scopes(provider, identity string) ([]CloudScope, error) {
	p, err := s.provider(provider)
	if err != nil {
		return nil, err
	}
	var out []CloudScope
	err = s.withScratch(provider, func(call cloudCaller) error {
		out, err = p.scopes(s.ctx, call, identity, s.shell.values(s.ctx))
		return err
	})
	return out, err
}

// signIn runs identity's interactive sign-in; one at a time.
func (s *cloudService) signIn(provider, identity string) error {
	return s.runSignIn(provider, func(ctx context.Context, p cloudProvider, call cloudCaller) error {
		return p.signIn(ctx, call, identity)
	})
}

// runSignIn runs fn as the one sign-in at a time, which cancelSignIn ends:
// the wizard's and a cluster page's (cloud_context_signin.go) alike.
func (s *cloudService) runSignIn(provider string, fn func(context.Context, cloudProvider, cloudCaller) error) error {
	p, err := s.provider(provider)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.signInCancel != nil {
		s.mu.Unlock()
		return errCloudSignInActive
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.signInCancel = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.signInCancel = nil
		s.mu.Unlock()
		cancel()
	}()
	return s.withScratch(provider, func(call cloudCaller) error {
		return fn(ctx, p, call)
	})
}

// cancelSignIn ends the running sign-in, if any.
func (s *cloudService) cancelSignIn() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.signInCancel != nil {
		s.signInCancel()
	}
}

// installJob makes kind's job the active one, ending the one before; the
// job gets a private directory. Refused while another job runs. A write
// keeps the clusters of the discovery or sync it replaces (source), and a
// sync's state; a discovery or a sync forgets them (the wizard's and a
// sync's work do not mix), and knows the ignored clusters as config.json
// holds them now: read under mu, so a change setIgnored saved is either read
// here or applied to this job after (it applies under mu).
func (s *cloudService) installJob(kind, provider string, parallel int, source string) (*cloudJob, string, error) {
	dir, err := os.MkdirTemp(s.tempDir, cloudDirPrefix)
	if err != nil {
		return nil, "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.installRefusalLocked(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, "", err
	}
	lists := kind == cloudJobDiscover || kind == cloudJobSync
	switch {
	case lists:
		s.setDiscoveredLocked(nil)
	case s.job != nil && (s.job.kind == cloudJobDiscover || s.job.kind == cloudJobSync):
		var state *cloudSync
		if s.job.kind == cloudJobSync {
			state = s.syncRun
		}
		s.setDiscoveredLocked(&cloudDiscovered{jobID: s.job.id, clusters: s.job.snapshot().Clusters, sync: state})
	default:
		s.setDiscoveredLocked(s.discovered) // a write held by the new one again
	}
	s.dropLocked()
	job := newCloudJob(s.ctx, newEditID(), kind, provider, parallel, s.now, s.emit)
	if lists {
		job.useIgnored(newCloudIgnored(readCloudIgnored()))
	}
	job.source = source
	job.onEnd = func() { s.armTTL(job) }
	s.job, s.jobDir = job, dir
	return job, dir, nil
}

// installRefusalLocked says why no job may start now. Holds mu.
func (s *cloudService) installRefusalLocked() error {
	switch {
	case s.ctx.Err() != nil:
		return errCloudStopped
	case s.job != nil && s.job.running():
		return errCloudJobRunning
	}
	return nil
}

// armTTL drops job once it has stayed finished for the TTL.
func (s *cloudService) armTTL(job *cloudJob) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job != job {
		return
	}
	if s.jobTimer != nil {
		s.jobTimer.Stop()
	}
	s.jobTimer = time.AfterFunc(s.ttl, func() { s.expireJob(job.id) })
}

// activeJob is the job with id, or errCloudNoJob.
func (s *cloudService) activeJob(id string) (*cloudJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job == nil || s.job.id != id {
		return nil, errCloudNoJob
	}
	return s.job, nil
}

// activeJobID is the id of the job the page can still read ("" for none).
func (s *cloudService) activeJobID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job == nil {
		return ""
	}
	return s.job.id
}

// discoveredClusters are the clusters of the finished discovery jobID: the
// active job, or the one a write replaced (never a sync's: its write is its own).
func (s *cloudService) discoveredClusters(jobID string) ([]CloudCluster, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.discovered != nil && s.discovered.jobID == jobID && s.discovered.sync == nil {
		return s.discovered.clusters, nil
	}
	if s.job == nil || s.job.id != jobID || s.job.kind != cloudJobDiscover {
		return nil, errCloudNoJob
	}
	snapshot := s.job.snapshot()
	if snapshot.State == cloudJobRunning {
		return nil, errCloudDiscoveryRunning
	}
	return snapshot.Clusters, nil
}

// retry runs a discovery's or a sync's failed units again.
func (s *cloudService) retry(id string, units []string) error {
	job, err := s.activeJob(id)
	if err != nil {
		return err
	}
	if (job.kind != cloudJobDiscover && job.kind != cloudJobSync) || !job.retry(units) {
		return errCloudRequest
	}
	s.mu.Lock()
	if s.jobTimer != nil {
		s.jobTimer.Stop()
	}
	s.mu.Unlock()
	return nil
}

// closeJob ends and forgets the job with id. Closing a write keeps the
// clusters of its discovery, which the page goes back to; closing that
// discovery (by its id) forgets them.
func (s *cloudService) closeJob(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.discovered != nil && s.discovered.jobID == id {
		s.setDiscoveredLocked(nil)
	}
	if s.job != nil && s.job.id == id {
		s.dropLocked()
		if s.discovered != nil {
			s.armDiscoveredLocked() // no job holds them now
		}
	}
}

// expireJob forgets the job with id, finished for the TTL, and the clusters
// it kept: the page that held them is long gone.
func (s *cloudService) expireJob(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job != nil && s.job.id == id {
		s.dropLocked()
		s.setDiscoveredLocked(nil)
	}
}

// setDiscoveredLocked keeps d as the replaced discovery's clusters, held by
// the active job from now on: the time that would forget them stops. Holds mu.
func (s *cloudService) setDiscoveredLocked(d *cloudDiscovered) {
	if s.discoveredTimer != nil {
		s.discoveredTimer.Stop()
		s.discoveredTimer = nil
	}
	s.discovered = d
}

// armDiscoveredLocked forgets the kept clusters after the TTL, unless a job
// holds them again by then. The timer acts only while it is still the armed
// one: a job that held them again as it fired (Stop came too late) stopped it
// in vain. Holds mu.
func (s *cloudService) armDiscoveredLocked() {
	var timer *time.Timer
	timer = time.AfterFunc(s.ttl, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.discoveredTimer == timer { // set before mu was let go: the callback waited for it
			s.discovered, s.discoveredTimer = nil, nil
		}
	})
	s.discoveredTimer = timer
}

// dropLocked ends the active job: its CLIs are killed, its events stop, its
// directory goes once its workers left. Holds mu.
func (s *cloudService) dropLocked() {
	if s.job == nil {
		return
	}
	if s.jobTimer != nil {
		s.jobTimer.Stop()
		s.jobTimer = nil
	}
	job, dir := s.job, s.jobDir
	s.job, s.jobDir, s.syncRun = nil, "", nil
	job.cancel()
	job.close()
	go func() {
		job.wait(cloudStopWait * 5)
		_ = os.RemoveAll(dir)
	}()
}

// stop ends everything the wizard runs, waiting a moment for the CLIs to go.
func (s *cloudService) stop() {
	s.mu.Lock()
	s.cancel() // under mu: no direct call is counted after it
	job, dir := s.job, s.jobDir
	s.job, s.jobDir, s.syncRun = nil, "", nil
	s.setDiscoveredLocked(nil)
	if s.jobTimer != nil {
		s.jobTimer.Stop()
	}
	s.mu.Unlock()
	deadline := time.Now().Add(cloudStopWait)
	if job != nil {
		job.wait(cloudStopWait)
		job.close()
		_ = os.RemoveAll(dir)
	}
	done := make(chan struct{})
	go func() {
		s.calls.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Until(deadline)):
	}
}

// startDiscovery starts a job checking each identity's sign-in and listing
// its scopes: the chosen ones and, for an identity with AllScopes, every one
// its CLI lists once the check is done (a stage of its own, so scopes added
// to the cloud since are listed too). An identity to remember is kept as a
// connection once its check passes. It returns the job's id.
func (s *cloudService) startDiscovery(req CloudDiscoveryRequest) (string, error) {
	p, err := s.provider(req.Provider)
	if err != nil {
		return "", err
	}
	if !req.valid() {
		return "", errCloudRequest
	}
	known := s.readKnown()
	job, dir, err := s.installJob(cloudJobDiscover, req.Provider, p.processLimit(), "")
	if err != nil {
		return "", err
	}
	run := &cloudDiscoveryRun{
		s: s, job: job, provider: req.Provider, p: p, call: s.caller(req.Provider, filepath.Join(dir, "kubeconfig")), known: known,
	}
	var first []*cloudUnit
	for _, item := range req.Identities {
		identity := item.Identity
		connection := CloudConnection{Provider: req.Provider, Identity: identity, AllScopes: item.AllScopes, Scopes: item.Scopes}
		remember := item.Remember
		check := job.addUnit(cloudStageSignIn, identity, "", "", func(ctx context.Context) error {
			err := p.checkSignIn(ctx, run.call, identity)
			if remember {
				err = rememberAfter(connection, err)
			}
			return err
		})
		if item.AllScopes {
			// First in the queue: the lists it adds are most of the work.
			check.next = append(check.next, job.addUnit(cloudStageScopes, identity, "", "", func(ctx context.Context) error {
				return run.listScopes(ctx, identity)
			}))
		}
		check.next = append(check.next, run.addLists(identity, item.Scopes)...)
		first = append(first, check)
	}
	job.begin(first...)
	return job.id, nil
}

// cloudDiscoveryRun is what the units of one cloud share in a discovery or
// a sync.
type cloudDiscoveryRun struct {
	s        *cloudService
	job      *cloudJob
	provider string
	p        cloudProvider
	call     cloudCaller
	// known is what the files held of added clusters when the job started.
	known cloudKnown
	// listed, when set (a sync), runs in a list's unit once the list came
	// whole, with its clusters as the job keeps them.
	listed func(ctx context.Context, identity, scope string, clusters []CloudCluster)
}

// addLists adds a cluster list of identity for each of scopes that has none
// yet, and returns the new ones (not queued).
func (r *cloudDiscoveryRun) addLists(identity string, scopes []string) []*cloudUnit {
	return r.job.addScoped(r.provider, cloudStageClusters, identity, scopes, func(scope string) func(context.Context) error {
		return func(ctx context.Context) error { return r.listClusters(ctx, identity, scope) }
	})
}

// listScopes lists identity's scopes and queues a cluster list of each one
// that has none yet: run again, it adds only the scopes that are new.
func (r *cloudDiscoveryRun) listScopes(ctx context.Context, identity string) error {
	scopes, err := r.p.scopes(ctx, r.call, identity, r.s.shell.values(ctx))
	if err != nil {
		return err
	}
	ids := make([]string, len(scopes))
	for i, scope := range scopes {
		ids[i] = scope.ID
	}
	r.job.begin(r.addLists(identity, ids)...)
	return nil
}

// listClusters lists one scope into the job, marking what the files hold
// already (the job marks the ignored ones). An incomplete list (some
// locations did not answer) still adds what came, and its unit fails so it
// can be run again.
func (r *cloudDiscoveryRun) listClusters(ctx context.Context, identity, scope string) error {
	clusters, err := r.p.clusters(ctx, r.call, identity, scope)
	if err != nil {
		if class, _ := classifyCloudError(err); class != cloudClassIncomplete {
			return err
		}
	}
	for i := range clusters {
		c := &clusters[i]
		c.Identity = identity
		c.Key = cloudClusterKey(c.Provider, identity, c.ID)
		c.Added = r.known.added(*c)
	}
	r.job.addClusters(clusters)
	if err == nil && r.listed != nil {
		r.listed(ctx, identity, scope, clusters)
	}
	return err
}

// cloudClusterKey is a cluster's key in a job (CloudCluster.Key).
func cloudClusterKey(provider, identity, id string) string {
	return provider + ":" + strconv.Quote(identity) + ":" + strconv.Quote(id)
}

// readKnown reads what the files say of added clusters: the selection and
// both possible targets, selected or not.
func (s *cloudService) readKnown() cloudKnown {
	return readCloudKnown(s.knownPaths())
}

// knownPaths are the files the wizard reads the entries it wrote from: the
// selection, then both possible targets, selected or not.
func (s *cloudService) knownPaths() []string {
	paths := s.editor.paths()
	for _, target := range []string{cloudTargetOwn, cloudTargetDefault} {
		if path := cloudTargetPath(target); path != "" {
			paths = withTarget(paths, path)
		}
	}
	return paths
}

// CloudDiscoveryRequest is what a discovery job lists.
type CloudDiscoveryRequest struct {
	Provider   string                   `json:"provider"`
	Identities []CloudDiscoveryIdentity `json:"identities"`
}

// CloudDiscoveryIdentity is one identity and the scopes listed for it.
type CloudDiscoveryIdentity struct {
	Identity string   `json:"identity"`
	Scopes   []string `json:"scopes"`
	// AllScopes: every scope the identity's CLI lists when the job runs, and
	// Scopes too (one typed by hand that the CLI does not list).
	AllScopes bool `json:"allScopes"`
	// Remember keeps the identity and its scopes as a connection for sync
	// (cloud_settings.go), replacing the one it has, once its sign-in check passes.
	Remember bool `json:"remember"`
}

// valid: at least one identity, each named, with at least one scope or all
// of them, none twice.
func (r CloudDiscoveryRequest) valid() bool {
	seen := map[string]bool{}
	for _, item := range r.Identities {
		if item.Identity == "" || (len(item.Scopes) == 0 && !item.AllScopes) || seen[item.Identity] {
			return false
		}
		seen[item.Identity] = true
	}
	return len(seen) > 0
}
