// kubeconfig_load_error_test.go — DescribeKubeconfigLoadError on real
// client-go failures: a name listed twice (whose error prints the whole list,
// credentials included), invalid YAML, a missing file, a directory, a file the
// system refuses (EPERM), Windows' "Access is denied", another read failure in
// the system's words, a name that reads like a system error, and a multi-file
// load's aggregate. Every case checks that no secret of the file reaches the
// description.
package kubernetes

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	utilerrors "k8s.io/apimachinery/pkg/util/errors"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	loadErrorToken  = "s3cr3t-token-value"
	loadErrorKey    = "c2VjcmV0LWtleS1kYXRh"
	loadErrorPasswd = "hunter2-password"
)

// duplicateUserKubeconfig lists user "dev" twice, with credentials in both.
var duplicateUserKubeconfig = `apiVersion: v1
kind: Config
users:
- name: dev
  user:
    token: ` + loadErrorToken + `
- name: dev
  user:
    client-key-data: ` + loadErrorKey + `
    password: ` + loadErrorPasswd + `
`

func writeLoadErrorFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertNoLoadErrorSecrets(t *testing.T, description string) {
	t.Helper()
	for _, secret := range []string{loadErrorToken, loadErrorKey, loadErrorPasswd} {
		if strings.Contains(description, secret) {
			t.Fatalf("description quotes a secret %q: %s", secret, description)
		}
	}
}

func TestDescribeKubeconfigLoadError(t *testing.T) {
	dir := t.TempDir()
	duplicate := writeLoadErrorFile(t, dir, "duplicate", duplicateUserKubeconfig)
	badYAML := writeLoadErrorFile(t, dir, "bad-yaml", "apiVersion: v1\nkind: Config\nusers:\n- name: a\n  user: {token: "+loadErrorToken+"\n  :: [\n")
	notKubeconfig := writeLoadErrorFile(t, dir, "list", "- "+loadErrorToken+"\n")

	loadFile := func(path string) error {
		_, err := clientcmd.LoadFromFile(path)
		return err
	}
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"duplicate user", loadFile(duplicate), `user "dev" is defined more than once in this file`},
		{"invalid yaml", loadFile(badYAML), "not valid YAML at line"},
		{"not a kubeconfig", loadFile(notKubeconfig), "not a valid kubeconfig"},
		{"missing file", loadFile(filepath.Join(dir, "absent")), "file not found"},
		{"directory", loadFile(dir), "is a directory, not a file"},
		{"file as a directory", loadFile(filepath.Join(notKubeconfig, "config")), "a part of its path is a file, not a directory"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err == nil {
				t.Fatal("expected a load error")
			}
			if !strings.Contains(tc.err.Error(), loadErrorToken) && tc.name == "duplicate user" {
				t.Fatal("precondition: client-go's error is expected to quote the token")
			}
			got := DescribeKubeconfigLoadError(tc.err)
			if !strings.Contains(got, tc.want) {
				t.Fatalf("got %q, want it to contain %q", got, tc.want)
			}
			assertNoLoadErrorSecrets(t, got)
		})
	}
}

// TestDescribeKubeconfigLoadErrorAggregate: a loading rules' Load wraps each
// file's failure with its path and %v; the description keeps the path and the
// class of each.
func TestDescribeKubeconfigLoadErrorAggregate(t *testing.T) {
	dir := t.TempDir()
	duplicate := writeLoadErrorFile(t, dir, "duplicate", duplicateUserKubeconfig)
	good := writeLoadErrorFile(t, dir, "good", "apiVersion: v1\nkind: Config\n")

	rules := &clientcmd.ClientConfigLoadingRules{Precedence: []string{good, duplicate, filepath.Join(dir, "absent")}}
	_, err := rules.Load()
	if err == nil {
		t.Fatal("expected a load error")
	}
	got := DescribeKubeconfigLoadError(err)
	want := duplicate + `: user "dev" is defined more than once in this file`
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	assertNoLoadErrorSecrets(t, got)
}

// TestDescribeKubeconfigLoadErrorRefusedBySystem: EPERM — the file's mode
// allows reading, the system does not (macOS privacy) — is told apart from a
// permission the file's mode denies, typed and as an aggregate's text.
func TestDescribeKubeconfigLoadErrorRefusedBySystem(t *testing.T) {
	const want = "the system does not let the app read it (on macOS, see Privacy & Security)"
	typed := &fs.PathError{Op: "open", Path: "/u/Downloads/k.yaml", Err: syscall.EPERM}
	if got := DescribeKubeconfigLoadError(typed); got != want {
		t.Errorf("typed: got %q", got)
	}
	aggregate := utilerrors.NewAggregate([]error{
		errors.New(`error loading config file "/u/Downloads/k.yaml": open /u/Downloads/k.yaml: operation not permitted`),
	})
	if got := DescribeKubeconfigLoadError(aggregate); got != "/u/Downloads/k.yaml: "+want {
		t.Errorf("aggregate: got %q", got)
	}
	denied := &fs.PathError{Op: "open", Path: "/k.yaml", Err: syscall.EACCES}
	if got := DescribeKubeconfigLoadError(denied); got != "permission denied" {
		t.Errorf("EACCES: got %q", got)
	}
	windows := utilerrors.NewAggregate([]error{
		errors.New(`error loading config file "C:\k.yaml": open C:\k.yaml: Access is denied.`),
	})
	if got := DescribeKubeconfigLoadError(windows); got != `C:\k.yaml: permission denied` {
		t.Errorf("Windows' text: got %q", got)
	}
}

// TestDescribeKubeconfigLoadErrorOtherReadFailure: a read failure the classes
// do not know keeps the system's words, typed and as an aggregate's text — too
// many open files is no broken file; and a name that reads like a system error
// is still a name defined twice (only the system's part of a read failure is
// classified, never the rest of the text).
func TestDescribeKubeconfigLoadErrorOtherReadFailure(t *testing.T) {
	typed := &fs.PathError{Op: "open", Path: "/k", Err: syscall.EMFILE}
	if got := DescribeKubeconfigLoadError(typed); got != "cannot be read (too many open files)" {
		t.Errorf("typed: got %q", got)
	}
	aggregate := utilerrors.NewAggregate([]error{
		errors.New(`error loading config file "/k": read /k: input/output error`),
	})
	if got := DescribeKubeconfigLoadError(aggregate); got != "/k: cannot be read (input/output error)" {
		t.Errorf("aggregate: got %q", got)
	}

	path := writeLoadErrorFile(t, t.TempDir(), "config", strings.ReplaceAll(duplicateUserKubeconfig, "name: dev", "name: permission denied"))
	_, err := (&clientcmd.ClientConfigLoadingRules{Precedence: []string{path}}).Load()
	if got := DescribeKubeconfigLoadError(err); got != path+`: user "permission denied" is defined more than once in this file` {
		t.Errorf("a name like a system error: got %q", got)
	}
}

func TestDescribeKubeconfigLoadErrorNil(t *testing.T) {
	if got := DescribeKubeconfigLoadError(nil); got != "" {
		t.Fatalf("got %q for nil", got)
	}
}
