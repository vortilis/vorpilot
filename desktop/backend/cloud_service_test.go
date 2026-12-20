// cloud_service_test.go — the wizard's service end to end with a fake cloud
// (no CLI), in a temporary home:
//   - discovery: a failed sign-in skips its scopes, clusters come in, ones
//     the files hold are marked; an incomplete list keeps what came;
//   - (all scopes: cloud_scopes_test.go; ignored clusters and connections:
//     cloud_settings_test.go; a sync: cloud_sync_test.go and
//     cloud_sync_write_test.go — over the fake cloud defined here);
//   - write: preview (file missing, restart needed), entries written,
//     the file selected after ~/.kube/config; the discovery stays usable, and
//     now says the cluster was added for that identity, not for another;
//   - a cluster added before, written again: into its file it replaces its
//     entries (the current context following a new name), into another file
//     it is one more entry; a cluster and user another context uses stay, or
//     are replaced in place when the new entry takes their name; the replaced
//     name stays with its cluster whatever the batch's order, and is not
//     taken when another file defines it too;
//   - the name template makes the defaults; one without {name} is refused at
//     the preview and the write; a replaced entry keeps its name;
//   - the write's snapshot names its discovery and clusters; closing the
//     write keeps the discovery for the TTL, closing the discovery forgets it;
//   - a cluster not ready is refused; a plugin by a versioned path is written
//     with a notice;
//   - the bindings' refusals read "<class>: <sentence>";
//   - a write refused because a file changed can be previewed and written again;
//   - a file the write created needs a restart even when it was watched before;
//   - the entries written but config.json not writable: "not selected";
//   - a secret without consent leaves that cluster out, the others go in;
//   - a chosen name that is taken stops the write at the preview;
//   - one job at a time; a write needs a finished discovery and its preview;
//   - a finished job goes after its time;
//   - stop cancels the running work at once, and nothing starts after it;
//   - process limits: the provider's and the wizard's.
package backend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// fakeCloud is a cloudProvider without a CLI.
type fakeCloud struct {
	signInErr map[string]error
	list      func(ctx context.Context, identity, scope string) ([]CloudCluster, error)
	// scopeList replaces the one scope r1 an identity sees.
	scopeList func(ctx context.Context, identity string) ([]CloudScope, error)
	// found answers exists (nil: every cluster is there).
	found func(identity, scope, id string) (bool, error)
	// known replaces the identities a and b the CLI knows.
	known []string
	// writes replaces the address credentials writes (nil: the cluster's own);
	// noCA writes it without a CA; refuse fails it for the clusters named.
	writes func(CloudCluster) string
	noCA   bool
	refuse map[string]error
	limit  int
	// command replaces the plugin the entries run ("" keeps aws).
	command string
}

func (f *fakeCloud) info(context.Context, cloudCaller) CloudProviderInfo {
	return CloudProviderInfo{Provider: "fake", Ready: true}
}

func (f *fakeCloud) identities(context.Context, cloudCaller, map[string]string) (CloudIdentities, error) {
	if f.known != nil {
		var out []CloudIdentity
		for _, id := range f.known {
			out = append(out, CloudIdentity{ID: id})
		}
		return CloudIdentities{Identities: out}, nil
	}
	return CloudIdentities{Identities: []CloudIdentity{{ID: "a"}, {ID: "b"}}}, nil
}

func (f *fakeCloud) checkSignIn(_ context.Context, _ cloudCaller, identity string) error {
	return f.signInErr[identity]
}

func (f *fakeCloud) scopes(ctx context.Context, _ cloudCaller, identity string, _ map[string]string) ([]CloudScope, error) {
	if f.scopeList != nil {
		return f.scopeList(ctx, identity)
	}
	return []CloudScope{{ID: "r1"}}, nil
}

func (f *fakeCloud) clusters(ctx context.Context, _ cloudCaller, identity, scope string) ([]CloudCluster, error) {
	return f.list(ctx, identity, scope)
}

// credentials writes awsLikeKubeconfig with the cluster's own address.
func (f *fakeCloud) credentials(_ context.Context, _ cloudCaller, cluster CloudCluster, path string) error {
	if err := f.refuse[cluster.Name]; err != nil {
		return err
	}
	server := cluster.Server
	if f.writes != nil {
		server = f.writes(cluster)
	}
	kubeconfig := strings.Replace(awsLikeKubeconfig, "https://ABC.gr7.eu-central-1.eks.amazonaws.com", server, 1)
	if f.noCA {
		kubeconfig = strings.Replace(kubeconfig, "    certificate-authority-data: Y2E=\n", "", 1)
	}
	if f.command != "" {
		kubeconfig = strings.Replace(kubeconfig, "command: aws", "command: "+f.command, 1)
	}
	return os.WriteFile(path, []byte(kubeconfig), 0o600)
}

