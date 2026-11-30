// Package scoutmain is the Scout entry point shared by the core's cmd/scout and
// a binary that brings an extension: it selects the process role
// from SCOUT_PROCESS_ROLE and runs its lifecycle. Both binaries are three lines
// around Main, so the role list exists once; such a binary passes its
// app.Extension, the core passes nil.
//
// The core knows the main Scout alone. Any other role goes to the extension's
// app.RoleRunner first (a process the extension builds itself),
// then to app.CheckAppRole (an App the extension claims); a role
// nobody runs is refused there. It is a package of its own, not
// part of app, so a role that never builds an App stays out of app's import
// graph (the Desktop links app through pkg/embedded).
package scoutmain

import (
	"log"
	"os"

	"vortilis.com/vorpilot/internal/app"
	"vortilis.com/vorpilot/internal/config"

	// client-go's OIDC auth provider, for kubeconfigs that sign in through
	// OIDC. Here rather than in a main package, so both binaries link it.
	_ "k8s.io/client-go/plugin/pkg/client/auth/oidc"
)

// Main runs the Scout process role selected by SCOUT_PROCESS_ROLE and exits
// the process on failure. ext is the binary's extension, nil for the core.
func Main(ext app.Extension) {
	role := config.ProcessRole(os.Getenv("SCOUT_PROCESS_ROLE"))
	if handled, exitCode := runExtensionRole(ext, role); handled {
		os.Exit(exitCode)
	}
	if err := app.CheckAppRole(role, ext); err != nil {
		log.Fatal(err)
	}

	application, err := app.NewWithExtension(ext)
	if err != nil {
		log.Fatalf("Failed to create application: %v", err)
	}
	if err := application.Run(); err != nil {
		log.Fatalf("Application failed: %v", err)
	}
	if err := application.Shutdown(); err != nil {
		log.Printf("Shutdown error: %v", err)
		os.Exit(1)
	}
}

// runExtensionRole lets the extension run a role that never builds an App
// (handled=true: the process exits with exitCode). The main Scout is the
// core's and never handed over; any role the extension does not run is Main's
// to build or refuse (handled=false).
func runExtensionRole(ext app.Extension, role config.ProcessRole) (handled bool, exitCode int) {
	if role == "" || role == config.ProcessRoleDefault {
		return false, 0
	}
	if runner, ok := ext.(app.RoleRunner); ok {
		return runner.RunRole(role)
	}
	return false, 0
}
