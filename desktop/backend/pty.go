// pty.go - Local shell PTY management for Wails desktop app
//
// Provides ShellManager for creating and managing PTY sessions with:
// - Cross-platform shell detection (macOS/Linux/Windows)
// - Kubectl context isolation via temp kubeconfig files
// - Session lifecycle management with proper cleanup
//
// Platform-specific PTY functions are in pty_unix.go and pty_windows.go

package backend

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
	"k8s.io/client-go/tools/clientcmd"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// ptyConn abstracts a platform PTY handle so both creack (*os.File on Unix,
// wrapped in unixPTY) and ConPTY (winPTY on Windows) satisfy one field type.
// resize is a method, so ResizeShell no longer needs a free per-platform
// resizePTY function.
type ptyConn interface {
	io.ReadWriteCloser
	resize(rows, cols uint16) error
}

// ShellSession represents an active PTY session
type ShellSession struct {
	ID             string
	Cmd            *exec.Cmd
	Pty            ptyConn // was: *os.File
	cancel         context.CancelFunc
	mu             sync.Mutex
	closed         bool
	tempKubeconfig string // Path to temp kubeconfig file (cleanup on close)
}

// ShellManager manages multiple shell sessions
type ShellManager struct {
	sessions map[string]*ShellSession
	mu       sync.RWMutex
	ctx      context.Context // Wails context for EventsEmit
}

// NewShellManager creates a new shell manager
func NewShellManager() *ShellManager {
	return &ShellManager{
		sessions: make(map[string]*ShellSession),
	}
}

// SetContext sets the Wails context for event emission
func (m *ShellManager) SetContext(ctx context.Context) {
	m.ctx = ctx
}

// CreateShellRequest from frontend
type CreateShellRequest struct {
	SessionID   string `json:"sessionId"`
	ClusterName string `json:"clusterName"`
	KubeContext string `json:"kubeContext"`
	Shell       string `json:"shell,omitempty"` // override detected shell
	Rows        uint16 `json:"rows"`
	Cols        uint16 `json:"cols"`
}

// CreateShellResponse to frontend
type CreateShellResponse struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

// CreateShell creates a new PTY session
func (m *ShellManager) CreateShell(req CreateShellRequest) CreateShellResponse {
	if m.ctx == nil {
		return CreateShellResponse{
			Success: false,
			Error:   "Shell manager not initialized (no Wails context)",
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Close existing session with same ID
	if existing, ok := m.sessions[req.SessionID]; ok {
		existing.Close()
		delete(m.sessions, req.SessionID)
	}

	// Detect shell if not specified
	shellPath := req.Shell
	if shellPath == "" {
		shellPath = detectShell()
	}

	// Validate shell exists
	if err := validateShell(shellPath); err != nil {
		return CreateShellResponse{
			Success: false,
			Error:   fmt.Sprintf("Shell not available: %s (%v)", shellPath, err),
		}
	}

	// Create command context
	ctx, cancel := context.WithCancel(m.ctx)
	cmd := exec.CommandContext(ctx, shellPath)

	// Start in user's home directory (not app working directory)
	// os.UserHomeDir() works on all platforms (Windows: USERPROFILE, Unix: HOME)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cmd.Dir = home
	}

	// Create isolated kubeconfig for this session
	var tempKubeconfig string
	if req.KubeContext != "" {
		var err error
		tempKubeconfig, err = createIsolatedKubeconfig(req.SessionID, req.KubeContext)
		if err != nil {
			cancel()
			return CreateShellResponse{
				Success: false,
				Error:   fmt.Sprintf("Failed to create kubeconfig: %v", err),
			}
		}
	}

	// Inherit environment, override KUBECONFIG on every platform.
	cmd.Env = os.Environ()
	if tempKubeconfig != "" {
		cmd.Env = replaceEnv(cmd.Env, "KUBECONFIG", tempKubeconfig)
	}
	// TERM/LANG/LC_ALL are Unix-only: Windows shells ignore them and get UTF-8
	// from the ConPTY-child codepage (see pty_windows.go). Gate them off
	// on Windows so the ConPTY child is not handed an inert xterm-256color TERM.
	if runtime.GOOS != "windows" {
		// Wails GUI process may lack TERM or have it "dumb"; xterm.js is xterm-256color.
		cmd.Env = replaceEnv(cmd.Env, "TERM", "xterm-256color")
		// UTF-8 locale so shell readline keeps bytes outside ASCII range.
		cmd.Env = replaceEnv(cmd.Env, "LANG", "en_US.UTF-8")
		cmd.Env = replaceEnv(cmd.Env, "LC_ALL", "en_US.UTF-8")
	}

	// Start PTY (platform-specific, see pty_unix.go / pty_windows.go)
	ptmx, err := startPTY(cmd, req.Rows, req.Cols)
	if err != nil {
		cancel()
		if tempKubeconfig != "" {
			removeTempKubeconfig(tempKubeconfig)
		}
		return CreateShellResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to start PTY: %v", err),
		}
	}

	reapShell(cmd)

	session := &ShellSession{
		ID:             req.SessionID,
		Cmd:            cmd,
		Pty:            ptmx,
		cancel:         cancel,
		tempKubeconfig: tempKubeconfig,
	}

	m.sessions[req.SessionID] = session

	// Start reading output in goroutine
	go m.readOutput(session)

	return CreateShellResponse{Success: true}
}

