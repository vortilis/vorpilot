// reader_summaries_test.go drives the two-step table: the labels-only list
// reads no record, Summaries reads exactly the revisions it is given, in their
// order, keeps an unreadable one as the ref's row, and refuses more than
// MaxSummaries or an incomplete ref; a revision in full carries the README.
package helm

import (
	"context"
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

// gets counts the Secret GETs the reader's core client served.
func gets(t *testing.T, reader *Reader) int {
	t.Helper()
	count := 0
	for _, action := range reader.core.(*kubefake.Clientset).Actions() {
		if action.GetVerb() == "get" && action.GetResource().Resource == "secrets" {
			count++
		}
	}
	return count
}

func summariesFixtures(t *testing.T) []fixture {
	return []fixture{
		{namespace: "apps", name: "web", status: "superseded", revision: 1, record: recordFor(t, "web", "1.0.0", "superseded", "", 1)},
		{namespace: "apps", name: "web", status: "deployed", revision: 2, record: recordFor(t, "web", "1.1.0", "deployed", "", 2)},
		{namespace: "data", name: "db", status: "failed", revision: 1, record: nil},
	}
}

func TestListLabels_ReadsNoRecord(t *testing.T) {
	reader, _ := newTestReader(t, summariesFixtures(t))
	resp, err := reader.ListLabels(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Releases) != 2 || resp.Unreadable != 0 || !resp.LabelsOnly {
		t.Fatalf("resp: %+v", resp)
	}
	web := resp.Releases[0]
	if web.Name != "web" || web.Revision != 2 || web.Status != "deployed" || web.Updated == nil || web.ChartVersion != "" {
		t.Fatalf("web from labels: %+v", web)
	}
	if n := gets(t, reader); n != 0 {
		t.Fatalf("%d records read, want none", n)
	}
	full, err := reader.List(context.Background(), "")
	if err != nil || full.LabelsOnly {
		t.Fatalf("a full list says labels only: %v, %+v", err, full)
	}
}

func TestSummaries_StopsWithItsContext(t *testing.T) {
	reader, _ := newTestReader(t, summariesFixtures(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := reader.Summaries(ctx, []RevisionRef{{Namespace: "apps", Name: "web", Revision: 1}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestSummaries_ReadsTheNamedRevisionsInOrder(t *testing.T) {
	reader, _ := newTestReader(t, summariesFixtures(t))
	summaries, unreadable, err := reader.Summaries(context.Background(), []RevisionRef{
		{Namespace: "data", Name: "db", Revision: 1},
		{Namespace: "apps", Name: "web", Revision: 1},
		{Namespace: "apps", Name: "gone", Revision: 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 3 || unreadable != 2 {
		t.Fatalf("%d summaries, %d unreadable", len(summaries), unreadable)
	}
	if db := summaries[0]; db.Name != "db" || db.Namespace != "data" || db.Revision != 1 || db.ChartVersion != "" || db.Status != "" {
		t.Fatalf("damaged db: the ref alone expected, got %+v", db)
	}
	if web := summaries[1]; web.Revision != 1 || web.ChartVersion != "1.0.0" || web.Status != "superseded" || web.Chart == "" {
		t.Fatalf("web v1: %+v", web)
	}
	if gone := summaries[2]; gone.Name != "gone" || gone.Revision != 3 || gone.Chart != "" {
		t.Fatalf("gone: %+v", gone)
	}
	if n := gets(t, reader); n != 3 {
		t.Fatalf("%d records read, want 3", n)
	}
}

func TestSummaries_RefusesTooManyOrIncompleteRefs(t *testing.T) {
	reader, _ := newTestReader(t, nil)
	tooMany := make([]RevisionRef, MaxSummaries+1)
	for i := range tooMany {
		tooMany[i] = RevisionRef{Namespace: "apps", Name: "web", Revision: 1}
	}
	for name, refs := range map[string][]RevisionRef{
		"too many":     tooMany,
		"no namespace": {{Name: "web", Revision: 1}},
		"no name":      {{Namespace: "apps", Revision: 1}},
		"no revision":  {{Namespace: "apps", Name: "web"}},
	} {
		if _, _, err := reader.Summaries(context.Background(), refs); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("%s: %v, want ErrInvalidArgument", name, err)
		}
	}
	if n := gets(t, reader); n != 0 {
		t.Fatalf("%d records read before the refusal", n)
	}
}

func TestSummaries_ASecretOfAnotherTypeIsNotARecord(t *testing.T) {
	reader, _ := newTestReader(t, nil)
	opaque := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: SecretName("web", 1), Namespace: "apps"},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{"release": recordFor(t, "web", "1.0.0", "deployed", "", 1)},
	}
	if err := reader.core.(*kubefake.Clientset).Tracker().Add(opaque); err != nil {
		t.Fatal(err)
	}
	summaries, unreadable, err := reader.Summaries(context.Background(), []RevisionRef{{Namespace: "apps", Name: "web", Revision: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if unreadable != 1 || summaries[0].Chart != "" {
		t.Fatalf("an Opaque Secret read as a record: %+v", summaries[0])
	}
}

func TestRelease_CarriesTheReadme(t *testing.T) {
	record := withFiles([]any{map[string]any{"name": ReadmeFile, "data": []byte("# Web")}})
	record["name"] = "web"
	reader, _ := newTestReader(t, []fixture{
		{namespace: "apps", name: "web", status: "deployed", revision: 1, record: encodeRecord(t, record, false)},
	})
	resp, err := reader.Release(context.Background(), "apps", "web", 0)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Readme != "# Web" {
		t.Fatalf("readme = %q", resp.Readme)
	}
}
