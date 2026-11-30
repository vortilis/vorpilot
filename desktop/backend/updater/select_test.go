// select_test.go — release-selection logic (pickNewest).
//
// Guards the created_at-ordering regression: the newest release can arrive
// out of order in the candidate slice (GitHub's /releases list sorts by
// created_at and drops the newest tie-member when tags share a commit, and
// fetchCandidates then appends /releases/latest at the END). pickNewest must
// therefore choose the max BY VERSION, never rely on slice order.
package updater

import "testing"

func TestPickNewest_MaxByVersion_OrderIndependent(t *testing.T) {
	// Newest (v0.3.4) arrives LAST — exactly as fetchCandidates appends the
	// /releases/latest result to a list that dropped it. It must still win.
	releases := []ghRelease{
		{TagName: "v0.3.3"},
		{TagName: "v0.2.0"},
		{TagName: "v0.3.4"},
	}
	got := pickNewest(releases, "0.3.3", false)
	if got == nil || got.TagName != "v0.3.4" {
		t.Fatalf("want v0.3.4, got %+v", got)
	}
}

func TestPickNewest_SkipsDraftAndNotNewer(t *testing.T) {
	// v0.4.0 is a draft (skip); v0.3.3 equals current (not strictly newer);
	// v0.3.4 is the only valid candidate.
	releases := []ghRelease{
		{TagName: "v0.4.0", Draft: true},
		{TagName: "v0.3.4"},
		{TagName: "v0.3.3"},
	}
	got := pickNewest(releases, "0.3.3", false)
	if got == nil || got.TagName != "v0.3.4" {
		t.Fatalf("want v0.3.4 (draft v0.4.0 skipped), got %+v", got)
	}
}

// The release repository also holds server-only releases (a chart and scripts,
// no Desktop files): a newer one of those must not hide the newest release the
// app can install, nor be offered itself.
func TestPickNewest_SkipsServerOnlyRelease(t *testing.T) {
	desktop := []ghAsset{
		{Name: "vorpilot-v0.12.5-" + platformAssetName() + expectedExtension()},
		{Name: "checksums.txt"},
		{Name: "checksums.txt.385ce08b.sig"},
	}
	serverOnly := []ghAsset{
		{Name: "vpce-0.13.0.tgz"},
		{Name: "add-clusters.sh"},
		{Name: "remove-clusters.sh"},
	}
	releases := []ghRelease{
		{TagName: "v0.13.0", Assets: serverOnly},
		{TagName: "v0.12.5", Assets: desktop},
	}
	got := pickNewest(releases, "0.12.0", true)
	if got == nil || got.TagName != "v0.12.5" {
		t.Fatalf("want v0.12.5 (server-only v0.13.0 skipped), got %+v", got)
	}
	if got := pickNewest(releases[:1], "0.12.0", true); got != nil {
		t.Fatalf("want nil for a server-only release alone, got %+v", got)
	}
}

func TestPickNewest_NoneNewer_ReturnsNil(t *testing.T) {
	releases := []ghRelease{
		{TagName: "v0.3.4"},
		{TagName: "v0.2.0"},
	}
	if got := pickNewest(releases, "0.3.4", false); got != nil {
		t.Fatalf("want nil (up to date), got %+v", got)
	}
}
