// exec_plugin_classifier_test.go — table-driven unit tests for the tri-state
// classifier (SilentIfCached was removed). Covers the Silent +
// LikelyInteractive rows, the now-Unknown former cache plugins, and negative
// canaries (aws s3 ls, kubelogin interactive vs Azure non-interactive), and every
// spelling of kubelogin's login flag. A dedicated TestArgsContainSequence guards the
// helper against accidental regression.
package kubernetes

import (
	"testing"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func TestClassifyExecPlugin(t *testing.T) {
	cases := []struct {
		name string
		exec *clientcmdapi.ExecConfig
		want PluginClass
	}{
		// Row 1: AWS EKS get-token (Silent).
		{"row1_aws_eks", &clientcmdapi.ExecConfig{
			Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "prod"},
		}, Silent},
		// Row 2: aws-iam-authenticator (Silent).
		{"row2_aws_iam_authenticator", &clientcmdapi.ExecConfig{
			Command: "aws-iam-authenticator", Args: []string{"token", "-i", "cluster"},
		}, Silent},
		// Row 3: GKE gcloud auth plugin (Silent — any args).
		{"row3_gke_gcloud", &clientcmdapi.ExecConfig{
			Command: "gke-gcloud-auth-plugin",
		}, Silent},
		// Row 4: kubelogin Azure non-interactive modes.
		{"row4_kubelogin_azurecli", &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"get-token", "--login=azurecli"},
		}, Silent},
		{"row4_kubelogin_spn", &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"get-token", "--login=spn"},
		}, Silent},
		{"row4_kubelogin_msi", &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"get-token", "--login=msi"},
		}, Silent},
		{"row4_kubelogin_workloadidentity", &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"get-token", "--login=workloadidentity"},
		}, Silent},
		{"row4_kubelogin_ropc", &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"get-token", "--login=ropc"},
		}, Silent},
		// The login flag in every spelling pflag accepts (space, short, short=, short glued).
		{"row4_kubelogin_space_form", &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"get-token", "--login", "azurecli"},
		}, Silent},
		{"row4_kubelogin_short_form", &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"get-token", "-l", "msi"},
		}, Silent},
		{"row11_kubelogin_short_equals", &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"get-token", "-l=devicecode"},
		}, LikelyInteractive},
		{"row10_kubelogin_short_glued", &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"get-token", "-linteractive"},
		}, LikelyInteractive},
		{"row10_kubelogin_space_form", &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"get-token", "--login", "interactive", "--server-id", "x"},
		}, LikelyInteractive},
		// A login flag with no value stays as is: no row matches, Unknown.
		{"kubelogin_login_without_value", &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"get-token", "--login"},
		}, Unknown},
		// Row 5: DigitalOcean doctl (Silent).
		{"row5_doctl", &clientcmdapi.ExecConfig{
			Command: "doctl",
			Args:    []string{"kubernetes", "cluster", "kubeconfig", "exec-credential", "--version=v1beta1", "abc-123"},
		}, Silent},
		// The former cache plugins (tsh / kubelogin+kubectl oidc-login / pinniped
		// catch-all) had SilentIfCached rows; they were removed, so they now
		// classify Unknown — silent on the background if the cache is alive, a
		// browser only when not, then cooldown. These guard that reclassification.
		{"tsh_kube_credentials_now_unknown", &clientcmdapi.ExecConfig{
			Command: "tsh", Args: []string{"kube", "credentials", "--proxy=teleport.example.com"},
		}, Unknown},
		{"kubelogin_oidc_login_now_unknown", &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"get-token", "--oidc-issuer-url=https://example.com"},
		}, Unknown},
		// kubectl oidc-login get-token — the kubectl-plugin form of int128/kubelogin
		// — is SilentIfCached and now classifies Unknown (it was once Silent).
		// The contiguous `oidc-login get-token` argsSeq matches the row.
		{"kubectl_oidc_login_now_unknown_406", &clientcmdapi.ExecConfig{
			Command: "kubectl",
			Args:    []string{"oidc-login", "get-token", "--oidc-issuer-url=https://dex.example.com", "--oidc-client-id=cid"},
		}, Unknown},
		// A bare `oidc-login get-token` (not via kubectl) is also Unknown (SilentIfCached).
		{"oidc_login_direct_now_unknown_406", &clientcmdapi.ExecConfig{
			Command: "oidc-login",
			Args:    []string{"get-token", "--oidc-issuer-url=https://dex.example.com"},
		}, Unknown},
		// Canary: kubectl WITHOUT oidc-login stays Unknown (not every kubectl
		// exec block is an auth plugin).
		{"canary_kubectl_other", &clientcmdapi.ExecConfig{
			Command: "kubectl", Args: []string{"get", "pods"},
		}, Unknown},
		// pinniped catch-all (bare) — now Unknown; the browser_authcode form below
		// stays LikelyInteractive via its specific row.
		{"pinniped_catchall_now_unknown", &clientcmdapi.ExecConfig{
			Command: "pinniped", Args: []string{"login", "oidc"},
		}, Unknown},
		// Row 9: Vault intentionally Unknown (no row in table).
		{"row9_vault_unknown", &clientcmdapi.ExecConfig{
			Command: "vault", Args: []string{"kubernetes", "token"},
		}, Unknown},
		// Row 10: kubelogin --login=interactive (LikelyInteractive).
		{"row10_kubelogin_interactive", &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"get-token", "--login=interactive"},
		}, LikelyInteractive},
		// Row 11: kubelogin --login=devicecode (LikelyInteractive).
		{"row11_kubelogin_devicecode", &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"get-token", "--login=devicecode"},
		}, LikelyInteractive},
		// Row 12: pinniped browser_authcode — classifies LikelyInteractive via its
		// specific row (bare pinniped is now Unknown, the catch-all row was removed).
		{"row12_pinniped_browser_authcode", &clientcmdapi.ExecConfig{
			Command: "pinniped", Args: []string{"login", "oidc", "--upstream-identity-provider-flow=browser_authcode"},
		}, LikelyInteractive},
		// Row 13: MSAL Azure (Unknown — intentionally omitted, Q3 lock).
		{"row13_msal_unknown", &clientcmdapi.ExecConfig{
			Command: "msal-auth", Args: []string{"--tenant=x"},
		}, Unknown},
		// Row 14: InteractiveMode: Always overrides any silent pattern (priority rule 1).
		{"row14_interactive_mode_always_over_aws", &clientcmdapi.ExecConfig{
			Command: "aws", Args: []string{"eks", "get-token"}, InteractiveMode: clientcmdapi.AlwaysExecInteractiveMode,
		}, LikelyInteractive},
		// Row 15: unrecognized command (Unknown).
		{"row15_unknown_command", &clientcmdapi.ExecConfig{
			Command: "weirdo", Args: []string{"go"},
		}, Unknown},
		// Row 16: nil exec — caller's `Exec != nil` guard short-circuits,
		// but the function is defensive and returns Silent.
		{"row16_nil_exec", nil, Silent},

		// Negative canaries.
		{"canary_aws_s3_ls_not_silent", &clientcmdapi.ExecConfig{
			Command: "aws", Args: []string{"s3", "ls"},
		}, Unknown},
		{"canary_kubelogin_interactive_not_silent", &clientcmdapi.ExecConfig{
			Command: "kubelogin", Args: []string{"--login=interactive"},
		}, LikelyInteractive},

		// --- Full-path command forms: a kubeconfig may invoke the plugin by
		// absolute path; classification matches on the basename (execCmdBase), so
		// these classify identically to their bare-name rows above.
		{"fullpath_aws_eks_silent", &clientcmdapi.ExecConfig{
			Command: "/usr/local/bin/aws", Args: []string{"eks", "get-token", "--cluster-name", "prod"},
		}, Silent},
		{"fullpath_kubelogin_interactive", &clientcmdapi.ExecConfig{
			Command: "/opt/homebrew/bin/kubelogin", Args: []string{"get-token", "--login=interactive"},
		}, LikelyInteractive},
		{"fullpath_tsh_now_unknown", &clientcmdapi.ExecConfig{
			Command: "/opt/teleport/bin/tsh", Args: []string{"kube", "credentials"},
		}, Unknown},
		// The nebius cloud CLI `… cluster get-token` now classifies Unknown (the
		// removed its row) — by basename, even invoked by absolute path / .exe.
		{"fullpath_nebius_now_unknown", &clientcmdapi.ExecConfig{
			Command: "/Users/x/.nebius/bin/nebius",
			Args:    []string{"mk8s", "v1", "cluster", "get-token", "--profile", "p", "--format", "json"},
		}, Unknown},
		{"barename_nebius_now_unknown", &clientcmdapi.ExecConfig{
			Command: "nebius", Args: []string{"mk8s", "v1", "cluster", "get-token"},
		}, Unknown},
		// Canary: a nebius subcommand that is NOT the cluster credential plugin
		// stays Unknown (no "cluster get-token" pair).
		{"barename_nebius_iam_not_silent", &clientcmdapi.ExecConfig{
			Command: "nebius", Args: []string{"iam", "get-access-token"},
		}, Unknown},
		// Windows: the plugin is invoked as `nebius.exe` (and the FS is
		// case-insensitive). execCmdBase strips `.exe` + lower-cases, so these
		// classify identically to the bare row. Backslash paths are host-native
		// (filepath) and can't be exercised on a non-Windows build, so these use
		// bare/unix forms to cover the `.exe`+case normalization.
		{"windows_nebius_exe_now_unknown", &clientcmdapi.ExecConfig{
			Command: "nebius.exe", Args: []string{"mk8s", "v1", "cluster", "get-token"},
		}, Unknown},
		{"windows_nebius_mixedcase_exe_now_unknown", &clientcmdapi.ExecConfig{
			Command: "Nebius.EXE", Args: []string{"mk8s", "v1", "cluster", "get-token"},
		}, Unknown},
		{"windows_aws_exe_silent", &clientcmdapi.ExecConfig{
			Command: "aws.exe", Args: []string{"eks", "get-token", "--cluster-name", "x"},
		}, Silent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyExecPlugin(tc.exec)
			if got != tc.want {
				t.Fatalf("want %v, got %v", tc.want, got)
			}
		})
	}
}

