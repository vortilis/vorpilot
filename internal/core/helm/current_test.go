// current_test.go: the current revision is the one `helm upgrade` starts from
// (last if deployed, else newest deployed, else a failed or superseded last;
// pending skipped), and CurrentReleases reads only those, slimly, counting what
// it cannot read and stopping at the limit.
package helm

import (
	"context"
	"sort"
	"testing"
)

func TestCurrentRevisions_PicksAsHelmUpgradeDoes(t *testing.T) {
	meta := func(name, status string, revision int) revisionMeta {
		return revisionMeta{namespace: "ns", release: name, revision: revision, status: status}
	}
	metas := []revisionMeta{
		meta("deployed-last", "superseded", 1), meta("deployed-last", "deployed", 2),
		meta("failed-after-deployed", "deployed", 1), meta("failed-after-deployed", "failed", 2),
		meta("failed-only", "failed", 1), meta("failed-only", "failed", 2),
		meta("pending", "deployed", 1), meta("pending", "pending-upgrade", 2),
		meta("uninstalled", "uninstalled", 1),
		meta("two-deployed", "deployed", 1), meta("two-deployed", "deployed", 3), meta("two-deployed", "failed", 4),
	}
	current, skipped := currentRevisions(metas)
	got := map[string]int{}
	for _, m := range current {
		got[m.release] = m.revision
	}
	want := map[string]int{"deployed-last": 2, "failed-after-deployed": 1, "failed-only": 2, "two-deployed": 3}
	if len(got) != len(want) || skipped != 2 {
		t.Fatalf("got %v skipped %d", got, skipped)
	}
	for name, revision := range want {
		if got[name] != revision {
			t.Errorf("%s: got revision %d, want %d", name, got[name], revision)
		}
	}
	if !sort.SliceIsSorted(current, func(i, j int) bool { return current[i].release < current[j].release }) {
		t.Errorf("not sorted: %v", current)
	}
}

func TestCurrentReleases_ReadsCurrentRevisionsOnly(t *testing.T) {
	manifest := "---\n# Source: web/templates/fs.yaml\napiVersion: flowcontrol.apiserver.k8s.io/v1beta3\nkind: FlowSchema\nmetadata:\n  name: fs\n"
	fixtures := []fixture{
		{namespace: "apps", name: "web", status: "superseded", revision: 1, record: recordFor(t, "web", "1.0.0", "superseded", "", 1)},
		{namespace: "apps", name: "web", status: "deployed", revision: 2, record: recordFor(t, "web", "1.1.0", "deployed", manifest, 2)},
		{namespace: "data", name: "db", status: "deployed", revision: 1, record: nil},
	}
	reader, _ := newTestReader(t, fixtures)
	var seen []CurrentRelease
	scan, err := reader.CurrentReleases(context.Background(), 0, func(release CurrentRelease) { seen = append(seen, release) })
	if err != nil {
		t.Fatal(err)
	}
	if scan.Releases != 2 || scan.Read != 1 || scan.Unreadable != 1 || scan.Limited || scan.NamespaceByNamespace {
		t.Fatalf("scan: %+v", scan)
	}
	if len(seen) != 1 {
		t.Fatalf("seen: %+v", seen)
	}
	web := seen[0]
	if web.Name != "web" || web.Revision != 2 || web.Status != "deployed" || web.Chart.Version != "1.1.0" || web.Chart.Name != "web" {
		t.Fatalf("web: %+v", web)
	}
	if len(web.Objects) != 1 || web.Objects[0].APIVersion != "flowcontrol.apiserver.k8s.io/v1beta3" || web.Objects[0].Name != "fs" {
		t.Fatalf("objects: %+v", web.Objects)
	}
}

func TestCurrentReleases_Limit(t *testing.T) {
	fixtures := []fixture{
		{namespace: "a", name: "one", status: "deployed", revision: 1, record: recordFor(t, "one", "1.0.0", "deployed", "", 1)},
		{namespace: "b", name: "two", status: "deployed", revision: 1, record: recordFor(t, "two", "1.0.0", "deployed", "", 1)},
	}
	reader, _ := newTestReader(t, fixtures)
	count := 0
	scan, err := reader.CurrentReleases(context.Background(), 1, func(CurrentRelease) { count++ })
	if err != nil {
		t.Fatal(err)
	}
	if !scan.Limited || scan.Releases != 2 || scan.Read != 1 || count != 1 {
		t.Fatalf("scan %+v count %d", scan, count)
	}
}
