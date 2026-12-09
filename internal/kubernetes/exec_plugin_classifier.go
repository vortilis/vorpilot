// exec_plugin_classifier.go — tri-state classifier for kubeconfig
// exec-credential plugins. Pure function over an *api.ExecConfig
// + pattern table; no I/O, no globals. The class label is consumed by
// cluster_auth_detect.go's predicates. (The former SilentIfCached class + its
// token-age background resolver were removed — token-age
// measured the k8s-token lifetime, not session liveness, so a dead-session cluster
// stormed a browser; the background gate is now behavioral, see cluster_auth_detect.go.
// Those plugins — tsh / oidc-login / pinniped / nebius — now fall through to Unknown,
// which behaves identically: click-to-connect at the UX layer, one silent attempt
// then cooldown on the background.)
//
// ⚠️ Scope — UX ONLY (orphan-safety is universal):
// the classifier no longer gates orphan-safety. The vendored execfork Engine is
// ctx-killable for EVERY plugin class (incl. LikelyInteractive browser sign-in),
// so shouldBypassBuiltinAuth returns true for all classes and the unkillable
// built-in client-go authenticator is never activated (see cluster_auth_detect.go).
// The classifier survives ONLY for UX decisions:
//   - auto-probe vs click-to-connect (interactive plugins are not auto-spawned
//     on startup),
//   - keeping interactive plugins OUTSIDE the periodic health validator,
//   - skipping the provably-doomed background silent attempt for LikelyInteractive.
//
// NOT for deciding whether a plugin can be killed.
//
// Tri-state (NO MixedAuth, NO SilentIfCached):
//
//	Silent             — plugin always returns a valid token without I/O prompt
//	LikelyInteractive  — plugin will prompt or open a browser
//	Unknown            — unrecognized command; caller treats conservatively
//	                     (also the home of the former cache plugins: tsh / oidc-login
//	                     / pinniped / nebius — silent if their cache/session is alive,
//	                     a browser only when it is not)
//
// MSAL and Vault are deliberately treated as Unknown (no table row, no placeholder
// files) — see the note at the Vault/MSAL omission
// (matches tests row9_vault_unknown / row13_msal_unknown).
package kubernetes

