// cloud_sync.go — a sync of the entries the add-from-cloud wizard wrote with
// the clouds, as one job over every cloud at once: which clusters a
// connection sees that no file holds (new), which marked entries name a
// cluster that is gone, and which name one whose address or certificate
// authority changed. The job only finds; its write (cloud_sync_write.go)
// changes the files, with the person's choice.
//
// What is asked: each connection's identity and scopes (all of them when it
// says so), and the identity and scope of every marked entry (marker version
// 1) of the selected files and both targets. Each cloud's CLI is first asked
// which identities it knows (stage "identities"): an entry of an identity it
// does not know is not checked, not asked about blindly. A known identity's
// sign-in is checked, then its scopes are listed, as a discovery does.
//
// The lists only suggest; what the files change by is confirmed, in units of
// stage "confirm", by the cloud's own word:
//   - gone: the entry's scope was listed whole (its unit done) and its
//     cluster is not in it, and the cloud says, asked of that cluster
//     (exists), that it is not found — with an identity of the cluster's own
//     account or project. Anything else leaves the entry not checked;
//   - changed: the cluster is listed ready, with an address, and the entry's
//     address differs, or its CA differs from the listed one. The CLI then
//     writes the cluster's entry into a private file, and only an address or
//     CA (an absent one too) that differs from it makes it changed; the
//     write takes those, as the CLI wrote them (gcloud writes no CA for a
//     DNS endpoint, which the listed CA would break).
//
// New are the clusters a connection's lists found that are ready, not
// ignored, and that no file holds: no marked entry of the same cloud and
// cluster under any identity, no entry with the same address. An entry's
// own scope listed for no connection finds no new cluster.
//
// The finding is worked out once the job ends (and again after a retry ends),
// and goes to the page with the job's snapshot and events.
package backend

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"k8s.io/client-go/tools/clientcmd"
)

// errCloudNothingToSync: no file holds an entry the wizard wrote, and no
// connection is kept.
var errCloudNothingToSync = &cloudError{
	Class: "nothing-to-sync", Message: "there is nothing to sync: no entry written by Add from cloud and no connection kept",
}

// CloudSyncDiff is what a finished sync found.
type CloudSyncDiff struct {
	// New are keys of the job's clusters (CloudCluster.Key).
	New        []string         `json:"new"`
	Gone       []CloudSyncEntry `json:"gone"`
	Changed    []CloudSyncEntry `json:"changed"`
	NotChecked []CloudSyncEntry `json:"notChecked"`
	// InSync counts the entries checked and found as the cloud has them.
	InSync int `json:"inSync"`
}

// CloudSyncEntry is one marked cluster of the files (an entity: its copies
// in several files are one), as a sync found it.
type CloudSyncEntry struct {
	// Key is cloudClusterKey of its marker: cloud, identity, cluster id.
	Key       string `json:"key"`
	Provider  string `json:"provider"`
	Identity  string `json:"identity"`
	Scope     string `json:"scope"`
	Region    string `json:"region"`
	ClusterID string `json:"clusterId"`
	// Name is the name the files know it by (its first context's).
	Name string `json:"name"`
	// Contexts are its marked contexts in every file.
	Contexts []string `json:"contexts"`
	Files    []string `json:"files"`
	// Server is its address as the files hold it; NewServer the CLI's, for a
	// changed one, and CAChanged whether its CA differs from the CLI's.
	Server    string `json:"server"`
	NewServer string `json:"newServer"`
	CAChanged bool   `json:"caChanged"`
	// Reason says why it was not checked.
	Reason string `json:"reason"`
}

// cloudSync is one sync job's state; the fields after mu are guarded by it.
type cloudSync struct {
	s   *cloudService
	job *cloudJob
	dir string
	// entities are the marked entries of the files as the sync started.
	entities map[string]*cloudSyncEntity
	order    []string
	// polled are the identities asked, by cloud, then name.
	polled map[string]map[string]*cloudSyncIdentity
	// servers are the addresses the files hold, markedIDs the cloud and
	// cluster id ("provider\x00id") of every entity: a cluster with either is
	// not new.
	servers   map[string]bool
	markedIDs map[string]bool

	mu        sync.Mutex
	unknown   map[string]bool // identityKey of identities a CLI does not know
	confirmed map[string]cloudSyncConfirm
	files     int // names the private files the CLI writes into
	// found is the finding of the job's last end (nil before it).
	found *CloudSyncDiff
}

