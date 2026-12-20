// cloud_sync_test.go — a sync over a fake cloud (no CLI), on entries the
// wizard wrote into a temporary home:
//   - new, gone and changed found together; gone only when the cloud says
//     not found, changed only when what the CLI writes differs;
//   - not checked, with the reason: a list not whole, a sign-in that did not
//     pass, an identity the CLI does not know, a confirmation that failed,
//     a marker of another version;
//   - not new: a cluster marked under another identity, ignored, not ready,
//     or found by an entry's scope that no connection lists;
//   - copies of one cluster in two files are one entry; an entry renamed by
//     hand is found by its marker;
//   - two clouds in one sync, an identity of one cancelled alone; a
//     connection of all scopes lists each scope once;
//   - a retry runs it again and finds anew; nothing to sync is refused.
package backend

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

// seedSync is a service over fake whose own file holds a's clusters one and
// two of r1, written by the wizard.
func seedSync(t *testing.T, fake *fakeCloud) *cloudService {
	t.Helper()
	if fake.list == nil {
		fake.list = listFake
	}
	s, _ := newTestCloudService(t, fake)
	jobID := discover(t, s)
	result := write(t, s, CloudWriteRequest{JobID: jobID, Clusters: []string{fakeKey("a", "one"), fakeKey("a", "two")}, Target: cloudTargetOwn}).Result
	if result == nil || result.Error != "" {
		t.Fatalf("seed write = %+v", result)
	}
	return s
}

// syncNow runs a sync to its finding.
func syncNow(t *testing.T, s *cloudService) CloudJobSnapshot {
	t.Helper()
	id, err := s.startSync()
	if err != nil {
		t.Fatal(err)
	}
	return syncFound(t, s, id)
}

// syncFound waits for the finding of sync id.
func syncFound(t *testing.T, s *cloudService, id string) CloudJobSnapshot {
	t.Helper()
	waitJob(t, s, id)
	var snapshot CloudJobSnapshot
	waitFor(t, func() bool {
		job, err := s.activeJob(id)
		if err != nil {
			t.Fatal(err)
		}
		snapshot = job.snapshot()
		return snapshot.Sync != nil
	})
	return snapshot
}

func entryKeys(entries []CloudSyncEntry) []string {
	keys := []string{}
	for _, e := range entries {
		keys = append(keys, e.Key)
	}
	return keys
}

func TestCloudSync_NewGoneChanged(t *testing.T) {
	fake := &fakeCloud{}
	s := seedSync(t, fake)
	if err := saveCloudConnection(CloudConnection{Provider: "fake", Identity: "a", Scopes: []string{"r1", "r3"}}); err != nil {
		t.Fatal(err)
	}
	fake.list = func(_ context.Context, identity, scope string) ([]CloudCluster, error) {
		switch scope {
		case "r1":
			moved := fakeClusters(identity, scope, "one")
			moved[0].Server = "https://one-moved.example"
			return moved, nil
		case "r3":
			return fakeClusters(identity, scope, "three"), nil
		}
		return nil, nil
	}
	fake.found = func(_, _, id string) (bool, error) { return id != "id-two", nil }
	diff := syncNow(t, s).Sync
	if !reflect.DeepEqual(diff.New, []string{fakeKey("a", "three")}) {
		t.Errorf("new = %v", diff.New)
	}
	if got := entryKeys(diff.Gone); !reflect.DeepEqual(got, []string{fakeKey("a", "two")}) {
		t.Errorf("gone = %v", got)
	}
	target := cloudTargetPath(cloudTargetOwn)
	want := CloudSyncEntry{
		Key: fakeKey("a", "one"), Provider: "fake", Identity: "a", Scope: "r1", Region: "r1", ClusterID: "id-one",
		Name: "fake-a-r1-one", Contexts: []string{"fake-a-r1-one"}, Files: []string{target},
		Server: "https://one.example", NewServer: "https://one-moved.example",
	}
	if len(diff.Changed) != 1 || !reflect.DeepEqual(diff.Changed[0], want) {
		t.Errorf("changed = %+v", diff.Changed)
	}
	if len(diff.NotChecked) != 0 || diff.InSync != 0 {
		t.Errorf("not checked %+v, in sync %d", diff.NotChecked, diff.InSync)
	}
}

