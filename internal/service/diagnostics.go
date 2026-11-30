// diagnostics.go declares the licence half of MetaService: the signed
// diagnostics payload. An extension's licence implements it; the free core has
// none and answers the unsigned payload instead (diagnostics_unsigned.go).
package service

import (
	"context"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// LicenseDiagnostics is what MetaService needs from the licence state.
type LicenseDiagnostics interface {
	// Diagnostics builds the signed diagnostics payload for nonce. There is no
	// CE flag: a Scout with an extension's licence is never Server CE.
	Diagnostics(ctx context.Context, nonce []byte) (*pbv1.DiagnosticsResponse, error)
}