func TestArgsContainSequence(t *testing.T) {
	cases := []struct {
		name string
		args []string
		seq  []string
		want bool
	}{
		{"nil seq matches any args", []string{"a", "b"}, nil, true},
		{"empty seq matches any args", []string{"a", "b"}, []string{}, true},
		{"seq longer than args", []string{"a"}, []string{"a", "b"}, false},
		{"match at start", []string{"a", "b", "c"}, []string{"a", "b"}, true},
		{"match in middle", []string{"x", "a", "b", "c"}, []string{"a", "b"}, true},
		{"match at end", []string{"x", "y", "a", "b"}, []string{"a", "b"}, true},
		{"no match", []string{"x", "y", "z"}, []string{"a", "b"}, false},
		{"single-element seq match", []string{"a", "b"}, []string{"b"}, true},
		{"single-element seq miss", []string{"a", "b"}, []string{"c"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := argsContainSequence(tc.args, tc.seq)
			if got != tc.want {
				t.Fatalf("want %v, got %v", tc.want, got)
			}
		})
	}
}

// TestExecCmdBase pins the cross-platform normalization: lower-case + strip a
// trailing `.exe`, so Windows `nebius.exe` / `Nebius.EXE` match the bare,
// lower-case table rows. (Backslash Windows paths are host-native via filepath
// and can't be exercised on a non-Windows build — covered via bare/unix forms.)
func TestExecCmdBase(t *testing.T) {
	cases := []struct {
		name string
		exec *clientcmdapi.ExecConfig
		want string
	}{
		{"bare", &clientcmdapi.ExecConfig{Command: "nebius"}, "nebius"},
		{"exe_suffix", &clientcmdapi.ExecConfig{Command: "nebius.exe"}, "nebius"},
		{"mixedcase_exe", &clientcmdapi.ExecConfig{Command: "Nebius.EXE"}, "nebius"},
		{"unix_fullpath_exe", &clientcmdapi.ExecConfig{Command: "/usr/local/bin/kubelogin.exe"}, "kubelogin"},
		{"unix_fullpath", &clientcmdapi.ExecConfig{Command: "/opt/teleport/bin/tsh"}, "tsh"},
		{"uppercase_dir_only", &clientcmdapi.ExecConfig{Command: "/Users/x/.nebius/bin/nebius"}, "nebius"},
		{"nil_exec", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := execCmdBase(tc.exec); got != tc.want {
				t.Fatalf("execCmdBase = %q, want %q", got, tc.want)
			}
		})
	}
}
