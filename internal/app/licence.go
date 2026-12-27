// licence.go is the seam between a Scout process and its licence:
// the core asks the Licence for the deployment policy, the diagnostics half
// and the licence service — and starts and stops it. The Licence comes from
// the extension (LicenceProvider), which builds it and reads more of it in its
// own parts (whom to impersonate among them). The free core has none
// — no deployment block, no LicenseService (Unimplemented), and diagnostics
// that name no licence.
//
// Contract of building a Licence: nothing starts (Start does) — work the
// extension runs on its own schedule is registered with its instance during
// the build. A Licence is single-use: Start runs once, Stop is idempotent and
// waits for the background work, Start after Stop does nothing.
package app

import (
	"context"
	"errors"
	"reflect"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/server"
	"vortilis.com/vorpilot/internal/service"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Licence is the licence half of a Scout process.
type Licence interface {
	// OnChange registers fn for every effective licence state change.
	OnChange(fn func())
	// DeploymentPolicy is the server's licence admission (nil = none).
	DeploymentPolicy() server.DeploymentPolicy
	// Diagnostics is MetaService's licence half (nil = the free core's own
	// diagnostics).
	Diagnostics() service.LicenseDiagnostics
	// RegisterServices registers the licence's services (who may import a
	// licence file is the extension's decision).
	RegisterServices(r Registrar) error
	// Start runs the licence's background work (watchers, validators, the
	// expiry tick) until ctx ends or Stop, once. Stop waits for it and is
	// idempotent; Start after Stop does nothing.
	Start(ctx context.Context)
	Stop()
}

// LicenceDeps is what building a Licence may use. Instance is the
// extension's per-App part, nil where Prepare
// returned none (Desktop, Server CE) and in a process the extension builds
// itself, without an App (RoleRunner). The process's own cluster (its
// Secrets, its identity) is the extension's to reach: the core builds no
// in-cluster client.
type LicenceDeps struct {
	Config   *config.Config
	Instance Instance
	Log      *logpkg.Logger
}

// LicenceProvider is implemented by an Extension that brings a Licence.
// A nil Licence with a nil error is refused: a provider always has one.
type LicenceProvider interface {
	Licence(deps LicenceDeps) (Licence, error)
}

// buildLicence returns the extension's Licence, or nil — no licence — when the
// extension provides none (the free core).
func buildLicence(ext Extension, deps LicenceDeps) (Licence, error) {
	provider, ok := ext.(LicenceProvider)
	if !ok {
		return nil, nil
	}
	licence, err := provider.Licence(deps)
	if err != nil {
		return nil, err
	}
	if isNilValue(licence) {
		return nil, errors.New("extension returned no licence")
	}
	return licence, nil
}

// isNilValue reports a nil interface or a typed nil pointer inside one — what
// an extension must not return: it would pass every != nil check and panic on
// first use.
func isNilValue(v any) bool {
	if v == nil {
		return true
	}
	value := reflect.ValueOf(v)
	return value.Kind() == reflect.Pointer && value.IsNil()
}

// diagnosticsOf and deploymentPolicyOf read a Licence that may be nil (no
// licence) without handing a typed nil on.
func diagnosticsOf(licence Licence) service.LicenseDiagnostics {
	if licence == nil {
		return nil
	}
	return licence.Diagnostics()
}

func deploymentPolicyOf(licence Licence) server.DeploymentPolicy {
	if licence == nil {
		return nil
	}
	return licence.DeploymentPolicy()
}
