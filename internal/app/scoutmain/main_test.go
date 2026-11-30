// main_test.go covers the role dispatch of Main: the
// main Scout is the core's and never handed over; any other role goes to the
// extension's RoleRunner, and what it does not run stays Main's (CheckAppRole
// builds or refuses it). Without an extension nothing is handed over.
package scoutmain

import (
	"testing"

	"vortilis.com/vorpilot/internal/app"
	"vortilis.com/vorpilot/internal/config"
)

// roleRunnerExtension runs the roles it lists with exit code 7.
type roleRunnerExtension struct {
	app.Extension
	runs  map[config.ProcessRole]bool
	asked []config.ProcessRole
}

func (e *roleRunnerExtension) RunRole(role config.ProcessRole) (bool, int) {
	e.asked = append(e.asked, role)
	if e.runs[role] {
		return true, 7
	}
	return false, 0
}

func TestRunExtensionRole(t *testing.T) {
	ext := &roleRunnerExtension{runs: map[config.ProcessRole]bool{"extension-process": true}}
	for _, role := range []config.ProcessRole{"", config.ProcessRoleDefault} {
		if handled, _ := runExtensionRole(ext, role); handled {
			t.Errorf("main Scout %q was handed to the extension", role)
		}
	}
	if len(ext.asked) != 0 {
		t.Errorf("the runner was asked about the main Scout: %v", ext.asked)
	}

	if handled, exitCode := runExtensionRole(ext, "extension-process"); !handled || exitCode != 7 {
		t.Errorf("extension-process: handled=%v exit=%d, want the runner's exit", handled, exitCode)
	}
	if handled, _ := runExtensionRole(ext, "extension-role"); handled {
		t.Error("a role the runner does not run was handled")
	}
	if len(ext.asked) != 2 {
		t.Errorf("the runner was asked %d times, want every role but the main Scout", len(ext.asked))
	}

	for _, role := range []config.ProcessRole{"extension-process", "extension-role"} {
		if handled, _ := runExtensionRole(nil, role); handled {
			t.Errorf("free core, %s: handled without an extension", role)
		}
	}
}
