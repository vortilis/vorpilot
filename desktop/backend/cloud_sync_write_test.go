// cloud_sync_write_test.go — the write of a sync's finding, over a fake
// cloud (no CLI), on entries the wizard wrote into a temporary home:
//   - add, replace and delete in one edit, one Undo; the preview says each;
//   - a replace takes the address and CA the CLI wrote, removes a CA it does
//     not write and insecure-skip-tls-verify, keeps the entry's name;
//   - a delete takes the marked entries only, keeping a cluster and user an
//     unmarked context still uses (all of them: nothing deleted, said so);
//     entries the wizard did not write stay, those with the same address and
//     the one a marked context was pointed at too;
//   - an entry changed or gone since the sync is skipped, said in the result;
//     a new cluster whose entry failed stops neither replace nor delete, one a
//     file came to hold is not even asked for;
//   - ignoring a cluster after a write keeps the sync writable;
//   - a request naming what the sync did not find, or nothing, is refused.
package backend

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// syncedService is seedSync after a sync that found a's one changed (its
// address moved), two gone and three of r3 new.
func syncedService(t *testing.T, fake *fakeCloud) (*cloudService, string) {
	t.Helper()
	return syncedServiceAfter(t, fake, nil)
}

// syncedServiceAfter is syncedService with the files changed by prepare
// before the sync.
func syncedServiceAfter(t *testing.T, fake *fakeCloud, prepare func()) (*cloudService, string) {
	t.Helper()
	s := seedSync(t, fake)
	if prepare != nil {
		prepare()
	}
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
	snapshot := syncNow(t, s)
	if diff := snapshot.Sync; len(diff.Changed) != 1 || len(diff.Gone) != 1 || len(diff.New) != 1 {
		t.Fatalf("sync = %+v", diff)
	}
	return s, snapshot.ID
}

// writeSync previews req, writes it and returns the write's result.
func writeSync(t *testing.T, s *cloudService, req CloudSyncRequest) (CloudSyncPreview, *CloudWriteResult) {
	t.Helper()
	preview, err := s.previewSync(req)
	if err != nil {
		t.Fatal(err)
	}
	req.Hashes = preview.Hashes
	id, err := s.startSyncWrite(req)
	if err != nil {
		t.Fatal(err)
	}
	return preview, waitJob(t, s, id).Result
}

func loadOwn(t *testing.T) *clientcmdapi.Config {
	t.Helper()
	config, err := clientcmd.LoadFromFile(cloudTargetPath(cloudTargetOwn))
	if err != nil {
		t.Fatal(err)
	}
	return config
}

// editOwnEntries makes req on the own file through the kubeconfig page's editor.
func editOwnEntries(t *testing.T, req KubeconfigEditRequest) {
	t.Helper()
	own := cloudTargetPath(cloudTargetOwn)
	editor := &kubeconfigEditor{paths: func() []string { return []string{own} }, backupDir: t.TempDir(), now: time.Now}
	req.Hashes = readCloudKnown([]string{own}).hashes
	if _, err := editor.edit(req); err != nil {
		t.Fatal(err)
	}
}

