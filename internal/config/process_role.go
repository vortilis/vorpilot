// process_role.go defines SCOUT_PROCESS_ROLE: which wiring one Scout binary
// runs. The core knows the main Scout (default) alone. Any other role is an
// extension's, and only a name here: scoutmain hands it to the extension's
// RoleRunner, and the App builds for it when the extension claims it
// (app.AppRoleProvider); otherwise it is refused.
package config

import (
	"fmt"
	"regexp"
)

// ProcessRole selects application wiring without changing Scout's operating
// mode or public transport.
type ProcessRole string

// ProcessRoleDefault is the main Scout.
const ProcessRoleDefault ProcessRole = "default"

var processRoleName = regexp.MustCompile(`^[a-z][a-z-]*[a-z]$`)

// Validate rejects what cannot be a role name. Whether this build runs the
// role is the App's and scoutmain's decision, not the config's.
func (r ProcessRole) Validate() error {
	if !processRoleName.MatchString(string(r)) {
		return fmt.Errorf("SCOUT_PROCESS_ROLE %q is not a role name: lowercase letters and dashes", r)
	}
	return nil
}