// TestCloudSync_ChangedOnlyByTheCLI: a listed address that differs is only a
// candidate; what the CLI writes decides, and the same is in sync.
func TestCloudSync_ChangedOnlyByTheCLI(t *testing.T) {
	fake := &fakeCloud{}
	s := seedSync(t, fake)
	fake.list = func(_ context.Context, identity, scope string) ([]CloudCluster, error) {
		listed := fakeClusters(identity, scope, "one", "two")
		listed[0].Server = "https://one-dns.example"
		return listed, nil
	}
	fake.writes = func(c CloudCluster) string { return strings.Replace(c.Server, "-dns", "", 1) }
	snapshot := syncNow(t, s)
	if diff := snapshot.Sync; len(diff.Changed) != 0 || diff.InSync != 2 {
		t.Fatalf("diff = %+v, want both in sync", diff)
	}
	confirms := 0
	for _, u := range snapshot.Units {
		if u.Stage == cloudStageConfirm {
			confirms++
		}
	}
	if confirms != 1 {
		t.Fatalf("%d confirm units, want one for the address the list changed", confirms)
	}
}

func TestCloudSync_NotChecked(t *testing.T) {
	for _, tc := range []struct {
		name   string
		set    func(f *fakeCloud)
		reason string
		inSync int
	}{
		{"list not whole", func(f *fakeCloud) {
			f.list = func(_ context.Context, identity, scope string) ([]CloudCluster, error) {
				return fakeClusters(identity, scope, "one"), &cloudError{Class: cloudClassIncomplete, Message: "a zone did not answer"}
			}
		}, "r1 was not listed whole: a zone did not answer", 0},
		{"sign-in", func(f *fakeCloud) {
			f.signInErr = map[string]error{"a": &cloudError{Class: cloudClassSignIn, Message: "sign in again"}}
		}, "its sign-in check did not pass: sign in again", 0},
		{"unknown identity", func(f *fakeCloud) { f.known = []string{"b"} }, "the cloud's CLI on this machine does not know a", 0},
		{"confirmation failed", func(f *fakeCloud) {
			f.list = func(_ context.Context, identity, scope string) ([]CloudCluster, error) {
				return fakeClusters(identity, scope, "one"), nil
			}
			f.found = func(string, string, string) (bool, error) { return false, cloudFailure("another account") }
		}, "the cloud could not confirm what changed: another account", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeCloud{}
			s := seedSync(t, fake)
			tc.set(fake)
			diff := syncNow(t, s).Sync
			if len(diff.NotChecked) == 0 || diff.InSync != tc.inSync || len(diff.Gone)+len(diff.Changed) != 0 {
				t.Fatalf("diff = %+v", diff)
			}
			for _, e := range diff.NotChecked {
				if e.Reason != tc.reason {
					t.Errorf("%s: reason %q, want %q", e.Key, e.Reason, tc.reason)
				}
			}
		})
	}
}

// TestCloudSync_GoneOnlyByTheCloud: a cluster the list lacks but the cloud
// still has is not gone.
func TestCloudSync_GoneOnlyByTheCloud(t *testing.T) {
	fake := &fakeCloud{}
	s := seedSync(t, fake)
	fake.list = func(context.Context, string, string) ([]CloudCluster, error) { return nil, nil }
	if diff := syncNow(t, s).Sync; len(diff.Gone) != 0 || diff.InSync != 2 {
		t.Fatalf("diff = %+v, want both in sync", diff)
	}
}

// TestCloudSync_NotNew: only a connection's clusters that no file holds,
// ready and not ignored, are new.
func TestCloudSync_NotNew(t *testing.T) {
	fake := &fakeCloud{}
	s := seedSync(t, fake)
	if err := saveCloudConnection(CloudConnection{Provider: "fake", Identity: "b", Scopes: []string{"r1"}}); err != nil {
		t.Fatal(err)
	}
	if err := saveCloudIgnored(CloudIgnoredCluster{Provider: "fake", ID: "id-five"}, true); err != nil {
		t.Fatal(err)
	}
	fake.list = func(_ context.Context, identity, scope string) ([]CloudCluster, error) {
		if identity == "a" {
			return fakeClusters(identity, scope, "one", "two", "eight"), nil
		}
		listed := fakeClusters(identity, scope, "one", "two", "five", "six", "seven")
		listed[3].NotReady = true
		return listed, nil
	}
	if diff := syncNow(t, s).Sync; !reflect.DeepEqual(diff.New, []string{fakeKey("b", "seven")}) {
		t.Fatalf("new = %v, want b's seven only", diff.New)
	}
}

