// Package service - initialTerminalSize: the request's initial size reaches
// the ExecConfig the session reads.
package service

import (
	"testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestInitialTerminalSize(t *testing.T) {
	got := initialTerminalSize(&pbv1.TerminalSize{Rows: 24, Cols: 80})
	if got == nil || got.Height != 24 || got.Width != 80 {
		t.Fatalf("initialTerminalSize(24x80) = %+v, want Height 24, Width 80", got)
	}
	if got := initialTerminalSize(&pbv1.TerminalSize{Rows: 70000, Cols: 65536}); got.Height != 65535 || got.Width != 65535 {
		t.Errorf("oversized dimensions = %+v, want both capped at 65535", got)
	}
	for name, size := range map[string]*pbv1.TerminalSize{
		"none":      nil,
		"zero rows": {Rows: 0, Cols: 80},
		"zero cols": {Rows: 24, Cols: 0},
	} {
		if got := initialTerminalSize(size); got != nil {
			t.Errorf("%s: initialTerminalSize = %+v, want nil", name, got)
		}
	}
}