// reapShell waits for the shell in the background, however it ends: killed by
// Close or exited by itself. Unwaited, an exited shell stays a zombie child of
// the app until the app quits. Windows has no Unix process here: ConPTY spawns
// the shell and owns its handle (cmd.Process is nil), so there is nothing to wait.
func reapShell(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	go func() { _ = cmd.Wait() }()
}

// readOutput reads PTY output and emits to frontend
func (m *ShellManager) readOutput(session *ShellSession) {
	// 32KB buffer reduces read syscall frequency under high throughput
	buf := make([]byte, 32*1024)
	splitter := &UTF8Splitter{}

	for {
		n, err := session.Pty.Read(buf)
		if err != nil {
			_ = splitter.Flush()
			if err != io.EOF {
				wailsRuntime.EventsEmit(m.ctx, "shell:error", map[string]string{
					"sessionId": session.ID,
					"error":     err.Error(),
				})
			}
			wailsRuntime.EventsEmit(m.ctx, "shell:exit", map[string]string{
				"sessionId": session.ID,
			})
			return
		}

		if n > 0 {
			chunk := splitter.Write(buf[:n])
			if len(chunk) == 0 {
				continue
			}

			// Convert []byte to []int for JSON serialization
			// ([]byte serializes as base64 string, []int as number array)
			data := make([]int, len(chunk))
			for i, b := range chunk {
				data[i] = int(b)
			}
			wailsRuntime.EventsEmit(m.ctx, "shell:output", map[string]interface{}{
				"sessionId": session.ID,
				"data":      data,
			})
		}
	}
}

// SendInput sends input to PTY
func (m *ShellManager) SendInput(sessionId string, data []byte) error {
	m.mu.RLock()
	session, ok := m.sessions[sessionId]
	m.mu.RUnlock()

	if !ok {
		return fmt.Errorf("session not found: %s", sessionId)
	}

	_, err := session.Pty.Write(data)
	return err
}

// ResizeShell resizes PTY
func (m *ShellManager) ResizeShell(sessionId string, rows, cols uint16) error {
	m.mu.RLock()
	session, ok := m.sessions[sessionId]
	m.mu.RUnlock()

	if !ok {
		return fmt.Errorf("session not found: %s", sessionId)
	}

	// Resize via the ptyConn adapter (creack Setsize / ConPty.Resize).
	return session.Pty.resize(rows, cols)
}

// CloseShell closes PTY session
func (m *ShellManager) CloseShell(sessionId string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if session, ok := m.sessions[sessionId]; ok {
		session.Close()
		delete(m.sessions, sessionId)
	}
}

// Close closes shell session and cleans up resources
func (s *ShellSession) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return
	}
	s.closed = true

	s.cancel()
	// Best effort: the shell is going away either way, and a Kill error means
	// the process has exited already.
	if s.Pty != nil {
		_ = s.Pty.Close()
	}
	if s.Cmd != nil && s.Cmd.Process != nil {
		_ = s.Cmd.Process.Kill()
	}
	if s.tempKubeconfig != "" {
		removeTempKubeconfig(s.tempKubeconfig)
	}
}

// CloseAll closes all sessions (called on app shutdown)
func (m *ShellManager) CloseAll() {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, session := range m.sessions {
		session.Close()
	}
	m.sessions = make(map[string]*ShellSession)
}

// === Shell Validation ===

// validateShell checks if shell executable exists and is accessible
func validateShell(shellPath string) error {
	// Check if it's an absolute path
	if filepath.IsAbs(shellPath) {
		if _, err := os.Stat(shellPath); err != nil {
			return err
		}
		return nil
	}

	// Check in PATH
	_, err := exec.LookPath(shellPath)
	return err
}