func (f *fakeCloud) exists(_ context.Context, _ cloudCaller, identity, scope, id string) (bool, error) {
	if f.found != nil {
		return f.found(identity, scope, id)
	}
	return true, nil
}

func (f *fakeCloud) signIn(ctx context.Context, _ cloudCaller, _ string) error {
	<-ctx.Done()
	return errCloudCancelled
}

func (f *fakeCloud) defaultIdentity(context.Context, cloudCaller) (string, error) {
	return "a", nil
}

// principal: a role named after the identity.
func (f *fakeCloud) principal(identity string) (string, string) {
	return "arn:aws:iam::123456789012:role/" + identity, "role"
}

// signInKind: an identity named keys-* signs in with keys.
func (f *fakeCloud) signInKind(_ context.Context, _ cloudCaller, identity string) (string, error) {
	if strings.HasPrefix(identity, "keys") {
		return cloudSignInKeys, nil
	}
	return cloudSignInBrowser, nil
}

func (f *fakeCloud) pin(cluster CloudCluster, _ *envList) cloudPin {
	return cloudPin{Env: []string{"AWS_PROFILE=" + cluster.Identity}}
}

func (f *fakeCloud) plugins() []string { return []string{"aws"} }

func (f *fakeCloud) processLimit() int {
	if f.limit > 0 {
		return f.limit
	}
	return 2
}

// fakeClusters lists clusters of identity in scope.
func fakeClusters(identity, scope string, names ...string) []CloudCluster {
	var out []CloudCluster
	for _, name := range names {
		out = append(out, CloudCluster{
			Provider: "fake", Identity: identity, Scope: scope, Region: scope,
			Name: name, Account: identity, ID: "id-" + name, Server: "https://" + name + ".example",
		})
	}
	return out
}

// fakeKey is the key the service gives identity's cluster name.
func fakeKey(identity, name string) string {
	return cloudClusterKey("fake", identity, "id-"+name)
}

// setWatched replaces the files counted as watched since the start.
func setWatched(t *testing.T, paths ...string) {
	t.Helper()
	set := map[string]bool{}
	for _, path := range paths {
		set[filepath.Clean(path)] = true
	}
	watchedKubeconfigs.mu.Lock()
	watchedKubeconfigs.paths = set
	watchedKubeconfigs.mu.Unlock()
	t.Cleanup(func() {
		watchedKubeconfigs.mu.Lock()
		watchedKubeconfigs.paths = nil
		watchedKubeconfigs.mu.Unlock()
	})
}

// newTestCloudService is a service over fake in a temporary home whose
// ~/.kube/config exists, is the selection and was watched since the start.
func newTestCloudService(t *testing.T, fake *fakeCloud) (*cloudService, string) {
	t.Helper()
	return newTestCloudServiceOf(t, map[string]cloudProvider{"fake": fake})
}

// newTestCloudServiceOf is newTestCloudService over several clouds.
func newTestCloudServiceOf(t *testing.T, providers map[string]cloudProvider) (*cloudService, string) {
	t.Helper()
	isolateAppConfig(t)
	selected := writeKubeconfigFile(t, defaultKubeconfigPath())
	editor := &kubeconfigEditor{paths: func() []string { return []string{selected} }, backupDir: t.TempDir(), now: time.Now}
	s := newCloudService(providers, editor, (&eventLog{}).emit)
	s.tempDir = t.TempDir()
	s.lookPath = func(name string) (string, error) { return "/usr/local/bin/" + name, nil }
	s.shell.wait = func(context.Context) map[string]string { return nil }
	setWatched(t, selected)
	t.Cleanup(s.stop)
	return s, selected
}