// editOwn rewrites the own file's text with change, as a person would.
func editOwn(t *testing.T, change func(string) string) {
	t.Helper()
	path := cloudTargetPath(cloudTargetOwn)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(change(string(data))), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCloudSyncWrite_AllInOneEdit(t *testing.T) {
	s, jobID := syncedService(t, &fakeCloud{})
	before, err := os.ReadFile(cloudTargetPath(cloudTargetOwn))
	if err != nil {
		t.Fatal(err)
	}
	req := CloudSyncRequest{
		JobID: jobID, Add: []string{fakeKey("a", "three")}, Replace: []string{fakeKey("a", "one")},
		Delete: []string{fakeKey("a", "two")}, Target: cloudTargetOwn,
	}
	preview, result := writeSync(t, s, req)
	// The own file was not watched since the app's start: the new cluster shows after a restart.
	if len(preview.Entries) != 1 || preview.Entries[0].Name != "fake-a-r3-three" || !preview.NeedsRestart {
		t.Errorf("preview entries = %+v, restart %v", preview.Entries, preview.NeedsRestart)
	}
	if len(preview.Replaced) != 1 || preview.Replaced[0].NewServer != "https://one-moved.example" || preview.Replaced[0].CAChanged {
		t.Errorf("preview replaced = %+v", preview.Replaced)
	}
	if len(preview.Deleted) != 3 || len(preview.Kept) != 0 || len(preview.Skipped) != 0 {
		t.Errorf("preview deleted %+v, kept %+v, skipped %+v", preview.Deleted, preview.Kept, preview.Skipped)
	}
	if result == nil || result.Error != "" || result.EditID == "" ||
		!reflect.DeepEqual(result.Replaced, []string{fakeKey("a", "one")}) || !reflect.DeepEqual(result.Deleted, []string{fakeKey("a", "two")}) ||
		len(result.Written) != 1 || result.Written[0].Name != "fake-a-r3-three" {
		t.Fatalf("result = %+v", result)
	}
	config := loadOwn(t)
	if c := config.Clusters["fake-a-r1-one"]; c == nil || c.Server != "https://one-moved.example" || string(c.CertificateAuthorityData) != "ca" {
		t.Errorf("one = %+v", c)
	} else if marker, ok := readCloudMarker(c.Extensions); !ok || marker.Cluster != "id-one" {
		t.Errorf("one's marker = %+v: a replace keeps it", marker)
	}
	if config.Contexts["fake-a-r1-two"] != nil || config.Clusters["fake-a-r1-two"] != nil || config.AuthInfos["fake-a-r1-two"] != nil {
		t.Error("two's entries are still there")
	}
	if config.Contexts["fake-a-r3-three"] == nil {
		t.Error("three was not added")
	}
	if err := s.editor.undo(result.EditID); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(cloudTargetPath(cloudTargetOwn))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Error("Undo did not take the whole edit back")
	}
}

// TestCloudSyncWrite_ReplaceTakesTheCLIs: a CLI writing no CA (a DNS
// endpoint) leaves the entry without one, and insecure-skip-tls-verify goes.
func TestCloudSyncWrite_ReplaceTakesTheCLIs(t *testing.T) {
	fake := &fakeCloud{}
	s := seedSync(t, fake)
	editOwn(t, func(text string) string {
		return strings.Replace(text, "    server: https://one.example\n", "    server: https://one.example\n    insecure-skip-tls-verify: true\n", 1)
	})
	fake.list = func(_ context.Context, identity, scope string) ([]CloudCluster, error) {
		listed := fakeClusters(identity, scope, "one", "two")
		listed[0].Server = "https://one-dns.example"
		return listed, nil
	}
	fake.noCA = true
	snapshot := syncNow(t, s)
	if len(snapshot.Sync.Changed) != 1 || !snapshot.Sync.Changed[0].CAChanged {
		t.Fatalf("sync = %+v", snapshot.Sync)
	}
	_, result := writeSync(t, s, CloudSyncRequest{JobID: snapshot.ID, Replace: []string{fakeKey("a", "one")}})
	if result == nil || result.Error != "" {
		t.Fatalf("result = %+v", result)
	}
	c := loadOwn(t).Clusters["fake-a-r1-one"]
	if c.Server != "https://one-dns.example" || c.CertificateAuthorityData != nil || c.InsecureSkipTLSVerify {
		t.Fatalf("one = %+v", c)
	}
}

// TestCloudSyncWrite_DeleteKeepsWhatIsUsed: a gone entry's cluster and user
// stay while a context of the person's own uses them.
func TestCloudSyncWrite_DeleteKeepsWhatIsUsed(t *testing.T) {
	s, jobID := syncedService(t, &fakeCloud{})
	editOwn(t, func(text string) string {
		return strings.Replace(text, "contexts:\n", "contexts:\n- context:\n    cluster: fake-a-r1-two\n    user: fake-a-r1-two\n  name: mine\n", 1)
	})
	preview, result := writeSync(t, s, CloudSyncRequest{JobID: jobID, Delete: []string{fakeKey("a", "two")}})
	if len(preview.Deleted) != 1 || preview.Deleted[0].Name != "fake-a-r1-two" || len(preview.Kept) != 2 {
		t.Fatalf("preview deleted %+v, kept %+v", preview.Deleted, preview.Kept)
	}
	if result == nil || result.Error != "" {
		t.Fatalf("result = %+v", result)
	}
	config := loadOwn(t)
	if config.Contexts["mine"] == nil || config.Clusters["fake-a-r1-two"] == nil || config.Contexts["fake-a-r1-two"] != nil {
		t.Fatal("the marked context went, its cluster and user stayed for mine")
	}
}

