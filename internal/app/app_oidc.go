// app_oidc.go owns the application-level predicate for the guard that
// verifies every caller: where it is required, only an extension can run the
// process (app_not_in_build.go). The guard's settings and their validation
// are the extension's.
package app

import "vortilis.com/vorpilot/internal/config"

// AuthenticationRequired reports whether a process of cfg must verify every
// caller with the extension's guard: a licensed standalone Scout, which only
// an extension can run (Server CE is a Scout without licensing). The
// extension builds its guard exactly there, in an App and in a process it
// builds itself (RoleRunner); the core refuses an App that lacks it.
func AuthenticationRequired(cfg *config.Config) bool {
	return cfg != nil && cfg.LicensingRequired && !cfg.Embedded
}
