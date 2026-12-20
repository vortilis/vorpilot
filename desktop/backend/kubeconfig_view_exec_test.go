// kubeconfig_view_exec_test.go — the exec plugin's summary: secret flag values
// masked in both forms (kubelogin, azure, ROPC), JWT-shaped values masked,
// script commands showing no argument, flags whose names only resemble a
// secret left alone; the command found on PATH or not, the apiVersion check,
// env names without values, and the interaction class.
package backend

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func TestMaskExecArgs(t *testing.T) {
	jwt := testJWT(map[string]any{"sub": "x"})
	cases := []struct {
		name    string
		command string
		args    []string
		want    []string
		hidden  int
	}{
		{"kubelogin equals form", "kubectl",
			[]string{"oidc-login", "get-token", "--oidc-issuer-url=https://issuer", "--oidc-client-id=app", "--oidc-client-secret=S1"},
			[]string{"oidc-login", "get-token", "--oidc-issuer-url=https://issuer", "--oidc-client-id=app", "--oidc-client-secret=<hidden>"}, 0},
		{"kubelogin space form", "kubelogin",
			[]string{"get-token", "--oidc-client-secret", "S2", "--grant-type", "password"},
			[]string{"get-token", "--oidc-client-secret", "<hidden>", "--grant-type", "password"}, 0},
		{"azure client secret", "kubelogin",
			[]string{"get-token", "--client-secret", "S3", "--server-id", "id"},
			[]string{"get-token", "--client-secret", "<hidden>", "--server-id", "id"}, 0},
		{"ROPC password", "kubelogin",
			[]string{"--password", "S4", "--username", "jane"},
			[]string{"--password", "<hidden>", "--username", "jane"}, 0},
		{"short secret words", "plugin",
			[]string{"--pass", "S5", "--api-key=S6", "--auth", "S7"},
			[]string{"--pass", "<hidden>", "--api-key=<hidden>", "--auth", "<hidden>"}, 0},
		{"JWT values", "plugin",
			[]string{jwt, "--id-token=" + jwt},
			[]string{"<hidden>", "--id-token=<hidden>"}, 0},
		{"secret value starting with a dash", "kubelogin",
			[]string{"--client-secret", "-Xq8~abc", "--tenant", "t"},
			[]string{"--client-secret", "<hidden>", "--tenant", "t"}, 0},
		{"secret flag before another flag hides it too", "plugin",
			[]string{"--token-cache", "--v=1"},
			[]string{"--token-cache", "<hidden>"}, 0},
		{"more secret words", "plugin",
			[]string{"--cookie", "C1", "--otp=123456", "--saml-assertion", "A1"},
			[]string{"--cookie", "<hidden>", "--otp=<hidden>", "--saml-assertion", "<hidden>"}, 0},
		{"script and JSON values", "curl",
			[]string{"-s", "-H", "Authorization: Bearer abc", "--data={\"token\":\"x\"}", "https://issuer/token"},
			[]string{"-s", "-H", "<hidden>", "--data=<hidden>", "https://issuer/token"}, 0},
		{"bearer without a space", "plugin",
			[]string{"--header=Authorization:Bearer.abc"},
			[]string{"--header=<hidden>"}, 0},
		{"names that only resemble a secret", "plugin",
			[]string{"--keyring", "login", "--passthrough", "x", "--region", "eu-west-1"},
			[]string{"--keyring", "login", "--passthrough", "x", "--region", "eu-west-1"}, 0},
		{"shell script", "/bin/sh", []string{"-c", "echo token"}, []string{}, 2},
		{"windows cmd", `C:\Windows\System32\cmd.exe`, []string{"/c", "type token.txt"}, []string{}, 2},
		{"printf", "printf", []string{"%s", "x"}, []string{}, 2},
		{"jq", "/usr/bin/jq", []string{"-n", "{}"}, []string{}, 2},
		{"versioned python", "/usr/local/bin/python3.12", []string{"-c", "print(1)"}, []string{}, 2},
		{"wsl", "wsl.exe", []string{"bash", "-c", "echo x"}, []string{}, 3},
		{"no args", "aws", nil, []string{}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, hidden := maskExecArgs(tc.command, tc.args)
			if !reflect.DeepEqual(got, tc.want) || hidden != tc.hidden {
				t.Errorf("got %q (%d hidden), want %q (%d hidden)", got, hidden, tc.want, tc.hidden)
			}
		})
	}
}

func TestDescribeExecFound(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("an executable script needs the execute bit")
	}
	dir := t.TempDir()
	plugin := filepath.Join(dir, "my-plugin")
	if err := os.WriteFile(plugin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	view, issues := describeExec(&clientcmdapi.ExecConfig{
		APIVersion: "client.authentication.k8s.io/v1beta1",
		Command:    "my-plugin",
		Env:        []clientcmdapi.ExecEnvVar{{Name: "A", Value: "secret-a"}, {Name: "B", Value: "secret-b"}},
	})
	if len(issues) != 0 {
		t.Errorf("issues = %v", issueCodes(issues))
	}
	if view.Path != plugin || view.Interaction != "unknown" || !reflect.DeepEqual(view.Env, []string{"A", "B"}) || view.CloudSignIn != "" {
		t.Errorf("view = %+v", view)
	}
	eks, _ := describeExec(&clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "x"}})
	if eks.CloudSignIn != awsProvider {
		t.Errorf("aws eks get-token: CloudSignIn = %q", eks.CloudSignIn)
	}
}

func TestDescribeExecProblems(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	view, issues := describeExec(&clientcmdapi.ExecConfig{APIVersion: "client.authentication.k8s.io/v1alpha1", Command: "absent-plugin"})
	codes := issueCodes(issues)
	if !hasCode(codes, "exec-api-version") || !hasCode(codes, "exec-not-found") || view.Path != "" {
		t.Errorf("issues = %v, path %q", codes, view.Path)
	}
	_, issues = describeExec(&clientcmdapi.ExecConfig{APIVersion: "client.authentication.k8s.io/v1"})
	if !hasCode(issueCodes(issues), "exec-command-empty") {
		t.Errorf("issues = %v", issueCodes(issues))
	}
}

func TestExecInteraction(t *testing.T) {
	silent := &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "x"}}
	if got := execInteraction(silent); got != "silent" {
		t.Errorf("aws eks get-token = %s, want silent", got)
	}
	if got := execInteraction(&clientcmdapi.ExecConfig{Command: "my-plugin"}); got != "unknown" {
		t.Errorf("unknown plugin = %s", got)
	}
}
