// visibility_test.go checks the neutral visibility outcome: the zero value
// fails closed and each outcome maps to its refusal.
package clusteraccess

import (
	"errors"
	"testing"
)

func TestOutcome_ZeroValueFailsClosed(t *testing.T) {
	var outcome Outcome
	if outcome != OutcomeInvisible || outcome.Visible() || !errors.Is(outcome.Err(), ErrNotVisible) {
		t.Fatalf("zero Outcome = %d (visible %v, err %v), want invisible with ErrNotVisible", outcome, outcome.Visible(), outcome.Err())
	}
}

func TestOutcome_Err(t *testing.T) {
	cases := map[Outcome]error{
		OutcomeVisible:   nil,
		OutcomeInvisible: ErrNotVisible,
		OutcomeNotLoaded: ErrVisibilityNotLoaded,
		Outcome(99):      ErrNotVisible, // unknown: fail closed
	}
	for outcome, want := range cases {
		if got := outcome.Err(); !errors.Is(got, want) || (want == nil) != (got == nil) {
			t.Errorf("Outcome(%d).Err() = %v, want %v", outcome, got, want)
		}
		if outcome.Visible() != (want == nil) {
			t.Errorf("Outcome(%d).Visible() = %v", outcome, outcome.Visible())
		}
	}
}
