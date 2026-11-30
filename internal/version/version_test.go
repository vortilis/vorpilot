// version_test.go checks which Go version the binary reports: the one the
// build set, else the runtime's.
package version

import (
	"runtime"
	"testing"
)

func TestGo_RuntimeVersionWhenTheBuildSetNone(t *testing.T) {
	setGoVersion(t, "")
	if got := Go(); got != runtime.Version() {
		t.Fatalf("Go() = %q, want runtime.Version() %q", got, runtime.Version())
	}
}

func TestGo_TheBuildsVersionWhenSet(t *testing.T) {
	setGoVersion(t, "go1.99.1")
	if got := Go(); got != "go1.99.1" {
		t.Fatalf("Go() = %q, want the version the build set", got)
	}
}

func setGoVersion(t *testing.T, value string) {
	t.Helper()
	previous := GoVersion
	GoVersion = value
	t.Cleanup(func() { GoVersion = previous })
}
