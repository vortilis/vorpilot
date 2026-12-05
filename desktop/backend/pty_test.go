// pty_test.go - cross-OS unit coverage for the local shell PTY seam
//
// Covers what is unit-testable on any OS: the ptyConn Close-once contract via a
// fake, the OS-agnostic Git Bash path derivation, the DetectShells enumerator
// (resolved paths + Git Bash omission), the clientcmd current-context edit
// over fixture kubeconfigs, and the removal of a shell's kubeconfig copy. The
// real ConPTY read/write/resize (winPTY) and the
// Windows registry lookup are //go:build windows-tagged and are excluded here —
// their verification is the real-Windows DoD (manual:win), not these units.

package backend

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"k8s.io/client-go/tools/clientcmd"
)

// fakePtyConn is an injectable ptyConn for exercising ShellSession lifecycle on
// any OS (the real winPTY/creack handles are platform/real-hardware only). Its
// Close is a counter, NOT a real handle-kill — the winPTY process-kill contract
// is verified on real Windows.
type fakePtyConn struct {
	closes  int
	resizes int
}

func (f *fakePtyConn) Read(b []byte) (int, error)     { return 0, io.EOF }
func (f *fakePtyConn) Write(b []byte) (int, error)    { return len(b), nil }
func (f *fakePtyConn) Close() error                   { f.closes++; return nil }
func (f *fakePtyConn) resize(rows, cols uint16) error { f.resizes++; return nil }

// TestShellSessionCloseReleasesPty asserts ShellSession.Close() invokes
// Pty.Close() exactly once and is idempotent (the closed guard).
func TestShellSessionCloseReleasesPty(t *testing.T) {
	fake := &fakePtyConn{}
	s := &ShellSession{ID: "t", Pty: fake, cancel: func() {}}
	s.Close()
	s.Close() // idempotent — closed guard
	if fake.closes != 1 {
		t.Fatalf("Pty.Close called %d times, want 1", fake.closes)
	}
}

// TestGitBashExeUnder proves the pure OS-agnostic derivation that all four
// detectGitBash strategies funnel through. Representative roots
// for each strategy (default installer, LOCALAPPDATA, git.exe-relative, registry
// InstallPath) all derive the same bin\bash.exe leaf.
func TestGitBashExeUnder(t *testing.T) {
	sep := string(filepath.Separator)
	cases := []struct {
		name, root, want string
	}{
		{"default installer", `C:\Program Files\Git`, `C:\Program Files\Git` + sep + "bin" + sep + "bash.exe"},
		{"localappdata root", `D:\Users\me\AppData\Local\Programs\Git`, `D:\Users\me\AppData\Local\Programs\Git` + sep + "bin" + sep + "bash.exe"},
		{"git.exe-relative root", `E:\tools\Git`, `E:\tools\Git` + sep + "bin" + sep + "bash.exe"},
		{"registry InstallPath root", `F:\GitForWindows`, `F:\GitForWindows` + sep + "bin" + sep + "bash.exe"},
	}
	for _, c := range cases {
		if got := gitBashExeUnder(c.root); got != c.want {
			t.Errorf("%s: gitBashExeUnder(%q) = %q, want %q", c.name, c.root, got, c.want)
		}
	}
}

