/**
 * session_input_test.go - Unit tests for SendExecInput request mapping
 *
 * Covers the oneof input built from the frontend request: closeStdin
 * maps to SendInputRequest_CloseStdin, data keeps precedence, an
 * empty request is refused without a Scout call.
 */
package backend

import (
	"testing"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// captureSendExecInput returns a backend whose Scout client records the last
// SendExecInput request and answers success.
func captureSendExecInput(t *testing.T) (*ScoutBackend, **scoutv1.SendInputRequest) {
	t.Helper()
	var got *scoutv1.SendInputRequest
	mock := &mockSessionClient{
		sendExecInputFn: func(in *scoutv1.SendInputRequest) (*scoutv1.SendInputResponse, error) {
			got = in
			return &scoutv1.SendInputResponse{Success: true}, nil
		},
	}
	return newTestBackend(mock), &got
}

func TestScoutBackend_SendExecInput_CloseStdin(t *testing.T) {
	b, got := captureSendExecInput(t)

	resp := b.SendExecInput(SendExecInputRequest{SessionID: "exec-1", CloseStdin: true})
	if !resp.Success {
		t.Fatalf("expected success, got error %q", resp.Error)
	}
	if *got == nil {
		t.Fatal("Scout was not called")
	}
	if _, ok := (*got).Input.(*scoutv1.SendInputRequest_CloseStdin); !ok {
		t.Fatalf("expected close_stdin input, got %T", (*got).Input)
	}
	if (*got).SessionId != "exec-1" {
		t.Fatalf("expected session exec-1, got %q", (*got).SessionId)
	}
}

func TestScoutBackend_SendExecInput_DataTakesPrecedence(t *testing.T) {
	b, got := captureSendExecInput(t)

	b.SendExecInput(SendExecInputRequest{SessionID: "exec-1", Data: []int{'a'}, CloseStdin: true})
	if _, ok := (*got).Input.(*scoutv1.SendInputRequest_Data); !ok {
		t.Fatalf("expected data input, got %T", (*got).Input)
	}
}

func TestScoutBackend_SendExecInput_EmptyRequestIsRefused(t *testing.T) {
	b, got := captureSendExecInput(t)

	resp := b.SendExecInput(SendExecInputRequest{SessionID: "exec-1"})
	if resp.Success || resp.Error != "no input provided" {
		t.Fatalf("expected refusal, got %+v", resp)
	}
	if *got != nil {
		t.Fatal("Scout must not be called without input")
	}
}
