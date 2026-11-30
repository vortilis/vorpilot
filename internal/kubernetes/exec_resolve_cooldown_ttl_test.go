// exec_resolve_cooldown_ttl_test.go — the KNOB half of cooldownTTLForClass.
//
// exec_resolve_test.go's TestCooldownTTLForClass_OnlySilentGetsATTL covers WHICH
// class is handed a TTL at all. This file covers the value that class receives once the
// operator turns SCOUT_EXEC_AUTH_COOLDOWN_TTL_SECONDS — specifically the
// `>= NonInteractiveTimeout` clamp, which is the one branch of that function nothing
// else exercises and which is load-bearing for a non-obvious reason (see the case doc).
//
// Split into its own file rather than appended to exec_resolve_test.go: that file is at
// already very long, so growing it is how a test suite quietly acquires technical
// debt of its own.
package kubernetes

import (
	"testing"
	"time"
)

// TestCooldownTTLForClass_ClampToDetectBudget pins the `ttl > 0 && ttl < budget → budget`
// clamp at exec_resolve.go, and the disabled-knob row that the clamp must NOT swallow.
//
// ⚠️ WHY THE CLAMP IS LOAD-BEARING. It is NOT "the detect timer would read a lapsed
// gate" — the timer compares EPISODE GENERATIONS and never consults the
// gate. The real hazard is the one the episode split created: with ttl < budget the gate
// lapses at arm+ttl, the next background launch sees wasGated=false hence a FRESH
// episode, and a fresh episode makes markLaunchCooldown STOP and re-arm the detect
// timer. It restarts every ttl and never completes a budget window, so the detect stops firing
// for exactly the Silent clusters this feature exists to serve — silently, and only when a
// background vector happens to tick inside (ttl, budget), which makes it load-dependent
// and invisible to a cadence test.
//
// Both knobs are set explicitly so the case does not ride on today's defaults (60s / 5s):
// a change to either default must not be able to make this pass for the wrong reason.
//
// ⚠️ MUTATION-VERIFIED, two mutations, each reddening a DIFFERENT row — which is what
// makes the pair non-redundant:
//   - delete the clamp block entirely → the "sub-budget knob" row goes RED (got 1s);
//   - drop the `ttl > 0 &&` guard from the clamp condition → the "knob disabled" row goes
//     RED (got 5s), because 0 means "restore the FOREVER gate", not "too small".
//     A clamp that raises 0 to the budget would hand every Silent cluster a live TTL on a
//     deployment that had deliberately switched the feature off.
func TestCooldownTTLForClass_ClampToDetectBudget(t *testing.T) {
	cm := newBypassTestCM(t)

	cases := []struct {
		name   string
		knob   string
		budget string
		want   time.Duration
	}{
		{
			name:   "sub-budget knob is raised to the detect budget",
			knob:   "1",
			budget: "5",
			want:   5 * time.Second,
		},
		{
			name:   "a knob exactly AT the budget is the clamp floor and passes through",
			knob:   "5",
			budget: "5",
			want:   5 * time.Second,
		},
		{
			name:   "a knob above the budget is untouched",
			knob:   "120",
			budget: "5",
			want:   120 * time.Second,
		},
		{
			name:   "knob disabled (0) stays disabled — 0 is the FOREVER gate, not 'too small'",
			knob:   "0",
			budget: "5",
			want:   0,
		},
		{
			name:   "a negative knob is disabled too and is not clamped up",
			knob:   "-1",
			budget: "5",
			want:   -1 * time.Second,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SCOUT_EXEC_AUTH_COOLDOWN_TTL_SECONDS", tc.knob)
			t.Setenv("SCOUT_EXEC_AUTH_NONINTERACTIVE_TIMEOUT_SECONDS", tc.budget)

			if got := cm.cooldownTTLForClass(silentExecProvider()); got != tc.want {
				t.Fatalf("cooldownTTLForClass(Silent) with knob=%ss budget=%ss = %v, want %v",
					tc.knob, tc.budget, got, tc.want)
			}
		})
	}
}

// TestCooldownTTLForClass_ClampStaysInsideTheSilentBranch is the INV-1 counterpart of the
// case above: the clamp raises a sub-budget knob only for the class that is entitled to a
// TTL at all. A non-Silent class must keep 0 no matter how the knob is set.
//
// This is the row that catches the specific rewrite the clamp invites — hoisting the
// clamp out of the `== Silent` branch so it guards the function's return instead. That
// refactor compiles, leaves TestCooldownTTLForClass_OnlySilentGetsATTL green under the
// 60s default (60 > 5, nothing to clamp), and hands class Unknown — nebius, tsh,
// oidc-login, pinniped, all Unknown — a live 5s TTL, i.e. the
// browser-popup storm at detect-budget cadence.
//
// ⚠️ MUTATION-VERIFIED. Mutation: move the clamp below the `== Silent` branch so it
// applies to the function's result. Both non-Silent rows go RED (got 5s).
func TestCooldownTTLForClass_ClampStaysInsideTheSilentBranch(t *testing.T) {
	cm := newBypassTestCM(t)

	// A knob BELOW the budget, which is what arms the clamp at all.
	t.Setenv("SCOUT_EXEC_AUTH_COOLDOWN_TTL_SECONDS", "1")
	t.Setenv("SCOUT_EXEC_AUTH_NONINTERACTIVE_TIMEOUT_SECONDS", "5")

	if got := cm.cooldownTTLForClass(unknownExecProvider()); got != 0 {
		t.Fatalf("class Unknown must keep the FOREVER gate (0) even with a clamped knob, got %v — "+
			"the clamp has escaped the Silent branch and Unknown can now storm at budget cadence", got)
	}
	if got := cm.cooldownTTLForClass(interactiveExecProvider()); got != 0 {
		t.Fatalf("class LikelyInteractive must keep the FOREVER gate (0), got %v", got)
	}
	// The nil row rides along: ClassifyExecPlugin(nil) is Silent by construction, so the
	// nil guard — not the class test — is what keeps a no-exec cluster out.
	if got := cm.cooldownTTLForClass(nil); got != 0 {
		t.Fatalf("a nil exec must keep 0, got %v — the nil guard is gone and "+
			"ClassifyExecPlugin(nil) == Silent has leaked a TTL", got)
	}

	// And the entitled class does get the clamped value in the same configuration, so the
	// rows above are not passing merely because the knob failed to take effect.
	if got := cm.cooldownTTLForClass(silentExecProvider()); got != 5*time.Second {
		t.Fatalf("precondition: Silent must receive the clamped TTL (5s) in this "+
			"configuration, got %v", got)
	}
}