// TestDetectShellsResolvedPathsOmitsAbsentGitBash drives DetectShells with a
// controlled PATH holding fake pwsh + cmd executables and no Git Bash reachable,
// asserting resolved absolute paths and that Git Bash is omitted.
func TestDetectShellsResolvedPathsOmitsAbsentGitBash(t *testing.T) {
	dir := t.TempDir()
	pwsh := writeFakeExe(t, dir, "pwsh")
	cmd := writeFakeExe(t, dir, "cmd")

	t.Setenv("PATH", dir)
	t.Setenv("LOCALAPPDATA", "") // no LOCALAPPDATA Git root; no git on PATH → Git Bash absent

	// Call detectWindowsShells directly: DetectShells() now dispatches by GOOS and
	// would run the unix branch on the darwin dev machine.
	got := detectWindowsShells()
	if len(got) != 2 {
		t.Fatalf("DetectShells returned %d entries, want 2 (PowerShell, CMD): %+v", len(got), got)
	}
	if got[0].Label != shellLabelPowerShell || got[0].Path != pwsh {
		t.Errorf("entry[0] = %+v, want {%s %s}", got[0], shellLabelPowerShell, pwsh)
	}
	if got[1].Label != shellLabelCmd || got[1].Path != cmd {
		t.Errorf("entry[1] = %+v, want {%s %s}", got[1], shellLabelCmd, cmd)
	}
	for _, c := range got {
		if c.Label == shellLabelGitBash {
			t.Errorf("Git Bash must be omitted when no bash.exe resolves, got %+v", c)
		}
		if c.Path == "pwsh" || c.Path == "cmd" {
			t.Errorf("Path must be a RESOLVED absolute path, not a literal: %+v", c)
		}
	}
}