// === Shell Detection ===

func detectShell() string {
	switch runtime.GOOS {
	case "windows":
		return detectWindowsShell()
	case "darwin":
		return detectMacShell()
	default:
		return detectLinuxShell()
	}
}

// ShellChoice is one selectable shell with its RESOLVED executable path.
// Path is the actual on-disk executable (e.g. the real pwsh-or-powershell
// path), not a logical label like "pwsh" — the frontend sends Path verbatim to
// CreateShell so an explicit PowerShell pick launches even when only Windows
// powershell exists.
type ShellChoice struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

// Named constants — no scattered literals.
const (
	gitBashRegistryKey   = `SOFTWARE\GitForWindows`
	gitBashRegistryValue = "InstallPath"
	shellLabelPowerShell = "PowerShell"
	shellLabelGitBash    = "Git Bash"
	shellLabelCmd        = "CMD"
)

// powerShellCandidates is the PowerShell resolution precedence: PowerShell Core
// first, then Windows PowerShell (resolve to whichever exists, send its path).
var powerShellCandidates = []string{"pwsh", "powershell"}

// gitBashExeUnder derives the bash.exe path under a Git-for-Windows install root.
// Pure + OS-agnostic → table-testable on any OS.
func gitBashExeUnder(installRoot string) string {
	return filepath.Join(installRoot, "bin", "bash.exe")
}

// detectGitBash tries 4 strategies (default installer paths, LOCALAPPDATA,
// relative-to-git.exe, and the Windows registry InstallPath) and returns the first
// bash.exe that exists, or "" if none. The registry strategy is OS-tagged
// (gitBashRegistryRoot) — real-Windows only.
func detectGitBash() string {
	roots := []string{
		`C:\Program Files\Git`,
		`C:\Program Files (x86)\Git`,
	}
	if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
		roots = append(roots, filepath.Join(localAppData, "Programs", "Git"))
	}
	if gitPath, err := exec.LookPath("git"); err == nil {
		// git.exe is usually in Git\cmd or Git\bin → install root is two levels up.
		roots = append(roots, filepath.Dir(filepath.Dir(gitPath)))
	}
	if regRoot := gitBashRegistryRoot(); regRoot != "" {
		roots = append(roots, regRoot)
	}
	for _, root := range roots {
		exe := gitBashExeUnder(root)
		if _, err := os.Stat(exe); err == nil {
			return exe
		}
	}
	return ""
}

// DetectShells enumerates the shells installed on this machine as resolved paths,
// dispatched by OS. The frontend renders these as the manual-override choices, so
// only shells that actually exist can appear. Auto-detect is a
// separate path (detectShell) and is unaffected.
func (m *ShellManager) DetectShells() []ShellChoice {
	if runtime.GOOS == "windows" {
		return detectWindowsShells()
	}
	return detectUnixShells()
}

// detectWindowsShells enumerates PowerShell → Git Bash → CMD as resolved paths.
// PowerShell resolves pwsh else powershell; Git Bash is OMITTED when no
// bash.exe resolves; CMD is effectively always present on Windows.
func detectWindowsShells() []ShellChoice {
	var out []ShellChoice

	// PowerShell — resolve pwsh else powershell to an absolute path.
	for _, name := range powerShellCandidates {
		if p, err := exec.LookPath(name); err == nil {
			out = append(out, ShellChoice{Label: shellLabelPowerShell, Path: p})
			break
		}
	}
	// Git Bash — include only if a bash.exe resolves.
	if p := detectGitBash(); p != "" {
		out = append(out, ShellChoice{Label: shellLabelGitBash, Path: p})
	}
	// CMD — always present on Windows.
	if p, err := exec.LookPath("cmd"); err == nil {
		out = append(out, ShellChoice{Label: shellLabelCmd, Path: p})
	}
	return out
}

// unixShellNames is the set of shell basenames enumerated across every PATH
// directory. We scan all dirs, not just the first LookPath
// hit, so parallel installs of the same name surface — e.g. system bash 3.2 in
// /bin and Homebrew bash 5.x in /opt/homebrew/bin.
var unixShellNames = []string{"zsh", "bash", "sh", "fish"}

