// app_not_in_build.go refuses a configuration that asks for parts this build
// does not have. A licensed standalone Scout needs a license and an OIDC guard
// that verifies every caller; the free core brings neither, only an extension
// does. Running without them would look like a working licensed server that is
// not one: a server that trusts every caller. Settings an extension loads
// itself, and how it runs its replicas, are not the core's to judge: without
// the extension nothing reads them.
//
// The free core alone is Desktop or Server CE: inside a cluster an
// unlicensed main Scout of this build is Server CE — one replica, no guard —
// and needs no flag to say so.
//
// Two checks, each as early as what it needs is known:
//   - requireExtensionParts, before anything is allocated: the OIDC guard (a
//     licensed standalone Scout), a process role other than the main Scout
//     that no extension claims (AppRoleProvider);
//   - requireInstanceParts and requireAuthentication, after Prepare and before
//     the gRPC server: the extension's instance really brings the OIDC guard,
//     so a bug there does not leave a server without authentication either.
//
// A role that builds no App is the extension's (RoleRunner); scoutmain refuses
// it, like any role nobody runs, through CheckAppRole.
package app

import (
	"errors"
	"fmt"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/server"
)

var (
	// errOIDCGuardNotInBuild is the free core's answer to a licensed
	// standalone Scout. Server CE is this build without licensing.
	errOIDCGuardNotInBuild = errors.New("the OIDC guard is not in this build: licensing is required, but this build " +
		"verifies no license and no caller (set SCOUT_LICENSING_REQUIRED=false to run it without licensing)")
	// errExtensionMissedAuthentication is an extension that does not bring the
	// guard where it must (a bug in it).
	errExtensionMissedAuthentication = errors.New("the extension brings no OIDC guard where one is required")
)

// requireExtensionParts refuses, before anything is allocated, the parts of an
// extension that cfg asks for and ext does not bring — all of them in one error.
func requireExtensionParts(cfg *config.Config, ext Extension) error {
	if cfg == nil {
		return nil
	}
	var missing []error
	if err := requireAppRole(cfg, ext); err != nil {
		missing = append(missing, err)
	}
	if ext == nil && AuthenticationRequired(cfg) {
		missing = append(missing, errOIDCGuardNotInBuild)
	}
	return errors.Join(missing...)
}

// CheckAppRole accepts the main Scout (default, or unset) and a role ext
// claims (AppRoleProvider); any other role is not one this build runs as an
// App. scoutmain asks it before loading the config, so a mistyped role is
// refused as such rather than by a check of the config it selects.
func CheckAppRole(role config.ProcessRole, ext Extension) error {
	if role == "" || role == config.ProcessRoleDefault {
		return nil
	}
	if roles, ok := ext.(AppRoleProvider); ok && roles.BuildsApp(role) {
		return nil
	}
	return fmt.Errorf("SCOUT_PROCESS_ROLE %q: this build runs no such process", role)
}

// requireAppRole is CheckAppRole for a loaded config.
func requireAppRole(cfg *config.Config, ext Extension) error {
	return CheckAppRole(cfg.ProcessRole, ext)
}

// requireInstanceParts checks, right after Prepare, that the extension's
// instance exists where the OIDC guard is required (its links are checked by
// requireAuthentication). The free core (ext == nil) has no instance: a
// licensed config was refused by requireExtensionParts.
func requireInstanceParts(cfg *config.Config, ext Extension, instance Instance) error {
	if ext != nil && instance == nil && AuthenticationRequired(cfg) {
		return errExtensionMissedAuthentication
	}
	return nil
}

// requireAuthentication checks the instance's links before the gRPC server is
// built: where the OIDC guard is required they must verify every call.
func requireAuthentication(cfg *config.Config, links server.ExtensionInterceptors) error {
	if AuthenticationRequired(cfg) && !links.Authenticates() {
		return errExtensionMissedAuthentication
	}
	return nil
}
