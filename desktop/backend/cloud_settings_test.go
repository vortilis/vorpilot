// cloud_settings_test.go — the clusters the person ignores and the
// connections, in config.json:
//   - added in order, updated in place, taken out; nothing written when
//     nothing changes; the wizard's part left out once empty;
//   - a connection is kept once its identity's sign-in check passed, when
//     asked; one that cannot be saved says so on the check; one naming
//     nothing to list or an unknown cloud is refused;
//   - the rest of config.json stays; a file without the part reads as none;
//   - the service marks what it holds at once: the active discovery's
//     clusters and those it lists later, and the kept ones of a discovery a
//     write replaced; an unknown cloud or an empty id is refused.
package backend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestSaveCloudIgnored(t *testing.T) {
	path := isolateAppConfig(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"kubeconfigPaths":["/a"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readCloudIgnored(); got == nil || len(got) != 0 {
		t.Fatalf("a file without the part: %#v, want an empty list", got)
	}
	one := CloudIgnoredCluster{Provider: "aws", ID: "arn:one", Name: "one", Region: "eu-central-1"}
	two := CloudIgnoredCluster{Provider: "gcp", ID: "projects/p/locations/l/clusters/two", Name: "two", Region: "l"}
	for _, c := range []CloudIgnoredCluster{one, two} {
		if err := saveCloudIgnored(c, true); err != nil {
			t.Fatal(err)
		}
	}
	renamed := one
	renamed.Name = "one-renamed"
	if err := saveCloudIgnored(renamed, true); err != nil {
		t.Fatal(err)
	}
	if got := readCloudIgnored(); !reflect.DeepEqual(got, []CloudIgnoredCluster{renamed, two}) {
		t.Fatalf("ignored = %+v, want one updated in place, then two", got)
	}
	if got := LoadAppConfigFrom(path).KubeconfigPaths; !reflect.DeepEqual(got, []string{"/a"}) {
		t.Fatalf("the selection = %q, want it kept", got)
	}

	// A save renames a new file over the old one: the same file means none.
	before := stat(t, path)
	for _, call := range []struct {
		c  CloudIgnoredCluster
		on bool
	}{{renamed, true}, {CloudIgnoredCluster{Provider: "aws", ID: "arn:other"}, false}} {
		if err := saveCloudIgnored(call.c, call.on); err != nil {
			t.Fatal(err)
		}
	}
	if !os.SameFile(before, stat(t, path)) {
		t.Fatal("config.json written without a change")
	}

	for _, c := range []CloudIgnoredCluster{{Provider: "aws", ID: "arn:one"}, two} {
		if err := saveCloudIgnored(c, false); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"cloud"`) {
		t.Fatalf("config.json = %s, want the wizard's part left out once empty", data)
	}
}

func TestSaveCloudConnection(t *testing.T) {
	path := isolateAppConfig(t)
	if got := readCloudConnections(); got == nil || len(got) != 0 {
		t.Fatalf("no config.json: %#v, want an empty list", got)
	}
	prod := CloudConnection{Provider: "aws", Identity: "prod", Scopes: []string{"eu-central-1"}}
	dev := CloudConnection{Provider: "gcp", Identity: "dev@example.com", AllScopes: true, Scopes: []string{}}
	for _, c := range []CloudConnection{prod, dev} {
		if err := saveCloudConnection(c); err != nil {
			t.Fatal(err)
		}
	}
	all := prod
	all.AllScopes, all.Scopes = true, []string{"eu-central-1", "us-east-1"}
	if err := saveCloudConnection(all); err != nil {
		t.Fatal(err)
	}
	if got := readCloudConnections(); !reflect.DeepEqual(got, []CloudConnection{all, dev}) {
		t.Fatalf("connections = %+v, want prod replaced in place, then dev", got)
	}
	before := stat(t, path)
	if err := saveCloudConnection(all); err != nil {
		t.Fatal(err)
	}
	if err := deleteCloudConnection("aws", "nobody"); err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, stat(t, path)) {
		t.Fatal("config.json written without a change")
	}
	if err := saveCloudIgnored(CloudIgnoredCluster{Provider: "aws", ID: "arn:x"}, true); err != nil {
		t.Fatal(err)
	}
	for _, c := range []CloudConnection{all, dev} {
		if err := deleteCloudConnection(c.Provider, c.Identity); err != nil {
			t.Fatal(err)
		}
	}
	if got := readCloudIgnored(); len(got) != 1 {
		t.Fatalf("the ignored clusters went with the connections: %+v", got)
	}
}

func TestCloudConnection_Valid(t *testing.T) {
	for _, tc := range []struct {
		name string
		c    CloudConnection
		want bool
	}{
		{"scopes", CloudConnection{Identity: "a", Scopes: []string{"r1"}}, true},
		{"all", CloudConnection{Identity: "a", AllScopes: true}, true},
		{"no identity", CloudConnection{AllScopes: true}, false},
		{"nothing to list", CloudConnection{Identity: "a"}, false},
		{"empty scope", CloudConnection{Identity: "a", Scopes: []string{""}}, false},
		{"scope twice", CloudConnection{Identity: "a", Scopes: []string{"r1", "r1"}}, false},
	} {
		if got := tc.c.valid(); got != tc.want {
			t.Errorf("%s: valid = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestCloudService_RememberConnection: an identity to remember is kept, with
// its scopes, once its sign-in check passes (a notice too); one whose check
// fails, or not to remember, is not.
func TestCloudService_RememberConnection(t *testing.T) {
	fake := &fakeCloud{
		list: listFake,
		signInErr: map[string]error{
			"b": &cloudError{Class: cloudClassSignIn, Message: "sign in"},
			"c": &cloudNotice{Class: "region-not-enabled", Message: "moved"},
		},
	}
	s, _ := newTestCloudService(t, fake)
	id, err := s.startDiscovery(CloudDiscoveryRequest{Provider: "fake", Identities: []CloudDiscoveryIdentity{
		{Identity: "a", Scopes: []string{"r1"}, AllScopes: true, Remember: true},
		{Identity: "b", Scopes: []string{"r1"}, Remember: true},
		{Identity: "c", Scopes: []string{"r1"}, Remember: true},
		{Identity: "d", Scopes: []string{"r1"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := waitJob(t, s, id)
	want := []CloudConnection{
		{Provider: "fake", Identity: "a", AllScopes: true, Scopes: []string{"r1"}},
		{Provider: "fake", Identity: "c", Scopes: []string{"r1"}},
	}
	got := readCloudConnections()
	sort.Slice(got, func(i, j int) bool { return got[i].Identity < got[j].Identity })
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("connections = %+v, want %+v", got, want)
	}
	for _, u := range snapshot.Units {
		if u.Identity == "c" && u.Stage == cloudStageSignIn && (u.State != cloudUnitDone || u.Message != "moved") {
			t.Fatalf("c's check = %+v, want done with its notice", u)
		}
	}
	if err := s.setConnection(CloudConnection{Provider: "fake", Identity: "e"}); !errors.Is(err, errCloudRequest) {
		t.Fatalf("a connection listing nothing: %v", err)
	}
	if err := s.setConnection(CloudConnection{Provider: "nope", Identity: "e", AllScopes: true}); !errors.Is(err, errCloudProvider) {
		t.Fatalf("an unknown cloud: %v", err)
	}
}

// TestRememberAfter_SaveFails: a connection that cannot be saved leaves the
// check done, saying so after its own notice; a failed check stays failed.
func TestRememberAfter_SaveFails(t *testing.T) {
	path := isolateAppConfig(t)
	if err := os.MkdirAll(path, 0o700); err != nil { // a directory where config.json goes
		t.Fatal(err)
	}
	c := CloudConnection{Provider: "fake", Identity: "a", AllScopes: true}
	var notice *cloudNotice
	err := rememberAfter(c, &cloudNotice{Class: "region-not-enabled", Message: "moved"})
	if !errors.As(err, &notice) || notice.Class != cloudNoticeNotRemembered || !strings.HasPrefix(notice.Message, "moved; signed in, but") {
		t.Fatalf("err = %v", err)
	}
	failed := &cloudError{Class: cloudClassSignIn, Message: "sign in"}
	if err := rememberAfter(c, failed); err != failed {
		t.Fatalf("a failed check = %v", err)
	}
}

func stat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// clusterIgnored is whether the snapshot's cluster key is marked ignored.
func clusterIgnored(t *testing.T, clusters []CloudCluster, key string) bool {
	t.Helper()
	for _, c := range clusters {
		if c.Key == key {
			return c.Ignored
		}
	}
	t.Fatalf("no cluster %s", key)
	return false
}

func TestCloudService_Ignored(t *testing.T) {
	s, _ := newTestCloudService(t, &fakeCloud{list: listFake})
	if err := saveCloudIgnored(CloudIgnoredCluster{Provider: "fake", ID: "id-one", Name: "one"}, true); err != nil {
		t.Fatal(err)
	}
	jobID := discover(t, s)
	clusters := waitJob(t, s, jobID).Clusters
	if !clusterIgnored(t, clusters, fakeKey("a", "one")) || !clusterIgnored(t, clusters, fakeKey("b", "one")) {
		t.Fatalf("one is ignored for every identity: %+v", clusters)
	}
	if clusterIgnored(t, clusters, fakeKey("a", "two")) {
		t.Fatal("two is not ignored")
	}

	if err := s.setIgnored(CloudIgnoredCluster{Provider: "fake", ID: "id-two", Name: "two"}, true); err != nil {
		t.Fatal(err)
	}
	if err := s.setIgnored(CloudIgnoredCluster{Provider: "fake", ID: "id-one"}, false); err != nil {
		t.Fatal(err)
	}
	job, err := s.activeJob(jobID)
	if err != nil {
		t.Fatal(err)
	}
	clusters = job.snapshot().Clusters
	if clusterIgnored(t, clusters, fakeKey("a", "one")) || !clusterIgnored(t, clusters, fakeKey("b", "two")) {
		t.Fatalf("the active discovery's marks: %+v, want two ignored, one not", clusters)
	}
	if got := readCloudIgnored(); len(got) != 1 || got[0].ID != "id-two" {
		t.Fatalf("config.json holds %+v, want two only", got)
	}

	// A write replaces the discovery: its kept clusters are marked too.
	write(t, s, CloudWriteRequest{JobID: jobID, Clusters: []string{fakeKey("a", "one")}, Target: cloudTargetOwn})
	if err := s.setIgnored(CloudIgnoredCluster{Provider: "fake", ID: "id-one"}, true); err != nil {
		t.Fatal(err)
	}
	kept, err := s.discoveredClusters(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if !clusterIgnored(t, kept, fakeKey("b", "one")) {
		t.Fatalf("the kept clusters: %+v, want one ignored", kept)
	}

	if err := s.setIgnored(CloudIgnoredCluster{Provider: "nope", ID: "x"}, true); !errors.Is(err, errCloudProvider) {
		t.Fatalf("an unknown cloud: %v", err)
	}
	if err := s.setIgnored(CloudIgnoredCluster{Provider: "fake"}, true); !errors.Is(err, errCloudRequest) {
		t.Fatalf("no id: %v", err)
	}
}

// TestCloudService_IgnoredWhileListing: a cluster ignored while the
// discovery runs is marked when a later list brings it.
func TestCloudService_IgnoredWhileListing(t *testing.T) {
	release := make(chan struct{})
	fake := &fakeCloud{list: func(ctx context.Context, identity, scope string) ([]CloudCluster, error) {
		if identity == "b" {
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return fakeClusters(identity, scope, "one"), nil
	}}
	s, _ := newTestCloudService(t, fake)
	id, err := s.startDiscovery(CloudDiscoveryRequest{Provider: "fake", Identities: []CloudDiscoveryIdentity{
		{Identity: "a", Scopes: []string{"r1"}},
		{Identity: "b", Scopes: []string{"r1"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		job, err := s.activeJob(id)
		return err == nil && len(job.snapshot().Clusters) == 1
	})
	if err := s.setIgnored(CloudIgnoredCluster{Provider: "fake", ID: "id-one"}, true); err != nil {
		t.Fatal(err)
	}
	close(release)
	clusters := waitJob(t, s, id).Clusters
	if !clusterIgnored(t, clusters, fakeKey("a", "one")) || !clusterIgnored(t, clusters, fakeKey("b", "one")) {
		t.Fatalf("clusters = %+v, want one ignored for both identities", clusters)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
