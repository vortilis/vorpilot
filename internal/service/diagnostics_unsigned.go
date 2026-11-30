// diagnostics_unsigned.go is the diagnostics answer of a Scout without the licence
// half: the free core has no signing key and no licence, so MetaService
// reports its deployment in an unsigned payload — the operating mode and ce.
// Nobody needs it to decide anything: the free core's frontend knows its
// deployment without diagnostics, and a frontend that needs a licence
// refuses an unsigned payload — a licensed hub answers through
// LicenseDiagnostics.
//
// A standalone free core reports ce=true: it is Server CE — it refuses
// to start where it would need an OIDC guard, and inside a
// cluster it runs as the one CE replica.
package service

import (
	"encoding/json"
	"fmt"
	"time"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// unsignedDiagnosticsPayload is the free core's deployment, nothing more.
type unsignedDiagnosticsPayload struct {
	Mode string `json:"mode"`
	CE   bool   `json:"ce"`
}

// unsignedDiagnostics builds the diagnostics response with no signature.
// embedded selects the operating mode; a standalone Scout of this build is
// Server CE.
func unsignedDiagnostics(embedded bool) (*pbv1.DiagnosticsResponse, error) {
	mode := "standalone"
	if embedded {
		mode = "embedded"
	}
	payload, err := json.Marshal(unsignedDiagnosticsPayload{Mode: mode, CE: !embedded})
	if err != nil {
		return nil, fmt.Errorf("marshal payload: %w", err)
	}
	return &pbv1.DiagnosticsResponse{Payload: payload, Ts: time.Now().Unix()}, nil
}