// TestCloudSync_CopiesAreOneEntry: the same cluster written into two files
// is one entry with both files.
func TestCloudSync_CopiesAreOneEntry(t *testing.T) {
	fake := &fakeCloud{}
	s := seedSync(t, fake)
	jobID := discover(t, s)
	write(t, s, CloudWriteRequest{JobID: jobID, Clusters: []string{fakeKey("a", "one")}, Target: cloudTargetDefault})
	fake.list = func(_ context.Context, identity, scope string) ([]CloudCluster, error) {
		listed := fakeClusters(identity, scope, "one", "two")
		listed[0].Server = "https://one-moved.example"
		return listed, nil
	}
	diff := syncNow(t, s).Sync
	if len(diff.Changed) != 1 || len(diff.Changed[0].Files) != 2 || len(diff.Changed[0].Contexts) != 2 {
		t.Fatalf("changed = %+v, want one entry in two files", diff.Changed)
	}
}

func TestCloudSync_OtherMarkerVersion(t *testing.T) {
	s := seedSync(t, &fakeCloud{})
	target := cloudTargetPath(cloudTargetOwn)
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(strings.ReplaceAll(string(data), "version: 1", "version: 2")), 0o600); err != nil {
		t.Fatal(err)
	}
	diff := syncNow(t, s).Sync
	if len(diff.NotChecked) != 2 || diff.NotChecked[0].Reason != "written by another version of VorPilot" {
		t.Fatalf("not checked = %+v", diff.NotChecked)
	}
}