// TestDetectShellsIncludesGitBashWhenPresent proves the LOCALAPPDATA strategy
// funnels through gitBashExeUnder and that a resolved bash.exe is included.
func TestDetectShellsIncludesGitBashWhenPresent(t *testing.T) {
	dir := t.TempDir()
	writeFakeExe(t, dir, "pwsh")
	writeFakeExe(t, dir, "cmd")

	// Build a LOCALAPPDATA Git root: <la>/Programs/Git/bin/bash.exe
	la := t.TempDir()
	gitBin := filepath.Join(la, "Programs", "Git", "bin")
	if err := os.MkdirAll(gitBin, 0o755); err != nil {
		t.Fatal(err)
	}
	wantBash := filepath.Join(gitBin, "bash.exe")
	if err := os.WriteFile(wantBash, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", dir)
	t.Setenv("LOCALAPPDATA", la)

	// Direct call — see the note in TestDetectShellsResolvedPathsOmitsAbsentGitBash.
	got := detectWindowsShells()
	var gotBash string
	for _, c := range got {
		if c.Label == shellLabelGitBash {
			gotBash = c.Path
		}
	}
	if gotBash != wantBash {
		t.Errorf("Git Bash path = %q, want %q (entries: %+v)", gotBash, wantBash, got)
	}
}

// TestDetectUnixShellsScansAllPathDirsOmitsAbsent proves the enumerator walks
// every PATH directory (not just the first hit) and lists only names that exist.
// SHELL is cleared so the host login shell cannot leak in and inflate the count.
func TestDetectUnixShellsScansAllPathDirsOmitsAbsent(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	zsh := writeFakeExe(t, dirA, "zsh")
	bash := writeFakeExe(t, dirB, "bash")
	// no sh, no fish anywhere → they must be omitted.

	t.Setenv("SHELL", "")
	t.Setenv("PATH", dirA+string(os.PathListSeparator)+dirB)

	got := detectUnixShells()
	byLabel := map[string]string{}
	for _, c := range got {
		byLabel[c.Label] = c.Path
	}
	if len(got) != 2 {
		t.Fatalf("detectUnixShells returned %d entries, want 2 (zsh, bash): %+v", len(got), got)
	}
	if byLabel["zsh"] != zsh {
		t.Errorf("zsh path = %q, want %q", byLabel["zsh"], zsh)
	}
	if byLabel["bash"] != bash {
		t.Errorf("bash path = %q, want %q", byLabel["bash"], bash)
	}
	if _, ok := byLabel["sh"]; ok {
		t.Errorf("sh must be omitted when absent: %+v", got)
	}
	if _, ok := byLabel["fish"]; ok {
		t.Errorf("fish must be omitted when absent: %+v", got)
	}
}

// TestDetectUnixShellsSurfacesParallelInstalls is the core guard:
// two different bash binaries with the same basename on different PATH dirs (the
// system-3.2 vs Homebrew-5.x case) must BOTH appear, in PATH order.
func TestDetectUnixShellsSurfacesParallelInstalls(t *testing.T) {
	sysDir := t.TempDir()  // stands in for /bin
	brewDir := t.TempDir() // stands in for /opt/homebrew/bin
	sysBash := writeFakeExe(t, sysDir, "bash")
	brewBash := writeFakeExe(t, brewDir, "bash")

	t.Setenv("SHELL", "")
	t.Setenv("PATH", sysDir+string(os.PathListSeparator)+brewDir)

	got := detectUnixShells()
	var bashPaths []string
	for _, c := range got {
		if c.Label == "bash" {
			bashPaths = append(bashPaths, c.Path)
		}
	}
	if len(bashPaths) != 2 {
		t.Fatalf("want 2 bash entries (parallel installs), got %d: %+v", len(bashPaths), got)
	}
	if bashPaths[0] != sysBash || bashPaths[1] != brewBash {
		t.Errorf("bash order = %v, want [%q %q] (PATH order)", bashPaths, sysBash, brewBash)
	}
}

// TestDetectUnixShellsDedupByCanonicalPath proves a symlink and its target
// collapse to a single entry (canonical dedup), unlike genuinely-distinct binaries.
func TestDetectUnixShellsDedupByCanonicalPath(t *testing.T) {
	realDir := t.TempDir()
	linkDir := t.TempDir()
	realBash := writeFakeExe(t, realDir, "bash")
	linkBash := filepath.Join(linkDir, "bash")
	if err := os.Symlink(realBash, linkBash); err != nil {
		t.Fatal(err)
	}

	t.Setenv("SHELL", "")
	t.Setenv("PATH", linkDir+string(os.PathListSeparator)+realDir)

	got := detectUnixShells()
	var bashCount int
	for _, c := range got {
		if c.Label == "bash" {
			bashCount++
		}
	}
	if bashCount != 1 {
		t.Fatalf("symlink + target must collapse to one bash, got %d: %+v", bashCount, got)
	}
}

// TestDetectUnixShellsIncludesShellEnv proves $SHELL is included even when it is
// outside unixShellNames, labelled by its basename, and leads the list.
func TestDetectUnixShellsIncludesShellEnv(t *testing.T) {
	dir := t.TempDir()
	custom := writeFakeExe(t, dir, "myshell")

	t.Setenv("SHELL", custom)
	t.Setenv("PATH", "") // no PATH candidates resolvable

	got := detectUnixShells()
	if len(got) != 1 {
		t.Fatalf("detectUnixShells returned %d entries, want 1 ($SHELL only): %+v", len(got), got)
	}
	if got[0].Label != "myshell" || got[0].Path != custom {
		t.Errorf("entry[0] = %+v, want {myshell %s}", got[0], custom)
	}
}

// TestDetectUnixShellsSkipsMissingShellEnv proves a $SHELL pointing at a deleted
// binary is skipped by the Stat gate without panicking.
func TestDetectUnixShellsSkipsMissingShellEnv(t *testing.T) {
	t.Setenv("SHELL", filepath.Join(t.TempDir(), "gone"))
	t.Setenv("PATH", "")

	got := detectUnixShells()
	if len(got) != 0 {
		t.Fatalf("detectUnixShells returned %d entries, want 0: %+v", len(got), got)
	}
}

// TestDetectUnixShellsSkipsNonExecutable proves a non-executable file named like a
// shell is omitted (the mode&0o111 gate), matching LookPath's old behaviour.
func TestDetectUnixShellsSkipsNonExecutable(t *testing.T) {
	dir := t.TempDir()
	// A plain 0644 file named "bash" — present but not executable.
	if err := os.WriteFile(filepath.Join(dir, "bash"), []byte("not exec\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", "")
	t.Setenv("PATH", dir)

	got := detectUnixShells()
	if len(got) != 0 {
		t.Fatalf("non-executable bash must be omitted, got %+v", got)
	}
}

// TestCreateIsolatedKubeconfigSetsCurrentContext validates the clientcmd
// current-context edit across fixture shapes: current-context already
// set / missing / multiple contexts / anchored-merged YAML round-trips cleanly.
func TestCreateIsolatedKubeconfigSetsCurrentContext(t *testing.T) {
	cases := []struct {
		name          string
		fixture       string
		targetCtx     string
		wantServerFor string // cluster whose server should survive intact (anchor check); "" to skip
		wantServer    string
	}{
		{
			name:      "current-context already set",
			targetCtx: "ctx-b",
			fixture: kubeconfigFixture(`current-context: ctx-a`,
				`server: https://a.example.com`, `server: https://b.example.com`),
		},
		{
			name:      "missing current-context",
			targetCtx: "ctx-b",
			fixture: kubeconfigFixture(``,
				`server: https://a.example.com`, `server: https://b.example.com`),
		},
		{
			name:      "multiple contexts",
			targetCtx: "ctx-c",
			fixture: `apiVersion: v1
kind: Config
clusters:
- name: cluster-a
  cluster:
    server: https://a.example.com
- name: cluster-b
  cluster:
    server: https://b.example.com
- name: cluster-c
  cluster:
    server: https://c.example.com
contexts:
- name: ctx-a
  context: {cluster: cluster-a, user: user-a}
- name: ctx-b
  context: {cluster: cluster-b, user: user-b}
- name: ctx-c
  context: {cluster: cluster-c, user: user-c}
current-context: ctx-a
users:
- name: user-a
  user: {}
- name: user-b
  user: {}
- name: user-c
  user: {}
`,
		},
		{
			name:          "anchored/merged YAML kubeconfig",
			targetCtx:     "ctx-b",
			wantServerFor: "cluster-b",
			wantServer:    "https://shared.example.com",
			fixture: `apiVersion: v1
kind: Config
clusters:
- name: cluster-a
  cluster:
    server: &srv https://shared.example.com
- name: cluster-b
  cluster:
    server: *srv
contexts:
- name: ctx-a
  context: {cluster: cluster-a, user: user-a}
- name: ctx-b
  context: {cluster: cluster-b, user: user-b}
current-context: ctx-a
users:
- name: user-a
  user: {}
- name: user-b
  user: {}
`,
		},
	}

	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "config")
			if err := os.WriteFile(src, []byte(c.fixture), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("KUBECONFIG", src)

			// Index-based session id: the case name may contain '/' (subtest path)
			// which would break the temp kubeconfig filename.
			out, err := createIsolatedKubeconfig(fmt.Sprintf("test-kubeconfig-%d", i), c.targetCtx)
			if err != nil {
				t.Fatalf("createIsolatedKubeconfig: %v", err)
			}
			defer os.Remove(out)

			cfg, err := clientcmd.LoadFromFile(out)
			if err != nil {
				t.Fatalf("reload isolated kubeconfig: %v", err)
			}
			if cfg.CurrentContext != c.targetCtx {
				t.Errorf("current-context = %q, want %q", cfg.CurrentContext, c.targetCtx)
			}
			if c.wantServerFor != "" {
				cl, ok := cfg.Clusters[c.wantServerFor]
				if !ok {
					t.Fatalf("cluster %q missing after round-trip", c.wantServerFor)
				}
				if cl.Server != c.wantServer {
					t.Errorf("anchor mangled: %s server = %q, want %q", c.wantServerFor, cl.Server, c.wantServer)
				}
			}
		})
	}
}

