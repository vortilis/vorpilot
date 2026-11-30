// meta_test.go tests MetaService itself, whatever the licence: the nonce
// contract of SyncDiagnostics. The licence half — resolver precedence, limits —
// and the caller's session are the extension's. The fixtures here are shared
// with meta_license_test.go.
package service

import (
	"context"
	"encoding/json"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// newTestMetaLogger returns a logger suitable for unit tests. MetaService
// logs every SyncDiagnostics call — it must not be nil.
func newTestMetaLogger(t *testing.T) *logpkg.Logger {
	t.Helper()
	log, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("logger init: %v", err)
	}
	return log
}

// validNonce returns a deterministic 16-byte nonce for SyncDiagnostics calls.
func validNonce() []byte {
	n := make([]byte, 16)
	for i := range n {
		n[i] = byte(i + 1)
	}
	return n
}

// extractPayload calls SyncDiagnostics, asserts no error, and returns the
// parsed JSON payload.
func extractPayload(t *testing.T, svc *MetaService) map[string]any {
	t.Helper()
	resp, err := svc.SyncDiagnostics(context.Background(), &pbv1.DiagnosticsRequest{Nonce: validNonce()})
	if err != nil {
		t.Fatalf("SyncDiagnostics: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(resp.Payload, &raw); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	return raw
}

// TestSyncDiagnostics_InvalidNonceLength locks in the 16-byte nonce contract:
// empty, short and oversized all produce InvalidArgument before any licence read.
func TestSyncDiagnostics_InvalidNonceLength(t *testing.T) {
	svc := NewMetaService(nil, false, newTestMetaLogger(t))
	cases := []struct {
		name  string
		nonce []byte
	}{
		{"empty", nil},
		{"too-short", make([]byte, 8)},
		{"too-long", make([]byte, 32)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.SyncDiagnostics(context.Background(), &pbv1.DiagnosticsRequest{Nonce: tc.nonce})
			if st, _ := status.FromError(err); err == nil || st.Code() != codes.InvalidArgument {
				t.Fatalf("nonce len=%d: error = %v, want InvalidArgument", len(tc.nonce), err)
			}
		})
	}
}