// TestCloudSync_Retry: a retry runs the sync again, its finding gone until
// it ends, then found anew.
func TestCloudSync_Retry(t *testing.T) {
	fake := &fakeCloud{signInErr: map[string]error{"a": &cloudError{Class: cloudClassSignIn, Message: "sign in"}}}
	s := seedSync(t, &fakeCloud{})
	s.providers["fake"] = fake
	fake.list = listFake
	id, err := s.startSync()
	if err != nil {
		t.Fatal(err)
	}
	snapshot := syncFound(t, s, id)
	if len(snapshot.Sync.NotChecked) != 2 {
		t.Fatalf("diff = %+v", snapshot.Sync)
	}
	var check string
	for _, u := range snapshot.Units {
		if u.Stage == cloudStageSignIn {
			check = u.ID
		}
	}
	fake.signInErr = nil
	job, err := s.activeJob(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.retry(id, []string{check}); err != nil {
		t.Fatal(err)
	}
	if got := job.snapshot(); got.State == cloudJobRunning && got.Sync != nil {
		t.Fatal("a running sync still says what it found before")
	}
	if diff := syncFound(t, s, id).Sync; diff.InSync != 2 || len(diff.NotChecked) != 0 {
		t.Fatalf("after the retry: %+v", diff)
	}
}

// otherClusters lists clusters of the second cloud of a test.
func otherClusters(identity, scope string, names ...string) []CloudCluster {
	clusters := fakeClusters(identity, scope, names...)
	for i := range clusters {
		clusters[i].Provider = "other"
	}
	return clusters
}

// TestCloudSync_TwoClouds: one sync asks both clouds; cancelling an identity
// of one cloud cancels its units only, not the same name in the other.
func TestCloudSync_TwoClouds(t *testing.T) {
	listing := make(chan struct{})
	other := &fakeCloud{list: func(ctx context.Context, identity, scope string) ([]CloudCluster, error) {
		close(listing)
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	s, _ := newTestCloudServiceOf(t, map[string]cloudProvider{"fake": &fakeCloud{list: listFake}, "other": other})
	for _, c := range []CloudConnection{
		{Provider: "fake", Identity: "a", Scopes: []string{"r1"}}, {Provider: "other", Identity: "a", Scopes: []string{"r1"}},
	} {
		if err := saveCloudConnection(c); err != nil {
			t.Fatal(err)
		}
	}
	id, err := s.startSync()
	if err != nil {
		t.Fatal(err)
	}
	<-listing
	activeTestJob(s).cancelIdentity("other", "a")
	snapshot := syncFound(t, s, id)
	states := map[string]string{}
	for _, u := range snapshot.Units {
		if u.Stage == cloudStageClusters {
			states[u.Provider] = u.State
		}
	}
	if !reflect.DeepEqual(states, map[string]string{"fake": cloudUnitDone, "other": cloudUnitCancelled}) {
		t.Fatalf("lists = %v", states)
	}
	if want := []string{fakeKey("a", "one"), fakeKey("a", "two")}; !reflect.DeepEqual(snapshot.Sync.New, want) {
		t.Fatalf("new = %v, want the first cloud's", snapshot.Sync.New)
	}
	other.list = func(_ context.Context, identity, scope string) ([]CloudCluster, error) {
		return otherClusters(identity, scope, "three"), nil
	}
	var cancelled []string
	for _, u := range snapshot.Units {
		if u.State == cloudUnitCancelled {
			cancelled = append(cancelled, u.ID)
		}
	}
	if err := s.retry(id, cancelled); err != nil {
		t.Fatal(err)
	}
	if got := syncFound(t, s, id).Sync.New; len(got) != 3 || got[2] != cloudClusterKey("other", "a", "id-three") {
		t.Fatalf("new after the retry = %v", got)
	}
}

// TestCloudSync_ConnectionOfAllScopes: a connection of all scopes lists
// what its CLI lists, the entries' scope once, and finds new clusters there.
func TestCloudSync_ConnectionOfAllScopes(t *testing.T) {
	fake := &fakeCloud{}
	s := seedSync(t, fake)
	fake.scopeList = func(context.Context, string) ([]CloudScope, error) {
		return []CloudScope{{ID: "r1"}, {ID: "r3"}}, nil
	}
	fake.list = func(_ context.Context, identity, scope string) ([]CloudCluster, error) {
		if scope == "r3" {
			return fakeClusters(identity, scope, "three"), nil
		}
		return fakeClusters(identity, scope, "one", "two"), nil
	}
	if err := saveCloudConnection(CloudConnection{Provider: "fake", Identity: "a", AllScopes: true}); err != nil {
		t.Fatal(err)
	}
	snapshot := syncNow(t, s)
	if got := unitScopes(t, snapshot, "a", cloudStageClusters); len(got) != 2 {
		t.Fatalf("lists = %v, want r1 once and r3", got)
	}
	if diff := snapshot.Sync; !reflect.DeepEqual(diff.New, []string{fakeKey("a", "three")}) || diff.InSync != 2 {
		t.Fatalf("diff = %+v", diff)
	}
}

// TestCloudSync_RenamedEntry: an entry renamed by hand is the same entry,
// found by its marker under its new name.
func TestCloudSync_RenamedEntry(t *testing.T) {
	fake := &fakeCloud{}
	s := seedSync(t, fake)
	editOwnEntries(t, KubeconfigEditRequest{Op: opRenameContext, File: cloudTargetPath(cloudTargetOwn), Name: "fake-a-r1-one", NewName: "mine"})
	fake.list = func(_ context.Context, identity, scope string) ([]CloudCluster, error) {
		listed := fakeClusters(identity, scope, "one", "two")
		listed[0].Server = "https://one-moved.example"
		return listed, nil
	}
	diff := syncNow(t, s).Sync
	if len(diff.Changed) != 1 || diff.Changed[0].Key != fakeKey("a", "one") || diff.Changed[0].Name != "mine" || len(diff.New) != 0 {
		t.Fatalf("diff = %+v", diff)
	}
}

func TestCloudSync_NothingToSync(t *testing.T) {
	s, _ := newTestCloudService(t, &fakeCloud{list: listFake})
	if s.syncAvailable() {
		t.Fatal("a sync is offered with nothing to check")
	}
	if _, err := s.startSync(); !errors.Is(err, errCloudNothingToSync) {
		t.Fatalf("err = %v", err)
	}
	if err := saveCloudConnection(CloudConnection{Provider: "fake", Identity: "a", AllScopes: true}); err != nil {
		t.Fatal(err)
	}
	if !s.syncAvailable() {
		t.Fatal("a connection is something to sync")
	}
}