// TestCloudSyncWrite_SkipsWhatChangedSince: an entry edited or removed since
// the sync is left; the rest is written.
func TestCloudSyncWrite_SkipsWhatChangedSince(t *testing.T) {
	s, jobID := syncedService(t, &fakeCloud{})
	editOwn(t, func(text string) string {
		return strings.Replace(text, "https://one.example", "https://one-by-hand.example", 1)
	})
	preview, result := writeSync(t, s, CloudSyncRequest{
		JobID: jobID, Replace: []string{fakeKey("a", "one")}, Delete: []string{fakeKey("a", "two")},
	})
	if len(preview.Skipped) != 1 || preview.Skipped[0].Reason != "it changed in the files since the sync" {
		t.Fatalf("preview skipped = %+v", preview.Skipped)
	}
	if result == nil || result.Error != "" || len(result.Skipped) != 1 || len(result.Replaced) != 0 || len(result.Deleted) != 1 {
		t.Fatalf("result = %+v", result)
	}
	if c := loadOwn(t).Clusters["fake-a-r1-one"]; c.Server != "https://one-by-hand.example" {
		t.Fatalf("one = %+v: the person's change was overwritten", c)
	}
	// Nothing left once two is gone too: refused, said.
	preview, err := s.previewSync(CloudSyncRequest{JobID: jobID, Delete: []string{fakeKey("a", "two")}})
	if err != nil || len(preview.Skipped) != 1 || preview.Skipped[0].Reason != "it is no longer in the files" {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	id, err := s.startSyncWrite(CloudSyncRequest{JobID: jobID, Delete: []string{fakeKey("a", "two")}, Hashes: preview.Hashes})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitJob(t, s, id).Result; result == nil || !strings.Contains(result.Error, "nothing is left to write") {
		t.Fatalf("result = %+v", result)
	}
}

// TestCloudSyncWrite_AddFailureStopsNothing: a new cluster whose entry the
// CLI could not write is left out; the replace goes on.
func TestCloudSyncWrite_AddFailureStopsNothing(t *testing.T) {
	fake := &fakeCloud{}
	s, jobID := syncedService(t, fake)
	fake.refuse = map[string]error{"three": cloudFailure("no access")}
	_, result := writeSync(t, s, CloudSyncRequest{
		JobID: jobID, Add: []string{fakeKey("a", "three")}, Replace: []string{fakeKey("a", "one")}, Target: cloudTargetOwn,
	})
	if result == nil || result.Error != "" || len(result.Written) != 0 || len(result.Replaced) != 1 {
		t.Fatalf("result = %+v", result)
	}
}

// TestCloudSyncWrite_UnmarkedEntriesStay: entries the wizard did not write
// stay as they are — one with a changed cluster's address, one with a gone
// cluster's address, and one a gone entry's context was pointed at.
func TestCloudSyncWrite_UnmarkedEntriesStay(t *testing.T) {
	s, jobID := syncedServiceAfter(t, &fakeCloud{}, func() {
		editOwn(t, func(text string) string {
			text = strings.Replace(text, "clusters:\n", "clusters:\n- cluster:\n    server: https://one.example\n  name: mine-one\n"+
				"- cluster:\n    server: https://two.example\n  name: mine-two\n", 1)
			return strings.Replace(text, "cluster: fake-a-r1-two\n", "cluster: mine-two\n", 1)
		})
	})
	_, result := writeSync(t, s, CloudSyncRequest{
		JobID: jobID, Replace: []string{fakeKey("a", "one")}, Delete: []string{fakeKey("a", "two")},
	})
	if result == nil || result.Error != "" {
		t.Fatalf("result = %+v", result)
	}
	config := loadOwn(t)
	if c := config.Clusters["mine-one"]; c == nil || c.Server != "https://one.example" {
		t.Errorf("mine-one = %+v: an unmarked entry with the old address was changed", c)
	}
	if config.Clusters["mine-two"] == nil {
		t.Error("mine-two, which the gone entry's context was pointed at, was deleted")
	}
	if config.Contexts["fake-a-r1-two"] != nil || config.Clusters["fake-a-r1-two"] != nil {
		t.Error("the gone entry's marked context and unused marked cluster stayed")
	}
	if c := config.Clusters["fake-a-r1-one"]; c.Server != "https://one-moved.example" {
		t.Errorf("one = %+v", c)
	}
}

// TestCloudSyncWrite_DeleteKeepingAll: a gone entry whose marked cluster and
// user a context of the person's own still uses deletes nothing, and says so.
func TestCloudSyncWrite_DeleteKeepingAll(t *testing.T) {
	s, jobID := syncedServiceAfter(t, &fakeCloud{}, func() {
		own := cloudTargetPath(cloudTargetOwn)
		editOwnEntries(t, KubeconfigEditRequest{
			Op: opDeleteEntries, Entries: []KubeconfigEntryRef{{Kind: kindContext, Name: "fake-a-r1-two", File: own}},
		})
		editOwnEntries(t, KubeconfigEditRequest{
			Op: opCreateContext, File: own, NewName: "mine", Cluster: "fake-a-r1-two", User: "fake-a-r1-two",
		})
	})
	preview, err := s.previewSync(CloudSyncRequest{JobID: jobID, Delete: []string{fakeKey("a", "two")}})
	if err != nil {
		t.Fatal(err)
	}
	if preview.Deleted == nil || len(preview.Deleted) != 0 {
		t.Fatalf("deleted = %#v, want an empty list", preview.Deleted)
	}
	id, err := s.startSyncWrite(CloudSyncRequest{JobID: jobID, Delete: []string{fakeKey("a", "two")}, Hashes: preview.Hashes})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitJob(t, s, id).Result; result == nil || !strings.Contains(result.Error, "nothing is left") || len(result.Deleted) != 0 {
		t.Fatalf("result = %+v", result)
	}
}

// TestCloudSyncWrite_IgnoreKeepsTheSync: ignoring a new cluster after a write
// leaves the sync's finding writable again.
func TestCloudSyncWrite_IgnoreKeepsTheSync(t *testing.T) {
	s, jobID := syncedService(t, &fakeCloud{})
	writeSync(t, s, CloudSyncRequest{JobID: jobID, Replace: []string{fakeKey("a", "one")}})
	if err := s.setIgnored(CloudIgnoredCluster{Provider: "fake", ID: "id-three"}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.previewSync(CloudSyncRequest{JobID: jobID, Delete: []string{fakeKey("a", "two")}}); err != nil {
		t.Fatalf("the sync is gone after an ignore: %v", err)
	}
	if _, err := s.discoveredClusters(jobID); !errors.Is(err, errCloudNoJob) {
		t.Fatalf("a sync's clusters went to the wizard's write: %v", err)
	}
}

// TestCloudSyncWrite_NewHeldMeanwhile: a new cluster a file came to hold
// since the sync is neither asked of its CLI nor added; the rest goes on.
func TestCloudSyncWrite_NewHeldMeanwhile(t *testing.T) {
	s, jobID := syncedService(t, &fakeCloud{})
	editOwn(t, func(text string) string {
		return strings.Replace(text, "clusters:\n", "clusters:\n- cluster:\n    server: https://three.example\n  name: mine-three\n", 1)
	})
	preview, result := writeSync(t, s, CloudSyncRequest{
		JobID: jobID, Add: []string{fakeKey("a", "three")}, Replace: []string{fakeKey("a", "one")}, Target: cloudTargetOwn,
	})
	if len(preview.Entries) != 0 || len(preview.Skipped) != 1 || preview.Skipped[0].Reason != "a file holds it now" {
		t.Fatalf("preview = %+v", preview)
	}
	if result == nil || result.Error != "" || len(result.Written) != 0 || len(result.Replaced) != 1 || len(result.Skipped) != 1 {
		t.Fatalf("result = %+v", result)
	}
	job, err := s.activeJob(s.activeJobID())
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range job.snapshot().Units {
		if u.Stage == cloudStageCredentials {
			t.Fatalf("the CLI was asked for %s", u.Cluster)
		}
	}
}

func TestCloudSyncWrite_Refusals(t *testing.T) {
	s, jobID := syncedService(t, &fakeCloud{})
	for name, req := range map[string]CloudSyncRequest{
		"nothing chosen":   {JobID: jobID},
		"not found so":     {JobID: jobID, Delete: []string{fakeKey("a", "one")}},
		"named twice":      {JobID: jobID, Replace: []string{fakeKey("a", "one"), fakeKey("a", "one")}},
		"added, no target": {JobID: jobID, Add: []string{fakeKey("a", "three")}},
	} {
		if _, err := s.previewSync(req); !errors.Is(err, errCloudRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.previewSync(CloudSyncRequest{JobID: "other", Delete: []string{fakeKey("a", "two")}}); !errors.Is(err, errCloudNoJob) {
		t.Errorf("another job: %v", err)
	}
	if _, err := s.startSyncWrite(CloudSyncRequest{JobID: jobID, Delete: []string{fakeKey("a", "two")}}); !errors.Is(err, errCloudNoPreview) {
		t.Errorf("no preview: %v", err)
	}
}