// cloudSyncIdentity is what a sync asks of one identity.
type cloudSyncIdentity struct {
	connection *CloudConnection
	scopes     []string // its marked entries' scopes, in order
}

// listed are the scopes to list: the connection's, then the entries'.
func (i *cloudSyncIdentity) listed() []string {
	var scopes []string
	if i.connection != nil {
		scopes = append(scopes, i.connection.Scopes...)
	}
	for _, scope := range i.scopes {
		if !slices.Contains(scopes, scope) {
			scopes = append(scopes, scope)
		}
	}
	return scopes
}

// covers reports the connection listing scope: a cluster found there may be new.
func (i *cloudSyncIdentity) covers(scope string) bool {
	return i.connection != nil && (i.connection.AllScopes || slices.Contains(i.connection.Scopes, scope))
}

// cloudSyncConfirm is a confirm unit's answer for one entity.
type cloudSyncConfirm struct {
	gone, changed bool
	// server and ca are what the CLI wrote, for a changed one.
	server string
	ca     []byte
}

// startSync starts a sync job over every cloud; it returns the job's id.
func (s *cloudService) startSync() (string, error) {
	s.begin()
	set := readKubeconfigEditSet(s.knownPaths(), kubeconfigEdits.now())
	entities, order := set.syncEntities()
	connections := readCloudConnections()
	if len(entities) == 0 && len(connections) == 0 {
		return "", errCloudNothingToSync
	}
	job, dir, err := s.installJob(cloudJobSync, "", cloudProcessLimit, "")
	if err != nil {
		return "", err
	}
	known := knownOf(set)
	y := &cloudSync{
		s: s, job: job, dir: dir, entities: entities, order: order,
		polled: map[string]map[string]*cloudSyncIdentity{}, servers: known.servers, markedIDs: map[string]bool{},
		unknown: map[string]bool{}, confirmed: map[string]cloudSyncConfirm{},
	}
	y.plan(connections)
	s.mu.Lock()
	if s.job == job {
		s.syncRun = y
	}
	s.mu.Unlock()
	end := job.onEnd
	job.onEnd = func() {
		y.finish()
		end()
	}
	var first []*cloudUnit
	for _, provider := range sortedKeys(y.polled) {
		p := s.providers[provider]
		run := &cloudDiscoveryRun{
			s: s, job: job, provider: provider, p: p, known: known,
			call: s.caller(provider, filepath.Join(dir, provider+".kubeconfig")),
		}
		run.listed = y.listed(run)
		first = append(first, job.addOnce(provider, cloudStageIdentities, "", "", "", func(ctx context.Context) error {
			return y.pollIdentities(ctx, run)
		}))
	}
	job.begin(first...)
	return job.id, nil
}

// plan decides what to ask: each connection of a known cloud, and the
// identity and scope of each entity of a known cloud and marker version.
func (y *cloudSync) plan(connections []CloudConnection) {
	identity := func(provider, name string) *cloudSyncIdentity {
		if y.polled[provider] == nil {
			y.polled[provider] = map[string]*cloudSyncIdentity{}
		}
		if y.polled[provider][name] == nil {
			y.polled[provider][name] = &cloudSyncIdentity{}
		}
		return y.polled[provider][name]
	}
	for i := range connections {
		c := &connections[i]
		if y.s.providers[c.Provider] != nil && c.valid() {
			identity(c.Provider, c.Identity).connection = c
		}
	}
	for _, key := range y.order {
		m := y.entities[key].marker
		y.markedIDs[m.Provider+"\x00"+m.Cluster] = true
		if m.Version != cloudMarkerVersion || y.s.providers[m.Provider] == nil || m.Identity == "" || m.Scope == "" {
			continue
		}
		i := identity(m.Provider, m.Identity)
		if !slices.Contains(i.scopes, m.Scope) {
			i.scopes = append(i.scopes, m.Scope)
		}
	}
}

