// diagnostics.go declares the license half of MetaService: the diagnostics
// payload that names a license. An extension's license implements it; the free
// core has none and answers with its own payload (diagnostics_core.go).
package service

import (
	"context"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// LicenseDiagnostics is what MetaService needs from the license state.
type LicenseDiagnostics interface {
	// Diagnostics builds the diagnostics answer. There is no CE flag: a Scout
	// with an extension's license is never Server CE.
	Diagnostics(ctx context.Context) (*pbv1.DiagnosticsResponse, error)
}
