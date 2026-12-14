// session_exec_end_test.go pins when the end of an exec output stream is
// reported to the UI as scout:exec:error: Scout ends the stream after its
// terminal ExitEvent or ErrorEvent (isTerminalExecOutput), so io.EOF after one
// is the normal end and must not turn a clean shell exit into an "EOF" error;
// and how an ExitEvent's reason is named for the UI (mapExitReason).
package backend

import (
	"errors"
	"fmt"
	"io"
	"testing"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestIsTerminalExecOutput(t *testing.T) {
	for _, tt := range []struct {
		name   string
		output *scoutv1.ExecOutput
		want   bool
	}{
		{"exit", &scoutv1.ExecOutput{Output: &scoutv1.ExecOutput_Exit{Exit: &scoutv1.ExitEvent{}}}, true},
		{"error", &scoutv1.ExecOutput{Output: &scoutv1.ExecOutput_Error{Error: &scoutv1.ErrorEvent{}}}, true},
		{"stdout", &scoutv1.ExecOutput{Output: &scoutv1.ExecOutput_Stdout{Stdout: []byte("x")}}, false},
		{"state", &scoutv1.ExecOutput{Output: &scoutv1.ExecOutput_State{State: &scoutv1.SessionState{}}}, false},
		{"nil", nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := isTerminalExecOutput(tt.output); got != tt.want {
				t.Fatalf("isTerminalExecOutput(%s) = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}

// Parity with the gRPC-Web mapper (grpcWeb-mappers-sessions.ts): a session
// Scout closed keeps its reason; an unknown reason reads as NORMAL.
func TestMapExitReason(t *testing.T) {
	for reason, want := range map[scoutv1.ExitReason]string{
		scoutv1.ExitReason_EXIT_REASON_SESSION_CLOSED: "SESSION_CLOSED",
		scoutv1.ExitReason_EXIT_REASON_POD_DELETED:    "POD_DELETED",
		scoutv1.ExitReason_EXIT_REASON_UNSPECIFIED:    "NORMAL",
		scoutv1.ExitReason(99):                        "NORMAL",
	} {
		if got := mapExitReason(reason); got != want {
			t.Fatalf("mapExitReason(%v) = %q, want %q", reason, got, want)
		}
	}
}

func TestExecStreamEndIsError(t *testing.T) {
	for _, tt := range []struct {
		name        string
		err         error
		sawTerminal bool
		want        bool
	}{
		{"EOF after the exit event is the normal end", io.EOF, true, false},
		{"wrapped EOF after the exit event is the normal end", fmt.Errorf("recv: %w", io.EOF), true, false},
		{"EOF without a terminal event is an unexpected end", io.EOF, false, true},
		{"a transport error after the exit event is still reported", errors.New("connection reset"), true, true},
		{"a transport error mid-stream is reported", errors.New("connection reset"), false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := execStreamEndIsError(tt.err, tt.sawTerminal); got != tt.want {
				t.Fatalf("execStreamEndIsError(%v, %v) = %v, want %v", tt.err, tt.sawTerminal, got, tt.want)
			}
		})
	}
}
