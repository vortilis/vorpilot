// init_normal_test.go — NewForApp and the binding: a build with an update
// repository gets a real updater; a build without one (the default) has
// updates off, and the binding still answers with its version.
package updater

import (
	"testing"
)

func TestNewForApp_RealUpdaterWithARepository(t *testing.T) {
	u := NewForApp("test-repo", "1.0.0")
	if u == nil {
		t.Fatal("expected a real updater when the build stamps a repository")
	}
	if !NewBinding(u, "1.0.0").Enabled() {
		t.Fatal("binding over a real updater must report Enabled")
	}
	// Check() is not called — it would make a network request; its behaviour
	// is covered by the updater package tests.
}

func TestNewForApp_UpdatesOffWithoutARepository(t *testing.T) {
	if u := NewForApp("", "1.0.0"); u != nil {
		t.Fatal("expected no updater when the build stamps no repository")
	}
	b := NewBinding(NewForApp("", "1.2.3"), "1.2.3")
	if b.Enabled() {
		t.Error("binding without an updater must not report Enabled")
	}
	if got := b.CurrentVersion(); got != "1.2.3" {
		t.Errorf("CurrentVersion = %q, want the build's version", got)
	}
	if r := b.Check(); r.HasUpdate || r.Error == "" {
		t.Errorf("Check without an updater = %+v, want no update and an error", r)
	}
	if r := b.Install(); r.Success {
		t.Error("Install without an updater must not succeed")
	}
}
