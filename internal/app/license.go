// license.go is the seam between a Scout process and its license:
// the core asks the License for the deployment policy, the diagnostics half
// and the license service — and starts and stops it. The License comes from
// the extension (LicenseProvider), which builds it and reads more of it in its
// own parts (whom to impersonate among them). The free core has none
// — no deployment block, no LicenseService (Unimplemented), and diagnostics
// that name no license.
//
// Contract of building a License: nothing starts (Start does) — work the
// extension runs on its own schedule is registered with its instance during
// the build. A License is single-use: Start runs once, Stop is idempotent and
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

// License is the license half of a Scout process.
type License interface {
	// OnChange registers fn for every effective license state change.
	OnChange(fn func())
	// DeploymentPolicy is the server's license admission (nil = none).
	DeploymentPolicy() server.DeploymentPolicy
	// Diagnostics is MetaService's license half (nil = the free core's own
	// diagnostics).
	Diagnostics() service.LicenseDiagnostics
	// RegisterServices registers the license's services (who may import a
	// license file is the extension's decision).
	RegisterServices(r Registrar) error
	// Start runs the license's background work (watchers, validators, the
	// expiry tick) until ctx ends or Stop, once. Stop waits for it and is
	// idempotent; Start after Stop does nothing.
	Start(ctx context.Context)
	Stop()
}

// LicenseDeps is what building a License may use. Instance is the
// extension's per-App part, nil where Prepare
// returned none (Desktop, Server CE) and in a process the extension builds
// itself, without an App (RoleRunner). The process's own cluster (its
// Secrets, its identity) is the extension's to reach: the core builds no
// in-cluster client.
type LicenseDeps struct {
	Config   *config.Config
	Instance Instance
	Log      *logpkg.Logger
}

// LicenseProvider is implemented by an Extension that brings a License.
// A nil License with a nil error is refused: a provider always has one.
type LicenseProvider interface {
	License(deps LicenseDeps) (License, error)
}

// buildLicense returns the extension's License, or nil — no license — when the
// extension provides none (the free core).
func buildLicense(ext Extension, deps LicenseDeps) (License, error) {
	provider, ok := ext.(LicenseProvider)
	if !ok {
		return nil, nil
	}
	license, err := provider.License(deps)
	if err != nil {
		return nil, err
	}
	if isNilValue(license) {
		return nil, errors.New("extension returned no license")
	}
	return license, nil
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

// diagnosticsOf and deploymentPolicyOf read a License that may be nil (no
// license) without handing a typed nil on.
func diagnosticsOf(license License) service.LicenseDiagnostics {
	if license == nil {
		return nil
	}
	return license.Diagnostics()
}

func deploymentPolicyOf(license License) server.DeploymentPolicy {
	if license == nil {
		return nil
	}
	return license.DeploymentPolicy()
}
