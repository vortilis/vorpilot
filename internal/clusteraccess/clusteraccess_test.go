// clusteraccess_test.go checks that a marked sentinel keeps its message and its
// identity and belongs to exactly its category, also when wrapped or joined.
package clusteraccess

import (
	"errors"
	"fmt"
	"testing"
)

func TestMark_MessageIdentityAndCategory(t *testing.T) {
	revoked := Mark(ErrRevoked, "access credential epoch is tombstoned")
	other := Mark(ErrRevoked, "access credential epoch is tombstoned")

	if revoked.Error() != "access credential epoch is tombstoned" {
		t.Fatalf("message = %q", revoked.Error())
	}
	if !errors.Is(revoked, revoked) || !errors.Is(revoked, ErrRevoked) {
		t.Fatal("a marked sentinel must match itself and its category")
	}
	if errors.Is(revoked, other) {
		t.Fatal("two marks with the same text are distinct sentinels")
	}
	for _, foreign := range []error{ErrUnavailable, ErrExhausted} {
		if errors.Is(revoked, foreign) {
			t.Fatalf("a revoked mark must not match %v", foreign)
		}
	}
}

func TestMark_SurvivesWrappingAndJoining(t *testing.T) {
	unavailable := Mark(ErrUnavailable, "remote access credential is unavailable")
	wrapped := fmt.Errorf("resolve cluster remote-1: %w", unavailable)
	joined := errors.Join(errors.New("credential is expired"), unavailable)

	for name, err := range map[string]error{"wrapped": wrapped, "joined": joined} {
		if !errors.Is(err, unavailable) || !errors.Is(err, ErrUnavailable) {
			t.Fatalf("%s: lost the sentinel or its category", name)
		}
		if errors.Is(err, ErrRevoked) || errors.Is(err, ErrExhausted) {
			t.Fatalf("%s: matched a foreign category", name)
		}
	}
}