import (
	"path/filepath"
	"strings"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// PluginClass enumerates the classification verdicts for kubeconfig exec
// plugins. See file header for semantics.
type PluginClass int

const (
	// Silent — plugin returns a token without external I/O (AWS EKS, GKE, etc.).
	Silent PluginClass = iota
	// LikelyInteractive — plugin prompts the user or opens a browser
	// (kubelogin interactive/devicecode, pinniped browser_authcode). The background
	// gate skips the doomed silent attempt for this class.
	LikelyInteractive
	// Unknown — unrecognized command/args combination, AND the home of the former
	// cache plugins (tsh / oidc-login / pinniped / nebius). For UX,
	// callers treat it conservatively (click-to-connect, defensive — better to ask
	// the user to click than to silently spawn a browser on startup); on the
	// background it gets one silent attempt then cooldown. Orphan-safety is NOT a
	// factor: shouldBypassBuiltinAuth routes EVERY class (Unknown
	// included) through Scout's ctx-killable execfork Engine; the unkillable
	// built-in client-go authenticator is never used.
	Unknown
)

// execPattern is one row in the matcher table. argsSeq is a contiguous
// subsequence required in exec.Args (nil/empty matches any args).
type execPattern struct {
	cmd     string
	argsSeq []string
	class   PluginClass
}

// execPatternTable holds the recognized-plugin rows (the SilentIfCached
// rows were removed). Silent rows (1-5) + LikelyInteractive rows (10-12).
// InteractiveMode: Always is handled by ClassifyExecPlugin's priority rule before
// the table scan; an unrecognized command is the default Unknown return; a no-exec
// block is short-circuited by the caller's `Exec != nil` guard.
//
// Ordering rule: more-specific rows MUST appear before any catch-all row for the
// same command — the matcher scans top-to-bottom. (With the SilentIfCached
// catch-alls gone there are no remaining same-command catch-alls; the rule is kept
// for any future row.)
//
// `cmd` is matched against the command BASENAME (execCmdBase), so rows use bare
// names ("kubelogin", not "/usr/local/bin/kubelogin"); a kubeconfig that invokes
// the plugin by absolute path still matches.
var execPatternTable = []execPattern{
	// --- Silent (rows 1-5) — plugins that return tokens without I/O prompts.
	// Row 1: AWS EKS (`aws eks get-token`).
	{cmd: "aws", argsSeq: []string{"eks", "get-token"}, class: Silent},
	// Row 2: aws-iam-authenticator token.
	{cmd: "aws-iam-authenticator", argsSeq: []string{"token"}, class: Silent},
	// Row 3: GKE gcloud auth plugin (any args).
	{cmd: "gke-gcloud-auth-plugin", argsSeq: nil, class: Silent},
	// Row 4: Azure kubelogin non-interactive modes (azurecli/spn/msi/
	// workloadidentity/ropc). Each disambiguated from rows 7/10/11 by the
	// `--login=<mode>` argsSeq. interactive/devicecode handled in row 10/11.
	{cmd: "kubelogin", argsSeq: []string{"--login=azurecli"}, class: Silent},
	{cmd: "kubelogin", argsSeq: []string{"--login=spn"}, class: Silent},
	{cmd: "kubelogin", argsSeq: []string{"--login=msi"}, class: Silent},
	{cmd: "kubelogin", argsSeq: []string{"--login=workloadidentity"}, class: Silent},
	{cmd: "kubelogin", argsSeq: []string{"--login=ropc"}, class: Silent},
	// Row 5: DigitalOcean doctl.
	{cmd: "doctl", argsSeq: []string{"kubernetes", "cluster", "kubeconfig", "exec-credential"}, class: Silent},

	// --- oidc-login get-token forms are classified Unknown, not Silent. These are
	// SilentIfCached (kubectl oidc-login / int128 / kubelogin get-token):
	// silent while the refresh-token cache/session is alive (one background attempt
	// re-mints with 0 tabs), but they OPEN A BROWSER when the session is dead — so
	// Silent mis-modeled them (they were once Silent to dodge the bare-deadline
	// NEEDS_AUTH arm, which has since been removed). Unknown gives the interactive probe +
	// long budget + need-auth projection while keeping the one silent live-refresh
	// attempt (matches the nebius SilentIfCached peer). Placed AFTER the Silent rows 1-5
	// and BEFORE the LikelyInteractive rows 10-12 so the ordering rule holds;
	// the contiguous 2-token argsSeq matcher is unchanged — NO matcher relaxation.
	// `kubectl oidc-login get-token …` — the kubectl-plugin spelling of int128/kubelogin.
	{cmd: "kubectl", argsSeq: []string{"oidc-login", "get-token"}, class: Unknown},
	// `oidc-login get-token …` invoked directly (not via kubectl). Same Unknown class.
	{cmd: "oidc-login", argsSeq: []string{"get-token"}, class: Unknown},

	// --- LikelyInteractive (rows 10-12) — these are the ONLY non-Silent rows; the
	// background gate skips the doomed silent attempt for this class.

	// Row 10: kubelogin interactive — opens browser.
	{cmd: "kubelogin", argsSeq: []string{"--login=interactive"}, class: LikelyInteractive},
	// Row 11: kubelogin devicecode — stdin-blocking flow.
	{cmd: "kubelogin", argsSeq: []string{"--login=devicecode"}, class: LikelyInteractive},
	// Row 12: pinniped browser_authcode.
	{cmd: "pinniped", argsSeq: []string{"--upstream-identity-provider-flow=browser_authcode"}, class: LikelyInteractive},

	// The former SilentIfCached cache plugins (tsh kube credentials, kubelogin/
	// kubectl oidc-login get-token, pinniped catch-all, nebius cluster get-token)
	// had explicit rows here; they were removed. They now fall through to Unknown,
	// which is correct under the behavioral background gate: silent if their
	// cache/session is alive (one attempt re-mints), a browser only when it is not
	// (one tab → timeout-kill → cooldown). No per-plugin row is needed — the only
	// thing a row would change is the binary Silent-vs-not decision, and these are
	// not Silent. (A bare `pinniped` is Unknown; `pinniped …browser_authcode` stays
	// LikelyInteractive via Row 12 above.)
	//
	// Vault and MSAL (Azure interactive cache) are likewise intentionally omitted —
	// and fall through to Unknown.
	// Row 14 (InteractiveMode: Always): handled by ClassifyExecPlugin function
	// body BEFORE the table scan (priority rule 1).
	// Row 15 (unrecognized): default Unknown return after table scan.
	// Row 16 (no exec block): caller's `Exec != nil` guard short-circuits.
}

// ClassifyExecPlugin returns the PluginClass for a kubeconfig exec block.
// Priority order:
//  1. interactiveMode == Always  → LikelyInteractive (overrides any silent match)
//  2. pattern table match (cmd + argsContainSequence)
//  3. default → Unknown
//
// Pure: no I/O, no global state read/write. Safe for concurrent use.
func ClassifyExecPlugin(exec *clientcmdapi.ExecConfig) PluginClass {
	if exec == nil {
		// Caller's `Exec != nil` guard short-circuits before reaching here;
		// kept defensive. Row 16 of the matrix.
		return Silent
	}
	// Priority rule 1: interactiveMode: Always overrides any silent pattern.
	if exec.InteractiveMode == clientcmdapi.AlwaysExecInteractiveMode {
		return LikelyInteractive
	}
	// Match on the command BASENAME (execCmdBase), not the raw string: kubeconfigs
	// frequently invoke the plugin by absolute path (e.g. /usr/local/bin/kubelogin,
	// /Users/x/.nebius/bin/nebius). Without this, any full-path command falls
	// through to Unknown — which the no-acquire gate treats as interactive,
	// so a full-path Silent plugin (aws/gke) would be wrongly gated. Basename keeps
	// known plugins classified correctly regardless of how they are spelled.
	base := execCmdBase(exec)
	args := exec.Args
	if base == "kubelogin" {
		args = normalizeKubeloginArgs(args)
	}
	for _, p := range execPatternTable {
		if base == p.cmd && argsContainSequence(args, p.argsSeq) {
			return p.class
		}
	}
	return Unknown
}

// execCmdBase returns the NORMALIZED basename of the exec plugin command, so
// command matching is path-spelling- AND OS-agnostic (a bare `kubelogin`, an
// absolute /usr/local/bin/kubelogin, and a Windows C:\…\kubelogin.exe all
// classify identically). Pure, string-only. OS-native via filepath.Base —
// correct because the kubeconfig command runs on this host, so its path is
// host-native.
//
// Cross-platform normalization (all table rows use bare, lower-case names):
// lower-case the basename (Windows filesystem is case-insensitive — `Nebius.EXE`
// must match row `nebius`) and strip a trailing `.exe` (Windows binaries are
// invoked as `nebius.exe`, `aws.exe`, …). Without this, EVERY plugin classifies
// Unknown on Windows → permanently gated → the browser-storm / false
// "sign-in expired" returns. MUST be used by EVERY consumer that keys on the
// command name (currently ClassifyExecPlugin's table scan). Returns "" for nil.
func execCmdBase(exec *clientcmdapi.ExecConfig) string {
	if exec == nil {
		return ""
	}
	base := strings.ToLower(filepath.Base(exec.Command))
	return strings.TrimSuffix(base, ".exe")
}

// normalizeKubeloginArgs rewrites every spelling kubelogin's flag parser
// (pflag) accepts for the login mode — `--login X`, `-l X`, `-l=X`, `-lX` — into
// the one form the table rows use, `--login=X`. Without it the space and short
// forms miss rows 4/10/11: a silent `--login azurecli` cluster falls to Unknown
// and waits for a click, an interactive `-l devicecode` loses its class. Only the
// login flag is touched; a trailing `--login`/`-l` with no value is left as is.
// Returns a new slice; args is not modified.
func normalizeKubeloginArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case (a == "--login" || a == "-l") && i+1 < len(args):
			out = append(out, "--login="+args[i+1])
			i++
		case strings.HasPrefix(a, "-l=") && len(a) > len("-l="):
			out = append(out, "--login="+a[len("-l="):])
		case strings.HasPrefix(a, "-l") && !strings.HasPrefix(a, "--") && len(a) > len("-l"):
			out = append(out, "--login="+a[len("-l"):])
		default:
			out = append(out, a)
		}
	}
	return out
}

// argsContainSequence reports whether seq appears as a contiguous subsequence
// of args. nil/empty seq matches any args (used by patterns that only key on
// command name). Pure; package-private — exported only via unit tests in the
// same package.
func argsContainSequence(args, seq []string) bool {
	if len(seq) == 0 {
		return true
	}
	if len(seq) > len(args) {
		return false
	}
	for i := 0; i+len(seq) <= len(args); i++ {
		match := true
		for j := range seq {
			if args[i+j] != seq[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
