// exec_resolve_gate_shape_test.go — the two gateForIntent arms that the struct
// conversion rewrote and that no case reads back.
//
// The conversion turned gateForIntent's three positional bools into an execGate
// struct at twelve call sites. A positional-to-named conversion fails LOUDLY when a site
// is missed (it does not compile) and SILENTLY when a field is mis-assigned inside an arm
// the suite never inspects — the flags keep their types, the code keeps compiling, and the
// only symptom is a browser popping on a background path months later. Coverage of
// gateForIntent stood at 70% after the conversion, and both uncovered blocks are arms this
// change rewrote:
//
//   - ExecIntentSilentReval — the no-browser revalidation arm;
//   - the default fallback for an intent outside the enum.
//
// This is the defect class ("a mechanical make-it-compile pass converts a real
// assertion into a vacuous one") applied to the code rather than to the tests: neither arm
// had an assertion to make vacuous in the first place.
package kubernetes

import (
	"testing"
)

// TestGateForIntent_SilentRevalKeepsTheNoBrowserShape pins the SilentReval arm through the new
// struct return.
//
// The arm's contract is a deliberate hybrid and every field carries weight:
// acquireAllowed=FALSE is what makes it storm-safe BY CONSTRUCTION (a cache miss returns
// ErrAcquireDisallowed instead of running the plugin, so the reachability down→up edge can
// never pop a browser across a whole kubeconfig), while `interactive` must MIRROR
// ExecIntentProbe so the launch lands on the click's cached Authenticator instead of
// missing the cache key it exists to hit. respectCooldown / gateCooldown are both false so
// the cooldown the user's own click armed does not block the cached read.
//
// ⚠️ MUTATION-VERIFIED, and the mutation is the exact slip a struct conversion invites:
// set `acquireAllowed: true` in the ExecIntentSilentReval arm. This case goes RED on the
// Silent row; nothing else in the repository goes red.
func TestGateForIntent_SilentRevalKeepsTheNoBrowserShape(t *testing.T) {
	cm := newBypassTestCM(t)

	silent := cm.gateForIntent("silent-reval-ctx", silentExecProvider(), ExecIntentSilentReval)
	if silent.acquireAllowed {
		t.Fatalf("ExecIntentSilentReval must NEVER be acquire-allowed — a cache miss has to " +
			"return ErrAcquireDisallowed, which is what makes the down→up edge storm-safe " +
			"by construction rather than by a gate")
	}
	if silent.respectCooldown || silent.gateCooldown {
		t.Fatalf("ExecIntentSilentReval must not be cooldown-gated (respectCooldown=%v "+
			"gateCooldown=%v) — the cooldown armed by the user's own click would otherwise "+
			"block the cached-token read it is trying to make", silent.respectCooldown, silent.gateCooldown)
	}
	if silent.interactive {
		t.Fatalf("a Silent-class plugin must resolve non-interactive (no background browser)")
	}

	// The cache-key half: `interactive` mirrors probeExecInteractive, so a class that the
	// click resolved interactively resolves interactively here too. Get this wrong and the
	// arm still compiles, still never launches — it just always MISSES the cached token and
	// the cluster stays NEEDS_AUTH forever, which is the bug rather than its fix.
	unknown := cm.gateForIntent("unknown-reval-ctx", unknownExecProvider(), ExecIntentSilentReval)
	if !unknown.interactive {
		t.Fatalf("ExecIntentSilentReval must borrow ExecIntentProbe's interactive flag so it " +
			"shares the click's cache key; class Unknown resolved non-interactive, so the " +
			"cached token can no longer be found")
	}
	if unknown.acquireAllowed {
		t.Fatalf("no class may be acquire-allowed on ExecIntentSilentReval")
	}
	probe := cm.gateForIntent("unknown-probe-ctx", unknownExecProvider(), ExecIntentProbe)
	if unknown.interactive != probe.interactive {
		t.Fatalf("SilentReval (%v) and Probe (%v) must agree on `interactive` — they share a "+
			"cache key by design and drift here is invisible until a token stops being found",
			unknown.interactive, probe.interactive)
	}

	// TTL is class-scoped on every arm, including this one: the value comes from the one
	// selection site, not from the intent.
	if silent.cooldownTTL <= 0 {
		t.Fatalf("a Silent cluster must carry the class TTL on every arm, got %v", silent.cooldownTTL)
	}
	if unknown.cooldownTTL != 0 {
		t.Fatalf("class Unknown must carry TTL 0 (the FOREVER gate) on every arm, got %v",
			unknown.cooldownTTL)
	}
}

// TestGateForIntent_UnknownIntentFallsBackToBackground pins the default arm.
//
// gateForIntent takes an int-backed enum, so an intent added in the future — or an
// uninitialised value from a caller — lands here. The fallback must be the SAFEST shape,
// which is Background's: cooldown-gated and class-aware. A default that resolved like User
// (acquireAllowed + interactive) would give any future call site a browser-popping path by
// omission, and the struct conversion rewrote this return along with the rest.
//
// ⚠️ MUTATION-VERIFIED. Mutation: drop `gateCooldown: true` from the default return. This
// case goes RED on the gateCooldown assertion; no other case in the repository is affected,
// which is exactly why the arm was worth pinning.
func TestGateForIntent_UnknownIntentFallsBackToBackground(t *testing.T) {
	cm := newBypassTestCM(t)
	const ctxName = "out-of-range-intent-ctx"

	// A value outside the enum. Deliberately not one of the five named intents.
	got := cm.gateForIntent(ctxName, silentExecProvider(), ExecIntent(99))
	want := cm.gateForIntent(ctxName, silentExecProvider(), ExecIntentBackground)

	if got != want {
		t.Fatalf("an intent outside the enum must resolve exactly like ExecIntentBackground: "+
			"got %+v, want %+v", got, want)
	}
	// Spelled out as well as compared, so a change that weakened BOTH arms together — the
	// one way the equality above can pass while the guarantee is gone — still fails here.
	if got.interactive {
		t.Fatalf("the default arm must never be interactive")
	}
	if !got.respectCooldown || !got.gateCooldown {
		t.Fatalf("the default arm must be fully cooldown-gated (respectCooldown=%v "+
			"gateCooldown=%v) — it is the shape an unlisted or zero-value intent inherits",
			got.respectCooldown, got.gateCooldown)
	}

	// And the gate really does refuse a cooled cluster on this path — the property that
	// distinguishes the Background shape from the forced-pass one.
	cm.execAuthEngine.ArmCooldownForTest(ctxName)
	if cm.gateForIntent(ctxName, silentExecProvider(), ExecIntent(99)).acquireAllowed {
		t.Fatalf("a cooldown-armed cluster must NOT be acquire-allowed under the default arm")
	}
}