func waitJob(t *testing.T, s *cloudService, id string) CloudJobSnapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		job, err := s.activeJob(id)
		if err != nil {
			t.Fatal(err)
		}
		if snapshot := job.snapshot(); snapshot.State != cloudJobRunning {
			return snapshot
		}
		if time.Now().After(deadline) {
			t.Fatal("the job did not end")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func discover(t *testing.T, s *cloudService) string {
	t.Helper()
	id, err := s.startDiscovery(CloudDiscoveryRequest{Provider: "fake", Identities: []CloudDiscoveryIdentity{
		{Identity: "a", Scopes: []string{"r1", "r2"}},
		{Identity: "b", Scopes: []string{"r1"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	waitJob(t, s, id)
	return id
}

func listFake(_ context.Context, identity, scope string) ([]CloudCluster, error) {
	if scope == "r2" {
		return nil, nil
	}
	return fakeClusters(identity, scope, "one", "two"), nil
}

// write previews req, writes it and returns the write job's end.
func write(t *testing.T, s *cloudService, req CloudWriteRequest) CloudJobSnapshot {
	t.Helper()
	preview, err := s.previewWrite(req)
	if err != nil {
		t.Fatal(err)
	}
	req.Hashes = preview.Hashes
	id, err := s.startWrite(req)
	if err != nil {
		t.Fatal(err)
	}
	return waitJob(t, s, id)
}

func TestCloudService_Discovery(t *testing.T) {
	fake := &fakeCloud{signInErr: map[string]error{"b": &cloudError{Class: cloudClassSignIn, Message: "sign in"}}, list: listFake}
	s, _ := newTestCloudService(t, fake)
	snapshot := waitJob(t, s, discover(t, s))
	if len(snapshot.Clusters) != 2 {
		t.Fatalf("clusters = %+v", snapshot.Clusters)
	}
	states := map[string]int{}
	for _, u := range snapshot.Units {
		states[u.Identity+"/"+u.Stage+"/"+u.State]++
	}
	want := map[string]int{"a/sign-in/done": 1, "a/clusters/done": 2, "b/sign-in/failed": 1, "b/clusters/skipped": 1}
	if !reflect.DeepEqual(states, want) {
		t.Fatalf("units = %v", states)
	}
}

func TestCloudService_Write(t *testing.T) {
	s, selected := newTestCloudService(t, &fakeCloud{list: listFake})
	jobID := discover(t, s)
	req := CloudWriteRequest{JobID: jobID, Clusters: []string{fakeKey("a", "one")}, Target: cloudTargetOwn}
	preview, err := s.previewWrite(req)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Exists || !preview.NeedsRestart || preview.Entries[0].Name != "fake-a-r1-one" || preview.Entries[0].Problem != "" {
		t.Fatalf("preview = %+v", preview)
	}
	result := write(t, s, req).Result
	if result == nil || result.Error != "" || result.EditID == "" || !result.NeedsRestart || result.NotSelected {
		t.Fatalf("result = %+v", result)
	}
	target := cloudTargetPath(cloudTargetOwn)
	if got := savedSelection(t); !reflect.DeepEqual(got, []string{selected, target}) {
		t.Fatalf("selection = %q", got)
	}
	again, err := s.previewWrite(req)
	if err != nil {
		t.Fatalf("the discovery is gone after the write: %v", err)
	}
	if e := again.Entries[0]; e.Problem != "" || e.Added != "marker" || e.Replaces != "fake-a-r1-one" || e.Name != "fake-a-r1-one" {
		t.Fatalf("the written cluster again into its file: %+v, want it to replace its entries under their name", e)
	}
	other, err := s.previewWrite(CloudWriteRequest{JobID: jobID, Clusters: []string{fakeKey("b", "one")}, Target: cloudTargetOwn})
	if err != nil {
		t.Fatal(err)
	}
	if other.Entries[0].Problem != "" || other.Entries[0].Added != "server" {
		t.Fatalf("the same cluster through another identity: %+v, want writable with the address noted", other.Entries[0])
	}
}

func TestCloudService_IncompleteKeepsClusters(t *testing.T) {
	fake := &fakeCloud{list: func(_ context.Context, identity, scope string) ([]CloudCluster, error) {
		return fakeClusters(identity, scope, "one"), &cloudError{Class: cloudClassIncomplete, Message: "a zone did not answer"}
	}}
	s, _ := newTestCloudService(t, fake)
	id, err := s.startDiscovery(CloudDiscoveryRequest{Provider: "fake", Identities: []CloudDiscoveryIdentity{{Identity: "a", Scopes: []string{"r1"}}}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := waitJob(t, s, id)
	if len(snapshot.Clusters) != 1 || snapshot.Clusters[0].Key != fakeKey("a", "one") {
		t.Fatalf("clusters = %+v: an incomplete list keeps what came", snapshot.Clusters)
	}
	for _, u := range snapshot.Units {
		if u.Stage == cloudStageClusters && (u.State != cloudUnitFailed || u.Class != cloudClassIncomplete) {
			t.Fatalf("unit = %+v: an incomplete list can be run again", u)
		}
	}
}

func TestCloudService_WriteSnapshotAndClose(t *testing.T) {
	s, _ := newTestCloudService(t, &fakeCloud{list: listFake})
	jobID := discover(t, s)
	req := CloudWriteRequest{JobID: jobID, Clusters: []string{fakeKey("a", "one")}, Target: cloudTargetOwn}
	snapshot := write(t, s, req)
	if snapshot.SourceJobID != jobID || len(snapshot.Clusters) != 1 || snapshot.Clusters[0].Key != fakeKey("a", "one") {
		t.Fatalf("write snapshot: source %q, clusters %+v", snapshot.SourceJobID, snapshot.Clusters)
	}
	s.closeJob(snapshot.ID)
	if s.activeJobID() != "" {
		t.Fatal("the closed write is still active")
	}
	if _, err := s.previewWrite(req); err != nil {
		t.Fatalf("closing the write forgot its discovery: %v", err)
	}
	s.closeJob(jobID)
	if _, err := s.previewWrite(req); !errors.Is(err, errCloudNoJob) {
		t.Fatalf("closing the discovery: err = %v, want no job", err)
	}
}

func TestCloudService_KeptDiscoveryExpires(t *testing.T) {
	s, _ := newTestCloudService(t, &fakeCloud{list: listFake})
	jobID := discover(t, s)
	req := CloudWriteRequest{JobID: jobID, Clusters: []string{fakeKey("a", "one")}, Target: cloudTargetOwn}
	snapshot := write(t, s, req)
	s.mu.Lock()
	s.ttl = 50 * time.Millisecond
	s.mu.Unlock()
	s.closeJob(snapshot.ID)
	if _, err := s.previewWrite(req); err != nil {
		t.Fatalf("right after the write closed: %v", err)
	}
	s.mu.Lock()
	armed := s.discoveredTimer != nil
	s.mu.Unlock()
	if !armed {
		t.Fatal("no time is counted for the kept clusters once the write closed")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := s.previewWrite(req); errors.Is(err, errCloudNoJob) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the kept discovery outlived its time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCloudService_NewWriteHoldsKeptDiscovery(t *testing.T) {
	s, _ := newTestCloudService(t, &fakeCloud{list: listFake})
	jobID := discover(t, s)
	req := CloudWriteRequest{JobID: jobID, Clusters: []string{fakeKey("a", "one")}, Target: cloudTargetOwn}
	s.closeJob(write(t, s, req).ID)
	write(t, s, CloudWriteRequest{JobID: jobID, Clusters: []string{fakeKey("b", "one")}, Target: cloudTargetOwn})
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.discoveredTimer != nil || s.discovered == nil {
		t.Fatalf("a new write left the kept clusters to their time (timer %v, kept %v)", s.discoveredTimer != nil, s.discovered != nil)
	}
}

func TestCloudService_NotReady(t *testing.T) {
	fake := &fakeCloud{list: func(_ context.Context, identity, scope string) ([]CloudCluster, error) {
		clusters := fakeClusters(identity, scope, "new")
		clusters[0].NotReady = true
		return clusters, nil
	}}
	s, _ := newTestCloudService(t, fake)
	jobID := discover(t, s)
	_, err := s.previewWrite(CloudWriteRequest{JobID: jobID, Clusters: []string{fakeKey("a", "new")}, Target: cloudTargetOwn})
	if class, _ := classifyCloudError(err); class != "not-ready" {
		t.Fatalf("a cluster not ready: err = %v", err)
	}
}

func TestCloudService_VersionedPathNotice(t *testing.T) {
	fake := &fakeCloud{list: listFake, command: "/opt/homebrew/Caskroom/awscli/2.15.0/bin/aws"}
	s, _ := newTestCloudService(t, fake)
	jobID := discover(t, s)
	snapshot := write(t, s, CloudWriteRequest{JobID: jobID, Clusters: []string{fakeKey("a", "one")}, Target: cloudTargetOwn})
	if snapshot.Result == nil || len(snapshot.Result.Written) != 1 {
		t.Fatalf("result = %+v: the entry is written all the same", snapshot.Result)
	}
	for _, u := range snapshot.Units {
		if u.Stage == cloudStageCredentials && (u.State != cloudUnitDone || u.Class != cloudNoticeVersionedPath) {
			t.Fatalf("unit = %+v, want done with the notice", u)
		}
	}
}

func TestCloudBindingError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{errCloudNoJob, "no-job: that job is no longer here"},
		{errCloudTimeout, "timeout: the command timed out"},
		{&cloudError{Class: cloudClassSignIn, Message: "sign in again"}, "sign-in-required: sign in again"},
		{editError(editFileChanged, "the file changed."), "file-changed: the file changed."},
		{errors.New("disk full"), "failed: disk full"},
	} {
		if got := cloudBindingError(tc.err).Error(); got != tc.want {
			t.Errorf("cloudBindingError(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
	if cloudBindingError(nil) != nil {
		t.Error("no error became one")
	}
}

// markedContexts are the contexts of the file at path that carry the wizard's marker.
func markedContexts(t *testing.T, path string) []string {
	t.Helper()
	config, err := clientcmd.LoadFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for name, c := range config.Contexts {
		if _, ok := readCloudMarker(c.Extensions); ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func TestCloudService_WriteAddedClusterAgain(t *testing.T) {
	s, selected := newTestCloudService(t, &fakeCloud{list: listFake})
	jobID := discover(t, s)
	key := fakeKey("a", "one")
	write(t, s, CloudWriteRequest{JobID: jobID, Clusters: []string{key}, Target: cloudTargetDefault})
	data, err := os.ReadFile(selected)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(selected, append(data, "current-context: fake-a-r1-one\n"...), 0o600); err != nil {
		t.Fatal(err)
	}

	// Into the same file under another name: its entries are replaced, the current context follows.
	req := CloudWriteRequest{JobID: jobID, Clusters: []string{key}, Target: cloudTargetDefault, Names: map[string]string{key: "renamed"}}
	if result := write(t, s, req).Result; result == nil || result.Error != "" {
		t.Fatalf("written again into its file: %+v", result)
	}
	if got := markedContexts(t, selected); !reflect.DeepEqual(got, []string{"renamed"}) {
		t.Fatalf("marked contexts = %q, want the old one replaced", got)
	}
	config, _ := clientcmd.LoadFromFile(selected)
	if config.CurrentContext != "renamed" || len(config.Clusters) != 1 || len(config.AuthInfos) != 1 {
		t.Fatalf("current-context %q, %d clusters, %d users", config.CurrentContext, len(config.Clusters), len(config.AuthInfos))
	}

	// Into another file: one more entry, the first left as it is.
	own := cloudTargetPath(cloudTargetOwn)
	preview, err := s.previewWrite(CloudWriteRequest{JobID: jobID, Clusters: []string{key}, Target: cloudTargetOwn})
	if err != nil {
		t.Fatal(err)
	}
	if e := preview.Entries[0]; e.Replaces != "" || e.Added != "marker" || e.Problem != "" {
		t.Fatalf("into another file: %+v", e)
	}
	write(t, s, CloudWriteRequest{JobID: jobID, Clusters: []string{key}, Target: cloudTargetOwn})
	if got := markedContexts(t, own); len(got) != 1 {
		t.Fatalf("the other file's marked contexts = %q", got)
	}
	if got := markedContexts(t, selected); !reflect.DeepEqual(got, []string{"renamed"}) {
		t.Fatalf("the first file changed: %q", got)
	}
}

func TestCloudService_ReplaceKeepsWhatOtherContextsUse(t *testing.T) {
	s, selected := newTestCloudService(t, &fakeCloud{list: listFake})
	jobID := discover(t, s)
	key := fakeKey("a", "one")
	write(t, s, CloudWriteRequest{JobID: jobID, Clusters: []string{key}, Target: cloudTargetDefault})
	// A context of the person's own on the wizard's cluster and user.
	_, err := s.editor.edit(KubeconfigEditRequest{
		Op: opCreateContext, File: selected, NewName: "one-kube-system", Cluster: "fake-a-r1-one", User: "fake-a-r1-one",
		Hashes: readCloudKnown([]string{selected}).hashes,
	})
	if err != nil {
		t.Fatal(err)
	}
	resolves := func() *clientcmdapi.Config {
		t.Helper()
		config, err := clientcmd.LoadFromFile(selected)
		if err != nil {
			t.Fatal(err)
		}
		own := config.Contexts["one-kube-system"]
		if own == nil || config.Clusters[own.Cluster] == nil || config.AuthInfos[own.AuthInfo] == nil {
			t.Fatalf("the person's context lost its cluster or user: %+v", own)
		}
		return config
	}

	// Under another name: the shared cluster and user stay.
	write(t, s, CloudWriteRequest{JobID: jobID, Clusters: []string{key}, Target: cloudTargetDefault, Names: map[string]string{key: "renamed"}})
	if config := resolves(); config.Clusters["renamed"] == nil || config.Contexts["fake-a-r1-one"] != nil {
		t.Fatalf("contexts %v, clusters %v", keysOf(config.Contexts), keysOf(config.Clusters))
	}
	// Under the shared name: the new entries take their place.
	write(t, s, CloudWriteRequest{JobID: jobID, Clusters: []string{key}, Target: cloudTargetDefault, Names: map[string]string{key: "fake-a-r1-one"}})
	if config := resolves(); config.Clusters["renamed"] != nil || len(config.Clusters) != 1 {
		t.Fatalf("clusters %v, want only the new one", keysOf(config.Clusters))
	}
}

func TestCloudService_ReplacedNameStaysWithItsCluster(t *testing.T) {
	s, _ := newTestCloudService(t, &fakeCloud{list: listFake})
	jobID := discover(t, s)
	a, b := fakeKey("a", "one"), fakeKey("b", "one")
	write(t, s, CloudWriteRequest{JobID: jobID, Clusters: []string{a}, Target: cloudTargetOwn, NameTemplate: "{name}"})
	// b comes first and its default is the same; a keeps its name all the same.
	preview, err := s.previewWrite(CloudWriteRequest{JobID: jobID, Clusters: []string{b, a}, Target: cloudTargetOwn, NameTemplate: "{name}"})
	if err != nil {
		t.Fatal(err)
	}
	if got := []string{preview.Entries[0].Name, preview.Entries[1].Name}; !reflect.DeepEqual(got, []string{"one-2", "one"}) {
		t.Fatalf("names = %q, want the replacing one to keep its name", got)
	}
}

func TestPlanCloudNames_NameDefinedElsewhere(t *testing.T) {
	c := CloudCluster{Key: "k", Provider: "fake", Name: "one"}
	known := cloudKnown{
		names:     map[string]bool{"one": true},
		fileNames: map[string]map[string]bool{"/own": {"one": true}, "/other": {"one": true}},
		marked:    map[string]map[string]cloudMarkedNames{"/own": {"k": {contexts: []string{"one"}}}},
	}
	template, _ := parseCloudNameTemplate("{name}")
	planned := planCloudNames([]CloudCluster{c}, nil, template.name, known, "/own")
	if planned[0].Name != "one-2" || planned[0].Replaces != "one" {
		t.Fatalf("planned = %+v: another file defines the name too, so the write could not take it", planned[0])
	}
}

func TestCloudService_NameTemplate(t *testing.T) {
	s, _ := newTestCloudService(t, &fakeCloud{list: listFake})
	jobID := discover(t, s)
	keys := []string{fakeKey("a", "one"), fakeKey("b", "one")}
	req := CloudWriteRequest{JobID: jobID, Clusters: keys, Target: cloudTargetOwn, NameTemplate: "work-{name}"}
	preview, err := s.previewWrite(req)
	if err != nil {
		t.Fatal(err)
	}
	if got := []string{preview.Entries[0].Name, preview.Entries[1].Name}; !reflect.DeepEqual(got, []string{"work-one", "work-one-2"}) {
		t.Fatalf("names = %q", got)
	}

	bad := req
	bad.NameTemplate = "{provider}-{region}"
	if _, err := s.previewWrite(bad); !strings.HasPrefix(cloudBindingError(err).Error(), cloudClassTemplate+": ") {
		t.Fatalf("a template without {name} at the preview: %v", err)
	}
	bad.Hashes = preview.Hashes
	if _, err := s.startWrite(bad); err == nil {
		t.Fatal("a template without {name} was written")
	}

	// Written, then written again under another template: the entry keeps its name.
	write(t, s, CloudWriteRequest{JobID: jobID, Clusters: keys[:1], Target: cloudTargetOwn, NameTemplate: "work-{name}"})
	again, err := s.previewWrite(CloudWriteRequest{JobID: jobID, Clusters: keys[:1], Target: cloudTargetOwn, NameTemplate: "new-{name}"})
	if err != nil {
		t.Fatal(err)
	}
	if e := again.Entries[0]; e.Name != "work-one" || e.Replaces != "work-one" {
		t.Fatalf("a replaced entry under another template: %+v", e)
	}
}

func TestCloudService_WriteAgainAfterRefusal(t *testing.T) {
	s, selected := newTestCloudService(t, &fakeCloud{list: listFake})
	jobID := discover(t, s)
	req := CloudWriteRequest{JobID: jobID, Clusters: []string{fakeKey("a", "one")}, Target: cloudTargetOwn}
	preview, err := s.previewWrite(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(selected, []byte(minimalTestKubeconfig+"# changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	req.Hashes = preview.Hashes
	id, err := s.startWrite(req)
	if err != nil {
		t.Fatal(err)
	}
	if result := waitJob(t, s, id).Result; result == nil || !strings.HasPrefix(result.Error, editFileChanged) {
		t.Fatalf("result = %+v, want a changed file", result)
	}
	if result := write(t, s, CloudWriteRequest{JobID: jobID, Clusters: req.Clusters, Target: cloudTargetOwn}).Result; result == nil || result.Error != "" {
		t.Fatalf("the second write: %+v", result)
	}
}

func TestCloudService_RestartForCreatedFile(t *testing.T) {
	s, selected := newTestCloudService(t, &fakeCloud{list: listFake})
	target := cloudTargetPath(cloudTargetOwn)
	setWatched(t, selected, target) // watched once, gone since
	jobID := discover(t, s)
	req := CloudWriteRequest{JobID: jobID, Clusters: []string{fakeKey("a", "one")}, Target: cloudTargetOwn}
	if preview, err := s.previewWrite(req); err != nil || !preview.NeedsRestart {
		t.Fatalf("preview %+v, %v: a missing file needs a restart", preview, err)
	}
	if result := write(t, s, req).Result; result == nil || !result.NeedsRestart {
		t.Fatalf("result = %+v: the write created the file", result)
	}
}

func TestCloudService_NotSelected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permissions do not refuse a write on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("directory permissions do not refuse root's write (a CI container)")
	}
	s, _ := newTestCloudService(t, &fakeCloud{list: listFake})
	dir := filepath.Dir(appConfigPath())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	jobID := discover(t, s)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	result := write(t, s, CloudWriteRequest{JobID: jobID, Clusters: []string{fakeKey("a", "one")}, Target: cloudTargetOwn}).Result
	if result == nil || result.EditID == "" || !result.NotSelected {
		t.Fatalf("result = %+v: written, not selected", result)
	}
}

func TestCloudService_SecretNeedsConsent(t *testing.T) {
	fake := &fakeCloud{list: func(_ context.Context, identity, scope string) ([]CloudCluster, error) {
		clusters := fakeClusters(identity, scope, "plain", "static")
		clusters[1].StaticCredentials = true
		return clusters, nil
	}}
	s, _ := newTestCloudService(t, fake)
	jobID := discover(t, s)
	snapshot := write(t, s, CloudWriteRequest{JobID: jobID, Clusters: []string{fakeKey("a", "plain"), fakeKey("a", "static")}, Target: cloudTargetOwn})
	if snapshot.Result == nil || len(snapshot.Result.Written) != 1 || snapshot.Result.Written[0].Key != fakeKey("a", "plain") {
		t.Fatalf("result = %+v", snapshot.Result)
	}
	for _, u := range snapshot.Units {
		if u.Cluster == fakeKey("a", "static") && u.State != cloudUnitFailed {
			t.Fatalf("the secret's unit = %s", u.State)
		}
	}
}

func TestCloudService_ChosenNames(t *testing.T) {
	s, _ := newTestCloudService(t, &fakeCloud{list: listFake})
	jobID := discover(t, s)
	req := CloudWriteRequest{
		JobID: jobID, Clusters: []string{fakeKey("a", "one"), fakeKey("a", "two"), fakeKey("b", "one")}, Target: cloudTargetOwn,
		// The second's choice is the first's default: the choice wins, the default moves.
		Names: map[string]string{fakeKey("a", "two"): "fake-a-r1-one", fakeKey("b", "one"): "fake-a-r1-one"},
	}
	preview, err := s.previewWrite(req)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{preview.Entries[0].Name, preview.Entries[1].Name, preview.Entries[2].Problem}
	if want := []string{"fake-a-r1-one-2", "fake-a-r1-one", cloudProblemNameTaken}; !reflect.DeepEqual(got, want) {
		t.Fatalf("names and problem = %q, want %q", got, want)
	}
	req.Hashes = preview.Hashes
	if _, err := s.startWrite(req); err == nil || !strings.Contains(err.Error(), "used in the kubeconfig files") {
		t.Fatalf("a write with a taken name: err = %v", err)
	}
	req.Clusters = append(req.Clusters, fakeKey("a", "one"))
	if _, err := s.previewWrite(req); !errors.Is(err, errCloudRequest) {
		t.Fatalf("a cluster twice: err = %v", err)
	}
}

func TestCloudService_OneJobAtATime(t *testing.T) {
	release := make(chan struct{})
	fake := &fakeCloud{list: func(ctx context.Context, identity, scope string) ([]CloudCluster, error) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return fakeClusters(identity, scope, "one"), nil
	}}
	s, _ := newTestCloudService(t, fake)
	req := CloudDiscoveryRequest{Provider: "fake", Identities: []CloudDiscoveryIdentity{{Identity: "a", Scopes: []string{"r1"}}}}
	id, err := s.startDiscovery(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.startDiscovery(req); !errors.Is(err, errCloudJobRunning) {
		t.Fatalf("second job: err = %v", err)
	}
	write := CloudWriteRequest{JobID: id, Clusters: []string{fakeKey("a", "one")}, Target: cloudTargetOwn, Hashes: map[string]string{}}
	if _, err := s.startWrite(write); !errors.Is(err, errCloudDiscoveryRunning) {
		t.Fatalf("write from a running discovery: err = %v", err)
	}
	close(release)
	waitJob(t, s, id)
	write.Hashes = nil
	if _, err := s.startWrite(write); !errors.Is(err, errCloudNoPreview) {
		t.Fatalf("write without the preview: err = %v", err)
	}
	write.Clusters = []string{"unknown"}
	if _, err := s.previewWrite(write); !errors.Is(err, errCloudRequest) {
		t.Fatalf("an unknown cluster: err = %v", err)
	}
}

func TestCloudService_JobExpires(t *testing.T) {
	s, _ := newTestCloudService(t, &fakeCloud{list: listFake})
	s.ttl = 50 * time.Millisecond
	id := discover(t, s)
	deadline := time.Now().Add(3 * time.Second)
	for s.activeJobID() == id {
		if time.Now().After(deadline) {
			t.Fatal("the finished job outlived its time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCloudService_StopCancels(t *testing.T) {
	fake := &fakeCloud{list: func(ctx context.Context, _, _ string) ([]CloudCluster, error) {
		<-ctx.Done()
		return nil, errCloudCancelled
	}}
	s, _ := newTestCloudService(t, fake)
	id, err := s.startDiscovery(CloudDiscoveryRequest{Provider: "fake", Identities: []CloudDiscoveryIdentity{{Identity: "a", Scopes: []string{"r1"}}}})
	if err != nil {
		t.Fatal(err)
	}
	job, _ := s.activeJob(id)
	signInDone := make(chan error, 1)
	go func() { signInDone <- s.signIn("fake", "a") }()
	time.Sleep(50 * time.Millisecond)
	start := time.Now()
	s.stop()
	if time.Since(start) > 2*cloudStopWait {
		t.Fatalf("stop took %v", time.Since(start))
	}
	if !job.wait(time.Second) {
		t.Fatal("the job's workers still run")
	}
	select {
	case err := <-signInDone:
		if !errors.Is(err, errCloudCancelled) {
			t.Fatalf("sign-in ended with %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("the sign-in still runs")
	}
	if _, err := s.identities("fake"); !errors.Is(err, errCloudStopped) {
		t.Fatalf("a call after stop: err = %v", err)
	}
	if _, err := s.startDiscovery(CloudDiscoveryRequest{Provider: "fake", Identities: []CloudDiscoveryIdentity{{Identity: "a", Scopes: []string{"r1"}}}}); !errors.Is(err, errCloudStopped) {
		t.Fatalf("a job after stop: err = %v", err)
	}
}

func TestCloudProcesses_Limits(t *testing.T) {
	procs := newCloudProcesses(map[string]cloudProvider{"one": &fakeCloud{limit: 2}, "two": &fakeCloud{limit: 5}})
	short := func() context.Context {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		t.Cleanup(cancel)
		return ctx
	}
	var releases []func()
	for i := 0; i < 2; i++ {
		release, err := procs.acquire(context.Background(), "one")
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	if _, err := procs.acquire(short(), "one"); err == nil {
		t.Fatal("a third process of a provider limited to two")
	}
	for i := 0; i < cloudProcessLimit-2; i++ {
		release, err := procs.acquire(context.Background(), "two")
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	if _, err := procs.acquire(short(), "two"); err == nil {
		t.Fatalf("process %d of the wizard ran", cloudProcessLimit+1)
	}
	releases[0]()
	if release, err := procs.acquire(short(), "two"); err != nil {
		t.Fatal("a freed slot was not given out")
	} else {
		release()
	}
	if _, err := procs.acquire(context.Background(), "unknown"); err == nil {
		t.Fatal("an unknown provider got a slot")
	}
}