// TestCreateIsolatedKubeconfigMissingContextFailsFast asserts strict parity with
// the removed `kubectl config use-context`: a context absent from the kubeconfig
// fails at create-time (not silently inside the shell on the first kubectl call)
// AND leaves no temp file behind (no leak on the new error path).
func TestCreateIsolatedKubeconfigMissingContextFailsFast(t *testing.T) {
	src := filepath.Join(t.TempDir(), "config")
	fixture := kubeconfigFixture(`current-context: ctx-a`,
		`server: https://a.example.com`, `server: https://b.example.com`)
	if err := os.WriteFile(src, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", src)

	const sessionID = "test-missing-context"
	out, err := createIsolatedKubeconfig(sessionID, "ctx-does-not-exist")
	if err == nil {
		os.Remove(out)
		t.Fatalf("expected error for a context absent from the kubeconfig, got nil (out=%q)", out)
	}

	// The failed create must not leak a temp kubeconfig.
	tempPath := filepath.Join(os.TempDir(), fmt.Sprintf("vorpilot-shell-%s.kubeconfig", sessionID))
	if _, statErr := os.Stat(tempPath); !os.IsNotExist(statErr) {
		os.Remove(tempPath)
		t.Errorf("temp kubeconfig leaked on the missing-context error path: %s", tempPath)
	}
}

// TestDetectWindowsShellAutoPrecedence exercises the AUTO single-pick used when
// the frontend sends shell=="" (detectShell → detectWindowsShell, refactored
// with an unchanged signature, which is the regression vector). Precedence
// is Git Bash → PowerShell (pwsh→powershell) → literal "cmd" fallback. OS-agnostic
// except the registry strategy (gitBashRegistryRoot is Windows-tagged and returns
// "" here), so it is table-testable on this mac host.
func TestDetectWindowsShellAutoPrecedence(t *testing.T) {
	t.Run("git bash wins over powershell when present", func(t *testing.T) {
		dir := t.TempDir()
		writeFakeExe(t, dir, "pwsh") // present, but lower precedence than Git Bash
		la := t.TempDir()
		gitBin := filepath.Join(la, "Programs", "Git", "bin")
		if err := os.MkdirAll(gitBin, 0o755); err != nil {
			t.Fatal(err)
		}
		wantBash := filepath.Join(gitBin, "bash.exe")
		if err := os.WriteFile(wantBash, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		t.Setenv("LOCALAPPDATA", la)
		if got := detectWindowsShell(); got != wantBash {
			t.Errorf("detectWindowsShell() = %q, want Git Bash %q", got, wantBash)
		}
	})

	t.Run("pwsh when no git bash", func(t *testing.T) {
		dir := t.TempDir()
		pwsh := writeFakeExe(t, dir, "pwsh")
		t.Setenv("PATH", dir)
		t.Setenv("LOCALAPPDATA", "")
		if got := detectWindowsShell(); got != pwsh {
			t.Errorf("detectWindowsShell() = %q, want pwsh %q", got, pwsh)
		}
	})

	t.Run("windows powershell when pwsh absent", func(t *testing.T) {
		dir := t.TempDir()
		ps := writeFakeExe(t, dir, "powershell")
		t.Setenv("PATH", dir)
		t.Setenv("LOCALAPPDATA", "")
		if got := detectWindowsShell(); got != ps {
			t.Errorf("detectWindowsShell() = %q, want powershell %q", got, ps)
		}
	})

	t.Run("cmd fallback when nothing resolves", func(t *testing.T) {
		dir := t.TempDir() // empty: no git, no pwsh, no powershell
		t.Setenv("PATH", dir)
		t.Setenv("LOCALAPPDATA", "")
		if got := detectWindowsShell(); got != "cmd" {
			t.Errorf("detectWindowsShell() = %q, want the \"cmd\" fallback", got)
		}
	})
}

// TestDetectGitBashGitRelativeStrategy covers the 3rd of the 4 detectGitBash
// strategies: derive the install root two levels up from a resolved git.exe
// (Git\cmd\git → Git → Git\bin\bash.exe). The default-installer and registry
// strategies are Windows-only; LOCALAPPDATA is covered by the DetectShells tests
// above — this isolates the git-relative branch (LOCALAPPDATA forced empty).
func TestDetectGitBashGitRelativeStrategy(t *testing.T) {
	root := t.TempDir()
	gitCmd := filepath.Join(root, "Git", "cmd")
	gitBin := filepath.Join(root, "Git", "bin")
	for _, d := range []string{gitCmd, gitBin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(gitCmd, "git"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	wantBash := filepath.Join(gitBin, "bash.exe")
	if err := os.WriteFile(wantBash, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", gitCmd)
	t.Setenv("LOCALAPPDATA", "") // isolate: only the git-relative strategy can resolve
	if got := detectGitBash(); got != wantBash {
		t.Errorf("detectGitBash() via git-relative root = %q, want %q", got, wantBash)
	}
}

// TestCreateIsolatedKubeconfigUnreadableSourceFails: a KUBECONFIG pointing at a
// non-existent file reads as an empty kubeconfig (client-go skips missing files),
// so the context is not found and no temp file is written (no leak on this
// early error path).
func TestCreateIsolatedKubeconfigUnreadableSourceFails(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist", "config")
	t.Setenv("KUBECONFIG", missing)

	const sessionID = "test-unreadable-src"
	out, err := createIsolatedKubeconfig(sessionID, "ctx-a")
	if err == nil {
		os.Remove(out)
		t.Fatalf("expected error for unreadable source kubeconfig, got nil (out=%q)", out)
	}

	tempPath := filepath.Join(os.TempDir(), fmt.Sprintf("vorpilot-shell-%s.kubeconfig", sessionID))
	if _, statErr := os.Stat(tempPath); !os.IsNotExist(statErr) {
		os.Remove(tempPath)
		t.Errorf("temp kubeconfig leaked on the read-error path: %s", tempPath)
	}
}

// TestCreateIsolatedKubeconfigMalformedYAMLFails covers the clientcmd LoadFromFile
// error branch: a syntactically invalid kubeconfig is written to the temp file,
// fails to parse, and the temp file is removed (no leak on the parse-error path).
func TestCreateIsolatedKubeconfigMalformedYAMLFails(t *testing.T) {
	src := filepath.Join(t.TempDir(), "config")
	// A tab in the indentation is illegal YAML → clientcmd.LoadFromFile rejects it.
	if err := os.WriteFile(src, []byte("foo:\n\t- bar: [unclosed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", src)

	const sessionID = "test-malformed-yaml"
	out, err := createIsolatedKubeconfig(sessionID, "ctx-a")
	if err == nil {
		os.Remove(out)
		t.Fatalf("expected parse error for malformed kubeconfig, got nil (out=%q)", out)
	}

	tempPath := filepath.Join(os.TempDir(), fmt.Sprintf("vorpilot-shell-%s.kubeconfig", sessionID))
	if _, statErr := os.Stat(tempPath); !os.IsNotExist(statErr) {
		os.Remove(tempPath)
		t.Errorf("temp kubeconfig leaked on the parse-error path: %s", tempPath)
	}
}

// TestCreateIsolatedKubeconfigDuplicateNameKeepsSecrets: the load error reaches
// the terminal tab, so a user listed twice is named without its token
// (client-go's own error prints the whole list).
func TestCreateIsolatedKubeconfigDuplicateNameKeepsSecrets(t *testing.T) {
	const token = "shell-secret-token"
	src := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(src, []byte("apiVersion: v1\nkind: Config\nusers:\n"+
		"- name: dev\n  user: {token: "+token+"}\n- name: dev\n  user: {token: "+token+"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", src)

	out, err := createIsolatedKubeconfig("test-duplicate-name", "ctx-a")
	if err == nil {
		os.Remove(out)
		t.Fatal("expected a load error for a user defined twice")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("error quotes the token: %v", err)
	}
	if !strings.Contains(err.Error(), `user "dev" is defined more than once`) {
		t.Fatalf("error does not say what is wrong: %v", err)
	}
}

// TestCreateIsolatedKubeconfigMergesList: with several files in KUBECONFIG the
// shell gets what Scout reads, the files merged the kubectl way. A context of
// the second file is found; a name both files define keeps the first file's
// definition; a missing file of the list is skipped; each file's relative
// paths are resolved against its own directory; the copy is 0600.
func TestCreateIsolatedKubeconfigMergesList(t *testing.T) {
	firstDir, secondDir := t.TempDir(), t.TempDir()
	first := filepath.Join(firstDir, "first.yaml")
	second := filepath.Join(secondDir, "second.yaml")
	if err := os.WriteFile(first, []byte(`apiVersion: v1
kind: Config
clusters:
- name: shared
  cluster: {server: "https://first.example.com"}
contexts:
- name: ctx-first
  context: {cluster: shared, user: user-first}
current-context: ctx-first
users:
- name: user-first
  user: {}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte(`apiVersion: v1
kind: Config
clusters:
- name: shared
  cluster: {server: "https://second.example.com"}
- name: own
  cluster:
    server: https://own.example.com
    certificate-authority: certs/ca.crt
contexts:
- name: ctx-second
  context: {cluster: own, user: user-second}
users:
- name: user-second
  user:
    client-certificate: certs/client.crt
    client-key: certs/client.key
`), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	t.Setenv("KUBECONFIG", strings.Join([]string{first, missing, second}, string(filepath.ListSeparator)))

	out, err := createIsolatedKubeconfig("test-merged-list", "ctx-second")
	if err != nil {
		t.Fatalf("createIsolatedKubeconfig: %v", err)
	}
	defer os.Remove(out)

	info, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("temp kubeconfig mode = %v, want 0600", info.Mode().Perm())
	}
	cfg, err := clientcmd.LoadFromFile(out)
	if err != nil {
		t.Fatalf("reload isolated kubeconfig: %v", err)
	}
	if cfg.CurrentContext != "ctx-second" {
		t.Errorf("current-context = %q, want ctx-second", cfg.CurrentContext)
	}
	if _, ok := cfg.Contexts["ctx-first"]; !ok {
		t.Error("context of the first file missing from the merged copy")
	}
	if got := cfg.Clusters["shared"].Server; got != "https://first.example.com" {
		t.Errorf("shared cluster server = %q, want the first file's", got)
	}
	if got, want := cfg.Clusters["own"].CertificateAuthority, filepath.Join(secondDir, "certs", "ca.crt"); got != want {
		t.Errorf("certificate-authority = %q, want %q", got, want)
	}
	user := cfg.AuthInfos["user-second"]
	if got, want := user.ClientCertificate, filepath.Join(secondDir, "certs", "client.crt"); got != want {
		t.Errorf("client-certificate = %q, want %q", got, want)
	}
	if got, want := user.ClientKey, filepath.Join(secondDir, "certs", "client.key"); got != want {
		t.Errorf("client-key = %q, want %q", got, want)
	}
}

// writeFakeExe writes an executable stub named `name` into dir and returns its
// path (exec.LookPath resolves executables by the +x bit on Unix).
func writeFakeExe(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// kubeconfigFixture builds a 2-cluster/2-context kubeconfig with an optional
// current-context line and the given cluster server lines.
func kubeconfigFixture(currentContextLine, serverA, serverB string) string {
	cc := ""
	if currentContextLine != "" {
		cc = currentContextLine + "\n"
	}
	return `apiVersion: v1
kind: Config
clusters:
- name: cluster-a
  cluster:
    ` + serverA + `
- name: cluster-b
  cluster:
    ` + serverB + `
contexts:
- name: ctx-a
  context: {cluster: cluster-a, user: user-a}
- name: ctx-b
  context: {cluster: cluster-b, user: user-b}
` + cc + `users:
- name: user-a
  user: {}
- name: user-b
  user: {}
`
}

// The copy holds credentials: it is removed, and a copy already gone (removed
// by someone else, such as a temp-dir cleaner) is not an error worth reporting.
func TestRemoveTempKubeconfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vorpilot-shell-x.kubeconfig")
	if err := os.WriteFile(path, []byte("apiVersion: v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	removeTempKubeconfig(path)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("kubeconfig copy still there: %v", err)
	}
	removeTempKubeconfig(path) // already gone: no panic, nothing to do
}