// pollIdentities asks run's CLI which identities it knows, and adds for each
// asked one it knows its sign-in check, its lists after it, and the list of
// all its scopes when its connection says so. Run again, it adds only what
// it did not add before.
func (y *cloudSync) pollIdentities(ctx context.Context, run *cloudDiscoveryRun) error {
	listed, err := run.p.identities(ctx, run.call, y.s.shell.values(ctx))
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, identity := range listed.Identities {
		known[identity.ID] = true
	}
	var checks []*cloudUnit
	for _, name := range sortedKeys(y.polled[run.provider]) {
		y.mu.Lock()
		y.unknown[identityKey(run.provider, name)] = !known[name]
		y.mu.Unlock()
		if !known[name] {
			continue
		}
		identity := name
		check := y.job.addOnce(run.provider, cloudStageSignIn, identity, "", "", func(ctx context.Context) error {
			return run.p.checkSignIn(ctx, run.call, identity)
		})
		if check == nil {
			continue // added by an earlier run
		}
		asked := y.polled[run.provider][identity]
		if asked.connection != nil && asked.connection.AllScopes {
			all := y.job.addOnce(run.provider, cloudStageScopes, identity, "", "", func(ctx context.Context) error {
				return run.listScopes(ctx, identity)
			})
			if all != nil {
				check.next = append(check.next, all)
			}
		}
		check.next = append(check.next, run.addLists(identity, asked.listed())...)
		checks = append(checks, check)
	}
	y.job.begin(checks...)
	return nil
}

// listed adds, once a scope's list came whole, a confirm unit for each entity
// of that identity and scope the list suggests is gone or changed.
func (y *cloudSync) listed(run *cloudDiscoveryRun) func(ctx context.Context, identity, scope string, clusters []CloudCluster) {
	return func(_ context.Context, identity, scope string, clusters []CloudCluster) {
		byID := map[string]CloudCluster{}
		for _, c := range clusters {
			byID[c.ID] = c
		}
		var confirms []*cloudUnit
		for _, key := range y.order {
			e := y.entities[key]
			m := e.marker
			if m.Provider != run.provider || m.Identity != identity || m.Scope != scope || m.Version != cloudMarkerVersion {
				continue
			}
			var confirm func(context.Context) error
			c, there := byID[m.Cluster]
			switch {
			case !there:
				confirm = func(ctx context.Context) error { return y.confirmGone(ctx, run, e) }
			case changedCandidate(e, c):
				confirm = func(ctx context.Context) error { return y.confirmChanged(ctx, run, e, c) }
			default:
				continue
			}
			if u := y.job.addOnce(run.provider, cloudStageConfirm, identity, scope, key, confirm); u != nil {
				confirms = append(confirms, u)
			}
		}
		y.job.begin(confirms...)
	}
}

// changedCandidate reports a listed cluster, ready and with an address,
// whose address an entity's copy does not hold, or whose listed CA differs
// from a copy's.
func changedCandidate(e *cloudSyncEntity, c CloudCluster) bool {
	if c.NotReady || c.Server == "" {
		return false
	}
	for _, copy := range e.copies {
		if copy.server == "" {
			continue
		}
		if normalizeServerURL(copy.server) != normalizeServerURL(c.Server) ||
			(len(copy.ca) > 0 && len(c.CA) > 0 && !bytes.Equal(copy.ca, c.CA)) {
			return true
		}
	}
	return false
}

// confirmGone asks the cloud whether e's cluster is still there.
func (y *cloudSync) confirmGone(ctx context.Context, run *cloudDiscoveryRun, e *cloudSyncEntity) error {
	found, err := run.p.exists(ctx, run.call, e.marker.Identity, e.marker.Scope, e.marker.Cluster)
	if err != nil {
		return err
	}
	y.setConfirmed(e.key, cloudSyncConfirm{gone: !found})
	return nil
}

