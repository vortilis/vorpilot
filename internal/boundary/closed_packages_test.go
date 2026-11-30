// closed_packages_test.go pins that the closed parts which left the open core
// for an extension stay out: none of their directories or
// files is re-created here; nor is the EULA the free core dropped.
// With licensing_importers_test.go (no core file imports the extension overlay) and
// `make boundary` (no core package depends on it under any tag or OS) the
// compiler holds the rest: the core cannot use what it does not have.
package boundary

import (
	"os"
	"path/filepath"
	"testing"
)

// movedToSE are the directories that moved to an extension, among them
// kubectl access and the licence-free RPC set.
var movedToSE = []string{
	"internal/kubeaccess",
	"internal/rpcpolicy",
	"internal/catalog",
	"internal/leadership",
	"internal/registry",
	"internal/enrollment",
	"internal/remoteagent",
	"internal/agenttunnel",
	"internal/gateway",
	"internal/remotecluster",
	"internal/tunnelwire",
	"internal/visibility",
	"internal/oidc",
	"internal/netlimit",
	"internal/tcpopt",
	"internal/labels",
	"internal/server/enrollment.go",
	"internal/server/registry.go",
	"internal/server/private_recovery.go",
}

// eulaRemoved is the EULA and its first-launch screen, deleted:
// the free core asks no one to accept an agreement; the text lives in an
// extension.
var eulaRemoved = []string{
	"frontend/src/assets/eula.md",
	"frontend/src/features/legal",
	"frontend/src/lib/legal",
}

func TestClosedPackages_NotInTheCore(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range movedToSE {
		if _, err := os.Stat(filepath.Join(root, path)); err == nil {
			t.Errorf("%s exists in the core — it belongs to an extension", path)
		}
	}
	for _, path := range eulaRemoved {
		if _, err := os.Stat(filepath.Join(root, path)); err == nil {
			t.Errorf("%s exists in the core — the free core carries no EULA", path)
		}
	}
}
