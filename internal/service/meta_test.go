// meta_test.go tests MetaService itself, whatever the license: it reads nothing
// from a SyncDiagnostics request. The license half — resolver precedence, limits —
// and the caller's session are the extension's. The logger here is shared with
// meta_license_test.go.
package service

import (
	"context"
	"testing"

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

// Clients of 0.19 and older send 16 random bytes; a later one may send none.
func TestSyncDiagnostics_AnswersWithAnyNonce(t *testing.T) {
	svc := NewMetaService(nil, false, newTestMetaLogger(t))
	for name, nonce := range map[string][]byte{"none": nil, "16 bytes": make([]byte, 16), "other": make([]byte, 5)} {
		resp, err := svc.SyncDiagnostics(context.Background(), &pbv1.DiagnosticsRequest{Nonce: nonce})
		if err != nil || len(resp.GetPayload()) == 0 {
			t.Errorf("%s: SyncDiagnostics = %v, %v; want an answer", name, resp, err)
		}
	}
}