// confirmChanged has the CLI write c's entry into a private file and reads
// its address and CA: e changed when a copy holds another. A cluster whose
// entry would hold a secret is not asked for one without the person's
// consent, which a sync does not ask: it stays not checked.
func (y *cloudSync) confirmChanged(ctx context.Context, run *cloudDiscoveryRun, e *cloudSyncEntity, c CloudCluster) error {
	if c.StaticCredentials {
		return cloudFailure("its entry would hold a secret, which a sync does not ask the CLI for")
	}
	y.mu.Lock()
	y.files++
	path := filepath.Join(y.dir, fmt.Sprintf("confirm-%d.kubeconfig", y.files))
	y.mu.Unlock()
	defer func() { _ = os.Remove(path) }()
	if err := run.p.credentials(ctx, run.call, c, path); err != nil {
		return err
	}
	server, ca, err := readWrittenCluster(path)
	if err != nil {
		return err
	}
	changed := false
	for _, copy := range e.copies {
		if copy.server != "" && (normalizeServerURL(copy.server) != normalizeServerURL(server) || !bytes.Equal(copy.ca, ca)) {
			changed = true
		}
	}
	y.setConfirmed(e.key, cloudSyncConfirm{changed: changed, server: server, ca: ca})
	return nil
}

// readWrittenCluster reads the one cluster a CLI wrote into path: its
// address, which must be https, and its CA (nil for none).
func readWrittenCluster(path string) (string, []byte, error) {
	data, err := readFileWithin(path, cloudEntryMaxSize)
	if err != nil {
		return "", nil, cloudFailure("the CLI wrote no kubeconfig for the cluster")
	}
	config, err := clientcmd.Load(data)
	if err != nil || len(config.Clusters) != 1 {
		return "", nil, cloudFailure("the CLI did not write exactly one cluster") // client-go's text may quote secrets
	}
	for _, cluster := range config.Clusters {
		if !strings.HasPrefix(strings.ToLower(cluster.Server), "https://") {
			return "", nil, cloudFailure("the CLI wrote an address that is not https")
		}
		if cluster.CertificateAuthority != "" || cluster.InsecureSkipTLSVerify {
			return "", nil, cloudFailure("the CLI wrote a cluster checked by a file or not at all")
		}
		return cluster.Server, cluster.CertificateAuthorityData, nil
	}
	return "", nil, cloudFailure("the CLI did not write exactly one cluster")
}

func (y *cloudSync) setConfirmed(key string, c cloudSyncConfirm) {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.confirmed[key] = c
}

// finish works out what the sync found once its job ended.
func (y *cloudSync) finish() {
	snapshot := y.job.snapshot()
	if snapshot.State == cloudJobRunning {
		return // run again meanwhile: its next end finishes
	}
	diff := y.diff(snapshot)
	y.mu.Lock()
	y.found = diff
	y.mu.Unlock()
	y.job.setSync(diff)
}

// finding is what the sync found at its last end, and the confirmations
// behind it (a copy).
func (y *cloudSync) finding() (*CloudSyncDiff, map[string]cloudSyncConfirm) {
	y.mu.Lock()
	defer y.mu.Unlock()
	confirmed := make(map[string]cloudSyncConfirm, len(y.confirmed))
	for key, c := range y.confirmed {
		confirmed[key] = c
	}
	return y.found, confirmed
}

// cloudSyncUnits indexes a snapshot's units by what they did.
type cloudSyncUnits map[string]CloudJobUnit

func unitIndex(provider, stage, identity, scope, cluster string) string {
	return strings.Join([]string{provider, stage, identity, scope, cluster}, "\x00")
}

