// meta_license_test.go covers MetaService's seam to the licence half
// (LicenseDiagnostics): without one — the free core — SyncDiagnostics
// answers an unsigned payload with the operating mode and ce (ce=true in
// standalone: a standalone core is Server CE); with one, the payload
// comes from it. Nobody reads the unsigned payload to decide anything
// (diagnostics_unsigned.go).
package service

import (
	"context"
	"encoding/json"
	"testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// fakeLicense answers the diagnostics with a fixed response.
type fakeLicense struct {
	response *pbv1.DiagnosticsResponse
}

func (f *fakeLicense) Diagnostics(context.Context, []byte) (*pbv1.DiagnosticsResponse, error) {
	return f.response, nil
}

func TestMetaService_WithoutLicenseHalf(t *testing.T) {
	cases := []struct {
		name     string
		embedded bool
		wantMode string
		wantCE   bool
	}{
		{name: "standalone is Server CE", wantMode: "standalone", wantCE: true},
		{name: "embedded", embedded: true, wantMode: "embedded", wantCE: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewMetaService(nil, tc.embedded, newTestMetaLogger(t))
			resp, err := svc.SyncDiagnostics(context.Background(), &pbv1.DiagnosticsRequest{Nonce: make([]byte, 16)})
			if err != nil {
				t.Fatalf("SyncDiagnostics without a licence half: %v", err)
			}
			if len(resp.GetSig()) != 0 || resp.GetTs() == 0 {
				t.Fatalf("sig=%d bytes ts=%d, want no signature and a timestamp", len(resp.GetSig()), resp.GetTs())
			}
			var got map[string]any
			if err := json.Unmarshal(resp.GetPayload(), &got); err != nil {
				t.Fatal(err)
			}
			if len(got) != 2 || got["mode"] != tc.wantMode || got["ce"] != tc.wantCE {
				t.Fatalf("payload = %v, want only mode %q and ce %v", got, tc.wantMode, tc.wantCE)
			}
		})
	}
}

func TestMetaService_LicenseHalfAnswers(t *testing.T) {
	license := &fakeLicense{response: &pbv1.DiagnosticsResponse{}}
	svc := NewMetaService(license, false, newTestMetaLogger(t))
	resp, err := svc.SyncDiagnostics(context.Background(), &pbv1.DiagnosticsRequest{Nonce: make([]byte, 16)})
	if err != nil || resp != license.response {
		t.Fatalf("SyncDiagnostics = %v, %v; want the licence half's response", resp, err)
	}
}