// detectUnixShells enumerates every installed unix shell as a resolved path: the
// login shell ($SHELL) first, then each unixShellNames entry found in each PATH
// directory. Dedup is by CANONICAL path (EvalSymlinks-resolved) so a symlink and
// its target collapse to one entry, but two genuinely different binaries with the
// same basename (system vs Homebrew bash) are BOTH kept — the frontend
// disambiguates them by their displayed path. Only existing, executable files
// appear, so a non-existent shell can never be listed. PATH already carries the
// login shell's Homebrew/asdf dirs here (ReadShellEnv at start, shellenv.go).
func detectUnixShells() []ShellChoice {
	seen := make(map[string]bool) // key: canonical (symlink-resolved) path
	var out []ShellChoice
	add := func(path string) {
		if path == "" {
			return
		}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			return // missing, a directory, or not executable
		}
		canon, err := filepath.EvalSymlinks(path)
		if err != nil {
			canon = path
		}
		if seen[canon] {
			return
		}
		seen[canon] = true
		// Path is the ORIGINAL (e.g. /opt/homebrew/bin/bash), not the Cellar
		// target — that's what the user recognizes and what CreateShell should exec.
		out = append(out, ShellChoice{Label: filepath.Base(path), Path: path})
	}

	// $SHELL first — the user's login shell leads the list and, via canonical
	// dedup, absorbs any later PATH duplicate of the same binary.
	add(os.Getenv("SHELL"))

	// Every PATH directory × every known shell name.
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		for _, name := range unixShellNames {
			add(filepath.Join(dir, name))
		}
	}
	return out
}

// detectWindowsShell is the AUTO single-pick used by detectShell() when the
// frontend sends shell == "". Precedence Git Bash → PowerShell → cmd (DoD:
// Auto-detect picks Git Bash when present). Reuses the shared strategy helpers.
func detectWindowsShell() string {
	if p := detectGitBash(); p != "" {
		return p
	}
	for _, name := range powerShellCandidates {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return "cmd"
}

func detectMacShell() string {
	// Priority: user's SHELL → zsh → bash → sh
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell
	}
	if _, err := exec.LookPath("zsh"); err == nil {
		return "zsh"
	}
	if _, err := exec.LookPath("bash"); err == nil {
		return "bash"
	}
	return "/bin/sh"
}

func detectLinuxShell() string {
	// Priority: user's SHELL → zsh → bash → sh
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell
	}
	if _, err := exec.LookPath("zsh"); err == nil {
		return "zsh"
	}
	if _, err := exec.LookPath("bash"); err == nil {
		return "bash"
	}
	return "/bin/sh"
}

// === Kubeconfig Isolation ===

// createIsolatedKubeconfig writes the user's kubeconfig to a temp file with
// contextName as its current-context.
//
// The kubeconfig is read the way Scout reads it (client-go's default loading
// rules): every file KUBECONFIG lists, merged so that the first file to define
// a name wins, or ~/.kube/config without it. Relative paths come back resolved
// against the file that holds them, so the copy works from any directory.
// Structural (clientcmd): no kubectl-in-PATH dependency, robust to YAML
// anchors/merges. A load failure reaches the terminal tab, so it is told by its
// class only (LoadKubeconfig): client-go's own text may quote the file's credentials.
func createIsolatedKubeconfig(sessionId, contextName string) (string, error) {
	cfg, err := kubernetes.LoadKubeconfig()
	if err != nil {
		return "", fmt.Errorf("cannot load kubeconfig: %w", err)
	}
	// Fail fast on a non-existent context, restoring the parity the removed
	// `kubectl config use-context` had (it errored on an unknown context). Without
	// this, a dangling current-context would only surface inside the shell on the
	// first kubectl call (strict parity).
	if _, ok := cfg.Contexts[contextName]; !ok {
		return "", fmt.Errorf("context %q not found in kubeconfig", contextName)
	}
	cfg.CurrentContext = contextName

	// WriteToFile creates the file 0600: it holds the user's credentials.
	tempPath := filepath.Join(os.TempDir(), fmt.Sprintf("vorpilot-shell-%s.kubeconfig", sessionId))
	if err := clientcmd.WriteToFile(*cfg, tempPath); err != nil {
		removeTempKubeconfig(tempPath)
		return "", fmt.Errorf("cannot write temp kubeconfig: %w", err)
	}

	return tempPath, nil
}

// removeTempKubeconfig deletes a shell's copy of the kubeconfig. It holds the
// user's credentials, so a copy left behind is logged rather than ignored.
func removeTempKubeconfig(path string) {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		fmt.Printf("[Shell] temporary kubeconfig %s not removed: %v\n", path, err)
	}
}

// replaceEnv replaces or adds environment variable
func replaceEnv(env []string, key, value string) []string {
	prefix := key + "="
	for i, e := range env {
		if len(e) >= len(prefix) && e[:len(prefix)] == prefix {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}