// diff is what the snapshot's units and the confirmations say.
func (y *cloudSync) diff(snapshot CloudJobSnapshot) *CloudSyncDiff {
	units := cloudSyncUnits{}
	for _, u := range snapshot.Units {
		units[unitIndex(u.Provider, u.Stage, u.Identity, u.Scope, u.Cluster)] = u
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	diff := &CloudSyncDiff{New: []string{}, Gone: []CloudSyncEntry{}, Changed: []CloudSyncEntry{}, NotChecked: []CloudSyncEntry{}}
	for _, key := range y.order {
		e := y.entities[key]
		entry := syncEntry(e)
		if reason := y.notChecked(e, units); reason != "" {
			entry.Reason = reason
			diff.NotChecked = append(diff.NotChecked, entry)
			continue
		}
		confirmed := y.confirmed[key]
		switch {
		case confirmed.gone:
			diff.Gone = append(diff.Gone, entry)
		case confirmed.changed:
			entry.NewServer, entry.CAChanged = confirmed.server, caChanged(e, confirmed.ca)
			diff.Changed = append(diff.Changed, entry)
		default:
			diff.InSync++
		}
	}
	for _, c := range snapshot.Clusters {
		if y.isNew(c) {
			diff.New = append(diff.New, c.Key)
		}
	}
	return diff
}

// caChanged reports a copy of e with a marked cluster whose CA is not ca
// (a copy without a marked cluster has no CA to change).
func caChanged(e *cloudSyncEntity, ca []byte) bool {
	for _, copy := range e.copies {
		if copy.server != "" && !bytes.Equal(copy.ca, ca) {
			return true
		}
	}
	return false
}

// syncEntry is e as the page sees it.
func syncEntry(e *cloudSyncEntity) CloudSyncEntry {
	m := e.marker
	entry := CloudSyncEntry{
		Key: e.key, Provider: m.Provider, Identity: m.Identity, Scope: m.Scope, Region: m.Region, ClusterID: m.Cluster,
		Contexts: e.contexts(), Files: e.files(),
	}
	if len(e.copies) > 0 {
		entry.Name, entry.Server = e.copies[0].names.first(), e.copies[0].server
	}
	if entry.Contexts == nil {
		entry.Contexts = []string{}
	}
	return entry
}

// notChecked says why e could not be checked ("" when it was): its marker,
// its cloud, its identity, or a unit on its way that did not succeed. Holds mu.
func (y *cloudSync) notChecked(e *cloudSyncEntity, units cloudSyncUnits) string {
	m := e.marker
	switch {
	case m.Version != cloudMarkerVersion:
		return "written by another version of VorPilot"
	case y.s.providers[m.Provider] == nil:
		return "this version of VorPilot does not know its cloud"
	case m.Identity == "" || m.Scope == "":
		return "its marker names no identity or scope"
	}
	if why := unitWhy(units, unitIndex(m.Provider, cloudStageIdentities, "", "", ""), "the cloud's CLI was not asked who it knows"); why != "" {
		return why
	}
	if y.unknown[identityKey(m.Provider, m.Identity)] {
		return fmt.Sprintf("the cloud's CLI on this machine does not know %s", m.Identity)
	}
	steps := []struct{ index, what string }{
		{unitIndex(m.Provider, cloudStageSignIn, m.Identity, "", ""), "its sign-in check did not pass"},
		{unitIndex(m.Provider, cloudStageClusters, m.Identity, m.Scope, ""), fmt.Sprintf("%s was not listed whole", m.Scope)},
	}
	for _, step := range steps {
		if why := unitWhy(units, step.index, step.what); why != "" {
			return why
		}
	}
	if u, ok := units[unitIndex(m.Provider, cloudStageConfirm, m.Identity, m.Scope, e.key)]; ok && u.State != cloudUnitDone {
		return unitReason("the cloud could not confirm what changed", u)
	}
	return ""
}

// unitWhy says why the unit of index did not succeed, after what; "" when it did.
func unitWhy(units cloudSyncUnits, index, what string) string {
	u, ok := units[index]
	switch {
	case !ok:
		return what
	case u.State == cloudUnitDone:
		return ""
	}
	return unitReason(what, u)
}

func unitReason(what string, u CloudJobUnit) string {
	if u.Message == "" {
		return what
	}
	return what + ": " + u.Message
}

// isNew reports a cluster a connection found that no file holds. Holds mu.
func (y *cloudSync) isNew(c CloudCluster) bool {
	asked := y.polled[c.Provider][c.Identity]
	switch {
	case asked == nil || !asked.covers(c.Scope), c.NotReady, c.Ignored:
		return false
	case y.markedIDs[c.Provider+"\x00"+c.ID]:
		return false
	}
	return c.Server == "" || !y.servers[normalizeServerURL(c.Server)]
}

// syncAvailable reports something a sync can check: an entry the wizard
// wrote in the files, or a connection.
func (s *cloudService) syncAvailable() bool {
	if len(readCloudConnections()) > 0 {
		return true
	}
	return len(s.readKnown().markers) > 0
}
